package sshd

import (
	"errors"
	"os"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"

	"github.com/phymach/freesshd/go/internal/auth"
	"github.com/phymach/freesshd/go/internal/config"
	"github.com/phymach/freesshd/go/internal/logging"
	"github.com/phymach/freesshd/go/internal/platform"
)

var errAuthFailed = errors.New("authentication failed")

// authState tracks one connection's authentication (design §4.2).
type authState struct {
	mu          sync.Mutex
	didPassword bool
	didPubkey   bool
	token       platform.Token
	loggedKeys  map[string]bool
}

func newAuthState() *authState { return &authState{loggedKeys: map[string]bool{}} }

func (st *authState) setToken(t platform.Token) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.token != nil && st.token != t {
		st.token.Close()
	}
	st.token = t
}

func (st *authState) getToken() platform.Token {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.token
}

func (st *authState) closeToken() {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.token != nil {
		st.token.Close()
		st.token = nil
	}
}

func permissions(u *config.User) *ssh.Permissions {
	return &ssh.Permissions{Extensions: map[string]string{"login": u.Name}}
}

// bannerText implements FR-18: file contents if SSHBanner names an existing
// file, otherwise the string itself.
func bannerText(b string) string {
	if b == "" {
		return ""
	}
	if fi, err := os.Stat(b); err == nil && fi.Mode().IsRegular() {
		if data, err := os.ReadFile(b); err == nil {
			return string(data)
		}
	}
	if !strings.HasSuffix(b, "\n") {
		b += "\r\n"
	}
	return b
}

// serverConfig builds the ssh.ServerConfig for one connection from cfg.
// The callbacks read the current snapshot so hot reloads apply.
func (s *Server) serverConfig(cfg *config.Config, st *authState, ip string) *ssh.ServerConfig {
	log := s.d.Log
	peer := func(c ssh.ConnMetadata) logging.Peer { return logging.Peer{IP: ip, Login: c.User()} }

	var pwCB func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error)
	var kiCB func(c ssh.ConnMetadata, client ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error)
	var pkCB func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error)

	pwCB = func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
		cur := s.d.Cfg()
		p := peer(c)
		if cur.SSH.PasswordAuth == config.AuthDisabled {
			log.User(p, "password authentication is disabled.")
			return nil, errAuthFailed
		}
		u, tok, out := s.d.Auth.Password(c.User(), string(pw))
		switch out {
		case auth.PwOK:
		case auth.PwUnknownUser:
			log.Conn(p, logging.ProtoSSH, logging.UserUnknown, 0)
			return nil, errAuthFailed
		case auth.PwPubkeyOnly:
			log.User(p, "public key authentication only.")
			return nil, errAuthFailed
		default: // PwBadPassword, PwNTUnsupported
			log.Conn(p, logging.ProtoSSH, logging.BadPass, 0)
			return nil, errAuthFailed
		}
		if tok != nil {
			st.setToken(tok)
		}
		st.mu.Lock()
		st.didPassword = true
		didPubkey := st.didPubkey
		st.mu.Unlock()
		if cur.SSH.PublickeyAuth == config.AuthRequired && !didPubkey {
			log.User(p, "public key authentication required.")
			return nil, &ssh.PartialSuccessError{Next: ssh.ServerAuthCallbacks{PublicKeyCallback: pkCB}}
		}
		m := logging.MethodPassword
		if didPubkey {
			m = logging.MethodBoth
		}
		log.Conn(p, logging.ProtoSSH, logging.Success, m)
		return permissions(u), nil
	}

	kiCB = func(c ssh.ConnMetadata, client ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
		ans, err := client(c.User(), "", []string{"Password: "}, []bool{false})
		if err != nil || len(ans) != 1 {
			return nil, errAuthFailed
		}
		return pwCB(c, []byte(ans[0]))
	}

	// pkCB only decides. x/crypto calls it for the unsigned query too, so
	// success (didPubkey, Success log) is recorded in AuthLogCallback after
	// the signature has been verified.
	pkCB = func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		cur := s.d.Cfg()
		p := peer(c)
		if cur.SSH.PublickeyAuth == config.AuthDisabled {
			log.User(p, "public key authentication is denied.")
			return nil, errAuthFailed
		}
		fp := ssh.FingerprintSHA256(key)
		u := cur.FindUser(c.User())
		if u == nil || !auth.CheckPubkey(cur, u, key, s.d.P) {
			st.mu.Lock()
			first := !st.loggedKeys[fp]
			st.loggedKeys[fp] = true
			st.mu.Unlock()
			if first {
				if u == nil {
					log.Conn(p, logging.ProtoSSH, logging.UserUnknown, 0)
				} else {
					log.Conn(p, logging.ProtoSSH, logging.BadKey, 0)
				}
			}
			return nil, errAuthFailed
		}
		st.mu.Lock()
		didPassword := st.didPassword
		st.mu.Unlock()
		if cur.SSH.PasswordAuth == config.AuthRequired && !didPassword {
			return nil, &ssh.PartialSuccessError{Next: ssh.ServerAuthCallbacks{
				PasswordCallback: pwCB, KeyboardInteractiveCallback: kiCB}}
		}
		return permissions(u), nil
	}

	sc := &ssh.ServerConfig{
		PasswordCallback:            pwCB,
		KeyboardInteractiveCallback: kiCB,
		PublicKeyCallback:           pkCB,
		AuthLogCallback: func(c ssh.ConnMetadata, method string, err error) {
			if method != "publickey" {
				return
			}
			var partial *ssh.PartialSuccessError
			isPartial := errors.As(err, &partial)
			if err != nil && !isPartial {
				return
			}
			st.mu.Lock()
			st.didPubkey = true
			didPassword := st.didPassword
			st.mu.Unlock()
			if isPartial {
				log.User(peer(c), "password authentication required.")
				return
			}
			m := logging.MethodPubkey
			if didPassword {
				m = logging.MethodBoth
			}
			log.Conn(peer(c), logging.ProtoSSH, logging.Success, m)
		},
		BannerCallback: func(c ssh.ConnMetadata) string {
			return bannerText(s.d.Cfg().SSH.Banner)
		},
	}
	if list, _ := Ciphers(cfg.SSH.Ciphers); list != nil {
		sc.Config.Ciphers = list
	}
	for _, k := range s.hostSigners() {
		sc.AddHostKey(k)
	}
	return sc
}
