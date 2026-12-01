// Package remote implements admin-only SFTP push/pull to registered remote
// servers. See docs/features/remote-transfer.md for the design and threat
// model. Every security-relevant knob is read from the environment so that a
// compromised admin session cannot widen it through the API.
package remote

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	envEnable        = "FB_REMOTES_ENABLE"
	envAllow         = "FB_REMOTES_ALLOW"
	envSecretKeyFile = "FB_REMOTES_SECRET_KEY_FILE"
	envMaxConcurrent = "FB_REMOTES_MAX_CONCURRENT"
	envHealth        = "FB_REMOTES_HEALTH_INTERVAL"
	envDrive         = "FB_REMOTES_GDRIVE"

	defaultMaxConcurrent = 2
	maxMaxConcurrent     = 16
)

// Config is the operator-controlled configuration of the feature.
type Config struct {
	Enabled        bool
	Allow          *Allowlist
	MaxConcurrent  int
	HealthInterval time.Duration // 0 disables background health checks
	// Drive enables Google Drive targets (FB_REMOTES_GDRIVE). They talk to
	// fixed Google endpoints over HTTPS, outside FB_REMOTES_ALLOW, so they
	// are a separate opt-in.
	Drive  bool
	sealer *Sealer
	drive  *driveEndpoints // nil = Google's production endpoints (tests override)
}

// Sealer returns the secret sealer. It is nil when the feature is disabled.
func (c *Config) Sealer() *Sealer { return c.sealer }

// Disabled is the zero configuration: feature off.
func Disabled() *Config {
	return &Config{Allow: &Allowlist{}, MaxConcurrent: defaultMaxConcurrent, HealthInterval: defaultInterval}
}

// NewConfig builds an enabled configuration directly (used by tests and by
// embedders that do not configure through the environment).
func NewConfig(allow *Allowlist, key []byte, maxConcurrent int) (*Config, error) {
	if allow == nil || allow.Empty() {
		return nil, errors.New("remote: allowlist must not be empty")
	}
	sealer, err := NewSealer(key)
	if err != nil {
		return nil, err
	}
	if maxConcurrent < 1 || maxConcurrent > maxMaxConcurrent {
		maxConcurrent = defaultMaxConcurrent
	}
	return &Config{Enabled: true, Allow: allow, MaxConcurrent: maxConcurrent, HealthInterval: defaultInterval, sealer: sealer}, nil
}

// ConfigFromEnv reads the feature configuration from the process environment.
// If the feature is enabled but misconfigured it returns an error; callers
// should log it and run with the feature disabled rather than half-enabled.
func ConfigFromEnv() (*Config, error) {
	return configFrom(os.Getenv, os.ReadFile)
}

func configFrom(getenv func(string) string, readFile func(string) ([]byte, error)) (*Config, error) {
	cfg := Disabled()

	enabled, _ := strconv.ParseBool(strings.TrimSpace(getenv(envEnable)))
	if !enabled {
		return cfg, nil
	}

	drive, _ := strconv.ParseBool(strings.TrimSpace(getenv(envDrive)))
	allow, err := ParseAllowlist(getenv(envAllow))
	if err != nil {
		return Disabled(), fmt.Errorf("%s: %w", envAllow, err)
	}
	// An empty allowlist denies every SSH host, which is only useful for a
	// Drive-only deployment. Without Drive it is almost certainly a mistake.
	if allow.Empty() && !drive {
		return Disabled(), fmt.Errorf("%s is empty: refusing to enable remotes without a destination allowlist (or set %s=true for Drive only)", envAllow, envDrive)
	}

	keyFile := strings.TrimSpace(getenv(envSecretKeyFile))
	if keyFile == "" {
		return Disabled(), fmt.Errorf("%s is required when %s=true", envSecretKeyFile, envEnable)
	}
	raw, err := readFile(keyFile)
	if err != nil {
		return Disabled(), fmt.Errorf("%s: %w", envSecretKeyFile, err)
	}
	key, err := decodeKey(raw)
	if err != nil {
		return Disabled(), fmt.Errorf("%s: %w", envSecretKeyFile, err)
	}
	sealer, err := NewSealer(key)
	if err != nil {
		return Disabled(), err
	}

	maxConc := defaultMaxConcurrent
	if v := strings.TrimSpace(getenv(envMaxConcurrent)); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxMaxConcurrent {
			return Disabled(), fmt.Errorf("%s must be between 1 and %d", envMaxConcurrent, maxMaxConcurrent)
		}
		maxConc = n
	}

	if v := strings.TrimSpace(getenv(envHealth)); v != "" {
		d, err := time.ParseDuration(v)
		if v == "0" {
			d, err = 0, nil
		}
		if err != nil || (d != 0 && d < 10*time.Second) || d > 24*time.Hour {
			return Disabled(), fmt.Errorf("%s must be 0 (off) or a duration between 10s and 24h", envHealth)
		}
		cfg.HealthInterval = d
	}

	cfg.Enabled = true
	cfg.Drive = drive
	cfg.Allow = allow
	cfg.MaxConcurrent = maxConc
	cfg.sealer = sealer
	return cfg, nil
}

// decodeKey accepts a 32-byte key as raw bytes, 64 hex chars or base64.
func decodeKey(raw []byte) ([]byte, error) {
	if len(raw) == 32 {
		return raw, nil
	}
	s := strings.TrimSpace(string(raw))
	if b, err := hex.DecodeString(s); err == nil && len(b) == 32 {
		return b, nil
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil && len(b) == 32 {
		return b, nil
	}
	return nil, errors.New("secret key must be 32 bytes (raw, 64 hex chars, or base64)")
}

// LoadKeyFile reads and decodes a 32-byte secret key file (raw, hex or
// base64), the same format FB_REMOTES_SECRET_KEY_FILE uses. Other features
// (source control tokens) share the key through this helper.
func LoadKeyFile(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return decodeKey(raw)
}
