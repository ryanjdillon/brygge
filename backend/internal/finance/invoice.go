package finance

import (
	"context"
	"math"
	"time"
)

// Invoice holds all data needed to generate a Norwegian faktura PDF.
type Invoice struct {
	// Seller
	ClubName       string
	OrgNumber      string
	ClubAddress    string
	Website        string
	TreasurerEmail string
	// Logos are the club's logos in order of preference: the website SVG
	// first, then the faktura PNG or JPEG. GeneratePDF prints the first one
	// Typst can read, and no logo when none can be read, so a bad upload
	// never blocks a faktura. Empty = no logo.
	Logos []Logo
	// AccentColor is the club's faktura accent as "#rrggbb". Empty or
	// invalid = DefaultAccentColor.
	AccentColor string

	// Buyer (private). When OrgRecipient is non-nil the PDF prints the
	// organisation block in place of the member's name and address.
	MemberName string
	// MemberAddress is the postal address as lines ("Sjøveien 4",
	// "5003 Bergen"). Empty lines are dropped; see AddressLines.
	MemberAddress []string

	// OrgRecipient, when set, addresses the faktura to an external
	// organisation (frivillig org or bedrift). The contact person prints as
	// "Att: <name>" under the org name; TheirRef prints as "Deres ref.".
	OrgRecipient *OrgRecipient

	// Invoice details
	InvoiceNumber int
	IssueDate     time.Time
	DueDate       time.Time
	KID           string
	BankAccount   string

	// PayURL, when set, prints a QR code to the faktura's Betal nå page
	// (/betal/{token}). The caller sets it only when the faktura may be paid
	// online (within the club's online_max_amount, a provider configured).
	// A credit note, a settled faktura and one that nets to zero never print
	// it, whatever the caller passes.
	PayURL string

	// CreditNote renders the document as a Kreditnota: it asks nothing of the
	// recipient, so there is no account number, KID, due date or "amount to
	// pay", and its amount is shown as the credited amount. A credit note
	// shares the faktura number series, so InvoiceNumber is its number.
	// Callers set it for a document with a negative total; GeneratePDF also
	// treats any negative total as a credit note.
	CreditNote bool
	// CreditsInvoiceNumber, for a CreditNote, is the number of the faktura it
	// credits; it prints as "Krediterer faktura N". 0 = not linked.
	CreditsInvoiceNumber int
	// CardRefund, for a CreditNote, says the amount is refunded to the card
	// the payer paid with. Set only for a credit note a card refund issued.
	CardRefund bool
	// Settled marks a faktura that is already paid when it is issued: the
	// replacement a failed card refund issues, settled by the money that came
	// back. It keeps the heading and the number and date rows but carries no
	// payment details (account number, KID, due date, "amount to pay") and
	// says "Betalt" instead, so the payer is not asked to pay it twice. It is
	// never inferred from a payment: an ordinary faktura that has been paid
	// still prints how to pay when a copy is sent. A credit note or a faktura
	// that nets to zero is rendered as such whether or not it is set.
	Settled bool

	// AppliedCredits are credit notes whose credit is deducted from this
	// faktura (BRY-749), oldest first. The lines and "Sum" keep the full
	// prices; under them each credit is a "Fratrekk kreditnota NN" row and
	// "Å betale" is the net, which the summary, KID and QR code ask for. A
	// credit note ignores them.
	AppliedCredits []AppliedCredit

	// Line items
	Lines []InvoiceLine
}

// AppliedCredit is credit from one credit note deducted from a faktura.
type AppliedCredit struct {
	CreditNoteNumber int
	Amount           float64 // kr, positive
}

// Logo is one club logo: SVG, PNG or JPEG bytes and their MIME type.
type Logo struct {
	Data []byte
	MIME string
}

type OrgRecipient struct {
	Name      string
	OrgNumber string
	// Address is the organisation's postal address as lines; see
	// SplitAddress for the free-text recipient address.
	Address       []string
	ContactPerson string
	TheirRef      string
}

type InvoiceLine struct {
	Description    string
	SubDescription string
	Quantity       int
	UnitPrice      float64
}

// GeneratePDF renders a Norwegian faktura or kreditnota as an A4 PDF/A-2b and
// returns the bytes. It runs the Typst CLI (see render.go) under ctx, with a
// time limit per attempt; the result for the same input and the same Typst
// and fonts is the same bytes. Callers render after the faktura is committed,
// never inside the numbering transaction (see invariants.md).
func GeneratePDF(ctx context.Context, inv Invoice) ([]byte, error) {
	return renderFaktura(ctx, inv)
}

// roundOre rounds to whole øre so float noise from summing lines can't make
// a fully exempt faktura look like it owes 0.0000001 kr.
func roundOre(v float64) float64 {
	return math.Round(v*100) / 100
}
