package acceptance

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/phymach/freesshd/go/internal/config"
)

// ---------------- NFR-5: port 0 ----------------

func TestNFR5_Port0(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false)))
	e.startSSH()
	// C-1: port 0 must pass Validate and survive a Store.Update round trip.
	e.update(func(c *config.Config) { c.SSH.Timeout = 0 })
	if e.store.Get().SSH.ListenPort != 0 {
		t.Error("port 0 must stay 0 in the config")
	}
	if !e.srv.Running() {
		t.Fatal("Running() should be true")
	}
	tcp, ok := e.srv.Addr().(*net.TCPAddr)
	if !ok || tcp.Port == 0 {
		t.Fatalf("Addr() must report the real port, got %v", e.srv.Addr())
	}
	e.mustDialPW("alice", "pw")
	if err := e.srv.Stop(); err != nil {
		t.Fatal(err)
	}
	if e.srv.Running() {
		t.Error("Running() must be false after Stop")
	}
	if _, err := net.DialTimeout("tcp", tcp.String(), time.Second); err == nil {
		t.Error("listener must be closed after Stop")
	}
	e.waitLog("SSH server stopped.")
	e.waitLog("SSH server started.")
}

func TestFR5_RestartAfterStop(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false))).startSSH()
	if err := e.srv.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.Start(); err != nil {
		t.Fatalf("restart: %v", err)
	}
	e.mustDialPW("alice", "pw")
}

func TestFR5_StopClosesLiveSessions(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false))).startSSH()
	c := e.mustDialPW("alice", "pw")
	done := make(chan struct{})
	go func() { _ = c.Wait(); close(done) }()
	_ = e.srv.Stop()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop must close existing SSH connections")
	}
	// the per-connection goroutine removes its registry entry asynchronously
	waitFor(t, "SSH registry cleanup", 5*time.Second, func() bool { return e.reg.Count("SSH") == 0 })
}

// ---------------- AC-5 ----------------

func TestAC5_MaxConnections(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false)), func(c *config.Config) {
		c.SSH.MaxConnections = 1
	}).startSSH()

	c1 := e.mustDialPW("alice", "pw")
	if _, err := e.dial("alice", ssh.Password("pw")); err == nil {
		t.Fatal("second connection must be refused with SSHMaxConnections=1")
	}
	// log: "<ts> IP 127.0.0.1  too many SSH connections." (empty login => 2 spaces)
	e.waitLog("IP 127.0.0.1  too many SSH connections.")

	// first connection is unaffected
	if out, _, err := runCmd(c1, echoCmd("alive")); err != nil || !strings.Contains(out, "alive") {
		t.Errorf("first connection broken: %q %v", out, err)
	}
	// after the first one leaves, a new one fits
	c1.Close()
	waitFor(t, "registry to drop closed connection", 5*time.Second, func() bool { return e.reg.Count("SSH") == 0 })
	c3, err := e.dial("alice", ssh.Password("pw"))
	if err != nil {
		t.Fatalf("after slot freed: %v", err)
	}
	c3.Close()
}

func TestAC5_MaxConnectionsZeroIsUnlimited(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false))).startSSH()
	for i := 0; i < 8; i++ {
		e.mustDialPW("alice", "pw")
	}
	e.noLog("too many SSH connections.")
}

func TestAC5_MaxConnectionsLimit3(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false)), func(c *config.Config) {
		c.SSH.MaxConnections = 3
	}).startSSH()
	for i := 0; i < 3; i++ {
		e.mustDialPW("alice", "pw")
	}
	if _, err := e.dial("alice", ssh.Password("pw")); err == nil {
		t.Fatal("4th connection must be refused")
	}
	e.waitLog("too many SSH connections.")
}

// FR-9 integration: refused before the SSH handshake.
func TestFR9_HostRestrictions(t *testing.T) {
	t.Run("deny list matches loopback", func(t *testing.T) {
		e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false)), func(c *config.Config) {
			c.Access.HostRestrictions = []string{"10.*", "127.0.0.?"}
			c.Access.HostRestrictionsAllow = 0
		}).startSSH()
		// Raw TCP: server must close without sending an SSH banner.
		nc, err := net.DialTimeout("tcp", e.addr(), 2*time.Second)
		if err == nil {
			_ = nc.SetReadDeadline(time.Now().Add(3 * time.Second))
			b, _ := io.ReadAll(nc)
			nc.Close()
			if bytes.HasPrefix(b, []byte("SSH-")) {
				t.Errorf("server sent an SSH identification before applying host restrictions: %q", b)
			}
		}
		if _, err := e.dial("alice", ssh.Password("pw")); err == nil {
			t.Fatal("denied IP must not log in")
		}
		e.waitLog("IP 127.0.0.1 SSH  can't connect. IP isn't allowed due to host restrictions.")
	})
	t.Run("deny list not matching", func(t *testing.T) {
		e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false)), func(c *config.Config) {
			c.Access.HostRestrictions = []string{"10.*", "192.168.*"}
			c.Access.HostRestrictionsAllow = 0
		}).startSSH()
		e.mustDialPW("alice", "pw")
	})
	t.Run("allow list matching", func(t *testing.T) {
		e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false)), func(c *config.Config) {
			c.Access.HostRestrictions = []string{"127.0.0.*"}
			c.Access.HostRestrictionsAllow = 1
		}).startSSH()
		e.mustDialPW("alice", "pw")
	})
	t.Run("allow list not matching", func(t *testing.T) {
		e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false)), func(c *config.Config) {
			c.Access.HostRestrictions = []string{"10.*"}
			c.Access.HostRestrictionsAllow = 1
		}).startSSH()
		if _, err := e.dial("alice", ssh.Password("pw")); err == nil {
			t.Fatal("IP not on allow list must be refused")
		}
		e.waitLog("host restrictions.")
	})
	t.Run("hot reload", func(t *testing.T) {
		e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false))).startSSH()
		e.mustDialPW("alice", "pw")
		e.update(func(c *config.Config) {
			c.Access.HostRestrictions = []string{"127.*"}
			c.Access.HostRestrictionsAllow = 0
		})
		if _, err := e.dial("alice", ssh.Password("pw")); err == nil {
			t.Fatal("new restriction must apply to new connections")
		}
	})
}

// FR-8
func TestFR8_IdleTimeout(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false)), func(c *config.Config) {
		c.SSH.Timeout = 1
	}).startSSH()
	c := e.mustDialPW("alice", "pw")
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	select {
	case <-done:
	case <-time.After(6 * time.Second):
		t.Fatal("idle connection was not closed after SSHTimeout=1")
	}
	// A connection that stays active is not killed.
	e.update(func(c *config.Config) { c.SSH.Timeout = 3 })
	c2 := e.mustDialPW("alice", "pw")
	for i := 0; i < 6; i++ {
		time.Sleep(700 * time.Millisecond)
		if _, _, err := runCmd(c2, echoCmd("x")); err != nil {
			t.Fatalf("active connection dropped at iteration %d: %v", i, err)
		}
	}
}

// FR-18
func TestFR18_Banner(t *testing.T) {
	grab := func(t *testing.T, e *env) string {
		t.Helper()
		var mu sync.Mutex
		var got string
		cfg := &ssh.ClientConfig{
			User: "alice", Auth: []ssh.AuthMethod{ssh.Password("pw")},
			HostKeyCallback: ssh.InsecureIgnoreHostKey(),
			BannerCallback:  func(m string) error { mu.Lock(); got = m; mu.Unlock(); return nil },
		}
		c, err := dialCfg(e.addr(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
		mu.Lock()
		defer mu.Unlock()
		return got
	}
	t.Run("literal string", func(t *testing.T) {
		e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false)), func(c *config.Config) {
			c.SSH.Banner = "Welcome to the test box"
		}).startSSH()
		if got := grab(t, e); !strings.Contains(got, "Welcome to the test box") {
			t.Errorf("banner = %q", got)
		}
	})
	t.Run("file content", func(t *testing.T) {
		e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false)))
		bf := filepath.Join(e.dir, "banner.txt")
		if err := os.WriteFile(bf, []byte("FROM FILE\r\nline2\r\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		e.update(func(c *config.Config) { c.SSH.Banner = bf })
		e.startSSH()
		got := grab(t, e)
		if !strings.Contains(got, "FROM FILE") || !strings.Contains(got, "line2") {
			t.Errorf("banner = %q", got)
		}
		if strings.Contains(got, bf) {
			t.Error("banner must be the file's content, not its path")
		}
	})
	t.Run("empty banner sends nothing", func(t *testing.T) {
		e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false))).startSSH()
		if got := grab(t, e); got != "" {
			t.Errorf("banner = %q", got)
		}
	})
}

// FR-19
func TestFR19_Ciphers(t *testing.T) {
	try := func(e *env, cipher string) error {
		cfg := &ssh.ClientConfig{
			User: "alice", Auth: []ssh.AuthMethod{ssh.Password("pw")},
			HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		}
		cfg.Ciphers = []string{cipher}
		c, err := dialCfg(e.addr(), cfg)
		if err == nil {
			c.Close()
		}
		return err
	}
	t.Run("AES256 only (7)", func(t *testing.T) {
		e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false)), func(c *config.Config) { c.SSH.Ciphers = 7 }).startSSH()
		if err := try(e, "aes256-ctr"); err != nil {
			t.Errorf("aes256-ctr must be accepted: %v", err)
		}
		if err := try(e, "aes128-ctr"); err == nil {
			t.Error("aes128-ctr must be refused when only AES256 is allowed")
		}
	})
	t.Run("AES128 (5)", func(t *testing.T) {
		e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false)), func(c *config.Config) { c.SSH.Ciphers = 5 }).startSSH()
		if err := try(e, "aes128-ctr"); err != nil {
			t.Errorf("aes128-ctr: %v", err)
		}
		if err := try(e, "aes256-ctr"); err == nil {
			t.Error("aes256-ctr must be refused")
		}
	})
	t.Run("Any (0)", func(t *testing.T) {
		e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false))).startSSH()
		for _, ci := range []string{"aes128-ctr", "aes256-ctr", "aes128-gcm@openssh.com", "chacha20-poly1305@openssh.com"} {
			if err := try(e, ci); err != nil {
				t.Errorf("%s with Any: %v", ci, err)
			}
		}
	})
	t.Run("unsupported (Blowfish=4) falls back to any with warning", func(t *testing.T) {
		e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false)), func(c *config.Config) { c.SSH.Ciphers = 4 }).startSSH()
		if err := try(e, "aes256-ctr"); err != nil {
			t.Errorf("fallback to Any expected: %v", err)
		}
		e.waitLog("Warning: cipher setting 4 is not supported; using any.")
	})
}

// ---------------- AC-6 ----------------

func TestAC6_ExecEcho(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false))).startSSH()
	c := e.mustDialPW("alice", "pw")
	out, _, err := runCmd(c, echoCmd("hi"))
	if err != nil {
		t.Fatalf("exec echo hi: %v", err)
	}
	if strings.TrimSpace(out) != "hi" {
		t.Errorf("stdout = %q, want \"hi\"", out)
	}
	e.waitLog("Shell service granted to user alice.")
}

func TestAC6_ExecExitStatusAndStderr(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false))).startSSH()
	c := e.mustDialPW("alice", "pw")
	_, _, err := runCmd(c, "exit 3")
	var ee *ssh.ExitError
	if !errors.As(err, &ee) || ee.ExitStatus() != 3 {
		t.Errorf("want exit status 3, got %v", err)
	}
	_, _, err = runCmd(c, "exit 0")
	if err != nil {
		t.Errorf("exit 0: %v", err)
	}
}

func TestAC6_ExecStdinPassthrough(t *testing.T) {
	if isWindows() {
		t.Skip("uses 'cat'; the Windows shell has no portable stdin-echo builtin")
	}
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false))).startSSH()
	c := e.mustDialPW("alice", "pw")
	s, _ := c.NewSession()
	defer s.Close()
	s.Stdin = strings.NewReader("ping\n")
	var out bytes.Buffer
	s.Stdout = &out
	if err := s.Run("cat"); err != nil {
		t.Fatal(err)
	}
	if out.String() != "ping\n" {
		t.Errorf("got %q", out.String())
	}
}

func TestAC6_ShellDeniedForShell0User(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("bob", "pw", false, true, true))).startSSH()
	c := e.mustDialPW("bob", "pw") // login itself is allowed
	out, errOut, err := runCmd(c, echoCmd("hi"))
	if !strings.Contains(out+errOut, "This service is prohibited.") {
		t.Errorf("want prohibited message, stdout=%q stderr=%q err=%v", out, errOut, err)
	}
	if strings.Contains(out, "hi\n") || strings.TrimSpace(out) == "hi" {
		t.Error("command must not be executed")
	}
	var ee *ssh.ExitError
	if !errors.As(err, &ee) || ee.ExitStatus() == 0 {
		t.Errorf("want non-zero exit status, got %v", err)
	}
	e.waitLog("Shell service denied to user bob.")
	e.noLog("Shell service granted to user bob.")

	// interactive shell request is denied the same way
	s, _ := c.NewSession()
	defer s.Close()
	rd, _ := s.StdoutPipe()
	if err := s.Shell(); err != nil {
		// Shell request replying false is also an acceptable form of refusal only if
		// the message was delivered; report for visibility.
		t.Logf("Shell() error: %v", err)
	}
	b, _ := io.ReadAll(io.LimitReader(rd, 4096))
	if !strings.Contains(string(b), "This service is prohibited.") {
		t.Errorf("shell request: output %q", b)
	}
}

func TestAC6_ShellDeniedDoesNotDisconnectSFTP(t *testing.T) {
	// User with SFTP only: denied shell must not poison the connection.
	e := newEnv(t, withUsers(sha1User("bob", "pw", false, true, false))).startSSH()
	c := e.mustDialPW("bob", "pw")
	_, _, _ = runCmd(c, echoCmd("x"))
	s, err := c.NewSession()
	if err != nil {
		t.Fatalf("connection must remain usable after a denied shell: %v", err)
	}
	s.Close()
}

func TestAC6_EnvAndDirectory(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, true, false))).startSSH()
	c := e.mustDialPW("alice", "pw")
	// design 4.3: Dir = expanded SFTPHomePath when it exists
	cmd := "pwd"
	if isWindows() {
		cmd = "cd"
	}
	out, _, err := runCmd(c, cmd)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := filepath.EvalSymlinks(strings.TrimSpace(out))
	want, _ := filepath.EvalSymlinks(e.homeDir)
	if !strings.EqualFold(got, want) {
		t.Errorf("working directory = %q, want %q", got, want)
	}
}

func TestAC6_InteractiveShellWithPTY(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false))).startSSH()
	c := e.mustDialPW("alice", "pw")
	s, err := c.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.RequestPty("xterm", 24, 80, ssh.TerminalModes{ssh.ECHO: 1}); err != nil {
		t.Fatalf("pty-req: %v", err)
	}
	in, _ := s.StdinPipe()
	out, _ := s.StdoutPipe()
	if err := s.Shell(); err != nil {
		t.Fatalf("shell: %v", err)
	}
	var mu sync.Mutex
	var buf bytes.Buffer
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := out.Read(b)
			mu.Lock()
			buf.Write(b[:n])
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	// Compute a value so the echoed command line cannot satisfy the check.
	cmd := "echo $((20+22))"
	want := "42"
	if isWindows() {
		cmd = "set /a 20+22"
	}
	time.Sleep(500 * time.Millisecond)
	io.WriteString(in, cmd+"\r")
	waitFor(t, "PTY shell output containing "+want, 10*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		s := buf.String()
		// the echoed line contains "20+22", the result line contains plain 42
		return strings.Contains(strings.ReplaceAll(s, "20+22", ""), want)
	})
	io.WriteString(in, "exit\r")
	done := make(chan error, 1)
	go func() { done <- s.Wait() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Error("session did not end after 'exit'")
	}
	// window-change must not break anything
	_ = s.WindowChange(40, 120)
}

func TestAC6_SessionRegistryServices(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, true, true))).startSSH()
	c := e.mustDialPW("alice", "pw")
	_, _, _ = runCmd(c, echoCmd("x"))
	infos := e.reg.List()
	if len(infos) != 1 {
		t.Fatalf("want 1 session, got %+v", infos)
	}
	in := infos[0]
	if in.Protocol != "SSH" || in.User != "alice" || in.RemoteAddr == "" || in.Since.IsZero() {
		t.Errorf("info: %+v", in)
	}
}
