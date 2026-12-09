package jailfs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolve(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	f := FS{Root: root}
	realRoot, _ := filepath.EvalSymlinks(root)
	for _, p := range []string{"/", "", "/sub", "sub/../sub", "/../../..", "/sub/../../x", "/newfile", "/sub/new/deeper"} {
		got, err := f.Resolve(p)
		if err != nil {
			t.Fatalf("Resolve(%q): %v", p, err)
		}
		if !within(realRoot, got) {
			t.Fatalf("Resolve(%q)=%q escapes %q", p, got, realRoot)
		}
	}
	got, _ := f.Resolve("/../../etc/passwd")
	if !strings.HasSuffix(filepath.ToSlash(got), "/etc/passwd") || !within(realRoot, got) {
		t.Fatalf("dotdot: %q", got)
	}
	if r := f.Rel(got); r != "/etc/passwd" {
		t.Fatalf("Rel=%q", r)
	}
	if r := f.Rel(realRoot); r != "/" {
		t.Fatalf("Rel(root)=%q", r)
	}
}

func TestSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	f := FS{Root: root}
	for _, p := range []string{"/link", "/link/file", "/link/a/b"} {
		if _, err := f.Resolve(p); !errors.Is(err, ErrOutside) {
			t.Errorf("Resolve(%q) err=%v want ErrOutside", p, err)
		}
	}
	inside := filepath.Join(root, "in")
	os.Mkdir(inside, 0o755)
	if err := os.Symlink(inside, filepath.Join(root, "link2")); err == nil {
		if _, err := f.Resolve("/link2/x"); err != nil {
			t.Errorf("inside symlink rejected: %v", err)
		}
	}
}

func TestWithin(t *testing.T) {
	sep := string(os.PathSeparator)
	root := sep + "a" + sep + "b"
	if !within(root, root+sep+"c") || within(root, root+"c") || within(root, sep+"a") {
		t.Fatal("within")
	}
}
