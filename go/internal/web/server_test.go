package web

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/phymach/freesshd/go/internal/config"
	"github.com/phymach/freesshd/go/internal/sessions"
)

type fakeApp struct {
	store   *config.Store
	reg     *sessions.Registry
	started []string
}

func (f *fakeApp) ConfigStore() *config.Store          { return f.store }
func (f *fakeApp) SessionRegistry() *sessions.Registry { return f.reg }
func (f *fakeApp) StartServer(n string) error          { f.started = append(f.started, n); return nil }
func (f *fakeApp) StopServer(n string) error           { return nil }
func (f *fakeApp) Status() Status                      { return Status{} }

func newFake(t *testing.T, pw string) *fakeApp {
	t.Helper()
	dir := t.TempDir()
	c := config.Defaults(dir)
	if pw != "" {
		h, _ := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.MinCost)
		c.Web.WebPasswordHash = string(h)
	}
	return &fakeApp{store: config.NewStore(filepath.Join(dir, "f.ini"), c), reg: sessions.NewRegistry()}
}

func do(h http.Handler, method, path, pw string, csrf bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader("{}"))
	if pw != "" {
		r.SetBasicAuth("admin", pw)
	}
	if csrf {
		r.Header.Set(CSRFHeader, "1")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestGuard(t *testing.T) {
	f := newFake(t, "pw")
	h := New(f).Handler()
	cases := []struct {
		method, path, pw string
		csrf             bool
		want             int
	}{
		{"GET", "/api/status", "", false, 401},
		{"GET", "/api/status", "bad", false, 401},
		{"GET", "/api/status", "pw", false, 200},
		{"POST", "/api/servers/ssh/start", "pw", false, 403},
		{"POST", "/api/servers/ssh/start", "pw", true, 200},
		{"POST", "/api/servers/ftp/start", "pw", true, 404},
		{"GET", "/", "pw", false, 200},
		{"GET", "/missing.txt", "pw", false, 404},
		{"GET", "/api/nothing", "pw", false, 404},
		{"DELETE", "/api/sessions/x", "pw", true, 400},
		{"DELETE", "/api/sessions/7", "pw", true, 404},
	}
	for _, c := range cases {
		if got := do(h, c.method, c.path, c.pw, c.csrf).Code; got != c.want {
			t.Errorf("%s %s pw=%q csrf=%v: %d, want %d", c.method, c.path, c.pw, c.csrf, got, c.want)
		}
	}
	if len(f.started) != 1 || f.started[0] != "ssh" {
		t.Errorf("started = %v", f.started)
	}
}

func TestNoPasswordGives503(t *testing.T) {
	h := New(newFake(t, "")).Handler()
	w := do(h, "GET", "/", "x", false)
	if w.Code != 503 || !strings.Contains(w.Body.String(), "freesshd web passwd") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestListenChanged(t *testing.T) {
	a := config.Defaults("x")
	b := a.Clone()
	b.SSH.Timeout = 5
	if listenChanged(a, b) {
		t.Error("timeout is hot-reloadable")
	}
	b.Telnet.ListenPort = 2323
	if !listenChanged(a, b) {
		t.Error("telnet port change needs restart")
	}
}
