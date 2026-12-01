// Package scm implements admin-only Git source control on folders inside the
// filebrowser root: status, diff, stage, commit, branches, history, stash,
// conflicts, and HTTPS fetch/pull/push with fine-grained tokens.
//
// Git is a powerful program that runs code from repository configuration
// (hooks, fsmonitor, filters, textconv, aliases, ssh commands…). Every
// invocation therefore goes through Runner, which neutralises those vectors,
// and Guard, which refuses repositories whose local config contains anything
// outside a small allow-list. See docs/features/source-control.md.
package scm

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/filebrowser/filebrowser/v2/remote"
)

const (
	envEnable        = "FB_GIT_ENABLE"
	envAllow         = "FB_GIT_ALLOW"
	envSecretKeyFile = "FB_GIT_SECRET_KEY_FILE"
	envRemotesKey    = "FB_REMOTES_SECRET_KEY_FILE"
	envBinary        = "FB_GIT_BINARY"

	defaultAllow = "github.com"
)

var (
	// ErrInvalid wraps validation failures (HTTP 400).
	ErrInvalid = errors.New("invalid request")
	// ErrNotAllowed is returned for remote URLs outside FB_GIT_ALLOW (HTTP 403).
	ErrNotAllowed = errors.New("remote host is not in FB_GIT_ALLOW")
	// ErrUnsafeRepo is returned when a repository's config carries keys that
	// could execute code or redirect traffic (HTTP 409).
	ErrUnsafeRepo = errors.New("repository config contains unsupported keys")
	// ErrBusy is returned when another operation holds the repository (HTTP 409).
	ErrBusy = errors.New("another operation is running on this repository")
	// ErrNoToken is returned when a token is required but cannot be opened.
	ErrNoToken = errors.New("no usable access token for this repository")
)

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// Config is the operator-controlled configuration. Like remote.Config it is
// read from the environment only, so an admin session cannot widen it.
type Config struct {
	Enabled bool
	Allow   []string // lower-case host names; "*.example.com" matches subdomains
	Git     string   // absolute path of the git binary
	Askpass string   // absolute path of this executable (askpass helper)
	sealer  *remote.Sealer
	anyPort bool // tests only: allow https URLs on non-default ports
}

// Sealer returns the token sealer (nil when disabled or no key configured).
func (c *Config) Sealer() *remote.Sealer { return c.sealer }

// Disabled is the zero configuration.
func Disabled() *Config { return &Config{} }

// NewConfig builds an enabled configuration directly (tests, embedders).
func NewConfig(allow []string, key []byte, gitPath string) (*Config, error) {
	c := &Config{Enabled: true, Git: gitPath}
	for _, h := range allow {
		c.Allow = append(c.Allow, strings.ToLower(strings.TrimSpace(h)))
	}
	if key != nil {
		s, err := remote.NewSealer(key)
		if err != nil {
			return nil, err
		}
		c.sealer = s
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	c.Askpass = exe
	return c, nil
}

// ConfigFromEnv reads FB_GIT_* from the environment. A misconfigured but
// enabled feature returns an error; callers run with it disabled.
func ConfigFromEnv() (*Config, error) {
	enabled, _ := strconv.ParseBool(strings.TrimSpace(os.Getenv(envEnable)))
	if !enabled {
		return Disabled(), nil
	}
	allowRaw := os.Getenv(envAllow)
	if strings.TrimSpace(allowRaw) == "" {
		allowRaw = defaultAllow
	}
	allow, err := ParseAllow(allowRaw)
	if err != nil {
		return Disabled(), fmt.Errorf("%s: %w", envAllow, err)
	}

	gitPath := strings.TrimSpace(os.Getenv(envBinary))
	if gitPath == "" {
		gitPath = "git"
	}
	if gitPath, err = exec.LookPath(gitPath); err != nil {
		return Disabled(), fmt.Errorf("git binary not found: %w", err)
	}

	var key []byte
	keyFile := strings.TrimSpace(os.Getenv(envSecretKeyFile))
	if keyFile == "" {
		keyFile = strings.TrimSpace(os.Getenv(envRemotesKey))
	}
	if keyFile != "" {
		if key, err = remote.LoadKeyFile(keyFile); err != nil {
			return Disabled(), fmt.Errorf("%s: %w", envSecretKeyFile, err)
		}
	}
	cfg, err := NewConfig(allow, key, gitPath)
	if err != nil {
		return Disabled(), err
	}
	return cfg, nil
}

// ParseAllow parses a comma/space separated host list.
func ParseAllow(s string) ([]string, error) {
	var out []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' }) {
		h := strings.ToLower(strings.TrimSpace(f))
		base := strings.TrimPrefix(h, "*.")
		if base == "" || strings.ContainsAny(base, "/:@*?#[]") || strings.HasPrefix(base, ".") {
			return nil, fmt.Errorf("invalid host %q (use host names like github.com or *.example.com)", f)
		}
		out = append(out, h)
	}
	if len(out) == 0 {
		return nil, errors.New("empty host list")
	}
	return out, nil
}

func (c *Config) hostAllowed(host string) bool {
	host = strings.ToLower(host)
	for _, a := range c.Allow {
		if a == host {
			return true
		}
		if base, ok := strings.CutPrefix(a, "*."); ok && strings.HasSuffix(host, "."+base) {
			return true
		}
	}
	return false
}

// CheckURL validates a remote URL: https only, no embedded credentials, no
// query/fragment, host in FB_GIT_ALLOW. It returns the normalised URL and host.
func (c *Config) CheckURL(raw string) (string, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", invalid("a remote URL is required")
	}
	if strings.ContainsAny(raw, " \t\r\n\x00") || strings.HasPrefix(raw, "-") {
		return "", "", invalid("remote URL contains invalid characters")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Opaque != "" {
		return "", "", invalid("only https:// remote URLs are supported (for example https://github.com/owner/repo.git)")
	}
	if u.User != nil {
		return "", "", invalid("do not put credentials in the URL; attach an access token instead")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", "", invalid("remote URL must not contain a query or fragment")
	}
	if u.Port() != "" && u.Port() != "443" && !c.anyPort {
		return "", "", invalid("remote URL must use the default https port")
	}
	host := strings.ToLower(u.Hostname())
	if !c.hostAllowed(host) {
		return "", "", fmt.Errorf("%w: %s (allowed: %s)", ErrNotAllowed, host, strings.Join(c.Allow, ", "))
	}
	if strings.Trim(u.Path, "/") == "" {
		return "", "", invalid("remote URL must include the repository path")
	}
	u.Host = strings.ToLower(u.Host)
	return u.String(), host, nil
}
