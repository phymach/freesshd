package sshd

import (
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// idleConn closes the underlying connection when no data has been read or
// written for longer than timeout() seconds. timeout is re-read on every
// tick so a hot reload applies to existing connections as well.
type idleConn struct {
	net.Conn
	last    atomic.Int64 // unix nanoseconds
	timeout func() int
	stop    chan struct{}
	once    sync.Once
}

func newIdleConn(c net.Conn, timeout func() int) *idleConn {
	ic := &idleConn{Conn: c, timeout: timeout, stop: make(chan struct{})}
	ic.touch()
	go ic.watch()
	return ic
}

func (c *idleConn) touch() { c.last.Store(time.Now().UnixNano()) }

func (c *idleConn) watch() {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-c.stop:
			return
		case now := <-t.C:
			to := c.timeout()
			if to <= 0 {
				continue
			}
			if now.UnixNano()-c.last.Load() > int64(to)*int64(time.Second) {
				c.Close()
				return
			}
		}
	}
}

func (c *idleConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 {
		c.touch()
	}
	return n, err
}

func (c *idleConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if n > 0 {
		c.touch()
	}
	return n, err
}

func (c *idleConn) Close() error {
	c.once.Do(func() { close(c.stop) })
	return c.Conn.Close()
}
