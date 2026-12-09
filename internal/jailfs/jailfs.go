// Package jailfs maps client paths into a root directory and refuses paths
// that escape it via ".." or symbolic links.
package jailfs

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// ErrOutside is returned for paths that resolve outside the root.
var ErrOutside = errors.New("path outside root")

// FS is a root-confined view of the file system. Root must be absolute.
type FS struct {
	Root string
}

func clean(p string) string {
	return path.Clean("/" + filepath.ToSlash(p))
}

// Resolve maps the virtual path p (relative to Root, "/" = Root) to an
// absolute OS path. Symbolic links in the existing part of the path are
// resolved and the result must still be under the (resolved) root.
func (f FS) Resolve(p string) (string, error) {
	c := clean(p)
	if runtime.GOOS == "windows" && strings.ContainsAny(c, ":") {
		// drive letters and alternate data streams
		return "", ErrOutside
	}
	abs := filepath.Join(f.Root, filepath.FromSlash(c))
	rootReal, err := filepath.EvalSymlinks(f.Root)
	if err != nil {
		return "", err
	}
	real, err := evalExisting(abs)
	if err != nil {
		return "", err
	}
	if !within(rootReal, real) {
		return "", ErrOutside
	}
	return real, nil
}

// evalExisting resolves symlinks in the longest existing prefix of p and
// appends the non-existent remainder.
func evalExisting(p string) (string, error) {
	cur := p
	var rest []string
	for {
		real, err := filepath.EvalSymlinks(cur)
		if err == nil {
			parts := append([]string{real}, rest...)
			return filepath.Join(parts...), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			// e.g. a path component that is a file; treat like not existing
			// only for ENOTDIR-like errors is platform specific, so give up.
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", err
		}
		rest = append([]string{filepath.Base(cur)}, rest...)
		cur = parent
	}
}

func equalPath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func within(root, p string) bool {
	root = filepath.Clean(root)
	p = filepath.Clean(p)
	if equalPath(root, p) {
		return true
	}
	prefix := root
	if !strings.HasSuffix(prefix, string(os.PathSeparator)) {
		prefix += string(os.PathSeparator)
	}
	return len(p) > len(prefix) && equalPath(p[:len(prefix)], prefix)
}

// Rel converts an absolute OS path under Root back to a "/"-rooted virtual
// path. Paths outside the root are returned as "/".
func (f FS) Rel(abs string) string {
	roots := []string{f.Root}
	if r, err := filepath.EvalSymlinks(f.Root); err == nil {
		roots = append(roots, r)
	}
	for _, root := range roots {
		if !within(root, abs) {
			continue
		}
		r := filepath.Clean(abs)[len(filepath.Clean(root)):]
		r = filepath.ToSlash(r)
		if !strings.HasPrefix(r, "/") {
			r = "/" + r
		}
		return path.Clean(r)
	}
	return "/"
}
