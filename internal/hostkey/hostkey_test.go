package hostkey

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestGenerateLoadDescribe(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		kind  string
		bits  int
		typ   string
		wantB int
	}{
		{"rsa", 2048, "ssh-rsa", 2048},
		{"ed25519", 0, "ssh-ed25519", 256},
		{"ecdsa", 384, "ecdsa-sha2-nistp384", 384},
	}
	for _, c := range cases {
		pem, err := Generate(c.kind, c.bits)
		if err != nil {
			t.Fatalf("%s: %v", c.kind, err)
		}
		p := filepath.Join(dir, c.kind+".key")
		if err := WriteFile(p, pem); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(p); err != nil {
			t.Fatalf("load %s: %v", c.kind, err)
		}
		info, err := Describe(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Type != c.typ || info.Bits != c.wantB || !strings.HasPrefix(info.SHA256, "SHA256:") ||
			len(strings.Split(info.MD5, ":")) != 16 || info.Path != p {
			t.Errorf("%s: %+v", c.kind, info)
		}
	}
	if _, err := Generate("dsa", 1024); err == nil {
		t.Error("dsa should be rejected")
	}
	if _, err := Load(filepath.Join(dir, "missing")); err == nil {
		t.Error("missing file should fail")
	}
}
