package remote

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

const (
	dialTimeout      = 10 * time.Second
	handshakeTimeout = 15 * time.Second
	clientVersion    = "SSH-2.0-filebrowser-remote"
)

var (
	// ErrDisabled is returned when the feature is not enabled.
	ErrDisabled = errors.New("remote: feature disabled (set FB_REMOTES_ENABLE)")
	// ErrUnpinned is returned when connecting to a target with no pinned host key.
	ErrUnpinned = errors.New("remote: host key is not pinned; scan and pin it first")
	// ErrHostKeyMismatch is returned when the server's key differs from the pin.
	ErrHostKeyMismatch = errors.New("remote: host key does not match the pinned fingerprint (possible MITM or server rebuild)")
	// ErrNoCredential is returned when a target has no stored secret.
	ErrNoCredential = errors.New("remote: no credential stored for this target")

	errScanDone = errors.New("scan complete")
)

// Resolver used for allowlist checks. Overridable in tests.
var defaultResolver Resolver = net.DefaultResolver

// ScanResult is the server host key observed during a scan.
type ScanResult struct {
	Fingerprint string `json:"fingerprint"`
	Algorithm   string `json:"algorithm"`
	Address     string `json:"address"`
}

// dial resolves t through the allowlist and opens a TCP connection to the
// checked address.
func (c *Config) dial(ctx context.Context, t *Target) (net.Conn, string, error) {
	if !c.Enabled {
		return nil, "", ErrDisabled
	}
	ap, err := c.Allow.Resolve(ctx, defaultResolver, t.Host, t.Port)
	if err != nil {
		return nil, "", err
	}
	d := net.Dialer{Timeout: dialTimeout}
	conn, err := d.DialContext(ctx, "tcp", ap.String())
	if err != nil {
		return nil, "", fmt.Errorf("remote: connect %s: %w", ap, err)
	}
	return conn, ap.String(), nil
}

// handshake runs the SSH handshake on conn, bounded by ctx and handshakeTimeout.
func handshake(ctx context.Context, conn net.Conn, addr string, cfg *ssh.ClientConfig) (ssh.Conn, <-chan ssh.NewChannel, <-chan *ssh.Request, error) {
	deadline := time.Now().Add(handshakeTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()

	sc, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		return nil, nil, nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return sc, chans, reqs, nil
}

// Scan connects to t and returns its host key without authenticating: the
// host-key callback aborts the handshake before any credential is offered,
// so an impostor server learns nothing.
func (c *Config) Scan(ctx context.Context, t *Target) (*ScanResult, error) {
	conn, addr, err := c.dial(ctx, t)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	var res ScanResult
	cfg := &ssh.ClientConfig{
		User:          t.Username,
		ClientVersion: clientVersion,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			res = ScanResult{Fingerprint: Fingerprint(key), Algorithm: key.Type(), Address: addr}
			return errScanDone
		},
	}
	_, _, _, err = handshake(ctx, conn, addr, cfg)
	if res.Fingerprint != "" {
		return &res, nil
	}
	if err == nil {
		err = errors.New("remote: server did not present a host key")
	}
	return nil, fmt.Errorf("remote: scan %s: %w", addr, err)
}

// Session is an authenticated SFTP session. Its lifetime is bound to the
// context passed to Connect: when that context ends the connection is torn
// down, which unblocks any SFTP call stuck on an unresponsive server.
type Session struct {
	SSH     *ssh.Client
	SFTP    *sftp.Client
	Address string
	stop    func() bool
}

// Close closes the SFTP and SSH layers.
func (s *Session) Close() error {
	if s.stop != nil {
		s.stop()
	}
	if s.SFTP != nil {
		_ = s.SFTP.Close()
	}
	return s.SSH.Close()
}

// Connect opens an authenticated SFTP session to t, enforcing the pinned host
// key. kp is the target's key profile when t.AuthType is AuthProfile (the
// caller resolves it from storage); it is ignored otherwise.
func (c *Config) Connect(ctx context.Context, t *Target, kp *KeyProfile) (*Session, error) {
	if !c.Enabled {
		return nil, ErrDisabled
	}
	if t.HostKey == "" {
		return nil, ErrUnpinned
	}
	auth, err := c.authMethod(t, kp)
	if err != nil {
		return nil, err
	}

	conn, addr, err := c.dial(ctx, t)
	if err != nil {
		return nil, err
	}

	pinned := t.HostKey
	cfg := &ssh.ClientConfig{
		User:          t.Username,
		Auth:          []ssh.AuthMethod{auth},
		ClientVersion: clientVersion,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if Fingerprint(key) != pinned {
				return ErrHostKeyMismatch
			}
			return nil
		},
	}
	sc, chans, reqs, err := handshake(ctx, conn, addr, cfg)
	if err != nil {
		conn.Close()
		if errors.Is(err, ErrHostKeyMismatch) {
			return nil, ErrHostKeyMismatch
		}
		return nil, fmt.Errorf("remote: ssh %s: %w", addr, err)
	}
	client := ssh.NewClient(sc, chans, reqs)
	// Everything after the handshake (subsystem start, every SFTP request)
	// has no deadline of its own: closing the client on ctx end bounds it.
	stop := context.AfterFunc(ctx, func() { _ = client.Close() })

	sc2, err := sftp.NewClient(client)
	if err != nil {
		stop()
		client.Close()
		if ctx.Err() != nil {
			return nil, fmt.Errorf("remote: sftp subsystem: %w", ctx.Err())
		}
		return nil, fmt.Errorf("remote: sftp subsystem: %w", err)
	}
	return &Session{SSH: client, SFTP: sc2, Address: addr, stop: stop}, nil
}

// ErrNoProfile is returned when a profile-auth target has no usable profile.
var ErrNoProfile = errors.New("remote: the SSH key profile for this server is missing")

func (c *Config) authMethod(t *Target, kp *KeyProfile) (ssh.AuthMethod, error) {
	if c.sealer == nil {
		return nil, ErrDisabled
	}
	if t.AuthType == AuthProfile {
		if kp == nil || kp.ID != t.KeyProfileID {
			return nil, ErrNoProfile
		}
		key, err := c.sealer.Open(kp.ID, fieldProfileKey, kp.KeyBox)
		if err != nil {
			return nil, err
		}
		if len(key) == 0 {
			return nil, ErrNoCredential
		}
		pass, err := c.sealer.Open(kp.ID, fieldProfilePassphrase, kp.PassphraseBox)
		if err != nil {
			return nil, err
		}
		signer, _, err := ParseKey(key, pass, "")
		if err != nil {
			return nil, err
		}
		return ssh.PublicKeys(signer), nil
	}
	secret, err := c.sealer.Open(t.ID, fieldSecret, t.SecretBox)
	if err != nil {
		return nil, err
	}
	if len(secret) == 0 {
		return nil, ErrNoCredential
	}
	switch t.AuthType {
	case AuthPassword:
		pw := string(secret)
		return ssh.Password(pw), nil
	case AuthKey:
		pass, err := c.sealer.Open(t.ID, fieldPassphrase, t.PassphraseBox)
		if err != nil {
			return nil, err
		}
		signer, _, err := ParseKey(secret, pass, "")
		if err != nil {
			return nil, err
		}
		return ssh.PublicKeys(signer), nil
	default:
		return nil, invalid("unknown auth type")
	}
}

// Credentials is plaintext credential input from an admin request.
type Credentials struct {
	GenerateKey    bool
	PrivateKey     []byte
	Passphrase     []byte
	Password       []byte
	ServiceAccount []byte // Google service-account JSON key (Drive)
}

// Empty reports whether no credential was supplied.
func (cr Credentials) Empty() bool {
	return !cr.GenerateKey && len(cr.PrivateKey) == 0 && len(cr.Password) == 0 && len(cr.ServiceAccount) == 0
}

// ValidateCredentials checks cr is usable for authType without sealing it.
func ValidateCredentials(authType AuthType, cr Credentials) error {
	switch authType {
	case AuthProfile:
		return nil
	case AuthKey:
		switch {
		case cr.GenerateKey:
			return nil
		case len(cr.PrivateKey) > 0:
			_, _, err := ParseKey(cr.PrivateKey, cr.Passphrase, "")
			return err
		}
		return invalid("key auth needs generateKey or a privateKey")
	case AuthPassword:
		if len(cr.Password) == 0 || len(cr.Password) > 1024 {
			return invalid("password must be 1–1024 bytes")
		}
		return nil
	case AuthServiceAccount:
		_, err := ParseServiceAccount(cr.ServiceAccount)
		return err
	}
	return invalid("unknown auth type")
}

// ApplyCredentials validates cr for t.AuthType and seals it into t. t.ID must
// already be assigned, because the ciphertext is bound to it.
func (c *Config) ApplyCredentials(t *Target, cr Credentials) error {
	if c.sealer == nil {
		return ErrDisabled
	}
	if t.ID == 0 {
		return errors.New("remote: target must be saved before sealing credentials")
	}
	comment := "filebrowser-" + t.Name

	var secret, pass []byte
	switch t.AuthType {
	case AuthProfile:
		// The key lives in the profile: drop any inline credential.
		t.SecretBox, t.PassphraseBox, t.PublicKey = nil, nil, ""
		return nil
	case AuthKey:
		switch {
		case cr.GenerateKey:
			priv, pub, err := GenerateKey(comment)
			if err != nil {
				return err
			}
			secret, t.PublicKey = priv, pub
		case len(cr.PrivateKey) > 0:
			_, pub, err := ParseKey(cr.PrivateKey, cr.Passphrase, comment)
			if err != nil {
				return err
			}
			secret, pass, t.PublicKey = cr.PrivateKey, cr.Passphrase, pub
		default:
			return invalid("key auth needs generateKey or a privateKey")
		}
	case AuthPassword:
		if len(cr.Password) == 0 || len(cr.Password) > 1024 {
			return invalid("password must be 1–1024 bytes")
		}
		secret, t.PublicKey = cr.Password, ""
	case AuthServiceAccount:
		sa, err := ParseServiceAccount(cr.ServiceAccount)
		if err != nil {
			return err
		}
		secret, t.PublicKey, t.ClientEmail = cr.ServiceAccount, "", sa.ClientEmail
	default:
		return invalid("unknown auth type")
	}

	sb, err := c.sealer.Seal(t.ID, fieldSecret, secret)
	if err != nil {
		return err
	}
	pb, err := c.sealer.Seal(t.ID, fieldPassphrase, pass)
	if err != nil {
		return err
	}
	t.SecretBox, t.PassphraseBox = sb, pb
	return nil
}
