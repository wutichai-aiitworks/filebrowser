package scm

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// allowedConfig matches the repository-local config keys filebrowser
// tolerates. Keys come from `git config --list` (section and variable
// lower-cased, subsection verbatim). Everything else — core.fsmonitor,
// core.sshCommand, core.worktree, filter.*, diff.*.textconv, merge.*.driver,
// alias.*, include*, credential.*, http.*, url.*.insteadOf, remote.*.pushurl,
// remote.*.uploadpack/receivepack, gpg.*, extensions.worktreeconfig … — makes
// the repository refused until an operator cleans its config.
var allowedConfig = []*regexp.Regexp{
	regexp.MustCompile(`^core\.(repositoryformatversion|filemode|logallrefupdates|ignorecase|precomposeunicode|symlinks|autocrlf|eol|safecrlf|checkstat|trustctime)$`),
	regexp.MustCompile(`^core\.bare$`), // value checked separately (must be false)
	regexp.MustCompile(`^remote\.[^\x00\n]+\.(url|fetch|prune|tagopt)$`),
	regexp.MustCompile(`^branch\.[^\x00\n]+\.(remote|merge|rebase|description|vscode-merge-base|github-pr-owner-number)$`),
	regexp.MustCompile(`^submodule\.[^\x00\n]+\.(url|active)$`),
	regexp.MustCompile(`^user\.(name|email)$`),
	regexp.MustCompile(`^pull\.(rebase|ff)$`),
	regexp.MustCompile(`^init\.defaultbranch$`),
	regexp.MustCompile(`^extensions\.objectformat$`),
	regexp.MustCompile(`^(gui|gitk|vscode)\.[a-z0-9.-]+$`),
}

func configAllowed(key, value string) bool {
	if key == "core.bare" {
		return strings.EqualFold(value, "false")
	}
	if strings.HasSuffix(key, ".tagopt") {
		return value == "--no-tags" || value == "--tags"
	}
	for _, re := range allowedConfig {
		if re.MatchString(key) {
			return true
		}
	}
	return false
}

// UnsafeConfigError lists the offending keys.
type UnsafeConfigError struct{ Keys []string }

func (e *UnsafeConfigError) Error() string {
	return fmt.Sprintf("%s: %s — remove them from .git/config (for example with `git config --unset`) to use this folder", ErrUnsafeRepo.Error(), strings.Join(e.Keys, ", "))
}
func (e *UnsafeConfigError) Unwrap() error { return ErrUnsafeRepo }

// guardCache remembers the config files already vetted, keyed by path, so the
// check costs one stat per operation instead of a git process.
type guardCache struct {
	mu   sync.Mutex
	seen map[string]string // path → "mtime/size"
}

var vetted = &guardCache{seen: map[string]string{}}

// Guard verifies the repository at dir is a plain, non-bare worktree whose
// local config contains only allow-listed keys.
func (r *Runner) Guard(ctx context.Context, dir string) error {
	gitDir := filepath.Join(dir, ".git")
	fi, err := os.Lstat(gitDir)
	if err != nil {
		return fmt.Errorf("%w: %s is not a git repository (no .git folder)", ErrInvalid, filepath.Base(dir))
	}
	if !fi.IsDir() {
		// A .git *file* (worktree/submodule "gitdir:" pointer) or a symlink
		// could point anywhere on disk.
		return fmt.Errorf("%w: .git must be a real folder (linked worktrees and symlinked .git are not supported)", ErrInvalid)
	}
	cfgFile := filepath.Join(gitDir, "config")
	st, err := os.Lstat(cfgFile)
	if err != nil {
		return fmt.Errorf("%w: missing .git/config", ErrInvalid)
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("%w: .git/config must be a regular file", ErrUnsafeRepo)
	}
	stamp := fmt.Sprintf("%d/%d", st.ModTime().UnixNano(), st.Size())
	vetted.mu.Lock()
	ok := vetted.seen[cfgFile] == stamp
	vetted.mu.Unlock()
	if ok {
		return nil
	}

	out, err := r.run(ctx, runOpts{dir: dir, timeout: 10 * time.Second}, "config", "--local", "--no-includes", "--list", "-z")
	if err != nil {
		return err
	}
	var bad []string
	for _, rec := range bytes.Split(out, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		key, value, _ := strings.Cut(string(rec), "\n")
		if !configAllowed(key, value) {
			bad = append(bad, key)
		}
	}
	if len(bad) > 0 {
		return &UnsafeConfigError{Keys: bad}
	}
	vetted.mu.Lock()
	vetted.seen[cfgFile] = stamp
	vetted.mu.Unlock()
	return nil
}
