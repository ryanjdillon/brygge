// Package supplierinvoice keeps the invoices the club pays to its suppliers
// (BRY-730, P-BRY-97): supplier, invoice number, dates, amount, KID,
// optional kWh and the PDF. See README.md.
package supplierinvoice

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Querier is what reads need: a pool, a connection or a transaction.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Refusal codes. The handler maps each to an HTTP status; the SPA words them.
const (
	CodeNotFound         = "not_found"
	CodeSupplierNotFound = "supplier_not_found"
	CodeInvalidName      = "invalid_name"
	CodeNameTaken        = "name_taken"
	CodeInvalidAccount   = "invalid_account"
	// CodeInvalidBankAccount and CodeInvalidCounterpartMatch refuse a
	// supplier's link rule (BRY-762).
	CodeInvalidBankAccount      = "invalid_bank_account"
	CodeInvalidCounterpartMatch = "invalid_counterpart_match"
	CodeInvalidNumber           = "invalid_number"
	CodeInvalidDate             = "invalid_date"
	CodeInvalidAmount           = "invalid_amount"
	CodeInvalidKID              = "invalid_kid"
	CodeInvalidKWh              = "invalid_kwh"
	CodeInvalidPeriod           = "invalid_period"
	CodeDuplicateNumber         = "duplicate_number"
	CodeDuplicatePDF            = "duplicate_pdf"
	CodeInvoiceBooked           = "invoice_booked"
	CodeSupplierHasRecord       = "supplier_has_invoices"
	// CodeInvoiceCounted: a power billing round counts the invoice
	// (BRY-737); its amount, kWh and period cannot change, nor can it be
	// deleted.
	CodeInvoiceCounted = "invoice_counted"
)

// Error is a refused write: a code the SPA matches on and an English message.
type Error struct {
	Code    string
	Message string
	// ExistingID is the invoice a duplicate refusal points at.
	ExistingID string
}

func (e *Error) Error() string { return e.Message }

func refuse(code, msg string) error { return &Error{Code: code, Message: msg} }

// CodeOf returns the refusal code of err, or "" when err is not a refusal.
func CodeOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// Parse sources.
const (
	SourceParsed = "parsed"
	SourceManual = "manual"
)

// Statuses an invoice is listed with. They are derived, not stored.
const (
	// StatusIncomplete: a field the booking needs is missing.
	StatusIncomplete = "incomplete"
	// StatusUnmatched: complete, waiting for its bank row.
	StatusUnmatched = "unmatched"
	// StatusReference: dated in a reference year. Kept, never booked.
	StatusReference = "reference"
	// StatusBooked: a posted bilag books it.
	StatusBooked = "booked"
)

// DateLayout is the wire format of every date in this package.
const DateLayout = "2006-01-02"

const (
	nameMax   = 100
	numberMax = 40
	kidMax    = 25
	// MaxAmount caps one invoice; a larger number is a typing error.
	MaxAmount = 10_000_000
	// MaxKWh caps the kWh on one invoice.
	MaxKWh = 100_000_000
)

func isUniqueViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" &&
		(constraint == "" || pgErr.ConstraintName == constraint)
}

func isFKViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

// ParseDate parses a YYYY-MM-DD date, refusing anything else.
func ParseDate(s string) (time.Time, error) {
	d, err := time.Parse(DateLayout, strings.TrimSpace(s))
	if err != nil {
		return time.Time{}, refuse(CodeInvalidDate, "dates are YYYY-MM-DD")
	}
	return d, nil
}

func formatDatePtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.Format(DateLayout)
	return &s
}

// cleanText trims s and refuses control characters and anything over max
// runes.
func cleanText(s string, maxRunes int, code, msg string) (string, error) {
	s = strings.TrimSpace(s)
	if len([]rune(s)) > maxRunes {
		return "", refuse(code, msg)
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return "", refuse(code, msg)
		}
	}
	return s, nil
}

// NormalizeKID keeps the digits of a KID; anything else in it is refused.
// Spaces are dropped, as PDFs print a KID in groups.
func NormalizeKID(s string) (string, error) {
	s = strings.Join(strings.Fields(s), "")
	if len(s) > kidMax {
		return "", refuse(CodeInvalidKID, "a KID is at most 25 digits")
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return "", refuse(CodeInvalidKID, "a KID has digits only")
		}
	}
	return s, nil
}

func roundTo(v float64, decimals int) float64 {
	p := math.Pow(10, float64(decimals))
	return math.Round(v*p) / p
}
