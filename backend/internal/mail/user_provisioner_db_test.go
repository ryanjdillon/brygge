package mail

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/rs/zerolog"
	"golang.org/x/crypto/bcrypt"

	"github.com/brygge-klubb/brygge/internal/keyring"
	"github.com/brygge-klubb/brygge/internal/testutil"
)

// A board member whose credential row is gone (migration 000146 cleared the
// pre-BRY-698 ones) but whose Stalwart principal exists is provisioned from
// the user id alone. The existing principal gets its secret replaced with
// one "set": never an add and remove of a temporary secret, which once
// dropped a real password (BRY-687).
func TestEnsureUserPrincipalByIDReclaimsExistingPrincipal(t *testing.T) {
	db := testutil.SetupTestDB(t)
	ctx := context.Background()
	clubID := testutil.SeedClub(t, db)
	userID, _ := testutil.SeedUser(t, db, clubID, []string{"treasurer"})
	slug := principalSlug(userID)

	f := &fakeAdmin{principal: map[string]any{
		"id":          7,
		"name":        slug,
		"description": userPrincipalDescription,
		"urls":        userPrincipalURLs(userID),
	}}
	srv := f.server(t)
	defer srv.Close()

	keys, err := keyring.New(strings.Repeat("42", 32), "")
	if err != nil {
		t.Fatal(err)
	}
	p := NewUserProvisioner(db, NewAdminClient(srv.URL, "admin", "pw", "", zerolog.Nop()),
		nil, keys.MailCredentials(), "example.invalid", zerolog.Nop())

	got, err := p.EnsureUserPrincipalByID(ctx, userID)
	if err != nil {
		t.Fatalf("EnsureUserPrincipalByID: %v", err)
	}
	if got != slug {
		t.Errorf("slug = %q, want %q", got, slug)
	}
	if len(f.posts) != 0 {
		t.Errorf("an existing principal was created again: %v", f.posts)
	}
	if len(f.patches) != 1 || len(f.patches[0]) != 1 {
		t.Fatalf("want one PATCH with one op, got %v", f.patches)
	}
	op := f.patches[0][0]
	if op["action"] != "set" || op["field"] != "secrets" {
		t.Fatalf("secret op = %v, want a set of secrets", op)
	}
	hashes, _ := op["value"].([]any)
	if len(hashes) != 1 {
		t.Fatalf("secrets = %v, want exactly one", op["value"])
	}

	var stored []byte
	if err := db.QueryRow(ctx,
		`SELECT jmap_password_encrypted FROM user_mail_credentials WHERE user_id = $1`, userID,
	).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(stored, []byte("v2:")) {
		t.Error("the stored credential is not under a keyring subkey")
	}
	user, pass, ok, err := p.Credentials(ctx, userID)
	if err != nil || !ok || user != slug {
		t.Fatalf("Credentials = %q, ok=%v, err=%v", user, ok, err)
	}
	if bcrypt.CompareHashAndPassword([]byte(hashes[0].(string)), []byte(pass)) != nil {
		t.Error("the stored password is not the one Stalwart got")
	}

	// A second call is the fast path: nothing more goes to Stalwart.
	if _, err := p.EnsureUserPrincipalByID(ctx, userID); err != nil {
		t.Fatal(err)
	}
	if len(f.patches) != 1 {
		t.Errorf("a provisioned user was provisioned again: %d patches", len(f.patches))
	}
}

// Concurrent provisions of one user set one Stalwart password, and the
// stored credential is that password.
func TestEnsureUserPrincipalConcurrentSetsOnePassword(t *testing.T) {
	db := testutil.SetupTestDB(t)
	ctx := context.Background()
	clubID := testutil.SeedClub(t, db)
	userID, _ := testutil.SeedUser(t, db, clubID, []string{"treasurer"})
	slug := principalSlug(userID)

	f := &fakeAdmin{principal: map[string]any{
		"id":          7,
		"name":        slug,
		"description": userPrincipalDescription,
		"urls":        userPrincipalURLs(userID),
	}}
	srv := f.server(t)
	defer srv.Close()

	keys, err := keyring.New(strings.Repeat("42", 32), "")
	if err != nil {
		t.Fatal(err)
	}
	p := NewUserProvisioner(db, NewAdminClient(srv.URL, "admin", "pw", "", zerolog.Nop()),
		nil, keys.MailCredentials(), "example.invalid", zerolog.Nop())

	const callers = 5
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := p.EnsureUserPrincipalByID(ctx, userID); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("EnsureUserPrincipalByID: %v", err)
	}

	f.mu.Lock()
	patches := f.patches
	f.mu.Unlock()
	if len(patches) != 1 {
		t.Fatalf("%d secret PATCHes for one user, want 1", len(patches))
	}
	hashes, _ := patches[0][0]["value"].([]any)
	_, pass, ok, err := p.Credentials(ctx, userID)
	if err != nil || !ok || len(hashes) != 1 {
		t.Fatalf("Credentials ok=%v err=%v hashes=%v", ok, err, hashes)
	}
	if bcrypt.CompareHashAndPassword([]byte(hashes[0].(string)), []byte(pass)) != nil {
		t.Error("the stored password is not the one Stalwart has")
	}
}
