package telnetd

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// stuckProc is a shell that ignores Kill: its Wait blocks until release is
// called, which makes the connection handler hang.
type stuckProc struct {
	*fakeProc
	kills atomic.Int32
}

func (p *stuckProc) Kill() error { p.kills.Add(1); return nil }

// release lets the shell exit (what Kill would have done).
func (p *stuckProc) release() { p.fakeProc.finish() }

// coverage FR-10 / AC-9 (a): Stop returns only after the handlers are done.
func TestStopWaitsForShellHandlers(t *testing.T) {
	f := newFixture(t)
	addr := f.start()

	var shells []*client
	for i := 0; i < 2; i++ {
		c := dial(t, addr)
		c.login("alice", "pw")
		c.expect("shell> ")
		shells = append(shells, c)
	}
	idle := dial(t, addr) // still at the login prompt
	idle.expect("login: ")
	f.waitCount(3)

	if err := f.srv.Stop(); err != nil {
		t.Fatal(err)
	}

	// Checked right away, without polling: Stop must not return earlier.
	if n := f.reg.Count(Protocol); n != 0 {
		t.Errorf("registry has %d sessions when Stop returns, want 0", n)
	}
	f.plat.mu.Lock()
	procs := append([]*fakeProc(nil), f.plat.procs...)
	f.plat.mu.Unlock()
	if len(procs) != 2 {
		t.Fatalf("spawned %d shells, want 2", len(procs))
	}
	for i, p := range procs {
		if !p.killed.Load() {
			t.Errorf("shell %d was not killed when Stop returned", i)
		}
		if !p.waited.Load() {
			t.Errorf("shell %d has not been waited for when Stop returned", i)
		}
	}
	// The last log line of a connection is written before Stop returns.
	if got := strings.Count(f.logText(), "disconnected."); got != 3 {
		t.Errorf("%d 'disconnected.' log lines when Stop returned, want 3; log:\n%s", got, f.logText())
	}
	f.noLog("Warning:")
	if !strings.Contains(f.logText(), "Telnet server stopped.") {
		t.Errorf("missing 'Telnet server stopped.'; log:\n%s", f.logText())
	}
	for _, c := range append(shells, idle) {
		if !c.closed(5 * time.Second) {
			t.Error("a client connection is still open after Stop")
		}
	}
}

func TestStopWithoutConnectionsReturnsAtOnce(t *testing.T) {
	f := newFixture(t)
	f.start()
	begin := time.Now()
	if err := f.srv.Stop(); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(begin); d > time.Second {
		t.Errorf("Stop with no connection took %v", d)
	}
	f.noLog("Warning:")
}

// A server can be started again after Stop, and Stop still waits.
func TestStopAfterRestartStillWaits(t *testing.T) {
	f := newFixture(t)
	f.start()
	if err := f.srv.Stop(); err != nil {
		t.Fatal(err)
	}
	addr := f.start()
	c := dial(t, addr)
	c.login("alice", "pw")
	c.expect("shell> ")
	if err := f.srv.Stop(); err != nil {
		t.Fatal(err)
	}
	if n := f.reg.Count(Protocol); n != 0 {
		t.Errorf("registry has %d sessions when the second Stop returns", n)
	}
	if p := f.plat.firstProc(); p == nil || !p.waited.Load() {
		t.Error("shell not waited for when the second Stop returns")
	}
}

// coverage FR-10 / AC-9 (b): a stuck handler delays Stop by the timeout only.
func TestStopTimesOutWhenHandlerIsStuck(t *testing.T) {
	restore := SetStopTimeout(200 * time.Millisecond)
	defer restore()

	f := newFixture(t)
	f.plat.stuck = true
	c := dial(t, f.start())
	c.login("alice", "pw")
	c.expect("shell> ")
	f.waitCount(1)

	p := f.plat.firstProc()
	release := func() { p.finish() }
	// Registered after the fixture cleanup, so it runs before it: the stuck
	// handler is released and finished before the temp dir is removed.
	t.Cleanup(func() {
		release()
		deadline := time.Now().Add(5 * time.Second)
		for f.reg.Count(Protocol) != 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
	})

	begin := time.Now()
	err := f.srv.Stop()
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
	log := f.logText()
	if !strings.Contains(log, "Warning: 1 Telnet connection(s) did not finish within") {
		t.Errorf("missing timeout warning; log:\n%s", log)
	}
	if !strings.Contains(log, "Telnet server stopped.") {
		t.Errorf("a timed out Stop must still log 'Telnet server stopped.'; log:\n%s", log)
	}
	if f.srv.Running() {
		t.Error("server reports running after a timed out Stop")
	}
	if n := f.reg.Count(Protocol); n != 1 {
		t.Errorf("stuck session should still be registered, count = %d", n)
	}

	// Releasing the shell lets the handler finish by itself.
	release()
	f.waitCount(0)
	f.waitLog("disconnected.")
}
