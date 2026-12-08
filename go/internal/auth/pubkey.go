package auth

import (
	"bytes"
	"os"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/phymach/freesshd/go/internal/config"
	"github.com/phymach/freesshd/go/internal/platform"
)

// PubkeyFile returns the authorized keys file of u:
// ExpandHome(SSHPublickeyPath) + separator + user name.
func PubkeyFile(c *config.Config, u *config.User, p platform.Platform) (string, error) {
	dir, err := ExpandHome(c.SSH.PublickeyPath, u.Name, p)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(dir, `\/`) + string(os.PathSeparator) + u.Name, nil
}

// CheckPubkey reports whether key is listed in the user's public key file
// (authorized_keys format). Missing or unreadable files fail.
func CheckPubkey(c *config.Config, u *config.User, key ssh.PublicKey, p platform.Platform) bool {
	if u == nil || key == nil {
		return false
	}
	path, err := PubkeyFile(c, u, p)
	if err != nil {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	want := key.Marshal()
	for len(data) > 0 {
		k, _, _, rest, err := ssh.ParseAuthorizedKey(data)
		if err != nil {
			return false
		}
		if bytes.Equal(k.Marshal(), want) {
			return true
		}
		data = rest
	}
	return false
}
