// Package secretbox encrypts the secrets Zunft keeps in its database, such as sources' tokens:
// AES-256-GCM with the key from ZUNFT_SECRET_KEY. Losing the key means entering the secrets
// again; nothing else depends on it.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
)

// ErrNoKey: no key is configured, so nothing can be stored encrypted.
var ErrNoKey = errors.New("no secret key: set ZUNFT_SECRET_KEY (32 random bytes, base64) to store tokens")

type Box struct{ aead cipher.AEAD }

// New takes the key as base64 of 32 bytes; an empty key gives a box that refuses to work.
func New(key string) (*Box, error) {
	if key == "" {
		return &Box{}, nil
	}
	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(raw) != 32 {
		return nil, fmt.Errorf("ZUNFT_SECRET_KEY must be 32 bytes, base64-encoded (e.g. openssl rand -base64 32)")
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

// Seal encrypts: a random nonce, then the ciphertext.
func (b *Box) Seal(plain []byte) ([]byte, error) {
	if b == nil || b.aead == nil {
		return nil, ErrNoKey
	}
	nonce := make([]byte, b.aead.NonceSize(), b.aead.NonceSize()+len(plain)+b.aead.Overhead())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return b.aead.Seal(nonce, nonce, plain, nil), nil
}

// Open decrypts what Seal made with the same key.
func (b *Box) Open(sealed []byte) ([]byte, error) {
	if b == nil || b.aead == nil {
		return nil, ErrNoKey
	}
	n := b.aead.NonceSize()
	if len(sealed) < n {
		return nil, errors.New("the secret is damaged")
	}
	plain, err := b.aead.Open(nil, sealed[:n], sealed[n:], nil)
	if err != nil {
		return nil, errors.New("the secret can't be decrypted: was ZUNFT_SECRET_KEY changed?")
	}
	return plain, nil
}
