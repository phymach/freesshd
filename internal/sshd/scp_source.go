package sshd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// source sends files (scp -f).
func (sc *scpConn) source() error {
	abs, err := sc.jail.Resolve(sc.opts.target)
	if err != nil {
		return sc.fail(sc.opts.target + ": permission denied")
	}
	// wait for the client's initial "ready" byte
	if err := sc.readAck(); err != nil {
		return err
	}
	return sc.sendPath(abs)
}

func (sc *scpConn) sendTimes(fi os.FileInfo) error {
	if !sc.opts.preserve {
		return nil
	}
	t := fi.ModTime().Unix()
	if _, err := fmt.Fprintf(sc.w, "T%d 0 %d 0\n", t, t); err != nil {
		return err
	}
	return sc.readAck()
}

func (sc *scpConn) sendPath(abs string) error {
	fi, err := os.Stat(abs)
	if err != nil {
		return sc.fail(filepath.Base(abs) + ": No such file or directory")
	}
	name := filepath.Base(abs)
	if fi.IsDir() {
		if !sc.opts.recursive {
			return sc.fail(name + ": not a regular file")
		}
		if err := sc.sendTimes(fi); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(sc.w, "D%04o 0 %s\n", fi.Mode().Perm(), name); err != nil {
			return err
		}
		if err := sc.readAck(); err != nil {
			return err
		}
		entries, err := os.ReadDir(abs)
		if err != nil {
			return sc.fail(name + ": " + err.Error())
		}
		for _, e := range entries {
			child := filepath.Join(abs, e.Name())
			// re-check every child against the jail (symlinks)
			if _, err := sc.jail.Resolve(sc.jail.Rel(child)); err != nil {
				continue
			}
			if err := sc.sendPath(child); err != nil {
				return err
			}
		}
		if _, err := io.WriteString(sc.w, "E\n"); err != nil {
			return err
		}
		return sc.readAck()
	}
	if !fi.Mode().IsRegular() {
		return sc.fail(name + ": not a regular file")
	}
	f, err := os.Open(abs)
	if err != nil {
		return sc.fail(name + ": " + err.Error())
	}
	defer f.Close()
	sc.logf("is downloading", abs)
	if err := sc.sendTimes(fi); err != nil {
		return err
	}
	mode := fi.Mode().Perm()
	if mode == 0 {
		mode = 0o644
	}
	if _, err := fmt.Fprintf(sc.w, "C%04o %d %s\n", mode, fi.Size(), name); err != nil {
		return err
	}
	if err := sc.readAck(); err != nil {
		return err
	}
	if _, err := io.CopyN(sc.w, f, fi.Size()); err != nil {
		return err
	}
	if err := sc.ack(); err != nil {
		return err
	}
	return sc.readAck()
}
