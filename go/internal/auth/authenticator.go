package auth

import (
	"errors"

	"github.com/phymach/freesshd/go/internal/config"
	"github.com/phymach/freesshd/go/internal/platform"
)

// Authenticator validates passwords against the current configuration.
type Authenticator struct {
	Cfg func() *config.Config
	P   platform.Platform
}

// PasswordOutcome is the result of a password check.
type PasswordOutcome int

const (
	PwOK PasswordOutcome = iota
	PwUnknownUser
	PwBadPassword
	PwPubkeyOnly
	PwNTUnsupported
)

// Password checks login/password per FR-11. For NT users a successful logon
// returns a token which the caller must Close.
func (a *Authenticator) Password(login, password string) (*config.User, platform.Token, PasswordOutcome) {
	c := a.Cfg()
	u := c.FindUser(login)
	if u == nil {
		return nil, nil, PwUnknownUser
	}
	switch u.Auth {
	case config.AuthSHA1:
		if CheckSHA1(u, password) {
			return u, nil, PwOK
		}
		return u, nil, PwBadPassword
	case config.AuthPubkeyOnly:
		return u, nil, PwPubkeyOnly
	case config.AuthNT:
		tok, err := a.P.LogonUser(u.Name, u.Domain, password)
		if errors.Is(err, platform.ErrUnsupported) {
			return u, nil, PwNTUnsupported
		}
		if err != nil || tok == nil {
			return u, nil, PwBadPassword
		}
		return u, tok, PwOK
	default:
		return u, nil, PwBadPassword
	}
}
