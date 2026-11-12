// Package secrets encrypts credentials (webhook addresses, tokens) before they are stored.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	minKeyLength  = 32
	formatVersion = 0x01 // first byte of every sealed value, leaving room to change algorithm or rotate keys
	keyFile       = "secret_key"
)

// Box seals and opens values with AES-256-GCM under a key derived from the master key.
type Box struct {
	aead cipher.AEAD
}

// New derives the encryption key from masterKey, which must be at least 32 characters.
func New(masterKey string) (*Box, error) {
	if len(masterKey) < minKeyLength {
		return nil, fmt.Errorf("secret key must be at least %d characters", minKeyLength)
	}
	key, err := hkdf.Key(sha256.New, []byte(masterKey), nil, "picus/secrets/v1", 32)
	if err != nil {
		return nil, fmt.Errorf("derive key: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create cipher: %w", err)
	}
	return &Box{aead: aead}, nil
}

// Load uses the configured master key. Without one it reads <dataDir>/secret_key, generating and
// saving a random key (readable by the owner only) on first use, so stored credentials survive restarts.
func Load(configured, dataDir string) (*Box, error) {
	if configured != "" {
		return New(configured)
	}
	path := filepath.Join(dataDir, keyFile)
	saved, err := os.ReadFile(path)
	if err == nil {
		return New(strings.TrimSpace(string(saved)))
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return nil, fmt.Errorf("generate secret key: %w", err)
	}
	generated := hex.EncodeToString(random)
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	if err := os.WriteFile(path, []byte(generated+"\n"), 0o600); err != nil {
		return nil, fmt.Errorf("write %s: %w", path, err)
	}
	return New(generated)
}

// Seal encrypts plaintext and binds it to purpose, so it cannot be opened for another use.
func (b *Box) Seal(purpose string, plaintext []byte) ([]byte, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("generate nonce: %w", err)
	}
	sealed := append([]byte{formatVersion}, nonce...)
	return b.aead.Seal(sealed, nonce, plaintext, []byte(purpose)), nil
}

// Open reverses Seal. It fails when the value was tampered with or sealed under another key or purpose.
func (b *Box) Open(purpose string, sealed []byte) ([]byte, error) {
	nonceSize := b.aead.NonceSize()
	if len(sealed) < 1+nonceSize+b.aead.Overhead() || sealed[0] != formatVersion {
		return nil, errors.New("sealed value is malformed")
	}
	plaintext, err := b.aead.Open(nil, sealed[1:1+nonceSize], sealed[1+nonceSize:], []byte(purpose))
	if err != nil {
		return nil, errors.New("cannot open sealed value")
	}
	return plaintext, nil
}
