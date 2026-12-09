//go:build windows

package service

import (
	"crypto/rand"
	"encoding/hex"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/phymach/freesshd/internal/config"
	"github.com/phymach/freesshd/internal/hostkey"
)

// ---- tests that need no privileges ----

func TestIsServiceIsFalseInATestProcess(t *testing.T) {
	ok, err := IsService()
	if err != nil || ok {
		t.Errorf("IsService = %v, %v; want false, nil", ok, err)
	}
}

func TestErrUnsupportedExists(t *testing.T) {
	if ErrUnsupported == nil {
		t.Error("ErrUnsupported must be set")
	}
}

// Without the service manager's dispatcher (we are an ordinary process) Run
// must fail instead of blocking.
func TestRunOutsideTheServiceManagerFails(t *testing.T) {
	done := make(chan error, 1)
	go func() { done <- Run(filepath.Join(t.TempDir(), "x.ini")) }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("Run must report that it is not running under the service manager")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run blocked")
	}
}

// A service that does not exist cannot be started, stopped or removed. With
// or without administrator rights the SCM call fails, which is what matters.
func TestOperationsOnAnUnknownServiceFail(t *testing.T) {
	name := "freesshd-test-missing-" + randomSuffix(t)
	if err := start(name); err == nil {
		t.Error("start of an unknown service succeeded")
	}
	if err := stop(name); err == nil {
		t.Error("stop of an unknown service succeeded")
	}
	if err := uninstall(name); err == nil {
		t.Error("uninstall of an unknown service succeeded")
	}
}

func TestInstallFailureLeavesNoService(t *testing.T) {
	name := "freesshd-test-priv-" + randomSuffix(t)
	exe, _ := os.Executable()
	err := install(name, exe, filepath.Join(t.TempDir(), "x.ini"), false)
	if err == nil {
		// we are an administrator: remove what was created
		t.Cleanup(func() { _ = uninstall(name) })
		if !serviceExists(t, name) {
			t.Error("install reported success but the service does not exist")
		}
		return
	}
	if serviceExists(t, name) {
		t.Errorf("install failed (%v) but left the service behind", err)
	}
}

// ---- handler.Execute without the service manager ----

func writeServiceINI(t *testing.T, dir string, mutate func(c *config.Config)) string {
	t.Helper()
	ini := filepath.Join(dir, "FreeSSHDService.ini")
	key := filepath.Join(dir, "host_ed25519")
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
	c.SSH.DSAKeyPath = ""
	c.SSH.PublickeyPath = dir
	c.Telnet.Run = 0
	c.Web.WebEnabled = 0
	c.Logging.LogEvents = 1
	c.Logging.LogFilePath = filepath.Join(dir, "service.log")
	if mutate != nil {
		mutate(c)
	}
	if err := c.Save(ini); err != nil {
		t.Fatal(err)
	}
	return ini
}

type execResult struct {
	svcSpecific bool
	exit        uint32
}

func runHandler(t *testing.T, ini string) (chan svc.ChangeRequest, chan svc.Status, chan execResult) {
	t.Helper()
	req := make(chan svc.ChangeRequest)
	st := make(chan svc.Status, 16)
	res := make(chan execResult, 1)
	h := &handler{configPath: ini}
	go func() {
		sp, code := h.Execute(nil, req, st)
		res <- execResult{sp, code}
	}()
	return req, st, res
}

func nextStatus(t *testing.T, st chan svc.Status) svc.Status {
	t.Helper()
	select {
	case s := <-st:
		return s
	case <-time.After(10 * time.Second):
		t.Fatal("no status reported")
		return svc.Status{}
	}
}

func waitResult(t *testing.T, res chan execResult) execResult {
	t.Helper()
	select {
	case r := <-res:
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("Execute did not return")
		return execResult{}
	}
}

func TestExecuteStartInterrogateReloadStop(t *testing.T) {
	dir := t.TempDir()
	ini := writeServiceINI(t, dir, nil)
	req, st, res := runHandler(t, ini)

	if s := nextStatus(t, st); s.State != svc.StartPending {
		t.Fatalf("first status = %v, want StartPending", s.State)
	}
	s := nextStatus(t, st)
	if s.State != svc.Running {
		t.Fatalf("second status = %v, want Running", s.State)
	}
	if s.Accepts&svc.AcceptStop == 0 || s.Accepts&svc.AcceptShutdown == 0 || s.Accepts&svc.AcceptParamChange == 0 {
		t.Errorf("Accepts = %b, want stop, shutdown and param change", s.Accepts)
	}

	// Interrogate echoes the status the manager passes in
	cur := svc.Status{State: svc.Running, Accepts: s.Accepts}
	req <- svc.ChangeRequest{Cmd: svc.Interrogate, CurrentStatus: cur}
	if got := nextStatus(t, st); got.State != svc.Running {
		t.Errorf("interrogate answered with %v", got.State)
	}

	// a parameter change reloads the INI; the service keeps running
	req <- svc.ChangeRequest{Cmd: svc.ParamChange, CurrentStatus: cur}
	if got := nextStatus(t, st); got.State != svc.Running {
		t.Errorf("param change answered with %v", got.State)
	}

	// a broken INI makes the reload fail; this is logged and nothing else happens
	if err := os.WriteFile(ini, []byte("[SSH server]\r\nSSHListenPort=70000\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	req <- svc.ChangeRequest{Cmd: svc.ParamChange, CurrentStatus: cur}
	if got := nextStatus(t, st); got.State != svc.Running {
		t.Errorf("failed reload answered with %v", got.State)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "service.log")); !strings.Contains(string(b), "Could not reload configuration") {
		t.Errorf("failed reload not logged; log:\n%s", b)
	}

	// an unknown command is ignored
	req <- svc.ChangeRequest{Cmd: svc.Pause, CurrentStatus: cur}

	req <- svc.ChangeRequest{Cmd: svc.Stop, CurrentStatus: cur}
	if got := nextStatus(t, st); got.State != svc.StopPending || got.WaitHint != 30000 {
		t.Errorf("stop answered with %v (wait hint %d), want StopPending (wait hint 30000)", got.State, got.WaitHint)
	}
	if r := waitResult(t, res); r.svcSpecific || r.exit != 0 {
		t.Errorf("Execute returned %+v, want clean exit", r)
	}
}

func TestExecuteShutdownStopsToo(t *testing.T) {
	req, st, res := runHandler(t, writeServiceINI(t, t.TempDir(), nil))
	nextStatus(t, st)
	nextStatus(t, st)
	req <- svc.ChangeRequest{Cmd: svc.Shutdown}
	if got := nextStatus(t, st); got.State != svc.StopPending || got.WaitHint != 30000 {
		t.Errorf("shutdown answered with %v (wait hint %d), want StopPending (wait hint 30000)", got.State, got.WaitHint)
	}
	if r := waitResult(t, res); r.exit != 0 {
		t.Errorf("exit = %d", r.exit)
	}
}

func TestExecuteReturnsWhenTheRequestChannelCloses(t *testing.T) {
	req, st, res := runHandler(t, writeServiceINI(t, t.TempDir(), nil))
	nextStatus(t, st)
	nextStatus(t, st)
	close(req)
	if r := waitResult(t, res); r.svcSpecific || r.exit != 0 {
		t.Errorf("Execute returned %+v", r)
	}
}

func TestExecuteWithInvalidConfigFails(t *testing.T) {
	dir := t.TempDir()
	ini := filepath.Join(dir, "bad.ini")
	if err := os.WriteFile(ini, []byte("[SSH server]\r\nSSHListenPort=70000\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, st, res := runHandler(t, ini)
	if s := nextStatus(t, st); s.State != svc.StartPending {
		t.Fatalf("first status = %v", s.State)
	}
	r := waitResult(t, res)
	if !r.svcSpecific || r.exit != 1 {
		t.Errorf("Execute returned %+v, want service-specific exit code 1", r)
	}
	select {
	case s := <-st:
		t.Errorf("unexpected status %v after the failure", s.State)
	default:
	}
}

// ---- real service manager: needs administrator rights ----

func randomSuffix(t *testing.T) string {
	t.Helper()
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

func serviceExists(t *testing.T, name string) bool {
	t.Helper()
	m, err := mgr.Connect()
	if err != nil {
		t.Logf("cannot connect to the service manager: %v", err)
		return false
	}
	defer m.Disconnect()
	s, err := m.OpenService(name)
	if err != nil {
		return false
	}
	s.Close()
	return true
}

func serviceState(t *testing.T, name string) (svc.State, error) {
	t.Helper()
	m, err := mgr.Connect()
	if err != nil {
		return 0, err
	}
	defer m.Disconnect()
	s, err := m.OpenService(name)
	if err != nil {
		return 0, err
	}
	defer s.Close()
	st, err := s.Query()
	if err != nil {
		return 0, err
	}
	return st.State, nil
}

func waitState(t *testing.T, name string, want svc.State, d time.Duration) {
	t.Helper()
	deadline := time.Now().Add(d)
	var last svc.State
	for time.Now().Before(deadline) {
		st, err := serviceState(t, name)
		if err != nil {
			t.Fatalf("query %s: %v", name, err)
		}
		if last = st; st == want {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("service %s did not reach state %d within %v (last state %d)", name, want, d, last)
}

func freeLoopbackPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// TestServiceLifecycle installs a uniquely named copy of a freshly built
// freesshd.exe, starts it, talks SSH to it, stops it and removes it.
func TestServiceLifecycle(t *testing.T) {
	if os.Getenv("FREESSHD_SERVICE_TEST") != "1" {
		t.Skip("set FREESSHD_SERVICE_TEST=1 (and run as administrator) to test the real service manager")
	}
	name := "freesshd-test-" + randomSuffix(t)
	dir := t.TempDir()

	exe := filepath.Join(dir, "freesshd.exe")
	build := exec.Command("go", "build", "-o", exe, "github.com/phymach/freesshd/cmd/freesshd")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	port := freeLoopbackPort(t)
	ini := writeServiceINI(t, dir, func(c *config.Config) { c.SSH.ListenPort = port })

	// whatever happens below, never leave the test service behind
	t.Cleanup(func() {
		_ = stop(name)
		if serviceExists(t, name) {
			if err := uninstall(name); err != nil {
				t.Errorf("cleanup uninstall: %v", err)
			}
		}
	})

	if err := install(name, exe, ini, false); err != nil {
		t.Fatalf("install: %v (administrator rights are required)", err)
	}
	if !serviceExists(t, name) {
		t.Fatal("service does not exist after install")
	}
	// installing the same name again is refused
	if err := install(name, exe, ini, false); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("second install err = %v, want 'already exists'", err)
	}
	if st, err := serviceState(t, name); err != nil || st != svc.Stopped {
		t.Fatalf("state after install = %v, %v; want Stopped", st, err)
	}

	if err := start(name); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitState(t, name, svc.Running, 30*time.Second)

	// the service really serves SSH on the configured port
	var banner string
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), time.Second)
		if err == nil {
			_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
			b := make([]byte, 64)
			n, _ := c.Read(b)
			c.Close()
			banner = string(b[:n])
			if strings.HasPrefix(banner, "SSH-2.0-") {
				break
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	if !strings.HasPrefix(banner, "SSH-2.0-") {
		t.Errorf("no SSH banner from the running service; got %q", banner)
	}

	if err := stop(name); err != nil {
		t.Fatalf("stop: %v", err)
	}
	waitState(t, name, svc.Stopped, 30*time.Second)
	if c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 500*time.Millisecond); err == nil {
		c.Close()
		t.Error("the SSH port is still open after stop")
	}

	// restart once more to prove stop left it in a startable state
	if err := start(name); err != nil {
		t.Fatalf("second start: %v", err)
	}
	waitState(t, name, svc.Running, 30*time.Second)

	// uninstall stops a running service and removes it
	if err := uninstall(name); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	deadline = time.Now().Add(10 * time.Second)
	for serviceExists(t, name) && time.Now().Before(deadline) {
		time.Sleep(200 * time.Millisecond) // deletion completes once the last handle is closed
	}
	if serviceExists(t, name) {
		t.Error("the service still exists after uninstall")
	}
	if err := uninstall(name); err == nil {
		t.Error("a second uninstall must fail")
	}
}

// TestServiceInstallAutoStart checks the start type chosen by the auto flag.
func TestServiceInstallAutoStart(t *testing.T) {
	if os.Getenv("FREESSHD_SERVICE_TEST") != "1" {
		t.Skip("set FREESSHD_SERVICE_TEST=1 (and run as administrator) to test the real service manager")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, auto := range []bool{false, true} {
		name := "freesshd-test-start-" + randomSuffix(t)
		if err := install(name, exe, filepath.Join(t.TempDir(), "x.ini"), auto); err != nil {
			t.Fatalf("install(auto=%v): %v", auto, err)
		}
		t.Cleanup(func() { _ = uninstall(name) })
		m, err := mgr.Connect()
		if err != nil {
			t.Fatal(err)
		}
		s, err := m.OpenService(name)
		if err != nil {
			m.Disconnect()
			t.Fatal(err)
		}
		cfg, err := s.Config()
		s.Close()
		m.Disconnect()
		if err != nil {
			t.Fatal(err)
		}
		want := uint32(mgr.StartManual)
		if auto {
			want = mgr.StartAutomatic
		}
		if cfg.StartType != want {
			t.Errorf("auto=%v: StartType = %d, want %d", auto, cfg.StartType, want)
		}
	}
}
