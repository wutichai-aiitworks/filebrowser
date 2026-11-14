package remote

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"strings"

	"golang.org/x/crypto/ssh"
)

// maxKeyPEM bounds pasted/uploaded private keys (an RSA-8192 PEM is ~6.5 KiB).
const maxKeyPEM = 16 << 10

// GenerateKey creates an ed25519 key pair. It returns the OpenSSH-format
// private key PEM and the authorized_keys line to install on the remote.
func GenerateKey(comment string) (privPEM []byte, authorizedKey string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", err
	}
	block, err := ssh.MarshalPrivateKey(priv, comment)
	if err != nil {
		return nil, "", err
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return nil, "", err
	}
	return pem.EncodeToMemory(block), authorizedLine(sshPub, comment), nil
}

func authorizedLine(pub ssh.PublicKey, comment string) string {
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
	if comment != "" {
		line += " " + comment
	}
	return line
}

// ParseKey validates a private key PEM (optionally passphrase-protected) and
// returns its signer and authorized_keys line.
func ParseKey(privPEM, passphrase []byte, comment string) (ssh.Signer, string, error) {
	if len(privPEM) == 0 {
		return nil, "", invalid("private key is empty")
	}
	if len(privPEM) > maxKeyPEM {
		return nil, "", invalid("private key is too large")
	}

	var (
		signer ssh.Signer
		err    error
	)
	if len(passphrase) > 0 {
		signer, err = ssh.ParsePrivateKeyWithPassphrase(privPEM, passphrase)
	} else {
		signer, err = ssh.ParsePrivateKey(privPEM)
	}
	var missing *ssh.PassphraseMissingError
	switch {
	case errors.As(err, &missing):
		return nil, "", invalid("private key is encrypted: a passphrase is required")
	case errors.Is(err, x509.IncorrectPasswordError):
		return nil, "", invalid("passphrase is incorrect")
	case err != nil:
		return nil, "", invalid("private key could not be parsed (PEM / OpenSSH formats are supported)")
	}
	return signer, authorizedLine(signer.PublicKey(), comment), nil
}

// Fingerprint returns the OpenSSH SHA-256 fingerprint ("SHA256:…").
func Fingerprint(k ssh.PublicKey) string { return ssh.FingerprintSHA256(k) }
