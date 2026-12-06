// Package power keeps the club's power outlets, who each outlet is assigned
// to, and the kWh each outlet used (BRY-721, ACC-16). The harbor master
// enters the usage; a billing round bills it (BRY-722). See README.md.
package power

import (
	"context"
	"errors"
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
	CodeNotFound          = "not_found"
	CodeMemberNotFound    = "member_not_found"
	CodeInvalidLabel      = "invalid_label"
	CodeLabelTaken        = "label_taken"
	CodeInvalidNote       = "invalid_note"
	CodeOutletAssigned    = "outlet_assigned"
	CodeOutletNotAssigned = "outlet_not_assigned"
	CodeOutletInactive    = "outlet_inactive"
	CodeOutletAmbiguous   = "outlet_ambiguous"
	CodeInvalidKWh        = "invalid_kwh"
	CodeInvalidDate       = "invalid_date"
	CodeDuplicateReading  = "duplicate_reading"
	CodeUsageBilled       = "usage_billed"
	// CodeReadingBeforeAssignment: the reading date is before the outlet's
	// active assignment began.
	CodeReadingBeforeAssignment = "reading_before_assignment"
)

// Error is a refused write: a code the SPA matches on and an English message.
type Error struct {
	Code    string
	Message string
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

// Usage sources. Only manual exists now; import and meter are reserved for
// a file import and smart meters.
const (
	SourceManual = "manual"
	SourceImport = "import"
	SourceMeter  = "meter"
)

const (
	labelMax = 40
	noteMax  = 500
	// MaxKWh caps one reading. A boat outlet uses a few thousand kWh a
	// year; a larger number is a typing error.
	MaxKWh = 100000
)

// DateLayout is the wire format of every date in this package.
const DateLayout = "2006-01-02"

func isUniqueViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" &&
		(constraint == "" || pgErr.ConstraintName == constraint)
}

// normalizeLabel trims a label and checks its length and characters.
func normalizeLabel(label string) (string, error) {
	label = strings.TrimSpace(label)
	if label == "" || len([]rune(label)) > labelMax {
		return "", refuse(CodeInvalidLabel, "the label must be 1 to 40 characters")
	}
	for _, r := range label {
		if unicode.IsControl(r) {
			return "", refuse(CodeInvalidLabel, "the label has a control character")
		}
	}
	return label, nil
}

func normalizeNote(note string) (string, error) {
	note = strings.TrimSpace(note)
	if len([]rune(note)) > noteMax {
		return "", refuse(CodeInvalidNote, "the note is longer than 500 characters")
	}
	return note, nil
}

// ParseDate parses a YYYY-MM-DD date, refusing anything else.
func ParseDate(s string) (time.Time, error) {
	d, err := time.Parse(DateLayout, strings.TrimSpace(s))
	if err != nil {
		return time.Time{}, refuse(CodeInvalidDate, "dates are YYYY-MM-DD")
	}
	return d, nil
}

func formatDate(t time.Time) string { return t.Format(DateLayout) }

func formatDatePtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := formatDate(*t)
	return &s
}

// member returns the canonical id and the name of a person in the club, or
// member_not_found.
func member(ctx context.Context, q Querier, clubID, userID string) (id, name string, err error) {
	err = q.QueryRow(ctx,
		`SELECT id, COALESCE(full_name, email) FROM users
		  WHERE id::text = lower($1) AND club_id = $2 AND kind = 'person'`,
		userID, clubID,
	).Scan(&id, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", refuse(CodeMemberNotFound, "member not found")
	}
	return id, name, err
}
