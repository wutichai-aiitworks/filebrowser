package scm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const (
	maxPaths      = 2000
	maxStatus     = 5000
	maxDiffBytes  = 2 << 20
	maxBlameBytes = 8 << 20
	maxMessage    = 64 << 10
	maxLog        = 500
)

// Workspace is one opened (and vetted) repository.
type Workspace struct {
	r   *Runner
	Dir string
}

// Open vets the repository at dir (see Guard) and returns a workspace.
func (r *Runner) Open(ctx context.Context, dir string) (*Workspace, error) {
	if err := r.Guard(ctx, dir); err != nil {
		return nil, err
	}
	return &Workspace{r: r, Dir: dir}, nil
}

func (w *Workspace) git(ctx context.Context, args ...string) ([]byte, error) {
	return w.r.run(ctx, runOpts{dir: w.Dir}, args...)
}

func (w *Workspace) gitOpts(ctx context.Context, o runOpts, args ...string) ([]byte, error) {
	o.dir = w.Dir
	return w.r.run(ctx, o, args...)
}

// ── validation ───────────────────────────────────────────────────────────

// CleanPath jails a repository-relative path: no escape above the worktree,
// nothing inside .git, no NUL. It returns the cleaned relative path.
func CleanPath(p string) (string, error) {
	if p == "" || strings.ContainsRune(p, 0) || len(p) > 4096 {
		return "", invalid("invalid path")
	}
	c := strings.TrimPrefix(path.Clean("/"+p), "/")
	if c == "" {
		return "", invalid("invalid path")
	}
	first, _, _ := strings.Cut(c, "/")
	if strings.EqualFold(first, ".git") {
		return "", invalid("paths inside .git are not accessible")
	}
	return c, nil
}

func cleanPaths(ps []string) ([]string, error) {
	if len(ps) == 0 {
		return nil, invalid("no paths given")
	}
	if len(ps) > maxPaths {
		return nil, invalid("too many paths (max %d)", maxPaths)
	}
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		c, err := CleanPath(p)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

var (
	refChars = regexp.MustCompile(`^[A-Za-z0-9._/+-]+$`)
	shaRe    = regexp.MustCompile(`^[0-9a-f]{4,64}$`)
)

// checkRefName validates a branch name (for refs/heads or refs/remotes).
// Names can never start with "-" so they cannot be mistaken for options.
func (w *Workspace) checkRefName(ctx context.Context, prefix, name string) error {
	if name == "" || len(name) > 200 || strings.HasPrefix(name, "-") || !refChars.MatchString(name) {
		return invalid("invalid branch name %q", name)
	}
	if _, err := w.git(ctx, "check-ref-format", prefix+name); err != nil {
		return invalid("invalid branch name %q", name)
	}
	return nil
}

func checkSHA(s string) error {
	if !shaRe.MatchString(s) {
		return invalid("invalid commit id")
	}
	return nil
}

func (w *Workspace) refExists(ctx context.Context, full string) bool {
	_, err := w.git(ctx, "rev-parse", "--verify", "--quiet", full)
	return err == nil
}

func (w *Workspace) hasHead(ctx context.Context) bool {
	return w.refExists(ctx, "HEAD")
}

// ── status ───────────────────────────────────────────────────────────────

// Change is one path in the status lists.
type Change struct {
	Path     string `json:"path"`
	OrigPath string `json:"origPath,omitempty"`
	Code     string `json:"code"` // M A D R C T U ? (two letters for conflicts)
}

// Status is the working tree state.
type Status struct {
	Branch     string   `json:"branch"`
	Detached   bool     `json:"detached"`
	Head       string   `json:"head"`
	Initial    bool     `json:"initial"`
	Upstream   string   `json:"upstream"`
	Ahead      int      `json:"ahead"`
	Behind     int      `json:"behind"`
	Staged     []Change `json:"staged"`
	Unstaged   []Change `json:"unstaged"`
	Untracked  []Change `json:"untracked"`
	Conflicted []Change `json:"conflicted"`
	State      string   `json:"state"` // "", merging, rebasing, cherry-picking, reverting
	Stashes    int      `json:"stashes"`
	Truncated  bool     `json:"truncated"`
	RemoteURL  string   `json:"remoteUrl"`
}

// Status runs `git status --porcelain=v2`.
func (w *Workspace) Status(ctx context.Context) (*Status, error) {
	out, err := w.gitOpts(ctx, runOpts{maxOut: 16 << 20}, "status", "--porcelain=v2", "-z", "--branch", "--show-stash", "--untracked-files=all", "--ignore-submodules=all")
	if err != nil && !errors.Is(err, errTruncated) {
		return nil, err
	}
	st := parseStatus(out)
	st.Truncated = st.Truncated || errors.Is(err, errTruncated)
	st.State = w.state()
	if u, err := w.git(ctx, "config", "--local", "--get", "remote.origin.url"); err == nil {
		st.RemoteURL = strings.TrimSpace(string(u))
	}
	return st, nil
}

func parseStatus(out []byte) *Status {
	st := &Status{Staged: []Change{}, Unstaged: []Change{}, Untracked: []Change{}, Conflicted: []Change{}}
	recs := bytes.Split(out, []byte{0})
	count := 0
	for i := 0; i < len(recs); i++ {
		rec := string(recs[i])
		if rec == "" {
			continue
		}
		if count >= maxStatus && rec[0] != '#' {
			st.Truncated = true
			continue
		}
		switch rec[0] {
		case '#':
			f := strings.Fields(rec)
			if len(f) < 3 {
				continue
			}
			switch f[1] {
			case "branch.oid":
				if f[2] == "(initial)" {
					st.Initial = true
				} else {
					st.Head = f[2]
				}
			case "branch.head":
				if f[2] == "(detached)" {
					st.Detached = true
				} else {
					st.Branch = f[2]
				}
			case "branch.upstream":
				st.Upstream = f[2]
			case "branch.ab":
				if len(f) >= 4 {
					st.Ahead, _ = strconv.Atoi(strings.TrimPrefix(f[2], "+"))
					st.Behind, _ = strconv.Atoi(strings.TrimPrefix(f[3], "-"))
				}
			case "stash":
				st.Stashes, _ = strconv.Atoi(f[2])
			}
		case '1', '2':
			// 1 XY sub mH mI mW hH hI path
			// 2 XY sub mH mI mW hH hI Xscore path NUL orig
			n := 8
			if rec[0] == '2' {
				n = 9
			}
			parts := strings.SplitN(rec, " ", n+1)
			if len(parts) < n+1 {
				continue
			}
			xy, p := parts[1], parts[n]
			orig := ""
			if rec[0] == '2' && i+1 < len(recs) {
				i++
				orig = string(recs[i])
			}
			if xy[0] != '.' {
				st.Staged = append(st.Staged, Change{Path: p, OrigPath: orig, Code: string(xy[0])})
			}
			if xy[1] != '.' {
				c := Change{Path: p, Code: string(xy[1])}
				if xy[0] == '.' {
					c.OrigPath = orig
				}
				st.Unstaged = append(st.Unstaged, c)
			}
			count++
		case 'u':
			// u XY sub m1 m2 m3 mW h1 h2 h3 path
			parts := strings.SplitN(rec, " ", 11)
			if len(parts) == 11 {
				st.Conflicted = append(st.Conflicted, Change{Path: parts[10], Code: parts[1]})
				count++
			}
		case '?':
			st.Untracked = append(st.Untracked, Change{Path: rec[2:], Code: "?"})
			count++
		}
	}
	return st
}

// state reports an in-progress merge/rebase/cherry-pick/revert.
func (w *Workspace) state() string {
	g := filepath.Join(w.Dir, ".git")
	exists := func(n string) bool { _, err := os.Lstat(filepath.Join(g, n)); return err == nil }
	switch {
	case exists("rebase-merge"), exists("rebase-apply"):
		return "rebasing"
	case exists("MERGE_HEAD"):
		return "merging"
	case exists("CHERRY_PICK_HEAD"):
		return "cherry-picking"
	case exists("REVERT_HEAD"):
		return "reverting"
	}
	return ""
}

// ── diff ─────────────────────────────────────────────────────────────────

// Diff is a unified patch for one path.
type Diff struct {
	Path      string `json:"path"`
	Patch     string `json:"patch"`
	Binary    bool   `json:"binary"`
	Truncated bool   `json:"truncated"`
	Note      string `json:"note,omitempty"`
}

var diffFlags = []string{"--no-color", "--no-ext-diff", "--no-textconv", "-M"}

func finishDiff(p string, out []byte, err error) (*Diff, error) {
	d := &Diff{Path: p}
	if err != nil && !errors.Is(err, errTruncated) {
		return nil, err
	}
	d.Truncated = errors.Is(err, errTruncated)
	d.Patch = string(out)
	d.Binary = strings.Contains(d.Patch, "\nBinary files ") || strings.HasPrefix(d.Patch, "Binary files ")
	return d, nil
}

// Diff returns the working-tree (or staged) patch of p. origPath helps
// rename detection; untracked files are diffed against /dev/null.
func (w *Workspace) Diff(ctx context.Context, p, origPath string, staged, untracked bool) (*Diff, error) {
	rel, err := CleanPath(p)
	if err != nil {
		return nil, err
	}
	o := runOpts{maxOut: maxDiffBytes}
	if untracked {
		fi, err := os.Lstat(filepath.Join(w.Dir, filepath.FromSlash(rel)))
		if err != nil {
			return nil, err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			target, _ := os.Readlink(filepath.Join(w.Dir, filepath.FromSlash(rel)))
			return &Diff{Path: rel, Note: "symbolic link → " + target}, nil
		}
		if !fi.Mode().IsRegular() {
			return &Diff{Path: rel, Note: "not a regular file"}, nil
		}
		o.okCodes = []int{1}
		args := append([]string{"diff", "--no-index"}, diffFlags...)
		args = append(args, "--", os.DevNull, rel)
		out, err := w.gitOpts(ctx, o, args...)
		return finishDiff(rel, out, err)
	}
	args := append([]string{"diff"}, diffFlags...)
	if staged {
		args = append(args, "--cached")
	}
	args = append(args, "--", rel)
	if origPath != "" {
		if orig, err := CleanPath(origPath); err == nil && orig != rel {
			args = append(args, orig)
		}
	}
	out, err := w.gitOpts(ctx, o, args...)
	return finishDiff(rel, out, err)
}

// ── stage / unstage / discard ────────────────────────────────────────────

// Stage adds paths (or everything) to the index, including deletions.
func (w *Workspace) Stage(ctx context.Context, paths []string, all bool) error {
	if all {
		_, err := w.git(ctx, "add", "-A")
		return err
	}
	ps, err := cleanPaths(paths)
	if err != nil {
		return err
	}
	_, err = w.git(ctx, append([]string{"add", "-A", "--"}, ps...)...)
	return err
}

// Unstage removes paths (or everything) from the index, keeping the files.
func (w *Workspace) Unstage(ctx context.Context, paths []string, all bool) error {
	head := w.hasHead(ctx)
	if all {
		if head {
			_, err := w.git(ctx, "reset", "-q")
			return err
		}
		_, err := w.git(ctx, "rm", "--cached", "-r", "-q", "--ignore-unmatch", "--", ".")
		return err
	}
	ps, err := cleanPaths(paths)
	if err != nil {
		return err
	}
	if head {
		_, err = w.git(ctx, append([]string{"restore", "--staged", "--"}, ps...)...)
	} else {
		_, err = w.git(ctx, append([]string{"rm", "--cached", "-r", "-q", "--ignore-unmatch", "--"}, ps...)...)
	}
	return err
}

// Discard throws away working-tree changes of paths. Tracked files are
// restored from the index; untracked files listed by status are deleted.
// It never deletes anything status did not report as untracked.
func (w *Workspace) Discard(ctx context.Context, paths []string) (int, error) {
	ps, err := cleanPaths(paths)
	if err != nil {
		return 0, err
	}
	st, err := w.Status(ctx)
	if err != nil {
		return 0, err
	}
	untracked := map[string]bool{}
	for _, c := range st.Untracked {
		untracked[c.Path] = true
	}
	tracked := map[string]bool{}
	for _, c := range st.Unstaged {
		tracked[c.Path] = true
	}
	var rm, restore []string
	for _, p := range ps {
		switch {
		case untracked[p]:
			rm = append(rm, p)
		case tracked[p]:
			restore = append(restore, p)
		}
	}
	if len(restore) > 0 {
		if _, err := w.git(ctx, append([]string{"restore", "--worktree", "--"}, restore...)...); err != nil {
			return 0, err
		}
	}
	if len(rm) > 0 {
		if _, err := w.git(ctx, append([]string{"clean", "-f", "-q", "--"}, rm...)...); err != nil {
			return len(restore), err
		}
	}
	return len(restore) + len(rm), nil
}

// ── commit ───────────────────────────────────────────────────────────────

// Identity is the author/committer of a commit.
type Identity struct{ Name, Email string }

func (id Identity) env() []string {
	if id.Name == "" || id.Email == "" {
		return nil
	}
	return []string{
		"GIT_AUTHOR_NAME=" + id.Name, "GIT_AUTHOR_EMAIL=" + id.Email,
		"GIT_COMMITTER_NAME=" + id.Name, "GIT_COMMITTER_EMAIL=" + id.Email,
	}
}

// ConfiguredIdentity returns user.name/user.email from the repository's
// own config (empty when unset).
func (w *Workspace) ConfiguredIdentity(ctx context.Context) Identity {
	get := func(k string) string {
		out, err := w.git(ctx, "config", "--local", "--get", k)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	return Identity{Name: get("user.name"), Email: get("user.email")}
}

// Commit records the index. The message goes through stdin, never argv.
func (w *Workspace) Commit(ctx context.Context, message string, amend bool, id Identity) (string, error) {
	if strings.TrimSpace(message) == "" {
		return "", invalid("a commit message is required")
	}
	if len(message) > maxMessage || strings.ContainsRune(message, 0) {
		return "", invalid("commit message is too long or contains NUL")
	}
	args := []string{"commit", "-q", "--no-verify", "--cleanup=strip", "-F", "-"}
	if amend {
		args = append(args, "--amend")
	}
	if _, err := w.gitOpts(ctx, runOpts{stdin: strings.NewReader(message), env: id.env()}, args...); err != nil {
		return "", err
	}
	out, err := w.git(ctx, "rev-parse", "HEAD")
	return strings.TrimSpace(string(out)), err
}

// ── log / commit detail ──────────────────────────────────────────────────

// Commit is one history entry.
type Commit struct {
	SHA     string   `json:"sha"`
	Parents []string `json:"parents"`
	Author  string   `json:"author"`
	Email   string   `json:"email"`
	Date    int64    `json:"date"`
	Refs    []string `json:"refs"`
	Subject string   `json:"subject"`
}

const logFormat = "%H%x1f%P%x1f%an%x1f%ae%x1f%at%x1f%D%x1f%s%x1e"

func parseLog(out []byte) []Commit {
	var res []Commit
	for _, rec := range strings.Split(string(out), "\x1e") {
		rec = strings.TrimLeft(rec, "\n")
		if rec == "" {
			continue
		}
		f := strings.SplitN(rec, "\x1f", 7)
		if len(f) < 7 {
			continue
		}
		c := Commit{SHA: f[0], Parents: strings.Fields(f[1]), Author: f[2], Email: f[3], Subject: f[6], Refs: []string{}}
		c.Date, _ = strconv.ParseInt(f[4], 10, 64)
		for _, r := range strings.Split(f[5], ", ") {
			if r = strings.TrimSpace(r); r != "" {
				c.Refs = append(c.Refs, r)
			}
		}
		res = append(res, c)
	}
	return res
}

// Log returns history. all=true walks every branch, remote and tag (graph
// view); file limits the history to one path.
func (w *Workspace) Log(ctx context.Context, skip, limit int, all bool, file string) ([]Commit, bool, error) {
	if limit <= 0 || limit > maxLog {
		limit = 100
	}
	if skip < 0 {
		skip = 0
	}
	if !w.hasHead(ctx) && !all {
		return []Commit{}, false, nil
	}
	args := []string{"log", "--topo-order", "--format=" + logFormat, "-n", strconv.Itoa(limit + 1), "--skip", strconv.Itoa(skip)}
	if all {
		args = append(args, "--branches", "--remotes", "--tags")
		if w.hasHead(ctx) {
			args = append(args, "HEAD")
		}
	}
	if file != "" {
		rel, err := CleanPath(file)
		if err != nil {
			return nil, false, err
		}
		args = append(args, "--follow", "--", rel)
	} else {
		args = append(args, "--")
	}
	out, err := w.gitOpts(ctx, runOpts{maxOut: 16 << 20}, args...)
	if err != nil {
		return nil, false, err
	}
	cs := parseLog(out)
	more := len(cs) > limit
	if more {
		cs = cs[:limit]
	}
	if cs == nil {
		cs = []Commit{}
	}
	return cs, more, nil
}

// CommitDetail is a commit with its message body and changed files.
type CommitDetail struct {
	Commit
	Committer      string   `json:"committer"`
	CommitterEmail string   `json:"committerEmail"`
	CommitDate     int64    `json:"commitDate"`
	Body           string   `json:"body"`
	Files          []Change `json:"files"`
}

// Show returns one commit.
func (w *Workspace) Show(ctx context.Context, sha string) (*CommitDetail, error) {
	if err := checkSHA(sha); err != nil {
		return nil, err
	}
	out, err := w.git(ctx, "show", "-s", "--format=%H%x1f%P%x1f%an%x1f%ae%x1f%at%x1f%D%x1f%s%x1f%cn%x1f%ce%x1f%ct%x1f%b", sha)
	if err != nil {
		return nil, err
	}
	f := strings.SplitN(strings.TrimRight(string(out), "\n"), "\x1f", 11)
	if len(f) < 11 {
		return nil, errors.New("unexpected git show output")
	}
	cs := parseLog([]byte(strings.Join(f[:7], "\x1f") + "\x1e"))
	if len(cs) != 1 {
		return nil, errors.New("unexpected git show output")
	}
	d := &CommitDetail{Commit: cs[0], Committer: f[7], CommitterEmail: f[8], Body: strings.TrimSpace(f[10])}
	d.CommitDate, _ = strconv.ParseInt(f[9], 10, 64)

	args := []string{"diff-tree", "-r", "-z", "--name-status", "-M", "--no-commit-id"}
	if len(d.Parents) == 0 {
		args = append(args, "--root", d.SHA)
	} else {
		args = append(args, d.Parents[0], d.SHA)
	}
	out, err = w.gitOpts(ctx, runOpts{maxOut: 4 << 20}, args...)
	if err != nil && !errors.Is(err, errTruncated) {
		return nil, err
	}
	d.Files = parseNameStatus(out)
	return d, nil
}

func parseNameStatus(out []byte) []Change {
	res := []Change{}
	recs := strings.Split(string(out), "\x00")
	for i := 0; i < len(recs); i++ {
		code := recs[i]
		if code == "" {
			continue
		}
		c := Change{Code: code[:1]}
		if (code[0] == 'R' || code[0] == 'C') && i+2 < len(recs) {
			c.OrigPath, c.Path = recs[i+1], recs[i+2]
			i += 2
		} else if i+1 < len(recs) {
			c.Path = recs[i+1]
			i++
		}
		res = append(res, c)
	}
	return res
}

// CommitDiff returns the patch of one file in a commit (vs. its first parent).
func (w *Workspace) CommitDiff(ctx context.Context, sha, p string) (*Diff, error) {
	if err := checkSHA(sha); err != nil {
		return nil, err
	}
	rel, err := CleanPath(p)
	if err != nil {
		return nil, err
	}
	d, err := w.Show(ctx, sha)
	if err != nil {
		return nil, err
	}
	o := runOpts{maxOut: maxDiffBytes}
	var args []string
	if len(d.Parents) == 0 {
		args = append([]string{"show", "--format="}, diffFlags...)
		args = append(args, d.SHA, "--", rel)
	} else {
		args = append([]string{"diff"}, diffFlags...)
		args = append(args, d.Parents[0], d.SHA, "--", rel)
		for _, f := range d.Files {
			if f.Path == rel && f.OrigPath != "" {
				args = append(args, f.OrigPath)
			}
		}
	}
	out, err := w.gitOpts(ctx, o, args...)
	return finishDiff(rel, out, err)
}

// ── branches ─────────────────────────────────────────────────────────────

// Branch is a local or remote-tracking branch.
type Branch struct {
	Name     string `json:"name"`
	SHA      string `json:"sha"`
	Upstream string `json:"upstream,omitempty"`
	Ahead    int    `json:"ahead"`
	Behind   int    `json:"behind"`
	Gone     bool   `json:"gone"`
	Current  bool   `json:"current"`
	Date     int64  `json:"date"`
	Subject  string `json:"subject"`
	Remote   bool   `json:"remote"`
}

var trackRe = regexp.MustCompile(`(ahead|behind) (\d+)`)

// Branches lists local and remote-tracking branches.
func (w *Workspace) Branches(ctx context.Context) ([]Branch, error) {
	out, err := w.git(ctx, "for-each-ref",
		"--format=%(refname)%1f%(objectname)%1f%(upstream:short)%1f%(upstream:track,nobracket)%1f%(HEAD)%1f%(committerdate:unix)%1f%(contents:subject)",
		"refs/heads", "refs/remotes")
	if err != nil {
		return nil, err
	}
	res := []Branch{}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.SplitN(line, "\x1f", 7)
		if len(f) < 7 {
			continue
		}
		b := Branch{SHA: f[1], Upstream: f[2], Current: f[4] == "*", Subject: f[6]}
		b.Date, _ = strconv.ParseInt(f[5], 10, 64)
		switch {
		case strings.HasPrefix(f[0], "refs/heads/"):
			b.Name = strings.TrimPrefix(f[0], "refs/heads/")
		case strings.HasPrefix(f[0], "refs/remotes/"):
			b.Name = strings.TrimPrefix(f[0], "refs/remotes/")
			b.Remote = true
			if strings.HasSuffix(b.Name, "/HEAD") {
				continue
			}
		default:
			continue
		}
		b.Gone = f[3] == "gone"
		for _, m := range trackRe.FindAllStringSubmatch(f[3], -1) {
			n, _ := strconv.Atoi(m[2])
			if m[1] == "ahead" {
				b.Ahead = n
			} else {
				b.Behind = n
			}
		}
		res = append(res, b)
	}
	return res, nil
}

// resolveStart validates a start point: a local branch, remote branch or sha.
func (w *Workspace) resolveStart(ctx context.Context, start string) (string, error) {
	if start == "" {
		return "", nil
	}
	if shaRe.MatchString(start) && w.refExists(ctx, start+"^{commit}") {
		return start, nil
	}
	if err := w.checkRefName(ctx, "refs/heads/", start); err != nil {
		return "", err
	}
	for _, full := range []string{"refs/heads/" + start, "refs/remotes/" + start, "refs/tags/" + start} {
		if w.refExists(ctx, full) {
			return full, nil
		}
	}
	return "", invalid("unknown start point %q", start)
}

// CreateBranch creates name at start (default HEAD) and optionally switches.
func (w *Workspace) CreateBranch(ctx context.Context, name, start string, checkout bool) error {
	if err := w.checkRefName(ctx, "refs/heads/", name); err != nil {
		return err
	}
	if w.refExists(ctx, "refs/heads/"+name) {
		return invalid("branch %q already exists", name)
	}
	from, err := w.resolveStart(ctx, start)
	if err != nil {
		return err
	}
	var args []string
	if checkout {
		args = []string{"switch", "-c", name}
	} else {
		args = []string{"branch", "--end-of-options", name}
	}
	if from != "" {
		args = append(args, from)
	}
	_, err = w.git(ctx, args...)
	return err
}

// DeleteBranch deletes a local branch (force allows unmerged branches).
func (w *Workspace) DeleteBranch(ctx context.Context, name string, force bool) error {
	if err := w.checkRefName(ctx, "refs/heads/", name); err != nil {
		return err
	}
	flag := "-d"
	if force {
		flag = "-D"
	}
	_, err := w.git(ctx, "branch", flag, "--end-of-options", name)
	return err
}

// Switch checks out a local branch, or creates a tracking branch for a
// remote one ("origin/feature" → "feature"). stash first shelves changes.
func (w *Workspace) Switch(ctx context.Context, name string, stash bool) error {
	if w.refExists(ctx, "refs/heads/"+name) {
		if err := w.checkRefName(ctx, "refs/heads/", name); err != nil {
			return err
		}
		if stash {
			if err := w.autoStash(ctx, name); err != nil {
				return err
			}
		}
		_, err := w.git(ctx, "switch", "--no-guess", name)
		return err
	}
	if err := w.checkRefName(ctx, "refs/remotes/", name); err != nil {
		return err
	}
	if !w.refExists(ctx, "refs/remotes/"+name) {
		return invalid("unknown branch %q", name)
	}
	_, local, ok := strings.Cut(name, "/")
	if !ok || local == "" {
		return invalid("invalid remote branch %q", name)
	}
	if err := w.checkRefName(ctx, "refs/heads/", local); err != nil {
		return err
	}
	if w.refExists(ctx, "refs/heads/"+local) {
		return invalid("a local branch %q already exists; switch to it instead", local)
	}
	if stash {
		if err := w.autoStash(ctx, local); err != nil {
			return err
		}
	}
	_, err := w.git(ctx, "switch", "-c", local, "--track", "refs/remotes/"+name)
	return err
}

// stashEnv turns literal pathspecs off for `stash push`: its internal clean
// of untracked files relies on pathspec magic, and with
// GIT_LITERAL_PATHSPECS=1 it stashes untracked files without removing them.
// stash push is never given user paths, so nothing user-controlled is
// interpreted. (os/exec keeps the last duplicate, overriding baseEnv.)
var stashEnv = []string{"GIT_LITERAL_PATHSPECS=0"}

func (w *Workspace) autoStash(ctx context.Context, target string) error {
	_, err := w.gitOpts(ctx, runOpts{env: stashEnv}, "stash", "push", "-u", "-m", "filebrowser: before switching to "+target)
	return err
}

// Merge merges branch into the current branch. Conflicts are not an error:
// the repository is left in the merging state for the UI to resolve.
func (w *Workspace) Merge(ctx context.Context, branch string) (bool, error) {
	ref, err := w.resolveStart(ctx, branch)
	if err != nil {
		return false, err
	}
	if ref == "" {
		return false, invalid("choose a branch to merge")
	}
	_, err = w.git(ctx, "merge", "--no-edit", "--no-verify", ref)
	if err != nil && w.state() == "merging" {
		return true, nil
	}
	return false, err
}

// Rebase rebases the current branch onto branch, same conflict semantics.
func (w *Workspace) Rebase(ctx context.Context, onto string) (bool, error) {
	ref, err := w.resolveStart(ctx, onto)
	if err != nil {
		return false, err
	}
	if ref == "" {
		return false, invalid("choose a branch to rebase onto")
	}
	_, err = w.git(ctx, "rebase", "--no-verify", ref)
	if err != nil && w.state() == "rebasing" {
		return true, nil
	}
	return false, err
}

// ── conflicts ────────────────────────────────────────────────────────────

// ErrMarkers is returned when marking a file resolved that still has
// conflict markers.
var ErrMarkers = errors.New("file still contains conflict markers")

var markerRe = regexp.MustCompile(`(?m)^(<{7}|>{7})( |$)`)

// Resolve settles one conflicted file: take "ours", "theirs", or "mark"
// (the user edited it; refused while markers remain unless force).
func (w *Workspace) Resolve(ctx context.Context, p, take string, force bool) error {
	rel, err := CleanPath(p)
	if err != nil {
		return err
	}
	switch take {
	case "ours", "theirs":
		if _, err := w.git(ctx, "checkout", "--"+take, "--", rel); err != nil {
			return err
		}
	case "mark":
		if !force {
			full := filepath.Join(w.Dir, filepath.FromSlash(rel))
			if fi, err := os.Lstat(full); err == nil && fi.Mode().IsRegular() && fi.Size() < 32<<20 {
				if b, err := os.ReadFile(full); err == nil && markerRe.Match(b) {
					return ErrMarkers
				}
			}
		}
	default:
		return invalid("take must be ours, theirs or mark")
	}
	_, err = w.git(ctx, "add", "-A", "--", rel)
	return err
}

// Sequence continues or aborts the in-progress merge/rebase/cherry-pick/revert.
func (w *Workspace) Sequence(ctx context.Context, action string, id Identity) error {
	if action != "continue" && action != "abort" {
		return invalid("action must be continue or abort")
	}
	o := runOpts{env: id.env()}
	switch w.state() {
	case "merging":
		if action == "abort" {
			_, err := w.gitOpts(ctx, o, "merge", "--abort")
			return err
		}
		_, err := w.gitOpts(ctx, o, "commit", "--no-edit", "--no-verify", "-q")
		return err
	case "rebasing":
		_, err := w.gitOpts(ctx, o, "rebase", "--"+action)
		return err
	case "cherry-picking":
		_, err := w.gitOpts(ctx, o, "cherry-pick", "--"+action)
		return err
	case "reverting":
		_, err := w.gitOpts(ctx, o, "revert", "--"+action)
		return err
	}
	return invalid("no merge, rebase, cherry-pick or revert is in progress")
}

// ── stash ────────────────────────────────────────────────────────────────

// StashEntry is one stash.
type StashEntry struct {
	Index   int    `json:"index"`
	Message string `json:"message"`
	Date    int64  `json:"date"`
	SHA     string `json:"sha"`
}

// Stashes lists the stash.
func (w *Workspace) Stashes(ctx context.Context) ([]StashEntry, error) {
	res := []StashEntry{}
	if !w.refExists(ctx, "refs/stash") {
		return res, nil
	}
	out, err := w.git(ctx, "stash", "list", "--format=%gs%x1f%ct%x1f%H")
	if err != nil {
		return nil, err
	}
	for i, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		f := strings.SplitN(line, "\x1f", 3)
		if len(f) < 3 {
			continue
		}
		e := StashEntry{Index: i, Message: f[0], SHA: f[2]}
		e.Date, _ = strconv.ParseInt(f[1], 10, 64)
		res = append(res, e)
	}
	return res, nil
}

// StashPush shelves changes. Message goes as a single argv element after -m.
func (w *Workspace) StashPush(ctx context.Context, message string, untracked bool) error {
	msg, ok := cleanText(message, 200)
	if !ok {
		return invalid("stash message is invalid")
	}
	args := []string{"stash", "push"}
	if untracked {
		args = append(args, "-u")
	}
	if msg != "" {
		args = append(args, "-m", msg)
	}
	_, err := w.gitOpts(ctx, runOpts{env: stashEnv}, args...)
	return err
}

// StashApply runs apply/pop/drop on stash@{n}.
func (w *Workspace) StashApply(ctx context.Context, n int, action string) error {
	if action != "apply" && action != "pop" && action != "drop" {
		return invalid("unknown stash action")
	}
	if n < 0 || n > 10000 {
		return invalid("invalid stash index")
	}
	_, err := w.git(ctx, "stash", action, "stash@{"+strconv.Itoa(n)+"}")
	return err
}

// StashShow returns the patch of stash@{n}.
func (w *Workspace) StashShow(ctx context.Context, n int) (*Diff, error) {
	if n < 0 || n > 10000 {
		return nil, invalid("invalid stash index")
	}
	args := append([]string{"stash", "show", "-p"}, diffFlags...)
	args = append(args, "stash@{"+strconv.Itoa(n)+"}")
	out, err := w.gitOpts(ctx, runOpts{maxOut: maxDiffBytes}, args...)
	return finishDiff(fmt.Sprintf("stash@{%d}", n), out, err)
}

// ── blame ────────────────────────────────────────────────────────────────

// BlameLine is one line of a blamed file.
type BlameLine struct {
	SHA  string `json:"sha"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

// BlameCommit summarises a commit referenced by blame lines.
type BlameCommit struct {
	Author  string `json:"author"`
	Date    int64  `json:"date"`
	Summary string `json:"summary"`
}

// Blame is the result of git blame.
type Blame struct {
	Path    string                 `json:"path"`
	Lines   []BlameLine            `json:"lines"`
	Commits map[string]BlameCommit `json:"commits"`
}

// Blame annotates p at HEAD (uncommitted lines show the zero sha).
func (w *Workspace) Blame(ctx context.Context, p string) (*Blame, error) {
	rel, err := CleanPath(p)
	if err != nil {
		return nil, err
	}
	out, err := w.gitOpts(ctx, runOpts{maxOut: maxBlameBytes}, "blame", "--porcelain", "--", rel)
	if err != nil {
		if errors.Is(err, errTruncated) {
			return nil, invalid("file is too large to blame")
		}
		return nil, err
	}
	return parseBlame(rel, out), nil
}

func parseBlame(p string, out []byte) *Blame {
	b := &Blame{Path: p, Lines: []BlameLine{}, Commits: map[string]BlameCommit{}}
	var cur string
	for _, line := range strings.Split(string(out), "\n") {
		if line == "" {
			continue
		}
		if line[0] == '\t' {
			b.Lines = append(b.Lines, BlameLine{SHA: cur, Line: len(b.Lines) + 1, Text: line[1:]})
			continue
		}
		f := strings.SplitN(line, " ", 2)
		if len(f[0]) == 40 || len(f[0]) == 64 {
			if shaRe.MatchString(f[0]) {
				cur = f[0]
				if _, ok := b.Commits[cur]; !ok {
					b.Commits[cur] = BlameCommit{}
				}
				continue
			}
		}
		if len(f) < 2 {
			continue
		}
		c := b.Commits[cur]
		switch f[0] {
		case "author":
			c.Author = f[1]
		case "author-time":
			c.Date, _ = strconv.ParseInt(f[1], 10, 64)
		case "summary":
			c.Summary = f[1]
		}
		b.Commits[cur] = c
	}
	return b
}
