//go:build !windows

package platform

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"sync"

	"github.com/creack/pty"
)

type otherPlatform struct{}

// New returns the platform implementation for this OS.
func New() Platform { return otherPlatform{} }

func (otherPlatform) LogonUser(user, domain, password string) (Token, error) {
	return nil, ErrUnsupported
}

func (otherPlatform) ProfileDir(name string) (string, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return "", err
	}
	return u.HomeDir, nil
}

func (otherPlatform) EventLog(msg string) {
	fmt.Fprintln(os.Stderr, msg)
}

type proc struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.Reader
	stderr io.Reader
	tty    *os.File

	once sync.Once
	code int
	err  error
}

func (p *proc) Stdin() io.WriteCloser { return p.stdin }
func (p *proc) Stdout() io.Reader     { return p.stdout }
func (p *proc) Stderr() io.Reader     { return p.stderr }

func (p *proc) Resize(cols, rows int) error {
	if p.tty == nil {
		return nil
	}
	return pty.Setsize(p.tty, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
}

func (p *proc) Wait() (int, error) {
	p.once.Do(func() {
		err := p.cmd.Wait()
		var ee *exec.ExitError
		switch {
		case err == nil:
			p.code = 0
		case errors.As(err, &ee):
			p.code = ee.ExitCode()
		default:
			p.code, p.err = -1, err
		}
	})
	return p.code, p.err
}

func (p *proc) Kill() error {
	if p.cmd.Process == nil {
		return nil
	}
	return p.cmd.Process.Kill()
}

// ptyOutput turns the EIO returned by a PTY master after the child exits
// into io.EOF and closes the master then.
type ptyOutput struct {
	f    *os.File
	once sync.Once
}

func (r *ptyOutput) Read(b []byte) (int, error) {
	n, err := r.f.Read(b)
	if err != nil {
		r.once.Do(func() { r.f.Close() })
		return n, io.EOF
	}
	return n, nil
}

// ptyStdin keeps the PTY open when the client half-closes stdin.
type ptyStdin struct{ f *os.File }

func (s ptyStdin) Write(b []byte) (int, error) { return s.f.Write(b) }
func (s ptyStdin) Close() error {
	// Send EOT so line-oriented programs see end of input.
	_, err := s.f.Write([]byte{4})
	return err
}

func (otherPlatform) Spawn(spec ProcessSpec) (Process, error) {
	cmd := exec.Command("/bin/sh", "-c", spec.CommandLine)
	cmd.Dir = spec.Dir
	cmd.Env = append(os.Environ(), spec.Env...)
	p := &proc{cmd: cmd}
	if spec.PTY != nil {
		term := spec.PTY.Term
		if term == "" {
			term = "xterm"
		}
		cmd.Env = append(cmd.Env, "TERM="+term)
		cols, rows := spec.PTY.Cols, spec.PTY.Rows
		if cols <= 0 {
			cols = 80
		}
		if rows <= 0 {
			rows = 24
		}
		f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
		if err != nil {
			return nil, err
		}
		p.tty = f
		p.stdin = ptyStdin{f}
		p.stdout = &ptyOutput{f: f}
		return p, nil
	}
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		outR.Close()
		outW.Close()
		return nil, err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, errW
	if err := cmd.Start(); err != nil {
		for _, f := range []*os.File{inR, inW, outR, outW, errR, errW} {
			f.Close()
		}
		return nil, err
	}
	inR.Close()
	outW.Close()
	errW.Close()
	p.stdin, p.stdout, p.stderr = inW, outR, errR
	return p, nil
}
