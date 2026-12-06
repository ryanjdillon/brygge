package supplierinvoice

import "time"

// Fields are what a parser read from an invoice's text. A nil or empty
// field was not found; the invoice then waits for manual entry.
type Fields struct {
	InvoiceNumber string
	KID           string
	InvoiceDate   *time.Time
	DueDate       *time.Time
	PeriodFrom    *time.Time
	PeriodTo      *time.Time
	Amount        *float64
	KWh           *float64
}

// Parser reads one supplier's invoice layout.
type Parser interface {
	// Key is stored on the supplier and the invoice ("fjordkraft").
	Key() string
	// Name is the supplier's display name, used when the club has no
	// supplier for this parser yet.
	Name() string
	// SuggestedAccount is the expense account a new supplier gets when the
	// club's chart has it ("" for none).
	SuggestedAccount() string
	// Detect reports whether the text is this supplier's invoice.
	Detect(text string) bool
	// Parse reads the fields. It returns what it found, even when some are
	// missing.
	Parse(text string) Fields
}

// Parsers are the parsers an upload tries, in order. The first that
// detects the text parses it.
var Parsers = []Parser{
	fjordkraftParser{},
	teliaParser{},
	trygParser{},
	norengrosParser{},
	knappenSjoParser{},
	oyvarParser{},
}

// detect returns the first parser that recognises text, or nil.
func detect(text string) Parser {
	for _, p := range Parsers {
		if p.Detect(text) {
			return p
		}
	}
	return nil
}
