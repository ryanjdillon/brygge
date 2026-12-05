package keyring

import (
	"crypto/hmac"
	"crypto/sha256"
)

// MAC is HMAC-SHA256 for one purpose. Sign always uses the current derived
// key. Verify also accepts tags made with the previous master key and with
// the raw master key (the pre-BRY-698 format), so signed links already
// sent keep working. The raw-key form is the only pre-BRY-698 format still
// accepted anywhere.
type MAC struct {
	sign   []byte
	verify [][]byte
}

func newMAC(masters [][]byte, info string) (*MAC, error) {
	m := &MAC{}
	for _, master := range masters {
		sub, err := derive(master, info)
		if err != nil {
			return nil, err
		}
		if m.sign == nil {
			m.sign = sub
		}
		// The raw master key verifies unsubscribe links sent before
		// BRY-698. Remove after 2027-03-05, BRY-709.
		m.verify = append(m.verify, sub, master)
	}
	return m, nil
}

// Sign returns the tag of msg, or nil when no key is configured.
func (m *MAC) Sign(msg []byte) []byte {
	if m == nil {
		return nil
	}
	return tag(m.sign, msg)
}

// Verify reports whether tag is a valid tag of msg under any accepted key.
// Each comparison is constant-time.
func (m *MAC) Verify(msg, got []byte) bool {
	if m == nil || len(got) == 0 {
		return false
	}
	ok := false
	for _, key := range m.verify {
		if hmac.Equal(got, tag(key, msg)) {
			ok = true
		}
	}
	return ok
}

func tag(key, msg []byte) []byte {
	h := hmac.New(sha256.New, key)
	h.Write(msg)
	return h.Sum(nil)
}
