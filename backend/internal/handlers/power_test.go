package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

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
		h.MountAdminRoutes(r, middleware.RequireRoleOrBoardRead(PowerWriteRoles...))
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
