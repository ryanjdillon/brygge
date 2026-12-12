package finance

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Credit notes made from a faktura and credit deducted from the next one
// (BRY-749). Synthetic data only.

// savePDF writes a rendered sample to BRYGGE_SAMPLE_PDF_DIR when it is set,
// so a person can look at the layout.
func savePDF(t *testing.T, inv Invoice, name string) {
	t.Helper()
	dir := os.Getenv("BRYGGE_SAMPLE_PDF_DIR")
	if dir == "" {
		return
	}
	pdf, err := GeneratePDF(t.Context(), inv)
	if err != nil {
		t.Fatalf("GeneratePDF: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), pdf, 0o600); err != nil {
		t.Fatal(err)
	}
}

// A partial credit note names its faktura and asks for nothing.
func TestGeneratePDFPartialCreditNote(t *testing.T) {
	inv := baseInvoice()
	inv.InvoiceNumber, inv.CreditNote, inv.CreditsInvoiceNumber = 1061, true, 1042
	inv.IssueDate = time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	inv.Lines = []InvoiceLine{{Description: "Plassleie sommer", SubDescription: "Feil pris på plassleie", Quantity: 1, UnitPrice: -750}}
	text := render(t, inv)
	wantText(t, text, "Kreditnota", "Nr. 1061", "Krediterer faktura", "1042", "750,00 kr", "Feil pris på plassleie",
		"Ingen betaling kreves.")
	unwantedText(t, text, "Fratrekk", "Å BETALE", inv.KID)
	noMVA(t, text)
	savePDF(t, inv, "bry749-partial-credit-note.pdf")
}

// A faktura with credit deducted keeps its full lines, shows the deduction
// and asks for the net, in the summary and under the total.
func TestGeneratePDFAppliedCreditAsksForNet(t *testing.T) {
	inv := baseInvoice()
	inv.InvoiceNumber = 1062
	inv.PayURL = "https://eksempelbatlag.example/betal/0123456789abcdef"
	inv.AppliedCredits = []AppliedCredit{{CreditNoteNumber: 1061, Amount: 750}}
	inv.Lines = []InvoiceLine{{Description: "Plassleie sommer", Quantity: 1, UnitPrice: 4000}}
	text := render(t, inv)
	wantText(t, text, "4 000,00 kr", "Fratrekk kreditnota 1061", "750,00 kr", "3 250,00 kr", "Å BETALE", inv.KID, "Betal nå")
	noMVA(t, text)
	savePDF(t, inv, "bry749-deduction.pdf")

	v := buildView(inv, "", "")
	if v.Summary.Stats[0].Value != formatNOK(3250) || v.Due != formatNOK(3250) || v.Total != formatNOK(4000) {
		t.Errorf("view = summary %q due %q total %q, want the net 3250 to pay and the total 4000",
			v.Summary.Stats[0].Value, v.Due, v.Total)
	}
}

// Credit that covers the whole faktura leaves nothing to pay and no
// payment details or QR code.
func TestGeneratePDFCreditCoveringAllAsksForNothing(t *testing.T) {
	inv := baseInvoice()
	inv.PayURL = "https://eksempelbatlag.example/betal/0123456789abcdef"
	inv.AppliedCredits = []AppliedCredit{{CreditNoteNumber: 1061, Amount: 3000}}
	text := render(t, inv)
	wantText(t, text, "Kreditnotaen dekker hele fakturaen", "Fratrekk kreditnota 1061")
	unwantedText(t, text, "TIL KONTO", inv.KID, "Betal nå", "Forfallsdato")
	if showsQR(inv) {
		t.Error("a faktura covered by credit shows the QR code")
	}
}
