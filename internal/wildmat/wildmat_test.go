package wildmat

import "testing"

func TestMatch(t *testing.T) {
	cases := []struct {
		text, pattern string
		want          bool
	}{
		{"192.168.1.5", "*", true},
		{"", "*", true},
		{"192.168.1.5", "192.168.1.5", true},
		{"192.168.1.5", "192.168.1.6", false},
		{"192.168.1.5", "192.168.1.*", true},
		{"192.168.1.55", "192.168.1.?", false},
		{"192.168.1.5", "192.168.1.?", true},
		{"192.168.1.5", "192.*.5", true},
		{"192.168.1.5", "*.5", true},
		{"192.168.1.5", "*.6", false},
		{"10.0.0.1", "10.**", true},
		{"10.0.0.1", "10.0.0.1*", true},
		{"10.0.0.1", "10.0.0.10", false},
		{"10.0.0.10", "10.0.0.1", false},
		{"abc", "ABC", false},
		{"", "", true},
		{"a", "", false},
		{"", "?", false},
		{"", "a*", false},
		{"abc", "a*c", true},
		{"abcbc", "a*bc", true},
		{"ab", "a*b*c", false},
		{"abc", "*?", true},
	}
	for _, c := range cases {
		if got := Match(c.text, c.pattern); got != c.want {
			t.Errorf("Match(%q,%q)=%v want %v", c.text, c.pattern, got, c.want)
		}
	}
}
