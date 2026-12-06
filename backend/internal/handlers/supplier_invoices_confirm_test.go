package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog"

	"github.com/brygge-klubb/brygge/internal/accounting"
	"github.com/brygge-klubb/brygge/internal/testutil"
	"github.com/brygge-klubb/brygge/internal/testutil/fin"
)

// A confirmed match books through the Tildel path and the invoice PDF
// becomes the bilag's voucher, stored in the bilag's own folder so the
// journal attachment route serves it. A bank row named twice in one
// confirm is refused the second time.
func TestSupplierInvoiceConfirmAttachesPDF(t *testing.T) {
	testutil.SkipIfNoDB(t)
	pool := testutil.SetupTestDB(t)
	svc := accounting.NewService(pool, nil, zerolog.Nop())
	club := fin.NewClub(t, pool, fin.WithKontoplan(svc.SeedKontoplan))
	store := newMemStore()
	h := &SupplierInvoiceHandler{db: pool, s3: store, log: zerolog.Nop()}
	r := chi.NewRouter()
	h.MountRoutes(r)
	ctx := context.Background()

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, uploadRequest(t, club.ID, uploadFile{"inv.pdf", "application/pdf", syntheticPDF(t, "Invoice 4711")}))
	var up struct {
		Results []uploadResult `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &up); err != nil || len(up.Results) != 1 || up.Results[0].Invoice == nil {
		t.Fatalf("upload: %s", rec.Body.String())
	}
	invID := up.Results[0].Invoice.ID
	var supplierID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO suppliers (club_id, name, account_code) VALUES ($1, 'Eksempel Forsyning AS', '6300') RETURNING id`,
		club.ID).Scan(&supplierID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE supplier_invoices SET supplier_id = $2, invoice_number = '4711', invoice_date = '2026-04-01',
		        due_date = '2026-04-15', amount = 812.50 WHERE id = $1`, invID, supplierID); err != nil {
		t.Fatal(err)
	}
	row := club.NewBankRow(t, club.NewBankImport(t), fin.BankRowOpts{Date: time.Date(2026, 4, 15, 0, 0, 0, 0, time.UTC), Cents: -81250})

	body := fmt.Sprintf(`{"items":[{"invoice_id":%q,"bank_row_id":%q},{"invoice_id":%q,"bank_row_id":%q}]}`, invID, row, invID, row)
	req := httptest.NewRequest(http.MethodPost, "/supplier-invoices/confirm", strings.NewReader(body))
	req = req.WithContext(withTestClaims(req.Context(), club.Treasurer.ID, club.ID, []string{"treasurer"}))
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	var res struct {
		Results []confirmOutcome `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || len(res.Results) != 2 {
		t.Fatalf("confirm: %d %s", rec.Code, rec.Body.String())
	}
	first, second := res.Results[0], res.Results[1]
	if first.Status != "booked" || first.Voucher != "attached" || first.Result == nil {
		t.Fatalf("first = %+v", first)
	}
	if second.Status != "refused" || second.Code != "bank_row_not_candidate" {
		t.Fatalf("a row named twice: %+v", second)
	}
	var key string
	if err := pool.QueryRow(ctx, `SELECT attachment_url FROM journal_entries WHERE id = $1`, first.Result.JournalEntryID).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(key, journalAttachmentPrefix(club.ID, first.Result.JournalEntryID)) || store.objects[key] == nil {
		t.Fatalf("voucher key %q not stored in the bilag's folder", key)
	}
}
