package auth

import (
	"strings"

	"github.com/phymach/freesshd/go/internal/platform"
)

// ExpandHome replaces the first "$HOME" in path with the profile directory
// of login. Paths without "$HOME" are returned unchanged.
func ExpandHome(path, login string, p platform.Platform) (string, error) {
	if !strings.Contains(path, "$HOME") {
		return path, nil
	}
	dir, err := p.ProfileDir(login)
	if err != nil {
		return "", err
	}
	return strings.Replace(path, "$HOME", dir, 1), nil
}
