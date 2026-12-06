package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"github.com/brygge-klubb/brygge/internal/auth"
	"github.com/brygge-klubb/brygge/internal/config"
	"github.com/brygge-klubb/brygge/internal/finance"
	"github.com/brygge-klubb/brygge/internal/middleware"
	"github.com/brygge-klubb/brygge/internal/testutil"
)

// The faktura accent colour (BRY-741): a "#rrggbb" hex colour stored
// lower-case, "" back to Brygge teal, anything else refused.
func TestFakturaAccentColorSetting(t *testing.T) {
	testutil.SkipIfNoDB(t)
	pool := testutil.SetupTestDB(t)
	ctx := context.Background()
	clubID := testutil.SeedClub(t, pool)
	h := &ClubSettingsHandler{db: pool, config: &config.Config{}, log: zerolog.Nop()}

	withClaims := func(r *http.Request) *http.Request {
		return r.WithContext(middleware.WithClaims(r.Context(),
			&auth.Claims{UserID: "00000000-0000-0000-0000-000000000001", ClubID: clubID, Roles: []string{"treasurer"}}))
	}
	update := func(body string) int {
		t.Helper()
		rec := httptest.NewRecorder()
		h.HandleUpdateFinancialSettings(rec, withClaims(httptest.NewRequest(http.MethodPatch, "/x", strings.NewReader(body))))
		return rec.Code
	}
	get := func() string {
		t.Helper()
		rec := httptest.NewRecorder()
		h.HandleGetFinancialSettings(rec, withClaims(httptest.NewRequest(http.MethodGet, "/x", nil)))
		var got struct {
			Accent string `json:"faktura_accent_color"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode %q: %v", rec.Body.String(), err)
		}
		return got.Accent
	}
	stored := func() *string {
		t.Helper()
		var c *string
		if err := pool.QueryRow(ctx, `SELECT faktura_accent_color FROM clubs WHERE id = $1`, clubID).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}

	if got := get(); got != finance.DefaultAccentColor {
		t.Errorf("default accent = %q, want %q", got, finance.DefaultAccentColor)
	}
	if code := update(`{"faktura_accent_color":" #1E40AF "}`); code != http.StatusOK {
		t.Fatalf("set: %d", code)
	}
	if c := stored(); c == nil || *c != "#1e40af" {
		t.Errorf("stored = %v, want #1e40af", c)
	}
	if got := get(); got != "#1e40af" {
		t.Errorf("GET = %q", got)
	}
	if code := update(`{"public_description":"Velkommen"}`); code != http.StatusOK || get() != "#1e40af" {
		t.Errorf("an update without the field changed the colour")
	}
	for _, bad := range []string{`"blue"`, `"#12345"`, `"#1234567"`, `"1e40af"`, `"#zzzzzz"`} {
		if code := update(`{"faktura_accent_color":` + bad + `}`); code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", bad, code)
		}
	}
	if c := stored(); c == nil || *c != "#1e40af" {
		t.Errorf("a refused value changed the stored colour to %v", c)
	}
	if code := update(`{"faktura_accent_color":""}`); code != http.StatusOK {
		t.Fatalf("clear: %d", code)
	}
	if c := stored(); c != nil {
		t.Errorf("after clear stored = %q, want NULL", *c)
	}
	if got := get(); got != finance.DefaultAccentColor {
		t.Errorf("after clear GET = %q", got)
	}
}
