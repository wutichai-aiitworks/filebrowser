package remote

import (
	"strings"
	"time"
	"unicode/utf8"
)

// Sealed-field names for key profiles. They differ from the target field
// names, so a profile blob can never be opened as a target's (or vice versa)
// even when the two share a numeric ID.
const (
	fieldProfileKey        = "profile-key"
	fieldProfilePassphrase = "profile-passphrase"
)

// AuthProfile authenticates with a shared KeyProfile.
const AuthProfile AuthType = "profile"

// KeyProfile is a named, reusable SSH key. Many targets may reference one
// profile; rotating it re-keys all of them at once.
type KeyProfile struct {
	ID            uint      `storm:"id,increment" json:"id"`
	Name          string    `storm:"unique" json:"name"`
	KeyBox        []byte    `json:"keyBox"`
	PassphraseBox []byte    `json:"passphraseBox"`
	PublicKey     string    `json:"publicKey"`
	Fingerprint   string    `json:"fingerprint"`
	Algorithm     string    `json:"algorithm"`
	Generated     bool      `json:"generated"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
	RotatedAt     time.Time `json:"rotatedAt"`
}

// ProfileView is the secret-free API representation of a KeyProfile.
type ProfileView struct {
	ID          uint      `json:"id"`
	Name        string    `json:"name"`
	PublicKey   string    `json:"publicKey"`
	Fingerprint string    `json:"fingerprint"`
	Algorithm   string    `json:"algorithm"`
	Generated   bool      `json:"generated"`
	UsedBy      []uint    `json:"usedBy"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
	RotatedAt   time.Time `json:"rotatedAt"`
}

// View returns the secret-free representation. usedBy lists target IDs.
func (p *KeyProfile) View(usedBy []uint) ProfileView {
	if usedBy == nil {
		usedBy = []uint{}
	}
	return ProfileView{
		ID: p.ID, Name: p.Name, PublicKey: p.PublicKey, Fingerprint: p.Fingerprint,
		Algorithm: p.Algorithm, Generated: p.Generated, UsedBy: usedBy,
		CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt, RotatedAt: p.RotatedAt,
	}
}

// Normalize validates the non-secret fields in place.
func (p *KeyProfile) Normalize() error {
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" || utf8.RuneCountInString(p.Name) > 64 {
		return invalid("key name must be 1–64 characters")
	}
	return nil
}

// ProfileStore persists key profiles.
type ProfileStore interface {
	All() ([]*KeyProfile, error)
	Get(id uint) (*KeyProfile, error)
	Save(p *KeyProfile) error
	Delete(id uint) error
}

// Profiles wraps a ProfileStore.
type Profiles struct{ back ProfileStore }

// NewProfiles returns a Profiles over back.
func NewProfiles(back ProfileStore) *Profiles { return &Profiles{back: back} }

func (s *Profiles) All() ([]*KeyProfile, error)      { return s.back.All() }
func (s *Profiles) Get(id uint) (*KeyProfile, error) { return s.back.Get(id) }
func (s *Profiles) Delete(id uint) error             { return s.back.Delete(id) }

// Save validates and persists p.
func (s *Profiles) Save(p *KeyProfile) error {
	if err := p.Normalize(); err != nil {
		return err
	}
	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	return s.back.Save(p)
}

// KeyInput is plaintext key material for creating or rotating a profile.
type KeyInput struct {
	Generate   bool
	PrivateKey []byte
	Passphrase []byte
}

// Empty reports whether no key material was supplied.
func (k KeyInput) Empty() bool { return !k.Generate && len(k.PrivateKey) == 0 }

// ValidateKeyInput checks k without sealing it.
func ValidateKeyInput(k KeyInput) error {
	switch {
	case k.Generate:
		return nil
	case len(k.PrivateKey) > 0:
		_, _, err := ParseKey(k.PrivateKey, k.Passphrase, "")
		return err
	}
	return invalid("generate a key or provide a private key")
}

// ApplyKey validates k and seals it into p. p.ID must already be assigned.
func (c *Config) ApplyKey(p *KeyProfile, k KeyInput) error {
	if c.sealer == nil {
		return ErrDisabled
	}
	if p.ID == 0 {
		return invalid("key profile must be saved before sealing")
	}
	comment := "filebrowser-" + p.Name

	var priv, pass []byte
	switch {
	case k.Generate:
		pk, _, err := GenerateKey(comment)
		if err != nil {
			return err
		}
		priv, p.Generated = pk, true
	case len(k.PrivateKey) > 0:
		priv, pass, p.Generated = k.PrivateKey, k.Passphrase, false
	default:
		return invalid("generate a key or provide a private key")
	}
	signer, line, err := ParseKey(priv, pass, comment)
	if err != nil {
		return err
	}

	kb, err := c.sealer.Seal(p.ID, fieldProfileKey, priv)
	if err != nil {
		return err
	}
	pb, err := c.sealer.Seal(p.ID, fieldProfilePassphrase, pass)
	if err != nil {
		return err
	}
	p.KeyBox, p.PassphraseBox = kb, pb
	p.PublicKey = line
	p.Fingerprint = Fingerprint(signer.PublicKey())
	p.Algorithm = signer.PublicKey().Type()
	p.RotatedAt = time.Now().UTC()
	return nil
}
