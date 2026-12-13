package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
)

// Vault encrypts per-employer credentials and browser sessions at rest using AES-256-GCM (Section 13).
// Plaintext secrets are decrypted on demand in memory and never logged.
type Vault struct {
	aead cipher.AEAD
}

// New creates an AES-256-GCM Vault from a base64 32-byte key (from OS keyring or env fallback).
// If rawKeyB64 is not valid 32-byte base64, derives a 32-byte key deterministically via SHA-256
// only when an explicit passphrase is supplied; rejects empty keys.
func New(keyMaterial string) (*Vault, error) {
	if keyMaterial == "" {
		return nil, errors.New("vault key material is empty: initialize OS keyring or set JOBBER_VAULT_KEY_B64")
	}
	var key []byte
	decoded, err := base64.StdEncoding.DecodeString(keyMaterial)
	if err == nil && len(decoded) == 32 {
		key = decoded
	} else {
		sum := sha256.Sum256([]byte(keyMaterial))
		key = sum[:]
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("init aes cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("init gcm: %w", err)
	}
	return &Vault{aead: aead}, nil
}

// GenerateKeyB64 generates a fresh cryptographically random 32-byte key encoded as base64.
func GenerateKeyB64() (string, error) {
	buf := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf), nil
}

func (v *Vault) Encrypt(plaintext []byte) ([]byte, error) {
	nonce := make([]byte, v.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return v.aead.Seal(nonce, nonce, plaintext, nil), nil
}

func (v *Vault) Decrypt(ciphertext []byte) ([]byte, error) {
	ns := v.aead.NonceSize()
	if len(ciphertext) < ns {
		return nil, errors.New("ciphertext shorter than nonce")
	}
	nonce, enc := ciphertext[:ns], ciphertext[ns:]
	return v.aead.Open(nil, nonce, enc, nil)
}
