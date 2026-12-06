package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/brygge-klubb/brygge/internal/auth"
	"github.com/brygge-klubb/brygge/internal/middleware"
)

// The faktura PDF is rendered after the faktura is committed (ensureInvoicePDF),
// its checkout order goes with a deleted draft, and an old link to an order a
// recollect detached leads to the faktura's current order. All data is
// synthetic.

// hasStoredPDF reports whether the faktura has a PDF in the database.
func (f *exemptionFixture) hasStoredPDF(t *testing.T, id string) bool {
	t.Helper()
	var has bool
	if err := f.club.Pool.QueryRow(context.Background(),
		`SELECT pdf_data IS NOT NULL FROM invoices WHERE id = $1`, id).Scan(&has); err != nil {
		t.Fatal(err)
	}
	return has
}

// previewPDF opens the faktura's PDF as the admin preview does and returns its
// text.
func (f *exemptionFixture) previewPDF(t *testing.T, id string) string {
	t.Helper()
	r := chi.NewRouter()
	r.Get("/invoices/{invoiceID}/pdf", f.h.HandleGetInvoicePDF)
	req := httptest.NewRequest(http.MethodGet, "/invoices/"+id+"/pdf", nil)
	req = req.WithContext(middleware.WithClaims(req.Context(), &auth.Claims{
		UserID: f.club.Treasurer.ID, ClubID: f.club.ID, Roles: []string{"treasurer"},
	}))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", rec.Code, rec.Body.String())
	}
	return pdfContentText(t, rec.Body.Bytes())
}

func (f *exemptionFixture) deleteInvoice(t *testing.T, id string) int {
	t.Helper()
	r := chi.NewRouter()
	r.Delete("/invoices/{invoiceID}", f.h.HandleDeleteInvoice)
	req := httptest.NewRequest(http.MethodDelete, "/invoices/"+id, nil)
	req = req.WithContext(middleware.WithClaims(req.Context(), &auth.Claims{
		UserID: f.club.Treasurer.ID, ClubID: f.club.ID, Roles: []string{"treasurer"},
	}))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec.Code
}

func (f *exemptionFixture) orderExists(t *testing.T, token string) bool {
	t.Helper()
	var n int
	if err := f.club.Pool.QueryRow(context.Background(), `SELECT count(*) FROM orders WHERE token = $1`, token).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

// Deleting a draft deletes the checkout order made for its QR code, for a
// faktura from the form and one from bulk; an order a payer started to pay
// stays.
func TestDeleteDraftDeletesItsCheckoutOrder(t *testing.T) {
	f := qrFixture(t)
	ctx := context.Background()

	single, _, _ := f.createFull(t, f.club.NewMember(t, "member").ID,
		invoiceLineInput{Description: "Medlemskontingent", Quantity: 1, UnitPrice: 450, PriceItemID: &f.dues})
	member := f.club.NewMember(t, "member")
	bulk := f.createdFor(t, f.bulk(t, bulkInvoiceRequest{UserIDs: []string{member.ID}, PriceItemIDs: []string{f.dues}}), member.ID)
	f.previewPDF(t, bulk)

	for name, id := range map[string]string{"single": single, "bulk": bulk} {
		token := f.orderToken(t, id)
		if token == "" {
			t.Fatalf("%s: no checkout order", name)
		}
		if code := f.deleteInvoice(t, id); code != http.StatusNoContent {
			t.Fatalf("%s: delete = %d", name, code)
		}
		if f.orderExists(t, token) {
			t.Errorf("%s: the checkout order outlived its draft", name)
		}
	}

	// An order with a payment attempt is history and stays.
	kept, _, _ := f.createFull(t, f.club.NewMember(t, "member").ID,
		invoiceLineInput{Description: "Medlemskontingent", Quantity: 1, UnitPrice: 450, PriceItemID: &f.dues})
	token := f.orderToken(t, kept)
	if _, err := f.club.Pool.Exec(ctx,
		`INSERT INTO payment_attempts (club_id, order_id, provider, amount)
		 SELECT club_id, id, 'vipps', total_amount FROM orders WHERE token = $1`, token); err != nil {
		t.Fatal(err)
	}
	if code := f.deleteInvoice(t, kept); code != http.StatusNoContent {
		t.Fatalf("delete = %d", code)
	}
	if !f.orderExists(t, token) {
		t.Error("an order with a payment attempt was deleted")
	}
}

// After a refund the treasurer collects again, the faktura's old order is
// detached and refunded. Its link (in the PDF's QR code and the email) leads
// to the order that pays the faktura now.
func TestDetachedOrderLinkLeadsToCurrentOrder(t *testing.T) {
	f := qrFixture(t)
	ctx := context.Background()
	inv, _, _ := f.createFull(t, f.club.NewMember(t, "member").ID,
		invoiceLineInput{Description: "Medlemskontingent", Quantity: 1, UnitPrice: 450, PriceItemID: &f.dues})
	if _, err := f.club.Pool.Exec(ctx, `UPDATE invoices SET sent_at = now() WHERE id = $1`, inv); err != nil {
		t.Fatal(err)
	}
	old := f.orderToken(t, inv)

	getCheckout := func(token string) checkoutResp {
		t.Helper()
		r := chi.NewRouter()
		r.Get("/checkout/{token}", f.h.HandleGetCheckout)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/checkout/"+token, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("checkout: %d %s", rec.Code, rec.Body.String())
		}
		var out checkoutResp
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := getCheckout(old).CurrentToken; got != "" {
		t.Fatalf("attached order has current_token %q", got)
	}

	// What recollectRefundTx leaves: the order refunded and detached, a
	// recollect document naming it.
	var refundRow string
	if err := f.club.Pool.QueryRow(ctx,
		`INSERT INTO stripe_balance_transactions (club_id, balance_transaction_id, reporting_category, amount_ore,
		                                          net_ore, currency, created_at, status)
		 VALUES ($1, 'txn_test_recollect', 'refund', -45000, -45000, 'nok', now(), 'booked')
		 RETURNING id`, f.club.ID).Scan(&refundRow); err != nil {
		t.Fatal(err)
	}
	if _, err := f.club.Pool.Exec(ctx,
		`WITH o AS (UPDATE orders SET status = 'refunded' WHERE token = $3 RETURNING id),
		      d AS (DELETE FROM order_sources WHERE invoice_id = $2 AND order_id = (SELECT id FROM o))
		 INSERT INTO refund_documents (club_id, refund_txn_id, invoice_id, amount_ore, kind, detached_order_id)
		 SELECT $1, $4, $2, 45000, 'recollect', id FROM o`, f.club.ID, inv, old, refundRow); err != nil {
		t.Fatal(err)
	}

	current := getCheckout(old).CurrentToken
	if current == "" || current == old {
		t.Fatalf("current_token = %q, want a new order's token", current)
	}
	if f.orderToken(t, inv) != current {
		t.Errorf("current_token %q is not the faktura's order %q", current, f.orderToken(t, inv))
	}
	if again := getCheckout(old).CurrentToken; again != current {
		t.Errorf("second visit current_token %q, want %q (reused)", again, current)
	}

	// The older one-tap link redirects there too.
	r := chi.NewRouter()
	r.Get("/betal/{token}", f.h.HandleOrderPayRedirect)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/betal/"+old, nil))
	if rec.Code != http.StatusFound || !strings.HasSuffix(rec.Header().Get("Location"), "/betal/"+current) {
		t.Errorf("redirect = %d %q", rec.Code, rec.Header().Get("Location"))
	}

	// Once the faktura is paid, the old link is a receipt again.
	if _, err := f.club.Pool.Exec(ctx, `UPDATE invoices SET online_paid_at = now(), online_paid_provider = 'vipps' WHERE id = $1`, inv); err != nil {
		t.Fatal(err)
	}
	if got := getCheckout(old).CurrentToken; got != "" {
		t.Errorf("paid faktura: current_token %q", got)
	}
}

// A voided faktura gets no QR code and no checkout order when its PDF is
// rendered again.
func TestVoidedFakturaGetsNoQRCode(t *testing.T) {
	f := qrFixture(t)
	ctx := context.Background()
	member := f.club.NewMember(t, "member")
	inv := f.createdFor(t, f.bulk(t, bulkInvoiceRequest{UserIDs: []string{member.ID}, PriceItemIDs: []string{f.dues}}), member.ID)
	if _, err := f.club.Pool.Exec(ctx, `UPDATE invoices SET status = 'voided' WHERE id = $1`, inv); err != nil {
		t.Fatal(err)
	}
	club, err := loadClubInvoiceFields(ctx, f.h.db, f.club.ID)
	if err != nil {
		t.Fatal(err)
	}
	st, err := f.h.loadStoredInvoicePDF(ctx, f.club.ID, inv, club)
	if err != nil {
		t.Fatal(err)
	}
	if st.inv.PayURL != "" || f.orderToken(t, inv) != "" {
		t.Errorf("voided faktura: PayURL %q, order %q", st.inv.PayURL, f.orderToken(t, inv))
	}
}

// The single form stores the PDF it renders after the commit, with the
// name, address and "Att:" the form gave.
func TestCreatedFakturaPDFMatchesForm(t *testing.T) {
	f := newExemptionFixture(t)
	member := f.club.NewMember(t, "member")
	rec := f.call(t, f.h.HandleCreateInvoice, http.MethodPost, "/invoices/full", createInvoiceFullRequest{
		UserID: member.ID, DueDate: "2026-06-30", FiscalPeriodID: &f.club.PeriodID,
		RecipientKind:       "organization",
		RecipientOrgName:    strPtr("Fjordbris Seilforening"),
		RecipientOrgAddress: strPtr("Kaiveien 2\n5004 Bergen"),
		Lines:               []invoiceLineInput{{Description: "Medlemskontingent", Quantity: 1, UnitPrice: 450, PriceItemID: &f.dues}},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	var out invoiceResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	text := f.storedPDF(t, out.ID)
	for _, want := range []string{"Fjordbris Seilforening", "Att: ", "Kaiveien 2", "5004 Bergen"} {
		if !strings.Contains(text, want) {
			t.Errorf("stored PDF lacks %q:\n%s", want, text)
		}
	}
}

func strPtr(s string) *string { return &s }
