//go:build !windows

package main

import (
	"bytes"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/phymach/freesshd/internal/config"
)

// On Windows a process cannot signal itself, so the foreground loop (Ctrl+C,
// SIGHUP reload) is exercised on Unix; Windows covers it through the real
// binary started by the acceptance tests.

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

func TestRunForegroundReloadAndStop(t *testing.T) {
	ini := writeConfig(t, func(c *config.Config) {
		c.Telnet.Run = 1
		c.Web.WebEnabled = 1
	})
	// While this test runs, the signals must never reach the default
	// handler, which would kill the test binary.
	guard := make(chan os.Signal, 16)
	signal.Notify(guard, syscall.SIGHUP, syscall.SIGTERM)
	defer signal.Stop(guard)

	var out, errOut lockedBuffer
	done := make(chan int, 1)
	go func() { done <- run([]string{"-config", ini, "run"}, &out, &errOut) }()

	waitUntil(t, "the servers to report their addresses", func() bool {
		s := out.String()
		return strings.Contains(s, "SSH server listening on") &&
			strings.Contains(s, "Telnet server listening on") &&
			strings.Contains(s, "Web administration on http://")
	})

	// run() registers its own handler right after printing; keep sending
	// until it answers, because an earlier signal can be lost in that gap
	waitUntil(t, "the configuration to be reloaded", func() bool {
		syscall.Kill(os.Getpid(), syscall.SIGHUP)
		time.Sleep(50 * time.Millisecond)
		return strings.Contains(out.String(), "configuration reloaded")
	})

	time.Sleep(300 * time.Millisecond) // let queued reloads finish before the INI is overwritten

	// a broken INI makes the reload fail; the server keeps running
	if err := os.WriteFile(ini, []byte("[SSH server]\r\nSSHListenPort=70000\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the failed reload to be reported", func() bool {
		syscall.Kill(os.Getpid(), syscall.SIGHUP)
		time.Sleep(50 * time.Millisecond)
		return strings.Contains(errOut.String(), "reload failed")
	})

	for {
		syscall.Kill(os.Getpid(), syscall.SIGTERM)
		select {
		case code := <-done:
			if code != 0 {
				t.Fatalf("exit code %d, stderr: %s", code, errOut.String())
			}
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func TestServiceCommandsAreUnsupportedOnThisPlatform(t *testing.T) {
	ini := newINI(t)
	for _, a := range [][]string{{"service", "install"}, {"service", "install", "-auto"}, {"service", "uninstall"}, {"service", "start"}, {"service", "stop"}} {
		r := cli(t, ini, a...)
		r.expect(t, 1, "", "not supported on this platform")
	}
}
