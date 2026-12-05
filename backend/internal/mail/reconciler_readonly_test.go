package mail

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/rs/zerolog"

	"github.com/brygge-klubb/brygge/internal/testutil"
)

// A read-only mailbox (dmarc-reports@, BRY-713) grants mayReadItems and
// maySetSeen only, so a holder cannot add, move or delete messages.
func TestShareRightsForReadOnly(t *testing.T) {
	got := ShareRightsFor(MailboxSpec{ReadOnly: true})
	want := ShareRights{MayReadItems: true, MaySetSeen: true}
	if got != want {
		t.Fatalf("read-only rights = %+v, want %+v", got, want)
	}
}

// A board mailbox keeps the full reader/contributor rights.
func TestShareRightsForBoardMailbox(t *testing.T) {
	got := ShareRightsFor(MailboxSpec{})
	want := ShareRights{
		MayReadItems:   true,
		MaySetSeen:     true,
		MaySetKeywords: true,
		MayAddItems:    true,
		MayRemoveItems: true,
	}
	if got != want {
		t.Fatalf("board rights = %+v, want %+v", got, want)
	}
}

// The entry nix/host.nix appends to the spec parses as a managed,
// shared, read-only mailbox that cannot send.
func TestLoadSpecParsesReadOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mailboxes.json")
	body := `[{"address":"dmarc-reports@example.invalid","role":"admin","display_name":"DMARC reports",
	  "type":"shared","send_as":false,"bcc_members":false,"managed":true,"read_only":true}]`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	specs, err := LoadSpec(path)
	if err != nil {
		t.Fatalf("LoadSpec: %v", err)
	}
	if len(specs) != 1 {
		t.Fatalf("want 1 entry, got %d", len(specs))
	}
	s := specs[0]
	if !s.ReadOnly || s.SendAs || !s.managed() || s.Type != "shared" || s.Role != "admin" {
		t.Fatalf("entry parsed wrong: %+v", s)
	}
}

// computeDesired against a real database: only active users with the
// admin role and a provisioned principal get the read-only grant on
// dmarc-reports@. A treasurer, and an admin without a principal, do not.
func TestComputeDesiredReadOnlyAdminMailbox(t *testing.T) {
	db := testutil.SetupTestDB(t)
	ctx := context.Background()
	clubID := testutil.SeedClub(t, db)

	adminID, _ := testutil.SeedUser(t, db, clubID, []string{"admin"})
	treasurerID, _ := testutil.SeedUser(t, db, clubID, []string{"treasurer"})
	// An admin without a principal gets no grant.
	testutil.SeedUser(t, db, clubID, []string{"admin"})
	for _, u := range []struct{ id, slug string }{
		{adminID, "buadmin"},
		{treasurerID, "butreasurer"},
	} {
		if _, err := db.Exec(ctx,
			`INSERT INTO user_mail_credentials (user_id, jmap_user, jmap_password_encrypted) VALUES ($1, $2, $3)`,
			u.id, u.slug, []byte("x"),
		); err != nil {
			t.Fatalf("seed credential: %v", err)
		}
	}

	r := &Reconciler{db: db, log: zerolog.Nop()}
	idx := map[string]string{"buadmin": "ja", "butreasurer": "jt"}

	spec := MailboxSpec{Address: "dmarc-reports@example.invalid", Role: "admin", Type: "shared", ReadOnly: true}
	got, err := r.computeDesired(ctx, spec, idx)
	if err != nil {
		t.Fatalf("computeDesired: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("want one grant (the provisioned admin), got %+v", got)
	}
	if got["ja"] != (ShareRights{MayReadItems: true, MaySetSeen: true}) {
		t.Fatalf("admin grant = %+v, want mayReadItems and maySetSeen only", got["ja"])
	}

	// The same users on a board mailbox keep the full rights.
	board := MailboxSpec{Address: "kasserar@example.invalid", Role: "treasurer", Type: "shared"}
	got, err = r.computeDesired(ctx, board, idx)
	if err != nil {
		t.Fatalf("computeDesired board: %v", err)
	}
	if len(got) != 1 || got["jt"] != ShareRightsFor(board) {
		t.Fatalf("board grants = %+v, want the treasurer with full rights", got)
	}
}
