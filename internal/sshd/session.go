package sshd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/phymach/freesshd/internal/auth"
	"github.com/phymach/freesshd/internal/config"
	"github.com/phymach/freesshd/internal/logging"
	"github.com/phymach/freesshd/internal/platform"
	"github.com/phymach/freesshd/internal/policy"
)

const prohibited = "This service is prohibited.\r\n"

type ptyReqMsg struct {
	Term     string
	Cols     uint32
	Rows     uint32
	Width    uint32
	Height   uint32
	Modelist string
}

type windowChangeMsg struct {
	Cols   uint32
	Rows   uint32
	Width  uint32
	Height uint32
}

type envMsg struct {
	Name  string
	Value string
}

type execMsg struct{ Command string }

type subsystemMsg struct{ Name string }

type exitStatusMsg struct{ Status uint32 }

func sendExit(ch ssh.Channel, code int) {
	ch.SendRequest("exit-status", false, ssh.Marshal(exitStatusMsg{Status: uint32(code)}))
}

// session is one "session" channel.
type session struct {
	cs  *connState
	ch  ssh.Channel
	pty *platform.PTYSpec
	env []string

	mu      sync.Mutex
	proc    platform.Process
	waited  chan struct{} // closed when proc.Wait has returned
	started bool
}

func (cs *connState) handleSession(nch ssh.NewChannel) {
	ch, reqs, err := nch.Accept()
	if err != nil {
		return
	}
	ss := &session{cs: cs, ch: ch}
	for req := range reqs {
		ss.handleRequest(req)
	}
	// The channel or connection is gone: stop a still running process.
	// Wait for it as well, so that the connection handler (and Server.Stop)
	// ends only after the process has been waited for.
	ss.mu.Lock()
	p, waited := ss.proc, ss.waited
	ss.mu.Unlock()
	if p != nil {
		p.Kill()
		<-waited
	}
}

func reply(req *ssh.Request, ok bool) {
	if req.WantReply {
		req.Reply(ok, nil)
	}
}

func allowedEnv(name string) bool {
	return name == "LANG" || name == "TERM" || strings.HasPrefix(name, "LC_")
}

func (ss *session) handleRequest(req *ssh.Request) {
	switch req.Type {
	case "pty-req":
		var m ptyReqMsg
		if err := ssh.Unmarshal(req.Payload, &m); err != nil {
			reply(req, false)
			return
		}
		ss.pty = &platform.PTYSpec{Term: m.Term, Cols: int(m.Cols), Rows: int(m.Rows)}
		reply(req, true)
	case "window-change":
		var m windowChangeMsg
		if err := ssh.Unmarshal(req.Payload, &m); err == nil {
			ss.mu.Lock()
			p := ss.proc
			ss.mu.Unlock()
			if p != nil {
				p.Resize(int(m.Cols), int(m.Rows))
			} else if ss.pty != nil {
				ss.pty.Cols, ss.pty.Rows = int(m.Cols), int(m.Rows)
			}
		}
		reply(req, true)
	case "env":
		var m envMsg
		if err := ssh.Unmarshal(req.Payload, &m); err == nil && allowedEnv(m.Name) {
			ss.env = append(ss.env, m.Name+"="+m.Value)
		}
		reply(req, true)
	case "shell", "exec":
		if ss.started {
			reply(req, false)
			return
		}
		cmd := ""
		if req.Type == "exec" {
			var m execMsg
			if err := ssh.Unmarshal(req.Payload, &m); err != nil {
				reply(req, false)
				return
			}
			cmd = m.Command
		}
		ss.started = true
		if strings.HasPrefix(cmd, "scp ") {
			reply(req, true)
			go ss.runSCP(cmd)
			return
		}
		ss.startShell(req, cmd)
	case "subsystem":
		var m subsystemMsg
		if err := ssh.Unmarshal(req.Payload, &m); err != nil || m.Name != "sftp" || ss.started {
			reply(req, false)
			return
		}
		ss.startSFTP(req)
	default:
		reply(req, false)
	}
}

// homeDir expands SFTPHomePath for the current user.
func (cs *connState) homeDir(u *config.User) (string, error) {
	return auth.ExpandHome(cs.cfg().SFTP.HomePath, u.Name, cs.s.d.P)
}

func (ss *session) startShell(req *ssh.Request, cmd string) {
	cs := ss.cs
	u := cs.user()
	r := policy.Shell(u)
	cs.apply(r, logging.SvcShell)
	if !r.Allowed {
		reply(req, true)
		io.WriteString(ss.ch, prohibited)
		sendExit(ss.ch, 1)
		ss.ch.Close()
		return
	}
	cfg := cs.cfg()
	svc := "shell"
	if cmd != "" {
		svc = "exec"
	}
	cs.s.d.Sessions.AddService(cs.id, svc)
	spec := platform.ProcessSpec{
		CommandLine: platform.BuildCommandLine(cfg.SSH.CMD, cmd),
		Env:         ss.env,
		PTY:         ss.pty,
	}
	if home, err := cs.homeDir(u); err == nil {
		if fi, err := os.Stat(home); err == nil && fi.IsDir() {
			spec.Dir = home
		}
	}
	if u.Auth == config.AuthNT {
		spec.Token = cs.auth.getToken()
	}
	proc, err := cs.s.d.P.Spawn(spec)
	if proc == nil {
		cs.s.d.Log.Write(fmt.Sprintf("Could not start %s for user %s: %v", svc, cs.login, err))
		reply(req, false)
		ss.ch.Close()
		return
	}
	if errors.Is(err, platform.ErrFellBack) {
		cs.s.d.Log.Write(fmt.Sprintf("Warning: cannot start process as %s (not running as SYSTEM); using service account.", u.Name))
	}
	waited := make(chan struct{})
	ss.mu.Lock()
	ss.proc = proc
	ss.waited = waited
	ss.mu.Unlock()
	reply(req, true)
	go ss.pump(proc, waited)
}

// pump copies data between the channel and the process and reports the
// exit status when the process ends. It closes waited as soon as proc.Wait
// has returned.
func (ss *session) pump(proc platform.Process, waited chan<- struct{}) {
	ch := ss.ch
	go func() {
		io.Copy(proc.Stdin(), ch)
		proc.Stdin().Close()
	}()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		io.Copy(ch, proc.Stdout())
	}()
	if e := proc.Stderr(); e != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			io.Copy(ch.Stderr(), e)
		}()
	}
	code, _ := proc.Wait()
	close(waited)
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second): // grandchildren may hold the pipes open
	}
	sendExit(ch, code)
	ch.Close()
}
