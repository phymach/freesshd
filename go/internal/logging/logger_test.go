package logging

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/phymach/freesshd/go/internal/config"
)

func newTestLogger(t *testing.T, resolve int) (*Logger, string, *[]string) {
	dir := t.TempDir()
	path := filepath.Join(dir, "log.txt")
	c := config.Defaults(dir)
	c.Logging.LogEvents = 1
	c.Logging.LogFilePath = path
	c.Logging.LogResolveIP = resolve
	var fb []string
	l := &Logger{
		Cfg:      func() *config.Config { return c },
		Now:      func() time.Time { return time.Date(2026, 3, 4, 5, 6, 7, 0, time.Local) },
		Resolve:  func(ip string) (string, error) { return "host.example", nil },
		Fallback: func(m string) { fb = append(fb, m) },
	}
	return l, path, &fb
}

func lines(t *testing.T, path string) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, s := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func TestFormats(t *testing.T) {
	l, path, _ := newTestLogger(t, 0)
	p := Peer{IP: "1.2.3.4", Login: "bob"}
	l.Write("SSH server started.")
	l.Conn(p, ProtoSSH, Success, MethodPassword)
	l.Conn(p, ProtoSSH, Success, MethodPubkey)
	l.Conn(p, ProtoTelnet, Success, MethodBoth)
	l.Conn(p, ProtoSSH, Connecting, 0)
	l.Conn(p, ProtoSSH, BadPass, 0)
	l.Conn(p, ProtoSSH, BadKey, 0)
	l.Conn(p, ProtoTelnet, HostRestriction, 0)
	l.Conn(p, ProtoSSH, Disconnect, 0)
	l.Conn(p, ProtoSSH, UserUnknown, 0)
	l.Service("bob", SvcShell, true)
	l.Service("bob", SvcSFTP, false)
	l.Service("bob", SvcTunnel, true)
	l.User(p, "is listing / (C:\\x)")
	l.User(Peer{IP: "1.2.3.4"}, "too many SSH connections.")
	ts := "03-04-2026 05:06:07"
	want := []string{
		ts + " SSH server started.",
		ts + " IP 1.2.3.4 SSH bob successfully logged on using password.",
		ts + " IP 1.2.3.4 SSH bob successfully logged on using public key.",
		ts + " IP 1.2.3.4 TELNET bob successfully logged on using password and public key.",
		ts + " IP 1.2.3.4 SSH connection attempt.",
		ts + " IP 1.2.3.4 SSH bob submitted a bad password.",
		ts + " IP 1.2.3.4 SSH bob submitted a bad key.",
		ts + " IP 1.2.3.4 TELNET bob can't connect. IP isn't allowed due to host restrictions.",
		ts + " IP 1.2.3.4 SSH bob disconnected.",
		ts + " IP 1.2.3.4 SSH bob: user unknown.",
		ts + " Shell service granted to user bob.",
		ts + " SFTP service denied to user bob.",
		ts + " Tunneling service granted to user bob.",
		ts + " IP 1.2.3.4 bob is listing / (C:\\x)",
		ts + " IP 1.2.3.4  too many SSH connections.",
	}
	got := lines(t, path)
	if len(got) != len(want) {
		t.Fatalf("got %d lines: %q", len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d:\n got %q\nwant %q", i, got[i], want[i])
		}
	}
}

func TestResolve(t *testing.T) {
	l, path, _ := newTestLogger(t, 1)
	l.Conn(Peer{IP: "1.2.3.4", Login: "a"}, ProtoSSH, Disconnect, 0)
	if g := lines(t, path)[0]; !strings.Contains(g, " HOST host.example SSH a disconnected.") {
		t.Fatalf("got %q", g)
	}
}

func TestDisabledAndFallback(t *testing.T) {
	l, path, fb := newTestLogger(t, 0)
	c := l.Cfg()
	c.Logging.LogEvents = 0
	l.Write("x")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("log written while disabled")
	}
	c.Logging.LogEvents = 1
	c.Logging.LogFilePath = filepath.Join(path, "no", "such", "dir", "f.log")
	l.Write("x")
	if len(*fb) != 1 || (*fb)[0] != "Could not write to log file!" {
		t.Fatalf("fallback: %q", *fb)
	}
}
