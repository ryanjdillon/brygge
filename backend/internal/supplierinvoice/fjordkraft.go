package supplierinvoice

import (
	"regexp"
	"strings"
	"time"
)

// fjordkraftParser reads Fjordkraft Bedrift's power invoice ("Strøm og
// nettleie"). The layout, as the text layer gives it (columns are two or
// more spaces apart; the numbers here are made up):
//
//	Fakturadato: 05.03.2026
//	Fakturanummer: 9900000000042
//	KID-nummer  Kontonummer  Trekkdato  Beløp kr
//	990000000004217  0000.00.00000  20.03.2026  2 455,60
//	...
//	Målepunkt ID: ...  - Forbruk: 1235 kWh  - ...
//	Sum inkl. mva  2 455,60
//	Din strømpris  01.02.26 - 01.03.26  1 234,75 kWh  116,10 øre/kWh  25 %  1 433,55
//
// With AvtaleGiro the due date column is "Trekkdato"; without it is
// "Forfallsdato". The line periods end on the first day after the usage
// (01.02.26 - 01.03.26 is February, "28 dager"), so the stored period ends
// the day before. The invoice also lists the grid company's own invoice
// ("Nettleie fra <grid company>  Fakturanummer <n>", no colon); that number
// is not the invoice number.
type fjordkraftParser struct{}

func (fjordkraftParser) Key() string              { return "fjordkraft" }
func (fjordkraftParser) Name() string             { return "Fjordkraft" }
func (fjordkraftParser) SuggestedAccount() string { return "6300" }

func (fjordkraftParser) Detect(text string) bool {
	l := strings.ToLower(text)
	return strings.Contains(l, "fjordkraft as") && strings.Contains(l, "fakturanummer:")
}

var (
	fkInvoiceNumber = regexp.MustCompile(`Fakturanummer:\s*(\d{4,40})`)
	fkInvoiceDate   = regexp.MustCompile(`Fakturadato:\s*(\d{2}\.\d{2}\.\d{4})`)
	fkTotal         = regexp.MustCompile(`(?m)^Sum inkl\. mva\s{2,}(\d[\d ]*,\d{2})\s*$`)
	fkUsage         = regexp.MustCompile(`Forbruk:\s*(\d[\d ]*(?:,\d+)?)\s*kWh`)
	fkEnergyLine    = regexp.MustCompile(`(?m)^Din strømpris\s{2,}(\d{2}\.\d{2}\.\d{2}) - (\d{2}\.\d{2}\.\d{2})\s{2,}(\d[\d ]*(?:,\d+)?) kWh\s`)
	fkLinePeriod    = regexp.MustCompile(`(\d{2}\.\d{2}\.\d{2}) - (\d{2}\.\d{2}\.\d{2})`)
)

func (fjordkraftParser) Parse(text string) Fields {
	var f Fields
	if m := fkInvoiceNumber.FindStringSubmatch(text); m != nil {
		f.InvoiceNumber = m[1]
	}
	if m := fkInvoiceDate.FindStringSubmatch(text); m != nil {
		f.InvoiceDate = parseDateNO(m[1])
	}
	parsePaymentRow(text, &f)
	if f.Amount == nil {
		// The first "Sum inkl. mva" is the summary on page 1, which holds
		// the fees too; the one on page 2 is power and grid only.
		if m := fkTotal.FindStringSubmatch(text); m != nil {
			f.Amount = parseNOK(m[1])
		}
	}

	f.KWh = fkKWh(text)
	f.PeriodFrom, f.PeriodTo = fkPeriod(text)
	return f
}

// fkKWh is the energy lines' kWh (two decimals); a price change in the
// month splits it over several lines. The summary's whole "Forbruk" is the
// fallback.
func fkKWh(text string) *float64 {
	var kwh float64
	for _, m := range fkEnergyLine.FindAllStringSubmatch(text, -1) {
		if v := parseNOK(m[3]); v != nil {
			kwh += *v
		}
	}
	if kwh == 0 {
		if m := fkUsage.FindStringSubmatch(text); m != nil {
			if v := parseNOK(m[1]); v != nil {
				kwh = *v
			}
		}
	}
	if kwh <= 0 {
		return nil
	}
	k := roundTo(kwh, 3)
	return &k
}

// fkPeriod is the usage period: the earliest start and the latest end of
// the invoice's lines, the end made inclusive.
func fkPeriod(text string) (from, to *time.Time) {
	for _, m := range fkLinePeriod.FindAllStringSubmatch(text, -1) {
		a, b := parseDateNO(m[1]), parseDateNO(m[2])
		if a == nil || b == nil || b.Before(*a) {
			continue
		}
		if from == nil || a.Before(*from) {
			from = a
		}
		if to == nil || b.After(*to) {
			to = b
		}
	}
	if from == nil || to == nil {
		return nil, nil
	}
	end := to.AddDate(0, 0, -1)
	if end.Before(*from) {
		end = *from
	}
	return from, &end
}

// parsePaymentRow reads the payment table: a header line naming the
// columns (KID, due date, amount) and the values on the next line.
func parsePaymentRow(text string, f *Fields) {
	lines := strings.Split(text, "\n")
	for i := 0; i+1 < len(lines); i++ {
		head := columns(lines[i])
		if len(head) < 3 || !strings.HasPrefix(strings.ToLower(head[0]), "kid") {
			continue
		}
		vals := columns(lines[i+1])
		if len(vals) != len(head) {
			continue
		}
		for j, h := range head {
			switch h = strings.ToLower(h); {
			case strings.HasPrefix(h, "kid"):
				if kid, err := NormalizeKID(vals[j]); err == nil {
					f.KID = kid
				}
			case h == "trekkdato" || h == "forfallsdato" || h == "forfall":
				f.DueDate = parseDateNO(vals[j])
			case strings.HasPrefix(h, "beløp"):
				f.Amount = parseNOK(vals[j])
			}
		}
		return
	}
}

var columnSep = regexp.MustCompile(`\s{2,}`)

func columns(line string) []string {
	line = strings.TrimSpace(line)
	if line == "" {
		return nil
	}
	return columnSep.Split(line, -1)
}
