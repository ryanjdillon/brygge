package accounting

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/brygge-klubb/brygge/internal/membership"
)

// Undo of a booked bank row (BRY-735, ACC-22): "Angre bilag" on the Bilag
// page. The undo itself is unassignBankRow; this file holds what it reports
// (the bilag, rows, fakturas and supplier invoices it touches), the dry run
// the confirm dialog reads, and the refusals that keep it from breaking a
// record that depends on the booking.

// UndoEntry is a bilag the undo reverses (posted) or deletes (draft).
type UndoEntry struct {
	ID          string  `json:"id"`
	EntryNumber int     `json:"entry_number"`
	Status      string  `json:"status"`
	EntryDate   string  `json:"entry_date"`
	Amount      float64 `json:"amount"`
	Description string  `json:"description"`
}

// UndoRow is a bank row the undo puts back in Tildel.
type UndoRow struct {
	ID          string  `json:"id"`
	RowDate     string  `json:"row_date"`
	Amount      float64 `json:"amount"`
	Description string  `json:"description"`
	// Dismissed: the incoming side of a refund pair. It keeps its dismissal
	// and goes back to the Refusjoner list, not to Tildel.
	Dismissed bool `json:"dismissed"`
}

// UndoFaktura is a faktura whose bank payment the undo removes.
type UndoFaktura struct {
	ID            string `json:"id"`
	InvoiceNumber int    `json:"invoice_number"`
}

// UndoSupplierInvoice is a supplier invoice the undo unlinks from the bilag,
// so it waits for a bank payment again. Its PDF and fields stay.
type UndoSupplierInvoice struct {
	ID            string   `json:"id"`
	Supplier      string   `json:"supplier"`
	InvoiceNumber string   `json:"invoice_number"`
	Amount        *float64 `json:"amount"`
}

// BankUndoPreview is what an undo of the row would do, for the confirm
// dialog. Refusal is set (with RefusalCode) when the undo would be refused;
// the lists then say what it would have touched.
type BankUndoPreview struct {
	Entries          []UndoEntry           `json:"entries"`
	Rows             []UndoRow             `json:"rows"`
	Fakturas         []UndoFaktura         `json:"fakturas"`
	SupplierInvoices []UndoSupplierInvoice `json:"supplier_invoices"`
	VippsRows        int                   `json:"vipps_rows"`
	StripePayout     bool                  `json:"stripe_payout"`
	RefusalCode      string                `json:"refusal_code,omitempty"`
	Refusal          string                `json:"refusal,omitempty"`
}

// Refusal codes of a bank row undo.
const (
	BankUndoPeriodClosed    = "period_closed"
	BankUndoReferencePeriod = "reference_period"
	BankUndoPowerRound      = "power_round"
	BankUndoFakturaCredit   = "faktura_credit"
	BankUndoFakturaRefund   = "faktura_refund"
	BankUndoMembershipJoin  = "faktura_membership"
	BankUndoProviderEntry   = "provider_entry"
	// BankUndoRowChanged: the row's booking changed between the read and
	// the row lock (another undo or a rebooking won); reload and try again.
	BankUndoRowChanged = "row_changed"
)

// ErrBankUndoRefused matches every *BankUndoRefusal.
var ErrBankUndoRefused = errors.New("the bank row booking cannot be undone")

// BankUndoRefusal is why an undo of a booked bank row is refused. Msg is a
// full Norwegian sentence for the treasurer. A closed period also matches
// ErrPeriodClosed and a reference year ErrReferencePeriod, so callers that
// test for those keep working.
type BankUndoRefusal struct {
	Code string
	Msg  string
	base error
}

func (e *BankUndoRefusal) Error() string { return e.Msg }

// Is makes errors.Is(err, ErrBankUndoRefused) hold, and the period errors
// for the period refusals.
func (e *BankUndoRefusal) Is(target error) bool {
	return target == ErrBankUndoRefused || (e.base != nil && target == e.base)
}

func bankUndoRefusal(code, msg string) *BankUndoRefusal {
	return &BankUndoRefusal{Code: code, Msg: msg}
}

// PreviewUnassignBankRow is a dry run of UnassignBankRow: it runs the whole
// undo in a transaction it rolls back, so the dialog shows exactly what the
// undo would reverse and release, or why it would be refused. It takes the
// same row and entry locks for that moment.
func (s *Service) PreviewUnassignBankRow(ctx context.Context, clubID, actorID, bankRowID string) (BankUndoPreview, error) {
	res, err := s.unassignBankRow(ctx, clubID, actorID, bankRowID, true)
	p := BankUndoPreview{
		Entries:          nonNil(res.Entries),
		Rows:             nonNil(res.Rows),
		Fakturas:         nonNil(res.Fakturas),
		SupplierInvoices: nonNil(res.SupplierInvoices),
		VippsRows:        len(res.ReleasedVippsRowIDs),
		StripePayout:     res.StripePayoutReleased,
	}
	var refusal *BankUndoRefusal
	if errors.As(err, &refusal) {
		p.RefusalCode, p.Refusal = refusal.Code, refusal.Msg
		return p, nil
	}
	return p, err
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// undoRowsTx reads the bank rows an undo of bankRowID releases: the row, the
// rows its faktura (invoiceID) or entry (entryID) is shared with, and the
// other row of a refund pair (refund_paired_with), booked or not. A refund
// pair is two entries, one per row (PairRefund); undoing one side alone would
// leave the other entry's 1500 line with nothing against it, so both go
// together. The rows are locked FOR UPDATE (in id order), and the entries
// are read from the locked rows, so a concurrent rebooking cannot slip in:
// a row released meanwhile is ErrBankRowNotAssigned, a row on another
// entry is refused (row_changed).
func undoRowsTx(ctx context.Context, tx pgx.Tx, clubID, bankRowID, invoiceID, entryID string) (rows []UndoRow, entryIDs, invoiceIDs []string, err error) {
	q, err := tx.Query(ctx,
		`WITH base AS (
		     SELECT b.id, b.refund_paired_with
		       FROM bank_import_rows b
		      WHERE b.club_id = $1
		        AND (b.id = $2
		             OR ($3 <> '' AND b.invoice_id::text = $3)
		             OR b.journal_entry_id::text = $4))
		 SELECT r.id::text, r.row_date::text, r.amount::float8, COALESCE(r.description, ''),
		        r.dismissed_at IS NOT NULL, COALESCE(r.journal_entry_id::text, ''), COALESCE(r.invoice_id::text, '')
		   FROM bank_import_rows r
		  WHERE r.club_id = $1
		    AND (r.id IN (SELECT id FROM base)
		         OR r.id IN (SELECT refund_paired_with FROM base WHERE refund_paired_with IS NOT NULL))
		  ORDER BY r.id
		  FOR UPDATE OF r`,
		clubID, bankRowID, invoiceID, entryID)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("load undo rows: %w", err)
	}
	defer q.Close()
	ownEntry := ""
	for q.Next() {
		var r UndoRow
		var entry, inv string
		if err := q.Scan(&r.ID, &r.RowDate, &r.Amount, &r.Description, &r.Dismissed, &entry, &inv); err != nil {
			return nil, nil, nil, fmt.Errorf("scan undo row: %w", err)
		}
		if r.ID == bankRowID {
			ownEntry = entry
		}
		rows = append(rows, r)
		if entry != "" {
			entryIDs = append(entryIDs, entry)
		}
		if inv != "" {
			invoiceIDs = append(invoiceIDs, inv)
		}
	}
	if err := q.Err(); err != nil {
		return nil, nil, nil, fmt.Errorf("load undo rows: %w", err)
	}
	if ownEntry == "" {
		// A concurrent undo (of a sibling, say) released the row first.
		return nil, nil, nil, ErrBankRowNotAssigned
	}
	if ownEntry != entryID {
		return nil, nil, nil, bankUndoRefusal(BankUndoRowChanged,
			"Bankraden er endret siden du åpnet den (bokført på nytt eller angret). Last siden på nytt og prøv igjen.")
	}
	slices.SortFunc(rows, func(a, b UndoRow) int {
		if c := strings.Compare(a.RowDate, b.RowDate); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	slices.Sort(entryIDs)
	slices.Sort(invoiceIDs)
	return rows, slices.Compact(entryIDs), slices.Compact(invoiceIDs), nil
}

// lockUndoEntriesTx locks the entries FOR UPDATE in id order (waiting out a
// concurrent post, so a draft read here is not posted behind the undo's back)
// and reads them for the report.
func lockUndoEntriesTx(ctx context.Context, tx pgx.Tx, clubID string, entryIDs []string) ([]UndoEntry, error) {
	q, err := tx.Query(ctx,
		`SELECT je.id::text, je.entry_number, je.status::text, je.entry_date::text,
		        (SELECT COALESCE(SUM(jl.debit), 0)::float8 FROM journal_lines jl WHERE jl.journal_entry_id = je.id),
		        je.description
		   FROM journal_entries je
		  WHERE je.club_id = $1 AND je.id = ANY($2::uuid[])
		  ORDER BY je.id
		  FOR UPDATE`,
		clubID, entryIDs)
	if err != nil {
		return nil, fmt.Errorf("load bookings: %w", err)
	}
	out, err := pgx.CollectRows(q, func(r pgx.CollectableRow) (UndoEntry, error) {
		var e UndoEntry
		err := r.Scan(&e.ID, &e.EntryNumber, &e.Status, &e.EntryDate, &e.Amount, &e.Description)
		return e, err
	})
	if err != nil {
		return nil, fmt.Errorf("load bookings: %w", err)
	}
	slices.SortFunc(out, func(a, b UndoEntry) int { return a.EntryNumber - b.EntryNumber })
	return out, nil
}

// refuseBankUndoTx refuses an undo that would break a record the booking
// carries, before anything is written. The entries are locked; the fakturas
// are locked here (FOR NO KEY UPDATE, the lock a credit note takes on its
// faktura), so no credit note or refund can land between the check and the
// reopen.
func refuseBankUndoTx( //nolint:cyclop // one guard per dependent record, each with its own message
	ctx context.Context, tx pgx.Tx, clubID string, rowIDs []string, entries []UndoEntry, fakturaIDs []string,
) error {
	entryIDs := make([]string, 0, len(entries))
	for _, e := range entries {
		entryIDs = append(entryIDs, e.ID)
		if e.Status != "posted" {
			continue
		}
		// A posted bilag is reversed in its own period, which must be open.
		var year int
		var status string
		if err := tx.QueryRow(ctx,
			`SELECT fp.year, fp.status FROM journal_entries je
			   JOIN fiscal_periods fp ON fp.id = je.fiscal_period_id
			  WHERE je.id = $1`, e.ID,
		).Scan(&year, &status); err != nil {
			return fmt.Errorf("checking period: %w", err)
		}
		if status != "open" {
			return &BankUndoRefusal{Code: BankUndoPeriodClosed, base: ErrPeriodClosed, Msg: fmt.Sprintf(
				"Bilag %d er bokført i %d, og året er lukket. Et lukket år endres ikke: "+
					"rett feilen med et nytt bilag i et åpent år.", e.EntryNumber, year)}
		}
	}

	// A power billing round counts the payment as power cost (ACC-18), by
	// its bank row or by the supplier invoice linked to it.
	var period, roundStatus string
	err := tx.QueryRow(ctx,
		`SELECT to_char(r.period_start, 'DD.MM.YYYY') || '–' || to_char(r.period_end, 'DD.MM.YYYY'), r.status
		   FROM power_billing_rounds r
		  WHERE r.club_id = $1
		    AND (EXISTS (SELECT 1 FROM power_billing_round_bank_rows pb
		                  WHERE pb.round_id = r.id AND pb.bank_row_id = ANY($2::uuid[]))
		         OR EXISTS (SELECT 1 FROM power_billing_round_supplier_invoices ps
		                      JOIN supplier_invoices si ON si.id = ps.invoice_id
		                     WHERE ps.round_id = r.id
		                       AND (si.bank_import_row_id = ANY($2::uuid[]) OR si.journal_entry_id = ANY($3::uuid[]))))
		  ORDER BY r.period_start LIMIT 1`,
		clubID, rowIDs, entryIDs,
	).Scan(&period, &roundStatus)
	switch {
	case err == nil:
		if roundStatus == "draft" {
			return bankUndoRefusal(BankUndoPowerRound, fmt.Sprintf(
				"Betalingen telles som strømkostnad i strømavregningen for %s. "+
					"Fjern den fra avregningen (kladd) under Strøm først, så kan du angre bilaget.", period))
		}
		return bankUndoRefusal(BankUndoPowerRound, fmt.Sprintf(
			"Betalingen telles som strømkostnad i den utstedte strømavregningen for %s. "+
				"Avregningen kan ikke endres, så bilaget angres ikke: rett feilen med et nytt bilag.", period))
	case !errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("checking power rounds: %w", err)
	}

	// An entry a card refund or a Stripe transaction books is undone from
	// its own row, never from the bank (ErrStripeSourcedEntry).
	var providerEntry bool
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM payment_refunds WHERE club_id = $1 AND journal_entry_id = ANY($2::uuid[]))
		     OR EXISTS (SELECT 1 FROM stripe_balance_transactions
		                 WHERE club_id = $1 AND journal_entry_id = ANY($2::uuid[])
		                   AND reporting_category <> 'payout')`,
		clubID, entryIDs,
	).Scan(&providerEntry); err != nil {
		return fmt.Errorf("checking provider links: %w", err)
	}
	if providerEntry {
		return bankUndoRefusal(BankUndoProviderEntry,
			"Bilaget bokfører også en kortbetaling eller refusjon. Angre den fra Stripe-transaksjonen under Bank og Vipps først.")
	}

	sorted := slices.Clone(fakturaIDs)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	if err := lockFakturasTx(ctx, tx, clubID, sorted); err != nil {
		return err
	}
	for _, id := range sorted {
		var number int
		var credits, refunds []string
		var purpose *string
		if err := tx.QueryRow(ctx,
			`SELECT i.invoice_number, i.purpose,
			        ARRAY(SELECT cn.invoice_number::text FROM invoices cn
			               WHERE cn.credits_invoice_id = i.id AND cn.status <> 'voided'
			               ORDER BY cn.invoice_number),
			        ARRAY(SELECT rd.id::text FROM refund_documents rd WHERE rd.invoice_id = i.id)
			   FROM invoices i WHERE i.id = $1 AND i.club_id = $2`,
			id, clubID,
		).Scan(&number, &purpose, &credits, &refunds); err != nil {
			return fmt.Errorf("checking faktura: %w", err)
		}
		// A join faktura's payment granted the membership (linkInvoicePayment,
		// membership.GrantForInvoiceInSavepoint). Reopening the faktura would
		// leave a member who has not paid, and there is no safe revoke.
		if purpose != nil && *purpose == membership.Purpose {
			return bankUndoRefusal(BankUndoMembershipJoin, fmt.Sprintf(
				"Faktura %d er en innmeldingsfaktura, og betalingen ga medlemskap. Bilaget angres ikke, "+
					"for da ville medlemskapet stå uten betaling: rett feilen med et nytt bilag.", number))
		}
		// A credit note made from a paid faktura is credit owed to the
		// member (ACC-21); with the faktura unpaid it would have to be
		// deducted from it instead, so the faktura is not reopened under it.
		if len(credits) > 0 {
			return bankUndoRefusal(BankUndoFakturaCredit, fmt.Sprintf(
				"Faktura %d har kreditnota %s. En faktura med kreditnota åpnes ikke igjen, "+
					"så bilaget angres ikke: rett feilen med et nytt bilag.", number, strings.Join(credits, ", ")))
		}
		if len(refunds) > 0 {
			return bankUndoRefusal(BankUndoFakturaRefund, fmt.Sprintf(
				"Faktura %d har en bokført refusjon. Angre refusjonen først, så kan du angre bilaget.", number))
		}
	}
	return nil
}

// releaseSupplierInvoicesTx unlinks the supplier invoices booked on the
// entries or paid by the rows: they wait for a bank payment again and can be
// matched and booked anew. The PDF and the fields stay; the bilag that
// voided keeps its voucher. Before the draft delete, which would set
// journal_entry_id to NULL and hide the link.
func releaseSupplierInvoicesTx(ctx context.Context, tx pgx.Tx, clubID string, entryIDs, rowIDs []string) ([]UndoSupplierInvoice, error) {
	q, err := tx.Query(ctx,
		`UPDATE supplier_invoices si
		    SET journal_entry_id = NULL, bank_import_row_id = NULL, booked_at = NULL, booked_by = NULL,
		        updated_at = now()
		  WHERE si.club_id = $1
		    AND (si.journal_entry_id = ANY($2::uuid[]) OR si.bank_import_row_id = ANY($3::uuid[]))
		RETURNING si.id::text, COALESCE((SELECT s.name FROM suppliers s WHERE s.id = si.supplier_id), ''),
		          si.invoice_number, si.amount::float8`,
		clubID, entryIDs, rowIDs)
	if err != nil {
		return nil, fmt.Errorf("release supplier invoices: %w", err)
	}
	out, err := pgx.CollectRows(q, func(r pgx.CollectableRow) (UndoSupplierInvoice, error) {
		var si UndoSupplierInvoice
		err := r.Scan(&si.ID, &si.Supplier, &si.InvoiceNumber, &si.Amount)
		return si, err
	})
	if err != nil {
		return nil, fmt.Errorf("release supplier invoices: %w", err)
	}
	slices.SortFunc(out, func(a, b UndoSupplierInvoice) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

// fakturaNumbersTx reads the numbers of the fakturas the undo reopened.
func fakturaNumbersTx(ctx context.Context, tx pgx.Tx, clubID string, ids []string) ([]UndoFaktura, error) {
	q, err := tx.Query(ctx,
		`SELECT id::text, invoice_number FROM invoices WHERE club_id = $1 AND id = ANY($2::uuid[]) ORDER BY invoice_number`,
		clubID, ids)
	if err != nil {
		return nil, fmt.Errorf("faktura numbers: %w", err)
	}
	out, err := pgx.CollectRows(q, func(r pgx.CollectableRow) (UndoFaktura, error) {
		var f UndoFaktura
		err := r.Scan(&f.ID, &f.InvoiceNumber)
		return f, err
	})
	if err != nil {
		return nil, fmt.Errorf("faktura numbers: %w", err)
	}
	return out, nil
}
