package supplierinvoice

import (
	"bytes"
	"strings"
	"testing"

	"github.com/go-pdf/fpdf"
)

// fjordkraftPages is a synthetic invoice in the layout of Fjordkraft
// Bedrift's "Strøm og nettleie" invoice, as the text layer reads: each inner
// slice is one line, its entries the columns. Every name, number and amount
// is made up.
var fjordkraftPages = [][][]string{{
	{"Telefon kundesenter: 00 00 00 00"},
	{"Eksempel Båtlag"},
	{"Fakturadato: 05.03.2026"},
	{"Fakturanummer: 9900000000042"},
	{"Kundenummer: 12345678"},
	{"Side", "1", "av"},
	{"Strøm og nettleie"},
	{"KID-nummer", "Kontonummer", "Trekkdato", "Beløp kr"},
	{"990000000004217", "0000.00.00000", "20.03.2026", "2 455,60"},
	{"AvtaleGiro-referanse:", "990000000004217"},
	{"FAKTURAOPPSUMMERING"},
	{"Målepunkt ID: 11111111  - Målernummer: 2222222222222222  - Forbruk: 1235 kWh  - Referanse:"},
	{"Strøm og nettleie", "Mva", "Beløp kr"},
	{"Strøm fra Fjordkraft", "25 %", "1 500,00"},
	{"Nettleie fra Eksempel Nett AS", "25 %", "385,48"},
	{"Administrasjonsgebyr papir", "25 %", "79,00"},
	{"Sum ekskl. mva", "1 964,48"},
	{"Merverdiavgift 25 % av 1 964,48", "491,12"},
	{"Sum inkl. mva", "2 455,60"},
	{"Fjordkraft AS", "Postboks 0000, Eksempelby | Foretaksregisteret NO 000000000 MVA"},
}, {
	{"Fakturanummer: 9900000000042", "Side", "2", "av"},
	{"Strøm fra Fjordkraft", "Bilagsnummer 100000001"},
	{"Periode", "Antall", "Pris", "Mva", "Beløp kr"},
	{"Månedlig fastbeløp", "01.02.26 - 01.03.26", "28 dager", "39,00 kr/mnd", "25 %", "39,00"},
	{"Din strømpris", "01.02.26 - 15.02.26", "600,25 kWh", "120,00 øre/kWh", "25 %", "720,30"},
	{"Din strømpris", "15.02.26 - 01.03.26", "634,50 kWh", "112,50 øre/kWh", "25 %", "713,81"},
	{"Nettleie fra Eksempel Nett AS", "Fakturanummer 55555555"},
	{"Energiledd dag", "01.02.26 - 01.03.26", "700,00 kWh", "28,00 øre/kWh", "25 %", "196,00"},
	{"Sum inkl. mva", "2 357,79"},
}}

func fixtureText() string {
	var b strings.Builder
	for i, page := range fjordkraftPages {
		if i > 0 {
			b.WriteString("\f\n")
		}
		for _, line := range page {
			b.WriteString(strings.Join(line, "  "))
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// fixturePDF draws the fixture with each column at its own x, so the
// reader must rebuild the lines from separate text runs.
func fixturePDF(t *testing.T) []byte {
	t.Helper()
	p := fpdf.New("P", "mm", "A4", "")
	p.SetFont("Helvetica", "", 8)
	tr := p.UnicodeTranslatorFromDescriptor("")
	for _, page := range fjordkraftPages {
		p.AddPage()
		y := 15.0
		for _, line := range page {
			x := 10.0
			for _, col := range line {
				p.Text(x, y, tr(col))
				x += p.GetStringWidth(tr(col)) + 6
			}
			y += 6
		}
	}
	var buf bytes.Buffer
	if err := p.Output(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func checkFixtureFields(t *testing.T, f Fields) {
	t.Helper()
	day := func(d interface{ Format(string) string }) string { return d.Format(DateLayout) }
	if f.InvoiceNumber != "9900000000042" {
		t.Errorf("invoice number = %q (the grid company's number must not win)", f.InvoiceNumber)
	}
	if f.KID != "990000000004217" {
		t.Errorf("KID = %q", f.KID)
	}
	if f.InvoiceDate == nil || day(f.InvoiceDate) != "2026-03-05" {
		t.Errorf("invoice date = %v", f.InvoiceDate)
	}
	if f.DueDate == nil || day(f.DueDate) != "2026-03-20" {
		t.Errorf("due date = %v", f.DueDate)
	}
	if f.Amount == nil || *f.Amount != 2455.60 {
		t.Errorf("amount = %v, want the page-1 total with the fees", f.Amount)
	}
	if f.KWh == nil || *f.KWh != 1234.75 {
		t.Errorf("kWh = %v, want the two energy lines summed", f.KWh)
	}
	if f.PeriodFrom == nil || day(f.PeriodFrom) != "2026-02-01" || f.PeriodTo == nil || day(f.PeriodTo) != "2026-02-28" {
		t.Errorf("period = %v - %v, want February", f.PeriodFrom, f.PeriodTo)
	}
}

func TestFjordkraftParsesText(t *testing.T) {
	text := fixtureText()
	p := detect(text)
	if p == nil || p.Key() != "fjordkraft" {
		t.Fatalf("detect = %v", p)
	}
	checkFixtureFields(t, p.Parse(text))
}

func TestFjordkraftParsesPDF(t *testing.T) {
	text, err := ExtractText(fixturePDF(t))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "KID-nummer  Kontonummer  Trekkdato  Beløp kr") {
		t.Fatalf("columns not rebuilt:\n%s", text)
	}
	p := detect(text)
	if p == nil {
		t.Fatalf("not detected:\n%s", text)
	}
	checkFixtureFields(t, p.Parse(text))
}

// Without AvtaleGiro the due date column is "Forfallsdato"; a missing
// payment table falls back to the summary total and leaves the due date
// for manual entry.
func TestFjordkraftVariants(t *testing.T) {
	text := strings.Replace(fixtureText(), "Trekkdato", "Forfallsdato", 1)
	f := fjordkraftParser{}.Parse(text)
	if f.DueDate == nil || f.DueDate.Format(DateLayout) != "2026-03-20" {
		t.Fatalf("due date = %v", f.DueDate)
	}

	text = strings.Replace(fixtureText(), "KID-nummer  Kontonummer  Trekkdato  Beløp kr\n", "", 1)
	f = fjordkraftParser{}.Parse(text)
	if f.DueDate != nil || f.KID != "" || f.Amount == nil || *f.Amount != 2455.60 {
		t.Fatalf("fallback = %+v", f)
	}

	// Only the whole "Forbruk" when no energy line is there.
	text = strings.ReplaceAll(fixtureText(), "Din strømpris", "Strømpris")
	f = fjordkraftParser{}.Parse(text)
	if f.KWh == nil || *f.KWh != 1235 {
		t.Fatalf("kWh fallback = %v", f.KWh)
	}
}

func TestOtherTextIsNotFjordkraft(t *testing.T) {
	if detect("Faktura fra Eksempel Forsikring AS\nFakturanummer: 123") != nil {
		t.Fatal("detected another supplier as Fjordkraft")
	}
}

func TestExtractTextRefusesNonPDF(t *testing.T) {
	if _, err := ExtractText([]byte("%PDF-1.4 truncated")); err == nil {
		t.Fatal("a broken PDF gave text")
	}
}

func TestParseNOK(t *testing.T) {
	for in, want := range map[string]float64{"3 456,78": 3456.78, "79,00": 79, "1\u00a0234,50": 1234.50, "4321": 4321} {
		if got := parseNOK(in); got == nil || *got != want {
			t.Errorf("parseNOK(%q) = %v, want %v", in, got, want)
		}
	}
	for _, in := range []string{"", "abc", "1,2,3"} {
		if got := parseNOK(in); got != nil {
			t.Errorf("parseNOK(%q) = %v, want nil", in, *got)
		}
	}
}
