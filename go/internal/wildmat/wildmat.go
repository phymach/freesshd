// Package wildmat is a port of Rich Salz's wildmat as used by freeSSHd
// (wildmat.cpp; original C++ source: tag legacy-cpp). Supported metacharacters are '*' (any run of characters)
// and '?' (any single character); everything else matches literally and
// case-sensitively.
package wildmat

const (
	matchFalse = 0
	matchTrue  = 1
	matchAbort = -1
)

// Match reports whether text matches pattern, with the same semantics as
// the C wildmat() in freeSSHd.
func Match(text, pattern string) bool {
	if pattern == "*" {
		return true
	}
	return doMatch(text, pattern) == matchTrue
}

// doMatch mirrors DoMatch in wildmat.cpp. The C code walks NUL-terminated
// strings; here reading past the end yields 0, which reproduces that.
func doMatch(text, p string) int {
	at := func(s string, i int) byte {
		if i < len(s) {
			return s[i]
		}
		return 0
	}
	ti, pi := 0, 0
	for ; at(p, pi) != 0; ti, pi = ti+1, pi+1 {
		if at(text, ti) == 0 && at(p, pi) != '*' {
			return matchAbort
		}
		switch at(p, pi) {
		default:
			if at(text, ti) != at(p, pi) {
				return matchFalse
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
				return matchTrue
			}
			for at(text, ti) != 0 {
				if m := doMatch(text[ti:], p[pi:]); m != matchFalse {
					return m
				}
				ti++
			}
			return matchAbort
		}
	}
	if at(text, ti) == 0 {
		return matchTrue
	}
	return matchFalse
}
