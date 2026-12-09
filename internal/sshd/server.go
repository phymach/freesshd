// Package sshd is the SSH server: connection admission, authentication,
// shell/exec, SFTP, SCP and port forwarding, following freeSSHd's rules.
package sshd

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/phymach/freesshd/internal/auth"
	"github.com/phymach/freesshd/internal/config"
	"github.com/phymach/freesshd/internal/hostkey"
	"github.com/phymach/freesshd/internal/logging"
	"github.com/phymach/freesshd/internal/platform"
	"github.com/phymach/freesshd/internal/sessions"
)

// Protocol is the sessions registry protocol name.
const Protocol = "SSH"

// Deps are the collaborators of the server.
type Deps struct {
	Cfg             func() *config.Config
	Log             *logging.Logger
	Sessions        *sessions.Registry
	Auth            *auth.Authenticator
	P               platform.Platform
	SaveHostKeyPath func(rsaPath string) error // persist an auto-generated key path
}

// Server is an SSH server that can be started and stopped repeatedly.
type Server struct {
	d Deps

	startMu sync.Mutex // serialises Start/Stop
	mu      sync.Mutex // guards the fields below
	ln      net.Listener
	signers []ssh.Signer
	done    chan struct{} // closed when the accept loop exits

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

// Start loads the host keys, listens on SSHListenAddress:SSHListenPort and
// starts accepting connections.
func (s *Server) Start() error {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	if s.Running() {
		return errors.New("SSH server is already running")
	}
	cfg := s.d.Cfg()
	signers, err := s.loadHostKeys(cfg)
	if err != nil {
		s.d.Log.Write("Error in starting SSH server: " + err.Error())
		return err
	}
	addr := net.JoinHostPort(cfg.SSH.ListenAddress, strconv.Itoa(cfg.SSH.ListenPort))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		s.d.Log.Write("Error in starting SSH server: " + err.Error())
		return err
	}
	done := make(chan struct{})
	s.mu.Lock()
	s.ln = ln
	s.signers = signers
	s.done = done
	s.mu.Unlock()
	s.warnCiphers(cfg)
	s.d.Log.Write("SSH server started.")
	go s.acceptLoop(ln, done)
	return nil
}

// Stop closes the listener and all SSH connections.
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
	s.d.Log.Write("SSH server stopped.")
	return err
}

// ConfigChanged is called after a configuration update; it repeats the
// unsupported-cipher warning when the cipher setting changed.
func (s *Server) ConfigChanged(old, new *config.Config) {
	if old.SSH.Ciphers != new.SSH.Ciphers && s.Running() {
		s.warnCiphers(new)
	}
}

func (s *Server) warnCiphers(cfg *config.Config) {
	if _, ok := Ciphers(cfg.SSH.Ciphers); !ok {
		s.d.Log.Write(fmt.Sprintf("Warning: cipher setting %d is not supported; using any.", cfg.SSH.Ciphers))
	}
}

func (s *Server) hostSigners() []ssh.Signer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.signers
}

// loadHostKeys loads RSAKeyPath and DSAKeyPath; when neither loads it
// generates an RSA 3072 key in BaseDir (design §4.8).
func (s *Server) loadHostKeys(cfg *config.Config) ([]ssh.Signer, error) {
	var signers []ssh.Signer
	for _, p := range []string{cfg.SSH.RSAKeyPath, cfg.SSH.DSAKeyPath} {
		if p == "" {
			continue
		}
		k, err := hostkey.Load(p)
		if err != nil {
			s.d.Log.Write(fmt.Sprintf("Could not load host key %s: %v", p, err))
			continue
		}
		signers = append(signers, k)
	}
	if len(signers) > 0 {
		return signers, nil
	}
	path := cfg.BaseDir + "RSAKey.cfg"
	pem, err := hostkey.Generate("rsa", 3072)
	if err != nil {
		return nil, fmt.Errorf("generate host key: %w", err)
	}
	if err := hostkey.WriteFile(path, pem); err != nil {
		return nil, fmt.Errorf("write host key: %w", err)
	}
	k, err := hostkey.Load(path)
	if err != nil {
		return nil, err
	}
	if s.d.SaveHostKeyPath != nil {
		if err := s.d.SaveHostKeyPath(path); err != nil {
			s.d.Log.Write(fmt.Sprintf("Could not save host key path %s: %v", path, err))
		}
	}
	s.d.Log.Write("Generated new RSA host key: " + path)
	return []ssh.Signer{k}, nil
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
		s.d.Log.Write(fmt.Sprintf("Warning: %d SSH connection(s) did not finish within %d seconds.",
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
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		s.admit(nc)
	}
}
