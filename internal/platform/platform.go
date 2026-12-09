// Package platform isolates operating-system specific functionality:
// Windows logon, user profile directories, process creation (ConPTY,
// CreateProcessAsUser) and the event log.
package platform

import (
	"errors"
	"io"
	"strings"
)

// ErrUnsupported is returned by features that only exist on Windows.
var ErrUnsupported = errors.New("not supported on this platform")

// ErrFellBack is wrapped in the error returned by Spawn together with a
// valid Process when the process could not be started as the requested user
// and was started with the service account instead.
var ErrFellBack = errors.New("process started as service account")

// Token is a logon token (on Windows a primary token).
type Token interface{ Close() error }

// PTYSpec requests a pseudo terminal.
type PTYSpec struct {
	Term       string
	Cols, Rows int
}

// ProcessSpec describes a process to start.
type ProcessSpec struct {
	CommandLine string   // Windows: full command line; other: run through sh -c
	Dir         string   // empty -> default
	Env         []string // additional environment variables
	Token       Token    // nil -> current identity
	PTY         *PTYSpec // nil -> pipe mode
}

// Process is a started process.
type Process interface {
	Stdin() io.WriteCloser
	Stdout() io.Reader
	Stderr() io.Reader // nil in PTY mode
	Resize(cols, rows int) error
	Wait() (exitCode int, err error)
	Kill() error
}

// Platform is the OS abstraction used by the servers.
type Platform interface {
	LogonUser(user, domain, password string) (Token, error)
	ProfileDir(user string) (string, error)
	Spawn(spec ProcessSpec) (Process, error)
	EventLog(msg string)
}

// BuildCommandLine returns the command line for a shell (execCmd == "") or
// for executing execCmd through the shell cmd.
func BuildCommandLine(cmd, execCmd string) string {
	if execCmd == "" {
		return cmd
	}
	name := strings.Trim(strings.TrimSpace(cmd), `"`)
	if i := strings.LastIndexAny(name, `\/`); i >= 0 {
		name = name[i+1:]
	}
	switch strings.ToLower(name) {
	case "cmd.exe", "cmd":
		return cmd + " /C " + execCmd
	case "powershell.exe", "pwsh.exe", "powershell", "pwsh":
		return cmd + " -Command " + execCmd
	default:
		return cmd + " -c " + shellQuote(execCmd)
	}
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
