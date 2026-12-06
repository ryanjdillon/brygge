package supplierinvoice

import "regexp"

// knappenSjoParser reads Knappen Sjø AS's invoice (marine work and
// materials). Page 1 is the invoice, the last block is the giro slip. The
// layout, as the text layer gives it (the numbers here are made up):
//
//	Knappen Sjø AS
//	Foretaksregisteret  882104192MVA
//	Faktura  140000
//	Fakturadato:  03.09.2026
//	Forfallsdato:  08.09.2026  Vår referanse:  Eksempel Person
//	Sum å betale:  45 000,00
//	...
//	014000001029514  45000  00  7  0000 00 00000
//
// The KID is the first number on the giro slip (the amount in kroner and
// øre follow it). The invoice has no usage period.
type knappenSjoParser struct{}

func (knappenSjoParser) Key() string  { return "knappensjo" }
func (knappenSjoParser) Name() string { return "Knappen Sjø" }

// SuggestedAccount is 6100 Vedlikehold bryggeanlegg: the invoices are work
// on the piers. The treasurer picks another account for other work.
func (knappenSjoParser) SuggestedAccount() string { return "6100" }

const knappenSjoOrgNr = "882104192"

var (
	knappenNumber = regexp.MustCompile(`(?m)^Faktura\s{2,}(\d+)\s*$`)
	knappenDate   = regexp.MustCompile(`(?m)^Fakturadato:\s+(\d{2}\.\d{2}\.\d{4})`)
	knappenDue    = regexp.MustCompile(`(?m)^Forfallsdato:\s+(\d{2}\.\d{2}\.\d{4})`)
	knappenAmount = regexp.MustCompile(`(?m)^Sum å betale:\s+(` + nokAmount + `)\s*$`)
	knappenSlip   = regexp.MustCompile(`(?m)^(\d{10,25})\s{2,}\d+\s{2,}\d{2}\s{2,}\d\s{2,}`)
)

func (knappenSjoParser) Detect(text string) bool {
	return hasOrgNr(text, knappenSjoOrgNr) && containsFold(text, "Knappen Sjø") && knappenNumber.MatchString(text)
}

func (knappenSjoParser) Parse(text string) Fields {
	return Fields{
		InvoiceNumber: group(knappenNumber, text),
		InvoiceDate:   dateGroup(knappenDate, text),
		DueDate:       dateGroup(knappenDue, text),
		Amount:        amountGroup(knappenAmount, text),
		KID:           cleanKID(group(knappenSlip, text)),
	}
}
