package keyring

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
)

// versionPrefix marks a value sealed with a derived subkey. Values sealed
// with the raw master key before BRY-698 had no prefix; migration 000146
// cleared them, and Decrypt does not accept them.
var versionPrefix = []byte("v2:")

// ErrNoKey is returned when no master key is configured.
var ErrNoKey = errors.New("keyring: no encryption key configured")

// ErrDecrypt is returned when no known key opens a value.
var ErrDecrypt = errors.New("keyring: no key opens the value")

// Cipher is AES-256-GCM for one purpose. Encrypt always uses the current
// derived key. Decrypt also accepts the previous master key's subkey
// during a rotation.
type Cipher struct {
	// derived holds the subkey of each master key, current first.
	derived []cipher.AEAD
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
		c.derived = append(c.derived, d)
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
// data, so a value cannot be passed off as another version.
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

// Decrypt opens a value written by Encrypt under the current or the
// previous master key. current is true only when the value is under the
// current key; when it is false the caller should write the value again
// with Encrypt.
func (c *Cipher) Decrypt(value []byte) (plaintext []byte, current bool, err error) {
	if c == nil {
		return nil, false, ErrNoKey
	}
	rest, ok := bytes.CutPrefix(value, versionPrefix)
	if !ok {
		return nil, false, ErrDecrypt
	}
	for i, gcm := range c.derived {
		if p, err := open(gcm, rest, versionPrefix); err == nil {
			return p, i == 0, nil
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
