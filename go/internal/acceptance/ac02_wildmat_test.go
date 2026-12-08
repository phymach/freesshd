package acceptance

import (
	"crypto/sha1"
	"math/rand"
	"testing"

	"github.com/phymach/freesshd/go/internal/policy"
	"github.com/phymach/freesshd/go/internal/wildmat"
)

func sha1Sum(b []byte) [20]byte { return sha1.Sum(b) }

// cDoMatch is a literal transliteration of DoMatch() in wildmat.cpp (original C++ source: tag legacy-cpp)
// (end == NULL). It returns the C tri-state: 1 = TRUE, 0 = FALSE, -1 = abort.
// text/pattern are NUL terminated by index bounds.
func cDoMatch(text, p []byte) int {
	at := func(b []byte, i int) byte {
		if i < len(b) {
			return b[i]
		}
		return 0
	}
	ti, pi := 0, 0
	for ; at(p, pi) != 0; ti, pi = ti+1, pi+1 {
		if at(text, ti) == 0 && at(p, pi) != '*' {
			return -1
		}
		switch at(p, pi) {
		default:
			if at(text, ti) != at(p, pi) {
				return 0
			}
			continue
		case '?':
			continue
		case '*':
			pi++
			for at(p, pi) == '*' {
				pi++
			}
			if at(p, pi) == 0 {
				return 1
			}
			for at(text, ti) != 0 {
				m := cDoMatch(text[ti:], p[pi:])
				ti++
				if m != 0 {
					return m
				}
			}
			return -1
		}
	}
	if at(text, ti) == 0 {
		return 1
	}
	return 0
}

func cWildmat(text, pattern string) bool {
	if pattern == "*" {
		return true
	}
	return cDoMatch([]byte(text), []byte(pattern)) == 1
}

func TestAC2_WildmatTable(t *testing.T) {
	cases := []struct {
		text, pat string
		want      bool
	}{
		{"192.168.1.5", "192.168.*", true},
		{"192.168.1.5", "192.168.1.5", true},
		{"192.168.1.5", "192.168.1.?", true},
		{"192.168.1.55", "192.168.1.?", false},
		{"192.168.1.5", "192.169.*", false},
		{"10.0.0.1", "*", true},
		{"", "*", true},
		{"", "", true},
		{"a", "", false},
		{"", "a", false},
		{"", "?", false},
		{"a", "?", true},
		{"ab", "?", false},
		{"abc", "a*", true},
		{"a", "a*", true},
		{"abc", "*c", true},
		{"abc", "*b*", true},
		{"abc", "*d*", false},
		{"abc", "a**c", true},
		{"ac", "a*c", true},
		{"abbbc", "a*c", true},
		{"abbbcd", "a*c", false},
		{"abc", "a?c", true},
		{"ac", "a?c", false},
		{"aXc", "axc", false}, // case sensitive
		{"AXC", "A?C", true},
		{"foo.example.com", "*.example.com", true},
		{"example.com", "*.example.com", false},
		{"127.0.0.1", "127.*.*.1", true},
		{"127.0.0.2", "127.*.*.1", false},
		{"abc", "abcd", false},
		{"abcd", "abc", false},
		{"", "**", true},
		{"x", "**", true},
		{"ab", "*?", true},
		{"", "*?", false},
		{"ab", "?*", true},
		{"", "?*", false},
		{"mississippi", "m*iss*pi", true},
		{"mississippi", "m*iss*pp", false},
		{"aaa", "a*a*a", true},
		{"aa", "a*a*a", false},
		{"a.b.c.d", "*.*.*.*", true},
		{"a.b.c", "*.*.*.*", false},
		{"[x]", "[x]", true}, // no character classes in this wildmat
		{"x", "[x]", false},
		{"a\\b", "a\\b", true}, // no escape handling
	}
	for _, c := range cases {
		got := wildmat.Match(c.text, c.pat)
		if got != c.want {
			t.Errorf("wildmat.Match(%q,%q) = %v, want %v", c.text, c.pat, got, c.want)
		}
		if ref := cWildmat(c.text, c.pat); ref != c.want {
			t.Fatalf("TEST BUG: C reference model disagrees with table for %q %q: ref=%v table=%v", c.text, c.pat, ref, c.want)
		}
	}
}

// Randomised differential test against the literal C transliteration.
func TestAC2_WildmatMatchesCReference(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	textAlpha := "ab."
	patAlpha := "ab.*?"
	gen := func(alpha string, max int) string {
		n := rng.Intn(max + 1)
		b := make([]byte, n)
		for i := range b {
			b[i] = alpha[rng.Intn(len(alpha))]
		}
		return string(b)
	}
	for i := 0; i < 20000; i++ {
		text, pat := gen(textAlpha, 8), gen(patAlpha, 7)
		if got, want := wildmat.Match(text, pat), cWildmat(text, pat); got != want {
			t.Fatalf("Match(%q,%q) = %v, C wildmat = %v", text, pat, got, want)
		}
	}
}

func TestAC2_CheckHost(t *testing.T) {
	pats := []string{"192.168.*", "10.0.0.?", ""} // empty lines are skipped by the config loader, but be robust
	cases := []struct {
		name  string
		ip    string
		pats  []string
		allow bool
		want  bool
	}{
		{"allow: match first", "192.168.1.1", pats, true, true},
		{"allow: match second", "10.0.0.9", pats, true, true},
		{"allow: no match", "172.16.0.1", pats, true, false},
		{"deny: match first", "192.168.1.1", pats, false, false},
		{"deny: match second", "10.0.0.9", pats, false, false},
		{"deny: no match", "172.16.0.1", pats, false, true},
		{"allow: empty list = nobody", "1.2.3.4", nil, true, false},
		{"deny: empty list = everybody", "1.2.3.4", nil, false, true},
		{"allow: star", "1.2.3.4", []string{"*"}, true, true},
		{"deny: star", "1.2.3.4", []string{"*"}, false, false},
		{"allow: 10.0.0.? vs 10.0.0.10", "10.0.0.10", []string{"10.0.0.?"}, true, false},
		{"allow: case-sensitive", "Host.Example", []string{"host.*"}, true, false},
		// design 3.2: ip == "" => matched=false regardless of patterns
		{"empty ip, allow mode", "", []string{"*"}, true, false},
		{"empty ip, deny mode", "", []string{"*"}, false, true},
	}
	for _, c := range cases {
		if got := policy.CheckHost(c.ip, c.pats, c.allow); got != c.want {
			t.Errorf("%s: CheckHost(%q,%q,allow=%v) = %v want %v", c.name, c.ip, c.pats, c.allow, got, c.want)
		}
	}
}

func TestAC2_MaxConnExceeded(t *testing.T) {
	cases := []struct {
		cur, max int
		want     bool
	}{
		{0, 0, false}, {100, 0, false}, // 0 = unlimited
		{0, 1, false}, {1, 1, true}, {2, 1, true},
		{4, 5, false}, {5, 5, true},
	}
	for _, c := range cases {
		if got := policy.MaxConnExceeded(c.cur, c.max); got != c.want {
			t.Errorf("MaxConnExceeded(%d,%d)=%v want %v", c.cur, c.max, got, c.want)
		}
	}
}
