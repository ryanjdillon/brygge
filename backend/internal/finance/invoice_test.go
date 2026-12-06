package finance

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brygge-klubb/brygge/internal/testutil/pdftext"
)

// The tests render through the real Typst CLI and read the text back with
// pdftotext; both come from the nix dev shell, and a missing one fails the
// test (see render.go and testutil/pdftext). All names, addresses, numbers
// and amounts are made up.

func baseInvoice() Invoice {
	return Invoice{
		ClubName:       "Eksempel Båtlag",
		OrgNumber:      "999 888 777",
		ClubAddress:    "Postboks 12, 5000 Bergen",
		Website:        "eksempelbatlag.example",
		TreasurerEmail: "kasserer@eksempelbatlag.example",
		MemberName:     "Kari Nordmann",
		MemberAddress:  AddressLines("Sjøveien 4", "5003", "Bergen"),
		InvoiceNumber:  1042,
		IssueDate:      time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
		DueDate:        time.Date(2026, 9, 21, 0, 0, 0, 0, time.UTC),
		KID:            "000010420019",
		BankAccount:    "1234.56.78903",
		Lines:          []InvoiceLine{{Description: "Vintersesong 2026/2027, opplag på land", Quantity: 1, UnitPrice: 3000}},
	}
}

func render(t *testing.T, inv Invoice) string {
	t.Helper()
	pdf, err := GeneratePDF(t.Context(), inv)
	if err != nil {
		t.Fatalf("GeneratePDF: %v", err)
	}
	if !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatal("output is not a PDF")
	}
	return pdftext.Plain(t, pdf)
}

func wantText(t *testing.T, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("PDF lacks %q\n--- text ---\n%s", w, text)
		}
	}
}

func unwantedText(t *testing.T, text string, unwanted ...string) {
	t.Helper()
	for _, u := range unwanted {
		if strings.Contains(text, u) {
			t.Errorf("PDF shows %q\n--- text ---\n%s", u, text)
		}
	}
}

// No faktura or credit note mentions MVA (ADR ACC-1, ACC-16).
func noMVA(t *testing.T, text string) {
	t.Helper()
	unwantedText(t, strings.ToLower(text), "mva", "merverdiavgift")
}

func TestFormatNOK(t *testing.T) {
	for _, tt := range []struct {
		amount float64
		want   string
	}{
		{3000, "3\u00a0000,00\u00a0kr"},
		{0.5, "0,50\u00a0kr"},
		{99999.99, "99\u00a0999,99\u00a0kr"},
		{1234567.8, "1\u00a0234\u00a0567,80\u00a0kr"},
		{-650, "\u2212650,00\u00a0kr"},
		{0, "0,00\u00a0kr"},
		{-0.001, "0,00\u00a0kr"}, // rounds to zero: no minus
		{0.999, "1,00\u00a0kr"},
	} {
		if got := formatNOK(tt.amount); got != tt.want {
			t.Errorf("formatNOK(%v) = %q, want %q", tt.amount, got, tt.want)
		}
	}
}

func TestAddressLines(t *testing.T) {
	for _, tt := range []struct {
		street, postal, city string
		want                 []string
	}{
		{"Sjøveien 4", "5003", "Bergen", []string{"Sjøveien 4", "5003 Bergen"}},
		{"", "", "", nil},
		{"Sjøveien 4", "", "", []string{"Sjøveien 4"}},
		{"", "5003", "Bergen", []string{"5003 Bergen"}},
		{" ", "", "Bergen", []string{"Bergen"}},
	} {
		if got := AddressLines(tt.street, tt.postal, tt.city); !slices.Equal(got, tt.want) {
			t.Errorf("AddressLines(%q, %q, %q) = %q, want %q", tt.street, tt.postal, tt.city, got, tt.want)
		}
	}
	if got := SplitAddress("Storgata 1\r\n\n  0150 Oslo  \n"); !slices.Equal(got, []string{"Storgata 1", "0150 Oslo"}) {
		t.Errorf("SplitAddress = %q", got)
	}
}

func TestNormalizeAccentColor(t *testing.T) {
	for in, want := range map[string]string{"#0E7C7B": "#0e7c7b", " #123abc ": "#123abc"} {
		if got, ok := NormalizeAccentColor(in); !ok || got != want {
			t.Errorf("NormalizeAccentColor(%q) = %q, %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "0e7c7b", "#0e7c7", "#0e7c7bff", "red", "#gggggg", `#000000"); evil`} {
		if _, ok := NormalizeAccentColor(in); ok {
			t.Errorf("NormalizeAccentColor(%q) accepted", in)
		}
	}
	v := buildView(Invoice{AccentColor: "not a colour"}, "", "")
	if v.Accent != DefaultAccentColor {
		t.Errorf("invalid accent rendered as %q", v.Accent)
	}
}

// One line: the buyer, the payment block and the KID note, with Norwegian
// amounts.
func TestGeneratePDFOneLine(t *testing.T) {
	text := render(t, baseInvoice())
	wantText(t, text,
		"Eksempel Båtlag", "Org.nr. 999 888 777", "Faktura", "Nr. 1042",
		"Kari Nordmann", "Sjøveien 4", "5003 Bergen",
		"Fakturadato", "01.09.2026", "Forfallsdato", "21.09.2026",
		"Å BETALE", "3 000,00 kr", "1234.56.78903", "000010420019",
		"Vintersesong 2026/2027, opplag på land",
		"kasserer@eksempelbatlag.example")
	unwantedText(t, text, "Kreditnota", "Ingen betaling", "kr 3000", ", \n", "ANTALL")
	noMVA(t, text)
}

// The KID fallback (BRY-689) shows on a faktura that asks for payment.
func TestGeneratePDFKIDNote(t *testing.T) {
	text := render(t, baseInvoice())
	wantText(t, text, KIDFallbackTitle, "«Faktura 1042»")
}

// Many lines: quantity and unit price columns appear once a line has a
// quantity above one, and a long faktura runs onto a second page with page
// numbers.
func TestGeneratePDFManyLines(t *testing.T) {
	inv := baseInvoice()
	inv.Lines = []InvoiceLine{
		{Description: "Medlemskontingent 2027", Quantity: 1, UnitPrice: 650},
		{Description: "Båtplassleie 2027", SubDescription: "Plass B7, Snekke «Måken» 21 fot", Quantity: 1, UnitPrice: 4200},
		{Description: "Nøkkelbrikke, ekstra", Quantity: 2, UnitPrice: 150},
	}
	text := render(t, inv)
	wantText(t, text, "ANTALL", "PRIS", "BELØP", "Plass B7, Snekke «Måken» 21 fot", "150,00 kr", "300,00 kr", "5 150,00 kr")
	unwantedText(t, text, "Side 1")

	for i := range 40 {
		inv.Lines = append(inv.Lines, InvoiceLine{Description: fmt.Sprintf("Tilleggslinje %d", i+1), Quantity: 1, UnitPrice: 10})
	}
	text = render(t, inv)
	wantText(t, text, "Tilleggslinje 40", "Side 1 av 2", "Side 2 av 2", "5 550,00 kr")
}

// Power fakturas carry several reading lines with long descriptions.
func TestGeneratePDFPowerLines(t *testing.T) {
	inv := baseInvoice()
	inv.Lines = []InvoiceLine{
		{Description: "Strøm, forbruk til avlesning 24.04.2026: 412 kWh à 1,44 kr", SubDescription: "Måler 12, plass B7. Forrige avlesning 01.11.2025", Quantity: 1, UnitPrice: 593.28},
		{Description: "Strøm, forbruk til avlesning 30.06.2026: 268 kWh à 1,52 kr", SubDescription: "Måler 12, plass B7", Quantity: 1, UnitPrice: 407.36},
	}
	text := render(t, inv)
	wantText(t, text, "412 kWh à 1,44 kr", "Forrige avlesning 01.11.2025", "593,28 kr", "407,36 kr", "1 000,64 kr")
	noMVA(t, text)
}

// A credit note asks for nothing, names the faktura it credits, and keeps its
// negative line amounts.
func TestGeneratePDFCreditNote(t *testing.T) {
	inv := baseInvoice()
	inv.InvoiceNumber, inv.CreditNote, inv.CreditsInvoiceNumber = 1051, true, 1042
	inv.PayURL = "https://eksempelbatlag.example/betal/abc"
	inv.IssueDate = time.Date(2026, 9, 14, 0, 0, 0, 0, time.UTC)
	inv.Lines = []InvoiceLine{{Description: "Vintersesong 2026/2027, opplag på land", SubDescription: "Kreditert: dobbel fakturering", Quantity: 1, UnitPrice: -3000}}
	text := render(t, inv)
	wantText(t, text, "Kreditnota", "Nr. 1051", "Kreditnotadato", "14.09.2026", "Krediterer faktura", "1042",
		"KREDITERT BELØP", "3 000,00 kr", "-3 000,00 kr", "Sum kreditert", "Ingen betaling kreves.", "kreditnotaen")
	unwantedText(t, text, "Fakturadato", "Forfallsdato", "TIL KONTO", "KID", inv.KID, inv.BankAccount,
		"Å BETALE", "refunderes", "Betal nå")
	noMVA(t, text)

	inv.CardRefund = true
	wantText(t, render(t, inv), "refunderes til kortet som ble brukt ved betalingen")

	inv.CreditsInvoiceNumber = 0
	unwantedText(t, render(t, inv), "Krediterer")
}

// A caller that forgets CreditNote still gets a credit note for a negative
// total, never a request to pay a negative amount.
func TestGeneratePDFNegativeTotalFailsClosed(t *testing.T) {
	inv := baseInvoice()
	inv.Lines = []InvoiceLine{{Description: "Plassleie", Quantity: 1, UnitPrice: -5}}
	text := render(t, inv)
	wantText(t, text, "Kreditnota", "Ingen betaling kreves.")
	unwantedText(t, text, "TIL KONTO", "KID", "Forfallsdato", "Å BETALE")
}

// A faktura that nets to zero stays a faktura with no payment details.
func TestGeneratePDFZeroTotal(t *testing.T) {
	inv := baseInvoice()
	inv.PayURL = "https://eksempelbatlag.example/betal/abc"
	inv.Lines = []InvoiceLine{
		{Description: "Plassleie", Quantity: 1, UnitPrice: 2600},
		{Description: "Fritak", Quantity: 1, UnitPrice: -2600},
	}
	text := render(t, inv)
	wantText(t, text, "Faktura", "0,00 kr", "Ingen betaling", "orientering")
	unwantedText(t, text, "Kreditnota", "TIL KONTO", inv.KID, inv.BankAccount, "Forfallsdato", KIDFallbackTitle, "Betal nå")
}

// The faktura a failed refund issues is already paid: no way to pay, and it
// says so. Settled never changes a credit note or a zero faktura.
func TestGeneratePDFSettled(t *testing.T) {
	inv := baseInvoice()
	inv.Settled = true
	inv.PayURL = "https://eksempelbatlag.example/betal/abc"
	text := render(t, inv)
	wantText(t, text, "Faktura", "Nr. 1042", "Fakturadato", "Betalt", "3 000,00 kr", "Ingen betaling kreves. Fakturaen er allerede betalt.")
	unwantedText(t, text, "Kreditnota", "TIL KONTO", inv.KID, inv.BankAccount, "Forfallsdato", "Å BETALE", KIDFallbackTitle, "Betal nå")

	credit := baseInvoice()
	credit.Lines[0].UnitPrice = -5
	zero := baseInvoice()
	zero.Lines = append(zero.Lines, InvoiceLine{Description: "Fritak", Quantity: 1, UnitPrice: -3000})
	for name, inv := range map[string]Invoice{"credit note": credit, "zero faktura": zero} {
		t.Run(name, func(t *testing.T) {
			without := render(t, inv)
			inv.Settled = true
			if with := render(t, inv); with != without {
				t.Errorf("Settled changes the document:\n%s\n---\n%s", without, with)
			}
		})
	}
}

// A long name and a three-line address all print, each line on its own.
func TestGeneratePDFLongAddress(t *testing.T) {
	inv := baseInvoice()
	inv.MemberName = "Anne-Marie Christophersen-Østensjø Haugland"
	inv.MemberAddress = []string{"c/o Fjordbris Eiendomsforvaltning AS", "Kong Christian Frederiks plass 117, leilighet H0304", "5006 Bergen"}
	text := render(t, inv)
	// The name wraps inside the 85 mm window field.
	wantText(t, text, "Anne-Marie Christophersen-Østensjø", "Haugland", "c/o Fjordbris Eiendomsforvaltning AS",
		"Kong Christian Frederiks plass 117, leilighet H0304", "5006 Bergen")

	// No address at all prints the name and nothing else (never ", ").
	inv.MemberAddress = AddressLines("", "", "")
	text = render(t, inv)
	unwantedText(t, text, ", \n", "\n,")
}

// An organisation recipient prints its name, "Att:", its org number and its
// address lines, and "Deres ref." with the facts.
func TestGeneratePDFOrgRecipient(t *testing.T) {
	inv := baseInvoice()
	inv.OrgRecipient = &OrgRecipient{
		Name:          "Fjordbris Seilforening",
		OrgNumber:     "911 222 333",
		Address:       SplitAddress("Kaiveien 2\n5004 Bergen"),
		ContactPerson: "Ola Nordmann",
		TheirRef:      "PO-4411",
	}
	text := render(t, inv)
	wantText(t, text, "Fjordbris Seilforening", "Att: Ola Nordmann", "Org.nr. 911 222 333",
		"Kaiveien 2", "5004 Bergen", "Deres ref.", "PO-4411")
	unwantedText(t, text, "Kari Nordmann", "Sjøveien 4")
}

// The QR code and its caption show only on a faktura that asks for payment,
// and only when the caller passed a pay link (the caller applies the online
// payment cap; see ensureFakturaOrderToken and loadStoredInvoicePDF in handlers).
func TestGeneratePDFQRCode(t *testing.T) {
	inv := baseInvoice()
	unwantedText(t, render(t, inv), "Betal nå")

	inv.PayURL = "https://eksempelbatlag.example/betal/0123456789abcdef"
	wantText(t, render(t, inv), "Betal nå", "Skann for å betale på nett")

	svg, err := qrSVG(inv.PayURL)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(svg, []byte("<svg")) || !bytes.Contains(svg, []byte(`fill="#000"`)) {
		t.Errorf("QR SVG = %.80s", svg)
	}
}

func pngLogo(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for i := range img.Pix {
		img.Pix[i] = 0x80
	}
	img.Set(0, 0, color.Black)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A logo Typst cannot read never blocks the faktura: the next logo is used,
// then none. An SVG cannot read files outside the compile root.
func TestGeneratePDFLogoFallback(t *testing.T) {
	good := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><rect width="10" height="10" fill="#0e7c7b"/></svg>`
	outside := `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 10 10">` +
		`<image width="10" height="10" xlink:href="file:///etc/passwd"/><image width="10" height="10" href="../../etc/hostname"/></svg>`
	for name, logos := range map[string][]Logo{
		"svg":                 {{Data: []byte(good), MIME: "image/svg+xml"}},
		"png":                 {{Data: pngLogo(t), MIME: "image/png"}},
		"broken svg then png": {{Data: []byte("<svg><not xml"), MIME: "image/svg+xml"}, {Data: pngLogo(t), MIME: "image/png"}},
		"broken only":         {{Data: []byte("<svg><not xml"), MIME: "image/svg+xml"}},
		"unknown mime":        {{Data: []byte("GIF89a"), MIME: "image/gif"}},
		"too large":           {{Data: bytes.Repeat([]byte(" "), maxLogoBytes+1), MIME: "image/svg+xml"}},
		"outside root":        {{Data: []byte(outside), MIME: "image/svg+xml"}},
	} {
		t.Run(name, func(t *testing.T) {
			inv := baseInvoice()
			inv.Logos = logos
			text := render(t, inv)
			wantText(t, text, "Eksempel Båtlag", "Nr. 1042")
			unwantedText(t, text, "root:")
		})
	}
}

// The same input gives the same bytes: the creation date is fixed, so a
// regenerated PDF differs only when its content does.
func TestGeneratePDFDeterministic(t *testing.T) {
	inv := baseInvoice()
	inv.Logos = []Logo{{Data: pngLogo(t), MIME: "image/png"}}
	inv.PayURL = "https://eksempelbatlag.example/betal/abc"
	a, err := GeneratePDF(t.Context(), inv)
	if err != nil {
		t.Fatal(err)
	}
	b, err := GeneratePDF(t.Context(), inv)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Error("two renders of the same faktura differ")
	}
}

// A renderer that cannot find typst or its fonts fails with an error that
// says what to set, instead of a PDF in fallback fonts.
func TestGeneratePDFMissingRenderer(t *testing.T) {
	t.Setenv("BRYGGE_TYPST", "/nonexistent/typst")
	if _, err := GeneratePDF(t.Context(), baseInvoice()); err == nil || !strings.Contains(err.Error(), "typst") {
		t.Errorf("missing typst: err = %v", err)
	}
	t.Setenv("BRYGGE_TYPST", "")
	empty := t.TempDir()
	t.Setenv("BRYGGE_FAKTURA_FONTS", empty)
	if _, err := GeneratePDF(t.Context(), baseInvoice()); err == nil || !strings.Contains(err.Error(), "fonts missing") {
		t.Errorf("missing fonts: err = %v", err)
	}
}

// CheckRenderer reports typst's version when typst and Inter are there, and
// an error naming the gap when not, so the API can refuse to start.
func TestCheckRenderer(t *testing.T) {
	v, err := CheckRenderer(t.Context())
	if err != nil || !strings.HasPrefix(v, "typst ") {
		t.Fatalf("CheckRenderer = %q, %v", v, err)
	}
	t.Setenv("BRYGGE_FAKTURA_FONTS", t.TempDir())
	if _, err := CheckRenderer(t.Context()); err == nil || !strings.Contains(err.Error(), "Inter") {
		t.Errorf("no fonts: err = %v", err)
	}
	t.Setenv("BRYGGE_FAKTURA_FONTS", "")
	t.Setenv("BRYGGE_TYPST", "/nonexistent/typst")
	if _, err := CheckRenderer(t.Context()); err == nil {
		t.Error("missing typst: no error")
	}
}

// The summary amount uses tabular figures like the lines table, so the "1"
// of "1 000,64 kr" is as wide as any digit and the thousands gap shows. The
// check compares the width of that "1" (relative to its line height) in the
// summary and in the total row (pdftotext -bbox).
func TestGeneratePDFSummaryThousandsGap(t *testing.T) {
	inv := baseInvoice()
	inv.Lines = []InvoiceLine{
		{Description: "Strøm, avlesning 24.04.2026", Quantity: 1, UnitPrice: 593.28},
		{Description: "Strøm, avlesning 30.06.2026", Quantity: 1, UnitPrice: 407.36},
	}
	pdf, err := GeneratePDF(t.Context(), inv)
	if err != nil {
		t.Fatal(err)
	}
	var ones []pdftext.Word
	words := pdftext.Words(t, pdf)
	for i, w := range words {
		if w.Text == "1" && i+1 < len(words) && words[i+1].Text == "000,64" {
			ones = append(ones, w)
		}
	}
	if len(ones) != 2 {
		t.Fatalf("found %d \"1 000,64\" amounts, want the summary and the total", len(ones))
	}
	ratio := func(w pdftext.Word) float64 { return (w.XMax - w.XMin) / (w.YMax - w.YMin) }
	summary, total := ones[0], ones[1]
	if summary.YMax-summary.YMin < total.YMax-total.YMin {
		summary, total = total, summary
	}
	if r, want := ratio(summary), ratio(total); r < 0.95*want {
		t.Errorf("summary \"1\" width/height %.3f, total row %.3f: not tabular figures", r, want)
	}
}

// The PDF's creation date is the issue date, not the render time.
func TestCreationTimestamp(t *testing.T) {
	inv := baseInvoice()
	if got := creationTimestamp(inv); got != "1788220800" { // 2026-09-01T00:00:00Z
		t.Errorf("creationTimestamp = %s", got)
	}
	inv.IssueDate = time.Time{}
	if got := creationTimestamp(inv); got != "0" {
		t.Errorf("zero issue date: %s", got)
	}
}

// BenchmarkGeneratePDF times one render (the typst subprocess included).
func BenchmarkGeneratePDF(b *testing.B) {
	inv := baseInvoice()
	inv.Logos = []Logo{{Data: []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 4 4"><rect width="4" height="4"/></svg>`), MIME: "image/svg+xml"}}
	inv.PayURL = "https://eksempelbatlag.example/betal/abc"
	for b.Loop() {
		if _, err := GeneratePDF(b.Context(), inv); err != nil {
			b.Fatal(err)
		}
	}
}
