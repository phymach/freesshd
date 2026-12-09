// Package telnetd is the Telnet server of freeSSHd: admission rules shared
// with SSH, login prompt, and a shell on a pseudo console.
package telnetd

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/phymach/freesshd/internal/auth"
	"github.com/phymach/freesshd/internal/config"
	"github.com/phymach/freesshd/internal/logging"
	"github.com/phymach/freesshd/internal/platform"
	"github.com/phymach/freesshd/internal/sessions"
)

// Protocol is the sessions registry protocol name.
const Protocol = "Telnet"

// Deps are the collaborators of the server.
type Deps struct {
	Cfg      func() *config.Config
	Log      *logging.Logger
	Sessions *sessions.Registry
	Auth     *auth.Authenticator
	P        platform.Platform
}

// Server is a Telnet server that can be started and stopped repeatedly.
type Server struct {
	d Deps

	startMu sync.Mutex
	mu      sync.Mutex
	ln      net.Listener
	done    chan struct{}

	conns sync.WaitGroup // one count per serve goroutine
}

// stopTimeout bounds how long Stop waits for the connection handlers to
// finish (tests shorten it, see export_test.go).
var stopTimeout = 10 * time.Second

// New creates a stopped server.
func New(d Deps) *Server { return &Server{d: d} }

// Running reports whether the server is listening.
func (s *Server) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ln != nil
}

// Addr returns the listening address or nil.
func (s *Server) Addr() net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln == nil {
		return nil
	}
	return s.ln.Addr()
}

// Start listens on TelnetListenAddress:TelnetListenPort.
func (s *Server) Start() error {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	if s.Running() {
		return errors.New("Telnet server is already running")
	}
	cfg := s.d.Cfg()
	addr := net.JoinHostPort(cfg.Telnet.ListenAddress, strconv.Itoa(cfg.Telnet.ListenPort))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		s.d.Log.Write("Error in starting telnet server: " + err.Error())
		return err
	}
	done := make(chan struct{})
	s.mu.Lock()
	s.ln, s.done = ln, done
	s.mu.Unlock()
	s.d.Log.Write("Telnet server started.")
	go s.acceptLoop(ln, done)
	return nil
}

// Stop closes the listener and all Telnet connections.
func (s *Server) Stop() error {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	s.mu.Lock()
	ln, done := s.ln, s.done
	s.ln = nil
	s.mu.Unlock()
	if ln == nil {
		return nil
	}
	err := ln.Close()
	<-done
	s.d.Sessions.CloseAll(Protocol)
	s.waitConns()
	s.d.Log.Write("Telnet server stopped.")
	return err
}

// waitConns waits until every serve goroutine has returned (its session is
// removed from the registry and its shell has been waited for), at most
// stopTimeout. Handlers still running after that keep running to the end.
func (s *Server) waitConns() {
	ch := make(chan struct{})
	go func() {
		s.conns.Wait()
		close(ch)
	}()
	timer := time.NewTimer(stopTimeout)
	defer timer.Stop()
	select {
	case <-ch:
	case <-timer.C:
		s.d.Log.Write(fmt.Sprintf("Warning: %d Telnet connection(s) did not finish within %d seconds.",
			s.d.Sessions.Count(Protocol), int(stopTimeout/time.Second)))
	}
}

func (s *Server) acceptLoop(ln net.Listener, done chan struct{}) {
	defer close(done)
	for {
		nc, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		s.admit(nc)
	}
}
