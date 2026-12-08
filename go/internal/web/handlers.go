package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/phymach/freesshd/go/internal/config"
	"github.com/phymach/freesshd/go/internal/hostkey"
	"github.com/phymach/freesshd/go/internal/sessions"
)

const maxBody = 1 << 20

// configView is Config without Users (and without the web password hash,
// which WebConfig never serialises).
type configView struct {
	Telnet  config.TelnetConfig
	SSH     config.SSHConfig
	Tunnel  config.TunnelConfig
	SFTP    config.SFTPConfig
	Access  config.AccessConfig
	Logging config.LoggingConfig
	Update  config.UpdateConfig
	Web     config.WebConfig
}

func viewOf(c *config.Config) configView {
	v := configView{c.Telnet, c.SSH, c.Tunnel, c.SFTP, c.Access, c.Logging, c.Update, c.Web}
	if v.Access.HostRestrictions == nil {
		v.Access.HostRestrictions = []string{}
	}
	return v
}

// userView is the API representation of a user (never the password).
type userView struct {
	Name        string
	Auth        config.AuthType
	Domain      string
	Shell       bool
	SFTP        bool
	Tunnel      bool
	PasswordSet bool
}

// userInput is the body of POST/PUT /api/users.
type userInput struct {
	Name     string
	Auth     *config.AuthType
	Domain   string
	Shell    bool
	SFTP     bool
	Tunnel   bool
	Password string `json:"password"`
}

type restartBody struct {
	RestartRequired bool `json:"restartRequired"`
}

var (
	errUserExists   = errors.New("user already exists")
	errUserNotFound = errors.New("user not found")
)

func decode(r *http.Request, v any) error {
	return json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(v)
}

// updateError maps an error of Store.Update to an HTTP response.
func updateError(w http.ResponseWriter, err error) {
	var ve *config.ValidationError
	switch {
	case errors.As(err, &ve):
		writeError(w, http.StatusBadRequest, ve.Msg, ve.Field)
	case errors.Is(err, errUserExists):
		writeError(w, http.StatusConflict, err.Error(), "Name")
	case errors.Is(err, errUserNotFound):
		writeError(w, http.StatusNotFound, err.Error(), "")
	default:
		writeError(w, http.StatusInternalServerError, err.Error(), "")
	}
}

func (s *Server) getStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.app.Status())
}

func (s *Server) postServer(w http.ResponseWriter, r *http.Request) {
	name, action := r.PathValue("name"), r.PathValue("action")
	if name != "ssh" && name != "telnet" {
		writeError(w, http.StatusNotFound, "unknown server "+strconv.Quote(name), "")
		return
	}
	var err error
	switch action {
	case "start":
		err = s.app.StartServer(name)
	case "stop":
		err = s.app.StopServer(name)
	default:
		writeError(w, http.StatusNotFound, "unknown action "+strconv.Quote(action), "")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "")
		return
	}
	writeJSON(w, http.StatusOK, s.app.Status())
}

func (s *Server) getConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, viewOf(s.app.ConfigStore().Get()))
}

// listenChanged reports whether a change needs a server restart (FR-27).
func listenChanged(a, b *config.Config) bool {
	return a.SSH.ListenAddress != b.SSH.ListenAddress || a.SSH.ListenPort != b.SSH.ListenPort ||
		a.Telnet.ListenAddress != b.Telnet.ListenAddress || a.Telnet.ListenPort != b.Telnet.ListenPort ||
		a.Web.WebListenAddress != b.Web.WebListenAddress || a.Web.WebListenPort != b.Web.WebListenPort ||
		a.Web.WebEnabled != b.Web.WebEnabled
}

func (s *Server) putConfig(w http.ResponseWriter, r *http.Request) {
	store := s.app.ConfigStore()
	in := viewOf(store.Get())
	if err := decode(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error(), "")
		return
	}
	old := store.Get()
	err := store.Update(func(c *config.Config) error {
		hash := c.Web.WebPasswordHash
		c.Telnet, c.SSH, c.Tunnel, c.SFTP = in.Telnet, in.SSH, in.Tunnel, in.SFTP
		c.Access, c.Logging, c.Update, c.Web = in.Access, in.Logging, in.Update, in.Web
		c.Access.HostRestrictions = append([]string(nil), in.Access.HostRestrictions...)
		c.Web.WebPasswordHash = hash
		return nil
	})
	if err != nil {
		updateError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, restartBody{listenChanged(old, store.Get())})
}

func (s *Server) getUsers(w http.ResponseWriter, r *http.Request) {
	c := s.app.ConfigStore().Get()
	out := make([]userView, 0, len(c.Users))
	for i := range c.Users {
		u := &c.Users[i]
		out = append(out, userView{u.Name, u.Auth, u.Domain, u.Shell, u.SFTP, u.Tunnel, u.IsPasswordSet()})
	}
	writeJSON(w, http.StatusOK, out)
}

func applyUser(u *config.User, in *userInput) {
	if in.Name != "" {
		u.Name = in.Name
	}
	if in.Auth != nil {
		u.Auth = *in.Auth
	}
	u.Domain, u.Shell, u.SFTP, u.Tunnel = in.Domain, in.Shell, in.SFTP, in.Tunnel
	if in.Password != "" {
		u.SetPassword(in.Password)
	}
}

func (s *Server) postUser(w http.ResponseWriter, r *http.Request) {
	var in userInput
	if err := decode(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error(), "")
		return
	}
	if in.Auth == nil {
		a := config.AuthSHA1
		in.Auth = &a
	}
	err := s.app.ConfigStore().Update(func(c *config.Config) error {
		if in.Name != "" && c.FindUser(in.Name) != nil {
			return errUserExists
		}
		var u config.User
		applyUser(&u, &in)
		c.Users = append(c.Users, u)
		return nil
	})
	if err != nil {
		updateError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"Name": in.Name})
}

func (s *Server) putUser(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var in userInput
	if err := decode(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error(), "")
		return
	}
	err := s.app.ConfigStore().Update(func(c *config.Config) error {
		u := c.FindUser(name)
		if u == nil {
			return errUserNotFound
		}
		if in.Name != "" && !strings.EqualFold(in.Name, u.Name) && c.FindUser(in.Name) != nil {
			return errUserExists
		}
		applyUser(u, &in)
		return nil
	})
	if err != nil {
		updateError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"Name": name})
}

func (s *Server) deleteUser(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	err := s.app.ConfigStore().Update(func(c *config.Config) error {
		for i := range c.Users {
			if strings.EqualFold(c.Users[i].Name, name) {
				c.Users = append(c.Users[:i], c.Users[i+1:]...)
				return nil
			}
		}
		return errUserNotFound
	})
	if err != nil {
		updateError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) getSessions(w http.ResponseWriter, r *http.Request) {
	list := s.app.SessionRegistry().List()
	if list == nil {
		list = []sessions.Info{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) deleteSession(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid session id", "id")
		return
	}
	if !s.app.SessionRegistry().Close(id) {
		writeError(w, http.StatusNotFound, "no such session", "")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) getHostKeys(w http.ResponseWriter, r *http.Request) {
	c := s.app.ConfigStore().Get()
	out := []hostkey.Info{}
	for _, p := range []string{c.SSH.RSAKeyPath, c.SSH.DSAKeyPath} {
		if p == "" {
			continue
		}
		if info, err := hostkey.Describe(p); err == nil {
			out = append(out, info)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

type hostKeyRequest struct {
	Slot string `json:"slot"`
	Kind string `json:"kind"`
	Bits int    `json:"bits"`
}

func (s *Server) postHostKey(w http.ResponseWriter, r *http.Request) {
	var in hostKeyRequest
	if err := decode(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error(), "")
		return
	}
	var file string
	switch in.Slot {
	case "rsa":
		file = "RSAKey.cfg"
	case "dsa":
		file = "DSAKey.cfg"
	default:
		writeError(w, http.StatusBadRequest, `slot must be "rsa" or "dsa"`, "slot")
		return
	}
	switch in.Kind {
	case "rsa", "ed25519", "ecdsa":
	default:
		writeError(w, http.StatusBadRequest, `kind must be "rsa", "ed25519" or "ecdsa"`, "kind")
		return
	}
	pem, err := hostkey.Generate(in.Kind, in.Bits)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "bits")
		return
	}
	store := s.app.ConfigStore()
	path := store.Get().BaseDir + file
	if err := hostkey.WriteFile(path, pem); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "")
		return
	}
	err = store.Update(func(c *config.Config) error {
		if in.Slot == "rsa" {
			c.SSH.RSAKeyPath = path
		} else {
			c.SSH.DSAKeyPath = path
		}
		return nil
	})
	if err != nil {
		updateError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, restartBody{true})
}
