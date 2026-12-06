package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog"

	"github.com/brygge-klubb/brygge/internal/supplierinvoice"
	"github.com/brygge-klubb/brygge/internal/testutil"
	"github.com/brygge-klubb/brygge/internal/testutil/fin"
)

// A PDF whose reading child was killed (a hostile file) is still stored,
// for manual entry, with the reason.
func TestSupplierInvoiceUploadKeepsParseError(t *testing.T) {
	testutil.SkipIfNoDB(t)
	pool := testutil.SetupTestDB(t)
	club := fin.NewClub(t, pool)
	h := &SupplierInvoiceHandler{db: pool, s3: newMemStore(), log: zerolog.Nop(),
		extract: func(context.Context, []byte) (string, string) { return "", supplierinvoice.ParseErrorTimeout },
	}
	r := chi.NewRouter()
	h.MountRoutes(r)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, uploadRequest(t, club.ID, uploadFile{"x.pdf", "application/pdf", syntheticPDF(t, "Invoice")}))
	var res struct {
		Results []uploadResult `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || rec.Code != http.StatusOK || len(res.Results) != 1 {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body.String())
	}
	inv := res.Results[0].Invoice
	if res.Results[0].Status != "created" || inv == nil || inv.ParseError != "timeout" || inv.Status != supplierinvoice.StatusIncomplete {
		t.Fatalf("result = %+v", res.Results[0])
	}
}
