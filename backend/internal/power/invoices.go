package power

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Supplier invoice refusal codes (BRY-737).
const (
	CodeInvoiceNotCandidate = "invoice_not_candidate"
	CodeInvoiceTaken        = "invoice_taken"
	// CodeInvoiceRowCounted: the bank row that paid the invoice counts in
	// another round, so the invoice would count the same payment again.
	CodeInvoiceRowCounted = "invoice_bank_row_counted"
	// CodeBankRowInvoiceCounted: the bank row paid a supplier invoice that
	// counts in a round.
	CodeBankRowInvoiceCounted = "bank_row_invoice_counted"
)

// coveredRowSQL is true when the bank row (rowExpr) paid a supplier invoice
// that a round counts: the invoice is the cost, so the row is not counted
// again (BRY-737).
func coveredRowSQL(rowExpr string) string {
	return `EXISTS (SELECT 1 FROM supplier_invoices csi
	                  JOIN power_billing_round_supplier_invoices cpi ON cpi.invoice_id = csi.id
	                 WHERE csi.bank_import_row_id = ` + rowExpr + `)`
}

// invoiceOverlapSQL is true when a supplier invoice (alias si) bills usage
// in the round's (alias pr) cost period: its usage period, or its invoice
// date when it names none, overlaps the period. A month that only partly
// overlaps counts in full (ACC-16).
const invoiceOverlapSQL = `COALESCE(si.period_from, si.invoice_date) <= pr.period_end
	   AND COALESCE(si.period_to, si.invoice_date) >= pr.period_start`

// InvoiceCandidate is a supplier invoice a round may take its cost and
// purchased kWh from: it has an amount, its usage overlaps the cost
// period, and it has kWh or comes from a supplier whose invoices carry kWh
// (a power supplier). An invoice without kWh counts as cost only, so a
// separate grid invoice can add its cost without adding its kWh again.
type InvoiceCandidate struct {
	ID            string   `json:"id"`
	SupplierName  string   `json:"supplier_name"`
	InvoiceNumber string   `json:"invoice_number"`
	InvoiceDate   *string  `json:"invoice_date"`
	PeriodFrom    *string  `json:"period_from"`
	PeriodTo      *string  `json:"period_to"`
	Amount        float64  `json:"amount"`
	KWh           *float64 `json:"kwh"`
	Selected      bool     `json:"selected"`
	// TakenBy is the other round that counts the invoice.
	TakenBy *string `json:"taken_by"`
	// BankRowID is the bank row that paid the invoice, once a confirmed
	// match links it.
	BankRowID *string `json:"bank_row_id"`
	// RowRound is the round that counts the bank row that paid the
	// invoice. Ticking the invoice in that same round unticks the row; in
	// another round it is refused.
	RowRound *string `json:"bank_row_round_id"`
}

const invoiceCandidateSQL = `
	SELECT si.id, COALESCE(s.name, ''), si.invoice_number, si.invoice_date, si.period_from, si.period_to,
	       si.amount::float8, si.kwh::float8,
	       p.round_id::text = $2, CASE WHEN p.round_id::text <> $2 THEN p.round_id END,
	       si.bank_import_row_id,
	       (SELECT b.round_id FROM power_billing_round_bank_rows b WHERE b.bank_row_id = si.bank_import_row_id)
	  FROM supplier_invoices si
	  JOIN power_billing_rounds pr ON pr.id::text = $2 AND pr.club_id = si.club_id
	  LEFT JOIN suppliers s ON s.id = si.supplier_id
	  LEFT JOIN power_billing_round_supplier_invoices p ON p.invoice_id = si.id
	 WHERE si.club_id = $1 AND si.amount IS NOT NULL
	   AND (si.kwh IS NOT NULL
	        OR EXISTS (SELECT 1 FROM supplier_invoices k
	                    WHERE k.supplier_id = si.supplier_id AND k.kwh IS NOT NULL))
	   AND ` + invoiceOverlapSQL

// ListInvoiceCandidates lists the round's candidate supplier invoices by
// usage period.
func ListInvoiceCandidates(ctx context.Context, q Querier, clubID, roundID string) ([]InvoiceCandidate, error) {
	if _, err := GetRound(ctx, q, clubID, roundID); err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, invoiceCandidateSQL+` ORDER BY COALESCE(si.period_from, si.invoice_date), si.invoice_number, si.id`,
		clubID, roundID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []InvoiceCandidate{}
	for rows.Next() {
		var (
			c                 InvoiceCandidate
			invDate, from, to *time.Time
			selected          *bool
		)
		if err := rows.Scan(&c.ID, &c.SupplierName, &c.InvoiceNumber, &invDate, &from, &to, &c.Amount, &c.KWh,
			&selected, &c.TakenBy, &c.BankRowID, &c.RowRound); err != nil {
			return nil, err
		}
		c.InvoiceDate, c.PeriodFrom, c.PeriodTo = formatDatePtr(invDate), formatDatePtr(from), formatDatePtr(to)
		c.Selected = selected != nil && *selected
		out = append(out, c)
	}
	return out, rows.Err()
}

// SetRoundInvoices replaces the supplier invoices the draft round counts.
// Each must be a candidate, in no other round, and not paid by a bank row
// another round counts. A bank row of this round that paid a ticked invoice
// is unticked: the invoice is the cost now. The amount and kWh are stored
// as they are now.
func SetRoundInvoices(ctx context.Context, tx pgx.Tx, clubID, roundID string, ids []string) (before, after Round, err error) {
	if before, err = lockDraftRound(ctx, tx, clubID, roundID); err != nil {
		return
	}
	// Lock the invoices to tick (in id order), so a concurrent edit cannot
	// change an amount or kWh between the read below and the insert; the
	// edit then waits and sees the invoice counted (invoice_counted).
	if _, err = tx.Exec(ctx,
		`SELECT id FROM supplier_invoices
		  WHERE club_id = $1 AND id::text = ANY($2::text[]) ORDER BY id FOR SHARE`,
		clubID, lowerIDs(ids)); err != nil {
		return
	}
	cands, err := ListInvoiceCandidates(ctx, tx, clubID, before.ID)
	if err != nil {
		return
	}
	byID := make(map[string]InvoiceCandidate, len(cands))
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
		switch {
		case !ok:
			err = refuse(CodeInvoiceNotCandidate, "an invoice has no amount or kWh, or bills no usage in the cost period")
		case c.TakenBy != nil:
			err = refuse(CodeInvoiceTaken, "an invoice already counts in another round")
		case c.RowRound != nil && *c.RowRound != before.ID:
			err = refuse(CodeInvoiceRowCounted, "the bank row that paid an invoice counts in another round")
		}
		if err != nil {
			return
		}
	}
	if _, err = tx.Exec(ctx, `DELETE FROM power_billing_round_supplier_invoices WHERE round_id = $1`, before.ID); err != nil {
		return
	}
	for id := range seen {
		if c := byID[id]; c.RowRound != nil {
			if _, err = tx.Exec(ctx,
				`DELETE FROM power_billing_round_bank_rows b USING supplier_invoices si
				  WHERE b.round_id = $1 AND si.id = $2 AND b.bank_row_id = si.bank_import_row_id`,
				before.ID, id); err != nil {
				return
			}
		}
	}
	for id := range seen {
		if _, err = tx.Exec(ctx,
			`INSERT INTO power_billing_round_supplier_invoices (round_id, invoice_id, club_id, amount, kwh)
			 VALUES ($1, $2, $3, $4, $5)`, before.ID, id, clubID, byID[id].Amount, byID[id].KWh); err != nil {
			if isUniqueViolation(err, "idx_power_billing_round_supplier_invoices_invoice") {
				err = refuse(CodeInvoiceTaken, "an invoice already counts in another round")
			}
			return
		}
	}
	after, err = GetRound(ctx, tx, clubID, before.ID)
	return
}

func lowerIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, strings.ToLower(strings.TrimSpace(id)))
	}
	return out
}

// kwhOverlap reports whether two of the round's ticked invoices that carry
// kWh bill overlapping usage (by usage period, or invoice date when one
// names none): their kWh may be the same power counted twice, as with an
// energy invoice and a grid invoice for the same month.
func kwhOverlap(ctx context.Context, q Querier, roundID string) (bool, error) {
	var overlap bool
	err := q.QueryRow(ctx,
		`SELECT EXISTS (
		   SELECT 1
		     FROM power_billing_round_supplier_invoices a
		     JOIN supplier_invoices sa ON sa.id = a.invoice_id
		     JOIN power_billing_round_supplier_invoices b ON b.round_id = a.round_id AND b.invoice_id > a.invoice_id
		     JOIN supplier_invoices sb ON sb.id = b.invoice_id
		    WHERE a.round_id::text = $1 AND a.kwh IS NOT NULL AND b.kwh IS NOT NULL
		      AND COALESCE(sa.period_from, sa.invoice_date) <= COALESCE(sb.period_to, sb.invoice_date)
		      AND COALESCE(sb.period_from, sb.invoice_date) <= COALESCE(sa.period_to, sa.invoice_date))`,
		roundID).Scan(&overlap)
	return overlap, err
}
