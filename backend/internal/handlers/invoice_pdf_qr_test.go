package handlers

import (
	"context"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"github.com/brygge-klubb/brygge/internal/payments"
	"github.com/brygge-klubb/brygge/internal/vipps"
)

// The faktura PDF's Betal nå QR code (BRY-741) links to the same /betal/{token}
// page as the email, and shows only when the total is within the club's
// online_max_amount and a payment provider is configured.

func qrFixture(t *testing.T) *exemptionFixture {
	t.Helper()
	f := newExemptionFixture(t)
	f.h.config.FrontendURL = "https://eksempelbatlag.example"
	f.h.providers = payments.NewRegistry(vipps.NewPaymentProvider(vipps.New("", "", "", "", "", zerolog.Nop())))
	return f
}

func (f *exemptionFixture) setOnlineCap(t *testing.T, v any) {
	t.Helper()
	if _, err := f.club.Pool.Exec(context.Background(),
		`UPDATE clubs SET online_max_amount = $1 WHERE id = $2`, v, f.club.ID); err != nil {
		t.Fatal(err)
	}
}

func (f *exemptionFixture) storedPDF(t *testing.T, id string) string {
	t.Helper()
	var pdf []byte
	if err := f.club.Pool.QueryRow(context.Background(), `SELECT pdf_data FROM invoices WHERE id = $1`, id).Scan(&pdf); err != nil {
		t.Fatal(err)
	}
	return pdfContentText(t, pdf)
}

// orderToken is the checkout order token stored for the faktura ("" = none).
func (f *exemptionFixture) orderToken(t *testing.T, id string) string {
	t.Helper()
	var token string
	_ = f.club.Pool.QueryRow(context.Background(),
		`SELECT o.token FROM orders o JOIN order_sources os ON os.order_id = o.id WHERE os.invoice_id = $1`, id,
	).Scan(&token)
	return token
}

func TestNewFakturaPayToken(t *testing.T) {
	f := qrFixture(t)
	ctx := context.Background()
	member := f.club.NewMember(t, "member")
	uid := &member.ID

	for _, tc := range []struct {
		name  string
		cap   any
		total float64
		user  *string
		want  bool
	}{
		{"no cap", nil, 450, uid, true},
		{"at the cap", 450.0, 450, uid, true},
		{"over the cap", 449.99, 450, uid, false},
		{"zero total", nil, 0, uid, false},
		{"credit", nil, -450, uid, false},
		{"no member", nil, 450, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.setOnlineCap(t, tc.cap)
			if got := f.h.newFakturaPayToken(ctx, f.club.ID, tc.user, tc.total) != ""; got != tc.want {
				t.Errorf("token = %v, want %v", got, tc.want)
			}
		})
	}

	f.setOnlineCap(t, nil)
	f.h.providers = nil
	if tok := f.h.newFakturaPayToken(ctx, f.club.ID, uid, 450); tok != "" {
		t.Error("token with no payment provider configured")
	}
}

// A faktura made from the form or in bulk prints the QR code when its total
// is within the cap, and stores the checkout order the email then reuses.
func TestCreatedFakturaQRCodeWithinCap(t *testing.T) {
	f := qrFixture(t)
	ctx := context.Background()

	f.setOnlineCap(t, 450.0)
	member := f.club.NewMember(t, "member")
	inv, _, _ := f.createFull(t, member.ID,
		invoiceLineInput{Description: "Medlemskontingent", Quantity: 1, UnitPrice: 450, PriceItemID: &f.dues})
	if !strings.Contains(f.storedPDF(t, inv), "Betal nå") {
		t.Error("faktura within the cap lacks the QR code")
	}
	token := f.orderToken(t, inv)
	if token == "" {
		t.Fatal("no checkout order stored with the faktura")
	}
	if got := f.h.ensureFakturaOrderToken(ctx, f.club.ID, inv, true); got != token {
		t.Errorf("email token %q, PDF token %q: not the same page", got, token)
	}

	f.setOnlineCap(t, 449.99)
	other := f.club.NewMember(t, "member")
	inv, _, _ = f.createFull(t, other.ID,
		invoiceLineInput{Description: "Medlemskontingent", Quantity: 1, UnitPrice: 450, PriceItemID: &f.dues})
	if strings.Contains(f.storedPDF(t, inv), "Betal nå") {
		t.Error("faktura over the cap shows the QR code")
	}
	if f.orderToken(t, inv) != "" {
		t.Error("faktura over the cap has a checkout order")
	}

	// Bulk: the same rule.
	f.setOnlineCap(t, 450.0)
	third := f.club.NewMember(t, "member")
	resp := f.bulk(t, bulkInvoiceRequest{UserIDs: []string{third.ID}, PriceItemIDs: []string{f.dues}})
	bulkInv := f.createdFor(t, resp, third.ID)
	if !strings.Contains(f.storedPDF(t, bulkInv), "Betal nå") || f.orderToken(t, bulkInv) == "" {
		t.Error("bulk faktura within the cap lacks the QR code or its order")
	}
	f.setOnlineCap(t, 100.0)
	fourth := f.club.NewMember(t, "member")
	resp = f.bulk(t, bulkInvoiceRequest{UserIDs: []string{fourth.ID}, PriceItemIDs: []string{f.dues}})
	bulkInv = f.createdFor(t, resp, fourth.ID)
	if strings.Contains(f.storedPDF(t, bulkInv), "Betal nå") || f.orderToken(t, bulkInv) != "" {
		t.Error("bulk faktura over the cap shows the QR code or has an order")
	}
}

// A regenerated faktura gets the QR code by the same rule; its link is the
// email's link.
func TestStoredFakturaQRCode(t *testing.T) {
	f := qrFixture(t)
	ctx := context.Background()
	club, err := loadClubInvoiceFields(ctx, f.h.db, f.club.ID)
	if err != nil {
		t.Fatal(err)
	}
	member := f.club.NewMember(t, "member")
	inv, _, _ := f.createFull(t, member.ID,
		invoiceLineInput{Description: "Medlemskontingent", Quantity: 1, UnitPrice: 450, PriceItemID: &f.dues})

	f.setOnlineCap(t, 100.0)
	st, err := f.h.loadStoredInvoicePDF(ctx, f.club.ID, inv, club)
	if err != nil {
		t.Fatal(err)
	}
	if st.inv.PayURL != "" {
		t.Errorf("over the cap: PayURL = %q", st.inv.PayURL)
	}

	f.setOnlineCap(t, nil)
	st, err = f.h.loadStoredInvoicePDF(ctx, f.club.ID, inv, club)
	if err != nil {
		t.Fatal(err)
	}
	want := f.h.orderPayURL(f.orderToken(t, inv))
	if st.inv.PayURL == "" || st.inv.PayURL != want {
		t.Errorf("PayURL = %q, want the email's %q", st.inv.PayURL, want)
	}
	if !strings.HasPrefix(st.inv.PayURL, "https://eksempelbatlag.example/betal/") {
		t.Errorf("PayURL = %q, want the /betal/{token} page", st.inv.PayURL)
	}
	if err := f.h.regenerateOnePDF(ctx, f.club.ID, f.club.Treasurer.ID, "", inv, club, ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.storedPDF(t, inv), "Betal nå") {
		t.Error("regenerated faktura lacks the QR code")
	}
}

// The club's SVG logo, its accent colour and the buyer's address lines reach
// the PDF.
func TestStoredFakturaClubBranding(t *testing.T) {
	f := newExemptionFixture(t)
	ctx := context.Background()
	if _, err := f.club.Pool.Exec(ctx,
		`UPDATE clubs SET site_logo_data = $2, site_logo_mime = 'image/svg+xml', faktura_accent_color = '#123abc' WHERE id = $1`,
		f.club.ID, []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 4 4"><rect width="4" height="4"/></svg>`),
	); err != nil {
		t.Fatal(err)
	}
	member := f.club.NewMember(t, "member")
	if _, err := f.club.Pool.Exec(ctx,
		`UPDATE users SET address_line = 'Sjøveien 4', postal_code = '', city = '' WHERE id = $1`, member.ID); err != nil {
		t.Fatal(err)
	}
	club, err := loadClubInvoiceFields(ctx, f.h.db, f.club.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(club.logos()) != 1 || club.logos()[0].MIME != "image/svg+xml" || club.AccentColor != "#123abc" {
		t.Errorf("club fields: logos %d, accent %q", len(club.logos()), club.AccentColor)
	}
	inv, _, _ := f.createFull(t, member.ID,
		invoiceLineInput{Description: "Medlemskontingent", Quantity: 1, UnitPrice: 450, PriceItemID: &f.dues})
	st, err := f.h.loadStoredInvoicePDF(ctx, f.club.ID, inv, club)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.inv.MemberAddress) != 1 || st.inv.MemberAddress[0] != "Sjøveien 4" {
		t.Errorf("MemberAddress = %q, want only the street line", st.inv.MemberAddress)
	}
	text := f.storedPDF(t, inv)
	if !strings.Contains(text, "Sjøveien 4") || strings.Contains(text, "Sjøveien 4,") {
		t.Errorf("buyer address printed wrong:\n%s", text)
	}
}
