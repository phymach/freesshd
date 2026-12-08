// Package auth implements freeSSHd user authentication: SHA1 passwords, NT
// (Windows) logon and authorized public keys.
package auth

import (
	"crypto/sha1"
	"crypto/subtle"

	"github.com/phymach/freesshd/go/internal/config"
)

// HashPassword returns SHA1(plain), the stored password format.
func HashPassword(plain string) [20]byte {
	return sha1.Sum([]byte(plain))
}

// CheckSHA1 reports whether plain is the password of a SHA1 user, using a
// constant-time comparison.
func CheckSHA1(u *config.User, plain string) bool {
	if u == nil || u.Auth != config.AuthSHA1 {
		return false
	}
	h := HashPassword(plain)
	return subtle.ConstantTimeCompare(h[:], u.Password[:]) == 1
}
