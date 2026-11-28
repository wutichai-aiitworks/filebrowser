// Package agents connects filebrowser to fbhub, the control-plane hub of
// filebrowser-agent (hyper/filebrowser-agent). fbhub owns the agent
// listener, the hub key and the enrollment registry; filebrowser only
// talks to its local control API (fbhub.v1.Hub) over a Unix socket, where
// fbhub checks the caller's uid. See docs/features/agents.md.
package agents

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	envEnable = "FB_AGENTS_ENABLE"
	envSocket = "FB_AGENTS_SOCKET"

	// DefaultSocket is where fbhub's systemd unit puts the control socket.
	DefaultSocket = "/run/fbhub/control.sock"
)

// Config is the operator-controlled configuration. Like the remotes
// feature, it comes only from the environment, so an admin session can't
// point filebrowser at a different hub through the API.
type Config struct {
	Enabled bool
	Socket  string
}

// ConfigFromEnv reads FB_AGENTS_ENABLE and FB_AGENTS_SOCKET. A feature
// that is enabled but misconfigured returns an error; callers run with it
// disabled rather than half-enabled.
func ConfigFromEnv() (*Config, error) {
	return configFrom(os.Getenv)
}

func configFrom(getenv func(string) string) (*Config, error) {
	cfg := &Config{Socket: DefaultSocket}
	raw := strings.TrimSpace(getenv(envEnable))
	if raw == "" {
		return cfg, nil
	}
	on, err := strconv.ParseBool(raw)
	if err != nil {
		return cfg, fmt.Errorf("%s: %q is not a boolean", envEnable, raw)
	}
	if !on {
		return cfg, nil
	}
	if s := strings.TrimSpace(getenv(envSocket)); s != "" {
		if !filepath.IsAbs(s) || filepath.Clean(s) != s {
			return cfg, fmt.Errorf("%s: %q must be a clean absolute path", envSocket, s)
		}
		cfg.Socket = s
	}
	cfg.Enabled = true
	return cfg, nil
}

// ErrDisabled is returned by a hub client when the feature is off.
var ErrDisabled = errors.New("agents are disabled (set FB_AGENTS_ENABLE=true)")
