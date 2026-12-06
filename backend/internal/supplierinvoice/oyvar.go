package supplierinvoice

import "regexp"

// oyvarParser reads ØyVAR AS's invoice for water, sewage and waste (the
// text layer is in a Form XObject, which formGlyphs reads). The layout, as
// the text layer gives it (the numbers here are made up):
//
//	Faktura  3000000
//	Dato:  05.05.2026
//	Forfallsdato:  19.05.2026
//	1400  Vatn - Abonnement fast  01.05.26-31.05.26  1,00  stk  749,00 ...
//	Fakturasum  1 625,20
//	Kundeidentifikasjon (KID):  Bankkonto:  Fakturabeløp:  Valuta:
//	40000000000001  00000000000  1 625,20  NOK
//	ØyVAR AS  985345899MVA
//
// KID and amount come from the payment table; the amount falls back to
// "Fakturasum". The usage period is the earliest start to the latest end of
// the lines that have a "from-to" range (both ends inclusive); a line with
// one date (a weighing) is not a period.
type oyvarParser struct{}

func (oyvarParser) Key() string  { return "oyvar" }
func (oyvarParser) Name() string { return "ØyVAR" }

// SuggestedAccount is 7790 Andre driftskostnader: the chart has no account
// for water, sewage and waste.
func (oyvarParser) SuggestedAccount() string { return "7790" }

const oyvarOrgNr = "985345899"

var (
	oyvarHeader = regexp.MustCompile(`^Kundeidentifikasjon \(KID\):`)
	oyvarNumber = regexp.MustCompile(`(?m)^Faktura\s{2,}(\d+)\s*$`)
	oyvarDate   = regexp.MustCompile(`(?m)^Dato:\s+(\d{2}\.\d{2}\.\d{4})`)
	oyvarDue    = regexp.MustCompile(`(?m)^Forfallsdato:\s+(\d{2}\.\d{2}\.\d{4})`)
	oyvarSum    = regexp.MustCompile(`(?m)^Fakturasum\s{2,}(` + nokAmount + `)\s*$`)
	oyvarPeriod = regexp.MustCompile(`(\d{2}\.\d{2}\.\d{2,4})-(\d{2}\.\d{2}\.\d{2,4})`)
)

func (oyvarParser) Detect(text string) bool {
	return hasOrgNr(text, oyvarOrgNr) && containsFold(text, "ØyVAR") && oyvarNumber.MatchString(text)
}

func (oyvarParser) Parse(text string) Fields {
	f := Fields{
		InvoiceNumber: group(oyvarNumber, text),
		InvoiceDate:   dateGroup(oyvarDate, text),
		DueDate:       dateGroup(oyvarDue, text),
	}
	if head, vals, ok := tableRow(text, oyvarHeader); ok && len(head) >= 3 {
		f.KID = cleanKID(vals[0])
		f.Amount = parseNOK(vals[2])
	}
	if f.Amount == nil {
		f.Amount = amountGroup(oyvarSum, text)
	}
	f.PeriodFrom, f.PeriodTo = periodSpan(oyvarPeriod, text)
	return f
}
