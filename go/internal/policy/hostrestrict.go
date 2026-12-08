// Package policy holds freeSSHd's authorisation rules: host restrictions,
// connection limits and per-service access decisions.
package policy

import "github.com/phymach/freesshd/go/internal/wildmat"

// CheckHost reports whether ip may connect. If any pattern matches, the
// host is allowed in allow mode and denied otherwise; if none matches the
// opposite applies. Empty patterns are ignored and an empty ip never
// matches.
func CheckHost(ip string, patterns []string, allowMode bool) bool {
	matched := false
	if ip != "" {
		for _, p := range patterns {
			if p == "" {
				continue
			}
			if wildmat.Match(ip, p) {
				matched = true
				break
			}
		}
	}
	if allowMode {
		return matched
	}
	return !matched
}
