package scm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Default timeouts. Network operations (clone/fetch/pull/push) get longer.
const (
	localTimeout   = 60 * time.Second
	networkTimeout = 15 * time.Minute
	maxStderr      = 16 << 10
	defaultMaxOut  = 8 << 20
)

// allowedSubcommands is the complete set of git subcommands filebrowser
// runs. Anything else is a programming error and refused.
var allowedSubcommands = map[string]bool{
	"add": true, "blame": true, "branch": true, "check-ref-format": true,
	"checkout": true, "clean": true, "clone": true, "commit": true,
	"config": true, "diff": true, "diff-tree": true, "fetch": true,
	"for-each-ref": true, "init": true, "log": true, "merge": true,
	"pull": true, "push": true, "rebase": true, "remote": true,
	"reset": true, "restore": true, "rev-list": true, "rev-parse": true,
	"rm": true, "show": true, "stash": true, "status": true, "switch": true,
	"cherry-pick": true, "revert": true, "version": true,
}

// hardening are -c overrides applied to every invocation. Command-line
// config beats repository config, so these hold even for a hostile .git/config
// (Guard additionally refuses such repositories outright).
var hardening = []string{
	"core.hooksPath=/dev/null",
	"core.fsmonitor=false",
	"core.untrackedCache=false",
	"core.pager=cat",
	"core.editor=true",
	"core.askPass=",
	"core.sshCommand=false",
	"core.quotePath=false",
	"credential.helper=",
	"protocol.allow=never",
	"protocol.https.allow=always",
	"http.followRedirects=false",
	"submodule.recurse=false",
	"fetch.recurseSubmodules=false",
	"diff.external=",
	"diff.mnemonicPrefix=false",
	"diff.noprefix=false",
	"commit.gpgSign=false",
	"tag.gpgSign=false",
	"log.showSignature=false",
	"gc.auto=0",
	"maintenance.auto=false",
	"color.ui=false",
	"advice.detachedHead=false",
	"init.templateDir=",
	"init.defaultBranch=main",
}

// GitError is a failed git invocation. Error() returns git's own message,
// which is what the UI shows.
type GitError struct {
	Subcommand string
	Code       int
	Stderr     string
}

func (e *GitError) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	if msg == "" {
		return fmt.Sprintf("git %s failed (exit %d)", e.Subcommand, e.Code)
	}
	// Drop progress noise and keep the meaningful tail.
	lines := []string{}
	for _, l := range strings.Split(msg, "\n") {
		if i := strings.LastIndexByte(l, '\r'); i >= 0 {
			l = l[i+1:]
		}
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "hint:") {
			continue
		}
		lines = append(lines, l)
	}
	if len(lines) > 12 {
		lines = lines[len(lines)-12:]
	}
	return strings.Join(lines, "\n")
}

// Runner executes git with a hardened, minimal environment.
type Runner struct {
	cfg *Config
	// Extra are additional -c overrides (tests use http.sslCAInfo).
	Extra []string
	home  string
}

// NewRunner returns a runner for cfg.
func NewRunner(cfg *Config) *Runner {
	home := filepath.Join(os.TempDir(), "fb-git-home")
	_ = os.MkdirAll(home, 0o700)
	return &Runner{cfg: cfg, home: home}
}

// runOpts controls one invocation.
type runOpts struct {
	dir      string // working tree (absolute); GIT_DIR=<dir>/.git unless bare
	cwd      string // overrides cmd.Dir (init/clone); no GIT_DIR then
	stdin    io.Reader
	env      []string // extra environment (author identity, askpass)
	maxOut   int64
	timeout  time.Duration
	okCodes  []int // exit codes treated as success (diff --no-index → 1)
	extraCfg []string
	stderr   *strings.Builder // receives stderr on success (progress text)
}

func (r *Runner) baseEnv() []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + r.home,
		"XDG_CONFIG_HOME=" + r.home,
		"LC_ALL=C",
		"LANG=C",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_SYSTEM=" + os.DevNull,
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_LITERAL_PATHSPECS=1",
		"GIT_PROTOCOL_FROM_USER=0",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_EDITOR=true",
		"GIT_SEQUENCE_EDITOR=true",
		"GIT_PAGER=cat",
		"GIT_MERGE_AUTOEDIT=no",
	}
	// Operator-level proxy settings pass through; nothing repo-controlled does.
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy", "SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// run executes `git <args>` and returns stdout.
func (r *Runner) run(ctx context.Context, o runOpts, args ...string) ([]byte, error) {
	if len(args) == 0 || !allowedSubcommands[args[0]] {
		return nil, fmt.Errorf("scm: git subcommand %q is not allowed", firstOr(args))
	}
	timeout := o.timeout
	if timeout == 0 {
		timeout = localTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	full := make([]string, 0, 2*len(hardening)+2*len(r.Extra)+len(args)+4)
	for _, c := range hardening {
		full = append(full, "-c", c)
	}
	env := r.baseEnv()
	if o.dir != "" && o.cwd == "" {
		full = append(full, "-c", "safe.directory="+o.dir)
		env = append(env, "GIT_DIR="+filepath.Join(o.dir, ".git"), "GIT_WORK_TREE="+o.dir,
			"GIT_CEILING_DIRECTORIES="+filepath.Dir(o.dir))
	} else {
		full = append(full, "-c", "safe.directory=*")
		if o.cwd != "" {
			env = append(env, "GIT_CEILING_DIRECTORIES="+filepath.Dir(o.cwd))
		}
	}
	for _, c := range r.Extra {
		full = append(full, "-c", c)
	}
	for _, c := range o.extraCfg {
		full = append(full, "-c", c)
	}
	full = append(full, args...)

	cmd := exec.CommandContext(ctx, r.cfg.Git, full...)
	cmd.Env = append(env, o.env...)
	switch {
	case o.cwd != "":
		cmd.Dir = o.cwd
	case o.dir != "":
		cmd.Dir = o.dir
	default:
		cmd.Dir = r.home
	}
	cmd.Stdin = o.stdin
	cmd.WaitDelay = 5 * time.Second

	maxOut := o.maxOut
	if maxOut == 0 {
		maxOut = defaultMaxOut
	}
	stdout := &capBuffer{max: maxOut}
	stderr := &capBuffer{max: maxStderr, tail: true}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return stdout.Bytes(), fmt.Errorf("git %s timed out after %s", args[0], timeout)
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			for _, c := range o.okCodes {
				if ee.ExitCode() == c {
					return stdout.Bytes(), nil
				}
			}
			return stdout.Bytes(), &GitError{Subcommand: args[0], Code: ee.ExitCode(), Stderr: stderr.String()}
		}
		return stdout.Bytes(), err
	}
	if o.stderr != nil {
		o.stderr.WriteString(stderr.String())
	}
	if stdout.truncated {
		return stdout.Bytes(), errTruncated
	}
	return stdout.Bytes(), nil
}

var errTruncated = errors.New("output truncated")

func firstOr(a []string) string {
	if len(a) == 0 {
		return ""
	}
	return a[0]
}

// capBuffer keeps at most max bytes (head, or tail when tail is set).
type capBuffer struct {
	buf       bytes.Buffer
	max       int64
	tail      bool
	truncated bool
}

func (c *capBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if c.tail {
		c.buf.Write(p)
		if over := int64(c.buf.Len()) - c.max; over > 0 {
			b := c.buf.Bytes()[over:]
			nb := make([]byte, len(b))
			copy(nb, b)
			c.buf.Reset()
			c.buf.Write(nb)
			c.truncated = true
		}
		return n, nil
	}
	room := c.max - int64(c.buf.Len())
	if room <= 0 {
		c.truncated = true
		return n, nil
	}
	if int64(len(p)) > room {
		p = p[:room]
		c.truncated = true
	}
	c.buf.Write(p)
	return n, nil
}

func (c *capBuffer) Bytes() []byte  { return c.buf.Bytes() }
func (c *capBuffer) String() string { return c.buf.String() }

// Version returns `git version` output.
func (r *Runner) Version(ctx context.Context) string {
	out, err := r.run(ctx, runOpts{timeout: 5 * time.Second}, "version")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(string(out), "git version "))
}
