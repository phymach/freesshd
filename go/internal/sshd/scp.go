package sshd

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/phymach/freesshd/go/internal/jailfs"
	"github.com/phymach/freesshd/go/internal/logging"
	"github.com/phymach/freesshd/go/internal/policy"
)

type scpOpts struct {
	to, from, recursive, preserve, dir bool
	target                             string
}

var errSCPUnsupported = errors.New("unsupported option")

func parseSCP(cmd string) (scpOpts, error) {
	var o scpOpts
	fields := strings.Fields(cmd)[1:]
	i := 0
	for ; i < len(fields); i++ {
		f := fields[i]
		if f == "--" {
			i++
			break
		}
		if !strings.HasPrefix(f, "-") || f == "-" {
			break
		}
		for _, c := range f[1:] {
			switch c {
			case 't':
				o.to = true
			case 'f':
				o.from = true
			case 'r':
				o.recursive = true
			case 'p':
				o.preserve = true
			case 'd':
				o.dir = true
			case 'v':
			default:
				return o, errSCPUnsupported
			}
		}
	}
	o.target = strings.Join(fields[i:], " ")
	if len(o.target) >= 2 && (o.target[0] == '\'' || o.target[0] == '"') && o.target[len(o.target)-1] == o.target[0] {
		o.target = o.target[1 : len(o.target)-1]
	}
	if o.to == o.from || o.target == "" {
		return o, errSCPUnsupported
	}
	return o, nil
}

// scpConn is one SCP transfer over a session channel.
type scpConn struct {
	ss   *session
	r    *bufio.Reader
	w    io.Writer
	jail jailfs.FS
	opts scpOpts
}

func (ss *session) runSCP(cmd string) {
	cs := ss.cs
	ch := ss.ch
	finish := func(code int) {
		sendExit(ch, code)
		ch.Close()
	}
	u := cs.user()
	r := policy.SFTP(u)
	cs.apply(r, logging.SvcSFTP)
	if !r.Allowed {
		io.WriteString(ch, "\x01scp: "+strings.TrimRight(prohibited, "\r\n")+"\n")
		finish(1)
		return
	}
	opts, err := parseSCP(cmd)
	if err != nil {
		io.WriteString(ch, "\x01scp: unsupported option\n")
		finish(1)
		return
	}
	jail, err := cs.jail()
	if err != nil {
		cs.s.d.Log.User(cs.peer(), "home directory could not be resolved.")
		io.WriteString(ch, "\x01scp: home directory could not be resolved\n")
		finish(1)
		return
	}
	cs.s.d.Sessions.AddService(cs.id, "scp")
	sc := &scpConn{ss: ss, r: bufio.NewReader(ch), w: ch, jail: jail, opts: opts}
	if opts.to {
		err = sc.sink()
	} else {
		err = sc.source()
	}
	if err != nil {
		finish(1)
		return
	}
	finish(0)
}

func (sc *scpConn) ack() error { _, err := sc.w.Write([]byte{0}); return err }

func (sc *scpConn) fail(msg string) error {
	io.WriteString(sc.w, "\x01scp: "+msg+"\n")
	return errors.New(msg)
}

// readAck reads the client's response byte (0 ok, 1 warning, 2 error).
func (sc *scpConn) readAck() error {
	b, err := sc.r.ReadByte()
	if err != nil {
		return err
	}
	if b == 0 {
		return nil
	}
	line, _ := sc.r.ReadString('\n')
	if b == 1 {
		return nil
	}
	return errors.New(strings.TrimSpace(line))
}

func (sc *scpConn) logf(verb, abs string) {
	cs := sc.ss.cs
	cs.s.d.Log.User(cs.peer(), verb+" "+sc.jail.Rel(abs)+" ("+abs+")")
}

// sink receives files (scp -t).
func (sc *scpConn) sink() error {
	root, err := sc.jail.Resolve(sc.opts.target)
	if err != nil {
		return sc.fail(sc.opts.target + ": permission denied")
	}
	fi, statErr := os.Stat(root)
	isDir := statErr == nil && fi.IsDir()
	if sc.opts.dir && !isDir {
		return sc.fail(sc.opts.target + ": not a directory")
	}
	if err := sc.ack(); err != nil {
		return err
	}
	stack := []string{root}
	var mtime, atime time.Time
	var haveTimes bool
	first := true
	for {
		line, err := sc.r.ReadString('\n')
		if err == io.EOF && line == "" {
			return nil
		}
		if err != nil {
			return err
		}
		line = strings.TrimRight(line, "\n")
		if line == "" {
			continue
		}
		switch line[0] {
		case 0x01, 0x02:
			continue
		case 'T':
			var m, ms, a, as int64
			if _, err := fmt.Sscanf(line[1:], "%d %d %d %d", &m, &ms, &a, &as); err != nil {
				return sc.fail("bad time message")
			}
			mtime, atime, haveTimes = time.Unix(m, 0), time.Unix(a, 0), true
			if err := sc.ack(); err != nil {
				return err
			}
			continue
		case 'E':
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
			if err := sc.ack(); err != nil {
				return err
			}
			continue
		case 'C', 'D':
		default:
			return sc.fail("protocol error")
		}
		parts := strings.SplitN(line[1:], " ", 3)
		if len(parts) != 3 || strings.ContainsAny(parts[2], `/\`) || parts[2] == ".." || parts[2] == "." {
			return sc.fail("bad file message")
		}
		mode, _ := strconv.ParseUint(parts[0], 8, 32)
		size, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || size < 0 {
			return sc.fail("bad file size")
		}
		dest := stack[len(stack)-1]
		if !(first && !isDir) {
			dest = joinChild(dest, parts[2])
		}
		first = false
		if _, err := sc.jail.Resolve(sc.jail.Rel(dest)); err != nil {
			return sc.fail(parts[2] + ": permission denied")
		}
		if line[0] == 'D' {
			if !sc.opts.recursive {
				return sc.fail("received directory without -r")
			}
			if err := os.MkdirAll(dest, 0o755); err != nil {
				return sc.fail(parts[2] + ": " + err.Error())
			}
			stack = append(stack, dest)
			isDir = true
			if err := sc.ack(); err != nil {
				return err
			}
			continue
		}
		sc.logf("is uploading", dest)
		if err := sc.receiveFile(dest, os.FileMode(mode&0o777), size); err != nil {
			return err
		}
		if haveTimes && sc.opts.preserve {
			os.Chtimes(dest, atime, mtime)
		}
		haveTimes = false
	}
}

func joinChild(dir, name string) string {
	return dir + string(os.PathSeparator) + name
}

func (sc *scpConn) receiveFile(dest string, mode os.FileMode, size int64) error {
	if mode == 0 {
		mode = 0o644
	}
	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return sc.fail(filepath.Base(dest) + ": " + err.Error())
	}
	if err := sc.ack(); err != nil {
		f.Close()
		return err
	}
	_, cerr := io.CopyN(f, sc.r, size)
	f.Close()
	if cerr != nil {
		return cerr
	}
	if err := sc.readAck(); err != nil {
		return err
	}
	return sc.ack()
}
