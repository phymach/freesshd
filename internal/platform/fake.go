package platform

import (
	"errors"
	"strings"
	"sync"
)

// Fake is a Platform for tests. Users maps "DOMAIN\user" (or "user" when the
// domain is empty) to a password; Profiles maps user names to profile
// directories. Spawn starts real processes (without changing identity).
type Fake struct {
	Users    map[string]string
	Profiles map[string]string
	Events   []string

	mu sync.Mutex
}

type fakeToken struct{ user string }

func (fakeToken) Close() error { return nil }

func lookupFold(m map[string]string, key string) (string, bool) {
	if v, ok := m[key]; ok {
		return v, true
	}
	for k, v := range m {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}
	return "", false
}

// LogonUser checks the Users map.
func (f *Fake) LogonUser(user, domain, password string) (Token, error) {
	key := user
	if domain != "" {
		key = domain + `\` + user
	}
	f.mu.Lock()
	pw, ok := lookupFold(f.Users, key)
	f.mu.Unlock()
	if !ok || pw != password {
		return nil, errors.New("logon failure: unknown user name or bad password")
	}
	return fakeToken{user: key}, nil
}

// ProfileDir returns Profiles[user].
func (f *Fake) ProfileDir(user string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := lookupFold(f.Profiles, user); ok {
		return p, nil
	}
	return "", errors.New("no profile for user " + user)
}

// Spawn starts the process with the real platform, ignoring the token.
func (f *Fake) Spawn(spec ProcessSpec) (Process, error) {
	spec.Token = nil
	return New().Spawn(spec)
}

// EventLog records msg in Events.
func (f *Fake) EventLog(msg string) {
	f.mu.Lock()
	f.Events = append(f.Events, msg)
	f.mu.Unlock()
}

// EventsCopy returns a copy of the recorded events.
func (f *Fake) EventsCopy() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.Events...)
}
