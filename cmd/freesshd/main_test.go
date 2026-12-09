package main

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/phymach/freesshd/internal/auth"
	"github.com/phymach/freesshd/internal/config"
	"github.com/phymach/freesshd/internal/hostkey"
)

// ---- helpers ----

type result struct {
	code        int
	out, errOut string
}

// cli runs the command line "-config ini args..." in process.
func cli(t *testing.T, ini string, args ...string) result {
	t.Helper()
	var out, errOut bytes.Buffer
	full := append([]string{"-config", ini}, args...)
	code := run(full, &out, &errOut)
	return result{code, out.String(), errOut.String()}
}

// cliRaw runs args without adding -config.
func cliRaw(args ...string) result {
	var out, errOut bytes.Buffer
	code := run(args, &out, &errOut)
	return result{code, out.String(), errOut.String()}
}

func newINI(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "FreeSSHDService.ini")
}

// feedStdin makes the password reader consume content (a file, so not a terminal).
func feedStdin(t *testing.T, content string) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "stdin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(content); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	old := stdin
	stdin = f
	t.Cleanup(func() { stdin = old; f.Close() })
}

func mustLoad(t *testing.T, ini string) *config.Config {
	t.Helper()
	c, err := config.Load(ini)
	if err != nil {
		t.Fatalf("config.Load(%s): %v", ini, err)
	}
	return c
}

func (r result) expect(t *testing.T, code int, outSub, errSub string) {
	t.Helper()
	if r.code != code {
		t.Fatalf("exit code = %d, want %d\nstdout: %s\nstderr: %s", r.code, code, r.out, r.errOut)
	}
	if !strings.Contains(r.out, outSub) {
		t.Errorf("stdout lacks %q:\n%s", outSub, r.out)
	}
	if !strings.Contains(r.errOut, errSub) {
		t.Errorf("stderr lacks %q:\n%s", errSub, r.errOut)
	}
}

// ---- exit codes and usage ----

func TestHelp(t *testing.T) {
	for _, a := range []string{"help", "-h", "-help", "--help"} {
		r := cli(t, newINI(t), a)
		if a == "-h" || a == "-help" || a == "--help" {
			// the flag package may consume these before the command; both
			// outcomes must show the usage text and not run a server
			if r.code == 0 && strings.Contains(r.out, "usage: freesshd") {
				continue
			}
			if r.code == 2 && strings.Contains(r.errOut, "usage: freesshd") {
				continue
			}
			t.Errorf("%s: code %d, stdout %q, stderr %q", a, r.code, r.out, r.errOut)
			continue
		}
		r.expect(t, 0, "usage: freesshd", "")
	}
}

func TestUsageErrorsExitWith2(t *testing.T) {
	ini := newINI(t)
	cases := []struct {
		name string
		args []string
		msg  string
	}{
		{"unknown command", []string{"bogus"}, `unknown command "bogus"`},
		{"unknown flag", []string{"-nosuchflag", "run"}, "invalid command line"},
		{"run with arguments", []string{"run", "extra"}, "run takes no arguments"},
		{"web without subcommand", []string{"web"}, "expected: web passwd"},
		{"web unknown subcommand", []string{"web", "nope"}, "expected: web passwd"},
		{"web passwd with extra", []string{"web", "passwd", "x"}, "expected: web passwd"},
		{"config without subcommand", []string{"config"}, "expected: config check"},
		{"config unknown subcommand", []string{"config", "nope"}, "expected: config check"},
		{"service without subcommand", []string{"service"}, "expected: service install|uninstall|start|stop"},
		{"service unknown subcommand", []string{"service", "restart"}, `unknown service command "restart"`},
		{"service install bad flag", []string{"service", "install", "-bogus"}, "expected: service install [-auto]"},
		{"service install extra argument", []string{"service", "install", "extra"}, "expected: service install [-auto]"},
		{"keygen unknown type", []string{"keygen", "-type", "dsa"}, `unknown key type "dsa"`},
		{"keygen unknown slot", []string{"keygen", "-slot", "x"}, `unknown slot "x"`},
		{"keygen extra argument", []string{"keygen", "extra"}, "expected: keygen"},
		{"keygen bad flag", []string{"keygen", "-bogus"}, "expected: keygen"},
		{"user without subcommand", []string{"user"}, "expected: user list|add|del|passwd"},
		{"user list with arguments", []string{"user", "list", "x"}, "user list takes no arguments"},
		{"user add without name", []string{"user", "add"}, "user add needs a user name"},
		{"user add with a flag instead of a name", []string{"user", "add", "-shell"}, "user add needs a user name"},
		{"user add unknown auth", []string{"user", "add", "x", "-auth", "kerberos"}, `unknown -auth "kerberos"`},
		{"user add bad flag", []string{"user", "add", "x", "-bogus"}, "expected: user add NAME"},
		{"user add extra argument", []string{"user", "add", "x", "y"}, "expected: user add NAME"},
		{"user del without name", []string{"user", "del"}, "user del needs a user name"},
		{"user del extra argument", []string{"user", "del", "x", "y"}, "expected: user del NAME"},
		{"user passwd without name", []string{"user", "passwd"}, "user passwd needs a user name"},
		{"user passwd extra argument", []string{"user", "passwd", "x", "y"}, "expected: user passwd NAME"},
		{"user unknown subcommand", []string{"user", "rename", "x"}, `unknown user command "rename"`},
		{"-KeyGen with a command", []string{"-KeyGen", "run"}, "-KeyGen takes no command"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := cli(t, ini, c.args...)
			r.expect(t, 2, "", c.msg)
			if !strings.Contains(r.errOut, "freesshd: ") || !strings.Contains(r.errOut, "usage: freesshd [-config PATH]") {
				t.Errorf("stderr must carry the error prefix and the usage text:\n%s", r.errOut)
			}
		})
	}
}

func TestFlagParseErrorWithoutConfig(t *testing.T) {
	r := cliRaw("-config")
	if r.code != 2 || !strings.Contains(r.errOut, "invalid command line") {
		t.Errorf("code %d, stderr %q", r.code, r.errOut)
	}
}

func TestDefaultConfigPath(t *testing.T) {
	p := defaultConfigPath()
	if filepath.Base(p) != "FreeSSHDService.ini" {
		t.Errorf("defaultConfigPath = %q", p)
	}
	exe, _ := os.Executable()
	if got, want := filepath.Dir(p), filepath.Dir(exe); !strings.EqualFold(filepath.Clean(got), filepath.Clean(want)) {
		// symlinks are resolved, so only insist on the same base name of the directory
		if filepath.Base(got) != filepath.Base(want) {
			t.Errorf("config dir %q is not next to the executable %q", got, want)
		}
	}
}

func TestAuthNameAndYesNo(t *testing.T) {
	cases := map[config.AuthType]string{config.AuthNT: "nt", config.AuthSHA1: "sha1", config.AuthPubkeyOnly: "pubkey", config.AuthType(9): "9"}
	for a, want := range cases {
		if got := authName(a); got != want {
			t.Errorf("authName(%d) = %q, want %q", a, got, want)
		}
	}
	if yesNo(true) != "yes" || yesNo(false) != "no" {
		t.Error("yesNo")
	}
}

// ---- keygen ----

func TestKeygenEd25519(t *testing.T) {
	ini := newINI(t)
	r := cli(t, ini, "keygen", "-type", "ed25519")
	r.expect(t, 0, "written to", "")
	key := filepath.Join(filepath.Dir(ini), "RSAKey.cfg")
	if _, err := hostkey.Load(key); err != nil {
		t.Fatalf("generated key cannot be loaded: %v", err)
	}
	if got := mustLoad(t, ini).SSH.RSAKeyPath; !samePath(got, key) {
		t.Errorf("RSAKeyPath = %q, want %q", got, key)
	}
	if !strings.Contains(r.out, "SHA256:") {
		t.Errorf("fingerprint missing:\n%s", r.out)
	}
}

func TestKeygenRSASizesAndSlots(t *testing.T) {
	ini := newINI(t)
	cli(t, ini, "keygen", "-type", "rsa", "-bits", "2048").expect(t, 0, "2048", "")
	info, err := hostkey.Describe(filepath.Join(filepath.Dir(ini), "RSAKey.cfg"))
	if err != nil || info.Bits != 2048 {
		t.Errorf("Describe = %+v, %v", info, err)
	}
	cli(t, ini, "keygen", "-type", "ecdsa", "-bits", "256", "-slot", "dsa").expect(t, 0, "written to", "")
	dsa := filepath.Join(filepath.Dir(ini), "DSAKey.cfg")
	if _, err := hostkey.Load(dsa); err != nil {
		t.Fatalf("DSA slot key: %v", err)
	}
	c := mustLoad(t, ini)
	if !samePath(c.SSH.DSAKeyPath, dsa) || c.SSH.RSAKeyPath == "" {
		t.Errorf("paths after keygen: rsa=%q dsa=%q", c.SSH.RSAKeyPath, c.SSH.DSAKeyPath)
	}
}

func TestKeygenInvalidSize(t *testing.T) {
	ini := newINI(t)
	r := cli(t, ini, "keygen", "-type", "rsa", "-bits", "1024")
	r.expect(t, 1, "", "too small")
	if _, err := os.Stat(filepath.Join(filepath.Dir(ini), "RSAKey.cfg")); err == nil {
		t.Error("no key file may be written for an invalid size")
	}
	cli(t, ini, "keygen", "-type", "ecdsa", "-bits", "100").expect(t, 1, "", "unsupported ecdsa size")
}

func TestKeygenLegacySwitch(t *testing.T) {
	ini := newINI(t)
	r := cli(t, ini, "-KeyGen")
	r.expect(t, 0, "written to", "")
	dir := filepath.Dir(ini)
	rsaInfo, err := hostkey.Describe(filepath.Join(dir, "RSAKey.cfg"))
	if err != nil || rsaInfo.Bits != 3072 {
		t.Errorf("RSA key = %+v, %v (want 3072 bits)", rsaInfo, err)
	}
	if _, err := hostkey.Load(filepath.Join(dir, "DSAKey.cfg")); err != nil {
		t.Errorf("DSA slot key: %v", err)
	}
	c := mustLoad(t, ini)
	if c.SSH.RSAKeyPath == "" || c.SSH.DSAKeyPath == "" {
		t.Errorf("INI not updated: %+v", c.SSH)
	}
}

func TestKeygenLegacySwitchSpellings(t *testing.T) {
	// "/KeyGen" and any letter case are recognised; combined with a command
	// they are a usage error (nothing is generated)
	for _, sw := range []string{"/KeyGen", "-keygen", "-KEYGEN"} {
		ini := newINI(t)
		r := cli(t, ini, sw, "run")
		if r.code != 2 || !strings.Contains(r.errOut, "-KeyGen takes no command") {
			t.Errorf("%s run: code %d, stderr %q", sw, r.code, r.errOut)
		}
	}
}

func samePath(a, b string) bool {
	ea, err1 := filepath.EvalSymlinks(a)
	eb, err2 := filepath.EvalSymlinks(b)
	if err1 == nil && err2 == nil {
		return strings.EqualFold(ea, eb)
	}
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// ---- users ----

func TestUserAddListDel(t *testing.T) {
	ini := newINI(t)
	r := cli(t, ini, "user", "add", "alice", "-shell", "-sftp")
	r.expect(t, 0, "user alice added", "")
	if !strings.Contains(r.out, "freesshd user passwd alice") {
		t.Errorf("a SHA1 user must be pointed to 'user passwd':\n%s", r.out)
	}
	cli(t, ini, "user", "add", "bob", "-auth", "nt", "-domain", "CORP", "-tunnel").expect(t, 0, "user bob added", "")
	r = cli(t, ini, "user", "add", "carol", "-auth", "pubkey")
	r.expect(t, 0, "user carol added", "")
	if strings.Contains(r.out, "user passwd") {
		t.Errorf("non-SHA1 users need no password hint:\n%s", r.out)
	}

	c := mustLoad(t, ini)
	if len(c.Users) != 3 {
		t.Fatalf("users = %+v", c.Users)
	}
	a, b, cc := c.FindUser("alice"), c.FindUser("bob"), c.FindUser("carol")
	if a == nil || a.Auth != config.AuthSHA1 || !a.Shell || !a.SFTP || a.Tunnel {
		t.Errorf("alice = %+v", a)
	}
	if b == nil || b.Auth != config.AuthNT || b.Domain != "CORP" || b.Shell || !b.Tunnel {
		t.Errorf("bob = %+v", b)
	}
	if cc == nil || cc.Auth != config.AuthPubkeyOnly {
		t.Errorf("carol = %+v", cc)
	}

	r = cli(t, ini, "user", "list")
	r.expect(t, 0, "NAME", "")
	lines := strings.Split(strings.TrimSpace(r.out), "\n")
	if len(lines) != 4 {
		t.Fatalf("list output has %d lines:\n%s", len(lines), r.out)
	}
	find := func(name string) []string {
		for _, l := range lines {
			if f := strings.Fields(l); len(f) > 0 && f[0] == name {
				return f
			}
		}
		t.Fatalf("no row for %s in\n%s", name, r.out)
		return nil
	}
	if f := find("alice"); f[1] != "sha1" || f[2] != "yes" || f[3] != "yes" || f[4] != "no" || f[5] != "no" {
		t.Errorf("alice row = %v", f) // columns: NAME AUTH SHELL SFTP TUNNEL PASSWORD (DOMAIN empty)
	}
	if f := find("bob"); f[1] != "nt" || f[2] != "CORP" {
		t.Errorf("bob row = %v", f)
	}

	cli(t, ini, "user", "del", "ALICE").expect(t, 0, "user ALICE removed", "") // names match case-insensitively
	if mustLoad(t, ini).FindUser("alice") != nil {
		t.Error("alice still exists")
	}
	cli(t, ini, "user", "del", "alice").expect(t, 1, "", `user "alice" not found`)
}

func TestUserListEmpty(t *testing.T) {
	r := cli(t, newINI(t), "user", "list")
	r.expect(t, 0, "NAME", "")
	if n := len(strings.Split(strings.TrimSpace(r.out), "\n")); n != 1 {
		t.Errorf("empty list should only print the header, got %d lines:\n%s", n, r.out)
	}
}

func TestUserAddDuplicate(t *testing.T) {
	ini := newINI(t)
	cli(t, ini, "user", "add", "alice").expect(t, 0, "", "")
	cli(t, ini, "user", "add", "Alice").expect(t, 1, "", `user "Alice" already exists`)
	if n := len(mustLoad(t, ini).Users); n != 1 {
		t.Errorf("users = %d, want 1", n)
	}
}

func TestUserPasswd(t *testing.T) {
	ini := newINI(t)
	cli(t, ini, "user", "add", "alice", "-shell").expect(t, 0, "", "")
	if mustLoad(t, ini).FindUser("alice").IsPasswordSet() {
		t.Fatal("a new SHA1 user must have no password")
	}
	feedStdin(t, "s3cret\n")
	cli(t, ini, "user", "passwd", "alice").expect(t, 0, "password of alice changed", "")
	u := mustLoad(t, ini).FindUser("alice")
	if !u.IsPasswordSet() || !auth.CheckSHA1(u, "s3cret") || auth.CheckSHA1(u, "other") {
		t.Errorf("stored password does not match s3cret: %+v", u)
	}
}

func TestPasswordInputVariants(t *testing.T) {
	ini := newINI(t)
	cli(t, ini, "user", "add", "alice").expect(t, 0, "", "")
	cases := []struct {
		name, input, want string // want "" -> error
		errSub            string
	}{
		{"CRLF is trimmed", "pw1\r\n", "pw1", ""},
		{"no trailing newline", "pw2", "pw2", ""},
		{"only the first line counts", "pw3\nignored\n", "pw3", ""},
		{"spaces are kept", "a b \n", "a b ", ""},
		{"empty line", "\n", "", "empty password"},
		{"empty input", "", "", "read password"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			feedStdin(t, c.input)
			r := cli(t, ini, "user", "passwd", "alice")
			if c.want == "" {
				r.expect(t, 1, "", c.errSub)
				return
			}
			r.expect(t, 0, "changed", "")
			if u := mustLoad(t, ini).FindUser("alice"); !auth.CheckSHA1(u, c.want) {
				t.Errorf("password %q was not stored", c.want)
			}
		})
	}
}

func TestUserPasswdErrors(t *testing.T) {
	ini := newINI(t)
	cli(t, ini, "user", "add", "ntuser", "-auth", "nt").expect(t, 0, "", "")
	cli(t, ini, "user", "add", "keyuser", "-auth", "pubkey").expect(t, 0, "", "")
	feedStdin(t, "x\n")
	cli(t, ini, "user", "passwd", "ghost").expect(t, 1, "", `user "ghost" not found`)
	cli(t, ini, "user", "passwd", "ntuser").expect(t, 1, "", "does not use SHA1 password authentication (auth=nt)")
	cli(t, ini, "user", "passwd", "keyuser").expect(t, 1, "", "(auth=pubkey)")
}

// ---- web passwd ----

func TestWebPasswd(t *testing.T) {
	ini := newINI(t)
	feedStdin(t, "webpw\n")
	cli(t, ini, "web", "passwd").expect(t, 0, "web administration password set", "")
	h := mustLoad(t, ini).Web.WebPasswordHash
	if h == "" || bcrypt.CompareHashAndPassword([]byte(h), []byte("webpw")) != nil {
		t.Errorf("stored hash %q does not match the password", h)
	}
	if bcrypt.CompareHashAndPassword([]byte(h), []byte("wrong")) == nil {
		t.Error("hash accepts a wrong password")
	}
}

func TestWebPasswdEmpty(t *testing.T) {
	ini := newINI(t)
	feedStdin(t, "\n")
	cli(t, ini, "web", "passwd").expect(t, 1, "", "empty password")
	if mustLoad(t, ini).Web.WebPasswordHash != "" {
		t.Error("an empty password must not be stored")
	}
}

// ---- config check ----

func writeConfig(t *testing.T, mutate func(c *config.Config)) string {
	t.Helper()
	ini := newINI(t)
	c := config.Defaults(filepath.Dir(ini))
	c.SSH.ListenAddress = "127.0.0.1"
	c.SSH.ListenPort = 0
	c.Telnet.ListenAddress = "127.0.0.1"
	c.Telnet.ListenPort = 0
	c.Web.WebListenPort = 0
	c.Logging.LogFilePath = filepath.Join(filepath.Dir(ini), "freesshd.log")
	if mutate != nil {
		mutate(c)
	}
	if err := c.Save(ini); err != nil {
		t.Fatal(err)
	}
	return ini
}

func TestConfigCheckOK(t *testing.T) {
	ini := writeConfig(t, func(c *config.Config) { c.Web.WebEnabled = 0 })
	r := cli(t, ini, "config", "check")
	r.expect(t, 0, ": OK", "")
	if !strings.Contains(r.out, "note: no host key could be loaded") {
		t.Errorf("a missing host key should be noted:\n%s", r.out)
	}
}

func TestConfigCheckWithKeyAndNotes(t *testing.T) {
	ini := writeConfig(t, func(c *config.Config) {
		c.Web.WebEnabled = 1
		c.Users = []config.User{{Name: "nopw", Auth: config.AuthSHA1, Shell: true}}
	})
	cli(t, ini, "keygen", "-type", "ed25519").expect(t, 0, "", "")
	r := cli(t, ini, "config", "check")
	r.expect(t, 0, ": OK", "")
	if strings.Contains(r.out, "no host key") {
		t.Errorf("a loadable key must not be reported missing:\n%s", r.out)
	}
	if !strings.Contains(r.out, "note: user nopw has no password set") {
		t.Errorf("user without password not noted:\n%s", r.out)
	}
	if !strings.Contains(r.out, "note: web administration has no password") {
		t.Errorf("web without password not noted:\n%s", r.out)
	}
}

func TestConfigCheckNoNoteWhenSSHDisabled(t *testing.T) {
	ini := writeConfig(t, func(c *config.Config) { c.SSH.Run = 0; c.Web.WebEnabled = 0 })
	r := cli(t, ini, "config", "check")
	r.expect(t, 0, ": OK", "")
	if strings.Contains(r.out, "no host key") {
		t.Errorf("no host key note expected with SSH disabled:\n%s", r.out)
	}
}

func TestConfigCheckInvalidValue(t *testing.T) {
	ini := newINI(t)
	if err := os.WriteFile(ini, []byte("[SSH server]\r\nSSHListenPort=70000\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := cli(t, ini, "config", "check")
	r.expect(t, 1, "problem: SSHListenPort", "1 problem(s) found")
}

func TestConfigCheckBadHostKey(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.key")
	if err := os.WriteFile(bad, []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	ini := writeConfig(t, func(c *config.Config) {
		c.SSH.RSAKeyPath = bad
		c.SSH.DSAKeyPath = filepath.Join(dir, "missing.key")
	})
	r := cli(t, ini, "config", "check")
	r.expect(t, 1, "problem: RSAKeyPath: cannot load host key", "2 problem(s) found")
	if !strings.Contains(r.out, "problem: DSAKeyPath: cannot load host key") {
		t.Errorf("both keys must be reported:\n%s", r.out)
	}
}

func TestConfigCheckMissingFile(t *testing.T) {
	r := cli(t, newINI(t), "config", "check")
	if r.code != 1 || r.errOut == "" {
		t.Errorf("code %d, stderr %q: a missing INI must be an error (check does not create it)", r.code, r.errOut)
	}
}

// ---- run (foreground) ----

func TestRunWithoutAnyServer(t *testing.T) {
	ini := writeConfig(t, func(c *config.Config) {
		c.SSH.Run, c.Telnet.Run, c.Web.WebEnabled = 0, 0, 0
	})
	cli(t, ini, "run").expect(t, 1, "", "no server is running")
	// without a command the same code path is used (IsService is false in tests)
	cli(t, ini).expect(t, 1, "", "no server is running")
}

func TestRunInvalidConfig(t *testing.T) {
	ini := newINI(t)
	os.WriteFile(ini, []byte("[SSH server]\r\nSSHListenPort=70000\r\n"), 0o644)
	cli(t, ini, "run").expect(t, 1, "", "invalid configuration")
}

func TestRunStartFailureIsReportedAsWarning(t *testing.T) {
	// only the web server is enabled and its port is taken: the start error
	// is printed as a warning and, as nothing runs, the command fails
	ln := listenLoopback(t)
	ini := writeConfig(t, func(c *config.Config) {
		c.SSH.Run, c.Telnet.Run = 0, 0
		c.Web.WebEnabled = 1
		c.Web.WebListenPort = ln
	})
	r := cli(t, ini, "run")
	r.expect(t, 1, "", "no server is running")
	if !strings.Contains(r.errOut, "freesshd: warning:") {
		t.Errorf("the start error must be printed as a warning:\n%s", r.errOut)
	}
}

func listenLoopback(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln.Addr().(*net.TCPAddr).Port
}
