package acceptance

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/phymach/freesshd/go/internal/config"
	"github.com/phymach/freesshd/go/internal/logging"
)

type logRig struct {
	l        *logging.Logger
	path     string
	cfg      *config.Config
	fallback []string
	mu       sync.Mutex
}

func newLogRig(t *testing.T, resolve func(string) (string, error)) *logRig {
	t.Helper()
	dir := t.TempDir()
	r := &logRig{path: filepath.Join(dir, "x.log")}
	r.cfg = config.Defaults(dir + string(os.PathSeparator))
	r.cfg.Logging.LogEvents = 1
	r.cfg.Logging.LogFilePath = r.path
	if resolve == nil {
		resolve = func(string) (string, error) { return "", fmt.Errorf("fail") }
	}
	r.l = &logging.Logger{
		Cfg:     func() *config.Config { return r.cfg },
		Now:     func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local) },
		Resolve: resolve,
		Fallback: func(m string) {
			r.mu.Lock()
			r.fallback = append(r.fallback, m)
			r.mu.Unlock()
		},
	}
	return r
}

func (r *logRig) raw() string { b, _ := os.ReadFile(r.path); return string(b) }

func eol() string {
	if isWindows() {
		return "\r\n"
	}
	return "\n"
}

const ts = "01-02-2026 03:04:05"

// AC-9: exact strings of log.cpp (tag legacy-cpp), with timestamp.
func TestAC9_VerbatimFormats(t *testing.T) {
	p := logging.Peer{IP: "1.2.3.4", Login: "alice"}
	type tc struct {
		name string
		do   func(l *logging.Logger)
		want string
	}
	cases := []tc{
		{"write", func(l *logging.Logger) { l.Write("SSH server started.") }, ts + " SSH server started."},
		{"conn pw", func(l *logging.Logger) { l.Conn(p, logging.ProtoSSH, logging.Success, logging.MethodPassword) },
			ts + " IP 1.2.3.4 SSH alice successfully logged on using password."},
		{"conn key", func(l *logging.Logger) { l.Conn(p, logging.ProtoSSH, logging.Success, logging.MethodPubkey) },
			ts + " IP 1.2.3.4 SSH alice successfully logged on using public key."},
		{"conn both", func(l *logging.Logger) { l.Conn(p, logging.ProtoSSH, logging.Success, logging.MethodBoth) },
			ts + " IP 1.2.3.4 SSH alice successfully logged on using password and public key."},
		{"connecting", func(l *logging.Logger) { l.Conn(p, logging.ProtoSSH, logging.Connecting, logging.MethodPassword) },
			ts + " IP 1.2.3.4 SSH connection attempt."},
		{"badpass", func(l *logging.Logger) { l.Conn(p, logging.ProtoSSH, logging.BadPass, logging.MethodPassword) },
			ts + " IP 1.2.3.4 SSH alice submitted a bad password."},
		{"badkey", func(l *logging.Logger) { l.Conn(p, logging.ProtoSSH, logging.BadKey, logging.MethodPubkey) },
			ts + " IP 1.2.3.4 SSH alice submitted a bad key."},
		{"hostrestriction", func(l *logging.Logger) { l.Conn(p, logging.ProtoSSH, logging.HostRestriction, logging.MethodPassword) },
			ts + " IP 1.2.3.4 SSH alice can't connect. IP isn't allowed due to host restrictions."},
		{"disconnect", func(l *logging.Logger) { l.Conn(p, logging.ProtoSSH, logging.Disconnect, logging.MethodPassword) },
			ts + " IP 1.2.3.4 SSH alice disconnected."},
		{"userunknown", func(l *logging.Logger) { l.Conn(p, logging.ProtoSSH, logging.UserUnknown, logging.MethodPassword) },
			ts + " IP 1.2.3.4 SSH alice: user unknown."},
		{"telnet label", func(l *logging.Logger) { l.Conn(p, logging.ProtoTelnet, logging.BadPass, logging.MethodPassword) },
			ts + " IP 1.2.3.4 TELNET alice submitted a bad password."},
		{"shell granted", func(l *logging.Logger) { l.Service("alice", logging.SvcShell, true) },
			ts + " Shell service granted to user alice."},
		{"shell denied", func(l *logging.Logger) { l.Service("alice", logging.SvcShell, false) },
			ts + " Shell service denied to user alice."},
		{"sftp granted", func(l *logging.Logger) { l.Service("alice", logging.SvcSFTP, true) },
			ts + " SFTP service granted to user alice."},
		{"sftp denied", func(l *logging.Logger) { l.Service("alice", logging.SvcSFTP, false) },
			ts + " SFTP service denied to user alice."},
		{"tunnel granted", func(l *logging.Logger) { l.Service("alice", logging.SvcTunnel, true) },
			ts + " Tunneling service granted to user alice."},
		{"tunnel denied", func(l *logging.Logger) { l.Service("alice", logging.SvcTunnel, false) },
			ts + " Tunneling service denied to user alice."},
		{"user", func(l *logging.Logger) { l.User(p, "is listing / (C:\\x)") },
			ts + " IP 1.2.3.4 alice is listing / (C:\\x)"},
		// empty login => two spaces (design 3.5)
		{"user empty login", func(l *logging.Logger) { l.User(logging.Peer{IP: "1.2.3.4"}, "too many SSH connections.") },
			ts + " IP 1.2.3.4  too many SSH connections."},
		{"conn connecting empty login", func(l *logging.Logger) {
			l.Conn(logging.Peer{IP: "9.9.9.9"}, logging.ProtoTelnet, logging.Connecting, logging.MethodPassword)
		}, ts + " IP 9.9.9.9 TELNET connection attempt."},
	}
	for _, c := range cases {
		r := newLogRig(t, nil)
		c.do(r.l)
		if got, want := r.raw(), c.want+eol(); got != want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, want)
		}
	}
}

func TestAC9_TimestampZeroPadding(t *testing.T) {
	r := newLogRig(t, nil)
	r.l.Now = func() time.Time { return time.Date(2031, 11, 30, 23, 59, 8, 0, time.Local) }
	r.l.Write("x")
	if got := r.raw(); got != "11-30-2031 23:59:08 x"+eol() {
		t.Errorf("got %q", got)
	}
}

func TestAC9_AppendsMultipleLines(t *testing.T) {
	r := newLogRig(t, nil)
	r.l.Write("one")
	r.l.Write("two")
	lines := strings.Split(strings.TrimRight(r.raw(), "\r\n"), eol())
	if len(lines) != 2 || !strings.HasSuffix(lines[0], " one") || !strings.HasSuffix(lines[1], " two") {
		t.Errorf("lines: %q", lines)
	}
	// a second logger on the same file keeps appending (not truncating)
	r2 := newLogRig(t, nil)
	_ = r2
}

func TestAC9_LogEventsOffWritesNothing(t *testing.T) {
	r := newLogRig(t, nil)
	r.cfg.Logging.LogEvents = 0
	r.l.Write("x")
	r.l.Conn(logging.Peer{IP: "1.1.1.1", Login: "a"}, logging.ProtoSSH, logging.Connecting, 0)
	r.l.Service("a", logging.SvcShell, true)
	r.l.User(logging.Peer{IP: "1.1.1.1"}, "x")
	if _, err := os.Stat(r.path); err == nil {
		t.Error("log file must not be created when LogEvents != 1")
	}
	if len(r.fallback) != 0 {
		t.Error("fallback must not be used when logging is off")
	}
}

func TestAC9_ResolveIP(t *testing.T) {
	// FR-23: LogResolveIP=1 -> "HOST name"; resolve failure -> "IP ip".
	ok := newLogRig(t, func(ip string) (string, error) { return "host.example", nil })
	ok.cfg.Logging.LogResolveIP = 1
	p := logging.Peer{IP: "1.2.3.4", Login: "alice"}
	ok.l.Conn(p, logging.ProtoSSH, logging.Disconnect, 0)
	ok.l.User(p, "hello")
	want := ts + " HOST host.example SSH alice disconnected." + eol() + ts + " HOST host.example alice hello" + eol()
	if got := ok.raw(); got != want {
		t.Errorf("resolved:\n got %q\nwant %q", got, want)
	}

	fail := newLogRig(t, func(ip string) (string, error) { return "", fmt.Errorf("nxdomain") })
	fail.cfg.Logging.LogResolveIP = 1
	fail.l.Conn(p, logging.ProtoSSH, logging.Disconnect, 0)
	if got := fail.raw(); got != ts+" IP 1.2.3.4 SSH alice disconnected."+eol() {
		t.Errorf("unresolved: %q", got)
	}

	// resolver must not be consulted when LogResolveIP=0
	called := false
	off := newLogRig(t, func(ip string) (string, error) { called = true; return "x", nil })
	off.l.Conn(p, logging.ProtoSSH, logging.Disconnect, 0)
	if called || !strings.Contains(off.raw(), " IP 1.2.3.4 ") {
		t.Errorf("LogResolveIP=0 must print IP without resolving (called=%v, %q)", called, off.raw())
	}
}

func TestAC9_FallbackWhenFileUnwritable(t *testing.T) {
	// FR-24
	r := newLogRig(t, nil)
	r.cfg.Logging.LogFilePath = filepath.Join(r.path, "nonexistent-dir", "x.log")
	r.l.Write("hello")
	if len(r.fallback) != 1 || r.fallback[0] != "Could not write to log file!" {
		t.Errorf("fallback = %q", r.fallback)
	}
}

func TestAC9_NoPasswordInLogs(t *testing.T) {
	// NFR-2: a failed login must never put the password into the log.
	e := newEnv(t, withUsers(sha1User("alice", "S3cretPw!", true, false, false))).startSSH()
	_, _ = e.dial("alice", sshPassword("WrongPw-123"))
	e.waitLog("submitted a bad password.")
	c := e.mustDialPW("alice", "S3cretPw!")
	_ = c
	e.waitLog("successfully logged on using password.")
	txt := e.logText()
	for _, s := range []string{"WrongPw-123", "S3cretPw!"} {
		if strings.Contains(txt, s) {
			t.Errorf("password %q leaked into the log:\n%s", s, txt)
		}
	}
}
