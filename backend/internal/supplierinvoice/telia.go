package supplierinvoice

import "regexp"

// teliaParser reads Telia's mobile invoice ("FAKTURA"). The text has no
// "Telia" in it, so the parser recognises the supplier by its org.nr
// (981 929 055, Telia Norge AS) and the label "Kundenummer/KID". The
// layout, as the text layer gives it (the numbers here are made up):
//
//	Foretaksregisteret:  NO 981 929 055  MVA
//	Fakturadato:  02.05.26
//	Fakturanummer:  INV0000000001
//	Kundenummer/KID:  400000001
//	Betalingsfrist:  Til konto:  KID:  Å betale (NOK):
//	02.06.26  0000 00 00000  400000001  401,50
//
// The KID is the customer number, so it is the same on every invoice; the
// invoice number tells the invoices apart. A missing payment table falls
// back to the "Å betale" line. Dates have two-digit years. The invoice has
// no usage period.
type teliaParser struct{}

func (teliaParser) Key() string  { return "telia" }
func (teliaParser) Name() string { return "Telia" }

// SuggestedAccount is 6800 Telefon og internett.
func (teliaParser) SuggestedAccount() string { return "6800" }

const teliaOrgNr = "981929055"

var (
	teliaHeader  = regexp.MustCompile(`^Betalingsfrist:?\s{2,}Til konto`)
	teliaNumber  = regexp.MustCompile(`(?m)^Fakturanummer:\s+(INV\d+)\s*$`)
	teliaDate    = regexp.MustCompile(`(?m)^Fakturadato:\s+(\d{2}\.\d{2}\.\d{2,4})\s*$`)
	teliaKID     = regexp.MustCompile(`(?m)^Kundenummer/KID:\s+(\d+)\s*$`)
	teliaPayable = regexp.MustCompile(`(?m)^Å betale\s{2,}(` + nokAmount + `)\s*$`)
)

func (teliaParser) Detect(text string) bool {
	return hasOrgNr(text, teliaOrgNr) && containsFold(text, "Kundenummer/KID") && teliaNumber.MatchString(text)
}

func (teliaParser) Parse(text string) Fields {
	f := Fields{
		InvoiceNumber: group(teliaNumber, text),
		InvoiceDate:   dateGroup(teliaDate, text),
		KID:           cleanKID(group(teliaKID, text)),
	}
	if head, vals, ok := tableRow(text, teliaHeader); ok && len(head) == 4 {
		f.DueDate = parseDateNO(vals[0])
		if kid := cleanKID(vals[2]); kid != "" {
			f.KID = kid
		}
		f.Amount = parseNOK(vals[3])
	}
	if f.Amount == nil {
		f.Amount = amountGroup(teliaPayable, text)
	}
	return f
}
