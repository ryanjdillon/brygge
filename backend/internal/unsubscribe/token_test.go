package unsubscribe

import (
	"strings"
	"testing"

	"github.com/brygge-klubb/brygge/internal/keyring"
)

// Synthetic master keys; never real ones.
var (
	keyA = strings.Repeat("ab", 32)
	keyB = strings.Repeat("cd", 32)
)

// legacyToken was made by the pre-BRY-698 GenerateToken with the raw bytes
// of keyA as the HMAC key. Links like it are already in members' inboxes.
const legacyToken = "MDAwMDAwMDAtMDAwMC00MDAwLTgwMDAtMDAwMDAwMDAwMDAxOmJyb2FkY2FzdA.w0u5NZbHzqm87ArDGAIhYeIXbVfqU1MP6ylDiQcNa7U"

const testUserID = "00000000-0000-4000-8000-000000000001"

func mac(t *testing.T, current, previous string) *keyring.MAC {
	t.Helper()
	k, err := keyring.New(current, previous)
	if err != nil {
		t.Fatal(err)
	}
	return k.UnsubscribeTokens()
}

func TestRoundTrip(t *testing.T) {
	m := mac(t, keyA, "")
	tok := GenerateToken(testUserID, "broadcast", m)
	uid, cat, err := VerifyToken(tok, m)
	if err != nil || uid != testUserID || cat != "broadcast" {
		t.Fatalf("VerifyToken = %q, %q, %v", uid, cat, err)
	}
	if tok == legacyToken {
		t.Fatal("new tokens are still signed with the raw master key")
	}
}

func TestLegacyTokenVerifies(t *testing.T) {
	for name, m := range map[string]*keyring.MAC{
		"same key":            mac(t, keyA, ""),
		"key is now previous": mac(t, keyB, keyA),
	} {
		uid, cat, err := VerifyToken(legacyToken, m)
		if err != nil || uid != testUserID || cat != "broadcast" {
			t.Errorf("%s: VerifyToken = %q, %q, %v", name, uid, cat, err)
		}
	}
	if _, _, err := VerifyToken(legacyToken, mac(t, keyB, "")); err == nil {
		t.Fatal("a legacy token verifies under an unrelated key")
	}
}

func TestTamperedTokenFails(t *testing.T) {
	m := mac(t, keyA, "")
	tok := GenerateToken(testUserID, "broadcast", m)
	payload, tag, _ := strings.Cut(tok, ".")
	otherPayload, _, _ := strings.Cut(GenerateToken("00000000-0000-4000-8000-000000000002", "broadcast", m), ".")

	flip := func(s string) string {
		b := []byte(s)
		if b[0] == 'A' {
			b[0] = 'B'
		} else {
			b[0] = 'A'
		}
		return string(b)
	}

	tests := map[string]string{
		"payload swapped": otherPayload + "." + tag,
		"tag changed":     payload + "." + flip(tag),
		"tag missing":     payload,
		"tag empty":       payload + ".",
		"not base64":      payload + ".!!!",
		"empty":           "",
	}
	for name, bad := range tests {
		t.Run(name, func(t *testing.T) {
			if _, _, err := VerifyToken(bad, m); err == nil {
				t.Fatalf("token %q verified", bad)
			}
		})
	}
}

func TestNoSignerFails(t *testing.T) {
	if _, _, err := VerifyToken(legacyToken, nil); err == nil {
		t.Fatal("a nil signer verified a token")
	}
	var none *keyring.MAC
	if _, _, err := VerifyToken(legacyToken, none); err == nil {
		t.Fatal("a nil MAC verified a token")
	}
}
