// Package logging writes freeSSHd's log file in the original format
// (log.cpp; original C++ source: tag legacy-cpp): "MM-DD-YYYY HH:MM:SS" timestamps and verbatim messages.
package logging

import (
	"fmt"
	"net"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/phymach/freesshd/go/internal/config"
	"github.com/phymach/freesshd/go/internal/platform"
)

// Proto is the protocol tag of a connection log line.
type Proto int

const (
	ProtoSSH    Proto = 0
	ProtoTelnet Proto = 1
)

// ConnState is the event of a connection log line.
type ConnState int

const (
	Success ConnState = iota
	Connecting
	BadPass
	BadKey
	HostRestriction
	Disconnect
	UserUnknown
)

// AuthMethod is the method reported with Success.
type AuthMethod int

const (
	MethodPassword AuthMethod = 0
	MethodPubkey   AuthMethod = 1
	MethodBoth     AuthMethod = 2
)

// Service is the service of a service log line.
type Service int

const (
	SvcShell Service = iota
	SvcSFTP
	SvcTunnel
)

// Peer identifies the remote side of a log line.
type Peer struct {
	IP    string
	Login string
}

// Logger writes log lines. Zero-value optional fields get defaults.
type Logger struct {
	Cfg      func() *config.Config
	Now      func() time.Time               // default time.Now
	Resolve  func(ip string) (string, error) // default reverse DNS
	Fallback func(msg string)               // default platform EventLog

	mu sync.Mutex
}

var newline = func() string {
	if runtime.GOOS == "windows" {
		return "\r\n"
	}
	return "\n"
}()

func (l *Logger) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

func (l *Logger) ts() string {
	t := l.now()
	return fmt.Sprintf("%02d-%02d-%d %02d:%02d:%02d", int(t.Month()), t.Day(), t.Year(), t.Hour(), t.Minute(), t.Second())
}

func defaultResolve(ip string) (string, error) {
	names, err := net.LookupAddr(ip)
	if err != nil {
		return "", err
	}
	if len(names) == 0 {
		return "", fmt.Errorf("no name for %s", ip)
	}
	return strings.TrimSuffix(names[0], "."), nil
}

var defaultPlatform = sync.OnceValue(platform.New)

func (l *Logger) fallback(msg string) {
	if l.Fallback != nil {
		l.Fallback(msg)
		return
	}
	defaultPlatform().EventLog(msg)
}

// addr returns " HOST name" or " IP ip".
func (l *Logger) addr(c *config.Config, ip string) string {
	if c.Logging.LogResolveIP == 1 && ip != "" {
		res := l.Resolve
		if res == nil {
			res = defaultResolve
		}
		if name, err := res(ip); err == nil && name != "" {
			return " HOST " + name
		}
	}
	return " IP " + ip
}

func (l *Logger) enabled() (*config.Config, bool) {
	if l == nil || l.Cfg == nil {
		return nil, false
	}
	c := l.Cfg()
	if c == nil || c.Logging.LogEvents != 1 {
		return nil, false
	}
	return c, true
}

func (l *Logger) writeLine(c *config.Config, line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f, err := os.OpenFile(c.Logging.LogFilePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		l.fallback("Could not write to log file!")
		return
	}
	_, werr := f.WriteString(line + newline)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		l.fallback("Could not write to log file!")
	}
}

// Write logs "ts text".
func (l *Logger) Write(text string) {
	c, ok := l.enabled()
	if !ok {
		return
	}
	l.writeLine(c, l.ts()+" "+text)
}

// Conn logs a connection event.
func (l *Logger) Conn(p Peer, proto Proto, st ConnState, m AuthMethod) {
	c, ok := l.enabled()
	if !ok {
		return
	}
	s := l.ts() + l.addr(c, p.IP)
	if proto == ProtoTelnet {
		s += " TELNET "
	} else {
		s += " SSH "
	}
	switch st {
	case Success:
		s += p.Login
		switch m {
		case MethodPassword:
			s += " successfully logged on using password."
		case MethodPubkey:
			s += " successfully logged on using public key."
		case MethodBoth:
			s += " successfully logged on using password and public key."
		}
	case Connecting:
		s += "connection attempt."
	case BadPass:
		s += p.Login + " submitted a bad password."
	case BadKey:
		s += p.Login + " submitted a bad key."
	case HostRestriction:
		s += p.Login + " can't connect. IP isn't allowed due to host restrictions."
	case Disconnect:
		s += p.Login + " disconnected."
	case UserUnknown:
		s += p.Login + ": user unknown."
	}
	l.writeLine(c, s)
}

// Service logs a service grant or denial.
func (l *Logger) Service(login string, svc Service, granted bool) {
	c, ok := l.enabled()
	if !ok {
		return
	}
	s := l.ts() + " "
	switch svc {
	case SvcShell:
		s += "Shell"
	case SvcSFTP:
		s += "SFTP"
	case SvcTunnel:
		s += "Tunneling"
	}
	if granted {
		s += " service granted to user "
	} else {
		s += " service denied to user "
	}
	l.writeLine(c, s+login+".")
}

// User logs a free-form user message: "ts addr login text".
func (l *Logger) User(p Peer, text string) {
	c, ok := l.enabled()
	if !ok {
		return
	}
	l.writeLine(c, l.ts()+l.addr(c, p.IP)+" "+p.Login+" "+text)
}
