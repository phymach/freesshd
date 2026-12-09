package telnetd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/phymach/freesshd/internal/auth"
	"github.com/phymach/freesshd/internal/config"
	"github.com/phymach/freesshd/internal/logging"
	"github.com/phymach/freesshd/internal/platform"
	"github.com/phymach/freesshd/internal/sessions"
)

// ---------------------------------------------------------------------------
// protocol layer: reader, iacWriter, readLine, bannerText, remoteIP
// ---------------------------------------------------------------------------

func readAll(t *testing.T, raw []byte) (string, *reader) {
	t.Helper()
	r := newReader(bytes.NewReader(raw))
	var out []byte
	for {
		b, err := r.ReadByte()
		if err != nil {
			if err != io.EOF {
				t.Fatalf("ReadByte: %v", err)
			}
			break
		}
		out = append(out, b)
	}
	return string(out), r
}

func TestReaderDecode(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
		want string
	}{
		{"plain", []byte("abc"), "abc"},
		{"IAC IAC is an escaped 0xFF", []byte{'a', cmdIAC, cmdIAC, 'b'}, "a\xffb"},
		{"WILL ECHO is dropped", []byte{cmdIAC, cmdWILL, optEcho, 'x'}, "x"},
		{"WONT is dropped", []byte{cmdIAC, cmdWONT, optSGA, 'x'}, "x"},
		{"DO is dropped", []byte{cmdIAC, cmdDO, optNAWS, 'x'}, "x"},
		{"DONT is dropped", []byte{cmdIAC, cmdDONT, optEcho, 'x'}, "x"},
		{"unknown IAC command NOP is dropped", []byte{cmdIAC, 241, 'x'}, "x"},
		{"CR LF becomes CR", []byte("a\r\nb"), "a\rb"},
		{"CR NUL becomes CR", []byte("a\r\x00b"), "a\rb"},
		{"lone LF is kept", []byte("a\nb"), "a\nb"},
		{"lone CR is kept", []byte("a\rb"), "a\rb"},
		{"CR CR LF keeps two CRs", []byte("a\r\r\nb"), "a\r\rb"},
		{"CR IAC IAC resets the CR state", []byte{'\r', cmdIAC, cmdIAC, '\n'}, "\r\xff\n"},
		{"subnegotiation is dropped", []byte{cmdIAC, cmdSB, 24, 0, 'V', 'T', cmdIAC, cmdSE, 'x'}, "x"},
		{"IAC inside subnegotiation does not end it", []byte{cmdIAC, cmdSB, 24, cmdIAC, cmdIAC, 'a', cmdIAC, cmdSE, 'x'}, "x"},
		{"command split in the middle of the stream", []byte{'a', cmdIAC}, "a"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, _ := readAll(t, c.in)
			if got != c.want {
				t.Errorf("decoded %q, want %q", got, c.want)
			}
		})
	}
}

func TestReaderNAWS(t *testing.T) {
	naws := func(cols, rows int) []byte {
		return []byte{cmdIAC, cmdSB, optNAWS, byte(cols >> 8), byte(cols), byte(rows >> 8), byte(rows), cmdIAC, cmdSE}
	}
	t.Run("default size is 80x24", func(t *testing.T) {
		r := newReader(bytes.NewReader(nil))
		if c, rw := r.size(); c != 80 || rw != 24 {
			t.Errorf("size = %dx%d", c, rw)
		}
	})
	t.Run("size is taken from the subnegotiation", func(t *testing.T) {
		_, r := readAll(t, append(naws(132, 43), 'x'))
		if c, rw := r.size(); c != 132 || rw != 43 {
			t.Errorf("size = %dx%d, want 132x43", c, rw)
		}
	})
	t.Run("sizes above 255 use both bytes", func(t *testing.T) {
		_, r := readAll(t, naws(300, 1000))
		if c, rw := r.size(); c != 300 || rw != 1000 {
			t.Errorf("size = %dx%d, want 300x1000", c, rw)
		}
	})
	t.Run("zero columns or rows are ignored", func(t *testing.T) {
		for _, sz := range [][2]int{{0, 24}, {80, 0}, {0, 0}} {
			_, r := readAll(t, naws(sz[0], sz[1]))
			if c, rw := r.size(); c != 80 || rw != 24 {
				t.Errorf("NAWS %v changed the size to %dx%d", sz, c, rw)
			}
		}
	})
	t.Run("a short NAWS is ignored", func(t *testing.T) {
		_, r := readAll(t, []byte{cmdIAC, cmdSB, optNAWS, 0, 100, cmdIAC, cmdSE})
		if c, rw := r.size(); c != 80 || rw != 24 {
			t.Errorf("size = %dx%d", c, rw)
		}
	})
	t.Run("other options are ignored", func(t *testing.T) {
		_, r := readAll(t, []byte{cmdIAC, cmdSB, 24, 0, 100, 0, 50, cmdIAC, cmdSE})
		if c, rw := r.size(); c != 80 || rw != 24 {
			t.Errorf("size = %dx%d", c, rw)
		}
	})
	t.Run("onResize is called", func(t *testing.T) {
		r := newReader(bytes.NewReader(append(naws(100, 40), naws(90, 30)...)))
		var got [][2]int
		r.onResize = func(c, rw int) { got = append(got, [2]int{c, rw}) }
		io.Copy(io.Discard, r)
		if len(got) != 2 || got[0] != [2]int{100, 40} || got[1] != [2]int{90, 30} {
			t.Errorf("onResize calls = %v", got)
		}
	})
	t.Run("an over-long subnegotiation does not grow without bound", func(t *testing.T) {
		in := []byte{cmdIAC, cmdSB, 24}
		in = append(in, bytes.Repeat([]byte{'z'}, 500)...)
		in = append(in, cmdIAC, cmdSE, 'k')
		got, r := readAll(t, in)
		if got != "k" {
			t.Errorf("decoded %q", got)
		}
		if len(r.sb) > 64 {
			t.Errorf("subnegotiation buffer grew to %d bytes", len(r.sb))
		}
	})
	t.Run("an over-long subnegotiation with IAC IAC stays bounded", func(t *testing.T) {
		in := []byte{cmdIAC, cmdSB, 24}
		for i := 0; i < 100; i++ {
			in = append(in, cmdIAC, cmdIAC)
		}
		in = append(in, cmdIAC, cmdSE, 'k')
		got, r := readAll(t, in)
		if got != "k" || len(r.sb) > 64 {
			t.Errorf("decoded %q, sb=%d", got, len(r.sb))
		}
	})
}

func TestReaderRead(t *testing.T) {
	r := newReader(bytes.NewReader([]byte("hello\r\nworld")))
	if n, err := r.Read(nil); n != 0 || err != nil {
		t.Errorf("Read(empty) = %d, %v", n, err)
	}
	var sb strings.Builder
	buf := make([]byte, 4)
	for {
		n, err := r.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			if err != io.EOF {
				t.Fatal(err)
			}
			break
		}
	}
	if sb.String() != "hello\rworld" {
		t.Errorf("Read decoded %q", sb.String())
	}

	// commands inside buffered data are stripped by the bulk path too
	r = newReader(bytes.NewReader([]byte{'a', cmdIAC, cmdWILL, optEcho, 'b', cmdIAC, cmdIAC, 'c'}))
	big := make([]byte, 64)
	n, err := r.Read(big)
	if err != nil || string(big[:n]) != "ab\xffc" {
		t.Errorf("Read = %q, %v", big[:n], err)
	}
	if _, err := r.Read(big); err != io.EOF {
		t.Errorf("second Read err = %v, want EOF", err)
	}
}

type errWriter struct {
	failAt int // fail the Nth Write (1-based)
	n      int
	buf    bytes.Buffer
}

func (w *errWriter) Write(p []byte) (int, error) {
	w.n++
	if w.n == w.failAt {
		return 0, errors.New("boom")
	}
	return w.buf.Write(p)
}

func TestIACWriter(t *testing.T) {
	cases := []struct {
		in, want []byte
	}{
		{nil, nil},
		{[]byte("abc"), []byte("abc")},
		{[]byte{0xff}, []byte{0xff, 0xff}},
		{[]byte{'a', 0xff, 'b'}, []byte{'a', 0xff, 0xff, 'b'}},
		{[]byte{0xff, 0xff}, []byte{0xff, 0xff, 0xff, 0xff}},
		{[]byte{0xff, 'a', 0xff}, []byte{0xff, 0xff, 'a', 0xff, 0xff}},
	}
	for _, c := range cases {
		var buf bytes.Buffer
		n, err := iacWriter{&buf}.Write(c.in)
		if err != nil || n != len(c.in) {
			t.Errorf("Write(%x) = %d, %v", c.in, n, err)
		}
		if !bytes.Equal(buf.Bytes(), c.want) {
			t.Errorf("Write(%x) produced %x, want %x", c.in, buf.Bytes(), c.want)
		}
	}
	// errors from the underlying writer are reported
	for _, failAt := range []int{1, 2} {
		w := &errWriter{failAt: failAt}
		if _, err := (iacWriter{w}).Write([]byte{'a', 0xff, 'b'}); err == nil {
			t.Errorf("failing write #%d was not reported", failAt)
		}
	}
	w := &errWriter{failAt: 1}
	if _, err := (iacWriter{w}).Write([]byte("plain")); err == nil {
		t.Error("failing final write was not reported")
	}
}

func TestIACWriterRoundTrip(t *testing.T) {
	data := make([]byte, 600)
	for i := range data {
		data[i] = byte(i)
	}
	var buf bytes.Buffer
	if _, err := (iacWriter{&buf}).Write(data); err != nil {
		t.Fatal(err)
	}
	got, _ := readAll(t, buf.Bytes())
	// 0x0d followed by 0x0a collapses to a single CR in the decoder; avoid that by comparing without those
	want := strings.ReplaceAll(string(data), "\r\n", "\r")
	want = strings.ReplaceAll(want, "\r\x00", "\r")
	if got != want {
		t.Errorf("round trip mismatch (%d vs %d bytes)", len(got), len(want))
	}
}

func lineReader(s string) *reader { return newReader(strings.NewReader(s)) }

func TestReadLine(t *testing.T) {
	cases := []struct {
		name, in string
		echo     bool
		want     string
		wantOut  string
		wantErr  bool
	}{
		{"CR ends the line with echo", "abc\r", true, "abc", "abc\r\n", false},
		{"CR LF is one terminator", "abc\r\n", true, "abc", "abc\r\n", false},
		{"LF alone ends the line", "abc\n", true, "abc", "abc\r\n", false},
		{"no echo for passwords", "secret\r", false, "secret", "\r\n", false},
		{"backspace edits with echo", "abx\b\bcd\r", true, "acd", "abx\b \b\b \bcd\r\n", false},
		{"DEL edits too", "ab\x7fc\r", true, "ac", "ab\b \bc\r\n", false},
		{"backspace on an empty line does nothing", "\bab\r", true, "ab", "ab\r\n", false},
		{"backspace is silent without echo", "ab\bc\r", false, "ac", "\r\n", false},
		{"control characters are skipped", "a\x01\x1bb\r", true, "ab", "ab\r\n", false},
		{"empty line", "\r", true, "", "\r\n", false},
		{"EOF before the line ends", "abc", true, "", "abc", true},
		{"immediate EOF", "", true, "", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out bytes.Buffer
			got, err := readLine(lineReader(c.in), &out, c.echo)
			if (err != nil) != c.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, c.wantErr)
			}
			if got != c.want {
				t.Errorf("line = %q, want %q", got, c.want)
			}
			if out.String() != c.wantOut {
				t.Errorf("echo = %q, want %q", out.String(), c.wantOut)
			}
		})
	}
}

func TestReadLineLimit(t *testing.T) {
	in := strings.Repeat("x", 400) + "\r"
	got, err := readLine(lineReader(in), io.Discard, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 256 {
		t.Errorf("line length = %d, want it capped at 256", len(got))
	}
}

func TestBannerText(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "banner.txt")
	if err := os.WriteFile(file, []byte("from file\r\nline two"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ name, in, want string }{
		{"empty", "", ""},
		{"text gets a CRLF", "hello", "hello\r\n"},
		{"trailing LF", "hello\n", "hello\r\n"},
		{"multi line", "a\nb\n", "a\r\nb\r\n"},
		{"existing CRLF is not doubled", "a\r\nb\r\n", "a\r\nb\r\n"},
		{"file content", file, "from file\r\nline two\r\n"},
		{"a directory is plain text", dir, dir + "\r\n"},
		{"missing file is plain text", filepath.Join(dir, "none.txt"), filepath.Join(dir, "none.txt") + "\r\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := bannerText(c.in); got != c.want {
				t.Errorf("bannerText(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

type strAddr string

func (a strAddr) Network() string { return "test" }
func (a strAddr) String() string  { return string(a) }

func TestRemoteIP(t *testing.T) {
	if got := remoteIP(&net.TCPAddr{IP: net.ParseIP("10.1.2.3"), Port: 99}); got != "10.1.2.3" {
		t.Errorf("TCPAddr: %q", got)
	}
	if got := remoteIP(strAddr("192.0.2.9:4000")); got != "192.0.2.9" {
		t.Errorf("host:port: %q", got)
	}
	if got := remoteIP(strAddr("pipe")); got != "pipe" {
		t.Errorf("no port: %q", got)
	}
}

// ---------------------------------------------------------------------------
// idleConn
// ---------------------------------------------------------------------------

func TestIdleConnClosesAfterTimeout(t *testing.T) {
	t.Parallel()
	a, b := net.Pipe()
	defer b.Close()
	ic := newIdleConn(a, func() int { return 1 })
	defer ic.Close()
	start := time.Now()
	buf := make([]byte, 1)
	_, err := b.Read(buf) // the idle goroutine closes a; b sees EOF
	if err == nil {
		t.Fatal("expected the connection to be closed")
	}
	if d := time.Since(start); d > 4*time.Second {
		t.Errorf("took %v to time out a 1 second limit", d)
	}
}

func TestIdleConnActivityKeepsItOpen(t *testing.T) {
	t.Parallel()
	a, b := net.Pipe()
	defer b.Close()
	ic := newIdleConn(a, func() int { return 2 })
	defer ic.Close()
	go io.Copy(io.Discard, b)
	// write for 3 seconds, longer than the timeout
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := ic.Write([]byte("x")); err != nil {
			t.Fatalf("connection closed despite activity: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func TestIdleConnZeroTimeoutNeverCloses(t *testing.T) {
	t.Parallel()
	a, b := net.Pipe()
	defer b.Close()
	ic := newIdleConn(a, func() int { return 0 })
	got := make(chan error, 1)
	go func() { _, err := b.Read(make([]byte, 1)); got <- err }()
	select {
	case err := <-got:
		t.Fatalf("closed with timeout 0: %v", err)
	case <-time.After(1500 * time.Millisecond):
	}
	ic.Close()
	ic.Close() // idempotent
}

func TestIdleConnReadRefreshes(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	ic := newIdleConn(a, func() int { return 2 })
	defer ic.Close()
	before := ic.last.Load()
	time.Sleep(20 * time.Millisecond)
	go b.Write([]byte("y"))
	buf := make([]byte, 1)
	if n, err := ic.Read(buf); n != 1 || err != nil {
		t.Fatalf("Read = %d, %v", n, err)
	}
	if ic.last.Load() <= before {
		t.Error("Read did not refresh the activity time")
	}
}

// ---------------------------------------------------------------------------
// server harness
// ---------------------------------------------------------------------------

// fakeProc is an in-memory shell: every input line is answered with
// "got:<line>\r\n"; the line "exit" ends the process; "ff" makes it print 0xFF.
type fakeProc struct {
	inR  *io.PipeReader
	inW  *io.PipeWriter
	outR *io.PipeReader
	outW *io.PipeWriter

	exitOnce sync.Once
	exited   chan struct{}
	killed   atomic.Bool
	waited   atomic.Bool // Wait has returned

	mu      sync.Mutex
	resizes [][2]int
	gotIn   bytes.Buffer
}

func newFakeProc() *fakeProc {
	p := &fakeProc{exited: make(chan struct{})}
	p.inR, p.inW = io.Pipe()
	p.outR, p.outW = io.Pipe()
	go p.run()
	return p
}

func (p *fakeProc) finish() {
	p.exitOnce.Do(func() {
		close(p.exited)
		p.outW.Close()
		p.inR.Close()
	})
}

func (p *fakeProc) run() {
	p.outW.Write([]byte("shell> "))
	var line []byte
	b := make([]byte, 1)
	for {
		if _, err := p.inR.Read(b); err != nil {
			return
		}
		p.mu.Lock()
		p.gotIn.WriteByte(b[0])
		p.mu.Unlock()
		if b[0] != '\r' && b[0] != '\n' {
			line = append(line, b[0])
			continue
		}
		switch s := string(line); s {
		case "exit":
			p.outW.Write([]byte("bye\r\n"))
			p.finish()
			return
		case "ff":
			p.outW.Write([]byte{'<', 0xff, '>', '\r', '\n'})
		default:
			fmt.Fprintf(p.outW, "got:%s\r\n", s)
		}
		line = line[:0]
	}
}

func (p *fakeProc) Stdin() io.WriteCloser { return p.inW }
func (p *fakeProc) Stdout() io.Reader     { return p.outR }
func (p *fakeProc) Stderr() io.Reader     { return nil }
func (p *fakeProc) Resize(c, r int) error {
	p.mu.Lock()
	p.resizes = append(p.resizes, [2]int{c, r})
	p.mu.Unlock()
	return nil
}
func (p *fakeProc) Wait() (int, error) { <-p.exited; p.waited.Store(true); return 0, nil }
func (p *fakeProc) Kill() error        { p.killed.Store(true); p.finish(); return nil }
func (p *fakeProc) resizeList() [][2]int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([][2]int(nil), p.resizes...)
}

// testPlatform is a platform.Fake whose Spawn starts a fakeProc.
type testPlatform struct {
	*platform.Fake
	mu       sync.Mutex
	specs    []platform.ProcessSpec
	procs    []*fakeProc
	spawnErr error // returned with a nil process when set
	fellBack bool  // return ErrFellBack together with a process
	stuck    bool  // processes ignore Kill until released (see stuckProc)
}

func (p *testPlatform) Spawn(spec platform.ProcessSpec) (platform.Process, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.specs = append(p.specs, spec)
	if p.spawnErr != nil {
		return nil, p.spawnErr
	}
	fp := newFakeProc()
	p.procs = append(p.procs, fp)
	if p.fellBack {
		return fp, fmt.Errorf("denied: %w", platform.ErrFellBack)
	}
	if p.stuck {
		return &stuckProc{fakeProc: fp}, nil
	}
	return fp, nil
}

func (p *testPlatform) firstSpec() (platform.ProcessSpec, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.specs) == 0 {
		return platform.ProcessSpec{}, false
	}
	return p.specs[0], true
}

func (p *testPlatform) firstProc() *fakeProc {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.procs) == 0 {
		return nil
	}
	return p.procs[0]
}

type fixture struct {
	t    *testing.T
	cfg  *config.Config
	log  string
	reg  *sessions.Registry
	plat *testPlatform
	srv  *Server
}

func sha1User(name, pw string, shell bool) config.User {
	u := config.User{Name: name, Auth: config.AuthSHA1, Shell: shell}
	u.SetPassword(pw)
	return u
}

// newFixture builds a stopped server on 127.0.0.1:0 with alice/pw (shell) and
// bob/pw (no shell).
func newFixture(t *testing.T, opts ...func(*config.Config)) *fixture {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Defaults(dir)
	cfg.Telnet.ListenAddress = "127.0.0.1"
	cfg.Telnet.ListenPort = 0
	cfg.Telnet.CMD = "fake-shell"
	cfg.Logging.LogEvents = 1
	cfg.Logging.LogFilePath = filepath.Join(dir, "test.log")
	cfg.SFTP.HomePath = dir
	cfg.Users = []config.User{sha1User("alice", "pw", true), sha1User("bob", "pw", false)}
	for _, o := range opts {
		o(cfg)
	}
	f := &fixture{t: t, cfg: cfg, log: cfg.Logging.LogFilePath, reg: sessions.NewRegistry()}
	f.plat = &testPlatform{Fake: &platform.Fake{Users: map[string]string{}, Profiles: map[string]string{}}}
	get := func() *config.Config { return cfg }
	lg := &logging.Logger{
		Cfg:      get,
		Resolve:  func(string) (string, error) { return "", errors.New("no resolver") },
		Fallback: func(string) {},
	}
	f.srv = New(Deps{
		Cfg:      get,
		Log:      lg,
		Sessions: f.reg,
		Auth:     &auth.Authenticator{Cfg: get, P: f.plat},
		P:        f.plat,
	})
	t.Cleanup(func() {
		f.srv.Stop()
		// Stop waits for the connection handlers (coverage FR-10), so nothing
		// may still be registered, or writing to the log in the temp dir.
		if n := f.reg.Count(Protocol); n != 0 {
			t.Errorf("%d Telnet session(s) still registered after Stop", n)
		}
	})
	return f
}

func (f *fixture) start() string {
	f.t.Helper()
	if err := f.srv.Start(); err != nil {
		f.t.Fatalf("Start: %v", err)
	}
	return f.srv.Addr().String()
}

func (f *fixture) logText() string {
	b, _ := os.ReadFile(f.log)
	return string(b)
}

func (f *fixture) waitLog(sub string) {
	f.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(f.logText(), sub) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	f.t.Fatalf("log never contained %q; log:\n%s", sub, f.logText())
}

func (f *fixture) noLog(sub string) {
	f.t.Helper()
	if strings.Contains(f.logText(), sub) {
		f.t.Fatalf("log unexpectedly contains %q; log:\n%s", sub, f.logText())
	}
}

func (f *fixture) waitCount(n int) {
	f.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if f.reg.Count(Protocol) == n {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	f.t.Fatalf("session count never reached %d (now %d)", n, f.reg.Count(Protocol))
}

// client is a raw telnet client keeping every byte it receives.
type client struct {
	t    *testing.T
	conn net.Conn
	mu   sync.Mutex
	raw  bytes.Buffer
	eof  chan struct{}
}

func dial(t *testing.T, addr string) *client {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	cl := &client{t: t, conn: c, eof: make(chan struct{})}
	t.Cleanup(func() { c.Close() })
	go func() {
		defer close(cl.eof)
		b := make([]byte, 4096)
		for {
			n, err := c.Read(b)
			cl.mu.Lock()
			cl.raw.Write(b[:n])
			cl.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	return cl
}

func (c *client) rawBytes() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.raw.Bytes()...)
}

// text returns the received bytes without telnet commands (IAC IAC -> 0xFF).
func (c *client) text() string {
	raw := c.rawBytes()
	var out []byte
	for i := 0; i < len(raw); i++ {
		if raw[i] != cmdIAC {
			out = append(out, raw[i])
			continue
		}
		if i+1 >= len(raw) {
			break
		}
		i++
		switch raw[i] {
		case cmdIAC:
			out = append(out, cmdIAC)
		case cmdWILL, cmdWONT, cmdDO, cmdDONT:
			i++
		case cmdSB:
			for i+1 < len(raw) && !(raw[i] == cmdIAC && raw[i+1] == cmdSE) {
				i++
			}
			i++
		}
	}
	return string(out)
}

func (c *client) expect(sub string) {
	c.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(c.text(), sub) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	c.t.Fatalf("never received %q; got %q", sub, c.text())
}

func (c *client) send(s string) {
	c.t.Helper()
	if _, err := io.WriteString(c.conn, s); err != nil {
		c.t.Fatalf("send: %v", err)
	}
}

func (c *client) sendRaw(b ...byte) {
	c.t.Helper()
	if _, err := c.conn.Write(b); err != nil {
		c.t.Fatalf("sendRaw: %v", err)
	}
}

func (c *client) closed(d time.Duration) bool {
	select {
	case <-c.eof:
		return true
	case <-time.After(d):
		return false
	}
}

// login runs the login dialogue up to (and including) sending the password.
func (c *client) login(user, pw string) {
	c.t.Helper()
	c.expect("login: ")
	c.send(user + "\r\n")
	c.expect("password: ")
	c.send(pw + "\r\n")
}

// ---------------------------------------------------------------------------
// server lifecycle
// ---------------------------------------------------------------------------

func TestServerStartStop(t *testing.T) {
	f := newFixture(t)
	if f.srv.Running() || f.srv.Addr() != nil {
		t.Fatal("a new server must be stopped with no address")
	}
	if err := f.srv.Stop(); err != nil {
		t.Errorf("Stop on a stopped server: %v", err)
	}
	addr := f.start()
	if !f.srv.Running() {
		t.Error("Running = false after Start")
	}
	if tcp, ok := f.srv.Addr().(*net.TCPAddr); !ok || tcp.Port == 0 {
		t.Errorf("Addr = %v, want a real port chosen by the OS", f.srv.Addr())
	}
	if err := f.srv.Start(); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Errorf("second Start err = %v", err)
	}
	f.waitLog("Telnet server started.")

	if err := f.srv.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if f.srv.Running() || f.srv.Addr() != nil {
		t.Error("server still running after Stop")
	}
	f.waitLog("Telnet server stopped.")
	if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		c.Close()
		t.Error("the port still accepts connections after Stop")
	}

	// it can be started again
	f.start()
	if !f.srv.Running() {
		t.Error("restart failed")
	}
}

func TestServerStartFailsWhenPortIsBusy(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	f := newFixture(t, func(c *config.Config) { c.Telnet.ListenPort = busy.Addr().(*net.TCPAddr).Port })
	if err := f.srv.Start(); err == nil {
		t.Fatal("Start must fail when the port is in use")
	}
	if f.srv.Running() {
		t.Error("Running must be false after a failed Start")
	}
	f.waitLog("Error in starting telnet server:")
}

func TestServerStartRejectsBadAddress(t *testing.T) {
	f := newFixture(t, func(c *config.Config) { c.Telnet.ListenAddress = "203.0.113.1" })
	if err := f.srv.Start(); err == nil {
		t.Fatal("Start must fail for an invalid listen address")
	}
}

func TestStopClosesAllConnections(t *testing.T) {
	f := newFixture(t)
	addr := f.start()
	c1, c2 := dial(t, addr), dial(t, addr)
	c1.expect("login: ")
	c2.expect("login: ")
	f.waitCount(2)
	if err := f.srv.Stop(); err != nil {
		t.Fatal(err)
	}
	if !c1.closed(5*time.Second) || !c2.closed(5*time.Second) {
		t.Fatal("Stop must close live connections")
	}
	f.waitCount(0)
	f.waitLog("TELNET  disconnected.")
}

func TestStopClosesLoggedInSession(t *testing.T) {
	f := newFixture(t)
	c := dial(t, f.start())
	c.login("alice", "pw")
	c.expect("shell> ")
	if err := f.srv.Stop(); err != nil {
		t.Fatal(err)
	}
	if !c.closed(5 * time.Second) {
		t.Fatal("Stop must close a connection with a running shell")
	}
	f.waitCount(0)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !f.plat.firstProc().killed.Load() {
		time.Sleep(10 * time.Millisecond)
	}
	if !f.plat.firstProc().killed.Load() {
		t.Error("the shell process was not killed when the session ended")
	}
}

// ---------------------------------------------------------------------------
// negotiation, banner, prompts
// ---------------------------------------------------------------------------

func TestNegotiationAndPrompt(t *testing.T) {
	f := newFixture(t)
	c := dial(t, f.start())
	c.expect("login: ")
	raw := c.rawBytes()
	if !bytes.HasPrefix(raw, negotiation) {
		t.Errorf("connection must start with the option negotiation; got %x", raw)
	}
	want := []byte{cmdIAC, cmdWILL, optEcho, cmdIAC, cmdWILL, optSGA, cmdIAC, cmdDO, optNAWS}
	if !bytes.Equal(negotiation, want) {
		t.Errorf("negotiation = %x, want %x", negotiation, want)
	}
	f.waitLog("TELNET connection attempt.")
}

func TestClientNegotiationRepliesAreIgnored(t *testing.T) {
	f := newFixture(t)
	c := dial(t, f.start())
	c.expect("login: ")
	// reply like a real client: DO ECHO, DO SGA, WILL NAWS + window size, then log in
	c.sendRaw(cmdIAC, cmdDO, optEcho, cmdIAC, cmdDO, optSGA, cmdIAC, cmdWILL, optNAWS)
	c.sendRaw(cmdIAC, cmdSB, optNAWS, 0, 120, 0, 40, cmdIAC, cmdSE)
	c.send("alice\r\n")
	c.expect("password: ")
	c.send("pw\r\n")
	c.expect("shell> ")
	spec, ok := f.plat.firstSpec()
	if !ok {
		t.Fatal("no process spawned")
	}
	if spec.PTY == nil || spec.PTY.Cols != 120 || spec.PTY.Rows != 40 {
		t.Errorf("PTY = %+v, want 120x40 from NAWS", spec.PTY)
	}
	// the server must not answer the client's WILL/DO (that would loop)
	if after := bytes.TrimPrefix(c.rawBytes(), negotiation); bytes.Contains(after, []byte{cmdIAC, cmdDO}) || bytes.Contains(after, []byte{cmdIAC, cmdWILL}) {
		t.Errorf("server answered the client's negotiation: %x", after)
	}
}

func TestBannerShownBeforeLogin(t *testing.T) {
	f := newFixture(t, func(c *config.Config) { c.Telnet.Banner = "Welcome to the test\nsecond line" })
	c := dial(t, f.start())
	c.expect("login: ")
	txt := c.text()
	bi, li := strings.Index(txt, "Welcome to the test\r\nsecond line\r\n"), strings.Index(txt, "login: ")
	if bi < 0 || bi > li {
		t.Errorf("banner must precede the login prompt; got %q", txt)
	}
}

func TestBannerFromFile(t *testing.T) {
	dir := t.TempDir()
	banner := filepath.Join(dir, "b.txt")
	os.WriteFile(banner, []byte("FILE-BANNER"), 0o644)
	f := newFixture(t, func(c *config.Config) { c.Telnet.Banner = banner })
	c := dial(t, f.start())
	c.expect("FILE-BANNER\r\n")
}

// ---------------------------------------------------------------------------
// login flows
// ---------------------------------------------------------------------------

func TestLoginSuccess(t *testing.T) {
	f := newFixture(t)
	c := dial(t, f.start())
	c.login("alice", "pw")
	c.expect("shell> ")
	f.waitLog("TELNET alice successfully logged on using password.")
	f.waitLog("TELNET connection attempt.")

	var info *sessions.Info
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && info == nil {
		for _, i := range f.reg.List() {
			if i.User == "alice" && len(i.Services) == 1 {
				i := i
				info = &i
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if info == nil {
		t.Fatalf("no registry entry for alice: %+v", f.reg.List())
	}
	if info.Protocol != Protocol || info.Services[0] != "shell" || info.RemoteAddr == "" {
		t.Errorf("registry entry = %+v", *info)
	}
	// the password is not echoed, the user name is
	txt := c.text()
	if strings.Contains(txt, "pw\r") {
		t.Errorf("password was echoed: %q", txt)
	}
	if !strings.Contains(txt, "login: alice\r\n") {
		t.Errorf("user name was not echoed: %q", txt)
	}
}

func TestLoginUsernameIsCaseInsensitive(t *testing.T) {
	f := newFixture(t)
	c := dial(t, f.start())
	c.login("ALICE", "pw")
	f.waitLog("successfully logged on using password.")
	c.expect("shell> ")
}

func (c *client) expectCount(sub string, n int) {
	c.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Count(c.text(), sub) >= n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	c.t.Fatalf("saw %q only %d times, want %d; got %q", sub, strings.Count(c.text(), sub), n, c.text())
}

func TestLoginBadPasswordThreeAttempts(t *testing.T) {
	f := newFixture(t)
	c := dial(t, f.start())
	for i := 1; i <= maxLoginAttempts; i++ {
		c.expectCount("login: ", i)
		c.send("alice\r\n")
		c.expectCount("password: ", i)
		c.send("WRONG\r\n")
		c.expectCount("Login incorrect.", i)
	}
	if !c.closed(5 * time.Second) {
		t.Fatal("the server must hang up after three failed attempts")
	}
	if n := strings.Count(f.logText(), "TELNET alice submitted a bad password."); n != 3 {
		t.Errorf("bad password logged %d times, want 3; log:\n%s", n, f.logText())
	}
	if n := strings.Count(c.text(), "login: "); n != 3 {
		t.Errorf("login prompt shown %d times, want 3", n)
	}
	f.noLog("successfully logged on")
	f.waitLog("TELNET alice disconnected.")
	f.waitCount(0)
}

func TestLoginRecoversAfterOneBadPassword(t *testing.T) {
	f := newFixture(t)
	c := dial(t, f.start())
	c.login("alice", "WRONG")
	c.expect("Login incorrect.")
	c.expectCount("login: ", 2)
	c.send("alice\r\n")
	c.expectCount("password: ", 2)
	c.send("pw\r\n")
	c.expect("shell> ")
	f.waitLog("TELNET alice successfully logged on using password.")
}

func TestLoginUnknownUser(t *testing.T) {
	f := newFixture(t)
	c := dial(t, f.start())
	c.login("nobody", "pw")
	c.expect("Login incorrect.")
	f.waitLog("TELNET nobody: user unknown.")
	f.noLog("successfully logged on")
}

func TestLoginPubkeyOnlyUser(t *testing.T) {
	f := newFixture(t, func(c *config.Config) {
		c.Users = append(c.Users, config.User{Name: "carol", Auth: config.AuthPubkeyOnly, Shell: true})
	})
	c := dial(t, f.start())
	c.login("carol", "anything")
	c.expect("Login incorrect.")
	f.waitLog("carol public key authentication only (not supported by Telnet).")
	f.noLog("successfully logged on")
}

func TestLoginUserWithoutShell(t *testing.T) {
	f := newFixture(t)
	c := dial(t, f.start())
	c.login("bob", "pw")
	f.waitLog("bob  doesn't have shell access.") // the original message has a leading space
	f.noLog("successfully logged on")
	if !c.closed(5 * time.Second) {
		t.Error("a user without shell access must be disconnected")
	}
	if _, ok := f.plat.firstSpec(); ok {
		t.Error("no process may be started for a user without shell access")
	}
	f.waitLog("TELNET bob disconnected.")
	f.waitCount(0)
}

func TestLoginNTUser(t *testing.T) {
	f := newFixture(t, func(c *config.Config) {
		c.Users = append(c.Users, config.User{Name: "ntuser", Auth: config.AuthNT, Domain: "CORP", Shell: true})
	})
	f.plat.Users[`CORP\ntuser`] = "ntpw"

	// wrong Windows password
	c := dial(t, f.start())
	c.login("ntuser", "nope")
	c.expect("Login incorrect.")
	f.waitLog("TELNET ntuser submitted a bad password.")
	c.conn.Close()

	// correct password: the process gets the logon token
	c = dial(t, f.srv.Addr().String())
	c.login("ntuser", "ntpw")
	c.expect("shell> ")
	f.waitLog("TELNET ntuser successfully logged on using password.")
	spec, ok := f.plat.firstSpec()
	if !ok {
		t.Fatal("no process spawned")
	}
	if spec.Token == nil {
		t.Error("an NT user's shell must be started with the logon token")
	}
}

func TestSHA1UserShellGetsNoToken(t *testing.T) {
	f := newFixture(t)
	c := dial(t, f.start())
	c.login("alice", "pw")
	c.expect("shell> ")
	spec, _ := f.plat.firstSpec()
	if spec.Token != nil {
		t.Error("a SHA1 user's shell must not carry a token")
	}
	if spec.CommandLine != "fake-shell" {
		t.Errorf("CommandLine = %q, want the configured TelnetCMD", spec.CommandLine)
	}
	if spec.PTY == nil || spec.PTY.Term != "vt100" || spec.PTY.Cols != 80 || spec.PTY.Rows != 24 {
		t.Errorf("PTY = %+v, want vt100 80x24", spec.PTY)
	}
}

func TestDisconnectBeforeLogin(t *testing.T) {
	f := newFixture(t)
	c := dial(t, f.start())
	c.expect("login: ")
	c.conn.Close()
	f.waitLog("TELNET  disconnected.")
	f.waitCount(0)
}

func TestDisconnectAfterUserName(t *testing.T) {
	f := newFixture(t)
	c := dial(t, f.start())
	c.expect("login: ")
	c.send("alice\r\n")
	c.expect("password: ")
	c.conn.Close()
	f.waitLog("TELNET  disconnected.")
	f.waitCount(0)
}

// ---------------------------------------------------------------------------
// admission
// ---------------------------------------------------------------------------

func TestMaxConnections(t *testing.T) {
	f := newFixture(t, func(c *config.Config) { c.Telnet.MaxConnections = 2 })
	addr := f.start()
	c1, c2 := dial(t, addr), dial(t, addr)
	c1.expect("login: ")
	c2.expect("login: ")
	f.waitCount(2)

	c3 := dial(t, addr)
	if !c3.closed(5 * time.Second) {
		t.Fatal("the third connection must be refused")
	}
	if strings.Contains(c3.text(), "login:") {
		t.Errorf("a refused connection got a prompt: %q", c3.text())
	}
	f.waitLog("too many Telnet connections.")

	// a slot frees up when a client leaves
	c1.conn.Close()
	f.waitCount(1)
	c4 := dial(t, addr)
	c4.expect("login: ")
}

func TestMaxConnectionsZeroIsUnlimited(t *testing.T) {
	f := newFixture(t, func(c *config.Config) { c.Telnet.MaxConnections = 0 })
	addr := f.start()
	for i := 0; i < 6; i++ {
		dial(t, addr).expect("login: ")
	}
	f.waitCount(6)
}

func TestHostRestrictionDeny(t *testing.T) {
	f := newFixture(t, func(c *config.Config) {
		c.Access.HostRestrictions = []string{"127.*"}
		c.Access.HostRestrictionsAllow = 0
	})
	c := dial(t, f.start())
	if !c.closed(5 * time.Second) {
		t.Fatal("a denied host must be disconnected")
	}
	if strings.Contains(c.text(), "login:") {
		t.Errorf("denied host got a prompt: %q", c.text())
	}
	f.waitLog("TELNET  can't connect. IP isn't allowed due to host restrictions.")
	if f.reg.Count(Protocol) != 0 {
		t.Error("a denied connection must not be registered")
	}
}

func TestHostRestrictionAllowList(t *testing.T) {
	f := newFixture(t, func(c *config.Config) {
		c.Access.HostRestrictions = []string{"127.*"}
		c.Access.HostRestrictionsAllow = 1
	})
	dial(t, f.start()).expect("login: ")

	g := newFixture(t, func(c *config.Config) {
		c.Access.HostRestrictions = []string{"10.*"}
		c.Access.HostRestrictionsAllow = 1
	})
	c := dial(t, g.start())
	if !c.closed(5 * time.Second) {
		t.Fatal("a host that is not on the allow list must be disconnected")
	}
	g.waitLog("can't connect. IP isn't allowed due to host restrictions.")
}

func TestIdleTimeoutDisconnectsAtPrompt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, func(c *config.Config) { c.Telnet.Timeout = 1 })
	c := dial(t, f.start())
	c.expect("login: ")
	start := time.Now()
	if !c.closed(5 * time.Second) {
		t.Fatal("an idle connection must be closed after TelnetTimeout")
	}
	if d := time.Since(start); d < 900*time.Millisecond {
		t.Errorf("closed after only %v with a 1 second timeout", d)
	}
	f.waitLog("TELNET  disconnected.")
	f.waitCount(0)
}

func TestIdleTimeoutDisconnectsShell(t *testing.T) {
	t.Parallel()
	f := newFixture(t, func(c *config.Config) { c.Telnet.Timeout = 1 })
	c := dial(t, f.start())
	c.login("alice", "pw")
	c.expect("shell> ")
	if !c.closed(5 * time.Second) {
		t.Fatal("an idle shell session must be closed after TelnetTimeout")
	}
	f.waitLog("TELNET alice disconnected.")
	f.waitCount(0)
	if !f.plat.firstProc().killed.Load() {
		t.Error("the shell must be killed when the connection times out")
	}
}

func TestNoTimeoutByDefault(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := dial(t, f.start())
	c.expect("login: ")
	if c.closed(1500 * time.Millisecond) {
		t.Fatal("with TelnetTimeout=0 an idle connection must stay open")
	}
}

// ---------------------------------------------------------------------------
// shell session
// ---------------------------------------------------------------------------

func TestShellEchoAndExit(t *testing.T) {
	f := newFixture(t)
	c := dial(t, f.start())
	c.login("alice", "pw")
	c.expect("shell> ")
	c.send("hello\r\n")
	c.expect("got:hello\r\n")
	// 0xFF in the output must be doubled on the wire
	c.send("ff\r\n")
	c.expect("<\xff>")
	if !bytes.Contains(c.rawBytes(), []byte{'<', 0xff, 0xff, '>'}) {
		t.Errorf("0xFF in shell output was not escaped: %x", c.rawBytes())
	}
	// 0xFF typed by the client (IAC IAC) reaches the shell as one byte
	c.sendRaw('a', cmdIAC, cmdIAC, 'b', '\r', '\n')
	c.expect("got:a\xffb\r\n")

	c.send("exit\r\n")
	c.expect("bye\r\n")
	if !c.closed(8 * time.Second) {
		t.Fatal("the server must hang up after the shell exits")
	}
	f.waitLog("TELNET alice disconnected.")
	f.waitCount(0)
}

func TestShellReceivesCRWithoutLF(t *testing.T) {
	f := newFixture(t)
	c := dial(t, f.start())
	c.login("alice", "pw")
	c.expect("shell> ")
	c.send("x\r\x00")
	c.expect("got:x\r\n")
	p := f.plat.firstProc()
	p.mu.Lock()
	in := p.gotIn.String()
	p.mu.Unlock()
	if in != "x\r" {
		t.Errorf("shell input = %q, want CR NUL collapsed to CR", in)
	}
}

func TestShellClientDisconnectKillsProcess(t *testing.T) {
	f := newFixture(t)
	c := dial(t, f.start())
	c.login("alice", "pw")
	c.expect("shell> ")
	c.conn.Close()
	f.waitLog("TELNET alice disconnected.")
	f.waitCount(0)
	if !f.plat.firstProc().killed.Load() {
		t.Error("the shell was not killed after the client went away")
	}
}

func TestShellWindowResize(t *testing.T) {
	f := newFixture(t)
	c := dial(t, f.start())
	c.login("alice", "pw")
	c.expect("shell> ")
	c.sendRaw(cmdIAC, cmdSB, optNAWS, 0, 132, 0, 50, cmdIAC, cmdSE)
	p := f.plat.firstProc()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(p.resizeList()) == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	got := p.resizeList()
	if len(got) != 1 || got[0] != [2]int{132, 50} {
		t.Errorf("Resize calls = %v, want [[132 50]]", got)
	}
}

func TestShellStartFailure(t *testing.T) {
	f := newFixture(t)
	f.plat.spawnErr = errors.New("no such shell")
	c := dial(t, f.start())
	c.login("alice", "pw")
	f.waitLog("Could not start shell for user alice: no such shell")
	if !c.closed(5 * time.Second) {
		t.Error("the connection must be closed when the shell cannot start")
	}
	f.waitLog("TELNET alice disconnected.")
	f.waitCount(0)
}

func TestShellFallbackWarning(t *testing.T) {
	f := newFixture(t)
	f.plat.fellBack = true
	c := dial(t, f.start())
	c.login("alice", "pw")
	c.expect("shell> ")
	f.waitLog("Warning: cannot start process as alice (not running as SYSTEM); using service account.")
}

func TestShellWorkingDirectory(t *testing.T) {
	home := t.TempDir()
	f := newFixture(t, func(c *config.Config) { c.SFTP.HomePath = "$HOME" })
	f.plat.Profiles["alice"] = home
	c := dial(t, f.start())
	c.login("alice", "pw")
	c.expect("shell> ")
	spec, _ := f.plat.firstSpec()
	if spec.Dir != home {
		t.Errorf("Dir = %q, want the profile directory %q", spec.Dir, home)
	}
}

func TestShellWorkingDirectoryMissing(t *testing.T) {
	f := newFixture(t, func(c *config.Config) { c.SFTP.HomePath = filepath.Join(c.BaseDir, "does-not-exist") })
	c := dial(t, f.start())
	c.login("alice", "pw")
	c.expect("shell> ")
	if spec, _ := f.plat.firstSpec(); spec.Dir != "" {
		t.Errorf("Dir = %q, want it left empty for a missing home", spec.Dir)
	}
}

func TestShellWorkingDirectoryUnknownProfile(t *testing.T) {
	f := newFixture(t, func(c *config.Config) { c.SFTP.HomePath = "$HOME" })
	c := dial(t, f.start())
	c.login("alice", "pw")
	c.expect("shell> ")
	if spec, _ := f.plat.firstSpec(); spec.Dir != "" {
		t.Errorf("Dir = %q, want it left empty when the profile is unknown", spec.Dir)
	}
}

func TestShellOutputFlushedBeforeHangup(t *testing.T) {
	f := newFixture(t)
	c := dial(t, f.start())
	c.login("alice", "pw")
	c.expect("shell> ")
	c.send("exit\r\n")
	// the last words of the shell must not be cut off by the hang up
	c.expect("bye\r\n")
	if !c.closed(8 * time.Second) {
		t.Fatal("not closed")
	}
}

func TestParallelSessions(t *testing.T) {
	f := newFixture(t)
	addr := f.start()
	const n = 4
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c := dial(t, addr)
			c.login("alice", "pw")
			c.expect("shell> ")
			msg := fmt.Sprintf("m%d", i)
			c.send(msg + "\r\n")
			c.expect("got:" + msg + "\r\n")
			c.send("exit\r\n")
			if !c.closed(8 * time.Second) {
				t.Errorf("client %d not closed", i)
			}
		}(i)
	}
	wg.Wait()
	f.waitCount(0)
}
