package config

import (
	"bufio"
	"bytes"
	"strings"
)

// iniKey is a single key=value pair. Key keeps the original spelling.
type iniKey struct {
	Key   string
	Value string
}

// iniSection keeps keys in file order.
type iniSection struct {
	Name string
	Keys []iniKey
}

// iniFile is an order-preserving INI document. Section and key lookups are
// case-insensitive, matching the Win32 profile API.
type iniFile struct {
	Sections []*iniSection
}

func newINI() *iniFile { return &iniFile{} }

// parseINI parses data. It accepts LF or CRLF line endings. Lines whose
// first non-blank character is ';' are comments. Lines before the first
// section header are ignored (the Win32 API ignores them too).
func parseINI(data []byte) *iniFile {
	f := newINI()
	var cur *iniSection
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	first := true
	for sc.Scan() {
		line := sc.Text()
		if first {
			line = strings.TrimPrefix(line, "\uFEFF")
			first = false
		}
		line = strings.TrimRight(line, "\r")
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, ";") {
			continue
		}
		if strings.HasPrefix(t, "[") {
			end := strings.Index(t, "]")
			if end < 0 {
				end = len(t)
			}
			name := strings.TrimSpace(t[1:end])
			cur = f.section(name)
			if cur == nil {
				cur = &iniSection{Name: name}
				f.Sections = append(f.Sections, cur)
			}
			continue
		}
		if cur == nil {
			continue
		}
		eq := strings.Index(t, "=")
		var k, v string
		if eq < 0 {
			k, v = t, ""
		} else {
			k = strings.TrimSpace(t[:eq])
			v = unquote(strings.TrimSpace(t[eq+1:]))
		}
		if k == "" {
			continue
		}
		if cur.index(k) >= 0 {
			// Win32 returns the first occurrence; ignore duplicates.
			continue
		}
		cur.Keys = append(cur.Keys, iniKey{Key: k, Value: v})
	}
	return f
}

func unquote(v string) string {
	if len(v) >= 2 {
		if (v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'') {
			return v[1 : len(v)-1]
		}
	}
	return v
}

func (f *iniFile) section(name string) *iniSection {
	for _, s := range f.Sections {
		if strings.EqualFold(s.Name, name) {
			return s
		}
	}
	return nil
}

func (s *iniSection) index(key string) int {
	for i, k := range s.Keys {
		if strings.EqualFold(k.Key, key) {
			return i
		}
	}
	return -1
}

// get returns the value of section/key and whether it exists.
func (f *iniFile) get(section, key string) (string, bool) {
	s := f.section(section)
	if s == nil {
		return "", false
	}
	i := s.index(key)
	if i < 0 {
		return "", false
	}
	return s.Keys[i].Value, true
}

// set sets section/key, creating the section or key at the end if needed.
func (f *iniFile) set(section, key, value string) {
	s := f.section(section)
	if s == nil {
		s = &iniSection{Name: section}
		f.Sections = append(f.Sections, s)
	}
	if i := s.index(key); i >= 0 {
		s.Keys[i].Value = value
		return
	}
	s.Keys = append(s.Keys, iniKey{Key: key, Value: value})
}

// bytes serialises the document: CRLF line endings, key=value with no
// spaces, and a blank line between sections.
func (f *iniFile) bytes() []byte {
	var b bytes.Buffer
	for i, s := range f.Sections {
		if i > 0 {
			b.WriteString("\r\n")
		}
		b.WriteString("[" + s.Name + "]\r\n")
		for _, k := range s.Keys {
			b.WriteString(k.Key + "=" + k.Value + "\r\n")
		}
	}
	return b.Bytes()
}

func (f *iniFile) clone() *iniFile {
	if f == nil {
		return nil
	}
	n := &iniFile{Sections: make([]*iniSection, len(f.Sections))}
	for i, s := range f.Sections {
		n.Sections[i] = &iniSection{Name: s.Name, Keys: append([]iniKey(nil), s.Keys...)}
	}
	return n
}
