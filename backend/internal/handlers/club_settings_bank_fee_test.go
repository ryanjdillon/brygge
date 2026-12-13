package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"github.com/brygge-klubb/brygge/internal/audit"
	"github.com/brygge-klubb/brygge/internal/auth"
	"github.com/brygge-klubb/brygge/internal/config"
	"github.com/brygge-klubb/brygge/internal/middleware"
	"github.com/brygge-klubb/brygge/internal/testutil"
	"github.com/brygge-klubb/brygge/internal/testutil/fin"
)

// checkBankFeeSettings refuses a pattern that does not compile, an empty or
// too long pattern, and a cap outside (0, 1000] kr; it trims the pattern.
func TestCheckBankFeeSettings(t *testing.T) {
	str := func(s string) *string { return &s }
	num := func(f float64) *float64 { return &f }
	cases := []struct {
		name    string
		req     updateFinancialSettingsRequest
		ok      bool
		pattern string
	}{
		{"none", updateFinancialSettingsRequest{}, true, ""},
		{"valid", updateFinancialSettingsRequest{BankFeePattern: str("  ^Transgebyr "), BankFeeMaxAmount: num(200)}, true, "^Transgebyr"},
		{"bad regex", updateFinancialSettingsRequest{BankFeePattern: str("^(Transgebyr")}, false, ""},
		{"blank", updateFinancialSettingsRequest{BankFeePattern: str("   ")}, false, ""},
		{"too long", updateFinancialSettingsRequest{BankFeePattern: str(strings.Repeat("a", 201))}, false, ""},
		{"zero cap", updateFinancialSettingsRequest{BankFeeMaxAmount: num(0)}, false, ""},
		{"negative cap", updateFinancialSettingsRequest{BankFeeMaxAmount: num(-5)}, false, ""},
		{"cap over limit", updateFinancialSettingsRequest{BankFeeMaxAmount: num(1000.01)}, false, ""},
		{"sub-øre cap", updateFinancialSettingsRequest{BankFeeMaxAmount: num(0.001)}, false, ""},
		{"cap at limit", updateFinancialSettingsRequest{BankFeeMaxAmount: num(1000)}, true, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := c.req
			if got := checkBankFeeSettings(rec, &req); got != c.ok {
				t.Fatalf("ok = %v, want %v (%d %s)", got, c.ok, rec.Code, rec.Body)
			}
			if !c.ok {
				if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), codeInvalidBankFeeSettings) {
					t.Errorf("response = %d %s, want 400 %s", rec.Code, rec.Body, codeInvalidBankFeeSettings)
				}
			}
			if c.pattern != "" && *req.BankFeePattern != c.pattern {
				t.Errorf("pattern = %q, want %q", *req.BankFeePattern, c.pattern)
			}
		})
	}
}

// The bank fee settings (BRY-764) are off with the defaults for a new club,
// are read by the GET, are written by a PATCH that names them, and the audit
// row carries their old and new values.
func TestIntegration_BankFeeSettings(t *testing.T) {
	testutil.SkipIfNoDB(t)
	pool := testutil.SetupTestDB(t)
	club := fin.NewClub(t, pool)
	h := &ClubSettingsHandler{db: pool, config: &config.Config{}, log: zerolog.Nop()}

	call := func(method, body string, handler http.HandlerFunc) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/x", strings.NewReader(body))
		req = req.WithContext(middleware.WithClaims(req.Context(),
			&auth.Claims{UserID: club.Treasurer.ID, ClubID: club.ID, Roles: []string{"treasurer"}}))
		rec := httptest.NewRecorder()
		handler(rec, req)
		return rec
	}
	get := func() clubFinancialSettings {
		t.Helper()
		rec := call(http.MethodGet, "", h.HandleGetFinancialSettings)
		if rec.Code != http.StatusOK {
			t.Fatalf("get: %d %s", rec.Code, rec.Body)
		}
		var s clubFinancialSettings
		if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return s
	}

	if s := get(); s.BankFeeAutoBook || s.BankFeePattern != "^Transgebyr" || s.BankFeeMaxAmount != 200 {
		t.Fatalf("new club bank fee settings = %v %q %v, want off, ^Transgebyr, 200",
			s.BankFeeAutoBook, s.BankFeePattern, s.BankFeeMaxAmount)
	}
	if rec := call(http.MethodPatch, `{"bank_fee_pattern":"(("}`, h.HandleUpdateFinancialSettings); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad pattern: %d %s, want 400", rec.Code, rec.Body)
	}
	body := `{"bank_fee_auto_book":true,"bank_fee_pattern":"(?i)^gebyr","bank_fee_max_amount":50}`
	if rec := call(http.MethodPatch, body, h.HandleUpdateFinancialSettings); rec.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body)
	}
	if s := get(); !s.BankFeeAutoBook || s.BankFeePattern != "(?i)^gebyr" || s.BankFeeMaxAmount != 50 {
		t.Errorf("stored = %v %q %v, want on, (?i)^gebyr, 50", s.BankFeeAutoBook, s.BankFeePattern, s.BankFeeMaxAmount)
	}

	var raw []byte
	if err := pool.QueryRow(context.Background(),
		`SELECT details FROM audit_log WHERE club_id = $1 AND action = $2 ORDER BY created_at DESC, id DESC LIMIT 1`,
		club.ID, audit.ActionFinancialSettingsUpdated).Scan(&raw); err != nil {
		t.Fatalf("audit row: %v", err)
	}
	var d map[string]any
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatalf("audit details: %v", err)
	}
	on, _ := d["bank_fee_auto_book"].(map[string]any)
	pat, _ := d["bank_fee_pattern"].(map[string]any)
	limit, _ := d["bank_fee_max_amount"].(map[string]any)
	if on["old"] != false || on["new"] != true || pat["old"] != "^Transgebyr" || pat["new"] != "(?i)^gebyr" ||
		limit["old"] != float64(200) || limit["new"] != float64(50) {
		t.Errorf("audit details = %v, want the old and new bank fee values", d)
	}
}
