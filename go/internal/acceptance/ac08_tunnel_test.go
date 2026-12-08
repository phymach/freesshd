package acceptance

import (
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/phymach/freesshd/go/internal/config"
)

// echoServer listens on all interfaces (so 127.0.0.2 also reaches it) and echoes bytes.
func echoServer(t *testing.T) (port int) {
	t.Helper()
	l, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

func roundTrip(c net.Conn, msg string) error {
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte(msg)); err != nil {
		return err
	}
	buf := make([]byte, len(msg))
	if _, err := io.ReadFull(c, buf); err != nil {
		return err
	}
	if string(buf) != msg {
		return io.ErrUnexpectedEOF
	}
	return nil
}

func tunnelEnv(t *testing.T, local, localOnly, remote, remoteOnly int, userTunnel bool) (*env, *ssh.Client) {
	t.Helper()
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, true, userTunnel)), func(c *config.Config) {
		c.Tunnel = config.TunnelConfig{LocalTunnel: local, LocalTunnelOnly: localOnly, RemoteTunnel: remote, RemoteTunnelOnly: remoteOnly}
	}).startSSH()
	return e, e.mustDialPW("alice", "pw")
}

// AC-8 local forwarding (ssh -L) through the real server.
func TestAC8_LocalForwardIntegration(t *testing.T) {
	port := echoServer(t)
	type tc struct {
		name         string
		local, only  int
		userTunnel   bool
		host         string
		wantOK       bool
		wantLog      string
		wantServiceL string
	}
	cases := []tc{
		{"disabled", 0, 0, true, "127.0.0.1", false, "local port forwarding is disabled.", ""},
		{"enabled user ok", 1, 0, true, "127.0.0.1", true, "", "Tunneling service granted to user alice."},
		{"enabled user without Tunnel", 1, 0, false, "127.0.0.1", false, "", "Tunneling service denied to user alice."},
		{"only-localhost, localhost ok", 1, 1, true, "127.0.0.1", true, "", "Tunneling service granted to user alice."},
		{"only-localhost, 'localhost' name ok", 1, 1, true, "localhost", true, "", "Tunneling service granted to user alice."},
		{"only-localhost, other host refused", 1, 1, true, "127.0.0.2", false, "local port forwarding is limited to localhost.", ""},
		{"not only, other host ok", 1, 0, true, "127.0.0.2", true, "", "Tunneling service granted to user alice."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e, cl := tunnelEnv(t, c.local, c.only, 0, 0, c.userTunnel)
			conn, err := cl.Dial("tcp", net.JoinHostPort(c.host, itoa(port)))
			if c.wantOK {
				if err != nil {
					t.Fatalf("dial through tunnel: %v\nlog:\n%s", err, e.logText())
				}
				defer conn.Close()
				if err := roundTrip(conn, "hello-through-tunnel"); err != nil {
					t.Fatalf("data over tunnel: %v", err)
				}
			} else if err == nil {
				conn.Close()
				t.Fatalf("tunnel to %s must be refused", c.host)
			}
			if c.wantLog != "" {
				e.waitLog("alice " + c.wantLog)
			}
			if c.wantServiceL != "" {
				e.waitLog(c.wantServiceL)
			}
		})
	}
}

func TestAC8_LocalForwardConnectionRefusedTarget(t *testing.T) {
	e, cl := tunnelEnv(t, 1, 0, 0, 0, true)
	_ = e
	// a port nobody listens on
	p := freePort(t)
	if conn, err := cl.Dial("tcp", net.JoinHostPort("127.0.0.1", itoa(p))); err == nil {
		conn.Close()
		t.Fatal("dial to closed port must fail")
	}
	// session keeps working
	if _, _, err := runCmd(cl, echoCmd("ok")); err != nil {
		t.Errorf("connection should survive a failed forward: %v", err)
	}
}

func itoa(i int) string { return strconv.Itoa(i) }

// AC-8 remote forwarding (ssh -R).
func TestAC8_RemoteForwardIntegration(t *testing.T) {
	type tc struct {
		name         string
		remote, only int
		userTunnel   bool
		bind         string
		wantOK       bool
		wantLog      string
		wantServiceL string
	}
	cases := []tc{
		{"disabled", 0, 0, true, "127.0.0.1:0", false, "remote port forwarding is disabled.", ""},
		{"enabled ok", 1, 0, true, "127.0.0.1:0", true, "", "Tunneling service granted to user alice."},
		{"enabled but user has no Tunnel", 1, 0, false, "127.0.0.1:0", false, "", "Tunneling service denied to user alice."},
		{"only-localhost, 127.0.0.1 ok", 1, 1, true, "127.0.0.1:0", true, "", "Tunneling service granted to user alice."},
		{"only-localhost, 0.0.0.0 refused", 1, 1, true, "0.0.0.0:0", false, "remote port forwarding is limited to localhost.", ""},
		{"not only, 0.0.0.0 ok", 1, 0, true, "0.0.0.0:0", true, "", "Tunneling service granted to user alice."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e, cl := tunnelEnv(t, 0, 0, c.remote, c.only, c.userTunnel)
			l, err := cl.Listen("tcp", c.bind)
			if !c.wantOK {
				if err == nil {
					l.Close()
					t.Fatalf("remote forward on %s must be refused", c.bind)
				}
			} else {
				if err != nil {
					t.Fatalf("Listen: %v\nlog:\n%s", err, e.logText())
				}
				defer l.Close()
				go func() {
					for {
						cc, err := l.Accept()
						if err != nil {
							return
						}
						go func() { defer cc.Close(); io.Copy(cc, cc) }()
					}
				}()
				_, portStr, _ := net.SplitHostPort(l.Addr().String())
				conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", portStr), 3*time.Second)
				if err != nil {
					t.Fatalf("connect to forwarded port %s: %v", l.Addr(), err)
				}
				defer conn.Close()
				if err := roundTrip(conn, "reverse-hello"); err != nil {
					t.Fatalf("data over reverse tunnel: %v", err)
				}
			}
			if c.wantLog != "" {
				e.waitLog("alice " + c.wantLog)
			}
			if c.wantServiceL != "" {
				e.waitLog(c.wantServiceL)
			}
		})
	}
}

func TestAC8_RemoteForwardEmptyAndLocalhostBindWithOnly(t *testing.T) {
	// OpenSSH -R 9000:host:port sends bind address "" or "localhost"; with RemoteTunnelOnly=1 it
	// must be accepted and actually bound to 127.0.0.1 only (design 4.6, 6).
	for _, bind := range []string{"localhost:0", ":0"} {
		_, cl := tunnelEnv(t, 0, 0, 1, 1, true)
		l, err := cl.Listen("tcp", bind)
		if err != nil {
			t.Errorf("Listen(%q) with RemoteTunnelOnly=1 should work: %v", bind, err)
			continue
		}
		l.Close()
	}
}

func TestAC8_RemoteForwardListenersClosedWhenConnectionEnds(t *testing.T) {
	_, cl := tunnelEnv(t, 0, 0, 1, 0, true)
	l, err := cl.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())
	cl.Close()
	waitFor(t, "server-side forward listener to close", 5*time.Second, func() bool {
		c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", port), 500*time.Millisecond)
		if err != nil {
			return true
		}
		c.Close()
		return false
	})
}
