package keyring

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

// Synthetic master keys; never real ones.
var (
	keyA = strings.Repeat("ab", 32)
	keyB = strings.Repeat("cd", 32)
)

// legacyTOTP is "JBSWY3DPEHPK3PXP" sealed by the pre-BRY-698
// auth.Encrypt with the raw bytes of keyA. Recorded from that code.
const legacyTOTP = "47d5018f39df269a3f5f1d5be4f88a8fbe733bef7c58ac0b70003caeb6675c079b6bc2946b81aa9db4951bb2"

// joinKeyA is the join email key the pre-BRY-698 join.go derived from
// keyA. Recorded from that code; it must never change.
const joinKeyA = "06ffcf060f54d90c25742cd9e49b771e99a68c44895b67af902144d0131aaaec"

func mustNew(t *testing.T, current, previous string) *Keyring {
	t.Helper()
	k, err := New(current, previous)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return k
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// sealLegacy seals like the pre-BRY-698 code (raw key, no prefix, no
// additional data), with a chosen nonce.
func sealLegacy(t *testing.T, rawKey, nonce, plaintext []byte) []byte {
	t.Helper()
	block, err := aes.NewCipher(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	return gcm.Seal(append([]byte(nil), nonce...), nonce, plaintext, nil)
}

func TestNew(t *testing.T) {
	tests := []struct {
		name              string
		current, previous string
		wantNil, wantErr  bool
	}{
		{name: "unset", wantNil: true},
		{name: "current only", current: keyA},
		{name: "current and previous", current: keyB, previous: keyA},
		{name: "previous equals current", current: keyA, previous: keyA},
		{name: "previous without current", previous: keyA, wantErr: true},
		{name: "current not hex", current: strings.Repeat("zz", 32), wantErr: true},
		{name: "current too short", current: strings.Repeat("ab", 16), wantErr: true},
		{name: "previous too short", current: keyA, previous: "abcd", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			k, err := New(tc.current, tc.previous)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if tc.wantErr {
				return
			}
			if (k == nil) != tc.wantNil {
				t.Fatalf("keyring nil = %v, want %v", k == nil, tc.wantNil)
			}
		})
	}
}

func TestErrorDoesNotLeakKey(t *testing.T) {
	bad := keyA[:60] + "zzzz"
	_, err := New(bad, "")
	if err == nil || strings.Contains(err.Error(), bad) {
		t.Fatalf("err = %v; want an error that does not quote the key", err)
	}
}

func TestNilKeyring(t *testing.T) {
	var k *Keyring
	if k.TOTPSecrets() != nil || k.MailCredentials() != nil || k.UnsubscribeTokens() != nil || k.JoinEmailKey() != nil {
		t.Fatal("a nil keyring must hand out nil handles")
	}
	if _, err := k.TOTPSecrets().Encrypt([]byte("x")); !errors.Is(err, ErrNoKey) {
		t.Fatalf("Encrypt err = %v, want ErrNoKey", err)
	}
	if _, _, err := k.TOTPSecrets().Decrypt([]byte("x")); !errors.Is(err, ErrNoKey) {
		t.Fatalf("Decrypt err = %v, want ErrNoKey", err)
	}
	if k.UnsubscribeTokens().Sign([]byte("x")) != nil || k.UnsubscribeTokens().Verify([]byte("x"), []byte("x")) {
		t.Fatal("a nil MAC must not sign or verify")
	}
}

func TestLegacyCiphertextDecrypts(t *testing.T) {
	legacy := mustHex(t, legacyTOTP)
	for name, k := range map[string]*Keyring{
		"same key":            mustNew(t, keyA, ""),
		"key is now previous": mustNew(t, keyB, keyA),
	} {
		t.Run(name, func(t *testing.T) {
			for purpose, c := range map[string]*Cipher{"totp": k.TOTPSecrets(), "mail": k.MailCredentials()} {
				plain, current, err := c.Decrypt(legacy)
				if err != nil {
					t.Fatalf("%s: Decrypt: %v", purpose, err)
				}
				if string(plain) != "JBSWY3DPEHPK3PXP" {
					t.Errorf("%s: plaintext = %q", purpose, plain)
				}
				if current {
					t.Errorf("%s: a legacy value must report current=false so it is rewritten", purpose)
				}
			}
		})
	}
	if _, _, err := mustNew(t, keyB, "").TOTPSecrets().Decrypt(legacy); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("an unrelated key opened the legacy value: err = %v", err)
	}
}

// A legacy value whose random nonce starts with the version prefix must
// still open through the legacy fallback.
func TestLegacyValueWithPrefixBytes(t *testing.T) {
	raw := mustHex(t, keyA)
	nonce := append([]byte("v2:"), bytes.Repeat([]byte{7}, 9)...)
	value := sealLegacy(t, raw, nonce, []byte("secret"))
	if !bytes.HasPrefix(value, versionPrefix) {
		t.Fatal("test setup: value does not start with the prefix")
	}
	plain, current, err := mustNew(t, keyA, "").TOTPSecrets().Decrypt(value)
	if err != nil || string(plain) != "secret" || current {
		t.Fatalf("Decrypt = %q, %v, %v", plain, current, err)
	}
}

func TestEncryptIsVersionedAndRoundTrips(t *testing.T) {
	c := mustNew(t, keyA, "").TOTPSecrets()
	value, err := c.Encrypt([]byte("JBSWY3DPEHPK3PXP"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(value, []byte("v2:")) {
		t.Fatalf("value %x has no version prefix", value[:8])
	}
	plain, current, err := c.Decrypt(value)
	if err != nil || string(plain) != "JBSWY3DPEHPK3PXP" || !current {
		t.Fatalf("Decrypt = %q, %v, %v", plain, current, err)
	}
	again, _ := c.Encrypt([]byte("JBSWY3DPEHPK3PXP"))
	if bytes.Equal(value, again) {
		t.Fatal("two encryptions are equal; the nonce is not random")
	}
	// The raw master key must not open a new value.
	raw := mustHex(t, keyA)
	block, _ := aes.NewCipher(raw)
	gcm, _ := cipher.NewGCM(block)
	if _, err := open(gcm, value[len(versionPrefix):], versionPrefix); err == nil {
		t.Fatal("the raw master key opens a new value")
	}
}

func TestTamperedCiphertextFails(t *testing.T) {
	c := mustNew(t, keyA, "").TOTPSecrets()
	value, _ := c.Encrypt([]byte("secret"))
	tests := map[string][]byte{
		"flipped byte":   append(append([]byte(nil), value[:len(value)-1]...), value[len(value)-1]^1),
		"prefix removed": value[len(versionPrefix):],
		"truncated":      value[:len(versionPrefix)+4],
		"empty":          nil,
	}
	for name, v := range tests {
		t.Run(name, func(t *testing.T) {
			if _, _, err := c.Decrypt(v); !errors.Is(err, ErrDecrypt) {
				t.Fatalf("err = %v, want ErrDecrypt", err)
			}
		})
	}
}

func TestSubkeysDifferPerPurpose(t *testing.T) {
	master := mustHex(t, keyA)
	seen := map[string]string{hex.EncodeToString(master): "master"}
	for _, info := range []string{infoTOTPSecret, infoMailCredential, infoUnsubscribeToken} {
		sub, err := derive(master, info)
		if err != nil {
			t.Fatal(err)
		}
		h := hex.EncodeToString(sub)
		if other, ok := seen[h]; ok {
			t.Fatalf("%s has the same key as %s", info, other)
		}
		seen[h] = info
	}

	k := mustNew(t, keyA, "")
	value, _ := k.TOTPSecrets().Encrypt([]byte("secret"))
	if _, _, err := k.MailCredentials().Decrypt(value); err == nil {
		t.Fatal("the mail cipher opens a TOTP value")
	}
}

func TestRotation(t *testing.T) {
	old := mustNew(t, keyA, "")
	rotated := mustNew(t, keyB, keyA)
	after := mustNew(t, keyB, "")

	value, _ := old.MailCredentials().Encrypt([]byte("pw"))
	plain, current, err := rotated.MailCredentials().Decrypt(value)
	if err != nil || string(plain) != "pw" || current {
		t.Fatalf("previous-key value: Decrypt = %q, %v, %v", plain, current, err)
	}
	if _, _, err := after.MailCredentials().Decrypt(value); err == nil {
		t.Fatal("the value opens after the previous key is dropped; rotation proves nothing")
	}

	rewritten, err := rotated.MailCredentials().Encrypt(plain)
	if err != nil {
		t.Fatal(err)
	}
	if _, current, err := after.MailCredentials().Decrypt(rewritten); err != nil || !current {
		t.Fatalf("rewritten value under the new key: current=%v err=%v", current, err)
	}

	msg := []byte("payload")
	oldTag := old.UnsubscribeTokens().Sign(msg)
	if !rotated.UnsubscribeTokens().Verify(msg, oldTag) {
		t.Fatal("a tag under the previous key does not verify during rotation")
	}
	if after.UnsubscribeTokens().Verify(msg, oldTag) {
		t.Fatal("a tag under a dropped key still verifies")
	}
	if !hmac.Equal(rotated.UnsubscribeTokens().Sign(msg), after.UnsubscribeTokens().Sign(msg)) {
		t.Fatal("Sign does not use the current key")
	}
}

func TestMACAcceptsLegacyRawKeyTags(t *testing.T) {
	msg := []byte("payload")
	h := hmac.New(sha256.New, mustHex(t, keyA))
	h.Write(msg)
	legacy := h.Sum(nil)

	for name, k := range map[string]*Keyring{
		"same key":            mustNew(t, keyA, ""),
		"key is now previous": mustNew(t, keyB, keyA),
	} {
		if !k.UnsubscribeTokens().Verify(msg, legacy) {
			t.Errorf("%s: a legacy raw-key tag does not verify", name)
		}
	}
	m := mustNew(t, keyA, "").UnsubscribeTokens()
	if hmac.Equal(m.Sign(msg), legacy) {
		t.Fatal("new tags are still made with the raw master key")
	}
	if m.Verify([]byte("other"), legacy) || m.Verify(msg, legacy[:31]) || m.Verify(msg, nil) {
		t.Fatal("a wrong message or tag verifies")
	}
}

func TestJoinEmailKeyUnchanged(t *testing.T) {
	if got := hex.EncodeToString(mustNew(t, keyA, "").JoinEmailKey()); got != joinKeyA {
		t.Fatalf("join email key = %s, want %s", got, joinKeyA)
	}
	if got := hex.EncodeToString(mustNew(t, keyA, keyB).JoinEmailKey()); got != joinKeyA {
		t.Fatalf("the join email key depends on the previous key: %s", got)
	}
}

// The start-up rekey runs only during a rotation, so a deploy without
// TOTP_ENCRYPTION_KEY_PREVIOUS writes nothing a pre-BRY-698 build cannot read.
func TestRekeyOnStartOnlyDuringRotation(t *testing.T) {
	tests := []struct {
		name string
		k    *Keyring
		want bool
	}{
		{name: "no key", k: nil, want: false},
		{name: "current only", k: mustNew(t, keyA, ""), want: false},
		{name: "previous equals current", k: mustNew(t, keyA, keyA), want: false},
		{name: "rotation", k: mustNew(t, keyB, keyA), want: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.k.RekeyOnStart(); got != tc.want {
				t.Fatalf("RekeyOnStart = %v, want %v", got, tc.want)
			}
		})
	}
}
