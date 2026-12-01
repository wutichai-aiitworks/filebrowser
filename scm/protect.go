package scm

import (
	"path/filepath"
	"strings"
	"sync"
)

// protected holds the absolute .git directories of registered repositories.
// The file manager consults it (IsProtected) so no user — admin included —
// can read or write hooks, config or objects through the regular file API.
var protected = struct {
	sync.RWMutex
	dirs map[string]struct{}
}{dirs: map[string]struct{}{}}

// Protect replaces the protected set with the .git folders of the given
// absolute repository paths.
func Protect(repoAbs []string) {
	m := make(map[string]struct{}, len(repoAbs))
	for _, p := range repoAbs {
		m[strings.ToLower(filepath.Join(filepath.Clean(p), ".git"))] = struct{}{}
	}
	protected.Lock()
	protected.dirs = m
	protected.Unlock()
}

// IsProtected reports whether abs is a registered repository's .git folder
// or anything inside it. It is a lexical check, cheap enough for every
// rules evaluation: paths without a ".git" segment return immediately.
func IsProtected(abs string) bool {
	// Lower-cased: on case-insensitive filesystems ".GIT" is the same folder.
	abs = strings.ToLower(abs)
	if !strings.Contains(abs, ".git") {
		return false
	}
	protected.RLock()
	defer protected.RUnlock()
	if len(protected.dirs) == 0 {
		return false
	}
	p := filepath.Clean(abs)
	for {
		if filepath.Base(p) == ".git" {
			if _, ok := protected.dirs[p]; ok {
				return true
			}
		}
		parent := filepath.Dir(p)
		if parent == p {
			return false
		}
		p = parent
	}
}
