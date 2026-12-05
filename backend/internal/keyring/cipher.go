package keyring

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
)

// versionPrefix marks a value sealed with a derived subkey. Values without
// it were sealed with the raw master key (nonce || ciphertext). A legacy
// value can start with these bytes by chance, so Decrypt falls back to the
// legacy keys when a prefixed value does not open.
var versionPrefix = []byte("v2:")

// ErrNoKey is returned when no master key is configured.
var ErrNoKey = errors.New("keyring: no encryption key configured")

// ErrDecrypt is returned when no known key opens a value.
var ErrDecrypt = errors.New("keyring: no key opens the value")

// Cipher is AES-256-GCM for one purpose. Encrypt always uses the current
// derived key. Decrypt also accepts the previous master key and the
// pre-BRY-698 raw-key format.
type Cipher struct {
	// derived holds the subkey of each master key, current first.
	derived []cipher.AEAD
	// legacy holds each raw master key, current first.
	legacy []cipher.AEAD
}

func newCipher(masters [][]byte, info string) (*Cipher, error) {
	c := &Cipher{}
	for _, m := range masters {
		sub, err := derive(m, info)
		if err != nil {
			return nil, err
		}
		d, err := newGCM(sub)
		if err != nil {
			return nil, err
		}
		l, err := newGCM(m)
		if err != nil {
			return nil, err
		}
		c.derived = append(c.derived, d)
		c.legacy = append(c.legacy, l)
	}
	return c, nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("creating cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("creating GCM: %w", err)
	}
	return gcm, nil
}

// Encrypt seals plaintext under the current derived key. The output is
// versionPrefix || nonce || ciphertext; the prefix is also the additional
// data, so it cannot be stripped to force the legacy path.
func (c *Cipher) Encrypt(plaintext []byte) ([]byte, error) {
	if c == nil {
		return nil, ErrNoKey
	}
	gcm := c.derived[0]
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("generating nonce: %w", err)
	}
	out := make([]byte, 0, len(versionPrefix)+len(nonce)+len(plaintext)+gcm.Overhead())
	out = append(out, versionPrefix...)
	out = append(out, nonce...)
	return gcm.Seal(out, nonce, plaintext, versionPrefix), nil
}

// Decrypt opens a value written by Encrypt, by Encrypt under the previous
// master key, or by the pre-BRY-698 code. current is true only when the
// value is already under the current derived key; when it is false the
// caller should write the value again with Encrypt.
func (c *Cipher) Decrypt(value []byte) (plaintext []byte, current bool, err error) {
	if c == nil {
		return nil, false, ErrNoKey
	}
	if rest, ok := bytes.CutPrefix(value, versionPrefix); ok {
		for i, gcm := range c.derived {
			if p, err := open(gcm, rest, versionPrefix); err == nil {
				return p, i == 0, nil
			}
		}
	}
	for _, gcm := range c.legacy {
		if p, err := open(gcm, value, nil); err == nil {
			return p, false, nil
		}
	}
	return nil, false, ErrDecrypt
}

func open(gcm cipher.AEAD, value, aad []byte) ([]byte, error) {
	n := gcm.NonceSize()
	if len(value) < n+gcm.Overhead() {
		return nil, errors.New("ciphertext too short")
	}
	return gcm.Open(nil, value[:n], value[n:], aad)
}
