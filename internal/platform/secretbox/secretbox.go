// Package secretbox encrypts secrets stored in the database (repository
// access tokens) with AES-256-GCM under a server key from USIE_SECRET_KEY.
//
// Each ciphertext is bound to an associated-data string (for example the
// repository it belongs to), so a ciphertext copied to another row does not
// decrypt there.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

const prefix = "v1:"

// ErrNoKey is returned when no server key is configured.
var ErrNoKey = errors.New("secretbox: USIE_SECRET_KEY is not configured")

type Box struct {
	aead cipher.AEAD
	key  []byte
}

// New accepts a 32-byte key encoded in standard or URL-safe base64.
func New(encoded string) (*Box, error) {
	encoded = strings.TrimSpace(encoded)
	if encoded == "" {
		return nil, ErrNoKey
	}
	var key []byte
	var err error
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if key, err = enc.DecodeString(encoded); err == nil {
			break
		}
	}
	if err != nil || len(key) != 32 {
		return nil, fmt.Errorf("secretbox: the key must be 32 random bytes in base64 (for example: openssl rand -base64 32)")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead, key: key}, nil
}

// Seal encrypts plaintext bound to ad.
func (b *Box) Seal(plaintext, ad string) (string, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	out := b.aead.Seal(nonce, nonce, []byte(plaintext), []byte(ad))
	return prefix + base64.RawStdEncoding.EncodeToString(out), nil
}

// Open decrypts a value sealed with the same ad.
func (b *Box) Open(sealed, ad string) (string, error) {
	raw, ok := strings.CutPrefix(sealed, prefix)
	if !ok {
		return "", errors.New("secretbox: unknown format")
	}
	data, err := base64.RawStdEncoding.DecodeString(raw)
	if err != nil || len(data) < b.aead.NonceSize() {
		return "", errors.New("secretbox: malformed value")
	}
	plain, err := b.aead.Open(nil, data[:b.aead.NonceSize()], data[b.aead.NonceSize():], []byte(ad))
	if err != nil {
		return "", errors.New("secretbox: the value does not decrypt with this key")
	}
	return string(plain), nil
}

// MAC returns an HMAC-SHA256 of msg under a key derived from the server key
// for one purpose, so signatures for different purposes never collide.
func (b *Box) MAC(purpose, msg string) []byte {
	derive := hmac.New(sha256.New, b.key)
	derive.Write([]byte("usie/" + purpose))
	m := hmac.New(sha256.New, derive.Sum(nil))
	m.Write([]byte(msg))
	return m.Sum(nil)
}
