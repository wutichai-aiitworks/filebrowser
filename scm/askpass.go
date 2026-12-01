package scm

import (
	"fmt"
	"io"
	"os"
	"strings"
)

// The askpass helper. Git runs `$GIT_ASKPASS "<prompt>"` and reads the answer
// from stdout. GIT_ASKPASS points at the filebrowser executable itself; the
// marker variable below makes main() answer the prompt instead of starting
// the server. The token travels only in the environment of that single git
// child process — never in argv, a URL, a credential helper or a file.
const (
	askpassMarker = "FB_GIT_ASKPASS"
	askpassUser   = "FB_GIT_ASKPASS_USER"
	askpassToken  = "FB_GIT_ASKPASS_TOKEN"
)

// IsAskpass reports whether this process was started as git's askpass helper.
func IsAskpass() bool { return os.Getenv(askpassMarker) == "1" }

// AskpassMain answers one git credential prompt and returns the exit code.
func AskpassMain(args []string, out io.Writer) int {
	prompt := ""
	if len(args) > 1 {
		prompt = strings.ToLower(args[1])
	}
	switch {
	case strings.HasPrefix(prompt, "username"):
		fmt.Fprintln(out, os.Getenv(askpassUser))
	case strings.HasPrefix(prompt, "password"):
		fmt.Fprintln(out, os.Getenv(askpassToken))
	default:
		return 1
	}
	return 0
}

// askpassEnv is the environment that lets git authenticate with token.
func (r *Runner) askpassEnv(user, token string) []string {
	return []string{
		"GIT_ASKPASS=" + r.cfg.Askpass,
		askpassMarker + "=1",
		askpassUser + "=" + user,
		askpassToken + "=" + token,
	}
}
