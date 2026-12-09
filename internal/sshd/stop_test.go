package sshd

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/phymach/freesshd/internal/auth"
	"github.com/phymach/freesshd/internal/config"
	"github.com/phymach/freesshd/internal/hostkey"
	"github.com/phymach/freesshd/internal/logging"
	"github.com/phymach/freesshd/internal/platform"
	"github.com/phymach/freesshd/internal/sessions"
)

// stopProc is an in-memory shell: it answers every input byte with itself.
// With ignoreKill the process does not end on Kill, only on finish.
type stopProc struct {
	inR  *io.PipeReader
	inW  *io.PipeWriter
	outR *io.PipeReader
	outW *io.PipeWriter

	ignoreKill bool
	once       sync.Once
	exited     chan struct{}
	killed     atomic.Bool
	waited     atomic.Bool // Wait has returned
}

func newStopProc(ignoreKill bool) *stopProc {
	p := &stopProc{exited: make(chan struct{}), ignoreKill: ignoreKill}
	p.inR, p.inW = io.Pipe()
	p.outR, p.outW = io.Pipe()
	go func() {
		io.Copy(p.outW, p.inR)
		// A stuck shell does not end on stdin EOF either; only finish() ends it.
		if !p.ignoreKill {
			p.finish()
		}
	}()
	return p
}

func (p *stopProc) finish() {
	p.once.Do(func() {
		close(p.exited)
		p.outW.Close()
		p.inR.Close()
	})
}

func (p *stopProc) Stdin() io.WriteCloser { return p.inW }
func (p *stopProc) Stdout() io.Reader     { return p.outR }
func (p *stopProc) Stderr() io.Reader     { return nil }
func (p *stopProc) Resize(c, r int) error { return nil }
func (p *stopProc) Wait() (int, error)    { <-p.exited; p.waited.Store(true); return 0, nil }
func (p *stopProc) Kill() error {
	p.killed.Store(true)
	if !p.ignoreKill {
		p.finish()
	}
	return nil
}

// stopPlatform spawns stopProcs.
type stopPlatform struct {
	*platform.Fake
	ignoreKill bool

	mu    sync.Mutex
	procs []*stopProc
}

func (p *stopPlatform) Spawn(platform.ProcessSpec) (platform.Process, error) {
	pr := newStopProc(p.ignoreKill)
	p.mu.Lock()
	p.procs = append(p.procs, pr)
	p.mu.Unlock()
	return pr, nil
}

func (p *stopPlatform) list() []*stopProc {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]*stopProc(nil), p.procs...)
}

type stopEnv struct {
	t    *testing.T
	srv  *Server
	reg  *sessions.Registry
	plat *stopPlatform
	log  string
}

func newStopEnv(t *testing.T, ignoreKill bool) *stopEnv {
	t.Helper()
	dir := t.TempDir()
	key := filepath.Join(dir, "host")
	pem, err := hostkey.Generate("ed25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := hostkey.WriteFile(key, pem); err != nil {
		t.Fatal(err)
	}
	c := config.Defaults(dir)
	c.SSH.ListenAddress = "127.0.0.1"
	c.SSH.ListenPort = 0
	c.SSH.RSAKeyPath = key
	c.SFTP.HomePath = dir
	c.Logging.LogEvents = 1
	c.Logging.LogFilePath = filepath.Join(dir, "log.txt")
	u := config.User{Name: "alice", Auth: config.AuthSHA1, Shell: true}
	u.SetPassword("pw")
	c.Users = []config.User{u}
	store := config.NewStore(filepath.Join(dir, "FreeSSHDService.ini"), c)
	e := &stopEnv{t: t, reg: sessions.NewRegistry(), log: c.Logging.LogFilePath,
		plat: &stopPlatform{Fake: &platform.Fake{}, ignoreKill: ignoreKill}}
	e.srv = New(Deps{
		Cfg:      store.Get,
		Log:      &logging.Logger{Cfg: store.Get},
		Sessions: e.reg,
		Auth:     &auth.Authenticator{Cfg: store.Get, P: e.plat},
		P:        e.plat,
	})
	if err := e.srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		e.srv.Stop()
		// Stop waits for the handlers (coverage FR-10).
		if n := e.reg.Count(Protocol); n != 0 {
			t.Errorf("%d SSH session(s) still registered after Stop", n)
		}
	})
	return e
}

func (e *stopEnv) logText() string {
	b, _ := os.ReadFile(e.log)
	return string(b)
}

// shell logs in as alice and starts a shell; the server has spawned the
// process when this returns.
func (e *stopEnv) shell() *ssh.Client {
	e.t.Helper()
	c, err := ssh.Dial("tcp", e.srv.Addr().String(), &ssh.ClientConfig{
		User: "alice", Auth: []ssh.AuthMethod{ssh.Password("pw")},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 5 * time.Second,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { c.Close() })
	s, err := c.NewSession()
	if err != nil {
		e.t.Fatal(err)
	}
	if err := s.Shell(); err != nil {
		e.t.Fatal(err)
	}
	return c
}

func (e *stopEnv) waitCount(n int) {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if e.reg.Count(Protocol) == n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.t.Fatalf("session count never reached %d (now %d)", n, e.reg.Count(Protocol))
}

// coverage FR-10 / AC-9 (a): Stop returns only after the handlers are done.
func TestStopWaitsForShellHandlers(t *testing.T) {
	e := newStopEnv(t, false)
	clients := []*ssh.Client{e.shell(), e.shell()}
	e.waitCount(2)
	if got := len(e.plat.list()); got != 2 {
		t.Fatalf("spawned %d shells, want 2", got)
	}

	if err := e.srv.Stop(); err != nil {
		t.Fatal(err)
	}

	// Checked right away, without polling: Stop must not return earlier.
	if n := e.reg.Count(Protocol); n != 0 {
		t.Errorf("registry has %d sessions when Stop returns, want 0", n)
	}
	for i, p := range e.plat.list() {
		if !p.killed.Load() {
			t.Errorf("shell %d was not killed when Stop returned", i)
		}
		if !p.waited.Load() {
			t.Errorf("shell %d has not been waited for when Stop returned", i)
		}
	}
	log := e.logText()
	if got := strings.Count(log, "alice disconnected."); got != 2 {
		t.Errorf("%d 'alice disconnected.' log lines when Stop returned, want 2; log:\n%s", got, log)
	}
	if strings.Contains(log, "Warning:") {
		t.Errorf("unexpected warning; log:\n%s", log)
	}
	if !strings.Contains(log, "SSH server stopped.") {
		t.Errorf("missing 'SSH server stopped.'; log:\n%s", log)
	}
	for _, c := range clients {
		done := make(chan error, 1)
		go func() { done <- c.Wait() }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("a client connection is still open after Stop")
		}
	}
}

func TestStopWithoutConnectionsReturnsAtOnce(t *testing.T) {
	e := newStopEnv(t, false)
	begin := time.Now()
	if err := e.srv.Stop(); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(begin); d > time.Second {
		t.Errorf("Stop with no connection took %v", d)
	}
	if strings.Contains(e.logText(), "Warning:") {
		t.Errorf("unexpected warning; log:\n%s", e.logText())
	}
}

// A connection that is dropped in the middle of the handshake is counted too.
func TestStopWaitsForHandshakeInProgress(t *testing.T) {
	e := newStopEnv(t, false)
	nc, err := net.DialTimeout("tcp", e.srv.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	e.waitCount(1)
	if err := e.srv.Stop(); err != nil {
		t.Fatal(err)
	}
	if n := e.reg.Count(Protocol); n != 0 {
		t.Errorf("registry has %d sessions when Stop returns, want 0", n)
	}
}

// coverage FR-10 / AC-9 (b): a stuck handler delays Stop by the timeout only.
func TestStopTimesOutWhenHandlerIsStuck(t *testing.T) {
	restore := SetStopTimeout(200 * time.Millisecond)
	defer restore()

	e := newStopEnv(t, true)
	e.shell()
	e.waitCount(1)
	procs := e.plat.list()
	if len(procs) != 1 {
		t.Fatalf("spawned %d shells, want 1", len(procs))
	}
	p := procs[0]
	// Registered after the environment cleanup, so it runs before it: the
	// stuck shell is released and the handler finished before the temp dir
	// is removed.
	t.Cleanup(func() {
		p.finish()
		deadline := time.Now().Add(5 * time.Second)
		for e.reg.Count(Protocol) != 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
	})

	begin := time.Now()
	err := e.srv.Stop()
	elapsed := time.Since(begin)
	if err != nil {
		t.Errorf("Stop returned %v on timeout, want nil", err)
	}
	if elapsed < 150*time.Millisecond {
		t.Errorf("Stop returned after %v, it did not wait for the handler", elapsed)
	}
	if elapsed > time.Second {
		t.Errorf("Stop took %v, want about the 200ms timeout (under 1s)", elapsed)
	}
	log := e.logText()
	if !strings.Contains(log, "Warning: 1 SSH connection(s) did not finish within") {
		t.Errorf("missing timeout warning; log:\n%s", log)
	}
	if !strings.Contains(log, "SSH server stopped.") {
		t.Errorf("a timed out Stop must still log 'SSH server stopped.'; log:\n%s", log)
	}
	if !p.killed.Load() {
		t.Error("the stuck shell was never sent Kill")
	}
	if e.srv.Running() {
		t.Error("server reports running after a timed out Stop")
	}

	// Releasing the shell lets the handler finish by itself.
	p.finish()
	e.waitCount(0)
}
