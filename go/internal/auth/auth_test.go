package auth

import (
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/phymach/freesshd/go/internal/config"
	"github.com/phymach/freesshd/go/internal/platform"
)

func newKey(t *testing.T) ssh.PublicKey {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	k, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestPassword(t *testing.T) {
	c := config.Defaults(t.TempDir())
	alice := config.User{Name: "alice", Auth: config.AuthSHA1}
	alice.SetPassword("secret")
	c.Users = []config.User{alice,
		{Name: "pk", Auth: config.AuthPubkeyOnly},
		{Name: "nt", Auth: config.AuthNT, Domain: "CORP"}}
	f := &platform.Fake{Users: map[string]string{`CORP\nt`: "ntpw"}}
	a := &Authenticator{Cfg: func() *config.Config { return c }, P: f}
	cases := []struct {
		login, pw string
		want      PasswordOutcome
	}{
		{"alice", "secret", PwOK},
		{"ALICE", "secret", PwOK},
		{"alice", "wrong", PwBadPassword},
		{"nobody", "x", PwUnknownUser},
		{"pk", "x", PwPubkeyOnly},
		{"nt", "ntpw", PwOK},
		{"nt", "bad", PwBadPassword},
	}
	for _, cs := range cases {
		_, tok, out := a.Password(cs.login, cs.pw)
		if out != cs.want {
			t.Errorf("%s/%s: got %v want %v", cs.login, cs.pw, out, cs.want)
		}
		if tok != nil {
			tok.Close()
		}
	}
}

func TestExpandHome(t *testing.T) {
	f := &platform.Fake{Profiles: map[string]string{"bob": `C:\Users\bob`}}
	if p, err := ExpandHome(`$HOME\keys`, "bob", f); err != nil || p != `C:\Users\bob\keys` {
		t.Fatal(p, err)
	}
	if p, _ := ExpandHome(`D:\keys`, "bob", f); p != `D:\keys` {
		t.Fatal(p)
	}
	if _, err := ExpandHome(`$HOME`, "nobody", f); err == nil {
		t.Fatal("expected error")
	}
}

func TestCheckPubkey(t *testing.T) {
	dir := t.TempDir()
	c := config.Defaults(dir)
	c.SSH.PublickeyPath = dir + string(os.PathSeparator)
	u := &config.User{Name: "alice"}
	good, other := newKey(t), newKey(t)
	content := "# comment\n\n" + string(ssh.MarshalAuthorizedKey(other)) + string(ssh.MarshalAuthorizedKey(good))
	if err := os.WriteFile(filepath.Join(dir, "alice"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	f := &platform.Fake{}
	if !CheckPubkey(c, u, good, f) || !CheckPubkey(c, u, other, f) {
		t.Fatal("listed key rejected")
	}
	if CheckPubkey(c, u, newKey(t), f) {
		t.Fatal("unlisted key accepted")
	}
	if CheckPubkey(c, &config.User{Name: "bob"}, good, f) {
		t.Fatal("missing file accepted")
	}
}
