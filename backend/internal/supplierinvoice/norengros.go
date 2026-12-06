package supplierinvoice

import "regexp"

// norengrosParser reads Norengros's goods invoice (the wholesaler K J
// Brusdal AS; "Faktura" with the "Betalingsinformasjon" box). The labels of
// the box share a line with the address on the left. The layout, as the
// text layer gives it (the numbers here are made up):
//
//	Klokkarvik Båtlag  Fakturanummer  9000000001
//	Skuleneset 3  Fakturadato  21.08.2026
//	Totalbeløp  451,78
//	MVA-reg.nr.  NO 948 617 919 MVA
//	KID  90000000012
//	Forfallsdato  04.09.2026
//
// The KID is the invoice number and a check digit. When the check digit is
// 10 the invoice prints "-" for it ("9000000001-"); a KID holds digits only
// here, so that KID is left empty and the invoice number finds the payment.
// Amounts group thousands with a dot. The invoice has no usage period.
type norengrosParser struct{}

func (norengrosParser) Key() string  { return "norengros" }
func (norengrosParser) Name() string { return "Norengros" }

// SuggestedAccount is 6600 Kontorrekvisita: the chart has no cleaning or
// consumables account, and the goods are paper and similar supplies.
func (norengrosParser) SuggestedAccount() string { return "6600" }

const norengrosOrgNr = "948617919"

var (
	norengrosNumber = regexp.MustCompile(`(?m)Fakturanummer\s{2,}(\d+)\s*$`)
	norengrosDate   = regexp.MustCompile(`(?m)Fakturadato\s{2,}(\d{2}\.\d{2}\.\d{4})\s*$`)
	norengrosDue    = regexp.MustCompile(`(?m)^Forfallsdato\s{2,}(\d{2}\.\d{2}\.\d{4})\s*$`)
	norengrosAmount = regexp.MustCompile(`(?m)^Totalbeløp\s{2,}(` + nokAmount + `)\s*$`)
	norengrosTotal  = regexp.MustCompile(`(?m)^Totalbeløp inkl\. MVA\s{2,}(` + nokAmount + `)\s*$`)
	norengrosKID    = regexp.MustCompile(`(?m)^KID\s{2,}([\d-]+)\s*$`)
)

func (norengrosParser) Detect(text string) bool {
	return hasOrgNr(text, norengrosOrgNr) && containsFold(text, "norengros") && norengrosNumber.MatchString(text)
}

func (norengrosParser) Parse(text string) Fields {
	f := Fields{
		InvoiceNumber: group(norengrosNumber, text),
		InvoiceDate:   dateGroup(norengrosDate, text),
		DueDate:       dateGroup(norengrosDue, text),
		Amount:        amountGroup(norengrosAmount, text),
		KID:           cleanKID(group(norengrosKID, text)),
	}
	if f.Amount == nil {
		f.Amount = amountGroup(norengrosTotal, text)
	}
	return f
}
