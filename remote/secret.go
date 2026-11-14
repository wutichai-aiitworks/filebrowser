package remote

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
)

// Sealer encrypts credentials at rest with AES-256-GCM.
//
// The associated data binds every ciphertext to the target it belongs to and
// the field it holds, so a database writer cannot move a sealed private key
// from one target to another (or into the password field) and have it decrypt.
type Sealer struct {
	aead cipher.AEAD
}

const sealVersion byte = 1

// NewSealer builds a Sealer from a 32-byte key.
func NewSealer(key []byte) (*Sealer, error) {
	if len(key) != 32 {
		return nil, errors.New("sealer key must be 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Sealer{aead: aead}, nil
}

func sealAAD(targetID uint, field string) []byte {
	return fmt.Appendf(nil, "fb-remote/v1/%d/%s", targetID, field)
}

// Seal encrypts plaintext for (targetID, field). Output: version || nonce || ct.
func (s *Sealer) Seal(targetID uint, field string, plaintext []byte) ([]byte, error) {
	if len(plaintext) == 0 {
		return nil, nil
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := make([]byte, 0, 1+len(nonce)+len(plaintext)+s.aead.Overhead())
	out = append(out, sealVersion)
	out = append(out, nonce...)
	return s.aead.Seal(out, nonce, plaintext, sealAAD(targetID, field)), nil
}

// ErrUnseal is returned for any decryption failure (wrong key, tampering,
// swapped blob). It deliberately carries no detail.
var ErrUnseal = errors.New("remote: cannot decrypt stored credential")

// Open decrypts a blob produced by Seal for the same (targetID, field).
func (s *Sealer) Open(targetID uint, field string, blob []byte) ([]byte, error) {
	if len(blob) == 0 {
		return nil, nil
	}
	ns := s.aead.NonceSize()
	if len(blob) < 1+ns+s.aead.Overhead() || blob[0] != sealVersion {
		return nil, ErrUnseal
	}
	pt, err := s.aead.Open(nil, blob[1:1+ns], blob[1+ns:], sealAAD(targetID, field))
	if err != nil {
		return nil, ErrUnseal
	}
	return pt, nil
}
