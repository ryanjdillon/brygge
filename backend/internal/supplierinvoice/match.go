package supplierinvoice

import (
	"context"
	"sort"
	"time"

	"github.com/brygge-klubb/brygge/internal/accounting"
)

// The window around an invoice's due date in which its payment may lie: a
// week early (paid on receipt) to a month late (a reminder).
const (
	matchDaysBefore = 7
	matchDaysAfter  = 30
)

// BankCandidate is an outgoing bank row that may have paid an invoice.
type BankCandidate struct {
	ID          string  `json:"id"`
	RowDate     string  `json:"row_date"`
	Amount      float64 `json:"amount" doc:"The payment, a positive number."`
	Counterpart string  `json:"counterpart"`
	Description string  `json:"description"`
	KID         string  `json:"kid"`
	// KIDHit: the row carries the invoice's KID. NumberHit: the row's text
	// holds the invoice number.
	KIDHit    bool `json:"kid_hit"`
	NumberHit bool `json:"number_hit"`
	// DaysFromDue is the row date minus the due date.
	DaysFromDue int `json:"days_from_due"`
	// BookedEntryID is the bilag that already books the row (a Tildel
	// "Lag bilag" made before the invoice was stored). A confirm then links
	// the invoice to that bilag instead of booking again.
	BookedEntryID *string `json:"booked_entry_id"`
	BookedEntryNo *int    `json:"booked_entry_number"`
}

func (c BankCandidate) score() int {
	s := 0
	if c.KIDHit {
		s += 4
	}
	if c.NumberHit {
		s += 2
	}
	if c.BookedEntryID == nil {
		s++
	}
	return s
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// better reports whether a ranks above b: the higher score, then the date
// nearer the due date, then the earlier row.
func better(a, b BankCandidate) bool {
	if a.score() != b.score() {
		return a.score() > b.score()
	}
	if absInt(a.DaysFromDue) != absInt(b.DaysFromDue) {
		return absInt(a.DaysFromDue) < absInt(b.DaysFromDue)
	}
	if a.RowDate != b.RowDate {
		return a.RowDate < b.RowDate
	}
	return a.ID < b.ID
}

// Proposal is the bank row proposed for an unmatched invoice. Row is nil
// when no row fits. Ambiguous: another free row ranks the same, so the
// treasurer should check the pick.
type Proposal struct {
	Invoice   Invoice        `json:"invoice"`
	Row       *BankCandidate `json:"row"`
	Ambiguous bool           `json:"ambiguous"`
	// Others is how many other rows fit the invoice.
	Others int `json:"others"`
}

// candidateSQL lists the (invoice, bank row) pairs that may match: an
// outgoing row of exactly the invoice's amount, dated in the window around
// its due date, not dismissed, not in a reference year, and paying no other
// supplier invoice; the row is either unbooked or booked by a posted bilag.
// $1 is the club; $2, when not NULL, narrows to one invoice and $3 to one
// row.
func candidateSQL() string {
	return `
	SELECT si.id, r.id, r.row_date, (-r.amount)::float8, r.counterpart, r.description, r.kid_number,
	       (si.kid <> '' AND (r.kid_number = si.kid OR strpos(r.description, si.kid) > 0
	                          OR strpos(r.reference, si.kid) > 0)),
	       (si.invoice_number <> '' AND strpos(lower(r.description || ' ' || r.reference || ' ' || r.counterpart),
	                                           lower(si.invoice_number)) > 0),
	       (r.row_date - si.due_date)::int,
	       je.id, je.entry_number
	  FROM supplier_invoices si
	  JOIN bank_import_rows r ON r.club_id = si.club_id AND r.amount = -si.amount
	   AND r.row_date BETWEEN si.due_date - ` + itoa(matchDaysBefore) + ` AND si.due_date + ` + itoa(matchDaysAfter) + `
	  LEFT JOIN journal_entries je ON je.id = r.journal_entry_id
	  LEFT JOIN journal_entries sje ON sje.id = si.journal_entry_id
	 WHERE si.club_id = $1
	   AND ($2::uuid IS NULL OR si.id = $2::uuid)
	   AND ($3::uuid IS NULL OR r.id = $3::uuid)
	   AND si.supplier_id IS NOT NULL AND si.invoice_number <> '' AND si.invoice_date IS NOT NULL
	   AND si.due_date IS NOT NULL AND si.amount IS NOT NULL
	   AND sje.status IS DISTINCT FROM 'posted'
	   AND NOT ` + accounting.ReferenceDateSQL("si.club_id", "si.invoice_date") + `
	   AND NOT ` + accounting.ReferenceDateSQL("r.club_id", "r.row_date") + `
	   AND r.dismissed_at IS NULL
	   AND (r.journal_entry_id IS NULL OR je.status = 'posted')
	   AND NOT EXISTS (SELECT 1 FROM supplier_invoices o
	                    LEFT JOIN journal_entries oje ON oje.id = o.journal_entry_id
	                   WHERE o.bank_import_row_id = r.id AND o.id <> si.id AND oje.status = 'posted')`
}

type pair struct {
	invoiceID string
	row       BankCandidate
}

func listPairs(ctx context.Context, q Querier, clubID string, invoiceID, rowID *string) ([]pair, error) {
	rows, err := q.Query(ctx, candidateSQL(), clubID, invoiceID, rowID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []pair{}
	for rows.Next() {
		var (
			p pair
			d time.Time
		)
		if err := rows.Scan(&p.invoiceID, &p.row.ID, &d, &p.row.Amount, &p.row.Counterpart, &p.row.Description,
			&p.row.KID, &p.row.KIDHit, &p.row.NumberHit, &p.row.DaysFromDue, &p.row.BookedEntryID, &p.row.BookedEntryNo); err != nil {
			return nil, err
		}
		p.row.RowDate = d.Format(DateLayout)
		out = append(out, p)
	}
	return out, rows.Err()
}

// Proposals proposes a bank row for each unmatched invoice. A row goes to
// one invoice only: the best-ranked pairs are taken first. An invoice whose
// rows all went to better pairs, or that has none, gets Row nil. Nothing is
// stored; a later bank import gives new proposals.
func Proposals(ctx context.Context, q Querier, clubID string) ([]Proposal, error) {
	invoices, err := ListInvoices(ctx, q, clubID, ListFilter{Status: StatusUnmatched})
	if err != nil {
		return nil, err
	}
	pairs, err := listPairs(ctx, q, clubID, nil, nil)
	if err != nil {
		return nil, err
	}
	return assign(invoices, pairs), nil
}

// assign picks one row per invoice, greedily from the best-ranked pair.
func assign(invoices []Invoice, pairs []pair) []Proposal {
	sort.SliceStable(pairs, func(i, j int) bool { return better(pairs[i].row, pairs[j].row) })
	perInvoice := map[string][]BankCandidate{}
	for _, p := range pairs {
		perInvoice[p.invoiceID] = append(perInvoice[p.invoiceID], p.row)
	}
	taken := map[string]bool{}
	picked := map[string]BankCandidate{}
	for _, p := range pairs {
		if taken[p.row.ID] {
			continue
		}
		if _, done := picked[p.invoiceID]; done {
			continue
		}
		picked[p.invoiceID] = p.row
		taken[p.row.ID] = true
	}
	out := make([]Proposal, 0, len(invoices))
	for _, inv := range invoices {
		pr := Proposal{Invoice: inv}
		rows := perInvoice[inv.ID]
		if row, ok := picked[inv.ID]; ok {
			r := row
			pr.Row = &r
			pr.Others = len(rows) - 1
			for _, o := range rows {
				if o.ID != row.ID && !taken[o.ID] && o.score() == row.score() &&
					absInt(o.DaysFromDue) == absInt(row.DaysFromDue) {
					pr.Ambiguous = true
				}
			}
		} else {
			pr.Others = len(rows)
		}
		out = append(out, pr)
	}
	return out
}
