package supplierinvoice

import "regexp"

// trygParser reads Tryg Forsikring's premium invoice ("Faktura" with a
// "Terminvarsel" summary; one invoice per instalment). The "Org nr" in the
// text is the customer's, not Tryg's, so the parser recognises the supplier
// by the return address "Retur: Tryg Forsikring" and the label
// "KID-nummer". The layout, as the text layer gives it (the numbers here
// are made up):
//
//	Faktura
//	Sum å betale  3.500,00 kr  Fakturadato  26.06.2026
//	Fakturanummer  350000000001
//	Betalingsfrist  03.08.2026  Betalingstermin  4 av 12
//	KID-nummer  394300000000000000001
//	...
//	Produkter  Periode  Beløp i kroner
//	Brannforsikring Eksempelveien 1  01.08.26 - 31.08.26  1.303,92
//
// Amounts group thousands with a dot. The usage period is the earliest
// start to the latest end of the product lines (both ends inclusive).
//
// A reminder ("1. Purring") is not an invoice: it has its own invoice
// number, repeats the amount of the earlier invoice (its number is in
// "Tidligere varslet beløp faktura nr") and adds a late fee and interest.
// Detect refuses it, so a reminder PDF is stored for manual entry and is
// never booked a second time as a new invoice. The bank row that pays a
// reminder is booked in Tildel.
type trygParser struct{}

func (trygParser) Key() string  { return "tryg" }
func (trygParser) Name() string { return "Tryg" }

// SuggestedAccount is 6500 Forsikring.
func (trygParser) SuggestedAccount() string { return "6500" }

var (
	trygReminder = regexp.MustCompile(`(?mi)^\s*(?:\d+\.\s*)?(?:purring|påminnelse|inkassovarsel)\s*$`)
	trygNumber   = regexp.MustCompile(`(?m)^Fakturanummer:?\s+(\d+)\s*$`)
	trygDate     = regexp.MustCompile(`Fakturadato:?\s+(\d{2}\.\d{2}\.\d{4})`)
	trygDue      = regexp.MustCompile(`(?m)^Betalingsfrist:?\s+(\d{2}\.\d{2}\.\d{4})`)
	trygAmount   = regexp.MustCompile(`(?m)^Sum å betale\s+(` + nokAmount + `)\s*kr`)
	trygKID      = regexp.MustCompile(`(?m)^KID-nummer:?\s+(\d+)`)
	trygPeriod   = regexp.MustCompile(`(\d{2}\.\d{2}\.\d{2}) - (\d{2}\.\d{2}\.\d{2})`)
)

func (trygParser) Detect(text string) bool {
	return containsFold(text, "Tryg Forsikring") && trygNumber.MatchString(text) &&
		containsFold(text, "KID-nummer") && !trygReminder.MatchString(text)
}

func (trygParser) Parse(text string) Fields {
	f := Fields{
		InvoiceNumber: group(trygNumber, text),
		InvoiceDate:   dateGroup(trygDate, text),
		DueDate:       dateGroup(trygDue, text),
		Amount:        amountGroup(trygAmount, text),
		KID:           cleanKID(group(trygKID, text)),
	}
	f.PeriodFrom, f.PeriodTo = periodSpan(trygPeriod, text)
	return f
}
