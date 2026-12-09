package acceptance

import (
	"bytes"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/phymach/freesshd/internal/config"
	"github.com/phymach/freesshd/internal/telnetd"
)

func (e *env) startTelnet() *telnetd.Server {
	e.t.Helper()
	s := telnetd.New(telnetd.Deps{
		Cfg:      e.store.Get,
		Log:      e.logger,
		Sessions: e.reg,
		Auth:     e.authn,
		P:        e.plat,
	})
	if err := s.Start(); err != nil {
		e.t.Fatalf("telnetd Start: %v", err)
	}
	e.t.Cleanup(func() {
		_ = s.Stop()
		e.assertSessionsGone(telnetd.Protocol)
	})
	return s
}

// tclient is a minimal telnet client: collects all bytes, stripping IAC sequences.
type tclient struct {
	t    *testing.T
	conn net.Conn
	mu   sync.Mutex
	buf  bytes.Buffer
	eof  chan struct{}
}

func dialTelnet(t *testing.T, addr string) *tclient {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	tc := &tclient{t: t, conn: c, eof: make(chan struct{})}
	t.Cleanup(func() { c.Close() })
	go tc.pump()
	return tc
}

func (c *tclient) pump() {
	defer close(c.eof)
	b := make([]byte, 4096)
	const (
		iac = 255
		sb  = 250
		se  = 240
	)
	state := 0 // 0 data, 1 saw IAC, 2 saw cmd (will/wont/do/dont), 3 in SB, 4 SB saw IAC
	for {
		n, err := c.conn.Read(b)
		for _, x := range b[:n] {
			switch state {
			case 0:
				if x == iac {
					state = 1
				} else {
					c.mu.Lock()
					c.buf.WriteByte(x)
					c.mu.Unlock()
				}
			case 1:
				switch {
				case x == iac:
					c.mu.Lock()
					c.buf.WriteByte(iac)
					c.mu.Unlock()
					state = 0
				case x == sb:
					state = 3
				case x >= 251 && x <= 254:
					state = 2
				default:
					state = 0
				}
			case 2:
				state = 0
			case 3:
				if x == iac {
					state = 4
				}
			case 4:
				if x == se {
					state = 0
				} else {
					state = 3
				}
			}
		}
		if err != nil {
			return
		}
	}
}

func (c *tclient) text() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

func (c *tclient) expect(sub string, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if strings.Contains(c.text(), sub) {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func (c *tclient) send(s string) { io.WriteString(c.conn, s) }

func (c *tclient) closedWithin(d time.Duration) bool {
	select {
	case <-c.eof:
		return true
	case <-time.After(d):
		return false
	}
}

func telnetEnv(t *testing.T, users ...config.User) (*env, *telnetd.Server) {
	e := newEnv(t, withUsers(users...))
	s := e.startTelnet()
	return e, s
}

func TestAC10_TelnetLoginSuccess(t *testing.T) {
	e, s := telnetEnv(t, sha1User("alice", "pw", true, false, false))
	c := dialTelnet(t, s.Addr().String())
	if !c.expect("login:", 5*time.Second) {
		t.Fatalf("no login prompt; got %q", c.text())
	}
	c.send("alice\r\n")
	if !c.expect("assword:", 5*time.Second) {
		t.Fatalf("no password prompt; got %q", c.text())
	}
	c.send("pw\r\n")
	e.waitLog("TELNET alice successfully logged on using password.")
	e.waitLog("connection attempt.")
	waitFor(t, "telnet session registered", 5*time.Second, func() bool {
		for _, i := range e.reg.List() {
			if i.Protocol == "Telnet" && i.User == "alice" {
				return true
			}
		}
		return false
	})
	// the password never echoes back
	if strings.Contains(c.text(), "pw\r") {
		t.Error("password echoed by server")
	}
	// exit the shell -> the server drops the connection and logs the disconnect
	time.Sleep(500 * time.Millisecond)
	c.send("exit\r\n")
	if !c.closedWithin(10 * time.Second) {
		t.Error("connection not closed after shell exit")
	}
	e.waitLog("TELNET alice disconnected.")
	waitFor(t, "registry cleanup", 5*time.Second, func() bool { return e.reg.Count("Telnet") == 0 })
}

func TestAC10_TelnetBadPassword(t *testing.T) {
	e, s := telnetEnv(t, sha1User("alice", "pw", true, false, false))
	c := dialTelnet(t, s.Addr().String())
	c.expect("login:", 5*time.Second)
	c.send("alice\r\n")
	c.expect("assword:", 5*time.Second)
	c.send("WRONG\r\n")
	e.waitLog("TELNET alice submitted a bad password.")
	e.noLog("successfully logged on")
	// 3 attempts then disconnect (design 4.7)
	for i := 0; i < 2; i++ {
		if !c.expect("login:", 5*time.Second) {
			break
		}
		c.send("alice\r\n")
		c.expect("assword:", 5*time.Second)
		c.send("WRONG\r\n")
		time.Sleep(200 * time.Millisecond)
	}
	if !c.closedWithin(10 * time.Second) {
		t.Error("server must disconnect after repeated bad passwords")
	}
	e.noLog("successfully logged on")
}

func TestAC10_TelnetPubkeyOnlyUserRejected(t *testing.T) {
	e, s := telnetEnv(t, config.User{Name: "carol", Auth: config.AuthPubkeyOnly, Shell: true})
	c := dialTelnet(t, s.Addr().String())
	c.expect("login:", 5*time.Second)
	c.send("carol\r\n")
	c.expect("assword:", 5*time.Second)
	c.send("anything\r\n")
	e.waitLog("carol public key authentication only (not supported by Telnet).")
	e.noLog("successfully logged on")
}

func TestAC10_TelnetUnknownUser(t *testing.T) {
	e, s := telnetEnv(t, sha1User("alice", "pw", true, false, false))
	c := dialTelnet(t, s.Addr().String())
	c.expect("login:", 5*time.Second)
	c.send("nobody\r\n")
	c.expect("assword:", 5*time.Second)
	c.send("pw\r\n")
	e.waitLog("TELNET nobody: user unknown.")
}

func TestAC10_TelnetUserWithoutShell(t *testing.T) {
	e, s := telnetEnv(t, sha1User("bob", "pw", false, true, true))
	c := dialTelnet(t, s.Addr().String())
	c.expect("login:", 5*time.Second)
	c.send("bob\r\n")
	c.expect("assword:", 5*time.Second)
	c.send("pw\r\n")
	e.waitLog("bob  doesn't have shell access.") // original string has a leading space (design 4.7)
	e.noLog("TELNET bob successfully logged on")
	if !c.closedWithin(10 * time.Second) {
		t.Error("must disconnect")
	}
}

func TestAC10_TelnetUsernameCaseInsensitive(t *testing.T) {
	e, s := telnetEnv(t, sha1User("Alice", "pw", true, false, false))
	c := dialTelnet(t, s.Addr().String())
	c.expect("login:", 5*time.Second)
	c.send("ALICE\r\n")
	c.expect("assword:", 5*time.Second)
	c.send("pw\r\n")
	e.waitLog("successfully logged on using password.")
}

func TestAC10_TelnetMaxConnectionsAndHostRestriction(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false)), func(c *config.Config) {
		c.Telnet.MaxConnections = 1
	})
	s := e.startTelnet()
	c1 := dialTelnet(t, s.Addr().String())
	if !c1.expect("login:", 5*time.Second) {
		t.Fatal("first connection should get a prompt")
	}
	c2, err := net.DialTimeout("tcp", s.Addr().String(), 2*time.Second)
	if err == nil {
		defer c2.Close()
		_ = c2.SetReadDeadline(time.Now().Add(5 * time.Second))
		b, _ := io.ReadAll(c2)
		if strings.Contains(string(b), "login:") {
			t.Error("second connection must be refused")
		}
	}
	e.waitLog("too many Telnet connections.")

	// host restriction labelled TELNET (original mislabelled it SSH; design 4.7 fixes that)
	e2 := newEnv(t, func(c *config.Config) {
		c.Access.HostRestrictions = []string{"127.*"}
		c.Access.HostRestrictionsAllow = 0
	})
	s2 := e2.startTelnet()
	if c, err := net.DialTimeout("tcp", s2.Addr().String(), 2*time.Second); err == nil {
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		b, _ := io.ReadAll(c)
		c.Close()
		if strings.Contains(string(b), "login:") {
			t.Error("denied IP got a login prompt")
		}
	}
	e2.waitLog("TELNET  can't connect. IP isn't allowed due to host restrictions.")
}

func TestAC10_TelnetBannerAndStop(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.Telnet.Banner = "TELNET-BANNER-XYZ" })
	s := e.startTelnet()
	c := dialTelnet(t, s.Addr().String())
	if !c.expect("TELNET-BANNER-XYZ", 5*time.Second) {
		t.Errorf("banner missing: %q", c.text())
	}
	if err := s.Stop(); err != nil {
		t.Fatal(err)
	}
	if !c.closedWithin(5 * time.Second) {
		t.Error("Stop must close live telnet sessions")
	}
	if s.Running() {
		t.Error("Running must be false")
	}
	e.waitLog("Telnet server stopped.")
}
