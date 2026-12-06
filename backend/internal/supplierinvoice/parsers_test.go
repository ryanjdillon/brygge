package supplierinvoice

import (
	"strings"
	"testing"
	"time"
)

// The fixtures below keep the labels and the layout of each supplier's
// invoice, as the text layer gives them (columns two spaces apart). Every
// number, date and name is made up.

const teliaText = `FAKTURA
Kundeservice:  900 00 000
Klokkarvik Båtlag
Foretaksregisteret:  NO 981 929 055  MVA
Eksempelveien 1
Fakturadato:  02.05.26
Fakturanummer:  INV0000000001
Kundenummer/KID:  400000001
Telefonnummer:  900 00 001
Betalingsfrist:  Til konto:  KID:  Å betale (NOK):
02.06.26  0000 00 00000  400000001  1 234,50
Tjeneste  Mva-pliktig  Mva-fritt  Sum ekskl. mva
Å betale  1 234,50
Side: 1 av 2
`

const trygText = `Retur: Tryg Forsikring, Postboks 1, 0000 Eksempelby, Norway
Avtalenummer  1000001
EKSEMPEL BÅTLAG  Forsikringstaker  EKSEMPEL BÅTLAG
Org nr  999999999
Kundenummer  100000001
Faktura
Sum å betale  3.500,25 kr  Fakturadato  26.06.2026
Fakturanummer  350000000001
Betalingsfrist  03.08.2026  Betalingstermin  4 av 12
Til konto  0000 00 00000
KID-nummer  100000000000000000001
Sammendrag  Beløp i kroner
Terminvarsel  3.500,25
Totalt å betale  3.500,25
Side 1 av 2

Produkter  Periode  Beløp i kroner
Naturskade  01.08.26 - 31.08.26  10,25
Brannforsikring Eksempelveien 1  01.08.26 - 31.08.26  1.300,00
Huseierforsikring Eksempelveien 1  01.08.26 - 31.08.26  2.190,00
Side 2 av 2
`

const trygReminderText = `Retur: Tryg Forsikring, Postboks 1, 0000 Eksempelby, Norway
Avtalenummer:  1000001
1. Purring
Sum å betale  4.200,00 kr  Fakturadato  12.06.2026
Fakturanummer  400000000002
Betalingsfrist  26.06.2026
KID-nummer  100000000000000000002  IBAN  NO0000000000000
Betalingsoversikt  Beløp i kroner
Tidligere varslet beløp faktura nr: 180000000003  4.080,00
Forsinkelsesrente  21,00
Forsinkelsesgebyr i henhold til forsinkelsesrenteloven  99,00
Totalt å betale  4.200,00
`

const norengrosText = `Side 1 av  1
Faktura
Fakturaadresse  Betalingsinformasjon
Eksempel Båtlag  Fakturanummer  9000000001
Eksempelveien 1  Fakturadato  21.08.2026
1234 Eksempelby  Betalingsvilkår  Netto pr 14 dager
Bankkontonr.  0000.00.00000
Totalbeløp  1.451,78
Valuta  NOK
MVA-reg.nr.  NO 948 617 919 MVA
KID  90000000012
Betaler
Forfallsdato  04.09.2026
Beløp ekskl. MVA  1.161,42
Totalbeløp inkl. MVA  1.451,78
K J Brusdal AS  Telefon  Internett  Org.nr./Foretaksregisteret  IBAN / SWIFT
Magnusvegen 14  00 00 00 00  www.norengros.no  NO 948 617 919 MVA  NO00 0000 0000000 / EXAMPLE
`

const knappenText = `Knappen Sjø AS
1  /  1
Eksempelvegen 1
0000  EKSEMPELBY
Foretaksregisteret  882104192MVA
Faktura  100001
Eksempel Båtlag
Fakturadato:  03.09.2026
Leveringsdato:  03.09.2026
Forfallsdato:  08.09.2026  Vår referanse:  Eksempel Person
Varenr  Varetekst  Antall  Pris  %  Sum
03  Arbeid på brygge  1,00  stk  36000,00  0,00%  36000,00
Sum eks mva:  36 000,00
Totalsum:  45 000,00
Sum å betale:  45 000,00
0000 00 00000  45000,00
08.09.2026
Kundenr.  100000
Faktura  100001
010000101029514  45000  00  7  0000 00 00000
`

const oyvarText = `Faktura  3000001
Eksempel Båtlag
Dato:  05.05.2026
Forfallsdato:  19.05.2026
Dykkar referanse:  400000
Prod.  Description  Frå dato - til dato  Grunnlag  Eining  Pris  Årsbeløp  Mva  Terminbeløp
1400  Vatn - Abonnement fast  01.05.26-31.05.26  1,00  stk  749,00  749,00  15  62,42
4318  Reno - Næring Rest - Pris pr kg  22.04.2026  98,00  kg  3,56  348,88  25  348,88
4314  Reno - Næring Rest - Grunngebyr  01.04.26-30.04.26  1,00  stk  8 851,50  8 851,50  25  737,63
Fakturasum  1 625,20
Kundeidentifikasjon (KID):  Bankkonto:  Fakturabeløp:  Valuta:
40000000000001  00000000000  1 625,20  NOK
Adresse:  Org. nr.:  Internettadresse:  IBAN:
ØyVAR AS  985345899MVA  www.øyvar.no  NO0000000000000
`

func dayPtr(s string) *time.Time {
	t, err := time.Parse(DateLayout, s)
	if err != nil {
		panic(err)
	}
	return &t
}

func sameDay(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

func TestSupplierParsers(t *testing.T) {
	amount := func(v float64) *float64 { return &v }
	tests := []struct {
		name    string
		text    string
		key     string
		account string
		want    Fields
	}{
		{"telia", teliaText, "telia", "6800", Fields{
			InvoiceNumber: "INV0000000001", KID: "400000001",
			InvoiceDate: dayPtr("2026-05-02"), DueDate: dayPtr("2026-06-02"), Amount: amount(1234.50),
		}},
		{"tryg", trygText, "tryg", "6500", Fields{
			InvoiceNumber: "350000000001", KID: "100000000000000000001",
			InvoiceDate: dayPtr("2026-06-26"), DueDate: dayPtr("2026-08-03"), Amount: amount(3500.25),
			PeriodFrom: dayPtr("2026-08-01"), PeriodTo: dayPtr("2026-08-31"),
		}},
		{"norengros", norengrosText, "norengros", "6600", Fields{
			InvoiceNumber: "9000000001", KID: "90000000012",
			InvoiceDate: dayPtr("2026-08-21"), DueDate: dayPtr("2026-09-04"), Amount: amount(1451.78),
		}},
		{"knappen sjo", knappenText, "knappensjo", "6100", Fields{
			InvoiceNumber: "100001", KID: "010000101029514",
			InvoiceDate: dayPtr("2026-09-03"), DueDate: dayPtr("2026-09-08"), Amount: amount(45000),
		}},
		{"oyvar", oyvarText, "oyvar", "7790", Fields{
			InvoiceNumber: "3000001", KID: "40000000000001",
			InvoiceDate: dayPtr("2026-05-05"), DueDate: dayPtr("2026-05-19"), Amount: amount(1625.20),
			PeriodFrom: dayPtr("2026-04-01"), PeriodTo: dayPtr("2026-05-31"),
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := detect(tc.text)
			if p == nil || p.Key() != tc.key {
				t.Fatalf("detect = %v, want %s", p, tc.key)
			}
			if p.SuggestedAccount() != tc.account {
				t.Errorf("suggested account = %q, want %q", p.SuggestedAccount(), tc.account)
			}
			got := p.Parse(tc.text)
			if got.InvoiceNumber != tc.want.InvoiceNumber {
				t.Errorf("invoice number = %q, want %q", got.InvoiceNumber, tc.want.InvoiceNumber)
			}
			if got.KID != tc.want.KID {
				t.Errorf("KID = %q, want %q", got.KID, tc.want.KID)
			}
			for name, pair := range map[string][2]*time.Time{
				"invoice date": {got.InvoiceDate, tc.want.InvoiceDate},
				"due date":     {got.DueDate, tc.want.DueDate},
				"period from":  {got.PeriodFrom, tc.want.PeriodFrom},
				"period to":    {got.PeriodTo, tc.want.PeriodTo},
			} {
				if !sameDay(pair[0], pair[1]) {
					t.Errorf("%s = %v, want %v", name, pair[0], pair[1])
				}
			}
			if got.Amount == nil || *got.Amount != *tc.want.Amount {
				t.Errorf("amount = %v, want %v", got.Amount, *tc.want.Amount)
			}
		})
	}
}

// Each text is detected by its own parser only.
func TestSupplierParsersDoNotOverlap(t *testing.T) {
	texts := map[string]string{
		"telia": teliaText, "tryg": trygText, "norengros": norengrosText,
		"knappensjo": knappenText, "oyvar": oyvarText, "fjordkraft": fixtureText(),
	}
	for want, text := range texts {
		n := 0
		for _, p := range Parsers {
			if p.Detect(text) {
				n++
				if p.Key() != want {
					t.Errorf("%s text detected as %s", want, p.Key())
				}
			}
		}
		if n != 1 {
			t.Errorf("%s text detected by %d parsers", want, n)
		}
	}
}

// A Tryg reminder has its own invoice number and the earlier invoice's
// amount plus fees. It must not become a second invoice.
func TestTrygReminderIsNotAnInvoice(t *testing.T) {
	if detect(trygReminderText) != nil {
		t.Fatal("a Tryg reminder was read as an invoice")
	}
	for _, word := range []string{"2. Purring", "Påminnelse", "Inkassovarsel"} {
		text := strings.Replace(trygReminderText, "1. Purring", word, 1)
		if detect(text) != nil {
			t.Errorf("%q was read as an invoice", word)
		}
	}
	// The word inside an invoice's running text is not a reminder.
	text := trygText + "Ved purring kan det komme gebyr.\n"
	if p := detect(text); p == nil || p.Key() != "tryg" {
		t.Errorf("an invoice that mentions purring was refused: %v", p)
	}
}

// Norengros prints "-" for a check digit of 10; the KID is then left empty.
func TestNorengrosKIDWithDash(t *testing.T) {
	text := strings.Replace(norengrosText, "KID  90000000012", "KID  9000000001-", 1)
	f := norengrosParser{}.Parse(text)
	if f.KID != "" || f.InvoiceNumber != "9000000001" || f.Amount == nil {
		t.Fatalf("fields = %+v", f)
	}
}

// A missing payment table leaves the rest, and the "Å betale" line gives
// the amount.
func TestTeliaWithoutPaymentTable(t *testing.T) {
	text := strings.Replace(teliaText, "02.06.26  0000 00 00000  400000001  1 234,50\n", "", 1)
	f := teliaParser{}.Parse(text)
	if f.DueDate != nil || f.Amount == nil || *f.Amount != 1234.50 || f.KID != "400000001" {
		t.Fatalf("fields = %+v", f)
	}
}

// Other suppliers' text is not detected as these suppliers.
func TestOtherTextIsNotASupplier(t *testing.T) {
	for _, text := range []string{
		"Faktura fra Eksempel AS\nFakturanummer  123\nKID-nummer  456\n",
		"Fakturanummer:  INV0000000001\nKundenummer/KID:  1\n",
		"Faktura  100\nFakturadato:  01.01.2026\n",
	} {
		if p := detect(text); p != nil {
			t.Errorf("detected %s in %q", p.Key(), text)
		}
	}
}

func TestParseNOKDotThousands(t *testing.T) {
	for in, want := range map[string]float64{"3.503,75": 3503.75, "1.234.567,00": 1234567, "12,50": 12.5} {
		if got := parseNOK(in); got == nil || *got != want {
			t.Errorf("parseNOK(%q) = %v, want %v", in, got, want)
		}
	}
}

// Visma draws the whole invoice in a Form XObject; the page content only
// calls it. The extractor reads the form when the page has no text.
func TestExtractTextReadsFormXObject(t *testing.T) {
	form := flateStream("/Type /XObject /Subtype /Form /BBox [0 0 595 842] /Resources << /Font << /F1 5 0 R >> >>",
		[]byte("1 0 0 1 0 842 cm\n1 0 0 -1 0 0 cm\nBT\n1 0 0 -1 60 100 Tm\n/F1 10 Tf\n[(Faktura)] TJ\nET\n"+
			"BT\n1 0 0 -1 160 100 Tm\n/F1 10 Tf\n[(3000001)] TJ\nET\n"+
			"BT\n1 0 0 -1 60 120 Tm\n/F1 10 Tf\n[(Forfallsdato:)] TJ\nET\n"+
			"BT\n1 0 0 -1 160 120 Tm\n/F1 10 Tf\n[(19.05.2026)] TJ\nET\n"+
			"BT\n1 0 0 -1 60 140 Tm\n/F1 10 Tf\n[(\xd8yVAR AS)] TJ\nET\n"))
	pdf := craftPDF(
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Count 1 /Kids [3 0 R] >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Contents 4 0 R /Resources << /XObject << /Fm1 6 0 R >> >> >>",
		flateStream("", []byte("q /Fm1 Do Q\n")),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
		form,
	)
	text, err := ExtractText(pdf)
	if err != nil {
		t.Fatal(err)
	}
	want := "Faktura  3000001\nForfallsdato:  19.05.2026\nØyVAR AS\n"
	if text != want {
		t.Fatalf("text = %q, want %q", text, want)
	}
}

// Some generators pad the file with NUL bytes after %%EOF.
func TestExtractTextTrimsTrailingNULs(t *testing.T) {
	data := append(fixturePDF(t), make([]byte, 6)...)
	text, err := ExtractText(data)
	if err != nil || !strings.Contains(text, "Fakturanummer: 9900000000042") {
		t.Fatalf("extract = %q, %v", text, err)
	}
}
