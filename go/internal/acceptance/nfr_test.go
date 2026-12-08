package acceptance

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// NFR-4: at least 100 simultaneous connections.
func TestNFR4_100ConcurrentConnections(t *testing.T) {
	if testing.Short() {
		t.Skip("heavy")
	}
	e := newEnv(t, withUsers(sha1User("alice", "pw", true, true, true))).startSSH()
	const n = 100
	clients := make([]*ssh.Client, n)
	var wg sync.WaitGroup
	var failed atomic.Int32
	var firstErr atomic.Value
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c, err := e.dial("alice", ssh.Password("pw"))
			if err != nil {
				failed.Add(1)
				firstErr.CompareAndSwap(nil, err.Error())
				return
			}
			clients[i] = c
		}(i)
	}
	wg.Wait()
	if failed.Load() != 0 {
		t.Fatalf("%d of %d concurrent logins failed; first error: %v", failed.Load(), n, firstErr.Load())
	}
	if got := e.reg.Count("SSH"); got != n {
		t.Errorf("registry count = %d, want %d", got, n)
	}
	// and they all work at the same time
	var wg2 sync.WaitGroup
	var bad atomic.Int32
	for _, c := range clients {
		wg2.Add(1)
		go func(c *ssh.Client) {
			defer wg2.Done()
			if out, _, err := runCmd(c, echoCmd("n4")); err != nil || !strings.Contains(out, "n4") {
				bad.Add(1)
			}
		}(c)
	}
	wg2.Wait()
	if bad.Load() != 0 {
		t.Errorf("%d concurrent commands failed", bad.Load())
	}
	for _, c := range clients {
		c.Close()
	}
	waitFor(t, "all registry entries removed", 15*time.Second, func() bool { return e.reg.Count("SSH") == 0 })
}

// NFR-1: dependency direction + build tags (design section 1).
func TestNFR1_PackageRulesAndBuildTags(t *testing.T) {
	root := ".." // internal/
	const mod = "github.com/phymach/freesshd/go/internal/"
	leaf := map[string]bool{"config": true, "wildmat": true, "sessions": true, "hostkey": true, "jailfs": true}
	allowed := map[string][]string{
		"config":    {},
		"wildmat":   {},
		"sessions":  {},
		"hostkey":   {},
		"jailfs":    {},
		"platform":  {},
		"policy":    {"config", "wildmat"},
		"logging":   {"config", "platform"},
		"auth":      {"config", "platform"},
		"service":   {"app", "config", "platform"},
		"sshd":      {"config", "policy", "auth", "logging", "sessions", "hostkey", "jailfs", "platform"},
		"telnetd":   {"config", "policy", "auth", "logging", "sessions", "platform"},
		"web":       {"config", "sessions", "hostkey", "logging"},
		"app":       {"config", "logging", "sessions", "platform", "sshd", "telnetd", "web", "auth", "hostkey"},
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, de := range entries {
		if !de.IsDir() || de.Name() == "acceptance" {
			continue
		}
		pkg := de.Name()
		files, _ := filepath.Glob(filepath.Join(root, pkg, "*.go"))
		for _, f := range files {
			isTest := strings.HasSuffix(f, "_test.go")
			src, _ := os.ReadFile(f)
			// build tag rule: only platform and service may carry constraints (incl. _windows/_other suffixes)
			base := filepath.Base(f)
			hasTag := strings.Contains(string(src), "//go:build") || strings.Contains(string(src), "// +build")
			suffixed := strings.HasSuffix(base, "_windows.go") || strings.HasSuffix(base, "_other.go") ||
				strings.HasSuffix(base, "_linux.go") || strings.HasSuffix(base, "_unix.go")
			if (hasTag || suffixed) && pkg != "platform" && pkg != "service" {
				t.Errorf("%s/%s: build constraints are only allowed in platform and service", pkg, base)
			}
			fs := token.NewFileSet()
			af, err := parser.ParseFile(fs, f, src, parser.ImportsOnly)
			if err != nil {
				t.Errorf("parse %s: %v", f, err)
				continue
			}
			if isTest {
				continue
			}
			for _, im := range af.Imports {
				p := strings.Trim(im.Path.Value, `"`)
				if !strings.HasPrefix(p, mod) {
					continue
				}
				dep := strings.TrimPrefix(p, mod)
				if leaf[pkg] && pkg != "config" {
					t.Errorf("%s must not import internal packages, but %s imports %s", pkg, base, dep)
					continue
				}
				ok := false
				for _, a := range allowed[pkg] {
					if a == dep {
						ok = true
					}
				}
				if !ok {
					t.Errorf("%s/%s imports internal/%s which is not allowed by the dependency diagram", pkg, base, dep)
				}
			}
		}
	}
}

// Third-party dependencies must be limited to the list in design section 2.
func TestNFR1_ThirdPartyWhitelist(t *testing.T) {
	allowed := []string{
		"golang.org/x/crypto", "golang.org/x/sys", "golang.org/x/term",
		"github.com/pkg/sftp", "github.com/creack/pty",
	}
	b, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	inRequire := false
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(l, "require ("):
			inRequire = true
			continue
		case l == ")":
			inRequire = false
			continue
		}
		var dep string
		if inRequire {
			dep = strings.Fields(l + " ")[0]
		} else if strings.HasPrefix(l, "require ") {
			dep = strings.Fields(l)[1]
		}
		if dep == "" || strings.Contains(l, "// indirect") {
			continue
		}
		ok := false
		for _, a := range allowed {
			if dep == a {
				ok = true
			}
		}
		if !ok {
			t.Errorf("unexpected direct dependency %s (design allows only %v)", dep, allowed)
		}
	}
	if !strings.Contains(string(b), "\ngo 1.") {
		t.Error("go.mod must declare a go version")
	}
}
