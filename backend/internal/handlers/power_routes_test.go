package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog"

	"github.com/brygge-klubb/brygge/internal/middleware"
)

// powerAdminRouter composes the gates the way cmd/api does: session auth,
// the /admin group's RequireAdminTOTP, then the power mounts.
func powerAdminRouter() *chi.Mux {
	h := &PowerHandler{log: zerolog.Nop()}
	r := chi.NewRouter()
	r.Route("/admin", func(r chi.Router) {
		r.Use(testAuthMiddleware)
		r.Use(testSessionState)
		r.Use(middleware.RequireAdminTOTP(nil))
		r.Use(panicAsTeapot)
		h.MountAdminRoutes(r, middleware.RequireRoleOrBoardRead(PowerWriteRoles...), testPowerBillingGates())
	})
	return r
}

// testPowerBillingGates are the gates cmd/api gives the billing routes.
func testPowerBillingGates() *PowerBillingGates {
	return &PowerBillingGates{
		Read:  middleware.RequireAdminViewer(),
		Write: []func(http.Handler) http.Handler{middleware.RequireRole("treasurer", "admin"), middleware.RequireFreshTOTPDefault()},
	}
}

var moneyRoles = []string{"treasurer", "admin"}

type powerRouteCall struct {
	method, path string
	// writers may call it; empty means any admin viewer (a read).
	writers []string
	fresh   bool
}

var powerAdminCalls = []powerRouteCall{
	{http.MethodGet, "/admin/power/outlets", nil, false},
	{http.MethodPost, "/admin/power/outlets", PowerWriteRoles, false},
	{http.MethodPatch, "/admin/power/outlets/o-1", PowerWriteRoles, false},
	{http.MethodGet, "/admin/power/outlets/o-1/assignments", nil, false},
	{http.MethodPost, "/admin/power/outlets/o-1/assign", PowerWriteRoles, false},
	{http.MethodPost, "/admin/power/outlets/o-1/release", PowerWriteRoles, false},
	{http.MethodGet, "/admin/power/usage", nil, false},
	{http.MethodPost, "/admin/power/usage", PowerWriteRoles, false},
	{http.MethodPatch, "/admin/power/usage/u-1", PowerWriteRoles, false},
	{http.MethodDelete, "/admin/power/usage/u-1", PowerWriteRoles, false},
	{http.MethodGet, "/admin/power/settings", nil, false},
	{http.MethodPut, "/admin/power/settings", moneyRoles, true},
	{http.MethodGet, "/admin/power/rounds", nil, false},
	{http.MethodPost, "/admin/power/rounds", moneyRoles, true},
	{http.MethodGet, "/admin/power/rounds/r-1", PowerAmountRoles, false},
	{http.MethodPatch, "/admin/power/rounds/r-1", moneyRoles, true},
	{http.MethodDelete, "/admin/power/rounds/r-1", moneyRoles, true},
	{http.MethodGet, "/admin/power/rounds/r-1/bank-rows", nil, false},
	{http.MethodPut, "/admin/power/rounds/r-1/bank-rows", moneyRoles, true},
	{http.MethodGet, "/admin/power/rounds/r-1/supplier-invoices", nil, false},
	{http.MethodPut, "/admin/power/rounds/r-1/supplier-invoices", moneyRoles, true},
	{http.MethodGet, "/admin/power/rounds/r-1/preview", PowerAmountRoles, false},
	// The reading amounts are for the roles that bill only (BRY-760).
	{http.MethodGet, "/admin/power/usage/amounts", PowerAmountRoles, false},
	{http.MethodPost, "/admin/power/rounds/r-1/issue", moneyRoles, true},
}

func servePower(r http.Handler, c powerRouteCall, roles []string, session string) *httptest.ResponseRecorder {
	return serveWaitingList(r, routeCall{method: c.method, path: c.path}, roles, session)
}

func checkPowerRouteGates(t *testing.T, r *chi.Mux, calls []powerRouteCall) {
	t.Helper()
	// Every mounted power route is in calls, so a new route cannot be added
	// without choosing its gate here.
	walked := 0
	if err := chi.Walk(r, func(_, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if strings.HasPrefix(route, "/admin/power") {
			walked++
		}
		return nil
	}); err != nil {
		t.Fatalf("walk: %v", err)
	}
	if walked != len(calls) {
		t.Fatalf("mounted %d power routes, test covers %d", walked, len(calls))
	}

	reached := func(code int) bool { return code != http.StatusUnauthorized && code != http.StatusForbidden }
	for _, c := range calls {
		name := c.method + " " + c.path
		if rec := servePower(r, c, nil, sessFresh); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s without auth: %d, want 401", name, rec.Code)
		}
		if rec := servePower(r, c, []string{"harbor_master"}, sessLapsed); rec.Code != http.StatusForbidden {
			t.Errorf("%s with lapsed step-up: %d, want 403", name, rec.Code)
		}
		if rec := servePower(r, c, []string{"member"}, sessFresh); rec.Code != http.StatusForbidden {
			t.Errorf("%s as member: %d, want 403", name, rec.Code)
		}
		if c.writers == nil {
			// Any admin viewer reads inside the step-up window.
			for _, role := range []string{"board", "secretary", "harbor_master", "treasurer"} {
				if rec := servePower(r, c, []string{role}, sessStepUp); !reached(rec.Code) {
					t.Errorf("%s as %s: %d %s, want handler reached", name, role, rec.Code, rec.Body.String())
				}
			}
			continue
		}
		for _, role := range []string{"board", "secretary", "chair", "harbor_master", "treasurer", "admin"} {
			allowed := false
			for _, w := range c.writers {
				allowed = allowed || w == role
			}
			rec := servePower(r, c, []string{role}, sessFresh)
			if allowed != reached(rec.Code) {
				t.Errorf("%s as %s: %d %s, want reached=%v", name, role, rec.Code, rec.Body.String(), allowed)
			}
			if allowed && c.fresh {
				rec := servePower(r, c, []string{role}, sessStepUp)
				if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"totp_fresh_required"`) {
					t.Errorf("%s as %s, stale fresh TOTP: %d %s, want totp_fresh_required", name, role, rec.Code, rec.Body.String())
				}
			}
			if allowed && !c.fresh {
				if rec := servePower(r, c, []string{role}, sessStepUp); !reached(rec.Code) {
					t.Errorf("%s as %s with step-up only: %d, want handler reached", name, role, rec.Code)
				}
			}
		}
	}
}

// Outlets and usage: every admin viewer reads, the harbor master and admin
// write, inside the admin step-up and with no fresh TOTP (BRY-721). Billing:
// every admin viewer reads, treasurer and admin write with a fresh TOTP, the
// accounting moneyGate (BRY-722). The reads that show what a member pays
// (a round, its preview, the reading amounts) are for treasurer and admin
// only, with no fresh TOTP (BRY-760).
func TestPowerAdminRouteGates(t *testing.T) {
	checkPowerRouteGates(t, powerAdminRouter(), powerAdminCalls)
}

// Without the accounting feature the billing routes are not mounted.
func TestPowerBillingNeedsAccounting(t *testing.T) {
	h := &PowerHandler{log: zerolog.Nop()}
	r := chi.NewRouter()
	h.MountAdminRoutes(r, middleware.RequireRoleOrBoardRead(PowerWriteRoles...), nil)
	if err := chi.Walk(r, func(_, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if strings.Contains(route, "/rounds") || strings.Contains(route, "/settings") {
			t.Errorf("billing route %s mounted without accounting", route)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
