package sshd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/phymach/freesshd/go/internal/auth"
	"github.com/phymach/freesshd/go/internal/config"
	"github.com/phymach/freesshd/go/internal/hostkey"
	"github.com/phymach/freesshd/go/internal/logging"
	"github.com/phymach/freesshd/go/internal/platform"
	"github.com/phymach/freesshd/go/internal/sessions"
)

func TestCiphers(t *testing.T) {
	for _, v := range []int{0, 2, 3, 5, 6, 7} {
		if _, ok := Ciphers(v); !ok {
			t.Errorf("Ciphers(%d) unsupported", v)
		}
	}
	for _, v := range []int{1, 4, 8, 99} {
		if l, ok := Ciphers(v); ok || l != nil {
			t.Errorf("Ciphers(%d) should fall back", v)
		}
	}
}

func TestBuildBanner(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "banner.txt")
	os.WriteFile(f, []byte("from file\n"), 0o644)
	if bannerText(f) != "from file\n" || bannerText("hello") != "hello\r\n" || bannerText("") != "" {
		t.Fatal("banner")
	}
}

type testEnv struct {
	srv   *Server
	store *config.Store
	log   string
}

func startServer(t *testing.T, mut func(c *config.Config)) *testEnv {
	t.Helper()
	dir := t.TempDir()
	key := filepath.Join(dir, "host")
	pem, err := hostkey.Generate("ed25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	hostkey.WriteFile(key, pem)
	c := config.Defaults(dir)
	c.SSH.ListenAddress = "127.0.0.1"
	c.SSH.ListenPort = 0
	c.SSH.RSAKeyPath = key
	c.SFTP.HomePath = dir
	c.Logging.LogEvents = 1
	c.Logging.LogFilePath = filepath.Join(dir, "log.txt")
	u := config.User{Name: "alice", Auth: config.AuthSHA1, Shell: true}
	u.SetPassword("pw")
	c.Users = []config.User{u, {Name: "noshell", Auth: config.AuthSHA1}}
	c.Users[1].SetPassword("pw")
	if mut != nil {
		mut(c)
	}
	store := config.NewStore(filepath.Join(dir, "FreeSSHDService.ini"), c)
	p := &platform.Fake{}
	srv := New(Deps{
		Cfg:      store.Get,
		Log:      &logging.Logger{Cfg: store.Get},
		Sessions: sessions.NewRegistry(),
		Auth:     &auth.Authenticator{Cfg: store.Get, P: p},
		P:        p,
	})
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Stop() })
	return &testEnv{srv: srv, store: store, log: c.Logging.LogFilePath}
}

func (e *testEnv) dial(user, pw string) (*ssh.Client, error) {
	return ssh.Dial("tcp", e.srv.Addr().String(), &ssh.ClientConfig{
		User: user, Auth: []ssh.AuthMethod{ssh.Password(pw)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 5 * time.Second,
	})
}

func (e *testEnv) logText() string {
	b, _ := os.ReadFile(e.log)
	return string(b)
}

func TestPasswordLoginAndExec(t *testing.T) {
	e := startServer(t, nil)
	if _, err := e.dial("alice", "wrong"); err == nil {
		t.Fatal("bad password accepted")
	}
	c, err := e.dial("ALICE", "pw")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s, _ := c.NewSession()
	out, err := s.Output("echo hi")
	if err != nil || strings.TrimSpace(string(out)) != "hi" {
		t.Fatalf("exec: %q %v", out, err)
	}
	lt := e.logText()
	for _, want := range []string{"SSH connection attempt.", "alice submitted a bad password.",
		"ALICE successfully logged on using password.", "Shell service granted to user ALICE."} {
		if !strings.Contains(lt, want) {
			t.Errorf("log missing %q:\n%s", want, lt)
		}
	}
}

func TestShellDenied(t *testing.T) {
	e := startServer(t, nil)
	c, err := e.dial("noshell", "pw")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s, _ := c.NewSession()
	out, err := s.Output("echo hi")
	if err == nil || !strings.Contains(string(out), "This service is prohibited.") {
		t.Fatalf("expected prohibited, got %q %v", out, err)
	}
}

func TestMaxConnections(t *testing.T) {
	e := startServer(t, func(c *config.Config) { c.SSH.MaxConnections = 1 })
	c1, err := e.dial("alice", "pw")
	if err != nil {
		t.Fatal(err)
	}
	defer c1.Close()
	if c2, err := e.dial("alice", "pw"); err == nil {
		c2.Close()
		t.Fatal("second connection accepted")
	}
	if !strings.Contains(e.logText(), "  too many SSH connections.") {
		t.Fatal("missing log")
	}
}
