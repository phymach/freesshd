// Package acceptance holds the black-box acceptance tests (AC-1..AC-15) of the
// Go port of freeSSHd. Only *_test.go files live here.
package acceptance

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/phymach/freesshd/internal/auth"
	"github.com/phymach/freesshd/internal/config"
	"github.com/phymach/freesshd/internal/hostkey"
	"github.com/phymach/freesshd/internal/logging"
	"github.com/phymach/freesshd/internal/platform"
	"github.com/phymach/freesshd/internal/sessions"
	"github.com/phymach/freesshd/internal/sshd"
)

var tsRe = regexp.MustCompile(`^\d{2}-\d{2}-\d{4} \d{2}:\d{2}:\d{2} `)

// env is an in-process SSH server (port 0) with a temp INI.
type env struct {
	t       *testing.T
	dir     string // no trailing separator
	base    string // with trailing separator (config.BaseDir)
	iniPath string
	logPath string
	homeDir string
	keyDir  string
	store   *config.Store
	logger  *logging.Logger
	reg     *sessions.Registry
	plat    *platform.Fake
	authn   *auth.Authenticator
	srv     *sshd.Server

	mu       sync.Mutex
	fallback []string
}

// freePort returns a currently free TCP port on 127.0.0.1.
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func writeEd25519Key(t *testing.T, path string) {
	t.Helper()
	pem, err := hostkey.Generate("ed25519", 0)
	if err != nil {
		t.Fatalf("hostkey.Generate ed25519: %v", err)
	}
	if err := hostkey.WriteFile(path, pem); err != nil {
		t.Fatalf("hostkey.WriteFile: %v", err)
	}
}

type envOpt func(c *config.Config)

// newEnv builds the config + collaborators but does not start the server.
func newEnv(t *testing.T, opts ...envOpt) *env {
	t.Helper()
	dir := t.TempDir()
	sep := string(os.PathSeparator)
	e := &env{t: t, dir: dir, base: dir + sep}
	e.homeDir = filepath.Join(dir, "home")
	e.keyDir = filepath.Join(dir, "keys")
	for _, d := range []string{e.homeDir, e.keyDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e.iniPath = filepath.Join(dir, "FreeSSHDService.ini")
	e.logPath = filepath.Join(dir, "test.log")
	hk := filepath.Join(dir, "host_ed25519")
	writeEd25519Key(t, hk)

	c := config.Defaults(e.base)
	c.SSH.ListenAddress = "127.0.0.1"
	// design-changes C-1: port 0 is valid (OS picks the port); read it from Addr().
	c.SSH.ListenPort = 0
	c.SSH.Run = 1
	c.SSH.RSAKeyPath = hk
	c.SSH.DSAKeyPath = ""
	c.SSH.PublickeyPath = e.keyDir
	c.SFTP.HomePath = e.homeDir + sep
	c.Telnet.ListenAddress = "127.0.0.1"
	c.Telnet.ListenPort = 0
	c.Logging.LogEvents = 1
	c.Logging.LogFilePath = e.logPath
	c.Web.WebEnabled = 0
	for _, o := range opts {
		o(c)
	}
	if err := c.Save(e.iniPath); err != nil {
		t.Fatalf("Save: %v", err)
	}
	e.store = config.NewStore(e.iniPath, c)
	e.reg = sessions.NewRegistry()
	e.plat = &platform.Fake{
		Users:    map[string]string{},
		Profiles: map[string]string{},
	}
	e.logger = &logging.Logger{
		Cfg:     e.store.Get,
		Now:     time.Now,
		Resolve: func(ip string) (string, error) { return "", fmt.Errorf("no resolver in tests") },
		Fallback: func(msg string) {
			e.mu.Lock()
			e.fallback = append(e.fallback, msg)
			e.mu.Unlock()
		},
	}
	e.authn = &auth.Authenticator{Cfg: e.store.Get, P: e.plat}
	return e
}

func (e *env) fallbackMsgs() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.fallback...)
}

func (e *env) sshDeps() sshd.Deps {
	return sshd.Deps{
		Cfg:      e.store.Get,
		Log:      e.logger,
		Sessions: e.reg,
		Auth:     e.authn,
		P:        e.plat,
		SaveHostKeyPath: func(p string) error {
			return e.store.Update(func(c *config.Config) error {
				c.SSH.RSAKeyPath = p
				return nil
			})
		},
	}
}

func (e *env) startSSH() *env {
	e.t.Helper()
	e.srv = sshd.New(e.sshDeps())
	if err := e.srv.Start(); err != nil {
		e.t.Fatalf("sshd Start: %v", err)
	}
	srv := e.srv
	e.t.Cleanup(func() {
		_ = srv.Stop()
		e.waitSessionsGone(sshd.Protocol)
	})
	return e
}

// waitSessionsGone waits until the connections of protocol have finished
// after Stop. Stop closes the connections but does not wait for their
// handlers, which may still be killing a shell whose working directory is in
// t.TempDir(); on Windows the TempDir cleanup then fails. The session is
// removed from the registry only after the handler has waited for the shell.
func (e *env) waitSessionsGone(protocol string) {
	e.t.Helper()
	waitFor(e.t, protocol+" sessions to finish after Stop", 10*time.Second, func() bool {
		return e.reg.Count(protocol) == 0
	})
}

func (e *env) addr() string { return e.srv.Addr().String() }

// update applies a config mutation through the Store (validates + saves).
func (e *env) update(fn func(c *config.Config)) {
	e.t.Helper()
	if err := e.store.Update(func(c *config.Config) error { fn(c); return nil }); err != nil {
		e.t.Fatalf("store.Update: %v", err)
	}
}

func sha1User(name, pw string, shell, sftp, tunnel bool) config.User {
	u := config.User{Name: name, Auth: config.AuthSHA1, Shell: shell, SFTP: sftp, Tunnel: tunnel}
	u.SetPassword(pw)
	return u
}

func withUsers(us ...config.User) envOpt {
	return func(c *config.Config) { c.Users = append(c.Users, us...) }
}

// ---- SSH client helpers ----

func dialAddr(addr, user string, methods ...ssh.AuthMethod) (*ssh.Client, error) {
	return dialCfg(addr, &ssh.ClientConfig{
		User:            user,
		Auth:            methods,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
}

func dialCfg(addr string, cfg *ssh.ClientConfig) (*ssh.Client, error) {
	nc, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		return nil, err
	}
	_ = nc.SetDeadline(time.Now().Add(15 * time.Second))
	cc, chans, reqs, err := ssh.NewClientConn(nc, addr, cfg)
	if err != nil {
		nc.Close()
		return nil, err
	}
	_ = nc.SetDeadline(time.Time{})
	return ssh.NewClient(cc, chans, reqs), nil
}

func (e *env) dial(user string, methods ...ssh.AuthMethod) (*ssh.Client, error) {
	return dialAddr(e.addr(), user, methods...)
}

func (e *env) mustDialPW(user, pw string) *ssh.Client {
	e.t.Helper()
	c, err := e.dial(user, ssh.Password(pw))
	if err != nil {
		e.t.Fatalf("dial %s: %v\nlog:\n%s", user, err, e.logText())
	}
	e.t.Cleanup(func() { c.Close() })
	return c
}

// runCmd executes cmd on a fresh session and returns stdout, stderr and error.
func runCmd(c *ssh.Client, cmd string) (string, string, error) {
	s, err := c.NewSession()
	if err != nil {
		return "", "", err
	}
	defer s.Close()
	var so, se bytes.Buffer
	s.Stdout, s.Stderr = &so, &se
	done := make(chan error, 1)
	go func() { done <- s.Run(cmd) }()
	select {
	case err := <-done:
		return so.String(), se.String(), err
	case <-time.After(20 * time.Second):
		return so.String(), se.String(), fmt.Errorf("timeout running %q", cmd)
	}
}

// ---- log helpers ----

func (e *env) logText() string {
	b, _ := os.ReadFile(e.logPath)
	return string(b)
}

// logLines returns the log lines with the timestamp prefix stripped.
func (e *env) logLines() []string {
	var out []string
	for _, l := range strings.Split(e.logText(), "\n") {
		l = strings.TrimRight(l, "\r")
		if l == "" {
			continue
		}
		out = append(out, tsRe.ReplaceAllString(l, ""))
	}
	return out
}

func (e *env) hasLog(sub string) bool {
	for _, l := range e.logLines() {
		if strings.Contains(l, sub) {
			return true
		}
	}
	return false
}

func (e *env) waitLog(sub string) {
	e.t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if e.hasLog(sub) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	e.t.Fatalf("log never contained %q; log:\n%s", sub, e.logText())
}

func (e *env) noLog(sub string) {
	e.t.Helper()
	if e.hasLog(sub) {
		e.t.Fatalf("log unexpectedly contains %q; log:\n%s", sub, e.logText())
	}
}

func waitFor(t *testing.T, what string, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

func isWindows() bool { return runtime.GOOS == "windows" }

// echoCmd returns an exec command string that prints s on the current OS shell.
func echoCmd(s string) string { return "echo " + s }

// listenOn occupies a port on 127.0.0.1 (used to provoke "address in use").
func listenOn(port int) (net.Listener, error) {
	return net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
}
