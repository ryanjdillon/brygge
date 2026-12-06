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

// The voucher copy is stored after the booking commits; a copy that cannot
// be linked (a voucher appeared meanwhile) is deleted again.
func TestSupplierInvoiceConfirmDeletesAnUnlinkedVoucherCopy(t *testing.T) {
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
	r.ServeHTTP(rec, uploadRequest(t, club.ID, uploadFile{"inv.pdf", "application/pdf", syntheticPDF(t, "Invoice 4712")}))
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
		`UPDATE supplier_invoices SET supplier_id = $2, invoice_number = '4712', invoice_date = '2026-04-01',
		        due_date = '2026-04-15', amount = 99.50 WHERE id = $1`, invID, supplierID); err != nil {
		t.Fatal(err)
	}
	row := club.NewBankRow(t, club.NewBankImport(t), fin.BankRowOpts{Date: time.Date(2026, 4, 15, 0, 0, 0, 0, time.UTC), Cents: -9950})
	uploadsBefore := len(store.uploads)
	// Another voucher lands on the bilag while the copy uploads.
	store.onUpload = func() {
		if _, err := pool.Exec(ctx,
			`UPDATE journal_entries SET attachment_url = 'clubs/x/receipts/y/other.pdf'
			  WHERE id = (SELECT journal_entry_id FROM bank_import_rows WHERE id = $1)`, row); err != nil {
			t.Error(err)
		}
	}
	body := fmt.Sprintf(`{"items":[{"invoice_id":%q,"bank_row_id":%q}]}`, invID, row)
	req := httptest.NewRequest(http.MethodPost, "/supplier-invoices/confirm", strings.NewReader(body))
	req = req.WithContext(withTestClaims(req.Context(), club.Treasurer.ID, club.ID, []string{"treasurer"}))
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	var res struct {
		Results []confirmOutcome `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || len(res.Results) != 1 {
		t.Fatalf("confirm: %d %s", rec.Code, rec.Body.String())
	}
	if res.Results[0].Status != "booked" || res.Results[0].Voucher != "kept" {
		t.Fatalf("result = %+v", res.Results[0])
	}
	if len(store.uploads) != uploadsBefore+1 || len(store.deletes) != 1 || store.deletes[0] != store.uploads[uploadsBefore] {
		t.Fatalf("uploads %v, deletes %v: the unlinked copy must be deleted", store.uploads, store.deletes)
	}
}
