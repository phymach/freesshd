package acceptance

import (
	cryptorand "crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/phymach/freesshd/internal/config"
	"github.com/phymach/freesshd/internal/hostkey"
)

func TestAC11_GenerateLoadDescribe(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		kind    string
		bits    int
		wantTyp string
		wantMin int
	}{
		{"ed25519", 0, "ed25519", 256},
		{"ecdsa", 256, "ecdsa", 256},
		{"ecdsa", 384, "ecdsa", 384},
		{"rsa", 2048, "rsa", 2048},
	}
	for _, c := range cases {
		t.Run(c.kind, func(t *testing.T) {
			pem, err := hostkey.Generate(c.kind, c.bits)
			if err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(dir, c.kind+"_"+itoa(c.bits)+".key")
			if err := hostkey.WriteFile(p, pem); err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS != "windows" {
				st, _ := os.Stat(p)
				if st.Mode().Perm() != 0o600 {
					t.Errorf("key file mode = %v, want 0600", st.Mode().Perm())
				}
			}
			s, err := hostkey.Load(p)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			info, err := hostkey.Describe(p)
			if err != nil {
				t.Fatalf("Describe: %v", err)
			}
			if info.Path != p || !strings.Contains(strings.ToLower(info.Type), c.wantTyp) || info.Bits < c.wantMin {
				t.Errorf("info = %+v", info)
			}
			if info.SHA256 == "" || !strings.Contains(info.MD5, ":") {
				t.Errorf("fingerprints missing/malformed: %+v", info)
			}
			if got := ssh.FingerprintSHA256(s.PublicKey()); !strings.Contains(info.SHA256, strings.TrimPrefix(got, "SHA256:")) {
				t.Errorf("SHA256 fingerprint mismatch: %q vs %q", info.SHA256, got)
			}
			if got := ssh.FingerprintLegacyMD5(s.PublicKey()); strings.TrimPrefix(got, "MD5:") != info.MD5 {
				t.Errorf("MD5 fingerprint mismatch: %q vs %q", info.MD5, got)
			}
		})
	}
	if _, err := hostkey.Generate("dsa", 1024); err == nil {
		t.Error("unknown kind must error")
	}
}

func TestAC11_DefaultRSAIs3072(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	pem, err := hostkey.Generate("rsa", 0)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "k")
	hostkey.WriteFile(p, pem)
	s, err := hostkey.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if pk, ok := s.PublicKey().(ssh.CryptoPublicKey); ok {
		if rk, ok := pk.CryptoPublicKey().(*rsa.PublicKey); ok && rk.N.BitLen() != 3072 {
			t.Errorf("default RSA size = %d, want 3072", rk.N.BitLen())
		}
	}
}

func TestAC11_LoadLegacyPEMFormats(t *testing.T) {
	// FR-6 / Q7: PKCS#1 RSA PEM (the traditional format) must load too.
	dir := t.TempDir()
	pk, err := os.ReadFile(writePKCS1(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	_ = pk
	if _, err := hostkey.Load(filepath.Join(dir, "pkcs1.pem")); err != nil {
		t.Errorf("PKCS#1 PEM: %v", err)
	}
	if _, err := hostkey.Load(filepath.Join(dir, "does-not-exist")); err == nil {
		t.Error("missing file must error")
	}
	os.WriteFile(filepath.Join(dir, "garbage"), []byte("not a key"), 0o600)
	if _, err := hostkey.Load(filepath.Join(dir, "garbage")); err == nil {
		t.Error("garbage must error")
	}
}

// A server with no usable key auto-generates RSA 3072 into BaseDir/RSAKey.cfg (FR-6).
func TestAC11_ServerAutoGeneratesHostKey(t *testing.T) {
	if testing.Short() {
		t.Skip("generates RSA 3072")
	}
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false)), func(c *config.Config) {
		c.SSH.RSAKeyPath = ""
		c.SSH.DSAKeyPath = ""
	})
	e.startSSH()
	keyPath := filepath.Join(e.dir, "RSAKey.cfg")
	if _, err := os.Stat(keyPath); err != nil {
		t.Fatalf("RSAKey.cfg not created in BaseDir: %v\nlog:\n%s", err, e.logText())
	}
	s, err := hostkey.Load(keyPath)
	if err != nil {
		t.Fatalf("generated key must load: %v", err)
	}
	if pk, ok := s.PublicKey().(ssh.CryptoPublicKey); ok {
		if rk, ok := pk.CryptoPublicKey().(*rsa.PublicKey); ok && rk.N.BitLen() != 3072 {
			t.Errorf("generated RSA size = %d", rk.N.BitLen())
		}
	}
	if got := e.store.Get().SSH.RSAKeyPath; !strings.EqualFold(got, keyPath) {
		t.Errorf("RSAKeyPath in store = %q, want %q", got, keyPath)
	}
	ini, _ := config.Load(e.iniPath)
	if !strings.EqualFold(ini.SSH.RSAKeyPath, keyPath) {
		t.Errorf("RSAKeyPath written back to INI = %q, want %q", ini.SSH.RSAKeyPath, keyPath)
	}
	e.waitLog("Generated new RSA host key: ")
	// the server actually presents that key
	var seen ssh.PublicKey
	cfg := &ssh.ClientConfig{User: "alice", Auth: []ssh.AuthMethod{ssh.Password("pw")},
		HostKeyCallback: func(h string, r net.Addr, k ssh.PublicKey) error { seen = k; return nil }}
	c, err := dialCfg(e.addr(), cfg)
	if err != nil {
		t.Fatalf("login with generated key: %v", err)
	}
	c.Close()
	if seen == nil || string(seen.Marshal()) != string(s.PublicKey().Marshal()) {
		t.Error("server did not present the generated host key")
	}
}

func TestAC11_ServerUnreadableKeyFilesFallBackToGenerate(t *testing.T) {
	if testing.Short() {
		t.Skip("generates RSA 3072")
	}
	e := newEnv(t, func(c *config.Config) {})
	bad := filepath.Join(e.dir, "bad.key")
	os.WriteFile(bad, []byte("garbage"), 0o600)
	e.update(func(c *config.Config) { c.SSH.RSAKeyPath = bad; c.SSH.DSAKeyPath = filepath.Join(e.dir, "missing.key") })
	e.startSSH()
	e.waitLog("Could not load host key ")
	if _, err := os.Stat(filepath.Join(e.dir, "RSAKey.cfg")); err != nil {
		t.Errorf("fallback key not generated: %v", err)
	}
}

func TestAC11_ServerOneGoodKeyIsEnough(t *testing.T) {
	// DSAKeyPath may hold any key type (design 3.1); RSAKeyPath invalid -> still starts, no generation.
	e := newEnv(t, func(c *config.Config) {})
	good := filepath.Join(e.dir, "second")
	writeEd25519Key(t, good)
	e.update(func(c *config.Config) { c.SSH.RSAKeyPath = filepath.Join(e.dir, "nope"); c.SSH.DSAKeyPath = good })
	e.startSSH()
	if _, err := os.Stat(filepath.Join(e.dir, "RSAKey.cfg")); err == nil {
		t.Error("must not generate a key when one loaded fine")
	}
}

// ---- CLI (built binary) ----

func buildCLI(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("builds the CLI")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go toolchain not on PATH")
	}
	out := filepath.Join(t.TempDir(), "freesshd")
	if runtime.GOOS == "windows" {
		out += ".exe"
	}
	args := []string{"build", "-o", out}
	if os.Getenv(coverDirEnv) != "" {
		// scripts/coverage.sh: instrument the binary so that its coverage is
		// written to $FREESSHD_COVERDIR and merged into coverage.out.
		args = append(args, "-cover", "-covermode=atomic")
	}
	args = append(args, "github.com/phymach/freesshd/cmd/freesshd")
	cmd := exec.Command(goBin, args...)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build cli: %v\n%s", err, b)
	}
	return out
}

// coverDirEnv names the directory that receives the coverage data of the
// built CLI (set by scripts/coverage.sh and scripts/coverage.ps1).
const coverDirEnv = "FREESSHD_COVERDIR"

// cliCommand returns a command running the built CLI. When coverage is being
// collected, GOCOVERDIR points the instrumented binary at FREESSHD_COVERDIR.
func cliCommand(bin string, args ...string) *exec.Cmd {
	cmd := exec.Command(bin, args...)
	if dir := os.Getenv(coverDirEnv); dir != "" {
		cmd.Env = append(os.Environ(), "GOCOVERDIR="+dir)
	}
	return cmd
}

func runCLI(t *testing.T, bin string, args ...string) (string, error) {
	t.Helper()
	b, err := cliCommand(bin, args...).CombinedOutput()
	return string(b), err
}

func TestAC11_CLIKeygenAndUsers(t *testing.T) {
	bin := buildCLI(t)
	dir := t.TempDir()
	ini := filepath.Join(dir, "FreeSSHDService.ini")

	// keygen: ed25519 in the "dsa" slot, quick
	out, err := runCLI(t, bin, "-config", ini, "keygen", "-type", "ed25519", "-slot", "dsa")
	if err != nil {
		t.Fatalf("keygen: %v\n%s", err, out)
	}
	c, err := config.Load(ini)
	if err != nil {
		t.Fatal(err)
	}
	if c.SSH.DSAKeyPath == "" {
		t.Fatalf("keygen must write DSAKeyPath into the INI:\n%s", out)
	}
	if _, err := hostkey.Load(c.SSH.DSAKeyPath); err != nil {
		t.Errorf("generated key does not load: %v", err)
	}
	// rsa slot
	out, err = runCLI(t, bin, "-config", ini, "keygen", "-type", "rsa", "-bits", "2048", "-slot", "rsa")
	if err != nil {
		t.Fatalf("keygen rsa: %v\n%s", err, out)
	}
	c, _ = config.Load(ini)
	if c.SSH.RSAKeyPath == "" {
		t.Error("RSAKeyPath not written")
	} else if _, err := hostkey.Load(c.SSH.RSAKeyPath); err != nil {
		t.Errorf("rsa key does not load: %v", err)
	}

	// user add / list / del
	if out, err := runCLI(t, bin, "-config", ini, "user", "add", "alice", "-auth", "pubkey", "-shell", "-sftp"); err != nil {
		t.Fatalf("user add: %v\n%s", err, out)
	}
	if out, err := runCLI(t, bin, "-config", ini, "user", "add", "Alice"); err == nil {
		t.Errorf("duplicate (case-insensitive) user must fail:\n%s", out)
	}
	out, err = runCLI(t, bin, "-config", ini, "user", "list")
	if err != nil || !strings.Contains(out, "alice") {
		t.Errorf("user list: %v\n%s", err, out)
	}
	c, _ = config.Load(ini)
	if u := c.FindUser("alice"); u == nil || u.Auth != config.AuthPubkeyOnly || !u.Shell || !u.SFTP || u.Tunnel {
		t.Errorf("alice after add: %+v", u)
	}
	if out, err := runCLI(t, bin, "-config", ini, "config", "check"); err != nil {
		t.Errorf("config check on a healthy config: %v\n%s", err, out)
	}
	if out, err := runCLI(t, bin, "-config", ini, "user", "del", "alice"); err != nil {
		t.Fatalf("user del: %v\n%s", err, out)
	}
	c, _ = config.Load(ini)
	if c.FindUser("alice") != nil {
		t.Error("alice not deleted")
	}
	if _, err := runCLI(t, bin, "-config", ini, "user", "del", "ghost"); err == nil {
		t.Error("deleting a missing user should fail")
	}
}

func TestAC11_CLIConfigCheckReportsProblems(t *testing.T) {
	bin := buildCLI(t)
	p := filepath.Join(t.TempDir(), "bad.ini")
	os.WriteFile(p, []byte("[SSH server]\r\nSSHListenPort=70000\r\n"), 0o644)
	out, err := runCLI(t, bin, "-config", p, "config", "check")
	if err == nil {
		t.Errorf("config check must exit non-zero for port 70000:\n%s", out)
	}
	if !strings.Contains(out, "SSHListenPort") && !strings.Contains(strings.ToLower(out), "port") {
		t.Errorf("message should name the problem:\n%s", out)
	}
	if out, err := runCLI(t, bin, "nosuchcommand"); err == nil {
		t.Errorf("unknown subcommand must fail:\n%s", out)
	}
}

func TestFR3_ConfigDefaultsToExeDirectory(t *testing.T) {
	bin := buildCLI(t)
	// copy the binary next to a fresh INI and call "user list" without -config
	dir := t.TempDir()
	exe := filepath.Join(dir, filepath.Base(bin))
	b, _ := os.ReadFile(bin)
	if err := os.WriteFile(exe, b, 0o755); err != nil {
		t.Fatal(err)
	}
	c := config.Defaults(dir + string(os.PathSeparator))
	c.Users = []config.User{sha1User("zed", "pw", true, false, false)}
	if err := c.Save(filepath.Join(dir, "FreeSSHDService.ini")); err != nil {
		t.Fatal(err)
	}
	cmd := cliCommand(exe, "user", "list")
	cmd.Dir = t.TempDir() // different cwd on purpose
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "zed") {
		t.Errorf("default config path must be <exe dir>/FreeSSHDService.ini: %v\n%s", err, out)
	}
}

// writePKCS1 writes a traditional "RSA PRIVATE KEY" PEM (what old tools produce) to dir/pkcs1.pem.
func writePKCS1(t *testing.T, dir string) string {
	t.Helper()
	k, err := rsa.GenerateKey(cryptorand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	b := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)})
	p := filepath.Join(dir, "pkcs1.pem")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}
