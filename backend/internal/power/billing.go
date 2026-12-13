package power

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/brygge-klubb/brygge/internal/accounting"
)

// Billing refusal codes (BRY-722).
const (
	CodeInvalidSettings     = "invalid_settings"
	CodeInvalidPeriod       = "invalid_period"
	CodeInvalidAmount       = "invalid_amount"
	CodeRoundExists         = "round_exists"
	CodeRoundIssued         = "round_issued"
	CodeBankRowTaken        = "bank_row_taken"
	CodeBankRowNotCandidate = "bank_row_not_candidate"
	CodeNoCost              = "no_cost"
	CodeNoPurchasedKWh      = "no_purchased_kwh"
	CodePreviewChanged      = "preview_changed"
	CodeNothingToBill       = "nothing_to_bill"
)

// Round statuses.
const (
	RoundDraft  = "draft"
	RoundIssued = "issued"
)

// InvoiceCategory is the price category of every power faktura line; it
// books to 3130 Strøm (accounting.revenueAccountMap).
const InvoiceCategory = "electricity"

// costWindowAfter is how long after the cost period a supplier's bill may
// be paid and still count as the period's cost.
const costWindowAfter = "1 month"

// Settings are the club's power billing settings. The defaults bill at cost
// with no minimum and offer no bank rows (PLAT-1).
type Settings struct {
	MarkupPercent    float64 `json:"markup_percent"`
	MinInvoiceAmount float64 `json:"min_invoice_amount"`
	SupplierMatch    string  `json:"supplier_match"`
}

// GetSettings reads the club's power billing settings.
func GetSettings(ctx context.Context, q Querier, clubID string) (Settings, error) {
	var s Settings
	err := q.QueryRow(ctx,
		`SELECT power_markup_percent::float8, power_min_invoice_amount::float8, power_supplier_match
		   FROM clubs WHERE id = $1`, clubID,
	).Scan(&s.MarkupPercent, &s.MinInvoiceAmount, &s.SupplierMatch)
	return s, err
}

// UpdateSettings stores the club's power billing settings.
func UpdateSettings(ctx context.Context, tx pgx.Tx, clubID string, in Settings) (before, after Settings, err error) {
	in.SupplierMatch = strings.TrimSpace(in.SupplierMatch)
	if bad(in.MarkupPercent) || in.MarkupPercent < 0 || in.MarkupPercent > 1000 ||
		bad(in.MinInvoiceAmount) || in.MinInvoiceAmount < 0 || in.MinInvoiceAmount > 1_000_000 ||
		len([]rune(in.SupplierMatch)) > 100 {
		err = refuse(CodeInvalidSettings, "markup 0 to 1000 %, minimum 0 or more, supplier text at most 100 characters")
		return
	}
	in.MarkupPercent = math.Round(in.MarkupPercent*100) / 100
	in.MinInvoiceAmount = math.Round(in.MinInvoiceAmount*100) / 100
	if err = tx.QueryRow(ctx,
		`SELECT power_markup_percent::float8, power_min_invoice_amount::float8, power_supplier_match
		   FROM clubs WHERE id = $1 FOR UPDATE`, clubID,
	).Scan(&before.MarkupPercent, &before.MinInvoiceAmount, &before.SupplierMatch); err != nil {
		return
	}
	if _, err = tx.Exec(ctx,
		`UPDATE clubs SET power_markup_percent = $2, power_min_invoice_amount = $3, power_supplier_match = $4,
		                  updated_at = now()
		  WHERE id = $1`, clubID, in.MarkupPercent, in.MinInvoiceAmount, in.SupplierMatch); err != nil {
		return
	}
	after = in
	return
}

func bad(f float64) bool { return math.IsNaN(f) || math.IsInf(f, 0) }

// Round is a billing round. The issue fields are nil while it is a draft.
type Round struct {
	ID             string  `json:"id"`
	Status         string  `json:"status"`
	PeriodStart    string  `json:"period_start"`
	PeriodEnd      string  `json:"period_end"`
	StartFixed     bool    `json:"start_fixed"`
	ManualCost     float64 `json:"manual_cost"`
	ManualCostNote string  `json:"manual_cost_note"`
	BankCost       float64 `json:"bank_cost"`
	BankRowCount   int     `json:"bank_row_count"`
	// SupplierInvoiceCost and SupplierInvoiceKWh sum the ticked supplier invoices
	// (BRY-737); SupplierInvoiceKWh is nil when none has kWh.
	SupplierInvoiceCost  float64  `json:"supplier_invoice_cost"`
	SupplierInvoiceCount int      `json:"supplier_invoice_count"`
	SupplierInvoiceKWh   *float64 `json:"supplier_invoice_kwh"`
	// PurchasedKWh is the kWh typed by hand; nil means the round uses
	// SupplierInvoiceKWh. After issue it is the kWh the round used.
	PurchasedKWh  *float64 `json:"purchased_kwh"`
	CostTotal     *float64 `json:"cost_total"`
	BaseRate      *float64 `json:"base_rate"`
	MarkupPercent *float64 `json:"markup_percent"`
	UnitPrice     *float64 `json:"unit_price"`
	MinInvoice    *float64 `json:"min_invoice_amount"`
	BilledKWh     *int     `json:"billed_kwh"`
	InvoiceCount  *int     `json:"invoice_count"`
	DueDate       *string  `json:"due_date"`
	IssuedAt      *string  `json:"issued_at"`
	CreatedAt     string   `json:"created_at"`
}

var roundSelect = `
	SELECT r.id, r.status, r.period_start, r.period_end,
	       EXISTS (SELECT 1 FROM power_billing_rounds p
	                WHERE p.club_id = r.club_id AND p.status = 'issued' AND p.id <> r.id
	                  AND p.period_end <= r.period_end),
	       r.manual_cost::float8, r.manual_cost_note,
	       COALESCE((SELECT SUM(b.amount) FROM power_billing_round_bank_rows b
	                  WHERE b.round_id = r.id AND NOT ` + coveredRowSQL("b.bank_row_id") + `), 0)::float8,
	       (SELECT COUNT(*) FROM power_billing_round_bank_rows b WHERE b.round_id = r.id)::int,
	       COALESCE((SELECT SUM(i.amount) FROM power_billing_round_supplier_invoices i WHERE i.round_id = r.id), 0)::float8,
	       (SELECT COUNT(*) FROM power_billing_round_supplier_invoices i WHERE i.round_id = r.id)::int,
	       (SELECT SUM(i.kwh) FROM power_billing_round_supplier_invoices i WHERE i.round_id = r.id)::float8,
	       r.purchased_kwh::float8, r.cost_total::float8, r.base_rate::float8, r.markup_percent::float8,
	       r.unit_price::float8, r.min_invoice_amount::float8, r.billed_kwh, r.invoice_count, r.due_date,
	       r.issued_at, r.created_at
	  FROM power_billing_rounds r`

func scanRound(row pgx.Row) (Round, error) {
	var (
		r          Round
		start, end time.Time
		due        *time.Time
		issued     *time.Time
		created    time.Time
	)
	if err := row.Scan(&r.ID, &r.Status, &start, &end, &r.StartFixed, &r.ManualCost, &r.ManualCostNote,
		&r.BankCost, &r.BankRowCount, &r.SupplierInvoiceCost, &r.SupplierInvoiceCount, &r.SupplierInvoiceKWh, &r.PurchasedKWh, &r.CostTotal, &r.BaseRate, &r.MarkupPercent,
		&r.UnitPrice, &r.MinInvoice, &r.BilledKWh, &r.InvoiceCount, &due, &issued, &created); err != nil {
		return Round{}, err
	}
	r.PeriodStart, r.PeriodEnd = formatDate(start), formatDate(end)
	r.DueDate = formatDatePtr(due)
	if issued != nil {
		s := issued.UTC().Format(time.RFC3339)
		r.IssuedAt = &s
	}
	r.CreatedAt = created.UTC().Format(time.RFC3339)
	return r, nil
}

// ListRounds returns the club's rounds, newest cost period first.
func ListRounds(ctx context.Context, q Querier, clubID string) ([]Round, error) {
	rows, err := q.Query(ctx, roundSelect+` WHERE r.club_id = $1 ORDER BY r.period_end DESC, r.created_at DESC`, clubID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Round{}
	for rows.Next() {
		r, err := scanRound(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetRound returns one round of the club, or not_found.
func GetRound(ctx context.Context, q Querier, clubID, roundID string) (Round, error) {
	r, err := scanRound(q.QueryRow(ctx, roundSelect+` WHERE r.club_id = $1 AND r.id::text = $2`, clubID, roundID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Round{}, refuse(CodeNotFound, "billing round not found")
	}
	return r, err
}

// lockDraftRound locks the round and refuses one that is issued.
func lockDraftRound(ctx context.Context, tx pgx.Tx, clubID, roundID string) (Round, error) {
	r, err := lockRound(ctx, tx, clubID, roundID)
	if err != nil {
		return Round{}, err
	}
	if r.Status != RoundDraft {
		return Round{}, refuse(CodeRoundIssued, "the round is issued; it cannot change")
	}
	return r, nil
}

func lockRound(ctx context.Context, tx pgx.Tx, clubID, roundID string) (Round, error) {
	var id string
	err := tx.QueryRow(ctx,
		`SELECT id FROM power_billing_rounds WHERE club_id = $1 AND id::text = $2 FOR UPDATE`,
		clubID, roundID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Round{}, refuse(CodeNotFound, "billing round not found")
	}
	if err != nil {
		return Round{}, err
	}
	return GetRound(ctx, tx, clubID, id)
}

// previousEnd returns the end of the club's latest issued round, if any.
func previousEnd(ctx context.Context, q Querier, clubID string) (*time.Time, error) {
	var end *time.Time
	err := q.QueryRow(ctx,
		`SELECT MAX(period_end) FROM power_billing_rounds WHERE club_id = $1 AND status = 'issued'`, clubID,
	).Scan(&end)
	return end, err
}

// RoundInput creates a round. PeriodStart is used only for the club's
// first round; later rounds start where the previous issued round ended.
type RoundInput struct {
	PeriodStart *time.Time
	PeriodEnd   time.Time
}

// CreateRound starts the club's draft round. A club has one draft at a time.
func CreateRound(ctx context.Context, tx pgx.Tx, clubID, actorID string, in RoundInput) (Round, error) {
	prev, err := previousEnd(ctx, tx, clubID)
	if err != nil {
		return Round{}, err
	}
	start, err := roundStart(prev, in.PeriodStart)
	if err != nil {
		return Round{}, err
	}
	if in.PeriodEnd.Before(start) {
		return Round{}, refuse(CodeInvalidPeriod, "the period ends before it starts")
	}
	var actor *string
	if actorID != "" {
		actor = &actorID
	}
	var id string
	err = tx.QueryRow(ctx,
		`INSERT INTO power_billing_rounds (club_id, period_start, period_end, created_by)
		 VALUES ($1, $2, $3, $4) RETURNING id`, clubID, start, in.PeriodEnd, actor).Scan(&id)
	if isUniqueViolation(err, "idx_power_billing_rounds_one_draft") {
		return Round{}, refuse(CodeRoundExists, "the club has a draft round; finish or delete it first")
	}
	if err != nil {
		return Round{}, err
	}
	return GetRound(ctx, tx, clubID, id)
}

func roundStart(prev, given *time.Time) (time.Time, error) {
	if prev != nil {
		return *prev, nil
	}
	if given == nil || given.IsZero() {
		return time.Time{}, refuse(CodeInvalidPeriod, "the first round needs a start date")
	}
	return *given, nil
}

// RoundPatch changes a draft round. Nil fields stay as they are.
type RoundPatch struct {
	PeriodStart    *time.Time
	PeriodEnd      *time.Time
	ManualCost     *float64
	ManualCostNote *string
	// PurchasedKWh 0 clears it.
	PurchasedKWh *float64
}

// UpdateRound changes a draft round. Moving the period drops ticked bank
// rows that fall outside the new cost window, and ticked supplier invoices
// whose usage no longer overlaps it.
func UpdateRound(ctx context.Context, tx pgx.Tx, clubID, roundID string, p RoundPatch) (before, after Round, err error) {
	if before, err = lockDraftRound(ctx, tx, clubID, roundID); err != nil {
		return
	}
	start, _ := time.Parse(DateLayout, before.PeriodStart)
	end, _ := time.Parse(DateLayout, before.PeriodEnd)
	if p.PeriodStart != nil && !before.StartFixed {
		start = *p.PeriodStart
	}
	if p.PeriodEnd != nil {
		end = *p.PeriodEnd
	}
	if end.Before(start) {
		err = refuse(CodeInvalidPeriod, "the period ends before it starts")
		return
	}
	manual, note, kwh := before.ManualCost, before.ManualCostNote, before.PurchasedKWh
	if p.ManualCost != nil {
		if bad(*p.ManualCost) || *p.ManualCost < 0 || *p.ManualCost > 10_000_000 {
			err = refuse(CodeInvalidAmount, "the manual cost must be 0 or more")
			return
		}
		m := math.Round(*p.ManualCost*100) / 100
		manual = m
	}
	if p.ManualCostNote != nil {
		if note, err = normalizeNote(*p.ManualCostNote); err != nil {
			return
		}
	}
	if p.PurchasedKWh != nil {
		switch v := *p.PurchasedKWh; {
		case v == 0:
			kwh = nil
		case bad(v) || v < 0 || v > 100_000_000:
			err = refuse(CodeInvalidKWh, "the purchased kWh must be above 0")
			return
		default:
			r := math.Round(v*1000) / 1000
			kwh = &r
		}
	}
	if _, err = tx.Exec(ctx,
		`UPDATE power_billing_rounds
		    SET period_start = $3, period_end = $4, manual_cost = $5, manual_cost_note = $6,
		        purchased_kwh = $7, updated_at = now()
		  WHERE club_id = $1 AND id = $2 AND status = 'draft'`,
		clubID, before.ID, start, end, manual, note, kwh); err != nil {
		return
	}
	if err = dropOutsidePeriod(ctx, tx, before.ID, start, end); err != nil {
		return
	}
	after, err = GetRound(ctx, tx, clubID, before.ID)
	return
}

// dropOutsidePeriod unticks the round's bank rows outside the cost window
// and its supplier invoices whose usage no longer overlaps the period.
func dropOutsidePeriod(ctx context.Context, tx pgx.Tx, roundID string, start, end time.Time) error {
	if _, err := tx.Exec(ctx,
		`DELETE FROM power_billing_round_bank_rows b USING bank_import_rows r
		  WHERE b.round_id = $1 AND r.id = b.bank_row_id
		    AND (r.row_date < $2 OR r.row_date > ($3::date + interval '`+costWindowAfter+`')::date)`,
		roundID, start, end); err != nil {
		return err
	}
	_, err := tx.Exec(ctx,
		`DELETE FROM power_billing_round_supplier_invoices p
		  USING supplier_invoices si, power_billing_rounds pr
		  WHERE p.round_id = $1 AND si.id = p.invoice_id AND pr.id = p.round_id
		    AND NOT (`+invoiceOverlapSQL+`)`, roundID)
	return err
}

// DeleteRound removes a draft round and frees its bank rows.
func DeleteRound(ctx context.Context, tx pgx.Tx, clubID, roundID string) (Round, error) {
	r, err := lockDraftRound(ctx, tx, clubID, roundID)
	if err != nil {
		return Round{}, err
	}
	_, err = tx.Exec(ctx, `DELETE FROM power_billing_rounds WHERE club_id = $1 AND id = $2 AND status = 'draft'`, clubID, r.ID)
	return r, err
}

// BankCandidate is an outgoing bank row that may be the round's power cost:
// it matches the club's supplier text and lies in the cost window (the
// period plus one month, as bills are paid after the usage month).
type BankCandidate struct {
	ID          string  `json:"id"`
	RowDate     string  `json:"row_date"`
	Amount      float64 `json:"amount" doc:"The cost, a positive number."`
	Counterpart string  `json:"counterpart"`
	Description string  `json:"description"`
	Selected    bool    `json:"selected"`
	// TakenBy is the other round that counts the row; such a row cannot be
	// ticked here.
	TakenBy *string `json:"taken_by"`
	// InvoiceCounted: the row paid a supplier invoice a round counts, so
	// the invoice is the cost and the row cannot be ticked (BRY-737).
	InvoiceCounted bool `json:"invoice_counted"`
}

var candidateSQL = `
	SELECT r.id, r.row_date, (-r.amount)::float8, r.counterpart, r.description,
	       b.round_id::text = $2, CASE WHEN b.round_id::text <> $2 THEN b.round_id END,
	       ` + coveredRowSQL("r.id") + `
	  FROM bank_import_rows r
	  JOIN power_billing_rounds pr ON pr.id::text = $2 AND pr.club_id = r.club_id
	  LEFT JOIN power_billing_round_bank_rows b ON b.bank_row_id = r.id
	 WHERE r.club_id = $1 AND r.amount < 0
	   AND $3 <> ''
	   AND (strpos(lower(r.counterpart), lower($3)) > 0 OR strpos(lower(r.description), lower($3)) > 0)
	   AND r.row_date BETWEEN pr.period_start AND (pr.period_end + interval '` + costWindowAfter + `')::date
	   AND COALESCE(r.dismissed_reason, '') NOT IN ('duplicate', 'superseded')`

// ListBankCandidates lists the round's candidate bank rows, oldest first.
// With no supplier text set, there are none.
func ListBankCandidates(ctx context.Context, q Querier, clubID, roundID string) ([]BankCandidate, error) {
	if _, err := GetRound(ctx, q, clubID, roundID); err != nil {
		return nil, err
	}
	s, err := GetSettings(ctx, q, clubID)
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, candidateSQL+` ORDER BY r.row_date, r.id`, clubID, roundID, s.SupplierMatch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BankCandidate{}
	for rows.Next() {
		var (
			c        BankCandidate
			d        time.Time
			selected *bool
		)
		if err := rows.Scan(&c.ID, &d, &c.Amount, &c.Counterpart, &c.Description, &selected, &c.TakenBy, &c.InvoiceCounted); err != nil {
			return nil, err
		}
		c.RowDate = formatDate(d)
		c.Selected = selected != nil && *selected
		out = append(out, c)
	}
	return out, rows.Err()
}

// SetRoundBankRows replaces the bank rows the draft round counts as cost.
// Each must be a candidate and in no other round.
func SetRoundBankRows(ctx context.Context, tx pgx.Tx, clubID, roundID string, ids []string) (before, after Round, err error) {
	if before, err = lockDraftRound(ctx, tx, clubID, roundID); err != nil {
		return
	}
	cands, err := ListBankCandidates(ctx, tx, clubID, before.ID)
	if err != nil {
		return
	}
	byID := make(map[string]BankCandidate, len(cands))
	for _, c := range cands {
		byID[c.ID] = c
	}
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.ToLower(strings.TrimSpace(id))
		if seen[id] {
			continue
		}
		seen[id] = true
		c, ok := byID[id]
		if !ok {
			err = refuse(CodeBankRowNotCandidate, "a bank row is not an outgoing payment to the supplier in the cost window")
			return
		}
		if c.TakenBy != nil {
			err = refuse(CodeBankRowTaken, "a bank row already counts in another round")
			return
		}
		if c.InvoiceCounted && !c.Selected {
			err = refuse(CodeBankRowInvoiceCounted, "a bank row paid a supplier invoice that counts in a round")
			return
		}
	}
	if _, err = tx.Exec(ctx, `DELETE FROM power_billing_round_bank_rows WHERE round_id = $1`, before.ID); err != nil {
		return
	}
	for id := range seen {
		if _, err = tx.Exec(ctx,
			`INSERT INTO power_billing_round_bank_rows (round_id, bank_row_id, club_id, amount)
			 VALUES ($1, $2, $3, $4)`, before.ID, id, clubID, byID[id].Amount); err != nil {
			if isUniqueViolation(err, "idx_power_billing_round_bank_rows_row") {
				err = refuse(CodeBankRowTaken, "a bank row already counts in another round")
			}
			return
		}
	}
	after, err = GetRound(ctx, tx, clubID, before.ID)
	return
}

// PreviewLine is one faktura line: one unbilled reading.
type PreviewLine struct {
	UsageID     string  `json:"usage_id"`
	OutletLabel string  `json:"outlet_label"`
	Placeholder bool    `json:"outlet_is_placeholder"`
	ReadingDate string  `json:"reading_date"`
	KWh         float64 `json:"kwh"`
	BilledKWh   int     `json:"billed_kwh"`
	Amount      float64 `json:"amount"`
	Description string  `json:"description"`
}

// PreviewMember is one member's faktura, or the usage that waits because
// the amount is under the club's minimum.
type PreviewMember struct {
	UserID     string        `json:"user_id"`
	MemberName string        `json:"member_name"`
	Lines      []PreviewLine `json:"lines"`
	BilledKWh  int           `json:"billed_kwh"`
	Amount     float64       `json:"amount"`
	Skipped    bool          `json:"skipped"`
}

// Preview is what issuing the round would bill now.
type Preview struct {
	Round        Round    `json:"round"`
	CostTotal    float64  `json:"cost_total"`
	PurchasedKWh *float64 `json:"purchased_kwh"`
	// PurchasedKWhSource is "manual" (typed on the round), "invoices" (the
	// ticked supplier invoices' kWh) or "" (none yet).
	PurchasedKWhSource string          `json:"purchased_kwh_source"`
	BaseRate           *float64        `json:"base_rate"`
	MarkupPercent      float64         `json:"markup_percent"`
	UnitPrice          *float64        `json:"unit_price"`
	MinInvoiceAmount   float64         `json:"min_invoice_amount"`
	Members            []PreviewMember `json:"members"`
	InvoiceCount       int             `json:"invoice_count"`
	BilledKWh          int             `json:"billed_kwh"`
	TotalAmount        float64         `json:"total_amount"`
	SkippedCount       int             `json:"skipped_count"`
	SkippedKWh         int             `json:"skipped_kwh"`
	// Missing lists what the round needs before it can be issued:
	// "cost" and/or "purchased_kwh".
	Missing []string `json:"missing"`
	// Warnings are things to check before issuing (BRY-737):
	// "invoice_kwh_overlap" when two ticked invoices with kWh bill
	// overlapping usage while their kWh is the purchased kWh.
	Warnings []string `json:"warnings"`
	// Fingerprint is a hash of what the fakturas would hold: each billed
	// reading, its whole kWh and its member, and the unit price. Issue
	// compares it, so a reading added, changed or moved since the preview
	// is caught even when the totals happen to match.
	Fingerprint string `json:"fingerprint"`
}

// purchasedKWh is the kWh the round divides the cost by: the kWh typed on
// the round, else the ticked supplier invoices' kWh (BRY-737). An issued
// round stored the one it used in purchased_kwh.
func purchasedKWh(r Round) (*float64, string) {
	if r.PurchasedKWh != nil {
		if r.Status == RoundIssued {
			return r.PurchasedKWh, ""
		}
		return r.PurchasedKWh, "manual"
	}
	if r.SupplierInvoiceKWh != nil && *r.SupplierInvoiceKWh > 0 {
		k := math.Round(*r.SupplierInvoiceKWh*1000) / 1000
		return &k, "invoices"
	}
	return nil, ""
}

// LineDescription is a faktura line's text: the reading date, the kWh and,
// for a real outlet ID, the outlet. A placeholder ID never shows.
func LineDescription(readingDate time.Time, kwh int, outletLabel string, placeholder bool) string {
	s := fmt.Sprintf("Strøm, forbruk til avlesning %s: %d kWh", readingDate.Format("02.01.2006"), kwh)
	if !placeholder && outletLabel != "" {
		s += " (uttak " + outletLabel + ")"
	}
	return s
}

// rates computes the base rate (5 decimals) and the unit price (whole øre)
// in Postgres numeric, so the rounding is exact and the same every time.
func rates(ctx context.Context, q Querier, cost, kwh, markup float64) (base, unit float64, err error) {
	err = q.QueryRow(ctx,
		`SELECT round($1::numeric / $2::numeric, 5)::float8,
		        round(round($1::numeric / $2::numeric, 5) * (100 + $3::numeric) / 100, 2)::float8`,
		cost, kwh, markup).Scan(&base, &unit)
	return
}

// BuildPreview computes what the round would bill now: every unbilled
// reading up to the period end, one line each, per member. A member whose
// amount is under the minimum (or zero) is skipped and keeps the usage.
func BuildPreview(ctx context.Context, q Querier, clubID, roundID string) (Preview, error) {
	r, err := GetRound(ctx, q, clubID, roundID)
	if err != nil {
		return Preview{}, err
	}
	return buildPreview(ctx, q, clubID, r)
}

// previewCost sets the preview's cost, purchased kWh and its source, what
// is missing, and the kWh overlap warning.
func previewCost(ctx context.Context, q Querier, p *Preview, r Round) error {
	p.CostTotal = math.Round((r.BankCost+r.SupplierInvoiceCost+r.ManualCost)*100) / 100
	if p.CostTotal <= 0 {
		p.Missing = append(p.Missing, "cost")
	}
	p.PurchasedKWh, p.PurchasedKWhSource = purchasedKWh(r)
	if p.PurchasedKWh == nil {
		p.Missing = append(p.Missing, "purchased_kwh")
	}
	if p.PurchasedKWhSource != "invoices" {
		return nil
	}
	overlap, err := kwhOverlap(ctx, q, r.ID)
	if overlap {
		p.Warnings = append(p.Warnings, "invoice_kwh_overlap")
	}
	return err
}

// billedKWhSQL is the whole kWh a faktura line bills for a reading. A
// reading under 0.5 kWh rounds to 0 and gets no line.
const billedKWhSQL = `round(pu.kwh)::int`

// priceOre is a unit price in whole øre; 0 when there is no price.
func priceOre(unit *float64) int64 {
	if unit == nil {
		return 0
	}
	return int64(math.Round(*unit * 100))
}

// lineAmount is a faktura line's amount: the whole kWh times the unit
// price in øre. The round preview and the Forbruk list (BRY-760) both use
// it, so the two always show the same amount.
func lineAmount(billedKWh int, unitOre int64) float64 {
	return float64(int64(billedKWh)*unitOre) / 100
}

// previewRates starts the round's preview: the settings, the cost, the
// purchased kWh and, when nothing is missing, the base rate and the unit
// price.
func previewRates(ctx context.Context, q Querier, clubID string, r Round) (Preview, error) {
	s, err := GetSettings(ctx, q, clubID)
	if err != nil {
		return Preview{}, err
	}
	p := Preview{Round: r, MarkupPercent: s.MarkupPercent, MinInvoiceAmount: s.MinInvoiceAmount,
		Members: []PreviewMember{}, Missing: []string{}, Warnings: []string{}}
	if r.Status == RoundIssued && r.MarkupPercent != nil && r.MinInvoice != nil {
		p.MarkupPercent, p.MinInvoiceAmount = *r.MarkupPercent, *r.MinInvoice
	}
	if err := previewCost(ctx, q, &p, r); err != nil {
		return Preview{}, err
	}
	if len(p.Missing) == 0 {
		base, unit, err := rates(ctx, q, p.CostTotal, *p.PurchasedKWh, p.MarkupPercent)
		if err != nil {
			return Preview{}, err
		}
		p.BaseRate, p.UnitPrice = &base, &unit
	}
	return p, nil
}

func buildPreview(ctx context.Context, q Querier, clubID string, r Round) (Preview, error) {
	p, err := previewRates(ctx, q, clubID, r)
	if err != nil {
		return Preview{}, err
	}
	unitOre := priceOre(p.UnitPrice)

	// An issued round shows what it billed; a draft what it would bill.
	// A reading that rounds to 0 kWh is left out and stays unbilled; it
	// carries to the next round.
	cond := `pu.invoice_id IS NULL AND pu.reading_date <= $2 AND ` + billedKWhSQL + ` >= 1`
	arg := any(r.PeriodEnd)
	if r.Status == RoundIssued {
		cond, arg = `pu.billing_round_id::text = $2 AND pu.invoice_id IS NOT NULL`, r.ID
	}
	rows, err := q.Query(ctx,
		`SELECT pu.id, pu.user_id, COALESCE(u.full_name, u.email), o.label, o.is_placeholder,
		        pu.reading_date, pu.kwh::float8, `+billedKWhSQL+`
		   FROM power_usage pu
		   JOIN power_outlets o ON o.id = pu.outlet_id
		   JOIN users u ON u.id = pu.user_id
		  WHERE pu.club_id = $1 AND `+cond+`
		  ORDER BY lower(COALESCE(u.full_name, u.email)), pu.user_id, pu.reading_date, lower(o.label)`,
		clubID, arg)
	if err != nil {
		return Preview{}, err
	}
	defer rows.Close()
	byUser := map[string]*PreviewMember{}
	order := []string{}
	for rows.Next() {
		var (
			l      PreviewLine
			userID string
			name   string
			d      time.Time
		)
		if err := rows.Scan(&l.UsageID, &userID, &name, &l.OutletLabel, &l.Placeholder, &d, &l.KWh, &l.BilledKWh); err != nil {
			return Preview{}, err
		}
		l.ReadingDate = formatDate(d)
		l.Description = LineDescription(d, l.BilledKWh, l.OutletLabel, l.Placeholder)
		l.Amount = lineAmount(l.BilledKWh, unitOre)
		m := byUser[userID]
		if m == nil {
			m = &PreviewMember{UserID: userID, MemberName: name}
			byUser[userID] = m
			order = append(order, userID)
		}
		m.Lines = append(m.Lines, l)
		m.BilledKWh += l.BilledKWh
	}
	if err := rows.Err(); err != nil {
		return Preview{}, err
	}
	minOre := int64(math.Round(p.MinInvoiceAmount * 100))
	var totalOre int64
	for _, id := range order {
		m := byUser[id]
		amountOre := int64(m.BilledKWh) * unitOre
		m.Amount = float64(amountOre) / 100
		m.Skipped = unitOre > 0 && (amountOre <= 0 || amountOre < minOre)
		if m.Skipped {
			p.SkippedCount++
			p.SkippedKWh += m.BilledKWh
		} else {
			p.InvoiceCount++
			p.BilledKWh += m.BilledKWh
			totalOre += amountOre
		}
		p.Members = append(p.Members, *m)
	}
	p.TotalAmount = float64(totalOre) / 100
	p.Fingerprint = fingerprint(p, unitOre)
	// Billable members first, then the ones that wait.
	sort.SliceStable(p.Members, func(i, j int) bool { return !p.Members[i].Skipped && p.Members[j].Skipped })
	return p, nil
}

// fingerprint hashes the billable lines (usage id, whole kWh, member) and
// the unit price in øre, in a fixed order.
func fingerprint(p Preview, unitOre int64) string {
	lines := []string{fmt.Sprintf("unit:%d", unitOre)}
	for _, m := range p.Members {
		if m.Skipped {
			continue
		}
		for _, l := range m.Lines {
			lines = append(lines, fmt.Sprintf("%s:%d:%s", l.UsageID, l.BilledKWh, m.UserID))
		}
	}
	sort.Strings(lines[1:])
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

// IssueInput issues a round. The expected values are what the treasurer's
// preview showed; a preview that no longer holds is refused.
type IssueInput struct {
	DueDate              time.Time
	ExpectedUnitPrice    float64
	ExpectedInvoiceCount int
	ExpectedTotal        float64
	ExpectedFingerprint  string
}

// IssuedInvoice is a draft faktura the round made.
type IssuedInvoice struct {
	InvoiceID     string  `json:"invoice_id"`
	InvoiceNumber int     `json:"invoice_number"`
	UserID        string  `json:"user_id"`
	MemberName    string  `json:"member_name"`
	Total         float64 `json:"total"`
}

// IssueResult is the issued round and its draft fakturas. AlreadyIssued is
// set when the round was issued before this call (a double click).
type IssueResult struct {
	Round         Round           `json:"round"`
	Invoices      []IssuedInvoice `json:"invoices"`
	AlreadyIssued bool            `json:"already_issued"`
}

// RoundInvoices lists the fakturas an issued round made, by number.
func RoundInvoices(ctx context.Context, q Querier, clubID, roundID string) ([]IssuedInvoice, error) {
	rows, err := q.Query(ctx,
		`SELECT DISTINCT i.id, i.invoice_number, i.user_id, COALESCE(NULLIF(i.member_name, ''), ''), i.total_amount::float8
		   FROM power_usage pu JOIN invoices i ON i.id = pu.invoice_id
		  WHERE pu.club_id = $1 AND pu.billing_round_id::text = $2
		  ORDER BY i.invoice_number`, clubID, roundID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []IssuedInvoice{}
	for rows.Next() {
		var inv IssuedInvoice
		if err := rows.Scan(&inv.InvoiceID, &inv.InvoiceNumber, &inv.UserID, &inv.MemberName, &inv.Total); err != nil {
			return nil, err
		}
		out = append(out, inv)
	}
	return out, rows.Err()
}

func near(a, b float64) bool { return math.Abs(a-b) < 0.005 }

// IssueRound creates one draft faktura per billable member, links each
// reading to its faktura, and marks the round issued, all on tx. The round
// row lock makes a second call wait and then return the first call's
// result (AlreadyIssued), so a double click issues once.
func IssueRound(ctx context.Context, tx pgx.Tx, clubID, actorID, roundID string, in IssueInput) (IssueResult, error) {
	r, err := lockRound(ctx, tx, clubID, roundID)
	if err != nil {
		return IssueResult{}, err
	}
	if r.Status == RoundIssued {
		invs, err := RoundInvoices(ctx, tx, clubID, r.ID)
		return IssueResult{Round: r, Invoices: invs, AlreadyIssued: true}, err
	}
	if in.DueDate.IsZero() || in.DueDate.Before(localToday()) {
		return IssueResult{}, refuse(CodeInvalidDate, "the due date must be today or later")
	}
	// Lock the readings the round bills, so none changes under the preview.
	if _, err := tx.Exec(ctx,
		`SELECT id FROM power_usage WHERE club_id = $1 AND invoice_id IS NULL AND reading_date <= $2 FOR UPDATE`,
		clubID, r.PeriodEnd); err != nil {
		return IssueResult{}, err
	}
	p, err := buildPreview(ctx, tx, clubID, r)
	if err != nil {
		return IssueResult{}, err
	}
	if err := checkIssuable(p, in); err != nil {
		return IssueResult{}, err
	}

	category := InvoiceCategory
	res := IssueResult{Invoices: []IssuedInvoice{}}
	for _, m := range p.Members {
		if m.Skipped {
			continue
		}
		var name, email string
		if err := tx.QueryRow(ctx,
			`SELECT COALESCE(full_name, ''), email FROM users WHERE id = $1 AND club_id = $2`, m.UserID, clubID,
		).Scan(&name, &email); err != nil {
			return IssueResult{}, fmt.Errorf("loading member %s: %w", m.UserID, err)
		}
		userID := m.UserID
		draft := accounting.InvoiceDraft{
			UserID: &userID, DueDate: in.DueDate, MemberName: name, MemberEmail: email,
		}
		ids := make([]string, 0, len(m.Lines))
		for _, l := range m.Lines {
			draft.Lines = append(draft.Lines, accounting.InvoiceDraftLine{
				Description: l.Description, Quantity: l.BilledKWh, UnitPrice: *p.UnitPrice, Category: &category,
			})
			ids = append(ids, l.UsageID)
		}
		created, err := accounting.CreateInvoiceTx(ctx, tx, clubID, draft)
		if err != nil {
			return IssueResult{}, err
		}
		tag, err := tx.Exec(ctx,
			`UPDATE power_usage SET invoice_id = $3, billing_round_id = $2, updated_at = now()
			  WHERE club_id = $1 AND id = ANY($4::uuid[]) AND invoice_id IS NULL`,
			clubID, r.ID, created.ID, ids)
		if err != nil {
			return IssueResult{}, err
		}
		if int(tag.RowsAffected()) != len(ids) {
			return IssueResult{}, refuse(CodePreviewChanged, "a reading was billed meanwhile; review the preview again")
		}
		res.Invoices = append(res.Invoices, IssuedInvoice{
			InvoiceID: created.ID, InvoiceNumber: created.Number, UserID: m.UserID, MemberName: name, Total: m.Amount,
		})
	}

	var actor *string
	if actorID != "" {
		actor = &actorID
	}
	if _, err := tx.Exec(ctx,
		`UPDATE power_billing_rounds
		    SET status = 'issued', cost_total = $3, base_rate = $4, markup_percent = $5, unit_price = $6,
		        min_invoice_amount = $7, billed_kwh = $8, invoice_count = $9, due_date = $10,
		        issued_at = now(), issued_by = $11, purchased_kwh = $12, updated_at = now()
		  WHERE club_id = $1 AND id = $2 AND status = 'draft'`,
		clubID, r.ID, p.CostTotal, *p.BaseRate, p.MarkupPercent, *p.UnitPrice, p.MinInvoiceAmount,
		p.BilledKWh, p.InvoiceCount, in.DueDate, actor, *p.PurchasedKWh); err != nil {
		return IssueResult{}, err
	}
	res.Round, err = GetRound(ctx, tx, clubID, r.ID)
	return res, err
}

// checkIssuable refuses a preview that cannot be issued or is not the one
// the treasurer saw.
func checkIssuable(p Preview, in IssueInput) error {
	switch {
	case slicesContains(p.Missing, "cost"):
		return refuse(CodeNoCost, "the round has no cost")
	case slicesContains(p.Missing, "purchased_kwh"):
		return refuse(CodeNoPurchasedKWh, "the round has no purchased kWh")
	case !near(*p.UnitPrice, in.ExpectedUnitPrice) || p.InvoiceCount != in.ExpectedInvoiceCount ||
		!near(p.TotalAmount, in.ExpectedTotal) || p.Fingerprint != in.ExpectedFingerprint:
		return refuse(CodePreviewChanged, "the preview changed; review it again")
	case p.InvoiceCount == 0:
		return refuse(CodeNothingToBill, "no member reaches the minimum amount")
	}
	return nil
}

func slicesContains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}
