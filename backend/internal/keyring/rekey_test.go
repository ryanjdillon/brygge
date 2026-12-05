package keyring

import (
	"bytes"
	"context"
	"testing"

	"github.com/brygge-klubb/brygge/internal/testutil"
)

func TestRekeyIntegration(t *testing.T) {
	db := testutil.SetupTestDB(t)
	ctx := context.Background()
	clubID := testutil.SeedClub(t, db)

	old := mustNew(t, keyA, "")
	rotated := mustNew(t, keyB, keyA)
	after := mustNew(t, keyB, "")

	underOld, _ := old.TOTPSecrets().Encrypt([]byte("old"))
	underNew, _ := after.TOTPSecrets().Encrypt([]byte("new"))
	garbage := []byte("v2:not a ciphertext at all, no key opens it")
	totpValues := map[string][]byte{
		"legacy":  mustHex(t, legacyTOTP),
		"old":     underOld,
		"new":     underNew,
		"garbage": garbage,
	}
	want := map[string]string{"old": "old", "new": "new"}
	users := map[string]string{}
	for name, v := range totpValues {
		id, _ := testutil.SeedUser(t, db, clubID, nil)
		users[name] = id
		if _, err := db.Exec(ctx, `UPDATE users SET totp_secret_encrypted = $1, totp_enabled = true WHERE id = $2`, v, id); err != nil {
			t.Fatal(err)
		}
	}
	mailUser, _ := testutil.SeedUser(t, db, clubID, nil)
	mailOld, _ := old.MailCredentials().Encrypt([]byte("mail-pw"))
	if _, err := db.Exec(ctx, `INSERT INTO user_mail_credentials (user_id, jmap_user, jmap_password_encrypted) VALUES ($1, 'butest', $2)`, mailUser, mailOld); err != nil {
		t.Fatal(err)
	}

	results, err := Rekey(ctx, db, rotated)
	if err != nil {
		t.Fatalf("Rekey: %v", err)
	}
	got := map[string]RekeyResult{}
	for _, r := range results {
		got[r.Table] = r
	}
	// SeedUser leaves other users without TOTP, so only ours are checked.
	// A pre-BRY-698 value is not accepted, so it fails like garbage.
	if r := got["users"]; r.Checked != 4 || r.Rewritten != 1 || r.Failed != 2 {
		t.Errorf("users: %+v, want checked 4, rewritten 1, failed 2", r)
	}
	if r := got["user_mail_credentials"]; r.Checked != 1 || r.Rewritten != 1 || r.Failed != 0 {
		t.Errorf("user_mail_credentials: %+v, want checked 1, rewritten 1", r)
	}

	// Every readable value now opens with the new key alone.
	for name, id := range users {
		var v []byte
		if err := db.QueryRow(ctx, `SELECT totp_secret_encrypted FROM users WHERE id = $1`, id).Scan(&v); err != nil {
			t.Fatal(err)
		}
		if name == "garbage" || name == "legacy" {
			if !bytes.Equal(v, totpValues[name]) {
				t.Errorf("%s: an unreadable value was changed", name)
			}
			continue
		}
		plain, current, err := after.TOTPSecrets().Decrypt(v)
		if err != nil || !current || string(plain) != want[name] {
			t.Errorf("%s: Decrypt = %q, current=%v, err=%v", name, plain, current, err)
		}
	}
	var mv []byte
	if err := db.QueryRow(ctx, `SELECT jmap_password_encrypted FROM user_mail_credentials WHERE user_id = $1`, mailUser).Scan(&mv); err != nil {
		t.Fatal(err)
	}
	if plain, current, err := after.MailCredentials().Decrypt(mv); err != nil || !current || string(plain) != "mail-pw" {
		t.Errorf("mail: Decrypt = %q, current=%v, err=%v", plain, current, err)
	}

	// A second pass has nothing to do.
	results, err = Rekey(ctx, db, rotated)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		if r.Rewritten != 0 {
			t.Errorf("second pass rewrote %d values in %s", r.Rewritten, r.Table)
		}
	}
}
