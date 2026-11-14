package remote

import (
	"path"
	"strings"
)

// JailPath maps a user-supplied path, relative to the target's base path,
// onto an absolute remote path that is guaranteed to stay inside base.
//
// The input is treated as rooted at base: "/", "", "." all mean base itself,
// and ".." components cannot climb above it because the path is cleaned as an
// absolute path before being joined. NUL bytes are rejected outright.
func JailPath(base, p string) (string, error) {
	if strings.ContainsRune(p, 0) || strings.ContainsRune(base, 0) {
		return "", invalid("path contains a NUL byte")
	}
	base = path.Clean("/" + base)
	rel := path.Clean("/" + strings.ReplaceAll(p, "\\", "/"))
	full := path.Join(base, rel)
	if full != base && !strings.HasPrefix(full, strings.TrimSuffix(base, "/")+"/") {
		return "", invalid("path escapes the target's base path")
	}
	return full, nil
}

// RelPath is the inverse of JailPath for display: it strips base from an
// absolute remote path, returning a "/"-rooted path.
func RelPath(base, full string) string {
	base = path.Clean("/" + base)
	if base == "/" {
		return path.Clean("/" + full)
	}
	rel := strings.TrimPrefix(path.Clean(full), base)
	if rel == "" {
		return "/"
	}
	return path.Clean("/" + rel)
}
