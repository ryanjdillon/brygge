package keyring

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/brygge-klubb/brygge/internal/testutil"
)

// Migration 000146 clears every value sealed with the raw master key, ends
// the sessions of the users whose TOTP it clears, leaves "v2:" values and
// other users' sessions alone, and a second run changes nothing.
func TestMigration000146ClearsRawKeyValues(t *testing.T) {
	db := testutil.SetupTestDB(t)
	ctx := context.Background()
	clubID := testutil.SeedClub(t, db)
	sqlBytes, err := os.ReadFile(filepath.Join(testutil.MigrationsDir(), "000146_clear_raw_key_secrets.up.sql"))
	if err != nil {
		t.Fatal(err)
	}

	k := mustNew(t, keyA, "")
	totpV2, _ := k.TOTPSecrets().Encrypt([]byte("new"))
	mailV2, _ := k.MailCredentials().Encrypt([]byte("pw"))
	legacy := mustHex(t, legacyTOTP)

	legacyUser, _ := testutil.SeedUser(t, db, clubID, []string{"admin"})
	v2User, _ := testutil.SeedUser(t, db, clubID, []string{"admin"})
	for id, v := range map[string][]byte{legacyUser: legacy, v2User: totpV2} {
		if _, err := db.Exec(ctx, `UPDATE users SET totp_secret_encrypted = $1, totp_enabled = true WHERE id = $2`, v, id); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `INSERT INTO totp_recovery_codes (user_id, code_hash) VALUES ($1, 'h1'), ($1, 'h2')`, id); err != nil {
			t.Fatal(err)
		}
	}
	noTOTPUser, _ := testutil.SeedUser(t, db, clubID, []string{"member"})
	for _, id := range []string{legacyUser, v2User, noTOTPUser} {
		if _, err := db.Exec(ctx,
			`INSERT INTO sessions (id, user_id, club_id, expires_at) VALUES ($1, $2, $3, now() + interval '1 hour')`,
			"session-"+id, id, clubID); err != nil {
			t.Fatal(err)
		}
	}
	for slug, row := range map[string]struct {
		id string
		v  []byte
	}{"bulegacy": {legacyUser, legacy}, "buv2": {v2User, mailV2}} {
		if _, err := db.Exec(ctx, `INSERT INTO user_mail_credentials (user_id, jmap_user, jmap_password_encrypted) VALUES ($1, $2, $3)`, row.id, slug, row.v); err != nil {
			t.Fatal(err)
		}
	}

	for run := 1; run <= 2; run++ {
		if _, err := db.Exec(ctx, string(sqlBytes)); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}

		var enabled bool
		var secret []byte
		var codes, creds, sessions int
		check := func(id string) {
			t.Helper()
			if err := db.QueryRow(ctx, `SELECT totp_enabled, totp_secret_encrypted FROM users WHERE id = $1`, id).Scan(&enabled, &secret); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRow(ctx, `SELECT count(*) FROM totp_recovery_codes WHERE user_id = $1`, id).Scan(&codes); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRow(ctx, `SELECT count(*) FROM user_mail_credentials WHERE user_id = $1`, id).Scan(&creds); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRow(ctx, `SELECT count(*) FROM sessions WHERE user_id = $1`, id).Scan(&sessions); err != nil {
				t.Fatal(err)
			}
		}

		check(legacyUser)
		if enabled || secret != nil || codes != 0 || creds != 0 || sessions != 0 {
			t.Errorf("run %d: raw-key user kept enabled=%v secret=%v codes=%d creds=%d sessions=%d",
				run, enabled, secret != nil, codes, creds, sessions)
		}
		check(v2User)
		if !enabled || secret == nil || codes != 2 || creds != 1 || sessions != 1 {
			t.Errorf("run %d: v2 user changed: enabled=%v secret=%v codes=%d creds=%d sessions=%d",
				run, enabled, secret != nil, codes, creds, sessions)
		}
		check(noTOTPUser)
		if sessions != 1 {
			t.Errorf("run %d: a user without TOTP lost the session", run)
		}
	}
}
