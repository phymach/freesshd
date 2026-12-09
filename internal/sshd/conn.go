package sshd

import (
	"net"
	"sync"

	"golang.org/x/crypto/ssh"

	"github.com/phymach/freesshd/internal/config"
	"github.com/phymach/freesshd/internal/logging"
	"github.com/phymach/freesshd/internal/policy"
)

// remoteIP returns the IP part of a remote address.
func remoteIP(a net.Addr) string {
	if a == nil {
		return ""
	}
	if ta, ok := a.(*net.TCPAddr); ok {
		return ta.IP.String()
	}
	h, _, err := net.SplitHostPort(a.String())
	if err != nil {
		return a.String()
	}
	return h
}

// admit applies the connection limit and host restrictions (design §4.1
// steps 2-4). It runs on the accept goroutine so that counting and
// registering a connection cannot race with other admissions.
func (s *Server) admit(nc net.Conn) {
	cfg := s.d.Cfg()
	ip := remoteIP(nc.RemoteAddr())
	peer := logging.Peer{IP: ip}
	if policy.MaxConnExceeded(s.d.Sessions.Count(Protocol), cfg.SSH.MaxConnections) {
		s.d.Log.User(peer, "too many SSH connections.")
		nc.Close()
		return
	}
	if !policy.CheckHost(ip, cfg.Access.HostRestrictions, cfg.Access.HostRestrictionsAllow == 1) {
		s.d.Log.Conn(peer, logging.ProtoSSH, logging.HostRestriction, 0)
		nc.Close()
		return
	}
	s.d.Log.Conn(peer, logging.ProtoSSH, logging.Connecting, 0)
	id := s.d.Sessions.Add(Protocol, nc.RemoteAddr().String(), func() { nc.Close() })
	s.conns.Add(1) // before the goroutine: Stop waits for it
	go s.serve(id, nc, ip)
}

// connState is the per-connection state after authentication.
type connState struct {
	s     *Server
	id    uint64
	ip    string
	login string // user name as sent by the client
	sconn *ssh.ServerConn
	auth  *authState

	fmu      sync.Mutex
	forwards map[string]net.Listener
}

func (cs *connState) cfg() *config.Config { return cs.s.d.Cfg() }

// user returns the configured user from the current snapshot (nil if it has
// been deleted since login).
func (cs *connState) user() *config.User { return cs.cfg().FindUser(cs.login) }

func (cs *connState) peer() logging.Peer { return logging.Peer{IP: cs.ip, Login: cs.login} }

// apply writes the log entries a policy.Result asks for.
func (cs *connState) apply(r policy.Result, svc logging.Service) {
	log := cs.s.d.Log
	if r.UserLog != "" {
		log.User(cs.peer(), r.UserLog)
	}
	if r.UserUnknown {
		log.Conn(cs.peer(), logging.ProtoSSH, logging.UserUnknown, 0)
	}
	if r.ServiceLog {
		log.Service(cs.login, svc, r.Allowed)
	}
}

// serve runs the SSH handshake and dispatches channels (design §4.1 5-8).
func (s *Server) serve(id uint64, nc net.Conn, ip string) {
	// Outermost defer: runs last, after the session removal and the log.
	defer s.conns.Done()
	defer s.d.Sessions.Remove(id)
	cfg := s.d.Cfg()
	var conn net.Conn = nc
	if cfg.SSH.Timeout > 0 {
		conn = newIdleConn(nc, func() int { return s.d.Cfg().SSH.Timeout })
	}
	st := newAuthState()
	sc := s.serverConfig(cfg, st, ip)
	sconn, chans, reqs, err := ssh.NewServerConn(conn, sc)
	if err != nil {
		conn.Close()
		st.closeToken()
		return
	}
	cs := &connState{s: s, id: id, ip: ip, login: sconn.User(), sconn: sconn, auth: st,
		forwards: map[string]net.Listener{}}
	s.d.Sessions.SetUser(id, cs.login)

	go cs.handleGlobalRequests(reqs)
	var wg sync.WaitGroup
	for nch := range chans {
		switch nch.ChannelType() {
		case "session":
			wg.Add(1)
			go func(nch ssh.NewChannel) {
				defer wg.Done()
				cs.handleSession(nch)
			}(nch)
		case "direct-tcpip":
			go cs.handleDirectTCPIP(nch)
		default:
			nch.Reject(ssh.UnknownChannelType, "unknown channel type")
		}
	}
	sconn.Close()
	cs.closeForwards()
	wg.Wait()
	s.d.Log.Conn(cs.peer(), logging.ProtoSSH, logging.Disconnect, 0)
	st.closeToken()
}
