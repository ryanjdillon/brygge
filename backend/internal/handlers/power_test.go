package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog"

	"github.com/brygge-klubb/brygge/internal/audit"
	"github.com/brygge-klubb/brygge/internal/middleware"
	"github.com/brygge-klubb/brygge/internal/testutil"
	"github.com/brygge-klubb/brygge/internal/testutil/fin"
)

type powerFixture struct {
	club   *fin.Club
	router *chi.Mux
	actor  fin.Member
}

func newPowerFixture(t *testing.T) *powerFixture {
	t.Helper()
	testutil.SkipIfNoDB(t)
	pool := testutil.SetupTestDB(t)
	club := fin.NewClub(t, pool)
	h := NewPowerHandler(pool, audit.NewService(pool, zerolog.Nop()), zerolog.Nop())
	r := chi.NewRouter()
	r.Route("/admin", func(r chi.Router) {
		r.Use(testAuthMiddleware)
		h.MountAdminRoutes(r, middleware.RequireRoleOrBoardRead(PowerWriteRoles...), &PowerBillingGates{
			Read: middleware.RequireAdminViewer(), Write: []func(http.Handler) http.Handler{middleware.RequireRole("treasurer", "admin")},
		})
	})
	return &powerFixture{club: club, router: r, actor: club.NewMember(t, "harbor_master")}
}

func (f *powerFixture) do(t *testing.T, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", authHeader(generateTestToken(f.actor.ID, f.club.ID, []string{"harbor_master"})))
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	return rec
}

func decodePowerJSON[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %s: %v", rec.Body.String(), err)
	}
	return v
}

func powerErrorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	return decodePowerJSON[struct {
		Code string `json:"code"`
	}](t, rec).Code
}

func (f *powerFixture) auditCount(t *testing.T, action string) int {
	t.Helper()
	var n int
	if err := f.club.Pool.QueryRow(context.Background(),
		`SELECT count(*) FROM audit_log WHERE club_id = $1 AND action = $2`, f.club.ID, action).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// The quick entry makes and assigns a placeholder outlet for a member with
// none, and each write leaves its audit row; renaming the outlet to its real
// ID clears the placeholder flag.
func TestPowerQuickEntryHTTP(t *testing.T) {
	f := newPowerFixture(t)
	m := f.club.NewMember(t, "member")

	rec := f.do(t, http.MethodPost, "/admin/power/usage", map[string]any{
		"user_id": m.ID, "reading_date": "2025-10-14", "kwh": 312.6,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create usage: %d %s", rec.Code, rec.Body.String())
	}
	created := decodePowerJSON[struct {
		Usage struct {
			ID, OutletID, UserID string
			KWh                  float64 `json:"kwh"`
		} `json:"usage"`
		NewOutlet *struct {
			ID            string `json:"id"`
			Label         string `json:"label"`
			IsPlaceholder bool   `json:"is_placeholder"`
		} `json:"new_outlet"`
	}](t, rec)
	if created.NewOutlet == nil || created.NewOutlet.Label != "U-001" || !created.NewOutlet.IsPlaceholder {
		t.Fatalf("new outlet = %+v", created.NewOutlet)
	}
	for _, a := range []string{audit.ActionPowerUsageCreated, audit.ActionPowerOutletCreated, audit.ActionPowerOutletAssigned} {
		if n := f.auditCount(t, a); n != 1 {
			t.Errorf("%s rows = %d, want 1", a, n)
		}
	}

	rec = f.do(t, http.MethodPatch, "/admin/power/outlets/"+created.NewOutlet.ID, map[string]any{"label": "B-07"})
	if rec.Code != http.StatusOK {
		t.Fatalf("rename: %d %s", rec.Code, rec.Body.String())
	}
	rec = f.do(t, http.MethodGet, "/admin/power/outlets", nil)
	list := decodePowerJSON[struct {
		Outlets []struct {
			Label         string  `json:"label"`
			IsPlaceholder bool    `json:"is_placeholder"`
			UnbilledKWh   float64 `json:"unbilled_kwh"`
			Assignment    *struct {
				UserID string `json:"user_id"`
			} `json:"assignment"`
		} `json:"outlets"`
	}](t, rec)
	if len(list.Outlets) != 1 || list.Outlets[0].Label != "B-07" || list.Outlets[0].IsPlaceholder ||
		list.Outlets[0].UnbilledKWh != 312.6 || list.Outlets[0].Assignment == nil ||
		list.Outlets[0].Assignment.UserID != m.ID {
		t.Fatalf("outlets = %+v", list.Outlets)
	}

	// A refusal answers its code.
	rec = f.do(t, http.MethodPost, "/admin/power/usage", map[string]any{
		"user_id": m.ID, "reading_date": "2025-10-14", "kwh": 5,
	})
	if rec.Code != http.StatusConflict || powerErrorCode(t, rec) != "duplicate_reading" {
		t.Fatalf("duplicate: %d %s", rec.Code, rec.Body.String())
	}

	rec = f.do(t, http.MethodDelete, "/admin/power/usage/"+created.Usage.ID, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
	}
	if n := f.auditCount(t, audit.ActionPowerUsageDeleted); n != 1 {
		t.Errorf("deleted rows = %d", n)
	}
}

func (f *powerFixture) doAs(t *testing.T, roles []string, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", authHeader(generateTestToken(f.club.Treasurer.ID, f.club.ID, roles)))
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	return rec
}

// The treasurer's billing round through the API: settings, a round with a
// ticked bank row and the purchased kWh, the preview, and the issue, which
// answers 201 once and 200 already_issued after.
func TestPowerBillingRoundHTTP(t *testing.T) {
	f := newPowerFixture(t)
	m := f.club.NewMember(t, "member")
	treasurer := []string{"treasurer"}

	if rec := f.do(t, http.MethodPost, "/admin/power/usage", map[string]any{
		"user_id": m.ID, "reading_date": "2026-11-03", "kwh": 1000,
	}); rec.Code != http.StatusCreated {
		t.Fatalf("usage: %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.doAs(t, treasurer, http.MethodPut, "/admin/power/settings", map[string]any{
		"markup_percent": 20, "min_invoice_amount": 50, "supplier_match": "Kraftselskap",
	}); rec.Code != http.StatusOK {
		t.Fatalf("settings: %d %s", rec.Code, rec.Body.String())
	}
	imp := f.club.NewBankImport(t)
	row := f.club.NewBankRow(t, imp, fin.BankRowOpts{Date: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC), Cents: -150000, Counterpart: "Kraftselskapet AS"})

	rec := f.doAs(t, treasurer, http.MethodPost, "/admin/power/rounds", map[string]any{
		"period_start": "2025-10-14", "period_end": "2026-11-03",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("round: %d %s", rec.Code, rec.Body.String())
	}
	round := decodePowerJSON[struct {
		ID string `json:"id"`
	}](t, rec)
	base := "/admin/power/rounds/" + round.ID
	if rec := f.doAs(t, treasurer, http.MethodPut, base+"/bank-rows", map[string]any{"bank_row_ids": []string{row}}); rec.Code != http.StatusOK {
		t.Fatalf("bank rows: %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.doAs(t, treasurer, http.MethodPatch, base, map[string]any{"purchased_kwh": 3000}); rec.Code != http.StatusOK {
		t.Fatalf("purchased: %d %s", rec.Code, rec.Body.String())
	}
	// Only the roles that bill see what a member pays (BRY-760).
	if rec := f.doAs(t, []string{"board"}, http.MethodGet, base+"/preview", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("preview as board: %d, want 403", rec.Code)
	}
	rec = f.doAs(t, treasurer, http.MethodGet, base+"/preview", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", rec.Code, rec.Body.String())
	}
	p := decodePowerJSON[struct {
		UnitPrice    float64 `json:"unit_price"`
		InvoiceCount int     `json:"invoice_count"`
		TotalAmount  float64 `json:"total_amount"`
		Fingerprint  string  `json:"fingerprint"`
	}](t, rec)
	// 1500 kr / 3000 kWh = 0.5, + 20 % = 0.60; 1000 kWh = 600 kr.
	if p.UnitPrice != 0.6 || p.InvoiceCount != 1 || p.TotalAmount != 600 {
		t.Fatalf("preview = %+v", p)
	}
	issue := map[string]any{
		"due_date": time.Now().AddDate(0, 0, 14).Format("2006-01-02"), "expected_unit_price": p.UnitPrice,
		"expected_invoice_count": p.InvoiceCount, "expected_total": p.TotalAmount,
		"expected_fingerprint": p.Fingerprint,
	}
	if rec := f.doAs(t, treasurer, http.MethodPost, base+"/issue", issue); rec.Code != http.StatusCreated {
		t.Fatalf("issue: %d %s", rec.Code, rec.Body.String())
	}
	rec = f.doAs(t, treasurer, http.MethodPost, base+"/issue", issue)
	if rec.Code != http.StatusOK || !decodePowerJSON[struct {
		AlreadyIssued bool `json:"already_issued"`
	}](t, rec).AlreadyIssued {
		t.Fatalf("second issue: %d %s", rec.Code, rec.Body.String())
	}
	for action, want := range map[string]int{
		audit.ActionPowerSettingsUpdated: 1, audit.ActionPowerRoundCreated: 1, audit.ActionPowerRoundBankRowsSet: 1,
		audit.ActionPowerRoundUpdated: 1, audit.ActionPowerRoundIssued: 1,
	} {
		if n := f.auditCount(t, action); n != want {
			t.Errorf("%s rows = %d, want %d", action, n, want)
		}
	}
	// The billed reading is frozen.
	rec = f.do(t, http.MethodGet, "/admin/power/usage?billed=billed", nil)
	billed := decodePowerJSON[struct {
		Items []struct {
			ID            string `json:"id"`
			InvoiceNumber *int   `json:"invoice_number"`
		} `json:"items"`
	}](t, rec)
	if len(billed.Items) != 1 || billed.Items[0].InvoiceNumber == nil {
		t.Fatalf("billed = %+v", billed)
	}
	rec = f.do(t, http.MethodDelete, "/admin/power/usage/"+billed.Items[0].ID, nil)
	if rec.Code != http.StatusConflict || powerErrorCode(t, rec) != "usage_billed" {
		t.Fatalf("delete billed: %d %s", rec.Code, rec.Body.String())
	}
}
