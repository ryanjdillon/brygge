// Command fakturatypst renders the BRY-738 design-spike faktura samples with
// the Typst CLI. Spike code only: nothing in the API imports it.
//
//	TYPST=/path/to/typst FONTS=/dir/with/Inter.ttc go run ./spike/fakturatypst OUTDIR
//
// It shows the intended production shape: Go maps a finance.Invoice to a
// small view model with every amount and date already formatted, writes the
// template, data.json and the logo into a private temp root, and runs
// `typst compile` with a timeout, no system fonts and a fixed timestamp.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/brygge-klubb/brygge/internal/finance"
)

//go:embed faktura.typ
var template []byte

//go:embed anchor.svg
var placeholderLogo []byte

type fact struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Mono  bool   `json:"mono,omitempty"`
}

type line struct {
	Description string `json:"description"`
	Sub         string `json:"sub,omitempty"`
	Qty         string `json:"qty"`
	Unit        string `json:"unit"`
	Amount      string `json:"amount"`
}

type kidNote struct {
	Title string `json:"title"`
	Text  string `json:"text"`
}

type summary struct {
	Stats   []fact   `json:"stats"`
	Message string   `json:"message,omitempty"`
	KIDNote *kidNote `json:"kid_note,omitempty"`
}

type view struct {
	Accent string `json:"accent"`
	Logo   string `json:"logo,omitempty"`
	Title  string `json:"title"`
	Number string `json:"number"`
	Seller struct {
		Name        string `json:"name"`
		OrgNumber   string `json:"org_number"`
		AddressLine string `json:"address_line"`
		Website     string `json:"website,omitempty"`
		Email       string `json:"email,omitempty"`
	} `json:"seller"`
	Buyer struct {
		Name  string   `json:"name"`
		Lines []string `json:"lines"`
	} `json:"buyer"`
	Facts      []fact  `json:"facts"`
	Summary    summary `json:"summary"`
	Lines      []line  `json:"lines"`
	TotalLabel string  `json:"total_label"`
	Total      string  `json:"total"`
	Closing    string  `json:"closing,omitempty"`
}

// spikeCase is a finance.Invoice plus the fields the redesign adds.
type spikeCase struct {
	name         string
	inv          finance.Invoice
	addressLines []string // street, "postnr sted": the window needs lines, not one string
	credits      int      // a credit note's original faktura number
	kidNote      bool     // the club has no KID agreement yet (BRY-689)
}

const nbsp = " "

// formatNOK renders 3000 as "3 000,00 kr" (no-break spaces) and a negative
// amount with a real minus sign.
func formatNOK(v float64) string {
	ore := int64(math.Round(math.Abs(v) * 100))
	kr, rest := ore/100, ore%100
	digits := fmt.Sprintf("%d", kr)
	var b strings.Builder
	for i, c := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b.WriteString(nbsp)
		}
		b.WriteRune(c)
	}
	sign := ""
	if v < 0 && ore != 0 {
		sign = "−"
	}
	return fmt.Sprintf("%s%s,%02d%skr", sign, b.String(), rest, nbsp)
}

func date(t time.Time) string { return t.Format("02.01.2006") }

func toView(c spikeCase) view {
	inv := c.inv
	var v view
	v.Accent = "#0e7c7b"
	v.Logo = "logo.svg"
	v.Number = fmt.Sprintf("%d", inv.InvoiceNumber)
	v.Seller.Name, v.Seller.OrgNumber, v.Seller.AddressLine = inv.ClubName, inv.OrgNumber, inv.ClubAddress
	v.Seller.Website, v.Seller.Email = inv.Website, inv.TreasurerEmail
	v.Buyer.Name, v.Buyer.Lines = inv.MemberName, c.addressLines

	var total float64
	for _, l := range inv.Lines {
		lt := float64(l.Quantity) * l.UnitPrice
		total += lt
		v.Lines = append(v.Lines, line{
			Description: l.Description, Sub: l.SubDescription,
			Qty: fmt.Sprintf("%d", l.Quantity), Unit: formatNOK(l.UnitPrice), Amount: formatNOK(lt),
		})
	}
	credit := inv.CreditNote || math.Round(total*100) < 0

	if credit {
		v.Title = "Kreditnota"
		v.Facts = []fact{{Label: "Kreditnotadato", Value: date(inv.IssueDate)}}
		if c.credits > 0 {
			v.Facts = append(v.Facts, fact{Label: "Krediterer faktura", Value: fmt.Sprintf("%d", c.credits)})
		}
		v.Summary.Stats = []fact{{Label: "Kreditert beløp", Value: formatNOK(math.Abs(total))}}
		v.Summary.Message = "Ingen betaling kreves."
		if inv.CardRefund {
			v.Summary.Message += " Beløpet refunderes til kortet som ble brukt ved betalingen."
		}
		v.TotalLabel = "Sum kreditert"
	} else {
		v.Title = "Faktura"
		v.Facts = []fact{
			{Label: "Fakturadato", Value: date(inv.IssueDate)},
			{Label: "Forfallsdato", Value: date(inv.DueDate)},
		}
		v.Summary.Stats = []fact{
			{Label: "Å betale", Value: formatNOK(total)},
			{Label: "Forfallsdato", Value: date(inv.DueDate)},
			{Label: "Til konto", Value: inv.BankAccount, Mono: true},
			{Label: "KID", Value: inv.KID, Mono: true},
		}
		if c.kidNote {
			v.Summary.KIDNote = &kidNote{Title: finance.KIDFallbackTitle, Text: finance.KIDFallbackText(inv.InvoiceNumber)}
		}
		v.TotalLabel = "Å betale"
	}
	if inv.OrgRecipient != nil && inv.OrgRecipient.TheirRef != "" {
		v.Facts = append(v.Facts, fact{Label: "Deres ref.", Value: inv.OrgRecipient.TheirRef})
	}
	v.Total = formatNOK(total)
	if inv.TreasurerEmail != "" {
		v.Closing = "Spørsmål om " + strings.ToLower(v.Title) + "en? Skriv til kasserer på " + inv.TreasurerEmail + "."
	}
	return v
}

// render compiles one view to PDF bytes.
func render(ctx context.Context, typst, fonts string, v view, logo []byte) ([]byte, error) {
	root, err := os.MkdirTemp("", "faktura-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(root)
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	for name, b := range map[string][]byte{"faktura.typ": template, "data.json": data, "logo.svg": logo} {
		if err := os.WriteFile(filepath.Join(root, name), b, 0o600); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out := filepath.Join(root, "out.pdf")
	cmd := exec.CommandContext(ctx, typst, "compile",
		"--root", root,
		"--ignore-system-fonts", "--font-path", fonts,
		"--creation-timestamp", "0",
		"--pdf-standard", "a-2b",
		filepath.Join(root, "faktura.typ"), out)
	if msg, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("typst: %w: %s", err, msg)
	}
	return os.ReadFile(out)
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: fakturatypst OUTDIR")
		os.Exit(2)
	}
	typst, fonts := os.Getenv("TYPST"), os.Getenv("FONTS")
	for _, c := range cases() {
		start := time.Now()
		pdf, err := render(context.Background(), typst, fonts, toView(c), placeholderLogo)
		if err != nil {
			fmt.Fprintln(os.Stderr, c.name, err)
			os.Exit(1)
		}
		path := filepath.Join(os.Args[1], c.name+".pdf")
		if err := os.WriteFile(path, pdf, 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("%s %d bytes %s\n", path, len(pdf), time.Since(start).Round(time.Millisecond))
	}
}
