package sshd

import (
	"io"
	"net"
	"strconv"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/phymach/freesshd/go/internal/logging"
	"github.com/phymach/freesshd/go/internal/policy"
)

type directTCPIPMsg struct {
	Host     string
	Port     uint32
	OrigIP   string
	OrigPort uint32
}

type tcpipForwardMsg struct {
	Addr string
	Port uint32
}

type tcpipForwardReply struct{ Port uint32 }

type forwardedTCPIPMsg struct {
	Addr       string
	Port       uint32
	OriginAddr string
	OriginPort uint32
}

// pipe copies in both directions and closes both ends when done.
func pipe(a io.ReadWriteCloser, b io.ReadWriteCloser) {
	var once sync.Once
	closeBoth := func() { a.Close(); b.Close() }
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); io.Copy(a, b); once.Do(closeBoth) }()
	go func() { defer wg.Done(); io.Copy(b, a); once.Do(closeBoth) }()
	wg.Wait()
}

// handleDirectTCPIP handles local forwarding (ssh -L), design §4.6.
func (cs *connState) handleDirectTCPIP(nch ssh.NewChannel) {
	var m directTCPIPMsg
	if err := ssh.Unmarshal(nch.ExtraData(), &m); err != nil {
		nch.Reject(ssh.ConnectionFailed, "bad request")
		return
	}
	r := policy.LocalForward(cs.cfg(), cs.user(), m.Host)
	cs.apply(r, logging.SvcTunnel)
	if !r.Allowed {
		nch.Reject(ssh.Prohibited, "port forwarding is not allowed")
		return
	}
	cs.s.d.Sessions.AddService(cs.id, "tunnel")
	target := net.JoinHostPort(m.Host, strconv.Itoa(int(m.Port)))
	tc, err := net.DialTimeout("tcp", target, 10*time.Second)
	if err != nil {
		nch.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	ch, reqs, err := nch.Accept()
	if err != nil {
		tc.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	pipe(ch, tc)
}

func forwardKey(addr string, port uint32) string {
	return net.JoinHostPort(addr, strconv.Itoa(int(port)))
}

func (cs *connState) handleGlobalRequests(reqs <-chan *ssh.Request) {
	for req := range reqs {
		switch req.Type {
		case "tcpip-forward":
			cs.tcpipForward(req)
		case "cancel-tcpip-forward":
			var m tcpipForwardMsg
			ok := false
			if ssh.Unmarshal(req.Payload, &m) == nil {
				key := forwardKey(m.Addr, m.Port)
				cs.fmu.Lock()
				if ln, found := cs.forwards[key]; found {
					ln.Close()
					delete(cs.forwards, key)
					ok = true
				}
				cs.fmu.Unlock()
			}
			reply(req, ok)
		default:
			reply(req, false)
		}
	}
}

// tcpipForward handles remote forwarding (ssh -R), design §4.6.
func (cs *connState) tcpipForward(req *ssh.Request) {
	var m tcpipForwardMsg
	if err := ssh.Unmarshal(req.Payload, &m); err != nil {
		reply(req, false)
		return
	}
	cfg := cs.cfg()
	r := policy.RemoteForward(cfg, cs.user(), m.Addr)
	cs.apply(r, logging.SvcTunnel)
	if !r.Allowed {
		reply(req, false)
		return
	}
	bind := m.Addr
	if cfg.Tunnel.RemoteTunnelOnly == 1 && (bind == "" || bind == "localhost") {
		bind = "127.0.0.1"
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(bind, strconv.Itoa(int(m.Port))))
	if err != nil {
		reply(req, false)
		return
	}
	port := uint32(ln.Addr().(*net.TCPAddr).Port)
	cs.fmu.Lock()
	cs.forwards[forwardKey(m.Addr, port)] = ln
	cs.fmu.Unlock()
	cs.s.d.Sessions.AddService(cs.id, "tunnel")
	if m.Port == 0 {
		if req.WantReply {
			req.Reply(true, ssh.Marshal(tcpipForwardReply{Port: port}))
		}
	} else {
		reply(req, true)
	}
	go cs.acceptForwarded(ln, m.Addr, port)
}

func (cs *connState) acceptForwarded(ln net.Listener, addr string, port uint32) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			oip, oport := "", 0
			if ta, ok := c.RemoteAddr().(*net.TCPAddr); ok {
				oip, oport = ta.IP.String(), ta.Port
			}
			payload := ssh.Marshal(forwardedTCPIPMsg{Addr: addr, Port: port, OriginAddr: oip, OriginPort: uint32(oport)})
			ch, reqs, err := cs.sconn.OpenChannel("forwarded-tcpip", payload)
			if err != nil {
				c.Close()
				return
			}
			go ssh.DiscardRequests(reqs)
			pipe(ch, c)
		}(c)
	}
}

// closeForwards closes all remote forward listeners of the connection.
func (cs *connState) closeForwards() {
	cs.fmu.Lock()
	defer cs.fmu.Unlock()
	for k, ln := range cs.forwards {
		ln.Close()
		delete(cs.forwards, k)
	}
}
