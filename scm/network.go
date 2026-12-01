package scm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Auth is the credential for one network operation. Host is the token's
// host; it must equal the remote URL's host so a token for github.com is
// never offered to another allowed server.
type Auth struct {
	Host  string
	User  string
	Token string
}

func (r *Runner) netOpts(host string, a *Auth) (runOpts, error) {
	o := runOpts{timeout: networkTimeout, maxOut: 1 << 20}
	if a != nil && a.Token != "" {
		if !strings.EqualFold(a.Host, host) {
			return o, fmt.Errorf("%w: the attached token is for %s, but the remote is %s", ErrNoToken, a.Host, host)
		}
		o.env = r.askpassEnv(a.User, a.Token)
	}
	return o, nil
}

// output returns git's progress/stderr text for the job log on success.
func netOutput(out []byte) string {
	return strings.TrimSpace(string(out))
}

// origin returns the validated origin URL and host.
func (w *Workspace) origin(ctx context.Context) (string, string, error) {
	out, err := w.git(ctx, "config", "--local", "--get", "remote.origin.url")
	if err != nil {
		return "", "", invalid("this repository has no \"origin\" remote; set a remote URL in the repository settings")
	}
	return w.r.cfg.CheckURL(strings.TrimSpace(string(out)))
}

// SetOrigin creates or updates the origin remote after validating the URL.
func (w *Workspace) SetOrigin(ctx context.Context, raw string) error {
	u, _, err := w.r.cfg.CheckURL(raw)
	if err != nil {
		return err
	}
	if _, err := w.git(ctx, "config", "--local", "--get", "remote.origin.url"); err == nil {
		_, err = w.git(ctx, "remote", "set-url", "origin", u)
		return err
	}
	_, err = w.git(ctx, "remote", "add", "origin", u)
	return err
}

// Fetch updates remote-tracking branches from origin (with prune).
func (w *Workspace) Fetch(ctx context.Context, a *Auth) (string, error) {
	_, host, err := w.origin(ctx)
	if err != nil {
		return "", err
	}
	o, err := w.r.netOpts(host, a)
	if err != nil {
		return "", err
	}
	o.env = append(o.env, "GIT_FLUSH=1")
	var stderr strings.Builder
	o.stderr = &stderr
	_, err = w.gitOpts(ctx, o, "fetch", "--prune", "--no-recurse-submodules", "origin")
	return netOutput([]byte(stderr.String())), err
}

func (w *Workspace) currentBranch(ctx context.Context) (string, string, error) {
	st, err := w.Status(ctx)
	if err != nil {
		return "", "", err
	}
	if st.Detached || st.Branch == "" {
		return "", "", invalid("HEAD is detached; switch to a branch first")
	}
	if st.State != "" {
		return "", "", invalid("a %s is in progress; continue or abort it first", st.State)
	}
	remoteBranch := st.Branch
	if up, ok := strings.CutPrefix(st.Upstream, "origin/"); ok && up != "" {
		remoteBranch = up
	}
	return st.Branch, remoteBranch, nil
}

// Pull fetches origin and integrates the upstream of the current branch.
// Conflicts leave the repository in the merging/rebasing state (no error).
func (w *Workspace) Pull(ctx context.Context, a *Auth, mode string, id Identity) (string, bool, error) {
	_, host, err := w.origin(ctx)
	if err != nil {
		return "", false, err
	}
	branch, remoteBranch, err := w.currentBranch(ctx)
	if err != nil {
		return "", false, err
	}
	if err := w.checkRefName(ctx, "refs/heads/", remoteBranch); err != nil {
		return "", false, err
	}
	_ = branch
	o, err := w.r.netOpts(host, a)
	if err != nil {
		return "", false, err
	}
	o.env = append(o.env, id.env()...)
	var stderr strings.Builder
	o.stderr = &stderr
	args := []string{"pull", "--no-recurse-submodules", "--no-verify"}
	switch mode {
	case PullRebase:
		args = append(args, "--rebase")
	case PullFFOnly:
		args = append(args, "--ff-only")
	default:
		args = append(args, "--no-rebase", "--no-edit")
	}
	args = append(args, "origin", "refs/heads/"+remoteBranch)
	out, err := w.gitOpts(ctx, o, args...)
	text := netOutput([]byte(strings.TrimSpace(string(out) + "\n" + stderr.String())))
	if err != nil {
		if s := w.state(); s == "merging" || s == "rebasing" {
			return text, true, nil
		}
	}
	return text, false, err
}

// Push publishes the current branch to origin, setting the upstream on the
// first push. Force pushes are not offered.
func (w *Workspace) Push(ctx context.Context, a *Auth) (string, error) {
	_, host, err := w.origin(ctx)
	if err != nil {
		return "", err
	}
	branch, remoteBranch, err := w.currentBranch(ctx)
	if err != nil {
		return "", err
	}
	if err := w.checkRefName(ctx, "refs/heads/", branch); err != nil {
		return "", err
	}
	if err := w.checkRefName(ctx, "refs/heads/", remoteBranch); err != nil {
		return "", err
	}
	if !w.hasHead(ctx) {
		return "", invalid("nothing to push yet: make the first commit")
	}
	o, err := w.r.netOpts(host, a)
	if err != nil {
		return "", err
	}
	var stderr strings.Builder
	o.stderr = &stderr
	_, err = w.gitOpts(ctx, o, "push", "--no-verify", "-u", "origin", "refs/heads/"+branch+":refs/heads/"+remoteBranch)
	return netOutput([]byte(stderr.String())), err
}

// Init creates a new repository in dir (which must exist) and optionally
// sets origin.
func (r *Runner) Init(ctx context.Context, dir, originURL string) (*Workspace, error) {
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
		return nil, invalid("this folder is already a git repository; attach it instead")
	}
	if originURL != "" {
		if _, _, err := r.cfg.CheckURL(originURL); err != nil {
			return nil, err
		}
	}
	if _, err := r.run(ctx, runOpts{cwd: dir}, "init", "-q"); err != nil {
		return nil, err
	}
	w, err := r.Open(ctx, dir)
	if err != nil {
		return nil, err
	}
	if originURL != "" {
		if err := w.SetOrigin(ctx, originURL); err != nil {
			return nil, err
		}
	}
	return w, nil
}

// CheckCloneTarget verifies dir is missing or an empty folder whose parent
// exists.
func CheckCloneTarget(dir string) error {
	if fi, err := os.Lstat(filepath.Dir(dir)); err != nil || !fi.IsDir() {
		return invalid("the parent folder of the clone target does not exist")
	}
	fi, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return invalid("the clone target exists and is not a folder")
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Readdirnames(1); !errors.Is(err, io.EOF) {
		return invalid("the clone target folder is not empty")
	}
	return nil
}

// Clone clones url into dir (missing or empty), then vets the result.
func (r *Runner) Clone(ctx context.Context, rawURL, dir string, a *Auth) (string, error) {
	u, host, err := r.cfg.CheckURL(rawURL)
	if err != nil {
		return "", err
	}
	if err := CheckCloneTarget(dir); err != nil {
		return "", err
	}
	o, err := r.netOpts(host, a)
	if err != nil {
		return "", err
	}
	o.cwd = filepath.Dir(dir)
	var stderr strings.Builder
	o.stderr = &stderr
	_, err = r.run(ctx, o, "clone", "--no-recurse-submodules", "--origin", "origin", "--", u, filepath.Base(dir))
	text := netOutput([]byte(stderr.String()))
	if err != nil {
		return text, err
	}
	if _, err := r.Open(ctx, dir); err != nil {
		return text, err
	}
	return text, nil
}
