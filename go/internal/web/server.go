// Package web is the local HTTP administration interface that replaces the
// original WTL configuration dialog (FR-28..FR-31).
package web

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/phymach/freesshd/go/internal/config"
	"github.com/phymach/freesshd/go/internal/sessions"
)

//go:embed static
var staticFiles embed.FS

// AdminUser is the fixed Basic authentication user name.
const AdminUser = "admin"

// CSRFHeader must be "1" on every state-changing request.
const CSRFHeader = "X-FreeSSHd-CSRF"

const msgNoPassword = "web admin password not set; run 'freesshd web passwd'"

// ServerStatus is the state of one protocol server.
type ServerStatus struct {
	Running  bool   `json:"running"`
	Addr     string `json:"addr"`
	Sessions int    `json:"sessions"`
}

// Status is the response of GET /api/status.
type Status struct {
	SSH    ServerStatus `json:"ssh"`
	Telnet ServerStatus `json:"telnet"`
}

// AppAPI is what the web server needs from the application. It is defined
// here so that web does not import app (which imports web).
type AppAPI interface {
	ConfigStore() *config.Store
	SessionRegistry() *sessions.Registry
	StartServer(name string) error // "ssh" | "telnet"
	StopServer(name string) error
	Status() Status
}

// Server is the HTTP admin server.
type Server struct {
	app     AppAPI
	handler http.Handler

	mu  sync.Mutex
	srv *http.Server
	ln  net.Listener
}

// New creates a stopped server.
func New(app AppAPI) *Server {
	s := &Server{app: app}
	s.handler = s.routes()
	return s
}

// Handler returns the complete handler (authentication included).
func (s *Server) Handler() http.Handler { return s.handler }

// Start listens on WebListenAddress:WebListenPort.
func (s *Server) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.srv != nil {
		return errors.New("web admin is already running")
	}
	c := s.app.ConfigStore().Get()
	addr := net.JoinHostPort(c.Web.WebListenAddress, strconv.Itoa(c.Web.WebListenPort))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: s.handler, ReadHeaderTimeout: 10 * time.Second}
	s.srv, s.ln = srv, ln
	go func() { _ = srv.Serve(ln) }()
	return nil
}

// Stop shuts the server down.
func (s *Server) Stop() error {
	s.mu.Lock()
	srv := s.srv
	s.srv, s.ln = nil, nil
	s.mu.Unlock()
	if srv == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(ctx)
}

// Addr returns the listening address or nil.
func (s *Server) Addr() net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln == nil {
		return nil
	}
	return s.ln.Addr()
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/status", s.getStatus)
	mux.HandleFunc("POST /api/servers/{name}/{action}", s.postServer)
	mux.HandleFunc("GET /api/config", s.getConfig)
	mux.HandleFunc("PUT /api/config", s.putConfig)
	mux.HandleFunc("GET /api/users", s.getUsers)
	mux.HandleFunc("POST /api/users", s.postUser)
	mux.HandleFunc("PUT /api/users/{name}", s.putUser)
	mux.HandleFunc("DELETE /api/users/{name}", s.deleteUser)
	mux.HandleFunc("GET /api/sessions", s.getSessions)
	mux.HandleFunc("DELETE /api/sessions/{id}", s.deleteSession)
	mux.HandleFunc("GET /api/hostkeys", s.getHostKeys)
	mux.HandleFunc("POST /api/hostkeys", s.postHostKey)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not found", "")
	})
	mux.HandleFunc("/", serveStatic)
	return s.guard(mux)
}

// guard applies, in order: password configured (503), Basic auth (401),
// CSRF header on non-GET requests (403).
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hash := s.app.ConfigStore().Get().Web.WebPasswordHash
		if hash == "" {
			writeError(w, http.StatusServiceUnavailable, msgNoPassword, "")
			return
		}
		user, pw, ok := r.BasicAuth()
		userOK := subtle.ConstantTimeCompare([]byte(user), []byte(AdminUser)) == 1
		if !ok || !userOK || bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) != nil {
			w.Header().Set("WWW-Authenticate", `Basic realm="freeSSHd"`)
			writeError(w, http.StatusUnauthorized, "authentication required", "")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get(CSRFHeader) != "1" {
			writeError(w, http.StatusForbidden, "missing "+CSRFHeader+" header", "")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

var contentTypes = map[string]string{
	".html": "text/html; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
	".css":  "text/css; charset=utf-8",
}

func serveStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed", "")
		return
	}
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" {
		name = "index.html"
	}
	data, err := fs.ReadFile(staticFiles, "static/"+name)
	if err != nil {
		writeError(w, http.StatusNotFound, "not found", "")
		return
	}
	ct, ok := contentTypes[path.Ext(name)]
	if !ok {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	_, _ = w.Write(data)
}

type errorBody struct {
	Error string `json:"error"`
	Field string `json:"field,omitempty"`
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg, field string) {
	writeJSON(w, code, errorBody{Error: msg, Field: field})
}
