package unsubscribe

import (
	"encoding/base64"
	"errors"
	"strings"
)

var ErrInvalidToken = errors.New("invalid or tampered unsubscribe token")

// Signer makes and checks the token tag. keyring.MAC implements it: it
// signs with the current subkey and also accepts tags made before BRY-698
// with the raw master key, so links already sent keep working.
type Signer interface {
	Sign(msg []byte) []byte
	Verify(msg, tag []byte) bool
}

// tagEncoding is strict so that one tag has exactly one text form.
var tagEncoding = base64.RawURLEncoding.Strict()

// GenerateToken creates a signed token encoding userID and category.
// The token is safe to include in URLs (base64url, no padding).
func GenerateToken(userID, category string, s Signer) string {
	payload := base64.RawURLEncoding.EncodeToString([]byte(userID + ":" + category))
	return payload + "." + tagEncoding.EncodeToString(s.Sign([]byte(payload)))
}

// VerifyToken parses and verifies a token, returning userID and category.
func VerifyToken(token string, s Signer) (userID, category string, err error) {
	if s == nil {
		return "", "", ErrInvalidToken
	}
	payload, mac, ok := strings.Cut(token, ".")
	if !ok {
		return "", "", ErrInvalidToken
	}
	tag, err := tagEncoding.DecodeString(mac)
	if err != nil || !s.Verify([]byte(payload), tag) {
		return "", "", ErrInvalidToken
	}

	decoded, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return "", "", ErrInvalidToken
	}

	idx := strings.Index(string(decoded), ":")
	if idx < 1 {
		return "", "", ErrInvalidToken
	}
	return string(decoded[:idx]), string(decoded[idx+1:]), nil
}
