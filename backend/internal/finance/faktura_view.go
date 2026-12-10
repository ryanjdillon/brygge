package finance

import (
	"math"
	"strconv"
	"strings"
)

// fakturaView is data.json for faktura.typ: every value formatted, every
// label in Norwegian. The template only lays it out.
type fakturaView struct {
	Accent        string      `json:"accent"`
	Logo          string      `json:"logo,omitempty"` // file name in the compile root
	QR            *viewQR     `json:"qr,omitempty"`
	Title         string      `json:"title"`
	Number        string      `json:"number"`
	Seller        viewSeller  `json:"seller"`
	ReturnAddress string      `json:"return_address"`
	Footer        []string    `json:"footer"`
	Buyer         viewBuyer   `json:"buyer"`
	Facts         []viewFact  `json:"facts"`
	Summary       viewSummary `json:"summary"`
	Lines         []viewLine  `json:"lines"`
	TotalLabel    string      `json:"total_label"`
	Total         string      `json:"total"`
	Closing       string      `json:"closing,omitempty"`
}

type viewSeller struct {
	Name  string   `json:"name"`
	Lines []string `json:"lines"`
}

type viewBuyer struct {
	Name  string   `json:"name"`
	Lines []string `json:"lines"`
}

type viewFact struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Mono  bool   `json:"mono,omitempty"`
}

type viewLine struct {
	Description string `json:"description"`
	Sub         string `json:"sub,omitempty"`
	Qty         string `json:"qty"`
	Unit        string `json:"unit"`
	Amount      string `json:"amount"`
}

type viewKIDNote struct {
	Title string `json:"title"`
	Text  string `json:"text"`
}

type viewSummary struct {
	Stats   []viewFact   `json:"stats"`
	Message string       `json:"message,omitempty"`
	KIDNote *viewKIDNote `json:"kid_note,omitempty"`
}

type viewQR struct {
	File  string `json:"file"`
	Label string `json:"label"`
	Hint  string `json:"hint"`
}

// docKind is what the document asks of the recipient.
type docKind int

const (
	kindPayable    docKind = iota // an ordinary faktura: pay this
	kindCreditNote                // a kreditnota: nothing to pay
	kindZero                      // a faktura that nets to zero: nothing to pay
	kindSettled                   // a faktura already paid on issue
)

// invoiceTotal is the sum of the lines.
func invoiceTotal(inv Invoice) float64 {
	var total float64
	for _, l := range inv.Lines {
		total += float64(l.Quantity) * l.UnitPrice
	}
	return total
}

// kindOf decides the document kind. A negative total is a credit note
// whether or not the caller said so, so a caller that forgets the flag can
// never print "Å betale −X kr".
func kindOf(inv Invoice, total float64) docKind {
	switch {
	case inv.CreditNote || roundOre(total) < 0:
		return kindCreditNote
	case roundOre(total) == 0:
		return kindZero
	case inv.Settled:
		return kindSettled
	default:
		return kindPayable
	}
}

// showsQR reports whether the document prints the Betal nå QR code: only a
// faktura that asks for payment, and only when the caller passed a pay link.
func showsQR(inv Invoice) bool {
	return inv.PayURL != "" && kindOf(inv, invoiceTotal(inv)) == kindPayable
}

func nonEmpty(xs ...string) []string {
	out := make([]string, 0, len(xs))
	for _, x := range xs {
		if strings.TrimSpace(x) != "" {
			out = append(out, x)
		}
	}
	return out
}

// buildBuyer is the window field: an organisation's name, "Att:", org
// number and address, or the member's name and address, one line each.
func buildBuyer(inv Invoice) viewBuyer {
	b := viewBuyer{Name: inv.MemberName, Lines: nonEmpty(inv.MemberAddress...)}
	if o := inv.OrgRecipient; o != nil {
		var lines []string
		if o.ContactPerson != "" {
			lines = append(lines, "Att: "+o.ContactPerson)
		}
		if o.OrgNumber != "" {
			lines = append(lines, "Org.nr. "+o.OrgNumber)
		}
		b = viewBuyer{Name: o.Name, Lines: append(lines, nonEmpty(o.Address...)...)}
	}
	if b.Lines == nil {
		b.Lines = []string{}
	}
	return b
}

func buildLines(lines []InvoiceLine) []viewLine {
	out := make([]viewLine, 0, len(lines))
	for _, l := range lines {
		out = append(out, viewLine{
			Description: l.Description,
			Sub:         l.SubDescription,
			Qty:         strconv.Itoa(l.Quantity),
			Unit:        formatNOK(l.UnitPrice),
			Amount:      formatNOK(float64(l.Quantity) * l.UnitPrice),
		})
	}
	return out
}

// buildView maps an Invoice to the template's data. logoFile and qrFile are
// the names of those files in the compile root ("" = none).
func buildView(inv Invoice, logoFile, qrFile string) fakturaView {
	total := invoiceTotal(inv)
	kind := kindOf(inv, total)

	v := fakturaView{
		Accent: DefaultAccentColor,
		Logo:   logoFile,
		Number: strconv.Itoa(inv.InvoiceNumber),
		Total:  formatNOK(total),
	}
	if c, ok := NormalizeAccentColor(inv.AccentColor); ok {
		v.Accent = c
	}

	orgNr := ""
	if inv.OrgNumber != "" {
		orgNr = "Org.nr. " + inv.OrgNumber
	}
	v.Seller = viewSeller{Name: inv.ClubName, Lines: nonEmpty(orgNr, inv.ClubAddress)}
	if inv.ClubAddress != "" {
		v.ReturnAddress = inv.ClubName + ", " + inv.ClubAddress
	}
	v.Footer = nonEmpty(inv.ClubName, orgNr, inv.ClubAddress, inv.Website, inv.TreasurerEmail)

	v.Buyer = buildBuyer(inv)
	v.Lines = buildLines(inv.Lines)

	issue := viewFact{Label: "Fakturadato", Value: formatDate(inv.IssueDate)}
	switch kind {
	case kindCreditNote:
		v.Title = "Kreditnota"
		v.Facts = []viewFact{{Label: "Kreditnotadato", Value: formatDate(inv.IssueDate)}}
		if inv.CreditsInvoiceNumber > 0 {
			v.Facts = append(v.Facts, viewFact{Label: "Krediterer faktura", Value: strconv.Itoa(inv.CreditsInvoiceNumber)})
		}
		v.Summary.Stats = []viewFact{{Label: "Kreditert beløp", Value: formatNOK(math.Abs(total))}}
		v.Summary.Message = "Ingen betaling kreves."
		if inv.CardRefund {
			v.Summary.Message += " Beløpet refunderes til kortet som ble brukt ved betalingen."
		}
		v.TotalLabel = "Sum kreditert"
	case kindZero:
		v.Title = "Faktura"
		v.Facts = []viewFact{issue}
		v.Summary.Stats = []viewFact{{Label: "Å betale", Value: formatNOK(0)}}
		v.Summary.Message = "Ingen betaling. Fakturaen er fullt fritatt og er kun til orientering."
		v.TotalLabel = "Sum"
	case kindSettled:
		v.Title = "Faktura"
		v.Facts = []viewFact{issue}
		v.Summary.Stats = []viewFact{{Label: "Status", Value: "Betalt"}, {Label: "Beløp", Value: formatNOK(total)}}
		v.Summary.Message = "Ingen betaling kreves. Fakturaen er allerede betalt."
		v.TotalLabel = "Sum"
	default:
		v.Title = "Faktura"
		v.Facts = []viewFact{issue, {Label: "Forfallsdato", Value: formatDate(inv.DueDate)}}
		v.Summary.Stats = []viewFact{
			{Label: "Å betale", Value: formatNOK(total)},
			{Label: "Forfallsdato", Value: formatDate(inv.DueDate)},
		}
		if inv.BankAccount != "" {
			v.Summary.Stats = append(v.Summary.Stats, viewFact{Label: "Til konto", Value: inv.BankAccount, Mono: true})
		}
		if inv.KID != "" {
			v.Summary.Stats = append(v.Summary.Stats, viewFact{Label: "KID", Value: inv.KID, Mono: true})
			v.Summary.KIDNote = &viewKIDNote{Title: KIDFallbackTitle, Text: KIDFallbackText(inv.InvoiceNumber)}
		}
		v.TotalLabel = "Å betale"
		if qrFile != "" {
			v.QR = &viewQR{File: qrFile, Label: "Betal nå", Hint: "Skann for å betale på nett"}
		}
	}
	if inv.OrgRecipient != nil && inv.OrgRecipient.TheirRef != "" {
		v.Facts = append(v.Facts, viewFact{Label: "Deres ref.", Value: inv.OrgRecipient.TheirRef})
	}
	if inv.TreasurerEmail != "" {
		noun := "fakturaen"
		if kind == kindCreditNote {
			noun = "kreditnotaen"
		}
		v.Closing = "Spørsmål om " + noun + "? Skriv til kasserer på " + inv.TreasurerEmail + "."
	}
	return v
}
