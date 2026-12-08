//go:build windows

package platform

import (
	"os"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ptyInput closes the input pipe only once; closing it ends the session's
// input but keeps output flowing.
type ptyInput struct {
	f    *os.File
	once sync.Once
}

func (w *ptyInput) Write(b []byte) (int, error) { return w.f.Write(b) }
func (w *ptyInput) Close() error {
	var err error
	w.once.Do(func() { err = w.f.Close() })
	return err
}

// spawnPTY starts the process attached to a new pseudo console (ConPTY).
func spawnPTY(spec ProcessSpec) (Process, error) {
	cols, rows := spec.PTY.Cols, spec.PTY.Rows
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	if spec.PTY.Term != "" {
		spec.Env = append(append([]string(nil), spec.Env...), "TERM="+spec.PTY.Term)
	}

	// inR/outW are handed to the pseudo console, inW/outR stay with us.
	var inR, inW, outR, outW windows.Handle
	if err := windows.CreatePipe(&inR, &inW, nil, 0); err != nil {
		return nil, err
	}
	if err := windows.CreatePipe(&outR, &outW, nil, 0); err != nil {
		closeHandles(inR, inW)
		return nil, err
	}
	var hpc windows.Handle
	if err := windows.CreatePseudoConsole(windows.Coord{X: int16(cols), Y: int16(rows)}, inR, outW, 0, &hpc); err != nil {
		closeHandles(inR, inW, outR, outW)
		return nil, err
	}
	// The pseudo console duplicated these.
	closeHandles(inR, outW)

	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		windows.ClosePseudoConsole(hpc)
		closeHandles(inW, outR)
		return nil, err
	}
	defer attrs.Delete()
	// The attribute value is the HPCON itself, not a pointer to it.
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE,
		*(*unsafe.Pointer)(unsafe.Pointer(&hpc)), unsafe.Sizeof(hpc)); err != nil {
		windows.ClosePseudoConsole(hpc)
		closeHandles(inW, outR)
		return nil, err
	}
	si := &windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	// Null std handles so the child does not pick up ours instead of the
	// pseudo console.
	si.StartupInfo.Flags = windows.STARTF_USESTDHANDLES

	h, err := createProcess(startArgs{spec: spec, si: si, inherit: false})
	if h == 0 {
		windows.ClosePseudoConsole(hpc)
		closeHandles(inW, outR)
		return nil, err
	}
	in := &ptyInput{f: os.NewFile(uintptr(inW), "conpty-in")}
	p := &winProc{
		handle: h,
		hpc:    hpc,
		stdin:  in,
		stdout: os.NewFile(uintptr(outR), "conpty-out"),
	}
	p.onExit = func() {
		// Closing the pseudo console flushes and closes its output pipe,
		// so readers of Stdout see EOF.
		windows.ClosePseudoConsole(hpc)
		in.Close()
	}
	return p, err // nil or wraps ErrFellBack
}
