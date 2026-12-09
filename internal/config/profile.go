package config

import (
	"encoding/hex"
	"strings"
)

// getString mirrors GetPrivateProfileString: the default is returned when the
// key does not exist.
func (f *iniFile) getString(section, key, def string) string {
	if v, ok := f.get(section, key); ok {
		return v
	}
	return def
}

// getInt mirrors GetPrivateProfileInt: missing key -> def; otherwise the
// leading decimal digits (an optional leading '-' is accepted, negative
// values give 0); a value that is not a number gives 0.
func (f *iniFile) getInt(section, key string, def int) int {
	v, ok := f.get(section, key)
	if !ok {
		return def
	}
	return parseProfileInt(v)
}

func parseProfileInt(v string) int {
	v = strings.TrimSpace(v)
	neg := false
	if strings.HasPrefix(v, "-") {
		neg = true
		v = v[1:]
	}
	n := 0
	for i := 0; i < len(v); i++ {
		c := v[i]
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
		if n > 1<<31-1 {
			n = 1<<31 - 1
		}
	}
	if neg {
		return 0
	}
	return n
}

// EncodeStruct encodes b the way WritePrivateProfileStruct does: two upper
// case hex digits per byte followed by the checksum (sum of all bytes mod
// 256) as two more hex digits.
func EncodeStruct(b []byte) string {
	var sum byte
	for _, c := range b {
		sum += c
	}
	return strings.ToUpper(hex.EncodeToString(b)) + strings.ToUpper(hex.EncodeToString([]byte{sum}))
}

// DecodeStruct is the inverse of EncodeStruct. It returns false when the
// length is not 2n+2, the hex is invalid or the checksum does not match.
func DecodeStruct(s string, n int) ([]byte, bool) {
	if len(s) != 2*n+2 {
		return nil, false
	}
	raw, err := hex.DecodeString(s)
	if err != nil {
		return nil, false
	}
	var sum byte
	for _, c := range raw[:n] {
		sum += c
	}
	if sum != raw[n] {
		return nil, false
	}
	return raw[:n], true
}

// encodeHostRestrictions joins lines with CRLF and replaces '\r' with '\'
// and '\n' with '/', as freeSSHd does.
func encodeHostRestrictions(lines []string) string {
	s := strings.Join(lines, "\r\n")
	s = strings.ReplaceAll(s, "\r", "\\")
	return strings.ReplaceAll(s, "\n", "/")
}

// decodeHostRestrictions reverses encodeHostRestrictions and drops empty
// lines.
func decodeHostRestrictions(v string) []string {
	v = strings.ReplaceAll(v, "\\", "\r")
	v = strings.ReplaceAll(v, "/", "\n")
	var out []string
	for _, l := range strings.Split(v, "\n") {
		l = strings.ReplaceAll(l, "\r", "")
		if l == "" {
			continue
		}
		out = append(out, l)
	}
	return out
}
