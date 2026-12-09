package acceptance

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/phymach/freesshd/internal/config"
)

func sftpEnv(t *testing.T) (*env, *sftp.Client) {
	t.Helper()
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, true, true))).startSSH()
	c := e.mustDialPW("alice", "pw")
	sc, err := sftp.NewClient(c)
	if err != nil {
		t.Fatalf("sftp.NewClient: %v\nlog:\n%s", err, e.logText())
	}
	t.Cleanup(func() { sc.Close() })
	return e, sc
}

func TestAC7_UploadDownloadListRenameDelete(t *testing.T) {
	e, sc := sftpEnv(t)
	data := bytes.Repeat([]byte("freesshd-"), 20000) // ~180 KB, spans several SFTP packets

	// upload
	f, err := sc.Create("/up.txt")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := f.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	onDisk, err := os.ReadFile(filepath.Join(e.homeDir, "up.txt"))
	if err != nil || !bytes.Equal(onDisk, data) {
		t.Fatalf("file not at SFTP root / content differs (err=%v len=%d)", err, len(onDisk))
	}

	// download
	r, err := sc.Open("/up.txt")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	got, err := io.ReadAll(r)
	r.Close()
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("download mismatch err=%v len=%d", err, len(got))
	}

	// stat
	fi, err := sc.Stat("/up.txt")
	if err != nil || fi.Size() != int64(len(data)) {
		t.Errorf("stat: %v %v", fi, err)
	}

	// mkdir + list
	if err := sc.Mkdir("/sub"); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if st, err := os.Stat(filepath.Join(e.homeDir, "sub")); err != nil || !st.IsDir() {
		t.Error("directory not created in root")
	}
	infos, err := sc.ReadDir("/")
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	var names []string
	for _, i := range infos {
		names = append(names, i.Name())
	}
	sort.Strings(names)
	if strings.Join(names, ",") != "sub,up.txt" {
		t.Errorf("listing = %v", names)
	}

	// rename
	if err := sc.Rename("/up.txt", "/sub/renamed.txt"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.homeDir, "sub", "renamed.txt")); err != nil {
		t.Error("rename not applied on disk")
	}
	if _, err := os.Stat(filepath.Join(e.homeDir, "up.txt")); err == nil {
		t.Error("old name still present")
	}

	// delete file, remove dir
	if err := sc.Remove("/sub/renamed.txt"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if err := sc.RemoveDirectory("/sub"); err != nil {
		t.Fatalf("rmdir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.homeDir, "sub")); err == nil {
		t.Error("dir still there")
	}

	// errors
	if _, err := sc.Open("/does-not-exist"); err == nil {
		t.Error("opening a missing file must fail")
	}
	if err := sc.Remove("/does-not-exist"); err == nil {
		t.Error("removing a missing file must fail")
	}
	_ = e
}

func TestAC7_ActionLogs(t *testing.T) {
	e, sc := sftpEnv(t)
	root := e.homeDir
	// the server logs the resolved root (jailfs uses EvalSymlinks), which
	// differs from TempDir when TEMP is a short 8.3 path (GitHub runner)
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	f, _ := sc.Create("/a.txt")
	f.Write([]byte("x"))
	f.Close()
	r, _ := sc.Open("/a.txt")
	io.ReadAll(r)
	r.Close()
	sc.ReadDir("/")
	sc.Mkdir("/d")
	sc.Rename("/a.txt", "/d/b.txt")
	sc.Remove("/d/b.txt")
	sc.RemoveDirectory("/d")
	sc.Close()

	e.waitLog("SFTP service granted to user alice.")
	for _, want := range []string{
		"alice is uploading ",
		"alice is downloading ",
		"alice is listing ",
		"alice is making ",
		"alice is renaming ",
		"alice is deleting ",
		"alice is removing ",
	} {
		e.waitLog(want)
	}
	// "(<resolved>)" is the absolute path on disk
	e.waitLog("alice is listing / (" + root)
	var rename string
	for _, l := range e.logLines() {
		if strings.Contains(l, "alice is renaming ") {
			rename = l
		}
	}
	if !strings.Contains(rename, " to ") || !strings.Contains(rename, "a.txt") || !strings.Contains(rename, "b.txt") {
		t.Errorf("rename log: %q", rename)
	}
}

func TestAC7_CannotEscapeRoot(t *testing.T) {
	e, sc := sftpEnv(t)
	secret := filepath.Join(e.dir, "secret.txt") // sibling of the SFTP root
	if err := os.WriteFile(secret, []byte("TOP SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.homeDir, "inside.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, p := range []string{
		"../secret.txt", "/../secret.txt", "../../secret.txt", "/a/../../secret.txt",
		"..\\secret.txt", "\\..\\secret.txt", "/./../secret.txt", "sub/../../secret.txt",
	} {
		if r, err := sc.Open(p); err == nil {
			b, _ := io.ReadAll(r)
			r.Close()
			if strings.Contains(string(b), "TOP SECRET") {
				t.Errorf("Open(%q) escaped the root and returned the secret", p)
			}
		}
	}
	// Writes cannot land outside the root either.
	for _, p := range []string{"../evil.txt", "/../evil.txt", "/../../evil.txt"} {
		if f, err := sc.Create(p); err == nil {
			f.Write([]byte("x"))
			f.Close()
		}
		if _, err := os.Stat(filepath.Join(e.dir, "evil.txt")); err == nil {
			t.Fatalf("Create(%q) wrote outside the root", p)
		}
	}
	// Rename/Remove/Mkdir targets outside root
	if err := sc.Remove("../secret.txt"); err == nil {
		if _, e2 := os.Stat(secret); e2 != nil {
			t.Error("Remove escaped the root and deleted the secret")
		}
	}
	_ = sc.Rename("/inside.txt", "/../moved.txt")
	if _, err := os.Stat(filepath.Join(e.dir, "moved.txt")); err == nil {
		t.Error("Rename target escaped the root")
	}
	_ = sc.Mkdir("/../newdir")
	if _, err := os.Stat(filepath.Join(e.dir, "newdir")); err == nil {
		t.Error("Mkdir escaped the root")
	}
	// Listing ".." shows root content at most, never the parent.
	if infos, err := sc.ReadDir("/.."); err == nil {
		for _, i := range infos {
			if i.Name() == "secret.txt" || i.Name() == "FreeSSHDService.ini" {
				t.Errorf("ReadDir(/..) leaked parent entry %s", i.Name())
			}
		}
	}
	// the secret survives
	if b, _ := os.ReadFile(secret); string(b) != "TOP SECRET" {
		t.Error("secret modified")
	}
}

func TestAC7_CannotEscapeViaSymlink(t *testing.T) {
	e, sc := sftpEnv(t)
	outside := filepath.Join(e.dir, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(outside, "s.txt"), []byte("TOP SECRET"), 0o644)
	if err := os.Symlink(outside, filepath.Join(e.homeDir, "link")); err != nil {
		t.Skipf("cannot create symlinks here: %v", err)
	}
	if r, err := sc.Open("/link/s.txt"); err == nil {
		b, _ := io.ReadAll(r)
		r.Close()
		t.Errorf("followed a symlink out of the root, read %q", b)
	}
	if f, err := sc.Create("/link/new.txt"); err == nil {
		f.Close()
	}
	if _, err := os.Stat(filepath.Join(outside, "new.txt")); err == nil {
		t.Error("write through symlink escaped the root")
	}
	// client-side Symlink creation is refused (design 4.4)
	if err := sc.Symlink("/", "/mylink"); err == nil {
		if _, e2 := os.Lstat(filepath.Join(e.homeDir, "mylink")); e2 == nil {
			t.Error("Symlink creation must be refused")
		}
	}
}

func TestAC7_SFTPDisabledForUser(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("bob", "pw", true, false, false))).startSSH()
	c := e.mustDialPW("bob", "pw")
	if sc, err := sftp.NewClient(c); err == nil {
		sc.Close()
		t.Fatal("SFTP=0 user must not get the subsystem")
	}
	e.waitLog("SFTP service denied to user bob.")
	e.noLog("SFTP service granted to user bob.")
	// connection still usable (shell allowed)
	if out, _, err := runCmd(c, echoCmd("still")); err != nil || !strings.Contains(out, "still") {
		t.Errorf("connection must stay usable: %q %v", out, err)
	}
}

func TestAC7_UnknownSubsystemRefused(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, true, false))).startSSH()
	c := e.mustDialPW("alice", "pw")
	s, _ := c.NewSession()
	defer s.Close()
	if err := s.RequestSubsystem("netconf"); err == nil {
		t.Error("unknown subsystem must be refused")
	}
}

func TestAC7_HomePathUnresolvable(t *testing.T) {
	// $HOME with no profile for the user -> subsystem refused + log line (design 4.3).
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, true, false)))
	e.update(func(c *config.Config) { c.SFTP.HomePath = `$HOME` + string(os.PathSeparator) })
	e.startSSH()
	c := e.mustDialPW("alice", "pw")
	if sc, err := sftp.NewClient(c); err == nil {
		sc.Close()
		t.Skip("platform resolved $HOME for the test user; nothing to check")
	}
	e.waitLog("home directory could not be resolved.")
}

func TestAC7_HomeExpansionUsesProfileDir(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, true, false)))
	prof := filepath.Join(e.dir, "prof-alice")
	os.MkdirAll(prof, 0o755)
	os.WriteFile(filepath.Join(prof, "mine.txt"), []byte("hello"), 0o644)
	e.plat.Profiles["alice"] = prof
	e.update(func(c *config.Config) { c.SFTP.HomePath = `$HOME` + string(os.PathSeparator) })
	e.startSSH()
	c := e.mustDialPW("alice", "pw")
	sc, err := sftp.NewClient(c)
	if err != nil {
		t.Fatalf("sftp: %v", err)
	}
	defer sc.Close()
	r, err := sc.Open("/mine.txt")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	b, _ := io.ReadAll(r)
	if string(b) != "hello" {
		t.Errorf("got %q", b)
	}
}

// ---- SCP (FR-15) ----

type scpPeer struct {
	in  io.WriteCloser
	out *bufio.Reader
	s   *ssh.Session
}

func startSCP(t *testing.T, c *ssh.Client, cmd string) *scpPeer {
	t.Helper()
	s, err := c.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	in, _ := s.StdinPipe()
	out, _ := s.StdoutPipe()
	if err := s.Start(cmd); err != nil {
		t.Fatalf("start %q: %v", cmd, err)
	}
	t.Cleanup(func() { s.Close() })
	return &scpPeer{in: in, out: bufio.NewReader(out), s: s}
}

func (p *scpPeer) ack(t *testing.T) {
	t.Helper()
	b, err := p.out.ReadByte()
	if err != nil {
		t.Fatalf("waiting for scp ack: %v", err)
	}
	if b != 0 {
		rest, _ := p.out.ReadString('\n')
		t.Fatalf("scp error response %d: %q", b, rest)
	}
}

func TestAC7_SCPUploadAndDownload(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, true, false))).startSSH()
	c := e.mustDialPW("alice", "pw")

	// upload: scp -t /
	content := "hello scp\n"
	p := startSCP(t, c, "scp -t /")
	p.ack(t)
	fmt.Fprintf(p.in, "C0644 %d up.txt\n", len(content))
	p.ack(t)
	io.WriteString(p.in, content)
	p.in.Write([]byte{0})
	p.ack(t)
	p.in.Close()
	_ = p.s.Wait()
	b, err := os.ReadFile(filepath.Join(e.homeDir, "up.txt"))
	if err != nil || string(b) != content {
		t.Fatalf("scp upload result: %q %v", b, err)
	}
	e.waitLog("alice is uploading ")

	// download: scp -f /up.txt
	d := startSCP(t, c, "scp -f /up.txt")
	d.in.Write([]byte{0}) // ready
	hdr, err := d.out.ReadString('\n')
	if err != nil || !regexp.MustCompile(`^C0[0-7]{3} 10 up\.txt\n$`).MatchString(hdr) {
		t.Fatalf("scp header = %q err=%v", hdr, err)
	}
	d.in.Write([]byte{0})
	buf := make([]byte, 10)
	if _, err := io.ReadFull(d.out, buf); err != nil || string(buf) != content {
		t.Fatalf("scp body = %q err=%v", buf, err)
	}
	d.ack(t) // trailing 0 after data
	d.in.Write([]byte{0})
	d.in.Close()
	e.waitLog("alice is downloading ")
}

func TestAC7_SCPEscapeAndDenied(t *testing.T) {
	e := newEnv(t, withUsers(
		sha1User("alice", "pw", true, true, false),
		sha1User("bob", "pw", true, false, false),
	)).startSSH()
	secret := filepath.Join(e.dir, "secret.txt")
	os.WriteFile(secret, []byte("TOP SECRET"), 0o644)

	c := e.mustDialPW("alice", "pw")
	d := startSCP(t, c, "scp -f /../secret.txt")
	d.in.Write([]byte{0})
	line, _ := d.out.ReadString('\n')
	if strings.Contains(line, "secret.txt") && strings.HasPrefix(line, "C") {
		t.Errorf("scp -f escaped the root: %q", line)
	}

	// SFTP=0 user cannot scp
	cb := e.mustDialPW("bob", "pw")
	s, _ := cb.NewSession()
	defer s.Close()
	var out bytes.Buffer
	s.Stdout, s.Stderr = &out, &out
	in, _ := s.StdinPipe()
	_ = in
	err := s.Run("scp -t /")
	if err == nil {
		t.Error("scp for SFTP=0 user must fail")
	}
	e.waitLog("SFTP service denied to user bob.")
	if _, serr := os.Stat(filepath.Join(e.homeDir, "x")); serr == nil {
		t.Error("unexpected file")
	}
}
