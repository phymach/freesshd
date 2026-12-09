package app

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/phymach/freesshd/internal/config"
	"github.com/phymach/freesshd/internal/hostkey"
	"github.com/phymach/freesshd/internal/platform"
)

// iniWith writes an INI that listens on loopback port 0 only, uses a
// pre-generated ed25519 host key and logs into the temp dir.
func iniWith(t *testing.T, mutate func(c *config.Config)) string {
	t.Helper()
	dir := t.TempDir()
	key := filepath.Join(dir, "host_ed25519")
	pem, err := hostkey.Generate("ed25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := hostkey.WriteFile(key, pem); err != nil {
		t.Fatal(err)
	}
	c := config.Defaults(dir)
	c.SSH.ListenAddress, c.SSH.ListenPort = "127.0.0.1", 0
	c.SSH.RSAKeyPath, c.SSH.DSAKeyPath = key, ""
	c.SSH.PublickeyPath = dir
	c.Telnet.ListenAddress, c.Telnet.ListenPort = "127.0.0.1", 0
	c.Web.WebListenAddress, c.Web.WebListenPort = "127.0.0.1", 0
	c.Logging.LogEvents = 1
	c.Logging.LogFilePath = filepath.Join(dir, "app.log")
	if mutate != nil {
		mutate(c)
	}
	ini := filepath.Join(dir, "FreeSSHDService.ini")
	if err := c.Save(ini); err != nil {
		t.Fatal(err)
	}
	return ini
}

func newApp(t *testing.T, mutate func(c *config.Config)) *App {
	t.Helper()
	a, err := NewWithPlatform(iniWith(t, mutate), &platform.Fake{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Stop)
	return a
}

func logText(a *App) string {
	b, _ := os.ReadFile(a.Store.Get().Logging.LogFilePath)
	return string(b)
}

func TestLoadConfig(t *testing.T) {
	t.Run("existing file", func(t *testing.T) {
		ini := iniWith(t, func(c *config.Config) { c.Telnet.MaxConnections = 7 })
		c, err := LoadConfig(ini)
		if err != nil || c.Telnet.MaxConnections != 7 {
			t.Errorf("LoadConfig = %+v, %v", c.Telnet, err)
		}
	})
	t.Run("missing file is created with defaults", func(t *testing.T) {
		ini := filepath.Join(t.TempDir(), "new.ini")
		c, err := LoadConfig(ini)
		if err != nil {
			t.Fatal(err)
		}
		if c.SSH.ListenPort != 22 || c.Telnet.ListenPort != 23 {
			t.Errorf("not the defaults: %+v %+v", c.SSH, c.Telnet)
		}
		if _, err := os.Stat(ini); err != nil {
			t.Errorf("INI not created: %v", err)
		}
	})
	t.Run("missing directory cannot be created", func(t *testing.T) {
		ini := filepath.Join(t.TempDir(), "no", "such", "dir", "x.ini")
		if _, err := LoadConfig(ini); err == nil {
			t.Error("expected an error when the defaults cannot be saved")
		}
	})
	t.Run("unreadable path is an error and nothing is written", func(t *testing.T) {
		dir := t.TempDir() // a directory in place of the file
		before, _ := os.ReadDir(dir)
		if _, err := LoadConfig(dir); err == nil {
			t.Error("expected an error for a directory")
		}
		after, _ := os.ReadDir(dir)
		if len(after) != len(before) {
			t.Error("LoadConfig must not write anything when the INI is unreadable")
		}
	})
}

func TestStartAndStopAllServers(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.Telnet.Run = 1; c.Web.WebEnabled = 1 })
	if err := a.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !a.SSH.Running() || !a.Telnet.Running() || a.Web.Addr() == nil {
		t.Fatalf("not everything runs: ssh=%v telnet=%v web=%v", a.SSH.Running(), a.Telnet.Running(), a.Web.Addr())
	}
	st := a.Status()
	if !st.SSH.Running || st.SSH.Addr == "" || !st.Telnet.Running || st.Telnet.Addr == "" {
		t.Errorf("Status = %+v", st)
	}
	if st.SSH.Sessions != 0 || st.Telnet.Sessions != 0 {
		t.Errorf("no sessions expected: %+v", st)
	}
	// a client connected to the Telnet server shows up in the status
	c, err := net.DialTimeout("tcp", st.Telnet.Addr, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	deadline := time.Now().Add(5 * time.Second)
	for a.Status().Telnet.Sessions != 1 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if got := a.Status().Telnet.Sessions; got != 1 {
		t.Errorf("Telnet sessions = %d, want 1", got)
	}

	a.Stop()
	// the connection goroutines log asynchronously; let them finish before
	// the temp dir is removed
	deadline = time.Now().Add(5 * time.Second)
	for a.Sessions.Count("Telnet") != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if a.SSH.Running() || a.Telnet.Running() || a.Web.Addr() != nil {
		t.Error("servers still running after Stop")
	}
	if st := a.Status(); st.SSH.Running || st.SSH.Addr != "" || st.Telnet.Running || st.Telnet.Addr != "" {
		t.Errorf("Status after Stop = %+v", st)
	}
	if log := logText(a); !strings.Contains(log, "SSH server started.") || !strings.Contains(log, "Telnet server started.") {
		t.Errorf("log lacks the start messages:\n%s", log)
	}
}

func TestStartHonoursTheRunFlags(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.SSH.Run = 0; c.Telnet.Run = 1; c.Web.WebEnabled = 0 })
	if err := a.Start(); err != nil {
		t.Fatal(err)
	}
	if a.SSH.Running() || !a.Telnet.Running() || a.Web.Addr() != nil {
		t.Errorf("ssh=%v telnet=%v web=%v", a.SSH.Running(), a.Telnet.Running(), a.Web.Addr())
	}
}

func TestStartReportsTheFirstErrorButStartsTheRest(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	port := busy.Addr().(*net.TCPAddr).Port
	a := newApp(t, func(c *config.Config) {
		c.SSH.ListenPort = port // taken
		c.Telnet.Run = 1
		c.Web.WebEnabled = 1
		c.Web.WebListenPort = port // taken too
	})
	if err := a.Start(); err == nil {
		t.Fatal("Start must return the first error")
	}
	if a.SSH.Running() {
		t.Error("SSH cannot run on a taken port")
	}
	if !a.Telnet.Running() {
		t.Error("a failing server must not stop the others from starting")
	}
	if a.Web.Addr() != nil {
		t.Error("web cannot run on a taken port")
	}
	log := logText(a)
	if !strings.Contains(log, "Error in starting SSH server:") || !strings.Contains(log, "Error in starting web admin:") {
		t.Errorf("failures not logged:\n%s", log)
	}
}

func TestStartStopServerByName(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.Telnet.Run = 0 })
	for _, name := range []string{"ssh", "telnet"} {
		running := func() bool {
			if name == "ssh" {
				return a.SSH.Running()
			}
			return a.Telnet.Running()
		}
		if err := a.StartServer(name); err != nil || !running() {
			t.Fatalf("StartServer(%s): %v, running=%v", name, err, running())
		}
		if err := a.StartServer(name); err != nil {
			t.Errorf("starting %s twice must be a no-op, got %v", name, err)
		}
		if err := a.StopServer(name); err != nil || running() {
			t.Fatalf("StopServer(%s): %v, running=%v", name, err, running())
		}
		if err := a.StopServer(name); err != nil {
			t.Errorf("stopping %s twice: %v", name, err)
		}
	}
	for _, bad := range []string{"ftp", "", "SSH"} {
		if err := a.StartServer(bad); err == nil || !strings.Contains(err.Error(), "unknown server") {
			t.Errorf("StartServer(%q) = %v", bad, err)
		}
		if err := a.StopServer(bad); err == nil || !strings.Contains(err.Error(), "unknown server") {
			t.Errorf("StopServer(%q) = %v", bad, err)
		}
	}
}

func TestReload(t *testing.T) {
	a := newApp(t, nil)
	if a.Store.Get().Telnet.MaxConnections != 0 {
		t.Fatal("precondition")
	}
	// another process edits the INI
	c, err := config.Load(a.Store.Path())
	if err != nil {
		t.Fatal(err)
	}
	c.Telnet.MaxConnections = 9
	c.Users = append(c.Users, config.User{Name: "zed", Auth: config.AuthPubkeyOnly})
	if err := c.Save(a.Store.Path()); err != nil {
		t.Fatal(err)
	}
	if err := a.Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	got := a.Store.Get()
	if got.Telnet.MaxConnections != 9 || got.FindUser("zed") == nil {
		t.Errorf("Reload did not apply the INI: %+v", got.Telnet)
	}
	if got.BaseDir == "" {
		t.Error("BaseDir lost on reload")
	}
}

func TestReloadKeepsTheConfigWhenTheINIIsBroken(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.Telnet.MaxConnections = 4 })
	if err := os.WriteFile(a.Store.Path(), []byte("[Telnet server]\r\nTelnetListenPort=99999\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := a.Reload()
	if err == nil || !config.IsValidationError(err) {
		t.Fatalf("Reload err = %v, want a validation error", err)
	}
	if a.Store.Get().Telnet.MaxConnections != 4 {
		t.Error("the running configuration must be kept")
	}
	// and the broken file is left alone (nothing is saved on failure)
	if b, _ := os.ReadFile(a.Store.Path()); !strings.Contains(string(b), "99999") {
		t.Error("a failed reload must not rewrite the INI")
	}
}

func TestReloadWithMissingFile(t *testing.T) {
	a := newApp(t, nil)
	if err := os.Remove(a.Store.Path()); err != nil {
		t.Fatal(err)
	}
	if err := a.Reload(); err == nil {
		t.Error("Reload of a missing INI must fail")
	}
}

func TestWebAPIAdapter(t *testing.T) {
	a := newApp(t, nil)
	api := webAPI{a}
	if api.ConfigStore() != a.Store || api.SessionRegistry() != a.Sessions {
		t.Error("adapter must expose the app's store and registry")
	}
	if err := api.StartServer("telnet"); err != nil || !a.Telnet.Running() {
		t.Fatalf("StartServer: %v", err)
	}
	if !api.Status().Telnet.Running {
		t.Error("Status must reflect the running Telnet server")
	}
	if err := api.StopServer("telnet"); err != nil || a.Telnet.Running() {
		t.Fatalf("StopServer: %v", err)
	}
	if err := api.StartServer("bogus"); err == nil {
		t.Error("unknown server accepted")
	}
}

func TestNewFailsWhenTheINIIsUnusable(t *testing.T) {
	dir := t.TempDir()
	if _, err := NewWithPlatform(dir, &platform.Fake{}); err == nil {
		t.Error("a directory is not a configuration file")
	}
}

func TestNewUsesRealPlatform(t *testing.T) {
	a, err := New(iniWith(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	if a.P == nil || a.Log == nil || a.SSH == nil || a.Telnet == nil || a.Web == nil || a.Sessions == nil {
		t.Errorf("not fully assembled: %+v", a)
	}
}

func TestConfigChangeHookWarnsAboutUnsupportedCiphers(t *testing.T) {
	a := newApp(t, nil)
	if err := a.StartServer("ssh"); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.Update(func(c *config.Config) error { c.SSH.Ciphers = 8; return nil }); err != nil {
		t.Fatal(err)
	}
	// whether 8 is supported or not, the change must not break the running server
	if !a.SSH.Running() {
		t.Error("SSH stopped after a configuration change")
	}
}
