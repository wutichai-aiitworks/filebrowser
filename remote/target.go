package remote

import (
	"errors"
	"fmt"
	"net"
	"path"
	"strings"
	"time"
	"unicode/utf8"
)

// AuthType selects how a target authenticates.
type AuthType string

const (
	AuthKey      AuthType = "key"
	AuthPassword AuthType = "password"
)

// Sealed-field names, used as part of the AEAD associated data.
const (
	fieldSecret     = "secret"
	fieldPassphrase = "passphrase"
)

// Target is a registered remote SFTP server, as persisted.
//
// storm persists structs through its JSON codec, so the sealed fields must
// carry real JSON names to be stored at all. They are kept out of the API
// structurally instead: handlers only ever render View, which has no secret
// fields. Never pass a *Target to renderJSON.
type Target struct {
	ID            uint      `storm:"id,increment" json:"id"`
	Name          string    `storm:"unique" json:"name"`
	Host          string    `json:"host"`
	Port          int       `json:"port"`
	Username      string    `json:"username"`
	AuthType      AuthType  `json:"authType"`
	KeyProfileID  uint      `json:"keyProfileId"`
	SecretBox     []byte    `json:"secretBox"`
	PassphraseBox []byte    `json:"passphraseBox"`
	PublicKey     string    `json:"publicKey"`
	HostKey       string    `json:"hostKey"`
	BasePath      string    `json:"basePath"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// View is the API representation of a Target. It never carries secrets.
type View struct {
	ID           uint      `json:"id"`
	Name         string    `json:"name"`
	Host         string    `json:"host"`
	Port         int       `json:"port"`
	Username     string    `json:"username"`
	AuthType     AuthType  `json:"authType"`
	KeyProfileID uint      `json:"keyProfileId"`
	HasSecret    bool      `json:"hasSecret"`
	PublicKey    string    `json:"publicKey"`
	HostKey      string    `json:"hostKey"`
	Pinned       bool      `json:"pinned"`
	BasePath     string    `json:"basePath"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// View returns the secret-free representation.
func (t *Target) View() View {
	return View{
		ID: t.ID, Name: t.Name, Host: t.Host, Port: t.Port, Username: t.Username,
		AuthType: t.AuthType, KeyProfileID: t.KeyProfileID,
		HasSecret: len(t.SecretBox) > 0 || (t.AuthType == AuthProfile && t.KeyProfileID != 0),
		PublicKey: t.PublicKey,
		HostKey:   t.HostKey, Pinned: t.HostKey != "", BasePath: t.BasePath,
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
	}
}

// ErrInvalid wraps validation failures; handlers map it to 400.
var ErrInvalid = errors.New("invalid remote target")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// Normalize trims and validates the non-secret fields in place.
func (t *Target) Normalize() error {
	t.Name = strings.TrimSpace(t.Name)
	t.Host = normHost(t.Host)
	t.Username = strings.TrimSpace(t.Username)

	if t.Name == "" || utf8.RuneCountInString(t.Name) > 64 {
		return invalid("name must be 1–64 characters")
	}
	if t.Host == "" || len(t.Host) > 253 || strings.ContainsAny(t.Host, " /@") {
		return invalid("host is not valid")
	}
	if _, _, err := net.SplitHostPort(t.Host); err == nil {
		return invalid("put the port in the port field, not the host")
	}
	if t.Port == 0 {
		t.Port = 22
	}
	if t.Port < 1 || t.Port > 65535 {
		return invalid("port must be 1–65535")
	}
	if t.Username == "" || len(t.Username) > 64 || strings.ContainsAny(t.Username, " @:/") {
		return invalid("username is not valid")
	}
	switch t.AuthType {
	case AuthProfile:
		if t.KeyProfileID == 0 {
			return invalid("choose an SSH key profile")
		}
	case AuthKey, AuthPassword:
		t.KeyProfileID = 0
	default:
		return invalid("authType must be %q, %q or %q", AuthProfile, AuthPassword, AuthKey)
	}

	base := strings.TrimSpace(t.BasePath)
	if base == "" {
		base = "/"
	}
	if !strings.HasPrefix(base, "/") {
		return invalid("basePath must be absolute")
	}
	t.BasePath = path.Clean(base)
	return nil
}

// Store is the persistence backend for targets.
type Store interface {
	All() ([]*Target, error)
	Get(id uint) (*Target, error)
	Save(t *Target) error
	Delete(id uint) error
}

// Storage wraps a Store.
type Storage struct {
	back Store
}

// NewStorage returns a Storage over back.
func NewStorage(back Store) *Storage { return &Storage{back: back} }

func (s *Storage) All() ([]*Target, error)      { return s.back.All() }
func (s *Storage) Get(id uint) (*Target, error) { return s.back.Get(id) }
func (s *Storage) Delete(id uint) error         { return s.back.Delete(id) }

// Save validates and persists t.
func (s *Storage) Save(t *Target) error {
	if err := t.Normalize(); err != nil {
		return err
	}
	now := time.Now().UTC()
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}
	t.UpdatedAt = now
	return s.back.Save(t)
}
