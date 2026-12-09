// Package secret encrypts values herald must read back but never expose:
// webhook signing secrets and DKIM private keys. The key comes only from
// HERALD_SECRET_KEY; losing it makes stored secrets unreadable.
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
)

type Key [32]byte

// ParseKey reads a base64-encoded 32-byte key.
func ParseKey(encoded string) (Key, error) {
	var k Key
	if encoded == "" {
		return k, errors.New("HERALD_SECRET_KEY is not set; use a base64-encoded 32-byte key")
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) != len(k) {
		return k, errors.New("HERALD_SECRET_KEY must be base64 for exactly 32 bytes")
	}
	copy(k[:], raw)
	return k, nil
}

func (k Key) aead() (cipher.AEAD, error) {
	block, err := aes.NewCipher(k[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// Seal encrypts plaintext. The nonce is prepended to the ciphertext.
func Seal(k Key, plaintext []byte) ([]byte, error) {
	aead, err := k.aead()
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("seal nonce: %w", err)
	}
	return aead.Seal(nonce, nonce, plaintext, nil), nil
}

// Open decrypts a value from Seal.
func Open(k Key, ciphertext []byte) ([]byte, error) {
	aead, err := k.aead()
	if err != nil {
		return nil, err
	}
	if len(ciphertext) < aead.NonceSize() {
		return nil, errors.New("encrypted value is too short")
	}
	nonce, body := ciphertext[:aead.NonceSize()], ciphertext[aead.NonceSize():]
	plain, err := aead.Open(nil, nonce, body, nil)
	if err != nil {
		return nil, errors.New("encrypted value cannot be opened with this HERALD_SECRET_KEY")
	}
	return plain, nil
}
