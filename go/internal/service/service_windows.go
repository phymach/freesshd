//go:build windows

package service

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/eventlog"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/phymach/freesshd/go/internal/app"
	"github.com/phymach/freesshd/go/internal/platform"
)

// ErrUnsupported is never returned on Windows; it exists for symmetry.
var ErrUnsupported = platform.ErrUnsupported

// IsService reports whether the process runs as a Windows service.
func IsService() (bool, error) { return svc.IsWindowsService() }

type handler struct {
	configPath string
}

// Execute implements svc.Handler.
func (h *handler) Execute(args []string, r <-chan svc.ChangeRequest, s chan<- svc.Status) (bool, uint32) {
	s <- svc.Status{State: svc.StartPending}
	a, err := app.New(h.configPath)
	if err != nil {
		platform.New().EventLog("freeSSHd could not start: " + err.Error())
		return true, 1
	}
	_ = a.Start() // individual failures are logged by the servers
	s <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown | svc.AcceptParamChange}
	for c := range r {
		switch c.Cmd {
		case svc.Interrogate:
			s <- c.CurrentStatus
		case svc.Stop, svc.Shutdown:
			s <- svc.Status{State: svc.StopPending}
			a.Stop()
			return false, 0
		case svc.ParamChange:
			if err := a.Reload(); err != nil {
				a.Log.Write("Could not reload configuration: " + err.Error())
			}
			s <- c.CurrentStatus
		}
	}
	a.Stop()
	return false, 0
}

// Run runs the service control loop until the service is stopped.
func Run(configPath string) error {
	return svc.Run(Name, &handler{configPath: configPath})
}

// Install registers the service (LocalSystem, manual start unless auto)
// with "-config <path>" and the event log source.
func Install(configPath string, auto bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, err = filepath.Abs(exe)
	if err != nil {
		return err
	}
	absCfg, err := filepath.Abs(configPath)
	if err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	if s, err := m.OpenService(Name); err == nil {
		s.Close()
		return fmt.Errorf("service %s already exists", Name)
	}
	start := uint32(mgr.StartManual)
	if auto {
		start = mgr.StartAutomatic
	}
	s, err := m.CreateService(Name, exe, mgr.Config{
		DisplayName: Name,
		Description: "freeSSHd SSH/Telnet server (Go port)",
		StartType:   start,
	}, "-config", absCfg)
	if err != nil {
		return err
	}
	defer s.Close()
	if err := eventlog.InstallAsEventCreate(Name, eventlog.Error|eventlog.Warning|eventlog.Info); err != nil {
		// an already registered source is fine
		if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) && !strings.Contains(err.Error(), "exists") {
			_ = s.Delete()
			return fmt.Errorf("register event source: %w", err)
		}
	}
	return nil
}

// Uninstall stops (if needed) and removes the service and its event source.
func Uninstall() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(Name)
	if err != nil {
		return fmt.Errorf("service %s is not installed: %w", Name, err)
	}
	defer s.Close()
	_, _ = s.Control(svc.Stop)
	if err := s.Delete(); err != nil {
		return err
	}
	_ = eventlog.Remove(Name)
	return nil
}

// Start asks the service manager to start the service.
func Start() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(Name)
	if err != nil {
		return fmt.Errorf("service %s is not installed: %w", Name, err)
	}
	defer s.Close()
	return s.Start()
}

// Stop asks the service manager to stop the service and waits up to 30s.
func Stop() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(Name)
	if err != nil {
		return fmt.Errorf("service %s is not installed: %w", Name, err)
	}
	defer s.Close()
	st, err := s.Control(svc.Stop)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(30 * time.Second)
	for st.State != svc.Stopped {
		if time.Now().After(deadline) {
			return errors.New("timed out waiting for the service to stop")
		}
		time.Sleep(300 * time.Millisecond)
		if st, err = s.Query(); err != nil {
			return err
		}
	}
	return nil
}
