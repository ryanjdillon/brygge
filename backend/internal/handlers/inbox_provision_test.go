package handlers

import (
	"context"
	"errors"
	"testing"

	"github.com/rs/zerolog"

	"github.com/brygge-klubb/brygge/internal/mail"
)

// fakeCredentials stands in for mail.UserProvisioner: a user has a stored
// credential once ensure has run.
type fakeCredentials struct {
	stored    bool
	ensureErr error
	ensured   int
}

func (f *fakeCredentials) Credentials(context.Context, string) (string, string, bool, error) {
	if !f.stored {
		return "", "", false, nil
	}
	return "bu000000000001", "pw", true, nil
}

func (f *fakeCredentials) EnsureUserPrincipalByID(context.Context, string) (string, error) {
	f.ensured++
	if f.ensureErr != nil {
		return "", f.ensureErr
	}
	f.stored = true
	return "bu000000000001", nil
}

// A board member without a stored credential (a passkey login, or one that
// migration 000146 cleared) is provisioned when the inbox needs it, and the
// reconciler is told, so the shared mailboxes follow.
func TestUserJMAPProvisionsLazily(t *testing.T) {
	const uid = "00000000-0000-4000-8000-000000000001"
	tests := []struct {
		name        string
		creds       *fakeCredentials
		wantErr     error
		wantEnsured int
		wantHook    int
	}{
		{name: "already provisioned", creds: &fakeCredentials{stored: true}},
		{name: "missing", creds: &fakeCredentials{}, wantEnsured: 1, wantHook: 1},
		{name: "provisioning fails", creds: &fakeCredentials{ensureErr: errors.New("stalwart down")},
			wantErr: errUserNotProvisioned, wantEnsured: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			hooked := 0
			h := &InboxHandler{
				jmapFact:    mail.NewJMAPFactory("http://stalwart.invalid"),
				provisioner: tc.creds,
				log:         zerolog.Nop(),
			}
			h.SetProvisionedHook(func(got string) {
				if got != uid {
					t.Errorf("hook user = %q", got)
				}
				hooked++
			})
			client, err := h.userJMAP(context.Background(), uid)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr == nil && client == nil {
				t.Fatal("no client")
			}
			if tc.creds.ensured != tc.wantEnsured || hooked != tc.wantHook {
				t.Errorf("ensured %d, hook %d; want %d, %d", tc.creds.ensured, hooked, tc.wantEnsured, tc.wantHook)
			}
		})
	}

	// Without the per-user mail stack there is nothing to provision.
	if _, err := (&InboxHandler{}).userJMAP(context.Background(), uid); !errors.Is(err, errUserNotProvisioned) {
		t.Fatalf("no provisioner: err = %v", err)
	}
}
