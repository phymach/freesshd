package telnetd

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/phymach/freesshd/internal/auth"
	"github.com/phymach/freesshd/internal/config"
	"github.com/phymach/freesshd/internal/logging"
	"github.com/phymach/freesshd/internal/platform"
	"github.com/phymach/freesshd/internal/policy"
)

const maxLoginAttempts = 3

func remoteIP(a net.Addr) string {
	if ta, ok := a.(*net.TCPAddr); ok {
		return ta.IP.String()
	}
	h, _, err := net.SplitHostPort(a.String())
	if err != nil {
		return a.String()
	}
	return h
}

// admit applies the connection limit and host restrictions (design §4.7
// step 1) on the accept goroutine.
func (s *Server) admit(nc net.Conn) {
	cfg := s.d.Cfg()
	ip := remoteIP(nc.RemoteAddr())
	peer := logging.Peer{IP: ip}
	if policy.MaxConnExceeded(s.d.Sessions.Count(Protocol), cfg.Telnet.MaxConnections) {
		s.d.Log.User(peer, "too many Telnet connections.")
		nc.Close()
		return
	}
	if !policy.CheckHost(ip, cfg.Access.HostRestrictions, cfg.Access.HostRestrictionsAllow == 1) {
		s.d.Log.Conn(peer, logging.ProtoTelnet, logging.HostRestriction, 0)
		nc.Close()
		return
	}
	s.d.Log.Conn(peer, logging.ProtoTelnet, logging.Connecting, 0)
	id := s.d.Sessions.Add(Protocol, nc.RemoteAddr().String(), func() { nc.Close() })
	s.conns.Add(1) // before the goroutine: Stop waits for it
	go s.serve(id, nc, ip)
}

// idleConn closes the connection after TelnetTimeout seconds without I/O.
type idleConn struct {
	net.Conn
	last atomic.Int64
	stop chan struct{}
	once sync.Once
}

func newIdleConn(c net.Conn, timeout func() int) *idleConn {
	ic := &idleConn{Conn: c, stop: make(chan struct{})}
	ic.last.Store(time.Now().UnixNano())
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-ic.stop:
				return
			case now := <-t.C:
				if to := timeout(); to > 0 && now.UnixNano()-ic.last.Load() > int64(to)*int64(time.Second) {
					ic.Close()
					return
				}
			}
		}
	}()
	return ic
}

func (c *idleConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 {
		c.last.Store(time.Now().UnixNano())
	}
	return n, err
}

func (c *idleConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if n > 0 {
		c.last.Store(time.Now().UnixNano())
	}
	return n, err
}

func (c *idleConn) Close() error {
	c.once.Do(func() { close(c.stop) })
	return c.Conn.Close()
}

// bannerText implements FR-18 with CRLF line endings.
func bannerText(b string) string {
	if b == "" {
		return ""
	}
	if fi, err := os.Stat(b); err == nil && fi.Mode().IsRegular() {
		if data, err := os.ReadFile(b); err == nil {
			b = string(data)
		}
	}
	b = strings.ReplaceAll(b, "\r\n", "\n")
	if !strings.HasSuffix(b, "\n") {
		b += "\n"
	}
	return strings.ReplaceAll(b, "\n", "\r\n")
}

// readLine reads a line terminated by CR (or LF). With echo the typed
// characters are echoed back; backspace/DEL edit the line.
func readLine(r *reader, w io.Writer, echo bool) (string, error) {
	var buf []byte
	for {
		b, err := r.ReadByte()
		if err != nil {
			return "", err
		}
		switch b {
		case '\r', '\n':
			io.WriteString(w, "\r\n")
			return string(buf), nil
		case 8, 127:
			if len(buf) > 0 {
				buf = buf[:len(buf)-1]
				if echo {
					io.WriteString(w, "\b \b")
				}
			}
		default:
			if b < 32 || len(buf) >= 256 {
				continue
			}
			buf = append(buf, b)
			if echo {
				w.Write([]byte{b})
			}
		}
	}
}

// serve handles one Telnet connection (design §4.7 steps 2-5).
func (s *Server) serve(id uint64, nc net.Conn, ip string) {
	// Outermost defer: runs last, after the session removal and the log.
	defer s.conns.Done()
	defer s.d.Sessions.Remove(id)
	cfg := s.d.Cfg()
	var conn net.Conn = nc
	if cfg.Telnet.Timeout > 0 {
		conn = newIdleConn(nc, func() int { return s.d.Cfg().Telnet.Timeout })
	}
	defer conn.Close()
	login := ""
	defer func() {
		s.d.Log.Conn(logging.Peer{IP: ip, Login: login}, logging.ProtoTelnet, logging.Disconnect, 0)
	}()

	r := newReader(conn)
	if _, err := conn.Write(negotiation); err != nil {
		return
	}
	if b := bannerText(cfg.Telnet.Banner); b != "" {
		io.WriteString(conn, b)
	}

	var user *config.User
	var token platform.Token
	for attempt := 0; attempt < maxLoginAttempts && user == nil; attempt++ {
		io.WriteString(conn, "login: ")
		name, err := readLine(r, conn, true)
		if err != nil {
			return
		}
		io.WriteString(conn, "password: ")
		pw, err := readLine(r, conn, false)
		if err != nil {
			return
		}
		login = name
		peer := logging.Peer{IP: ip, Login: login}
		u, tok, out := s.d.Auth.Password(name, pw)
		switch out {
		case auth.PwOK:
			if !u.Shell {
				if tok != nil {
					tok.Close()
				}
				s.d.Log.User(peer, " doesn't have shell access.")
				return
			}
			user, token = u, tok
			continue
		case auth.PwUnknownUser:
			s.d.Log.Conn(peer, logging.ProtoTelnet, logging.UserUnknown, 0)
		case auth.PwPubkeyOnly:
			s.d.Log.User(peer, "public key authentication only (not supported by Telnet).")
		default:
			s.d.Log.Conn(peer, logging.ProtoTelnet, logging.BadPass, 0)
		}
		io.WriteString(conn, "Login incorrect.\r\n")
	}
	if user == nil {
		return
	}
	if token != nil {
		defer token.Close()
	}
	s.d.Log.Conn(logging.Peer{IP: ip, Login: login}, logging.ProtoTelnet, logging.Success, logging.MethodPassword)
	s.d.Sessions.SetUser(id, login)
	s.d.Sessions.AddService(id, "shell")
	s.runShell(conn, r, user, token)
}

func (s *Server) runShell(conn net.Conn, r *reader, u *config.User, token platform.Token) {
	cfg := s.d.Cfg()
	cols, rows := r.size()
	spec := platform.ProcessSpec{
		CommandLine: platform.BuildCommandLine(cfg.Telnet.CMD, ""),
		PTY:         &platform.PTYSpec{Term: "vt100", Cols: cols, Rows: rows},
	}
	if home, err := auth.ExpandHome(cfg.SFTP.HomePath, u.Name, s.d.P); err == nil {
		if fi, err := os.Stat(home); err == nil && fi.IsDir() {
			spec.Dir = home
		}
	}
	if u.Auth == config.AuthNT {
		spec.Token = token
	}
	proc, err := s.d.P.Spawn(spec)
	if proc == nil {
		s.d.Log.Write(fmt.Sprintf("Could not start shell for user %s: %v", u.Name, err))
		return
	}
	if errors.Is(err, platform.ErrFellBack) {
		s.d.Log.Write(fmt.Sprintf("Warning: cannot start process as %s (not running as SYSTEM); using service account.", u.Name))
	}
	r.onResize = func(c, rw int) { proc.Resize(c, rw) }

	// The process must be waited for concurrently: on Windows the ConPTY
	// output only reaches EOF after Wait has closed the pseudo console.
	inDone := make(chan struct{})
	outDone := make(chan struct{})
	exited := make(chan struct{})
	go func() {
		io.Copy(proc.Stdin(), r)
		close(inDone)
	}()
	go func() {
		io.Copy(iacWriter{conn}, proc.Stdout())
		close(outDone)
	}()
	go func() {
		proc.Wait()
		close(exited)
	}()
	select {
	case <-exited:
		// let the remaining output drain before hanging up
		select {
		case <-outDone:
		case <-time.After(3 * time.Second):
		}
	case <-inDone: // client went away
	case <-outDone:
	}
	conn.Close()
	proc.Kill()
	<-exited
}
