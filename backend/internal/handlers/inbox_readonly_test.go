package handlers

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog"

	bcast "github.com/brygge-klubb/brygge/internal/broadcast"
	"github.com/brygge-klubb/brygge/internal/mail"
)

const dmarcAddr = "dmarc-reports@example.invalid"

// newReadOnlyHandler is an InboxHandler with the dmarc-reports@ entry
// that nix/host.nix adds to the spec (BRY-713). No db, no JMAP: every
// path under test must stop before it reaches either.
func newReadOnlyHandler() *InboxHandler {
	return &InboxHandler{
		passwords: mail.PrincipalPasswords{dmarcAddr: "secret"},
		spec: []mail.MailboxSpec{{
			Address:     dmarcAddr,
			Role:        "admin",
			DisplayName: "DMARC reports",
			Type:        "shared",
			ReadOnly:    true,
		}},
		log:         zerolog.Nop(),
		sharedIDs:   map[string]string{},
		sendTargets: map[string]sendTarget{},
	}
}

func readOnlyRequest(method, path string, roles []string) *http.Request {
	ctx := withTestClaims(context.Background(), "u1", "c1", roles)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("address", "dmarc-reports%40example.invalid")
	rctx.URLParams.Add("thread_id", "t1")
	ctx = context.WithValue(ctx, chi.RouteCtxKey, rctx)
	return httptest.NewRequest(method, path, bytes.NewReader([]byte(`{"to":[{"email":"a@example.invalid"}],"subject":"x"}`))).WithContext(ctx)
}

// An admin can read dmarc-reports@ but not send as it, archive in it or
// upload an attachment to it.
func TestReadOnlyMailboxRefusesWrites(t *testing.T) {
	h := newReadOnlyHandler()
	cases := map[string]http.HandlerFunc{
		"send":    h.HandleSend,
		"archive": h.HandleArchiveThread,
		"upload":  h.HandleBlobUpload,
	}
	for name, fn := range cases {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			fn(rec, readOnlyRequest(http.MethodPost, "/inbox/x/"+name, []string{"admin"}))
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s: status = %d, want 403; body %s", name, rec.Code, rec.Body.String())
			}
		})
	}
}

// The mailbox is for the admin role only: a board member who is not an
// admin gets 403 on a read route too.
func TestReadOnlyMailboxAdminOnly(t *testing.T) {
	h := newReadOnlyHandler()
	rec := httptest.NewRecorder()
	if _, ok := h.authorize(rec, readOnlyRequest(http.MethodGet, "/inbox/x/threads", []string{"board", "chair"})); ok {
		t.Fatal("a board member without admin was authorized for dmarc-reports@")
	}
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}

	rec = httptest.NewRecorder()
	spec, ok := h.authorize(rec, readOnlyRequest(http.MethodGet, "/inbox/x/threads", []string{"admin"}))
	if !ok || spec.Address != dmarcAddr {
		t.Fatalf("admin not authorized for reading: status %d", rec.Code)
	}
}

// The bulk delivery worker reaches sendAsPrincipal without the handler,
// so the guard is there too.
func TestSendAsPrincipalRefusesReadOnly(t *testing.T) {
	h := newReadOnlyHandler()
	_, _, err := h.sendAsPrincipal(context.Background(), h.spec[0], mail.SendEmailRequest{})
	if !errors.Is(err, errReadOnlyMailbox) {
		t.Fatalf("err = %v, want errReadOnlyMailbox", err)
	}
	if err := h.SendBroadcast(context.Background(), dmarcAddr, bcast.OutgoingMessage{To: "a@example.invalid"}); !errors.Is(err, errReadOnlyMailbox) {
		t.Fatalf("SendBroadcast err = %v, want errReadOnlyMailbox", err)
	}
}
