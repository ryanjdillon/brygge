// Package keyring derives one key per purpose from the server master
// secret TOTP_ENCRYPTION_KEY (BRY-698).
//
// Callers get a typed handle per purpose (a Cipher for data at rest, a MAC
// for signed tokens) and never the master bytes, so one purpose cannot
// read or forge another purpose's data. Every handle also accepts what
// the code wrote before BRY-698 (AES-GCM and HMAC keyed with the raw
// master key) and what was written under TOTP_ENCRYPTION_KEY_PREVIOUS,
// so the key can be rotated without data loss. See
// docs/developer/security/crypto-inventory.md for the rotation runbook.
package keyring

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/brygge-klubb/brygge/internal/config"
)

// HKDF info labels. Changing a label changes the key, so a stored value
// under the old label stops decrypting: add a new label (v2) instead.
const (
	infoTOTPSecret       = "brygge/totp-secret/v1"
	infoMailCredential   = "brygge/mail-credential/v1"
	infoUnsubscribeToken = "brygge/unsubscribe-token/v1"
	// infoJoinEmailHMAC predates the keyring. Its key is derived from the
	// hex text of the master key, not the decoded bytes; keep it so, or
	// the join throttle and the audit email_hmac values change.
	infoJoinEmailHMAC = "brygge/join-email-hmac"
)

const masterKeyLen = 32

// Keyring holds the per-purpose keys. A nil *Keyring means no master key
// is configured; its accessors return nil handles, which refuse to encrypt
// and never verify.
type Keyring struct {
	totpSecrets     *Cipher
	mailCredentials *Cipher
	unsubscribe     *MAC
	joinEmailKey    []byte
	// rotating is true when a previous master key differs from the current.
	rotating bool
}

// FromConfig builds the keyring from TOTP_ENCRYPTION_KEY and the optional
// TOTP_ENCRYPTION_KEY_PREVIOUS. It returns (nil, nil) when no key is set.
func FromConfig(cfg *config.Config) (*Keyring, error) {
	if cfg == nil {
		return nil, nil
	}
	return New(cfg.TOTPEncryptionKey, cfg.TOTPEncryptionKeyPrevious)
}

// New builds the keyring from hex-encoded 32-byte master keys. previousHex
// may be empty. It returns (nil, nil) when currentHex is empty.
func New(currentHex, previousHex string) (*Keyring, error) {
	if currentHex == "" {
		if previousHex != "" {
			return nil, errors.New("TOTP_ENCRYPTION_KEY_PREVIOUS is set but TOTP_ENCRYPTION_KEY is not")
		}
		return nil, nil
	}
	current, err := decodeMaster("TOTP_ENCRYPTION_KEY", currentHex)
	if err != nil {
		return nil, err
	}
	masters := [][]byte{current}
	if previousHex != "" {
		previous, err := decodeMaster("TOTP_ENCRYPTION_KEY_PREVIOUS", previousHex)
		if err != nil {
			return nil, err
		}
		if !hmac.Equal(previous, current) {
			masters = append(masters, previous)
		}
	}

	totp, err := newCipher(masters, infoTOTPSecret)
	if err != nil {
		return nil, err
	}
	mail, err := newCipher(masters, infoMailCredential)
	if err != nil {
		return nil, err
	}
	unsub, err := newMAC(masters, infoUnsubscribeToken)
	if err != nil {
		return nil, err
	}
	join, err := hkdf.Key(sha256.New, []byte(currentHex), nil, infoJoinEmailHMAC, 32)
	if err != nil {
		return nil, fmt.Errorf("derive join email key: %w", err)
	}
	return &Keyring{
		totpSecrets:     totp,
		mailCredentials: mail,
		unsubscribe:     unsub,
		joinEmailKey:    join,
		rotating:        len(masters) > 1,
	}, nil
}

func decodeMaster(name, s string) ([]byte, error) {
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != masterKeyLen {
		return nil, fmt.Errorf("%s must be 64 hex characters (32 bytes)", name)
	}
	return b, nil
}

// derive returns the purpose subkey of one master key.
func derive(master []byte, info string) ([]byte, error) {
	k, err := hkdf.Key(sha256.New, master, nil, info, masterKeyLen)
	if err != nil {
		return nil, fmt.Errorf("derive %s: %w", info, err)
	}
	return k, nil
}

// RekeyOnStart reports whether the API runs Rekey at start. It does only
// during a rotation (TOTP_ENCRYPTION_KEY_PREVIOUS set). Outside a rotation
// a pre-BRY-698 value stays as it is and is read through the legacy path:
// a build from before BRY-698 cannot read "v2:" values, so rewriting them
// at every start would make a deploy-rs rollback past BRY-698 lock out
// every TOTP user and mailbox.
func (k *Keyring) RekeyOnStart() bool {
	return k != nil && k.rotating
}

// TOTPSecrets encrypts users.totp_secret_encrypted.
func (k *Keyring) TOTPSecrets() *Cipher {
	if k == nil {
		return nil
	}
	return k.totpSecrets
}

// MailCredentials encrypts user_mail_credentials.jmap_password_encrypted.
func (k *Keyring) MailCredentials() *Cipher {
	if k == nil {
		return nil
	}
	return k.mailCredentials
}

// UnsubscribeTokens signs the List-Unsubscribe tokens.
func (k *Keyring) UnsubscribeTokens() *MAC {
	if k == nil {
		return nil
	}
	return k.unsubscribe
}

// JoinEmailKey keys the HMAC that stands in for an address in the join
// throttle and audit log. It follows the current key only: a rotation
// restarts the throttle and changes the audit values.
func (k *Keyring) JoinEmailKey() []byte {
	if k == nil {
		return nil
	}
	return k.joinEmailKey
}
