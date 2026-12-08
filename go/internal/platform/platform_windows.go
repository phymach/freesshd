//go:build windows

package platform

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc/eventlog"
)

const (
	logon32LogonNetwork    = 3
	logon32ProviderDefault = 0
	eventSource            = "FreeSSHDService"
)

var (
	modadvapi32    = windows.NewLazySystemDLL("advapi32.dll")
	procLogonUserW = modadvapi32.NewProc("LogonUserW")
)

type winPlatform struct{}

// New returns the platform implementation for this OS.
func New() Platform { return winPlatform{} }

// winToken wraps a primary token.
type winToken struct{ t windows.Token }

func (w *winToken) Close() error { return w.t.Close() }

func logonUser(user, domain, password string) (windows.Token, error) {
	u, err := windows.UTF16PtrFromString(user)
	if err != nil {
		return 0, err
	}
	d, err := windows.UTF16PtrFromString(domain)
	if err != nil {
		return 0, err
	}
	p, err := windows.UTF16PtrFromString(password)
	if err != nil {
		return 0, err
	}
	var tok windows.Token
	r1, _, e1 := procLogonUserW.Call(
		uintptr(unsafe.Pointer(u)), uintptr(unsafe.Pointer(d)), uintptr(unsafe.Pointer(p)),
		logon32LogonNetwork, logon32ProviderDefault, uintptr(unsafe.Pointer(&tok)))
	if r1 == 0 {
		return 0, e1
	}
	return tok, nil
}

// LogonUser validates the credentials and returns a primary token.
func (winPlatform) LogonUser(user, domain, password string) (Token, error) {
	if domain == "" {
		domain = "."
	}
	tok, err := logonUser(user, domain, password)
	if err != nil {
		return nil, fmt.Errorf("LogonUser: %w", err)
	}
	defer tok.Close()
	var primary windows.Token
	err = windows.DuplicateTokenEx(tok, windows.MAXIMUM_ALLOWED, nil,
		windows.SecurityImpersonation, windows.TokenPrimary, &primary)
	if err != nil {
		return nil, fmt.Errorf("DuplicateTokenEx: %w", err)
	}
	return &winToken{t: primary}, nil
}

// ProfileDir looks up ProfileImagePath of the user's SID in the registry.
func (winPlatform) ProfileDir(user string) (string, error) {
	sid, _, _, err := windows.LookupSID("", user)
	if err != nil {
		return "", fmt.Errorf("lookup %s: %w", user, err)
	}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE,
		`SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList\`+sid.String(), registry.QUERY_VALUE)
	if err != nil {
		return "", fmt.Errorf("profile of %s: %w", user, err)
	}
	defer k.Close()
	v, typ, err := k.GetStringValue("ProfileImagePath")
	if err != nil {
		return "", fmt.Errorf("profile of %s: %w", user, err)
	}
	if typ == registry.EXPAND_SZ {
		if x, err := registry.ExpandString(v); err == nil {
			v = x
		}
	}
	return v, nil
}

// EventLog writes msg to the Application event log; errors are ignored.
func (winPlatform) EventLog(msg string) {
	l, err := eventlog.Open(eventSource)
	if err != nil {
		return
	}
	defer l.Close()
	_ = l.Error(1, msg)
}
