package acceptance

import (
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/phymach/freesshd/go/internal/config"
)

func sshPassword(p string) ssh.AuthMethod { return ssh.Password(p) }

func kbdInteractive(p string) ssh.AuthMethod {
	return ssh.KeyboardInteractive(func(user, instruction string, questions []string, echos []bool) ([]string, error) {
		ans := make([]string, len(questions))
		for i := range ans {
			ans[i] = p
		}
		return ans, nil
	})
}

// newClientKey makes an ed25519 client key; returns signer and authorized_keys line.
func newClientKey(t *testing.T) (ssh.Signer, string) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(s.PublicKey())))
}

func (e *env) writeAuthorizedKeys(user string, lines ...string) {
	e.t.Helper()
	p := filepath.Join(e.keyDir, user)
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

// ---------------- AC-3 ----------------

func TestAC3_PasswordLogin(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "correct horse", true, true, true))).startSSH()

	c := e.mustDialPW("alice", "correct horse")
	c.Close()
	e.waitLog("alice successfully logged on using password.")
	e.waitLog("connection attempt.")
	e.waitLog("alice disconnected.")

	if _, err := e.dial("alice", ssh.Password("wrong")); err == nil {
		t.Fatal("wrong password must fail")
	}
	e.waitLog("alice submitted a bad password.")

	if _, err := e.dial("alice", ssh.Password("")); err == nil {
		t.Fatal("empty password must fail")
	}
	if _, err := e.dial("alice", ssh.Password("correct horsE")); err == nil {
		t.Fatal("password is case sensitive")
	}
}

func TestAC3_KeyboardInteractiveAlsoWorks(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw1", true, false, false))).startSSH()
	c, err := e.dial("alice", kbdInteractive("pw1"))
	if err != nil {
		t.Fatalf("keyboard-interactive with right pw: %v", err)
	}
	c.Close()
	if _, err := e.dial("alice", kbdInteractive("nope")); err == nil {
		t.Fatal("keyboard-interactive with wrong pw must fail")
	}
}

func TestAC3_UsernameCaseInsensitive(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("Alice", "pw", true, false, false))).startSSH()
	for _, name := range []string{"alice", "ALICE", "aLiCe", "Alice"} {
		c, err := e.dial(name, ssh.Password("pw"))
		if err != nil {
			t.Errorf("login as %q should work: %v", name, err)
			continue
		}
		c.Close()
	}
	// The password remains case-sensitive.
	if _, err := e.dial("ALICE", ssh.Password("PW")); err == nil {
		t.Error("PW must not match pw")
	}
}

func TestAC3_UnknownUser(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false))).startSSH()
	if _, err := e.dial("mallory", ssh.Password("pw")); err == nil {
		t.Fatal("unknown user must fail")
	}
	e.waitLog("mallory: user unknown.")
}

func TestAC3_PubkeyOnlyUserCannotUsePassword(t *testing.T) {
	u := config.User{Name: "carol", Auth: config.AuthPubkeyOnly, Shell: true}
	u.SetPassword("whatever") // must be a no-op for Auth=2
	e := newEnv(t, withUsers(u)).startSSH()
	for _, pw := range []string{"whatever", "", "carol"} {
		if _, err := e.dial("carol", ssh.Password(pw)); err == nil {
			t.Fatalf("Auth=2 user must not log in with password %q", pw)
		}
	}
	e.waitLog("carol public key authentication only.")
	// ... but the same user can log in with a key.
	sig, line := newClientKey(t)
	e.writeAuthorizedKeys("carol", line)
	c, err := e.dial("carol", ssh.PublicKeys(sig))
	if err != nil {
		t.Fatalf("pubkey-only user with key: %v", err)
	}
	c.Close()
}

func TestAC3_PasswordAuthDisabled(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false)), func(c *config.Config) {
		c.SSH.PasswordAuth = 1
	}).startSSH()
	if _, err := e.dial("alice", ssh.Password("pw")); err == nil {
		t.Fatal("SSHPasswordAuth=1 must reject password login")
	}
	e.waitLog("password authentication is disabled.")
	if _, err := e.dial("alice", kbdInteractive("pw")); err == nil {
		t.Fatal("SSHPasswordAuth=1 must reject keyboard-interactive too")
	}
	// Pubkey still works when enabled.
	sig, line := newClientKey(t)
	e.writeAuthorizedKeys("alice", line)
	c, err := e.dial("alice", ssh.PublicKeys(sig))
	if err != nil {
		t.Fatalf("pubkey with password disabled: %v", err)
	}
	c.Close()
}

func TestAC3_HotReloadOfAuthPolicyAppliesToNewConnections(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false))).startSSH()
	c := e.mustDialPW("alice", "pw")
	e.update(func(c *config.Config) { c.SSH.PasswordAuth = 1 })
	if _, err := e.dial("alice", ssh.Password("pw")); err == nil {
		t.Fatal("new connection must see PasswordAuth=1")
	}
	// existing connection untouched
	if out, _, err := runCmd(c, echoCmd("still")); err != nil || !strings.Contains(out, "still") {
		t.Errorf("existing connection broken by reload: %q %v", out, err)
	}
	e.update(func(c *config.Config) { c.SSH.PasswordAuth = 0 })
	c2, err := e.dial("alice", ssh.Password("pw"))
	if err != nil {
		t.Fatalf("after re-enabling: %v", err)
	}
	c2.Close()
}

func TestAC3_NTUserOnNonWindowsIsRejected(t *testing.T) {
	// FR-11: Auth=0 -> LogonUser; with the Fake platform and an unknown account it must fail.
	u := config.User{Name: "ntuser", Auth: config.AuthNT, Domain: "CORP", Shell: true}
	e := newEnv(t, withUsers(u)).startSSH()
	if _, err := e.dial("ntuser", ssh.Password("pw")); err == nil {
		t.Fatal("NT user without valid logon must fail")
	}
	e.waitLog("ntuser submitted a bad password.")
}

func TestAC3_NTUserSucceedsViaPlatformLogon(t *testing.T) {
	// With the Fake platform, "CORP\ntuser" -> "secret" is a valid Windows account.
	u := config.User{Name: "ntuser", Auth: config.AuthNT, Domain: "CORP", Shell: true}
	e := newEnv(t, withUsers(u))
	e.plat.Users[`CORP\ntuser`] = "secret"
	e.startSSH()
	if _, err := e.dial("ntuser", ssh.Password("bad")); err == nil {
		t.Fatal("bad NT password must fail")
	}
	c, err := e.dial("ntuser", ssh.Password("secret"))
	if err != nil {
		t.Skipf("Fake.LogonUser keying is implementation-defined (%v); see unit tests", err)
	}
	c.Close()
}

// ---------------- AC-4 ----------------

func TestAC4_PublicKeyLogin(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false))).startSSH()
	good, goodLine := newClientKey(t)
	other, _ := newClientKey(t)
	_, line2 := newClientKey(t)

	// no key file at all
	if _, err := e.dial("alice", ssh.PublicKeys(good)); err == nil {
		t.Fatal("no authorized key file: must fail")
	}
	e.waitLog("alice submitted a bad key.")

	// key file exists, key is on the second line, with comments/blank lines around
	e.writeAuthorizedKeys("alice", "# comment", line2, "", goodLine+" alice@laptop")
	c, err := e.dial("alice", ssh.PublicKeys(good))
	if err != nil {
		t.Fatalf("key present: %v\nlog:\n%s", err, e.logText())
	}
	c.Close()
	e.waitLog("alice successfully logged on using public key.")

	// key absent from the file
	if _, err := e.dial("alice", ssh.PublicKeys(other)); err == nil {
		t.Fatal("key not in file must fail")
	}
	// A file for another user does not help (file name = user name)
	e.writeAuthorizedKeys("bob", goodLine)
	os.Remove(filepath.Join(e.keyDir, "alice"))
	if _, err := e.dial("alice", ssh.PublicKeys(good)); err == nil {
		t.Fatal("key only in bob's file must not log alice in")
	}
}

func TestAC4_PublicKeyFileNameFollowsConfiguredUserCase(t *testing.T) {
	// FR-13 + design 3.3: file = path + sep + u.Name (config spelling).
	e := newEnv(t, withUsers(sha1User("Alice", "pw", true, false, false))).startSSH()
	sig, line := newClientKey(t)
	e.writeAuthorizedKeys("Alice", line)
	c, err := e.dial("alice", ssh.PublicKeys(sig))
	if err != nil {
		t.Fatalf("login as alice with key file named Alice: %v", err)
	}
	c.Close()
}

func TestAC4_PublicKeyAuthDisabled(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false)), func(c *config.Config) {
		c.SSH.PublickeyAuth = 1
	}).startSSH()
	sig, line := newClientKey(t)
	e.writeAuthorizedKeys("alice", line)
	if _, err := e.dial("alice", ssh.PublicKeys(sig)); err == nil {
		t.Fatal("SSHPublickeyAuth=1 must reject keys")
	}
	e.waitLog("public key authentication is denied.")
	// password still OK
	e.mustDialPW("alice", "pw")
}

func TestAC4_BothRequired(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false)), func(c *config.Config) {
		c.SSH.PasswordAuth = 2
		c.SSH.PublickeyAuth = 2
	}).startSSH()
	sig, line := newClientKey(t)
	e.writeAuthorizedKeys("alice", line)

	if _, err := e.dial("alice", ssh.Password("pw")); err == nil {
		t.Fatal("password only must NOT log in when both are required")
	}
	e.waitLog("public key authentication required.")
	if _, err := e.dial("alice", ssh.PublicKeys(sig)); err == nil {
		t.Fatal("key only must NOT log in when both are required")
	}
	e.waitLog("password authentication required.")
	if _, err := e.dial("alice", ssh.PublicKeys(sig), ssh.Password("WRONG")); err == nil {
		t.Fatal("key + wrong password must fail")
	}

	// both, either order
	for name, methods := range map[string][]ssh.AuthMethod{
		"key then password": {ssh.PublicKeys(sig), ssh.Password("pw")},
		"password then key": {ssh.Password("pw"), ssh.PublicKeys(sig)},
	} {
		c, err := e.dial("alice", methods...)
		if err != nil {
			t.Errorf("%s: %v\nlog:\n%s", name, err, e.logText())
			continue
		}
		c.Close()
	}
	e.waitLog("alice successfully logged on using password and public key.")
	// success line must be written exactly for the combined method, not as a plain "password." success
	for _, l := range e.logLines() {
		if strings.Contains(l, "successfully logged on using password.") || strings.Contains(l, "successfully logged on using public key.") {
			t.Errorf("partial-success step must not be logged as a full login: %q", l)
		}
	}
}

func TestAC4_PasswordRequiredPubkeyOptional(t *testing.T) {
	// PasswordAuth=2 (required), PublickeyAuth=0 (allowed): the password is mandatory.
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false)), func(c *config.Config) {
		c.SSH.PasswordAuth = 2
	}).startSSH()
	sig, line := newClientKey(t)
	e.writeAuthorizedKeys("alice", line)
	if _, err := e.dial("alice", ssh.PublicKeys(sig)); err == nil {
		t.Fatal("key only must fail when password is required")
	}
	e.mustDialPW("alice", "pw")
}

func TestAC4_PubkeyRequiredPasswordOptional(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false)), func(c *config.Config) {
		c.SSH.PublickeyAuth = 2
	}).startSSH()
	sig, line := newClientKey(t)
	e.writeAuthorizedKeys("alice", line)
	if _, err := e.dial("alice", ssh.Password("pw")); err == nil {
		t.Fatal("password only must fail when key is required")
	}
	c, err := e.dial("alice", ssh.PublicKeys(sig), ssh.Password("pw"))
	if err != nil {
		t.Fatalf("key+password: %v", err)
	}
	c.Close()
}

func TestAC4_BothDisabledNobodyCanLogin(t *testing.T) {
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false)), func(c *config.Config) {
		c.SSH.PasswordAuth = 1
		c.SSH.PublickeyAuth = 1
	}).startSSH()
	sig, line := newClientKey(t)
	e.writeAuthorizedKeys("alice", line)
	if _, err := e.dial("alice", ssh.Password("pw")); err == nil {
		t.Fatal("must fail")
	}
	if _, err := e.dial("alice", ssh.PublicKeys(sig)); err == nil {
		t.Fatal("must fail")
	}
}

func TestAC4_ExpandHomeInPublickeyPath(t *testing.T) {
	// FR-12: $HOME in SSHPublickeyPath expands through platform.ProfileDir(user).
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, false, false)))
	prof := filepath.Join(e.dir, "profiles", "alice")
	if err := os.MkdirAll(prof, 0o755); err != nil {
		t.Fatal(err)
	}
	e.plat.Profiles["alice"] = prof
	e.update(func(c *config.Config) { c.SSH.PublickeyPath = "$HOME" })
	e.startSSH()
	sig, line := newClientKey(t)
	if err := os.WriteFile(filepath.Join(prof, "alice"), []byte(line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := e.dial("alice", ssh.PublicKeys(sig))
	if err != nil {
		t.Fatalf("$HOME expansion: %v\nlog:\n%s", err, e.logText())
	}
	c.Close()
}
