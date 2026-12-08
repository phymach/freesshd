package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/phymach/freesshd/go/internal/config"
	"github.com/phymach/freesshd/go/internal/platform"
)

func TestNewCreatesDefaultConfig(t *testing.T) {
	p := filepath.Join(t.TempDir(), "FreeSSHDService.ini")
	a, err := NewWithPlatform(p, &platform.Fake{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("defaults not saved: %v", err)
	}
	if a.Store.Get().SSH.ListenPort != 22 {
		t.Error("defaults not used")
	}
	if err := a.StartServer("ftp"); err == nil {
		t.Error("unknown server accepted")
	}
	st := a.Status()
	if st.SSH.Running || st.Telnet.Running {
		t.Errorf("nothing should run: %+v", st)
	}
}

func TestNewRejectsInvalidConfig(t *testing.T) {
	p := filepath.Join(t.TempDir(), "bad.ini")
	os.WriteFile(p, []byte("[SSH server]\r\nSSHListenPort=70000\r\n"), 0o644)
	if _, err := NewWithPlatform(p, &platform.Fake{}); err == nil || !config.IsValidationError(err) {
		t.Errorf("err = %v", err)
	}
}
