package sshd

import (
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/phymach/freesshd/go/internal/jailfs"
	"github.com/phymach/freesshd/go/internal/logging"
	"github.com/phymach/freesshd/go/internal/policy"
)

// startSFTP handles "subsystem sftp" (design §4.3).
func (ss *session) startSFTP(req *ssh.Request) {
	cs := ss.cs
	u := cs.user()
	r := policy.SFTP(u)
	cs.apply(r, logging.SvcSFTP)
	if !r.Allowed {
		reply(req, false)
		return
	}
	jail, err := cs.jail()
	if err != nil {
		cs.s.d.Log.User(cs.peer(), "home directory could not be resolved.")
		reply(req, false)
		return
	}
	ss.started = true
	cs.s.d.Sessions.AddService(cs.id, "sftp")
	reply(req, true)
	h := &sftpHandler{cs: cs, jail: jail}
	handlers := sftp.Handlers{FileGet: h, FilePut: h, FileCmd: h, FileList: h}
	go func() {
		srv := sftp.NewRequestServer(ss.ch, handlers)
		srv.Serve()
		srv.Close()
		sendExit(ss.ch, 0)
		ss.ch.Close()
	}()
}

// jail returns the root-confined file system of the user's home.
func (cs *connState) jail() (jailfs.FS, error) {
	u := cs.user()
	if u == nil {
		return jailfs.FS{}, errors.New("unknown user")
	}
	home, err := cs.homeDir(u)
	if err != nil {
		return jailfs.FS{}, err
	}
	abs, err := filepath.Abs(home)
	if err != nil {
		return jailfs.FS{}, err
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		return jailfs.FS{}, errors.New("home directory does not exist")
	}
	return jailfs.FS{Root: abs}, nil
}

// sftpHandler implements the pkg/sftp request server handlers.
type sftpHandler struct {
	cs   *connState
	jail jailfs.FS
}

func vpath(p string) string { return path.Clean("/" + filepath.ToSlash(p)) }

func (h *sftpHandler) resolve(p string) (string, error) {
	abs, err := h.jail.Resolve(p)
	if errors.Is(err, jailfs.ErrOutside) {
		return "", os.ErrPermission
	}
	return abs, err
}

func (h *sftpHandler) logf(verb, p, abs string) {
	h.cs.s.d.Log.User(h.cs.peer(), verb+" "+vpath(p)+" ("+abs+")")
}

func (h *sftpHandler) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	abs, err := h.resolve(r.Filepath)
	if err != nil {
		return nil, err
	}
	h.logf("is downloading", r.Filepath, abs)
	return os.Open(abs)
}

func (h *sftpHandler) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	abs, err := h.resolve(r.Filepath)
	if err != nil {
		return nil, err
	}
	h.logf("is uploading", r.Filepath, abs)
	pf := r.Pflags()
	flags := os.O_WRONLY
	if pf.Read {
		flags = os.O_RDWR
	}
	if pf.Creat {
		flags |= os.O_CREATE
	}
	if pf.Trunc {
		flags |= os.O_TRUNC
	}
	if pf.Excl {
		flags |= os.O_EXCL
	}
	// O_APPEND is not used: WriteAt is invalid on append-mode files and the
	// client supplies the offsets.
	return os.OpenFile(abs, flags, 0o644)
}

func (h *sftpHandler) Filecmd(r *sftp.Request) error {
	switch r.Method {
	case "Symlink", "Link":
		return sftp.ErrSSHFxOpUnsupported
	}
	abs, err := h.resolve(r.Filepath)
	if err != nil {
		return err
	}
	switch r.Method {
	case "Setstat":
		return setstat(abs, r)
	case "Rename", "PosixRename":
		tgt, err := h.resolve(r.Target)
		if err != nil {
			return err
		}
		h.cs.s.d.Log.User(h.cs.peer(), "is renaming "+vpath(r.Filepath)+" ("+abs+") to "+vpath(r.Target))
		return os.Rename(abs, tgt)
	case "Rmdir":
		h.logf("is removing", r.Filepath, abs)
		fi, err := os.Stat(abs)
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			return errors.New("not a directory")
		}
		return os.Remove(abs)
	case "Remove":
		h.logf("is deleting", r.Filepath, abs)
		fi, err := os.Stat(abs)
		if err != nil {
			return err
		}
		if fi.IsDir() {
			return errors.New("is a directory")
		}
		return os.Remove(abs)
	case "Mkdir":
		h.logf("is making", r.Filepath, abs)
		return os.Mkdir(abs, 0o755)
	}
	return sftp.ErrSSHFxOpUnsupported
}

func setstat(abs string, r *sftp.Request) error {
	attrs := r.Attributes()
	flags := r.AttrFlags()
	if flags.Size {
		if err := os.Truncate(abs, int64(attrs.Size)); err != nil {
			return err
		}
	}
	if flags.Permissions {
		if err := os.Chmod(abs, attrs.FileMode()); err != nil {
			return err
		}
	}
	if flags.Acmodtime {
		if err := os.Chtimes(abs, time.Unix(int64(attrs.Atime), 0), time.Unix(int64(attrs.Mtime), 0)); err != nil {
			return err
		}
	}
	return nil
}

func (h *sftpHandler) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	abs, err := h.resolve(r.Filepath)
	if err != nil {
		return nil, err
	}
	switch r.Method {
	case "List":
		h.logf("is listing", r.Filepath, abs)
		entries, err := os.ReadDir(abs)
		if err != nil {
			return nil, err
		}
		list := make([]os.FileInfo, 0, len(entries))
		for _, e := range entries {
			if fi, err := e.Info(); err == nil {
				list = append(list, fi)
			}
		}
		return listerAt(list), nil
	case "Stat", "Lstat":
		fi, err := os.Stat(abs)
		if err != nil {
			return nil, err
		}
		return listerAt{fi}, nil
	}
	return nil, sftp.ErrSSHFxOpUnsupported
}

type listerAt []os.FileInfo

func (l listerAt) ListAt(out []os.FileInfo, off int64) (int, error) {
	if off >= int64(len(l)) {
		return 0, io.EOF
	}
	n := copy(out, l[off:])
	if n < len(out) || off+int64(n) >= int64(len(l)) {
		return n, io.EOF
	}
	return n, nil
}
