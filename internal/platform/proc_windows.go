//go:build windows

package platform

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const errPrivilegeNotHeld = windows.Errno(1314) // ERROR_PRIVILEGE_NOT_HELD

// winProc is a process started by Spawn.
type winProc struct {
	stdin  io.WriteCloser
	stdout io.Reader
	stderr io.Reader

	mu     sync.Mutex
	handle windows.Handle // process handle; 0 after Wait finished
	hpc    windows.Handle // pseudo console; 0 in pipe mode
	onExit func()         // releases PTY resources after exit

	once sync.Once
	code int
	err  error
}

func (p *winProc) Stdin() io.WriteCloser { return p.stdin }
func (p *winProc) Stdout() io.Reader     { return p.stdout }
func (p *winProc) Stderr() io.Reader     { return p.stderr }

func (p *winProc) Resize(cols, rows int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.hpc == 0 {
		return nil
	}
	return windows.ResizePseudoConsole(p.hpc, windows.Coord{X: int16(cols), Y: int16(rows)})
}

func (p *winProc) Wait() (int, error) {
	p.once.Do(func() {
		p.mu.Lock()
		h := p.handle
		p.mu.Unlock()
		if _, err := windows.WaitForSingleObject(h, windows.INFINITE); err != nil {
			p.code, p.err = -1, err
		} else {
			var code uint32
			if err := windows.GetExitCodeProcess(h, &code); err != nil {
				p.code, p.err = -1, err
			} else {
				p.code = int(code)
			}
		}
		p.mu.Lock()
		windows.CloseHandle(p.handle)
		p.handle = 0
		p.hpc = 0
		p.mu.Unlock()
		if p.onExit != nil {
			p.onExit()
		}
	})
	return p.code, p.err
}

func (p *winProc) Kill() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.handle == 0 {
		return nil
	}
	return windows.TerminateProcess(p.handle, 1)
}

// envBlock builds a CREATE_UNICODE_ENVIRONMENT block.
func envBlock(env []string) *uint16 {
	var b []uint16
	for _, s := range env {
		b = append(b, utf16.Encode([]rune(s))...)
		b = append(b, 0)
	}
	if len(b) == 0 {
		b = append(b, 0)
	}
	b = append(b, 0)
	return &b[0]
}

// baseEnv returns the environment for a new process.
func baseEnv(tok *winToken, extra []string) []string {
	var env []string
	if tok != nil {
		if e, err := tok.t.Environ(false); err == nil {
			env = e
		}
	}
	if env == nil {
		env = os.Environ()
	}
	return append(env, extra...)
}

// startArgs collects everything createProcess needs.
type startArgs struct {
	spec    ProcessSpec
	si      *windows.StartupInfoEx
	inherit bool
	flags   uint32
}

// createProcess starts the process, as the token's user when a token is
// given. If that fails because the service is not running as SYSTEM it
// falls back to the current identity and returns ErrFellBack (wrapped)
// together with a valid process handle.
func createProcess(a startArgs) (windows.Handle, error) {
	cmdline, err := windows.UTF16PtrFromString(a.spec.CommandLine)
	if err != nil {
		return 0, err
	}
	var dir *uint16
	if a.spec.Dir != "" {
		if dir, err = windows.UTF16PtrFromString(a.spec.Dir); err != nil {
			return 0, err
		}
	}
	flags := a.flags | windows.CREATE_UNICODE_ENVIRONMENT | windows.EXTENDED_STARTUPINFO_PRESENT
	a.si.StartupInfo.Cb = uint32(unsafe.Sizeof(*a.si))
	var pi windows.ProcessInformation

	tok, _ := a.spec.Token.(*winToken)
	var fellBack error
	if tok != nil {
		env := envBlock(baseEnv(tok, a.spec.Env))
		err = windows.CreateProcessAsUser(tok.t, nil, cmdline, nil, nil, a.inherit, flags, env, dir,
			&a.si.StartupInfo, &pi)
		if err == nil {
			windows.CloseHandle(pi.Thread)
			return pi.Process, nil
		}
		if !errors.Is(err, errPrivilegeNotHeld) {
			return 0, fmt.Errorf("CreateProcessAsUser: %w", err)
		}
		fellBack = fmt.Errorf("%w: %v", ErrFellBack, err)
		// the command line buffer may have been modified; rebuild it
		if cmdline, err = windows.UTF16PtrFromString(a.spec.CommandLine); err != nil {
			return 0, err
		}
	}
	env := envBlock(baseEnv(nil, a.spec.Env))
	if err := windows.CreateProcess(nil, cmdline, nil, nil, a.inherit, flags, env, dir,
		&a.si.StartupInfo, &pi); err != nil {
		return 0, fmt.Errorf("CreateProcess: %w", err)
	}
	windows.CloseHandle(pi.Thread)
	return pi.Process, fellBack
}

// Spawn starts a process in pipe or ConPTY mode.
func (winPlatform) Spawn(spec ProcessSpec) (Process, error) {
	if spec.PTY != nil {
		return spawnPTY(spec)
	}
	return spawnPipes(spec)
}

func closeHandles(hs ...windows.Handle) {
	for _, h := range hs {
		if h != 0 {
			windows.CloseHandle(h)
		}
	}
}

// spawnPipes starts the process with separate stdin/stdout/stderr pipes.
// Only the three child ends are inherited (PROC_THREAD_ATTRIBUTE_HANDLE_LIST)
// so concurrent spawns cannot leak pipe handles into each other.
func spawnPipes(spec ProcessSpec) (Process, error) {
	sa := &windows.SecurityAttributes{InheritHandle: 1}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	var inR, inW, outR, outW, errR, errW windows.Handle
	if err := windows.CreatePipe(&inR, &inW, sa, 0); err != nil {
		return nil, err
	}
	if err := windows.CreatePipe(&outR, &outW, sa, 0); err != nil {
		closeHandles(inR, inW)
		return nil, err
	}
	if err := windows.CreatePipe(&errR, &errW, sa, 0); err != nil {
		closeHandles(inR, inW, outR, outW)
		return nil, err
	}
	// parent ends must not be inherited
	for _, h := range []windows.Handle{inW, outR, errR} {
		windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, 0)
	}
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		closeHandles(inR, inW, outR, outW, errR, errW)
		return nil, err
	}
	defer attrs.Delete()
	handles := []windows.Handle{inR, outW, errW}
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&handles[0]),
		uintptr(len(handles))*unsafe.Sizeof(handles[0])); err != nil {
		closeHandles(inR, inW, outR, outW, errR, errW)
		return nil, err
	}
	si := &windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.StartupInfo.Flags = windows.STARTF_USESTDHANDLES
	si.StartupInfo.StdInput = inR
	si.StartupInfo.StdOutput = outW
	si.StartupInfo.StdErr = errW

	h, err := createProcess(startArgs{spec: spec, si: si, inherit: true, flags: windows.CREATE_NO_WINDOW})
	closeHandles(inR, outW, errW)
	if h == 0 {
		closeHandles(inW, outR, errR)
		return nil, err
	}
	p := &winProc{
		handle: h,
		stdin:  os.NewFile(uintptr(inW), "stdin"),
		stdout: os.NewFile(uintptr(outR), "stdout"),
		stderr: os.NewFile(uintptr(errR), "stderr"),
	}
	return p, err // err is nil or wraps ErrFellBack
}
