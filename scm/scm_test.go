package scm

import (
	"context"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestMain doubles as git's askpass helper: GIT_ASKPASS points at the test
// binary, exactly like it points at the filebrowser binary in production.
func TestMain(m *testing.M) {
	if IsAskpass() {
		os.Exit(AskpassMain(os.Args, os.Stdout))
	}
	os.Exit(m.Run())
}

func gitPath(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not installed")
	}
	return p
}

func newRunner(t *testing.T, allow ...string) *Runner {
	t.Helper()
	if len(allow) == 0 {
		allow = []string{"github.com"}
	}
	cfg, err := NewConfig(allow, make([]byte, 32), gitPath(t))
	if err != nil {
		t.Fatal(err)
	}
	return NewRunner(cfg)
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

var ident = Identity{Name: "Tester", Email: "tester@example.com"}

func initRepo(t *testing.T, r *Runner) *Workspace {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "repo")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	w, err := r.Init(context.Background(), dir, "")
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// rawGit runs the system git with no hardening (to plant hostile state).
func rawGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command(gitPath(t), args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// ── hardening (must pass) ────────────────────────────────────────────────

func TestPlantedHooksDoNotRun(t *testing.T) {
	ctx := context.Background()
	r := newRunner(t)
	w := initRepo(t, r)
	marker := filepath.Join(t.TempDir(), "pwned")
	for _, h := range []string{"pre-commit", "commit-msg", "post-commit", "post-checkout", "reference-transaction"} {
		write(t, filepath.Join(w.Dir, ".git", "hooks", h), "#!/bin/sh\ntouch "+marker+"\n")
		_ = os.Chmod(filepath.Join(w.Dir, ".git", "hooks", h), 0o755)
	}
	write(t, filepath.Join(w.Dir, "a.txt"), "hello\n")
	if err := w.Stage(ctx, nil, true); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Commit(ctx, "first", false, ident); err != nil {
		t.Fatal(err)
	}
	if err := w.CreateBranch(ctx, "feature", "", true); err != nil {
		t.Fatal(err)
	}
	if exists(marker) {
		t.Fatal("a planted hook ran")
	}
}

func TestGuardRefusesDangerousConfig(t *testing.T) {
	ctx := context.Background()
	r := newRunner(t)
	cases := [][]string{
		{"core.fsmonitor", "/tmp/x"},
		{"core.sshCommand", "touch /tmp/x"},
		{"core.worktree", "/etc"},
		{"core.bare", "true"},
		{"filter.x.clean", "touch /tmp/x"},
		{"diff.x.textconv", "touch /tmp/x"},
		{"merge.x.driver", "touch /tmp/x"},
		{"alias.st", "!touch /tmp/x"},
		{"include.path", "/tmp/other"},
		{"credential.helper", "store"},
		{"http.sslVerify", "false"},
		{"url.https://evil.example/.insteadOf", "https://github.com/"},
		{"remote.origin.pushurl", "https://evil.example/x"},
		{"remote.origin.uploadpack", "touch /tmp/x"},
		{"gpg.program", "touch /tmp/x"},
	}
	for _, c := range cases {
		t.Run(c[0], func(t *testing.T) {
			w := initRepo(t, r)
			rawGit(t, w.Dir, "config", "--local", c[0], c[1])
			_, err := r.Open(ctx, w.Dir)
			if !errors.Is(err, ErrUnsafeRepo) {
				t.Fatalf("Open with %s: got %v, want ErrUnsafeRepo", c[0], err)
			}
		})
	}
	// Benign config passes.
	w := initRepo(t, r)
	rawGit(t, w.Dir, "config", "--local", "user.name", "x")
	rawGit(t, w.Dir, "config", "--local", "branch.main.vscode-merge-base", "origin/main")
	if _, err := r.Open(ctx, w.Dir); err != nil {
		t.Fatalf("benign config refused: %v", err)
	}
}

// Even if the guard were bypassed, the -c overrides neutralise fsmonitor.
func TestFsmonitorNeutralisedWithoutGuard(t *testing.T) {
	ctx := context.Background()
	r := newRunner(t)
	w := initRepo(t, r)
	marker := filepath.Join(t.TempDir(), "pwned")
	script := filepath.Join(t.TempDir(), "mon.sh")
	write(t, script, "#!/bin/sh\ntouch "+marker+"\n")
	_ = os.Chmod(script, 0o755)
	rawGit(t, w.Dir, "config", "--local", "core.fsmonitor", script)
	write(t, filepath.Join(w.Dir, "f"), "x")
	if _, err := w.Status(ctx); err != nil { // w was opened before the plant
		t.Fatal(err)
	}
	if exists(marker) {
		t.Fatal("fsmonitor ran")
	}
}

func TestGitFileAndSymlinkRefused(t *testing.T) {
	ctx := context.Background()
	r := newRunner(t)
	dir := t.TempDir()
	write(t, filepath.Join(dir, ".git"), "gitdir: /etc\n")
	if _, err := r.Open(ctx, dir); !errors.Is(err, ErrInvalid) {
		t.Fatalf(".git file: %v", err)
	}
	real := initRepo(t, r)
	dir2 := t.TempDir()
	if err := os.Symlink(filepath.Join(real.Dir, ".git"), filepath.Join(dir2, ".git")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Open(ctx, dir2); !errors.Is(err, ErrInvalid) {
		t.Fatalf("symlinked .git: %v", err)
	}
}

func TestCheckURL(t *testing.T) {
	r := newRunner(t, "github.com", "*.corp.example")
	bad := []string{
		"file:///etc/passwd", "ssh://git@github.com/a/b", "git@github.com:a/b.git",
		"http://github.com/a/b", "https://evil.example/a/b", "https://user:pw@github.com/a/b",
		"--upload-pack=touch /tmp/x", "https://github.com", "https://github.com:8443/a/b",
		"https://github.com/a/b?x=1", "ext::sh -c touch% /tmp/x", "https://github.com.evil.example/a",
	}
	for _, u := range bad {
		if _, _, err := r.cfg.CheckURL(u); err == nil {
			t.Errorf("CheckURL(%q) accepted", u)
		}
	}
	for _, u := range []string{"https://github.com/o/r.git", "https://GitHub.com/o/r", "https://git.corp.example/x/y"} {
		if _, _, err := r.cfg.CheckURL(u); err != nil {
			t.Errorf("CheckURL(%q): %v", u, err)
		}
	}
}

func TestRefAndPathInjection(t *testing.T) {
	ctx := context.Background()
	r := newRunner(t)
	w := initRepo(t, r)
	write(t, filepath.Join(w.Dir, "a"), "a")
	_ = w.Stage(ctx, nil, true)
	if _, err := w.Commit(ctx, "c", false, ident); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"--upload-pack=x", "-D", "a..b", "x y", "@{-1}", "a\nb", ""} {
		if err := w.CreateBranch(ctx, n, "", false); !errors.Is(err, ErrInvalid) {
			t.Errorf("CreateBranch(%q): %v", n, err)
		}
		if err := w.Switch(ctx, n, false); err == nil {
			t.Errorf("Switch(%q) accepted", n)
		}
	}
	if _, err := w.Show(ctx, "--output=/tmp/x"); !errors.Is(err, ErrInvalid) {
		t.Errorf("Show accepted an option")
	}
	if p, _ := CleanPath("../../etc/passwd"); p != "etc/passwd" {
		t.Errorf("CleanPath escape: %q", p)
	}
	for _, p := range []string{".git/config", ".GIT/hooks/x", "a/../.git/config"} {
		if _, err := CleanPath(p); err == nil {
			t.Errorf("CleanPath(%q) accepted", p)
		}
	}
	// Pathspec magic is literal: ":(glob)*" stages nothing rather than everything.
	write(t, filepath.Join(w.Dir, "b"), "b")
	if err := w.Stage(ctx, []string{":(glob)*"}, false); err == nil {
		st, _ := w.Status(ctx)
		if len(st.Staged) > 0 {
			t.Error("pathspec magic was interpreted")
		}
	}
}

func TestProtect(t *testing.T) {
	Protect([]string{"/srv/proj"})
	defer Protect(nil)
	for p, want := range map[string]bool{
		"/srv/proj/.git": true, "/srv/proj/.git/hooks/pre-commit": true, "/srv/proj/.GIT/config": true,
		"/srv/proj/src/x.go": false, "/srv/proj/.gitignore": false, "/srv/other/.git/config": false,
	} {
		if got := IsProtected(p); got != want {
			t.Errorf("IsProtected(%q) = %v", p, got)
		}
	}
}

func TestTokenSealing(t *testing.T) {
	r := newRunner(t)
	tok := &Token{ID: 7, Name: "gh"}
	if err := r.cfg.SealToken(tok, "github_pat_abcdefghijklmnop"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(tok.TokenBox), "github_pat") {
		t.Fatal("token stored in clear")
	}
	if tok.Hint != "gith…mnop" {
		t.Fatalf("hint %q", tok.Hint)
	}
	got, err := r.cfg.OpenToken(tok)
	if err != nil || got != "github_pat_abcdefghijklmnop" {
		t.Fatalf("open: %q %v", got, err)
	}
	tok.ID = 8 // swapped record must not decrypt
	if _, err := r.cfg.OpenToken(tok); err == nil {
		t.Fatal("token opened under another id")
	}
}

// ── end to end over smart HTTP (TLS + basic auth) ────────────────────────

const (
	e2eUser  = "x-access-token"
	e2eToken = "ghp_e2eTokenValue123456"
)

type gitServer struct {
	URL    string
	caFile string
	root   string
}

func startGitServer(t *testing.T) *gitServer {
	t.Helper()
	g := gitPath(t)
	execPath, err := exec.Command(g, "--exec-path").Output()
	if err != nil {
		t.Skip("git --exec-path failed")
	}
	backend := filepath.Join(strings.TrimSpace(string(execPath)), "git-http-backend")
	if !exists(backend) {
		t.Skip("git-http-backend not available")
	}
	root := t.TempDir()
	rawGit(t, root, "init", "--bare", "-q", "-b", "main", "origin.git")
	rawGit(t, filepath.Join(root, "origin.git"), "config", "http.receivepack", "true")

	h := &cgi.Handler{Path: backend, Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1", "REMOTE_USER=tester"}}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != e2eUser || p != e2eToken {
			w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
			http.Error(w, "auth required", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	return &gitServer{URL: srv.URL + "/origin.git", caFile: ca, root: root}
}

func e2eRunner(t *testing.T, s *gitServer) *Runner {
	r := newRunner(t, "127.0.0.1")
	r.cfg.anyPort = true
	r.Extra = []string{"http.sslCAInfo=" + s.caFile}
	return r
}

func TestEndToEnd(t *testing.T) {
	ctx := context.Background()
	s := startGitServer(t)
	r := e2eRunner(t, s)
	auth := &Auth{Host: "127.0.0.1", User: e2eUser, Token: e2eToken}

	// Wrap git to record every argv: the token must never appear there.
	argvLog := filepath.Join(t.TempDir(), "argv.log")
	wrapper := filepath.Join(t.TempDir(), "git-wrap.sh")
	write(t, wrapper, "#!/bin/sh\necho \"$@\" >> "+argvLog+"\nexec "+gitPath(t)+" \"$@\"\n")
	_ = os.Chmod(wrapper, 0o755)
	r.cfg.Git = wrapper

	base := t.TempDir()
	// 1. A clone without a token is refused by the server.
	if _, err := r.Clone(ctx, s.URL, filepath.Join(base, "noauth"), nil); err == nil {
		t.Fatal("clone without token succeeded")
	}
	// A token bound to another host is never offered.
	if _, err := r.Clone(ctx, s.URL, filepath.Join(base, "wronghost"), &Auth{Host: "github.com", User: e2eUser, Token: e2eToken}); !errors.Is(err, ErrNoToken) {
		t.Fatalf("token host mismatch: %v", err)
	}

	// 2. Clone A (empty remote), commit, push with -u.
	dirA := filepath.Join(base, "a")
	if _, err := r.Clone(ctx, s.URL, dirA, auth); err != nil {
		t.Fatalf("clone: %v", err)
	}
	a, err := r.Open(ctx, dirA)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dirA, "README.md"), "line1\nline2\n")
	if err := a.Stage(ctx, []string{"README.md"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Commit(ctx, "initial", false, ident); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Push(ctx, auth); err != nil {
		t.Fatalf("push: %v", err)
	}
	st, _ := a.Status(ctx)
	if st.Upstream != "origin/main" || st.Ahead != 0 {
		t.Fatalf("after push: upstream=%q ahead=%d", st.Upstream, st.Ahead)
	}

	// 3. Clone B, both edit the same line → pull conflict → resolve → continue → push.
	dirB := filepath.Join(base, "b")
	if _, err := r.Clone(ctx, s.URL, dirB, auth); err != nil {
		t.Fatal(err)
	}
	b, _ := r.Open(ctx, dirB)
	write(t, filepath.Join(dirB, "README.md"), "line1 from B\nline2\n")
	_ = b.Stage(ctx, nil, true)
	if _, err := b.Commit(ctx, "B edit", false, ident); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Push(ctx, auth); err != nil {
		t.Fatal(err)
	}

	write(t, filepath.Join(dirA, "README.md"), "line1 from A\nline2\n")
	_ = a.Stage(ctx, nil, true)
	if _, err := a.Commit(ctx, "A edit", false, ident); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Push(ctx, auth); err == nil {
		t.Fatal("non-fast-forward push succeeded (force push must not happen)")
	}
	if _, err := a.Fetch(ctx, auth); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	st, _ = a.Status(ctx)
	if st.Ahead != 1 || st.Behind != 1 {
		t.Fatalf("ahead/behind = %d/%d", st.Ahead, st.Behind)
	}
	_, conflict, err := a.Pull(ctx, auth, PullMerge, ident)
	if err != nil || !conflict {
		t.Fatalf("pull: conflict=%v err=%v", conflict, err)
	}
	st, _ = a.Status(ctx)
	if st.State != "merging" || len(st.Conflicted) != 1 {
		t.Fatalf("state=%q conflicted=%v", st.State, st.Conflicted)
	}
	if err := a.Resolve(ctx, "README.md", "mark", false); !errors.Is(err, ErrMarkers) {
		t.Fatalf("mark with markers: %v", err)
	}
	if err := a.Resolve(ctx, "README.md", "theirs", false); err != nil {
		t.Fatal(err)
	}
	if err := a.Sequence(ctx, "continue", ident); err != nil {
		t.Fatalf("continue: %v", err)
	}
	if _, err := a.Push(ctx, auth); err != nil {
		t.Fatalf("push after merge: %v", err)
	}

	// 4. B pulls fast-forward.
	if _, conflict, err := b.Pull(ctx, auth, PullFFOnly, ident); err != nil || conflict {
		t.Fatalf("ff pull: %v %v", conflict, err)
	}

	// 5. Branches: create+switch, push new branch, switch back, delete.
	if err := a.CreateBranch(ctx, "feature/x", "", true); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dirA, "f.txt"), "f\n")
	_ = a.Stage(ctx, nil, true)
	if _, err := a.Commit(ctx, "feature", false, ident); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Push(ctx, auth); err != nil {
		t.Fatal(err)
	}
	if err := a.Switch(ctx, "main", false); err != nil {
		t.Fatal(err)
	}
	// feature/x is merged into its upstream, so a plain delete is allowed.
	if err := a.DeleteBranch(ctx, "feature/x", false); err != nil {
		t.Fatal(err)
	}
	// An unpushed, unmerged branch needs force.
	if err := a.CreateBranch(ctx, "scratch", "", true); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dirA, "s.txt"), "s\n")
	_ = a.Stage(ctx, nil, true)
	if _, err := a.Commit(ctx, "scratch", false, ident); err != nil {
		t.Fatal(err)
	}
	_ = a.Switch(ctx, "main", false)
	if err := a.DeleteBranch(ctx, "scratch", false); err == nil {
		t.Fatal("unmerged branch deleted without force")
	}
	if err := a.DeleteBranch(ctx, "scratch", true); err != nil {
		t.Fatal(err)
	}
	// B fetches and checks the remote branch out as a tracking branch.
	if _, err := b.Fetch(ctx, auth); err != nil {
		t.Fatal(err)
	}
	if err := b.Switch(ctx, "origin/feature/x", false); err != nil {
		t.Fatalf("switch remote branch: %v", err)
	}
	st, _ = b.Status(ctx)
	if st.Branch != "feature/x" || st.Upstream != "origin/feature/x" {
		t.Fatalf("tracking: %q %q", st.Branch, st.Upstream)
	}

	// 6. Stash round trip.
	write(t, filepath.Join(dirB, "f.txt"), "changed\n")
	write(t, filepath.Join(dirB, "new.txt"), "new\n")
	if err := b.StashPush(ctx, "wip", true); err != nil {
		t.Fatal(err)
	}
	stashes, _ := b.Stashes(ctx)
	if len(stashes) != 1 || !strings.Contains(stashes[0].Message, "wip") {
		t.Fatalf("stashes: %+v", stashes)
	}
	if d, err := b.StashShow(ctx, 0); err != nil || !strings.Contains(d.Patch, "changed") {
		t.Fatalf("stash show: %v", err)
	}
	if err := b.StashApply(ctx, 0, "pop"); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(dirB, "new.txt")) {
		t.Fatal("untracked file not restored by pop")
	}

	// 7. History, show, commit diff, blame, diffs, discard.
	log, _, err := a.Log(ctx, 0, 50, true, "")
	if err != nil || len(log) < 4 {
		t.Fatalf("log: %d %v", len(log), err)
	}
	merge := log[0]
	for _, c := range log {
		if len(c.Parents) == 2 {
			merge = c
		}
	}
	if len(merge.Parents) != 2 {
		t.Fatal("merge commit missing from graph log")
	}
	det, err := a.Show(ctx, log[len(log)-1].SHA)
	if err != nil || len(det.Files) != 1 || det.Files[0].Code != "A" {
		t.Fatalf("show root: %+v %v", det, err)
	}
	if d, err := a.CommitDiff(ctx, det.SHA, "README.md"); err != nil || !strings.Contains(d.Patch, "+line1") {
		t.Fatalf("commit diff: %v", err)
	}
	bl, err := a.Blame(ctx, "README.md")
	if err != nil || len(bl.Lines) != 2 || bl.Commits[bl.Lines[1].SHA].Author != "Tester" {
		t.Fatalf("blame: %+v %v", bl, err)
	}
	write(t, filepath.Join(dirA, "README.md"), "changed\n")
	write(t, filepath.Join(dirA, "untracked.txt"), "u\n")
	if d, err := a.Diff(ctx, "README.md", "", false, false); err != nil || !strings.Contains(d.Patch, "+changed") {
		t.Fatalf("diff: %v", err)
	}
	if d, err := a.Diff(ctx, "untracked.txt", "", false, true); err != nil || !strings.Contains(d.Patch, "+u") {
		t.Fatalf("untracked diff: %v", err)
	}
	if n, err := a.Discard(ctx, []string{"README.md", "untracked.txt", "not-listed.txt"}); err != nil || n != 2 {
		t.Fatalf("discard: %d %v", n, err)
	}
	if exists(filepath.Join(dirA, "untracked.txt")) {
		t.Fatal("untracked file not discarded")
	}

	// 8. The token never appeared in argv, and never landed on disk.
	argv, _ := os.ReadFile(argvLog)
	if len(argv) == 0 {
		t.Fatal("argv log empty: wrapper not used")
	}
	if strings.Contains(string(argv), e2eToken) {
		t.Fatal("token found in git argv")
	}
	for _, dir := range []string{dirA, dirB} {
		_ = filepath.Walk(filepath.Join(dir, ".git"), func(p string, fi os.FileInfo, err error) error {
			if err == nil && fi.Mode().IsRegular() && fi.Size() < 1<<20 {
				if b, _ := os.ReadFile(p); strings.Contains(string(b), e2eToken) {
					t.Errorf("token found on disk in %s", p)
				}
			}
			return nil
		})
	}
}
