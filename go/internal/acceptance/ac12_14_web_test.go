package acceptance

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"

	"github.com/phymach/freesshd/go/internal/app"
	"github.com/phymach/freesshd/go/internal/config"
	"github.com/phymach/freesshd/go/internal/sessions"
)

const webPW = "web-admin-pw"

type webEnv struct {
	t       *testing.T
	a       *app.App
	ts      *httptest.Server
	iniPath string
	dir     string
	sshPort int
}

// newWebEnv builds a full App from a temp INI (SSH on a free port, Web via httptest).
func newWebEnv(t *testing.T, hash string, mut ...func(c *config.Config)) *webEnv {
	t.Helper()
	dir := t.TempDir()
	sep := string(os.PathSeparator)
	c := config.Defaults(dir + sep)
	c.SSH.ListenAddress = "127.0.0.1"
	c.SSH.ListenPort = freePort(t)
	c.Telnet.ListenAddress = "127.0.0.1"
	c.Telnet.ListenPort = freePort(t)
	hk := filepath.Join(dir, "hk")
	writeEd25519Key(t, hk)
	c.SSH.RSAKeyPath = hk
	c.SFTP.HomePath = dir + sep
	c.Logging.LogEvents = 1
	c.Logging.LogFilePath = filepath.Join(dir, "web.log")
	c.Web.WebEnabled = 0 // we use httptest instead of a real listener
	c.Web.WebPasswordHash = hash
	c.Users = []config.User{sha1User("alice", "pw", true, true, true)}
	for _, m := range mut {
		m(c)
	}
	ini := filepath.Join(dir, "FreeSSHDService.ini")
	if err := c.Save(ini); err != nil {
		t.Fatal(err)
	}
	a, err := app.New(ini)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	ts := httptest.NewServer(a.Web.Handler())
	t.Cleanup(func() {
		ts.Close()
		a.Stop()
	})
	return &webEnv{t: t, a: a, ts: ts, iniPath: ini, dir: dir, sshPort: c.SSH.ListenPort}
}

func bcryptHash(t *testing.T, pw string) string {
	t.Helper()
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	return string(h)
}

type resp struct {
	code int
	hdr  http.Header
	body []byte
}

func (r resp) json(t *testing.T, v any) {
	t.Helper()
	if err := json.Unmarshal(r.body, v); err != nil {
		t.Fatalf("response is not JSON (%d): %q: %v", r.code, r.body, err)
	}
}

type reqOpt struct {
	user, pw string
	noAuth   bool
	csrf     bool
}

func (w *webEnv) do(method, path string, body any, o reqOpt) resp {
	w.t.Helper()
	var rd io.Reader
	if body != nil {
		switch b := body.(type) {
		case string:
			rd = strings.NewReader(b)
		default:
			j, _ := json.Marshal(b)
			rd = bytes.NewReader(j)
		}
	}
	req, _ := http.NewRequest(method, w.ts.URL+path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if !o.noAuth {
		u, p := o.user, o.pw
		if u == "" {
			u = "admin"
		}
		if p == "" {
			p = webPW
		}
		req.SetBasicAuth(u, p)
	}
	if o.csrf {
		req.Header.Set("X-FreeSSHd-CSRF", "1")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return resp{res.StatusCode, res.Header, b}
}

func (w *webEnv) get(path string) resp  { return w.do("GET", path, nil, reqOpt{}) }
func (w *webEnv) post(path string, body any) resp {
	return w.do("POST", path, body, reqOpt{csrf: true})
}
func (w *webEnv) put(path string, body any) resp { return w.do("PUT", path, body, reqOpt{csrf: true}) }
func (w *webEnv) del(path string) resp           { return w.do("DELETE", path, nil, reqOpt{csrf: true}) }

func (w *webEnv) sshAddr() string { return "127.0.0.1:" + strconv.Itoa(w.sshPort) }

func (w *webEnv) startSSH() {
	w.t.Helper()
	if err := w.a.StartServer("ssh"); err != nil {
		w.t.Fatalf("StartServer ssh: %v", err)
	}
}

// ---------------- AC-12 ----------------

func TestAC12_BasicAuthRequired(t *testing.T) {
	w := newWebEnv(t, bcryptHash(t, webPW))
	for _, p := range []string{"/", "/api/status", "/api/config", "/api/users", "/api/sessions", "/api/hostkeys", "/index.html", "/app.js"} {
		r := w.do("GET", p, nil, reqOpt{noAuth: true})
		if r.code != 401 {
			t.Errorf("GET %s without auth = %d, want 401", p, r.code)
		}
		if r.code == 401 && !strings.HasPrefix(r.hdr.Get("WWW-Authenticate"), "Basic") {
			t.Errorf("GET %s: missing WWW-Authenticate: Basic, got %q", p, r.hdr.Get("WWW-Authenticate"))
		}
	}
	if r := w.do("GET", "/api/status", nil, reqOpt{pw: "wrong"}); r.code != 401 {
		t.Errorf("wrong password = %d", r.code)
	}
	if r := w.do("GET", "/api/status", nil, reqOpt{user: "root"}); r.code != 401 {
		t.Errorf("wrong user name (only admin allowed) = %d", r.code)
	}
	if r := w.do("GET", "/api/status", nil, reqOpt{user: "ADMIN"}); r.code != 401 {
		t.Logf("note: user name 'ADMIN' gives %d (spec says fixed 'admin')", r.code)
	}
	if r := w.get("/api/status"); r.code != 200 {
		t.Errorf("right credentials = %d: %s", r.code, r.body)
	}
	// even unauthenticated state-changing requests -> 401 (not 403, not executed)
	r := w.do("POST", "/api/servers/ssh/start", nil, reqOpt{noAuth: true, csrf: true})
	if r.code != 401 {
		t.Errorf("unauthenticated POST = %d", r.code)
	}
	if w.a.SSH.Running() {
		t.Error("unauthenticated POST started the server")
	}
}

func TestAC12_CSRFHeaderRequiredForUnsafeMethods(t *testing.T) {
	w := newWebEnv(t, bcryptHash(t, webPW))
	cases := []struct{ method, path string }{
		{"POST", "/api/servers/ssh/start"},
		{"POST", "/api/users"},
		{"PUT", "/api/config"},
		{"PUT", "/api/users/alice"},
		{"DELETE", "/api/users/alice"},
		{"DELETE", "/api/sessions/1"},
		{"POST", "/api/hostkeys"},
	}
	for _, c := range cases {
		r := w.do(c.method, c.path, "{}", reqOpt{})
		if r.code != 403 {
			t.Errorf("%s %s without CSRF header = %d, want 403 (%s)", c.method, c.path, r.code, r.body)
		}
		// wrong value is not accepted either
		req, _ := http.NewRequest(c.method, w.ts.URL+c.path, strings.NewReader("{}"))
		req.SetBasicAuth("admin", webPW)
		req.Header.Set("X-FreeSSHd-CSRF", "0")
		res, err := http.DefaultClient.Do(req)
		if err == nil {
			if res.StatusCode != 403 {
				t.Errorf("%s %s with CSRF=0 = %d, want 403", c.method, c.path, res.StatusCode)
			}
			res.Body.Close()
		}
	}
	if w.a.SSH.Running() {
		t.Error("request without CSRF header must not have any effect")
	}
	if r := w.post("/api/servers/ssh/start", nil); r.code/100 != 2 {
		t.Errorf("with CSRF header must be accepted, got %d %s", r.code, r.body)
	}
	// GET needs no CSRF header
	if r := w.get("/api/status"); r.code != 200 {
		t.Errorf("GET = %d", r.code)
	}
}

func TestAC12_EmptyPasswordHashRejectsEverything(t *testing.T) {
	w := newWebEnv(t, "")
	for _, p := range []string{"/", "/api/status", "/api/config", "/index.html"} {
		for _, o := range []reqOpt{{noAuth: true}, {}, {user: "admin", pw: "anything"}, {user: "admin", pw: " "}} {
			r := w.do("GET", p, nil, o)
			if r.code != 503 {
				t.Errorf("GET %s with empty hash (noAuth=%v) = %d, want 503", p, o.noAuth, r.code)
			}
			if !strings.Contains(string(r.body), "freesshd web passwd") {
				t.Errorf("GET %s: body should tell to run 'freesshd web passwd': %q", p, r.body)
			}
		}
	}
	r := w.do("POST", "/api/servers/ssh/start", nil, reqOpt{csrf: true})
	if r.code != 503 {
		t.Errorf("POST with empty hash = %d", r.code)
	}
	if w.a.SSH.Running() {
		t.Error("server must not start")
	}
	// error body shape from the design
	var e struct{ Error string }
	w.get("/api/status").json(t, &e)
	if e.Error != "web admin password not set; run 'freesshd web passwd'" {
		t.Errorf("error = %q", e.Error)
	}
}

func TestAC12_ServesEmbeddedFrontend(t *testing.T) {
	w := newWebEnv(t, bcryptHash(t, webPW))
	r := w.get("/")
	if r.code != 200 || !strings.Contains(strings.ToLower(string(r.body)), "<html") {
		t.Fatalf("GET / = %d %q", r.code, r.body[:min(len(r.body), 120)])
	}
	if ct := r.hdr.Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Errorf("Content-Type = %q", ct)
	}
	if !strings.Contains(string(r.body), "app.js") {
		t.Error("index.html should reference app.js")
	}
	for _, p := range []string{"/app.js", "/style.css"} {
		if r := w.get(p); r.code != 200 || len(r.body) == 0 {
			t.Errorf("GET %s = %d (len %d)", p, r.code, len(r.body))
		}
	}
	// front-end covers every tab of FR-30
	html := strings.ToLower(string(r.body)) + strings.ToLower(string(w.get("/app.js").body))
	for _, tab := range []string{"status", "telnet", "ssh", "authentication", "encryption", "tunnel", "sftp", "users", "host restriction", "logging", "online users", "host keys"} {
		if !strings.Contains(html, tab) {
			t.Errorf("front-end has no mention of tab %q", tab)
		}
	}
	// the JS must send the CSRF header
	if js := string(w.get("/app.js").body); !strings.Contains(js, "X-FreeSSHd-CSRF") {
		t.Error("app.js never sets X-FreeSSHd-CSRF")
	}
	if r := w.get("/no-such-file.txt"); r.code != 404 {
		t.Errorf("unknown static path = %d", r.code)
	}
}

func TestAC12_PasswordAndHashNeverExposed(t *testing.T) {
	w := newWebEnv(t, bcryptHash(t, webPW))
	for _, p := range []string{"/api/config", "/api/users", "/api/status"} {
		b := string(w.get(p).body)
		for _, bad := range []string{"WebPasswordHash", "$2a$", "$2b$", "5BAA61E4", "Password\":["} {
			if strings.Contains(b, bad) {
				t.Errorf("GET %s leaks %q: %s", p, bad, b)
			}
		}
	}
	var cfg map[string]any
	w.get("/api/config").json(t, &cfg)
	if _, ok := cfg["Users"]; ok {
		if us, _ := cfg["Users"].([]any); len(us) > 0 {
			t.Error("GET /api/config must not include Users")
		}
	}
}

// ---------------- AC-13 ----------------

func getCfg(t *testing.T, w *webEnv) *config.Config {
	t.Helper()
	var c config.Config
	w.get("/api/config").json(t, &c)
	return &c
}

func TestAC13_ConfigPutUpdatesINIAndAppliesToNewConnections(t *testing.T) {
	w := newWebEnv(t, bcryptHash(t, webPW))
	w.startSSH()

	c := getCfg(t, w)
	if c.SSH.ListenPort != w.sshPort {
		t.Fatalf("GET /api/config ListenPort = %d want %d", c.SSH.ListenPort, w.sshPort)
	}
	if c.SSH.Timeout != 0 {
		t.Fatalf("precondition: timeout %d", c.SSH.Timeout)
	}
	c.SSH.Timeout = 1
	r := w.put("/api/config", c)
	if r.code != 200 {
		t.Fatalf("PUT /api/config = %d %s", r.code, r.body)
	}
	var out struct{ RestartRequired bool }
	r.json(t, &out)
	if out.RestartRequired {
		t.Error("changing only the timeout must not require a restart")
	}

	// INI on disk has the new value, rest intact, user list intact
	disk, err := config.Load(w.iniPath)
	if err != nil {
		t.Fatal(err)
	}
	if disk.SSH.Timeout != 1 {
		t.Errorf("INI SSHTimeout = %d, want 1", disk.SSH.Timeout)
	}
	if disk.SSH.ListenPort != w.sshPort || len(disk.Users) != 1 || disk.Users[0].Name != "alice" || disk.Users[0].Password != sha1Of("pw") {
		t.Errorf("unrelated settings changed: port=%d users=%+v", disk.SSH.ListenPort, disk.Users)
	}
	raw, _ := os.ReadFile(w.iniPath)
	if !strings.Contains(string(raw), "SSHTimeout=1") {
		t.Errorf("INI text lacks SSHTimeout=1:\n%s", raw)
	}
	if w.a.Store.Get().SSH.Timeout != 1 {
		t.Error("live snapshot not updated")
	}
	if got := getCfg(t, w).SSH.Timeout; got != 1 {
		t.Errorf("GET after PUT shows %d", got)
	}

	// New connection gets the idle timeout and is dropped; password still works.
	cl, err := dialAddr(w.sshAddr(), "alice", ssh.Password("pw"))
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	done := make(chan struct{})
	go func() { _ = cl.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		t.Fatal("new connection did not pick up SSHTimeout=1 (still open after 8s idle)")
	}

	// Setting it back to 0 gives connections that stay.
	c = getCfg(t, w)
	c.SSH.Timeout = 0
	if r := w.put("/api/config", c); r.code != 200 {
		t.Fatalf("PUT = %d %s", r.code, r.body)
	}
	cl2, err := dialAddr(w.sshAddr(), "alice", ssh.Password("pw"))
	if err != nil {
		t.Fatal(err)
	}
	defer cl2.Close()
	time.Sleep(2500 * time.Millisecond)
	if _, _, err := runCmd(cl2, echoCmd("alive")); err != nil {
		t.Errorf("connection should survive with timeout 0: %v", err)
	}
}

func TestAC13_InvalidPortRejected(t *testing.T) {
	w := newWebEnv(t, bcryptHash(t, webPW))
	before, _ := os.ReadFile(w.iniPath)
	snapshot := w.a.Store.Get()
	for name, mut := range map[string]func(c *config.Config){
		"ssh port 70000":  func(c *config.Config) { c.SSH.ListenPort = 70000 },
		"ssh port -1":     func(c *config.Config) { c.SSH.ListenPort = -1 },
		"telnet 65536":    func(c *config.Config) { c.Telnet.ListenPort = 65536 },
		"web port 99999":  func(c *config.Config) { c.Web.WebListenPort = 99999 },
		"negative timeout": func(c *config.Config) { c.SSH.Timeout = -5 },
		"bad cipher":      func(c *config.Config) { c.SSH.Ciphers = 99 },
		"bad listen addr": func(c *config.Config) { c.SSH.ListenAddress = "999.1.1.1" },
	} {
		c := getCfg(t, w)
		mut(c)
		r := w.put("/api/config", c)
		if r.code != 400 {
			t.Errorf("%s: status %d, want 400 (%s)", name, r.code, r.body)
			continue
		}
		var e struct{ Error, Field string }
		r.json(t, &e)
		if e.Error == "" || e.Field == "" {
			t.Errorf("%s: error body should have error+field: %s", name, r.body)
		}
		after, _ := os.ReadFile(w.iniPath)
		if !bytes.Equal(before, after) {
			t.Errorf("%s: INI changed after rejected update", name)
		}
		if w.a.Store.Get() != snapshot {
			t.Errorf("%s: live config swapped after rejected update", name)
		}
	}
	// malformed JSON -> 400, INI unchanged
	if r := w.do("PUT", "/api/config", "{not json", reqOpt{csrf: true}); r.code != 400 {
		t.Errorf("malformed JSON = %d", r.code)
	}
	after, _ := os.ReadFile(w.iniPath)
	if !bytes.Equal(before, after) {
		t.Error("INI changed after malformed request")
	}
}

func TestAC13_PutDoesNotTouchUsersOrWebHash(t *testing.T) {
	w := newWebEnv(t, bcryptHash(t, webPW))
	c := getCfg(t, w)
	c.Users = nil // client sends no users: must be ignored
	c.Web.WebPasswordHash = "$2a$04$evilevilevilevilevilevilevilevilevilevilevilevilevil"
	if r := w.put("/api/config", c); r.code != 200 {
		t.Fatalf("PUT = %d %s", r.code, r.body)
	}
	if len(w.a.Store.Get().Users) != 1 {
		t.Error("PUT /api/config must keep the users list")
	}
	if r := w.get("/api/status"); r.code != 200 {
		t.Error("admin password must still work: the API must not accept a hash from the client")
	}
}

func TestAC13_RestartRequiredWhenListenPortChanges(t *testing.T) {
	w := newWebEnv(t, bcryptHash(t, webPW))
	c := getCfg(t, w)
	c.SSH.ListenPort = freePort(t)
	r := w.put("/api/config", c)
	if r.code != 200 {
		t.Fatalf("PUT = %d %s", r.code, r.body)
	}
	var out struct{ RestartRequired bool }
	r.json(t, &out)
	if !out.RestartRequired {
		t.Errorf("restartRequired must be true after listen port change: %s", r.body)
	}
	// FR-27: hot-reloadable items: banner, auth policy, host restrictions, log settings
	c = getCfg(t, w)
	c.SSH.Banner = "hi"
	c.SSH.PasswordAuth = 1
	c.Access.HostRestrictions = []string{"1.2.3.4"}
	c.Access.HostRestrictionsAllow = 1
	c.Logging.LogResolveIP = 1
	r = w.put("/api/config", c)
	r.json(t, &out)
	if r.code != 200 || out.RestartRequired {
		t.Errorf("hot-reloadable edit: %d %s", r.code, r.body)
	}
}

func TestAC13_UsersCRUDEndToEnd(t *testing.T) {
	w := newWebEnv(t, bcryptHash(t, webPW))
	w.startSSH()

	// list
	var us []map[string]any
	w.get("/api/users").json(t, &us)
	if len(us) != 1 || us[0]["Name"] != "alice" || us[0]["PasswordSet"] != true {
		t.Fatalf("list = %v", us)
	}
	// create
	nu := map[string]any{"Name": "dave", "Auth": 1, "Shell": true, "SFTP": false, "Tunnel": false, "password": "dave-pw"}
	if r := w.post("/api/users", nu); r.code/100 != 2 {
		t.Fatalf("create = %d %s", r.code, r.body)
	}
	// duplicate (case-insensitive) -> 409
	dup := map[string]any{"Name": "DAVE", "Auth": 1, "password": "x"}
	if r := w.post("/api/users", dup); r.code != 409 {
		t.Errorf("duplicate create = %d, want 409 (%s)", r.code, r.body)
	}
	// invalid name -> 400
	if r := w.post("/api/users", map[string]any{"Name": "a/b", "Auth": 1}); r.code != 400 {
		t.Errorf("invalid name = %d, want 400", r.code)
	}
	// persisted in INI
	disk, _ := config.Load(w.iniPath)
	if u := disk.FindUser("dave"); u == nil || u.Password != sha1Of("dave-pw") || !u.Shell {
		t.Fatalf("dave on disk: %+v", u)
	}
	// can log in with the new password via SSH, immediately (hot reload)
	c, err := dialAddr(w.sshAddr(), "dave", ssh.Password("dave-pw"))
	if err != nil {
		t.Fatalf("new user cannot log in: %v", err)
	}
	c.Close()

	// update without password keeps the old password; with password changes it
	upd := map[string]any{"Name": "dave", "Auth": 1, "Shell": true, "SFTP": true, "Tunnel": true}
	if r := w.put("/api/users/dave", upd); r.code != 200 {
		t.Fatalf("update = %d %s", r.code, r.body)
	}
	disk, _ = config.Load(w.iniPath)
	if u := disk.FindUser("dave"); u == nil || !u.SFTP || !u.Tunnel || u.Password != sha1Of("dave-pw") {
		t.Errorf("after update w/o password: %+v", u)
	}
	upd["password"] = "new-pw"
	if r := w.put("/api/users/dave", upd); r.code != 200 {
		t.Fatalf("update pw = %d %s", r.code, r.body)
	}
	if _, err := dialAddr(w.sshAddr(), "dave", ssh.Password("dave-pw")); err == nil {
		t.Error("old password must stop working")
	}
	c, err = dialAddr(w.sshAddr(), "dave", ssh.Password("new-pw"))
	if err != nil {
		t.Fatalf("new password: %v", err)
	}
	c.Close()
	// update missing -> 404
	if r := w.put("/api/users/ghost", upd); r.code != 404 {
		t.Errorf("update missing = %d", r.code)
	}
	// delete
	if r := w.del("/api/users/dave"); r.code/100 != 2 {
		t.Fatalf("delete = %d", r.code)
	}
	if r := w.del("/api/users/dave"); r.code != 404 {
		t.Errorf("delete again = %d, want 404", r.code)
	}
	if _, err := dialAddr(w.sshAddr(), "dave", ssh.Password("new-pw")); err == nil {
		t.Error("deleted user can still log in")
	}
	disk, _ = config.Load(w.iniPath)
	if disk.FindUser("dave") != nil {
		t.Error("dave still in INI")
	}
	if len(disk.Users) != 1 {
		t.Errorf("INI users = %d", len(disk.Users))
	}
}

func TestAC13_StartStopServersAndStatus(t *testing.T) {
	w := newWebEnv(t, bcryptHash(t, webPW))
	type srv struct {
		Running  bool
		Addr     string
		Sessions int
	}
	var st struct{ SSH, Telnet srv }
	w.get("/api/status").json(t, &st)
	if st.SSH.Running || st.Telnet.Running {
		t.Fatalf("nothing should run yet: %+v", st)
	}
	if r := w.post("/api/servers/ssh/start", nil); r.code/100 != 2 {
		t.Fatalf("start ssh = %d %s", r.code, r.body)
	}
	w.get("/api/status").json(t, &st)
	if !st.SSH.Running || st.SSH.Addr == "" {
		t.Errorf("status after start: %+v", st)
	}
	if _, err := dialAddr(w.sshAddr(), "alice", ssh.Password("pw")); err != nil {
		t.Errorf("ssh not reachable after start via API: %v", err)
	}
	if r := w.post("/api/servers/ssh/start", nil); r.code/100 == 2 {
		t.Log("note: starting an already running server returned success")
	}
	if r := w.post("/api/servers/telnet/start", nil); r.code/100 != 2 {
		t.Errorf("start telnet = %d %s", r.code, r.body)
	}
	w.get("/api/status").json(t, &st)
	if !st.Telnet.Running {
		t.Errorf("telnet should be running: %+v", st)
	}
	if r := w.post("/api/servers/ssh/stop", nil); r.code/100 != 2 {
		t.Errorf("stop = %d", r.code)
	}
	w.get("/api/status").json(t, &st)
	if st.SSH.Running {
		t.Error("ssh still running")
	}
	if r := w.post("/api/servers/ftp/start", nil); r.code/100 == 2 {
		t.Errorf("unknown server accepted: %d", r.code)
	}
	if r := w.post("/api/servers/ssh/explode", nil); r.code/100 == 2 {
		t.Errorf("unknown action accepted: %d", r.code)
	}
	w.post("/api/servers/telnet/stop", nil)
}

func TestAC13_StartFailsWhenPortInUse(t *testing.T) {
	w := newWebEnv(t, bcryptHash(t, webPW))
	l, err := listenOn(w.sshPort)
	if err != nil {
		t.Skip("cannot occupy port")
	}
	defer l.Close()
	r := w.post("/api/servers/ssh/start", nil)
	if r.code != 500 {
		t.Errorf("start with port in use = %d, want 500 (%s)", r.code, r.body)
	}
	if w.a.SSH.Running() {
		t.Error("must not be running")
	}
	if !strings.Contains(w.a.Log.Cfg().Logging.LogFilePath, "web.log") {
		t.Skip()
	}
	b, _ := os.ReadFile(w.a.Log.Cfg().Logging.LogFilePath)
	if !strings.Contains(string(b), "Error in starting SSH server: ") {
		t.Errorf("log lacks 'Error in starting SSH server:': %s", b)
	}
}

func TestAC13_ReloadFromFileAppliesChanges(t *testing.T) {
	// FR-27: SIGHUP / paramchange path = App.Reload()
	w := newWebEnv(t, bcryptHash(t, webPW))
	disk, _ := config.Load(w.iniPath)
	disk.SSH.Timeout = 33
	disk.Users = append(disk.Users, sha1User("erin", "e-pw", true, false, false))
	if err := disk.Save(w.iniPath); err != nil {
		t.Fatal(err)
	}
	if err := w.a.Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	cur := w.a.Store.Get()
	if cur.SSH.Timeout != 33 || cur.FindUser("erin") == nil {
		t.Errorf("reload did not apply: timeout=%d erin=%v", cur.SSH.Timeout, cur.FindUser("erin"))
	}
	// broken file: Reload fails and keeps the old config
	os.WriteFile(w.iniPath, []byte("[SSH server]\r\nSSHListenPort=99999\r\n"), 0o644)
	if err := w.a.Reload(); err == nil {
		t.Error("Reload of an invalid file must fail")
	}
	if w.a.Store.Get().SSH.Timeout != 33 {
		t.Error("failed reload must keep the previous config")
	}
}

// ---------------- AC-14 ----------------

func TestAC14_OnlineUsersAndDisconnect(t *testing.T) {
	w := newWebEnv(t, bcryptHash(t, webPW))
	w.startSSH()
	c1, err := dialAddr(w.sshAddr(), "alice", ssh.Password("pw"))
	if err != nil {
		t.Fatal(err)
	}
	defer c1.Close()
	c2, err := dialAddr(w.sshAddr(), "alice", ssh.Password("pw"))
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	// make c1 use a service so Services is populated
	if _, _, err := runCmd(c1, echoCmd("x")); err != nil {
		t.Fatal(err)
	}

	var list []sessions.Info
	waitFor(t, "two sessions listed", 5*time.Second, func() bool {
		list = nil
		w.get("/api/sessions").json(t, &list)
		return len(list) == 2
	})
	for _, s := range list {
		if s.Protocol != "SSH" || s.User != "alice" || s.ID == 0 || !strings.HasPrefix(s.RemoteAddr, "127.0.0.1:") || s.Since.IsZero() {
			t.Errorf("session info incomplete: %+v", s)
		}
	}
	// find which listed session is c1 (the one with the shell/exec service)
	var target sessions.Info
	for _, s := range list {
		for _, sv := range s.Services {
			if sv == "exec" || sv == "shell" {
				target = s
			}
		}
	}
	if target.ID == 0 {
		t.Logf("note: no session reports a shell/exec service: %+v", list)
		target = list[0]
	}

	done1 := make(chan struct{})
	go func() { _ = c1.Wait(); close(done1) }()
	done2 := make(chan struct{})
	go func() { _ = c2.Wait(); close(done2) }()

	r := w.del("/api/sessions/" + strconv.FormatUint(target.ID, 10))
	if r.code/100 != 2 {
		t.Fatalf("disconnect = %d %s", r.code, r.body)
	}
	closed := 0
	select {
	case <-done1:
		closed++
	case <-time.After(5 * time.Second):
	}
	select {
	case <-done2:
		closed++
	case <-time.After(200 * time.Millisecond):
	}
	if closed != 1 {
		t.Errorf("exactly one client should have been disconnected, got %d", closed)
	}
	waitFor(t, "session removed from list", 5*time.Second, func() bool {
		list = nil
		w.get("/api/sessions").json(t, &list)
		return len(list) == 1 && list[0].ID != target.ID
	})
	// unknown id -> 404; non numeric -> 400/404
	if r := w.del("/api/sessions/999999"); r.code != 404 {
		t.Errorf("disconnect unknown = %d, want 404", r.code)
	}
	if r := w.del("/api/sessions/abc"); r.code != 400 && r.code != 404 {
		t.Errorf("disconnect 'abc' = %d", r.code)
	}
	// status shows 1 live
	var st struct{ SSH struct{ Sessions int } }
	w.get("/api/status").json(t, &st)
	if st.SSH.Sessions != 1 {
		t.Errorf("status sessions = %d", st.SSH.Sessions)
	}
}

func TestAC14_EmptyListIsJSONArray(t *testing.T) {
	w := newWebEnv(t, bcryptHash(t, webPW))
	r := w.get("/api/sessions")
	if r.code != 200 || strings.TrimSpace(string(r.body)) != "[]" {
		t.Errorf("empty session list = %d %q (want [] not null)", r.code, r.body)
	}
}

// ---------------- host keys API (FR-30) ----------------

func TestFR30_HostKeysAPI(t *testing.T) {
	w := newWebEnv(t, bcryptHash(t, webPW))
	var keys []struct {
		Path, Type string
		Bits       int
		SHA256     string
		MD5        string
	}
	w.get("/api/hostkeys").json(t, &keys)
	if len(keys) != 1 || keys[0].SHA256 == "" || keys[0].Type == "" || keys[0].Bits == 0 {
		t.Fatalf("hostkeys = %+v", keys)
	}
	r := w.post("/api/hostkeys", map[string]any{"slot": "dsa", "kind": "ed25519"})
	if r.code/100 != 2 {
		t.Fatalf("generate = %d %s", r.code, r.body)
	}
	var out struct{ RestartRequired bool }
	r.json(t, &out)
	if !out.RestartRequired {
		t.Error("restartRequired expected")
	}
	if _, err := os.Stat(filepath.Join(w.dir, "DSAKey.cfg")); err != nil {
		t.Errorf("DSAKey.cfg not created: %v", err)
	}
	disk, _ := config.Load(w.iniPath)
	if !strings.HasSuffix(strings.ToLower(disk.SSH.DSAKeyPath), "dsakey.cfg") {
		t.Errorf("INI DSAKeyPath = %q", disk.SSH.DSAKeyPath)
	}
	w.get("/api/hostkeys").json(t, &keys)
	if len(keys) != 2 {
		t.Errorf("want 2 keys after generate, got %d", len(keys))
	}
	if r := w.post("/api/hostkeys", map[string]any{"slot": "nope", "kind": "rsa"}); r.code != 400 {
		t.Errorf("bad slot = %d", r.code)
	}
	if r := w.post("/api/hostkeys", map[string]any{"slot": "rsa", "kind": "dsa"}); r.code != 400 {
		t.Errorf("bad kind = %d", r.code)
	}
}
