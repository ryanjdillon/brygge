package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/brygge-klubb/brygge/internal/auth"
	"github.com/brygge-klubb/brygge/internal/middleware"
	"github.com/brygge-klubb/brygge/internal/testutil/fin"
)

// memberHistoryRow is the part of a list row the member card reads.
type memberHistoryRow struct {
	ID            string  `json:"id"`
	InvoiceNumber int     `json:"invoice_number"`
	UserID        *string `json:"user_id"`
	IssueDate     string  `json:"issue_date"`
	Status        string  `json:"status"`
	Paid          bool    `json:"paid"`
	Imported      bool    `json:"imported"`
}

// listAs serves GET /invoices behind the read gate of the /financials
// group in routes.go, so the test covers the role gate the member card
// relies on.
func listAs(t *testing.T, f *creditFixture, claims *auth.Claims, query string) *httptest.ResponseRecorder {
	t.Helper()
	r := chi.NewRouter()
	r.With(middleware.RequireRoleOrBoardRead("treasurer", "board", "admin")).
		Get("/invoices", f.h.HandleListInvoices)
	req := httptest.NewRequest(http.MethodGet, "/invoices"+query, nil)
	req = req.WithContext(middleware.WithClaims(req.Context(), claims))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestListInvoicesByMember(t *testing.T) {
	f := newCreditFixture(t)
	day := func(month, d int) time.Time {
		return time.Date(f.club.Year, time.Month(month), d, 0, 0, 0, 0, time.UTC)
	}

	paid := f.club.NewInvoice(t, fin.InvoiceOpts{Member: &f.alice, Cents: 50000, Paid: true, IssueDate: day(1, 10)})
	imported := f.club.NewInvoice(t, fin.InvoiceOpts{Member: &f.alice, Cents: 20000, Imported: true, IssueDate: day(2, 1)})
	voided := f.club.NewInvoice(t, fin.InvoiceOpts{Member: &f.alice, Cents: 30000, Status: "voided", IssueDate: day(3, 5)})
	draft := f.club.NewInvoice(t, fin.InvoiceOpts{Member: &f.alice, Cents: 40000, Unsent: true, IssueDate: day(4, 20)})
	open := f.club.NewInvoice(t, fin.InvoiceOpts{Member: &f.alice, Cents: 10000, IssueDate: day(5, 2)})
	f.club.NewInvoice(t, fin.InvoiceOpts{Member: &f.bjorn, Cents: 10000, IssueDate: day(6, 1)})

	other := fin.NewClub(t, f.club.Pool)
	otherMember := other.NewMember(t, "member")
	other.NewInvoice(t, fin.InvoiceOpts{Member: &otherMember, Cents: 10000})

	t.Run("lists only the member's fakturas, newest first", func(t *testing.T) {
		rec := listAs(t, f, f.claims, "?status=all&user_id="+f.alice.ID)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
		}
		var body struct {
			Items  []memberHistoryRow `json:"items"`
			Status string             `json:"status"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		want := []string{open.ID, draft.ID, voided.ID, imported.ID, paid.ID}
		if len(body.Items) != len(want) {
			t.Fatalf("got %d rows, want %d: %+v", len(body.Items), len(want), body.Items)
		}
		for i, row := range body.Items {
			if row.ID != want[i] {
				t.Errorf("row %d = faktura %d, want id %s", i, row.InvoiceNumber, want[i])
			}
			if row.UserID == nil || *row.UserID != f.alice.ID {
				t.Errorf("row %d belongs to %v, want the member", i, row.UserID)
			}
			if row.Imported != (row.ID == imported.ID) {
				t.Errorf("row %d imported = %v", i, row.Imported)
			}
			if row.Paid != (row.ID == paid.ID) {
				t.Errorf("row %d paid = %v", i, row.Paid)
			}
		}
		if body.Items[2].Status != "voided" {
			t.Errorf("voided faktura status = %q", body.Items[2].Status)
		}
	})

	t.Run("is club-scoped", func(t *testing.T) {
		rec := listAs(t, f, f.claims, "?status=all&user_id="+otherMember.ID)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
		}
		var body struct {
			Items []memberHistoryRow `json:"items"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Items) != 0 {
			t.Errorf("another club's member got %d rows, want 0", len(body.Items))
		}
	})

	t.Run("rejects a malformed user_id", func(t *testing.T) {
		if rec := listAs(t, f, f.claims, "?status=all&user_id=not-a-uuid"); rec.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("is role-gated", func(t *testing.T) {
		member := &auth.Claims{UserID: f.bjorn.ID, ClubID: f.club.ID, Roles: []string{"member"}}
		if rec := listAs(t, f, member, "?status=all&user_id="+f.alice.ID); rec.Code != http.StatusForbidden {
			t.Errorf("plain member: status = %d, want 403", rec.Code)
		}
		board := &auth.Claims{UserID: f.bjorn.ID, ClubID: f.club.ID, Roles: []string{"secretary"}}
		if rec := listAs(t, f, board, "?status=all&user_id="+f.alice.ID); rec.Code != http.StatusOK {
			t.Errorf("board reader: status = %d, want 200", rec.Code)
		}
	})
}
