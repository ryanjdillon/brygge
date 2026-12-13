package accounting

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/brygge-klubb/brygge/internal/finance"
)

// DIL-392 Phase 1: per-row manual reconciliation.
//
// This file owns the mutating service methods that back the new
// /admin/accounting/bank-rows/* endpoints. Reads (list / count /
// suggestions / potential-invoices) live in bank_row_queue.go.
//
// Invariants the methods preserve, mirroring banksync.go:
//   - journal_entry_id IS NOT NULL ⇒ row is reconciled. Both queues
//     and auto-matchers honour this; no parallel "manually_assigned"
//     flag.
//   - dismissed_at IS NOT NULL ⇒ row is permanently excluded from the
//     queue but kept for audit. (CHECK constraint requires all three
//     dismissed_* columns travel together.)
//   - linkInvoicePayment is the only path that touches
//     invoices.payment_id; same reuse here as in the auto-match path.

// Allowed dismissal reasons. Mirrors the CHECK constraint on
// bank_import_rows.dismissed_reason. Validated in handler input
// parsing too — defense in depth.
var allowedDismissReasons = map[string]bool{
	"bounced":           true,
	"internal_transfer": true,
	"duplicate":         true,
	"double_payment":    true,
	"bank_fee":          true,
	"refund_or_credit":  true,
	"overpayment":       true,
	"unidentifiable":    true,
	"test_transaction":  true,
	// superseded: a provisional "Bokført på vei" placeholder row that
	// the bank later replaced with a fully-attributed settled row
	// (DIL-325). Lets the treasurer clear the stale placeholder without
	// touching journal entries.
	"superseded": true,
}

// IsValidDismissReason returns true when r is one of the values allowed
// by the bank_row_dismissal CHECK. Handlers use this to reject invalid
// input before the DB does.
func IsValidDismissReason(r string) bool {
	return allowedDismissReasons[r]
}

// AssignBankRowToInvoice creates a balanced bank-DR / receivables-CR
// journal entry for the row, marks the row reconciled, and calls
// linkInvoicePayment so the dashboard reflects the payment. Returns
// the new journal entry ID for the audit log.
//
// Errors when the bank row is already reconciled or dismissed, the
// invoice is already paid or voided, or the fiscal period for the
// row's date is closed.
func (s *Service) AssignBankRowToInvoice(
	ctx context.Context, clubID, actorID, bankRowID, invoiceID string,
) (string, error) {
	entryID, _, err := s.assignBankRowToInvoice(ctx, clubID, actorID, bankRowID, invoiceID, assignOpts{})
	return entryID, err
}

// AssignBankRowToInvoiceRemembering is AssignBankRowToInvoice that can also
// remember the row's payer for the faktura's member (BRY-383). It returns the
// alias it saved, or nil. A conflicting payer is ErrAliasConflict with
// nothing booked unless alias.ConfirmOverride is set.
func (s *Service) AssignBankRowToInvoiceRemembering(
	ctx context.Context, clubID, actorID, bankRowID, invoiceID string, alias PayerAliasRequest,
) (string, *TaughtAlias, error) {
	return s.assignBankRowToInvoice(ctx, clubID, actorID, bankRowID, invoiceID, assignOpts{alias: alias})
}

// assignOpts tunes assignBankRowToInvoice.
type assignOpts struct {
	// alias asks a manual assign to remember the payer.
	alias PayerAliasRequest
	// auto marks a booking by the bank auto-assign rule (BRY-366): it is
	// described as automatic, re-checks inside the faktura lock that the
	// faktura is still the clean single match the rule decided on, never
	// creates a fiscal period, and never books a row a person declined
	// (errAutoDeclined, up front and in the guarded link).
	auto bool
	// periodOverride forces the entry into that period, as an import with
	// a chosen period does for its own rows.
	periodOverride string
}

// assignableBankRow refuses a row a faktura assign must not book: already
// booked, dismissed, or (for bank auto-assign) declined by a person's undo.
func assignableBankRow(booked, dismissed, declined bool) error {
	switch {
	case booked:
		return errBankRowRaced
	case dismissed:
		return errBankRowDismissed
	case declined:
		return errAutoDeclined
	}
	return nil
}

var (
	errInvoiceHasBookedRow = errors.New("invoice already has a booked bank, Vipps or card payment — unassign it first")
	errInvoiceNoLongerOpen = errors.New("invoice is no longer the open faktura for this deposit")
)

func (s *Service) assignBankRowToInvoice(
	ctx context.Context, clubID, actorID, bankRowID, invoiceID string, opts assignOpts,
) (string, *TaughtAlias, error) {
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return "", nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	var (
		rowDate     time.Time
		rowAmount   float64
		rowDesc     string
		counterpart string
		bankAcct    string
		alreadyJrnl bool
		dismissed   bool
		declined    bool
	)
	if err := tx.QueryRow(ctx,
		`SELECT bir.row_date, bir.amount, bir.description, COALESCE(bir.counterpart, ''),
		        bi.bank_account_code,
		        bir.journal_entry_id IS NOT NULL,
		        bir.dismissed_at IS NOT NULL,
		        bir.auto_declined_at IS NOT NULL
		   FROM bank_import_rows bir
		   JOIN bank_imports bi ON bi.id = bir.bank_import_id
		  WHERE bir.id = $1 AND bir.club_id = $2
		    FOR SHARE OF bi`,
		bankRowID, clubID,
	).Scan(&rowDate, &rowAmount, &rowDesc, &counterpart, &bankAcct, &alreadyJrnl, &dismissed, &declined); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil, errors.New("bank row not found")
		}
		return "", nil, fmt.Errorf("load bank row: %w", err)
	}
	if err := assignableBankRow(alreadyJrnl, dismissed, opts.auto && declined); err != nil {
		return "", nil, err
	}
	if rowAmount <= 0 {
		return "", nil, errors.New("assign-invoice requires a positive (incoming) amount; use assign-account for outgoing rows")
	}
	// Before the faktura lock, so the guard's reads never hold it.
	if err := refuseProviderPayouts(ctx, tx, clubID,
		assignRowText{id: bankRowID, description: rowDesc, counterpart: counterpart, cents: toCents(rowAmount)}); err != nil {
		return "", nil, err
	}

	lockOpts := invoiceLockOpts{mode: lockManual, bookingDate: rowDate}
	if opts.auto {
		lockOpts = invoiceLockOpts{mode: lockAutoAssign, rowCents: toCents(rowAmount)}
	}
	if _, err := lockInvoiceThenRowsTx(ctx, tx, clubID, invoiceID, lockOpts, []string{bankRowID}, opts.auto); err != nil {
		return "", nil, err
	}

	var periodID string
	if opts.auto {
		// Never opens a year: a missing year is *noFiscalYearError and a
		// closed or locked period *periodNotOpenError, which bank
		// auto-assign reports in MissingPeriods / ClosedPeriods.
		if periodID, err = openPeriodIn(ctx, tx, clubID, rowDate, opts.periodOverride); err != nil {
			return "", nil, err
		}
	} else {
		var periodStatus string
		periodID, periodStatus, err = resolvePeriodIn(ctx, tx, clubID, rowDate, opts.periodOverride)
		if err != nil {
			return "", nil, fmt.Errorf("resolve period: %w", err)
		}
		if periodStatus != "open" {
			return "", nil, fmt.Errorf("fiscal period for %s is closed; reopen first", rowDate.Format("2006-01-02"))
		}
	}

	// In the lock tx, so a failed link or post rolls the alias back with
	// the entry.
	taught, err := s.teachPayerAlias(ctx, tx, clubID, invoiceID, []string{bankRowID}, opts.alias)
	if err != nil {
		return "", nil, err
	}

	sourceID := bankRowID
	sourceTable := "bank_import_rows"
	desc := fmt.Sprintf("Manuell tildeling: %s", truncate(rowDesc, 200))
	if opts.auto {
		desc = fmt.Sprintf("Automatisk tildeling: %s", truncate(rowDesc, 200))
	}
	entry, cerr := createJournalEntryTx(ctx, tx, CreateJournalEntryInput{
		FiscalPeriodID: periodID,
		EntryDate:      rowDate.Format("2006-01-02"),
		Description:    desc,
		Source:         "bank_import",
		SourceID:       &sourceID,
		SourceTable:    &sourceTable,
		CreatedBy:      actorID,
		ClubID:         clubID,
		Lines: []CreateJournalLineInput{
			{AccountCode: bankAcct, Debit: rowAmount, Credit: 0},
			{AccountCode: receivablesAccountCode, Debit: 0, Credit: rowAmount},
		},
	})
	if cerr != nil {
		return "", nil, fmt.Errorf("create journal: %w", cerr)
	}
	if err := linkAndPostBankRowsTx(ctx, tx, clubID, actorID, entry.ID, []string{bankRowID}, &invoiceID, opts.auto); err != nil {
		return "", nil, err
	}
	// The entry, the row link and the alias commit together; the back-link
	// below updates the faktura, so it runs once the lock is released.
	if err := tx.Commit(ctx); err != nil {
		return "", nil, fmt.Errorf("commit invoice assign: %w", err)
	}

	// linkInvoicePayment outside the tx — it's idempotent and best-effort
	// per the existing DIL-363 contract. A failure here doesn't roll
	// back the GL journal (which is already correct), it just means
	// the dashboard will reflect the GL but not the payments row until
	// a subsequent sync or the operator retries. It runs on
	// postCommitContext, so a cancel right after the commit still links.
	linkCtx, cancel := postCommitContext(ctx)
	defer cancel()
	if err := s.linkInvoicePayment(linkCtx, clubID, invoiceID, rowDate); err != nil {
		s.log.Warn().Err(err).
			Str("invoice_id", invoiceID).
			Str("bank_row_id", bankRowID).
			Msg("AssignBankRowToInvoice: linkInvoicePayment failed; GL is posted but dashboard back-link missing")
	}
	return entry.ID, taught, nil
}

// invoiceLockMode picks which re-checks lockInvoiceForAssign runs once it
// holds the faktura.
type invoiceLockMode int

const (
	// lockManual is a treasurer's assign or a booking that stands in for
	// one (bank row, Stripe charge, Vipps charge, the Vipps settlement
	// reconcile, an order-linked Vipps charge): it refuses a voided
	// (ErrInvoiceVoided), credit-note (ErrInvoiceNotDebt), credited
	// (ErrInvoiceCredited) or paid faktura, one a booked row is recorded
	// against, or an imported one whose receivable isn't in the GL by the
	// booking date (ErrImportedNoOpeningBalance).
	lockManual invoiceLockMode = iota
	// lockAutoAssign adds the auto-assign rule's conditions: still owed,
	// sent, not imported, nothing booked against it (incl. a KID-matched
	// row) and a total equal to the row.
	lockAutoAssign
	// lockKIDCascade is the KID / invoice-number / counterpart cascade of
	// bank import and sync: still owed and nothing booked against it. It
	// has no amount, sent or import condition, because the cascade books
	// any amount and imported fakturas too. A voided, credited or non-debt
	// faktura is errInvoiceNotOpen; one paid or booked is errInvoiceSettled;
	// an imported one without its receivable in the GL is
	// ErrImportedNoOpeningBalance. The cascade's SELECTs never offer an
	// imported faktura today (empty KID), so that check is defence in depth.
	lockKIDCascade
)

// invoiceLockOpts tunes lockInvoiceForAssign.
type invoiceLockOpts struct {
	mode invoiceLockMode
	// rowCents is the payment in øre; lockAutoAssign compares it to the
	// faktura total.
	rowCents int64
	// bookingDate is the date the payment is booked on. lockManual and
	// lockKIDCascade need it to decide whether an imported faktura's
	// receivable is in the GL by then; a zero date is refused as a caller
	// bug rather than silently treated as "no opening balance".
	bookingDate time.Time
}

// ErrImportedNoOpeningBalance means the faktura was imported from the
// previous system and its receivable isn't on 1500 in Brygge's GL by the
// payment's booking date, so crediting 1500 would leave a credit nothing
// offsets (BRY-386). Nothing is booked and the payment stays in Tildel until
// the opening balance is posted. See finance.ImportedReceivableOpenSQL. The
// text is shown to the treasurer as is (Tildel, import row errors), so it is
// a full sentence.
var ErrImportedNoOpeningBalance = errors.New( //nolint:staticcheck // ST1005: a user-facing sentence, see above
	"This faktura was imported from the previous system and its receivable isn't in Brygge's opening balance yet. Book the payment after the opening balance is posted.")

// errInvoiceSettled means the KID cascade found its faktura already settled
// once it held the lock. The row is left in Tildel and counted, not failed:
// it is most likely a double payment.
var errInvoiceSettled = errors.New("invoice is already settled")

// errInvoiceNotOpen means the KID cascade found its faktura voided, credited
// or no longer a debt once it held the lock: the payment is not a double
// payment, but it has nowhere to go and stays in Tildel.
var errInvoiceNotOpen = errors.New("faktura no longer open")

// errInvoicePaid means a manual or Vipps assignment found its faktura already
// paid once it held the lock: a concurrent assignment got there first.
var errInvoicePaid = errors.New("invoice is already paid")

// ErrInvoiceVoided means a manual or Vipps assignment found its faktura
// voided once it held the lock. Nothing is booked; the handlers answer 409
// invoice_voided. Shown as is, so a full Norwegian sentence.
var ErrInvoiceVoided = errors.New( //nolint:staticcheck // ST1005: a user-facing sentence, see above
	"Fakturaen er annullert, så betalingen kan ikke knyttes til den.")

// ErrInvoiceCredited means a manual assignment (bank row, Stripe charge or
// Vipps charge) found its faktura credited in full once it held the lock:
// a live credit note links to it (credits_invoice_id), or the credit notes
// of its card refunds add up to its total (finance.CreditedSQL). Crediting
// 1500 for it again would leave the receivable negative, so nothing is
// booked (BRY-508). The text is shown to the treasurer as is, so it is a
// full Norwegian sentence, like the 409 invoice_credited the handlers answer.
var ErrInvoiceCredited = errors.New( //nolint:staticcheck // ST1005: a user-facing sentence, see above
	"Fakturaen er kreditert, så betalingen kan ikke knyttes til den.")

// ErrInvoiceNotDebt means a manual assignment was aimed at a credit note (a
// faktura whose total is not positive): it is money the club owes back, never
// a receivable a payment can clear. Nothing is booked; the handlers answer
// 409 invoice_not_debt. Shown as is, so a full Norwegian sentence.
var ErrInvoiceNotDebt = errors.New( //nolint:staticcheck // ST1005: a user-facing sentence, see above
	"Fakturaen er en kreditnota, så betalingen kan ikke knyttes til den.")

// assignableInvoiceSQL is true for a faktura a manual assignment can be
// offered: an open receivable (finance.OpenReceivableSQL: a debt, not
// voided, not credited, no payment linked) with no booked row recorded
// against it (invoiceBookedRowSQL). Every suggestion list that offers
// fakturas for assignment filters on it, so the UI does not offer what
// lockInvoiceForAssign (lockManual) would refuse for those reasons.
// online_paid_at is deliberately not a condition: the online charge that set
// it is usually the very payment being assigned.
//
// An imported faktura without its receivable in the opening balance
// (finance.ImportedReceivableOpenSQL) is deliberately still offered. The
// guard refuses the assign (ErrImportedNoOpeningBalance) and the treasurer
// is told to wait for the opening balance; hiding the faktura would make the
// deposit look orphaned and invite booking it to revenue instead.
// lockInvoiceForAssign stays the authority.
func assignableInvoiceSQL(alias string) string {
	return finance.OpenReceivableSQL(alias) + ` AND NOT ` + invoiceBookedRowSQL(alias)
}

// lockInvoiceForAssign locks the faktura for the rest of tx and refuses it
// when it can't take this payment. It returns what is due on the faktura in
// øre: its total less the credit applied to it (finance.AmountDueOreSQL,
// BRY-749), which is what a payment of it must equal.
// Every path that settles a faktura with a bank row or a Vipps charge
// (single and multi-row bank assigns, the bank and Vipps auto-assign rules,
// the KID cascade of bank import and sync) takes it.
//
// The faktura stays locked until the payment is linked and posted, so two
// bookings racing for one faktura (a sync's auto-assign and a manual
// assign of another row, or a Vipps and a bank auto-assign) run one after
// the other, and the second sees the first's booked row. NO KEY UPDATE
// rather than UPDATE: a write that only references the faktura (a foreign
// key on bank_import_rows.invoice_id or vipps_import_rows.invoice_id takes
// KEY SHARE) need not queue behind the lock. The checks run in a second
// statement: one that waited for the lock still reads the rows as they
// were when it started, so it would miss the booking it waited for.
//
// Everything the booking does while the lock is held goes through tx,
// never s.db: period resolution, the entry, the row link and the post. A
// holder that waits for a second pool connection deadlocks once every
// connection belongs to a booking queued on this faktura, and Postgres
// cannot see that wait to break it.
func lockInvoiceForAssign(ctx context.Context, tx pgx.Tx, clubID, invoiceID string, opts invoiceLockOpts) (int64, error) { //nolint:cyclop // one guard per settlement rule, each with its own error; split tracked in BRY-424
	if opts.mode != lockAutoAssign && opts.bookingDate.IsZero() {
		return 0, errors.New("lock invoice: booking date is required")
	}
	if err := tx.QueryRow(ctx,
		`SELECT id FROM invoices WHERE id = $1 AND club_id = $2 FOR NO KEY UPDATE`,
		invoiceID, clubID,
	).Scan(new(string)); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, errors.New("invoice not found")
		}
		return 0, fmt.Errorf("lock invoice: %w", err)
	}
	var (
		invoiceCents  int64
		dueCents      int64
		paid          bool
		invoiceStatus string
		owed          bool
		credited      bool
		sentAndLive   bool
		bookedByRow   bool
		bookedAny     bool
		receivableOK  bool
	)
	if err := tx.QueryRow(ctx,
		`SELECT round(i.total_amount * 100)::bigint, `+finance.AmountDueOreSQL("i")+`, i.payment_id IS NOT NULL, i.status,
		        `+finance.OwedByMemberSQL("i")+`, `+finance.CreditedSQL("i")+`,
		        i.sent_at IS NOT NULL AND i.import_source IS NULL,
		        `+invoiceBookedRowSQL("i")+`,
		        `+invoiceAlreadyBookedSQL("i")+`,
		        `+finance.ImportedReceivableOpenSQL("i", "$3::date")+`
		   FROM invoices i
		  WHERE i.id = $1 AND i.club_id = $2`,
		invoiceID, clubID, opts.bookingDate,
	).Scan(&invoiceCents, &dueCents, &paid, &invoiceStatus, &owed, &credited, &sentAndLive, &bookedByRow, &bookedAny, &receivableOK); err != nil {
		return 0, fmt.Errorf("load invoice: %w", err)
	}
	if opts.mode == lockKIDCascade {
		switch {
		case invoiceStatus == "voided" || credited || invoiceCents <= 0:
			return 0, errInvoiceNotOpen
		case !owed || bookedAny:
			return 0, errInvoiceSettled
		case !receivableOK:
			return 0, ErrImportedNoOpeningBalance
		}
		return dueCents, nil
	}
	switch {
	case invoiceStatus == "voided":
		return 0, ErrInvoiceVoided
	case opts.mode == lockManual && invoiceCents <= 0:
		return 0, ErrInvoiceNotDebt
	case opts.mode == lockManual && credited:
		return 0, ErrInvoiceCredited
	case paid:
		return 0, errInvoicePaid
	case bookedByRow:
		return 0, errInvoiceHasBookedRow
	case opts.mode == lockAutoAssign && (!owed || !sentAndLive || bookedAny || dueCents != opts.rowCents):
		return 0, errInvoiceNoLongerOpen
	case opts.mode == lockManual && !receivableOK:
		return 0, ErrImportedNoOpeningBalance
	}
	return dueCents, nil
}

// settledInvoice is a faktura a booking settles and the date its payment is
// checked against (see invoiceLockOpts.bookingDate).
type settledInvoice struct {
	id          string
	bookingDate time.Time
}

// lockInvoicesForManualAssign locks every faktura a multi-faktura booking
// settles, in id order and in one statement (lockInvoicesTx), and only then
// runs lockInvoiceForAssign's lockManual checks on each, so a booking that
// waited for a lock reads the winner's rows. A faktura named twice is
// checked once, against its earliest date. It takes the fakturas before
// anything else the booking locks (an order, then its attempt), and returns
// each faktura's total in øre.
func lockInvoicesForManualAssign(ctx context.Context, tx pgx.Tx, clubID string, invs []settledInvoice) (map[string]int64, error) {
	byID := make(map[string]time.Time, len(invs))
	for _, inv := range invs {
		if d, ok := byID[inv.id]; !ok || inv.bookingDate.Before(d) {
			byID[inv.id] = inv.bookingDate
		}
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	if err := lockInvoicesTx(ctx, tx, clubID, ids); err != nil {
		return nil, err
	}
	totals := make(map[string]int64, len(ids))
	for _, id := range ids {
		cents, err := lockInvoiceForAssign(ctx, tx, clubID, id, invoiceLockOpts{mode: lockManual, bookingDate: byID[id]})
		if err != nil {
			return nil, err
		}
		totals[id] = cents
	}
	return totals, nil
}

// errNoFiscalPeriod: no fiscal period covers the date, and the caller must
// not create one.
var errNoFiscalPeriod = errors.New("no fiscal period")

// existingPeriodIn is resolvePeriodIn without the auto-create: an automatic
// booking never opens a fiscal year on its own.
func existingPeriodIn(ctx context.Context, q dbtx, clubID string, date time.Time, override string) (id, status string, err error) {
	if override != "" {
		return resolvePeriodIn(ctx, q, clubID, date, override)
	}
	err = q.QueryRow(ctx,
		`SELECT id, status FROM fiscal_periods
		  WHERE club_id = $1 AND $2::date BETWEEN start_date AND end_date
		  ORDER BY start_date DESC
		  LIMIT 1`,
		clubID, date.Format("2006-01-02"),
	).Scan(&id, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", fmt.Errorf("%w for %s", errNoFiscalPeriod, date.Format("2006-01-02"))
	}
	return id, status, err
}

// noFiscalYearError: no fiscal year exists for the booking date, and an
// automatic pass must not open one. The text is shown to the treasurer as the
// reason a payment stays unbooked; errors.Is matches errNoFiscalPeriod.
type noFiscalYearError struct{ year int }

func (e *noFiscalYearError) Error() string { return fmt.Sprintf("ingen regnskapsår for %d", e.year) }

func (e *noFiscalYearError) Is(target error) bool { return target == errNoFiscalPeriod }

// periodNotOpenError: the booking date's fiscal period is closed or locked.
// errors.Is matches ErrVippsPeriodClosed for both, so a locked period is
// refused with its own reason instead of surfacing as the generic
// ErrPeriodClosed from the entry insert.
type periodNotOpenError struct {
	year   int
	status string
}

func (e *periodNotOpenError) Error() string {
	if e.status == "locked" {
		return fmt.Sprintf("regnskapsperioden for %d er låst", e.year)
	}
	return fmt.Sprintf("regnskapsperioden for %d er lukket", e.year)
}

func (e *periodNotOpenError) Is(target error) bool { return target == ErrVippsPeriodClosed }

// existingOpenPeriodIn is the period an automatic booking dated date may use:
// one that already exists and is open. It returns *noFiscalYearError when
// there is none and *periodNotOpenError when it is closed or locked.
func existingOpenPeriodIn(ctx context.Context, q dbtx, clubID string, date time.Time) (string, error) {
	return openPeriodIn(ctx, q, clubID, date, "")
}

// openPeriodIn is existingOpenPeriodIn with an import's period override: when
// override is set, that period (a person's choice of an existing one) is
// loaded instead of the date's, and must be open too. It never creates one.
func openPeriodIn(ctx context.Context, q dbtx, clubID string, date time.Time, override string) (string, error) {
	id, status, err := existingPeriodIn(ctx, q, clubID, date, override)
	if errors.Is(err, errNoFiscalPeriod) {
		return "", &noFiscalYearError{year: date.Year()}
	}
	if err != nil {
		return "", fmt.Errorf("resolving fiscal period: %w", err)
	}
	if status != "open" {
		return "", &periodNotOpenError{year: date.Year(), status: status}
	}
	return id, nil
}

// AssignBankRowToAccount creates a journal entry against an operator-
// picked GL account instead of an invoice. kind selects which side the
// chosen account sits on:
//
//   - kind="expense" — outgoing row (amount < 0). DR account, CR bank.
//     The bank-row amount is treated as positive in the journal.
//   - kind="revenue" — incoming row (amount > 0) that isn't a faktura
//     (e.g. donation, misc income). DR bank, CR account.
//
// Returns the new journal entry ID.
func (s *Service) AssignBankRowToAccount(
	ctx context.Context, clubID, actorID, bankRowID, accountCode, kind, description string,
) (string, error) {
	if kind != "expense" && kind != "revenue" {
		return "", errors.New("kind must be 'expense' or 'revenue'")
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return "", fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)
	entryID, err := AssignBankRowToAccountTx(ctx, tx, clubID, actorID, bankRowID, accountCode, kind, description)
	if err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("commit account assign: %w", err)
	}
	return entryID, nil
}

// AssignBankRowToAccountTx is AssignBankRowToAccount on the caller's
// transaction, which the caller commits. A supplier invoice confirm
// (BRY-731) books through it, so a supplier invoice and a Tildel "Lag
// bilag" make the same bilag; the caller links its own rows and the
// voucher in the same transaction. The caller must not hold locks that a
// booking takes later in its order (see lockBookableBankRowsTx).
func AssignBankRowToAccountTx(
	ctx context.Context, tx pgx.Tx, clubID, actorID, bankRowID, accountCode, kind, description string,
) (string, error) {
	return assignBankRowToAccountTx(ctx, tx, clubID, actorID, bankRowID, accountCode, kind, description, personBooking)
}

// assignBankRowToAccountTx is AssignBankRowToAccountTx for a person
// (personBooking) or an automatic pass (automaticBooking). An automatic
// booking posts into an existing open period only and refuses a row a
// person declined (errAutoDeclined), up front and in its guarded link.
func assignBankRowToAccountTx( //nolint:cyclop // validate, lock and post one bank row in a single transaction; split tracked in BRY-424
	ctx context.Context, tx pgx.Tx, clubID, actorID, bankRowID, accountCode, kind, description string, mode bookingMode,
) (string, error) {
	if kind != "expense" && kind != "revenue" {
		return "", errors.New("kind must be 'expense' or 'revenue'")
	}

	var (
		rowDate     time.Time
		rowAmount   float64
		rowDesc     string
		counterpart string
		bankAcct    string
		alreadyJrnl bool
		dismissed   bool
		declined    bool
	)
	if err := tx.QueryRow(ctx,
		`SELECT bir.row_date, bir.amount, bir.description, COALESCE(bir.counterpart, ''),
		        bi.bank_account_code,
		        bir.journal_entry_id IS NOT NULL,
		        bir.dismissed_at IS NOT NULL,
		        bir.auto_declined_at IS NOT NULL
		   FROM bank_import_rows bir
		   JOIN bank_imports bi ON bi.id = bir.bank_import_id
		  WHERE bir.id = $1 AND bir.club_id = $2
		    FOR SHARE OF bi`,
		bankRowID, clubID,
	).Scan(&rowDate, &rowAmount, &rowDesc, &counterpart, &bankAcct, &alreadyJrnl, &dismissed, &declined); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", errors.New("bank row not found")
		}
		return "", fmt.Errorf("load bank row: %w", err)
	}
	if err := assignableBankRow(alreadyJrnl, dismissed, mode.auto && declined); err != nil {
		return "", err
	}
	if err := refuseProviderPayouts(ctx, tx, clubID,
		assignRowText{id: bankRowID, description: rowDesc, counterpart: counterpart, cents: toCents(rowAmount)}); err != nil {
		return "", err
	}
	if kind == "expense" && rowAmount >= 0 {
		return "", errors.New("expense kind requires a negative (outgoing) amount")
	}
	if kind == "revenue" && rowAmount <= 0 {
		return "", errors.New("revenue kind requires a positive (incoming) amount")
	}
	// The booking lock order: the import (FOR SHARE, above), the row, then
	// the period and the bilag number, all on this one transaction (BRY-433:
	// nothing here waits for a second pool connection).
	if err := lockBookableBankRowsTx(ctx, tx, clubID, []string{bankRowID}, mode.auto); err != nil {
		return "", err
	}
	periodID, err := bankRowAccountPeriod(ctx, tx, clubID, rowDate, mode.policy)
	if err != nil {
		return "", err
	}

	// Validate the picked account exists for this club.
	var accountExists bool
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM accounts WHERE club_id = $1 AND code = $2 AND is_active)`,
		clubID, accountCode,
	).Scan(&accountExists); err != nil {
		return "", fmt.Errorf("validate account: %w", err)
	}
	if !accountExists {
		return "", fmt.Errorf("account %s not found in chart of accounts", accountCode)
	}

	absAmount := rowAmount
	if absAmount < 0 {
		absAmount = -absAmount
	}
	lines := []CreateJournalLineInput{
		{AccountCode: bankAcct, Debit: absAmount, Credit: 0},
		{AccountCode: accountCode, Debit: 0, Credit: absAmount},
	}
	if kind == "expense" {
		lines = []CreateJournalLineInput{
			{AccountCode: accountCode, Debit: absAmount, Credit: 0},
			{AccountCode: bankAcct, Debit: 0, Credit: absAmount},
		}
	}

	sourceID := bankRowID
	sourceTable := "bank_import_rows"
	desc := fmt.Sprintf("Manuell tildeling: %s", truncate(rowDesc, 200))
	if description != "" {
		desc = truncate(description, 220)
	}
	entry, cerr := createJournalEntryTx(ctx, tx, CreateJournalEntryInput{
		FiscalPeriodID: periodID,
		EntryDate:      rowDate.Format("2006-01-02"),
		Description:    desc,
		Source:         "bank_import",
		SourceID:       &sourceID,
		SourceTable:    &sourceTable,
		CreatedBy:      actorID,
		ClubID:         clubID,
		Lines:          lines,
	})
	if cerr != nil {
		return "", fmt.Errorf("create journal: %w", cerr)
	}
	// Link, post and lift the decline on this transaction: a failure rolls
	// it all back, so there is no draft to discard.
	if err := linkAndPostBankRowsTx(ctx, tx, clubID, actorID, entry.ID, []string{bankRowID}, nil, mode.auto); err != nil {
		return "", err
	}
	return entry.ID, nil
}

// bankRowAccountPeriod is the open period an account booking dated date
// posts into. A person's booking (periodMayCreate) may create the year; an
// automatic one (periodExistingOnly) uses an existing open period only and
// returns *noFiscalYearError or *periodNotOpenError otherwise.
func bankRowAccountPeriod(ctx context.Context, tx pgx.Tx, clubID string, date time.Time, policy periodPolicy) (string, error) {
	if policy == periodExistingOnly {
		return existingOpenPeriodIn(ctx, tx, clubID, date)
	}
	periodID, status, err := resolvePeriodIn(ctx, tx, clubID, date, "")
	if err != nil {
		return "", fmt.Errorf("resolve period: %w", err)
	}
	if status != "open" {
		return "", fmt.Errorf("fiscal period for %s is closed", date.Format("2006-01-02"))
	}
	return periodID, nil
}

// errBankRowRaced means another booking linked the row first.
var errBankRowRaced = errors.New("bank row already reconciled — unassign first")

// errBankRowDismissed means the row is dismissed (also when a person
// dismissed it while the booking waited for its lock).
var errBankRowDismissed = errors.New("bank row is dismissed")

// ErrDuplicateBankRows refuses a multi-row booking that names one row more
// than once: each row would get its own entry, booking it twice. Handlers
// answer 400.
var ErrDuplicateBankRows = errors.New("a bank row is named more than once")

// canonicalBankRowIDs parses every id (so one id in two spellings is one id)
// and refuses fewer than minRows ids, a malformed id (ErrBankRowNotFound) or
// a repeated one (ErrDuplicateBankRows).
func canonicalBankRowIDs(rowIDs []string, minRows int) ([]string, error) {
	if len(rowIDs) < minRows {
		return nil, errors.New("use assign-invoice for single rows")
	}
	seen := make(map[string]bool, len(rowIDs))
	out := make([]string, 0, len(rowIDs))
	for _, id := range rowIDs {
		u, err := uuid.Parse(id)
		if err != nil {
			return nil, ErrBankRowNotFound
		}
		c := u.String()
		if seen[c] {
			return nil, ErrDuplicateBankRows
		}
		seen[c] = true
		out = append(out, c)
	}
	return out, nil
}

// linkAndPostBankRowsTx links a booking's entry to its bank rows and posts
// it, inside the caller's transaction (which holds the rows' locks): a
// failed link or post rolls back with the entry, so there is nothing to
// unlink or discard. The link is guarded on each row still being unbooked
// and not dismissed, so of two concurrent bookings exactly one links, and
// all rows link or none do. auto (bank auto-assign) refuses a row a person
// declined (errAutoDeclined); otherwise the decline is lifted once the entry
// is posted.
func linkAndPostBankRowsTx(ctx context.Context, tx pgx.Tx, clubID, actorID, entryID string, bankRowIDs []string, invoiceID *string, auto bool) error {
	if err := linkBankRowsTx(ctx, tx, clubID, entryID, bankRowIDs, invoiceID, auto); err != nil {
		return err
	}
	if err := postJournalEntryTx(ctx, tx, clubID, entryID, actorID); err != nil {
		return fmt.Errorf("post journal: %w", err)
	}
	return liftBankRowsDeclineIn(ctx, tx, clubID, entryID)
}

// lockBookableBankRowsTx locks the bank rows a booking will link (FOR UPDATE,
// in id order) and re-checks, under the lock, that each is still unbooked and
// not dismissed (the link's own guard) and, for auto, not declined by a
// person. A row that is not is errBankRowRaced (errAutoDeclined for a
// declined one).
//
// Every booking that links bank rows takes its locks in one order: the
// import FOR SHARE (where the bank account it posts on is read, BRY-674),
// the faktura (lockInvoiceForAssign) if it settles one, then the bank rows,
// then the period (resolve or create) and the bilag number
// (createJournalEntryTx). Paths that lock a row and its import in one
// statement take the share lock with the row; see invariants.md "Bookings
// that link bank rows lock in one order" for why that cannot deadlock.
// The bilag number is held by its unique index until the transaction ends,
// so a booking that numbered its entry before it locked its rows deadlocks
// with one that locked the rows first and then waits for a number (BRY-672).
func lockBookableBankRowsTx(ctx context.Context, tx pgx.Tx, clubID string, bankRowIDs []string, auto bool) error {
	ids := slices.Clone(bankRowIDs)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	q := `SELECT id::text FROM bank_import_rows
	       WHERE id = ANY($1::uuid[]) AND club_id = $2
	         AND journal_entry_id IS NULL AND dismissed_at IS NULL`
	if auto {
		q += ` AND auto_declined_at IS NULL`
	}
	rows, err := tx.Query(ctx, q+` ORDER BY id FOR UPDATE`, ids, clubID)
	if err != nil {
		return fmt.Errorf("lock bank rows: %w", err)
	}
	locked, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("lock bank rows: %w", err)
	}
	if len(locked) == len(ids) {
		return nil
	}
	var booked, dismissed bool
	if err := tx.QueryRow(ctx,
		`SELECT COALESCE(bool_or(journal_entry_id IS NOT NULL), false), COALESCE(bool_or(dismissed_at IS NOT NULL), false)
		   FROM bank_import_rows WHERE id = ANY($1::uuid[]) AND club_id = $2`,
		ids, clubID,
	).Scan(&booked, &dismissed); err != nil {
		return fmt.Errorf("re-reading bank rows: %w", err)
	}
	if dismissed && !booked {
		return errBankRowDismissed
	}
	if auto && !booked {
		if declined, derr := bankRowDeclinedIn(ctx, tx, clubID, ids); derr != nil {
			return derr
		} else if declined {
			return errAutoDeclined
		}
	}
	return errBankRowRaced
}

// lockInvoiceThenRowsTx is the start of every faktura assign of bank rows,
// in the booking lock order: the faktura (lockInvoiceForAssign, whose total
// in øre it returns), then the rows (lockBookableBankRowsTx). The period and
// the bilag number come after it.
func lockInvoiceThenRowsTx(
	ctx context.Context, tx pgx.Tx, clubID, invoiceID string, opts invoiceLockOpts, bankRowIDs []string, auto bool,
) (int64, error) {
	cents, err := lockInvoiceForAssign(ctx, tx, clubID, invoiceID, opts)
	if err != nil {
		return 0, err
	}
	if err := lockBookableBankRowsTx(ctx, tx, clubID, bankRowIDs, auto); err != nil {
		return 0, err
	}
	return cents, nil
}

// linkBankRowsTx points every row at the entry inside the caller's
// transaction, which then holds the rows until it ends, guarded on each row
// still being unbooked and not dismissed. auto adds the decline guard: a row
// a person declined is not linked, and the loss is errAutoDeclined. The link
// never touches auto_declined_at; the caller lifts it after a successful
// post.
func linkBankRowsTx(ctx context.Context, tx pgx.Tx, clubID, entryID string, bankRowIDs []string, invoiceID *string, auto bool) error {
	// Lock in id order first, so two overlapping bookings queue instead of
	// deadlocking on each other's rows. Every current caller has already
	// locked the rows (lockBookableBankRowsTx, lockTransferRowsTx), so this
	// re-takes locks it holds and costs nothing; it stays as the guard for a
	// caller that does not, since the guarded UPDATE alone would lock in
	// arbitrary order.
	if _, err := tx.Exec(ctx,
		`SELECT id FROM bank_import_rows WHERE id = ANY($1::uuid[]) AND club_id = $2 ORDER BY id FOR UPDATE`,
		bankRowIDs, clubID,
	); err != nil {
		return fmt.Errorf("lock rows: %w", err)
	}
	linkSQL := `UPDATE bank_import_rows SET journal_entry_id = $1, invoice_id = COALESCE($2, invoice_id), auto_matched = false
		  WHERE id = ANY($3::uuid[]) AND club_id = $4 AND journal_entry_id IS NULL AND dismissed_at IS NULL`
	if auto {
		linkSQL += ` AND auto_declined_at IS NULL`
	}
	tag, err := tx.Exec(ctx, linkSQL, entryID, invoiceID, bankRowIDs, clubID)
	if err != nil {
		return fmt.Errorf("mark row matched: %w", err)
	}
	if tag.RowsAffected() != int64(len(bankRowIDs)) {
		if auto {
			if declined, derr := bankRowDeclinedIn(ctx, tx, clubID, bankRowIDs); derr != nil {
				return derr
			} else if declined {
				return errAutoDeclined
			}
		}
		return errBankRowRaced
	}
	return nil
}

// DismissBankRow flags the row as not-actionable with a structured
// reason. Sets all three dismissal columns atomically per the
// bank_row_dismissal_consistency check constraint.
//
// A row that a power billing round counts as cost is refused with
// ErrBankRowInPowerRound: dismissed as a duplicate, its twin could count
// again in the next round (ACC-16).
func (s *Service) DismissBankRow(ctx context.Context, clubID, actorID, bankRowID, reason string) error {
	if !IsValidDismissReason(reason) {
		return errors.New("invalid dismiss reason")
	}
	var counted bool
	if err := s.db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM bank_import_rows r
		                 WHERE r.id::text = $1 AND r.club_id = $2 AND `+InPowerRoundSQL("r")+`)`,
		bankRowID, clubID,
	).Scan(&counted); err != nil {
		return fmt.Errorf("dismiss: %w", err)
	}
	if counted {
		return ErrBankRowInPowerRound
	}
	tag, err := s.db.Exec(ctx,
		`UPDATE bank_import_rows
		    SET dismissed_at = now(), dismissed_by = $1, dismissed_reason = $2
		  WHERE id = $3 AND club_id = $4
		    AND journal_entry_id IS NULL
		    AND dismissed_at IS NULL`,
		actorID, reason, bankRowID, clubID,
	)
	if err != nil {
		return fmt.Errorf("dismiss: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return errors.New("bank row not found, already reconciled, or already dismissed")
	}
	return nil
}

// ErrBankRowInPowerRound is returned when a bank row a power billing round
// counts as cost would be dismissed (BRY-722).
var ErrBankRowInPowerRound = errors.New("the bank row counts as power cost in a billing round")

// InPowerRoundSQL is true for a bank_import_rows row (alias) that a power
// billing round, draft or issued, counts as cost. Such a row is never
// deleted by a re-import, superseded or dismissed (ACC-16, BRY-722).
func InPowerRoundSQL(alias string) string {
	return "EXISTS (SELECT 1 FROM power_billing_round_bank_rows pbr WHERE pbr.bank_row_id = " + alias + ".id)"
}

// ErrBankRowNotFound is returned for a row id that doesn't exist or belongs
// to another club.
var ErrBankRowNotFound = errors.New("bank row not found")

// ErrBankRowNotAssigned is returned when unassigning a row with no booking.
var ErrBankRowNotAssigned = errors.New("bank row not assigned")

// UnassignBankRow reverses a prior assignment and returns the row to the
// queue. Every row that shares the booking (multi-row faktura assignments
// share an invoice_id; an intra-bank transfer's two rows share one entry)
// is unassigned with it.
//
// It all runs in one transaction: the posted entries are voided (each a
// balanced reversal; the original and the reversal stay in the GL for
// bokføringsloven §13 retention), drafts are deleted (they were never
// reported), the rows are cleared, and invoices.payment_id and the payments
// row linkInvoicePayment created are removed. Each void holds its period FOR
// SHARE until commit, so a posted entry in a closed or locked period fails
// with ErrPeriodClosed and rolls everything back, and ClosePeriod cannot
// close a period between the check and the reversal. Entries already voided
// (an earlier run, or a manual void) are skipped.
//
// A refund pair (PairRefund: two rows, two entries, refund_paired_with on
// both) is undone as one: both entries are reversed and both rows released,
// so 1500 is never left with one side of the pair (BRY-735, ACC-22). The
// supplier invoices booked on the entries or paid by the rows are unlinked
// so they can be matched again (their PDF stays). The undo is refused with a
// *BankUndoRefusal, before anything is written, when the bilag is in a
// closed year or a reference year (a cost bilag excepted, ACC-12), when a
// power billing round counts the payment, when the bilag also books a card
// refund or Stripe transaction, or when a faktura it would reopen has a
// credit note or a card refund.
//
// Person-only (ACC-13(b)): every row it releases (the row, its siblings, a
// transfer's or refund pair's other row, a legacy settlement's charges) is
// marked auto_declined_at, so no automatic pass books it again until a
// person does. Its callers are the Bilag page's "Angre bilag" and Tildel's
// Angre (BankRowsHandler.HandleUnassign), which includes "Angre
// innbetalingen" on a Vipps payout deposit; an automatic pass must never
// call it (BRY-567).
//
// Returns the prior journal entry ID and invoice ID (if any) for the audit
// row.
func (s *Service) UnassignBankRow(
	ctx context.Context, clubID, actorID, bankRowID string,
) (priorJournalID, priorInvoiceID string, err error) {
	res, err := s.UnassignBankRowReported(ctx, clubID, actorID, bankRowID)
	return res.PriorJournalID, res.PriorInvoiceID, err
}

// UnassignResult is what UnassignBankRowReported undid: the row's prior
// booking and the other rows released with it (a group booking's or a
// transfer's other rows, a multi-row faktura's siblings).
type UnassignResult struct {
	PriorJournalID string
	PriorInvoiceID string
	SiblingRowIDs  []string
	// ReopenedInvoiceIDs are the fakturas whose payment the unassign
	// removed (the row's own and every faktura a released charge recorded);
	// ReleasedVippsRowIDs the Vipps rows of a legacy settlement it released.
	ReopenedInvoiceIDs  []string
	ReleasedVippsRowIDs []string
	// What the undo touched, for the confirm dialog and the audit row: the
	// bilag reversed or deleted, the rows released, the fakturas reopened
	// (with numbers), the supplier invoices unlinked, and whether a Stripe
	// payout clearing was released.
	Entries              []UndoEntry
	Rows                 []UndoRow
	Fakturas             []UndoFaktura
	SupplierInvoices     []UndoSupplierInvoice
	StripePayoutReleased bool
}

// UnassignBankRowReported is UnassignBankRow, also reporting the sibling
// rows it released, for the audit row.
func (s *Service) UnassignBankRowReported(
	ctx context.Context, clubID, actorID, bankRowID string,
) (UnassignResult, error) {
	return s.unassignBankRow(ctx, clubID, actorID, bankRowID, false)
}

// unassignBankRow is the undo; with dryRun it runs it all and rolls back
// (PreviewUnassignBankRow).
func (s *Service) unassignBankRow( //nolint:gocognit,cyclop,funlen // reverses each posting kind inside one transaction; split tracked in BRY-424
	ctx context.Context, clubID, actorID, bankRowID string, dryRun bool,
) (res UnassignResult, err error) {
	var priorJournalID, priorInvoiceID string
	var invoiceIDPtr *string
	if err := s.db.QueryRow(ctx,
		`SELECT COALESCE(journal_entry_id::text, ''), invoice_id
		   FROM bank_import_rows
		  WHERE id = $1 AND club_id = $2`,
		bankRowID, clubID,
	).Scan(&priorJournalID, &invoiceIDPtr); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return UnassignResult{}, ErrBankRowNotFound
		}
		return UnassignResult{}, fmt.Errorf("load row: %w", err)
	}
	if priorJournalID == "" {
		return UnassignResult{}, ErrBankRowNotAssigned
	}
	if invoiceIDPtr != nil {
		priorInvoiceID = *invoiceIDPtr
	} else {
		// Rows assigned before migration 000057 have no invoice back-link;
		// recover the faktura through the payment the assignment created.
		// Only a faktura booking credits receivables: an account booking
		// (Lag bilag) has no 1500 line, and without that guard a faktura
		// paid the same day for the same amount would lose its payment. The
		// faktura must also be one this entry credited 1500 for and no other
		// booked row records (a settlement's charges name their fakturas
		// themselves, see releaseVippsRowsTx).
		_ = s.db.QueryRow(ctx,
			`SELECT i.id
			   FROM invoices i
			   JOIN payments p ON p.id = i.payment_id
			   JOIN journal_entries je
			     ON je.club_id = i.club_id
			    AND je.id::text = $1
			    AND je.entry_date = p.paid_at::date
			  WHERE i.club_id = $2
			    AND i.user_id = p.user_id
			    AND `+finance.AmountDueSQL("i")+` = p.amount
			    AND NOT `+invoiceBookedRowSQL("i")+`
			    AND NOT EXISTS (SELECT 1 FROM vipps_import_rows vr WHERE vr.journal_entry_id = je.id)
			    AND EXISTS (
			        SELECT 1 FROM journal_lines jl
			          JOIN accounts a ON a.id = jl.account_id
			         WHERE jl.journal_entry_id = je.id AND a.code = $3
			           AND jl.credit = `+finance.AmountDueSQL("i")+`)
			  LIMIT 1`,
			priorJournalID, clubID, receivablesAccountCode,
		).Scan(&priorInvoiceID)
	}

	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return UnassignResult{}, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	// A deposit that cleared a Vipps settlement is released together with its
	// payout row. The settlement's payout rows are locked first, the order
	// ClearVippsPayout and the backlog posting of its drafts take them in
	// (payout rows, then entries), so the two cannot wait on each other.
	if err := lockBankRowSettlementsTx(ctx, tx, clubID, priorJournalID); err != nil {
		return UnassignResult{}, err
	}

	// Every row and entry the undo releases: this row's, its faktura
	// siblings', any other row on the same entry, and the other side of a
	// refund pair (BRY-735: both bilag of a pair are reversed together).
	undoRows, entryIDs, rowInvoiceIDs, err := undoRowsTx(ctx, tx, clubID, bankRowID, priorInvoiceID, priorJournalID)
	if err != nil {
		return UnassignResult{}, err
	}
	rowIDs := make([]string, 0, len(undoRows))
	for _, r := range undoRows {
		rowIDs = append(rowIDs, r.ID)
	}
	entries, err := lockUndoEntriesTx(ctx, tx, clubID, entryIDs)
	if err != nil {
		return UnassignResult{}, err
	}
	res.Entries, res.Rows = entries, undoRows

	// The fakturas the undo reopens: the row's (and its siblings') and every
	// faktura a released Vipps charge recorded. Read before the release
	// clears the charges' invoice_id.
	var chargeInvoiceIDs []string
	if err := tx.QueryRow(ctx,
		`SELECT ARRAY(SELECT DISTINCT invoice_id::text FROM vipps_import_rows
		               WHERE club_id = $1 AND journal_entry_id = ANY($2::uuid[]) AND invoice_id IS NOT NULL)`,
		clubID, entryIDs,
	).Scan(&chargeInvoiceIDs); err != nil {
		return UnassignResult{}, fmt.Errorf("charge fakturas: %w", err)
	}
	fakturaIDs := slices.Concat(rowInvoiceIDs, chargeInvoiceIDs)
	if priorInvoiceID != "" {
		fakturaIDs = append(fakturaIDs, priorInvoiceID)
	}
	if err := refuseBankUndoTx(ctx, tx, clubID, rowIDs, entries, fakturaIDs); err != nil {
		return res, err
	}

	var drafts []string
	for i, e := range entries {
		switch e.Status {
		case "posted":
			if _, err := voidJournalEntryTx(ctx, tx, clubID, e.ID, actorID); err != nil {
				// Voided meanwhile (a manual void before the bank guard
				// existed): nothing to reverse, and it is not reported as
				// reversed.
				if errors.Is(err, ErrEntryNotPosted) {
					entries[i].Status = "voided"
					continue
				}
				if errors.Is(err, ErrReferencePeriod) {
					return res, &BankUndoRefusal{Code: BankUndoReferencePeriod, base: ErrReferencePeriod, Msg: fmt.Sprintf(
						"Bilag %d er i et referanseår, der bare kostnader bokføres. Det kan ikke reverseres her.", e.EntryNumber)}
				}
				if errors.Is(err, ErrPeriodClosed) {
					return res, &BankUndoRefusal{Code: BankUndoPeriodClosed, base: ErrPeriodClosed, Msg: fmt.Sprintf(
						"Bilag %d er bokført i et lukket år. Et lukket år endres ikke: rett feilen med et nytt bilag i et åpent år.", e.EntryNumber)}
				}
				return res, fmt.Errorf("voiding bilag: %w", err)
			}
		case "draft":
			drafts = append(drafts, e.ID)
		}
	}

	// A person's undo is final for the automatic passes (ACC-13(b)): every
	// released row is declined, siblings and a refund pair's other row
	// included. A refund pair's incoming row keeps its dismissal, so it is
	// back on the Refusjoner list waiting for its real refund.
	cleared, err := tx.Query(ctx,
		`UPDATE bank_import_rows
		    SET journal_entry_id = NULL, invoice_id = NULL, auto_matched = false, refund_paired_with = NULL,
		        auto_declined_at = now()
		  WHERE club_id = $1
		    AND id = ANY($2::uuid[])
		    AND (journal_entry_id IS NULL OR journal_entry_id = ANY($3::uuid[]))
		RETURNING id::text`,
		clubID, rowIDs, entryIDs,
	)
	if err != nil {
		return res, fmt.Errorf("clear rows: %w", err)
	}
	siblings, err := otherRowIDs(cleared, bankRowID)
	if err != nil {
		return res, fmt.Errorf("clear rows: %w", err)
	}
	res.SiblingRowIDs = siblings
	// A supplier invoice booked on the bilag (or linked to it from the
	// Inngående fakturaer tab) waits for its payment again.
	if res.SupplierInvoices, err = releaseSupplierInvoicesTx(ctx, tx, clubID, entryIDs, rowIDs); err != nil {
		return res, err
	}
	// A legacy Vipps settlement books one entry for the bank row and every
	// Vipps row it pays (charges, payouts, fees). Those go back to Tildel
	// with it, and each faktura a charge recorded is reopened, or
	// invoiceBookedRowSQL would keep reading them as booked. Before the draft
	// delete: vipps_import_rows.journal_entry_id is ON DELETE SET NULL, after
	// which the rows can no longer be found by their entry.
	released, err := releaseVippsRowsTx(ctx, tx, clubID, entryIDs)
	if err != nil {
		return res, err
	}
	res.ReleasedVippsRowIDs = released.rowIDs
	// Before the draft delete: stripe_payouts.journal_entry_id has no ON
	// DELETE action, so a draft payout bilag must be unlinked first.
	if res.StripePayoutReleased, err = releaseStripePayoutTx(ctx, tx, clubID, entryIDs); err != nil {
		return res, err
	}
	if len(drafts) > 0 {
		if _, err := tx.Exec(ctx,
			`DELETE FROM journal_entries
			  WHERE club_id = $1 AND status = 'draft' AND id = ANY($2::uuid[])`,
			clubID, drafts,
		); err != nil {
			return res, fmt.Errorf("delete draft bilag: %w", err)
		}
	}
	reopen := slices.Concat(released.invoiceIDs, rowInvoiceIDs)
	if priorInvoiceID != "" {
		reopen = append(reopen, priorInvoiceID)
	} else if len(released.invoiceIDs) > 0 {
		priorInvoiceID = released.invoiceIDs[0]
	}
	slices.Sort(reopen)
	reopened := []string{}
	for _, id := range slices.Compact(reopen) {
		ok, err := reopenInvoicePaymentTx(ctx, tx, clubID, id)
		if err != nil {
			return res, err
		}
		if ok {
			reopened = append(reopened, id)
		}
	}
	res.PriorJournalID, res.PriorInvoiceID, res.ReopenedInvoiceIDs = priorJournalID, priorInvoiceID, reopened
	if res.Fakturas, err = fakturaNumbersTx(ctx, tx, clubID, reopened); err != nil {
		return res, err
	}
	if dryRun {
		// The preview: everything above is rolled back.
		return res, nil
	}
	if err := tx.Commit(ctx); err != nil {
		return UnassignResult{}, fmt.Errorf("commit: %w", err)
	}
	return res, nil
}

// releasedVippsRows is what releaseVippsRowsTx unlinked: the Vipps rows and
// the fakturas (distinct, in id order) their charges recorded.
type releasedVippsRows struct {
	rowIDs     []string
	invoiceIDs []string
}

// releaseVippsRowsTx unlinks the Vipps rows (charges, payouts, fees) booked
// on the given entries, clearing the faktura each charge recorded. A charge
// left pointing at a voided entry would read as booked for ever.
//
// Person-only (unassignBankRow): the released charges (belastning rows, a
// legacy settlement's) are marked auto_declined_at, as a person's undo. Payout
// and fee rows are not: no automatic pass books them on their own.
func releaseVippsRowsTx(ctx context.Context, tx pgx.Tx, clubID string, entryIDs []string) (releasedVippsRows, error) {
	var out releasedVippsRows
	if len(entryIDs) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx,
		`UPDATE vipps_import_rows
		    SET journal_entry_id = NULL, invoice_id = NULL,
		        auto_declined_at = CASE WHEN vipps_import_rows.row_type = 'belastning' THEN now()
		                                ELSE vipps_import_rows.auto_declined_at END
		   FROM (SELECT id, invoice_id AS prior_invoice_id FROM vipps_import_rows
		          WHERE club_id = $1 AND journal_entry_id = ANY($2::uuid[])) old
		  WHERE vipps_import_rows.id = old.id
		RETURNING vipps_import_rows.id::text, old.prior_invoice_id::text`,
		clubID, entryIDs)
	if err != nil {
		return out, fmt.Errorf("release vipps rows: %w", err)
	}
	type released struct {
		id      string
		invoice *string
	}
	got, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (released, error) {
		var x released
		err := r.Scan(&x.id, &x.invoice)
		return x, err
	})
	if err != nil {
		return out, fmt.Errorf("release vipps rows: %w", err)
	}
	seen := map[string]bool{}
	for _, g := range got {
		out.rowIDs = append(out.rowIDs, g.id)
		if g.invoice != nil && !seen[*g.invoice] {
			seen[*g.invoice] = true
			out.invoiceIDs = append(out.invoiceIDs, *g.invoice)
		}
	}
	slices.Sort(out.rowIDs)
	slices.Sort(out.invoiceIDs)
	return out, nil
}

// reopenInvoicePaymentTx undoes linkInvoicePayment for a faktura whose
// settling entry an unassign voids: the faktura's payment_id is cleared and
// the payments row it pointed at deleted, so the faktura reads as unpaid
// again. reopened is false when the faktura had no payment (its back-link
// never landed).
func reopenInvoicePaymentTx(ctx context.Context, tx pgx.Tx, clubID, invoiceID string) (reopened bool, err error) {
	var paymentID *string
	if err := tx.QueryRow(ctx,
		`SELECT payment_id::text FROM invoices WHERE id = $1 AND club_id = $2`,
		invoiceID, clubID,
	).Scan(&paymentID); err != nil {
		return false, fmt.Errorf("loading invoice payment: %w", err)
	}
	if paymentID == nil {
		return false, nil
	}
	if _, err := tx.Exec(ctx,
		`UPDATE invoices SET payment_id = NULL WHERE id = $1 AND club_id = $2`,
		invoiceID, clubID,
	); err != nil {
		return false, fmt.Errorf("reopening invoice: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`DELETE FROM payments WHERE id = $1 AND club_id = $2`,
		*paymentID, clubID,
	); err != nil {
		return false, fmt.Errorf("removing payment: %w", err)
	}
	return true, nil
}

// releaseStripePayoutTx undoes a Stripe payout clearing whose entry the
// unassign voided: the payout loses its deposit and entry, and its own
// payout balance row is unbooked again, so the next sweep clears it afresh
// (or reports why not). Without this the payout would look cleared for ever
// and its deposit would come back to Tildel as a Stripe deposit no payout
// explains.
func releaseStripePayoutTx(ctx context.Context, tx pgx.Tx, clubID string, entryIDs []string) (released bool, err error) {
	if len(entryIDs) == 0 {
		return false, nil
	}
	tag, err := tx.Exec(ctx,
		`UPDATE stripe_payouts SET bank_row_id = NULL, journal_entry_id = NULL, updated_at = now()
		  WHERE club_id = $1 AND journal_entry_id = ANY($2::uuid[])`,
		clubID, entryIDs)
	if err != nil {
		return false, fmt.Errorf("release stripe payout: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE stripe_balance_transactions SET status = 'unbooked', journal_entry_id = NULL, updated_at = now()
		  WHERE club_id = $1 AND reporting_category = 'payout' AND journal_entry_id = ANY($2::uuid[])`,
		clubID, entryIDs); err != nil {
		return false, fmt.Errorf("release stripe payout transaction: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// otherRowIDs collects the row ids a query returned, except self.
func otherRowIDs(rows pgx.Rows, self string) ([]string, error) {
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, id := range ids {
		if id != self {
			out = append(out, id)
		}
	}
	return out, nil
}

// AssignMultipleBankRowsToInvoice assigns N bank rows to a single
// invoice in one atomic transaction. The sum of the row amounts must
// equal invoice.total_amount exactly (compared in integer cents to
// avoid float rounding). All rows get their own journal entry; the
// invoice is marked paid via linkInvoicePayment using the latest row
// date. Unassigning any one of the resulting rows reverses all of them.
func (s *Service) AssignMultipleBankRowsToInvoice(
	ctx context.Context, clubID, actorID string, rowIDs []string, invoiceID string,
) ([]string, error) {
	ids, _, err := s.AssignMultipleBankRowsToInvoiceRemembering(ctx, clubID, actorID, rowIDs, invoiceID, PayerAliasRequest{})
	return ids, err
}

// AssignMultipleBankRowsToInvoiceRemembering is AssignMultipleBankRowsToInvoice
// that can also remember the rows' payer for the faktura's member, when every
// row has the same payer (BRY-383). It returns the alias it saved, or nil.
func (s *Service) AssignMultipleBankRowsToInvoiceRemembering(
	ctx context.Context, clubID, actorID string, rowIDs []string, invoiceID string, alias PayerAliasRequest,
) ([]string, *TaughtAlias, error) {
	rowIDs, err := canonicalBankRowIDs(rowIDs, 2)
	if err != nil {
		return nil, nil, err
	}

	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	loaded, err := loadMultiAssignRows(ctx, tx, clubID, rowIDs)
	if err != nil {
		return nil, nil, err
	}

	// Each row's entry is booked on its own date, so the imported-faktura
	// receivable check takes the earliest: every row must find the
	// receivable already in the GL.
	var earliestDate time.Time
	for _, rd := range loaded {
		if earliestDate.IsZero() || rd.date.Before(earliestDate) {
			earliestDate = rd.date
		}
	}
	// Held until the rows are linked and their entries posted (the commit
	// below), like the single-row path; every entry is created and posted
	// in this tx, so they all commit or none do.
	invCents, err := lockInvoiceThenRowsTx(ctx, tx, clubID, invoiceID,
		invoiceLockOpts{mode: lockManual, bookingDate: earliestDate}, rowIDs, false)
	if err != nil {
		return nil, nil, err
	}
	invoiceTotal := float64(invCents) / 100

	var sumAmount float64
	var latestDate time.Time
	for _, rd := range loaded {
		sumAmount += rd.amount
		if rd.date.After(latestDate) {
			latestDate = rd.date
		}
	}
	if sumCents, invCents := int64(sumAmount*100+0.5), int64(invoiceTotal*100+0.5); sumCents != invCents {
		return nil, nil, fmt.Errorf("row sum %.2f does not match invoice total %.2f", sumAmount, invoiceTotal)
	}

	periodID, periodStatus, perr := resolvePeriodIn(ctx, tx, clubID, latestDate, "")
	if perr != nil {
		return nil, nil, fmt.Errorf("resolve period: %w", perr)
	}
	if periodStatus != "open" {
		return nil, nil, fmt.Errorf("fiscal period for %s is closed; reopen first", latestDate.Format("2006-01-02"))
	}

	// Before any entry exists and in the lock tx, as on the single-row path.
	taught, err := s.teachPayerAlias(ctx, tx, clubID, invoiceID, rowIDs, alias)
	if err != nil {
		return nil, nil, err
	}

	journalIDs := make([]string, 0, len(loaded))
	for _, rd := range loaded {
		srcID := rd.id
		srcTable := "bank_import_rows"
		desc := fmt.Sprintf("Manuell tildeling: %s", truncate(rd.desc, 200))
		entry, cerr := createJournalEntryTx(ctx, tx, CreateJournalEntryInput{
			FiscalPeriodID: periodID,
			EntryDate:      rd.date.Format("2006-01-02"),
			Description:    desc,
			Source:         "bank_import",
			SourceID:       &srcID,
			SourceTable:    &srcTable,
			CreatedBy:      actorID,
			ClubID:         clubID,
			Lines: []CreateJournalLineInput{
				{AccountCode: rd.bankAcct, Debit: rd.amount, Credit: 0},
				{AccountCode: receivablesAccountCode, Debit: 0, Credit: rd.amount},
			},
		})
		if cerr != nil {
			return nil, nil, fmt.Errorf("create journal for row %s: %w", rd.id, cerr)
		}
		if err := postJournalEntryTx(ctx, tx, clubID, entry.ID, actorID); err != nil {
			return nil, nil, fmt.Errorf("post journal for row %s: %w", rd.id, err)
		}
		if _, err := tx.Exec(ctx,
			`UPDATE bank_import_rows
			    SET journal_entry_id = $1, invoice_id = $2, auto_matched = false, auto_declined_at = NULL
			  WHERE id = $3`,
			entry.ID, invoiceID, rd.id,
		); err != nil {
			return nil, nil, fmt.Errorf("mark row %s matched: %w", rd.id, err)
		}
		journalIDs = append(journalIDs, entry.ID)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, nil, fmt.Errorf("commit: %w", err)
	}

	if err := s.linkInvoicePayment(ctx, clubID, invoiceID, latestDate); err != nil {
		s.log.Warn().Err(err).
			Str("invoice_id", invoiceID).
			Msg("AssignMultipleBankRowsToInvoice: linkInvoicePayment failed; GL posted but dashboard back-link missing")
	}
	return journalIDs, taught, nil
}

// multiAssignRow is a row of a multi-row faktura assign.
type multiAssignRow struct {
	id          string
	date        time.Time
	amount      float64
	desc        string
	counterpart string
	bankAcct    string
}

// loadMultiAssignRows loads the rows of a multi-row assign, refusing any that
// is missing, booked, dismissed, not incoming or a provider payout deposit.
// It runs before the faktura lock, as the single-row path's checks do.
func loadMultiAssignRows(ctx context.Context, tx pgx.Tx, clubID string, rowIDs []string) ([]multiAssignRow, error) {
	loaded := make([]multiAssignRow, 0, len(rowIDs))
	for _, rid := range rowIDs {
		rd := multiAssignRow{id: rid}
		var alreadyJrnl, dismissed bool
		if err := tx.QueryRow(ctx,
			`SELECT bir.row_date, bir.amount, bir.description, COALESCE(bir.counterpart, ''),
			        bi.bank_account_code,
			        bir.journal_entry_id IS NOT NULL,
			        bir.dismissed_at IS NOT NULL
			   FROM bank_import_rows bir
			   JOIN bank_imports bi ON bi.id = bir.bank_import_id
			  WHERE bir.id = $1 AND bir.club_id = $2
			    FOR SHARE OF bi`,
			rid, clubID,
		).Scan(&rd.date, &rd.amount, &rd.desc, &rd.counterpart, &rd.bankAcct, &alreadyJrnl, &dismissed); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, fmt.Errorf("bank row %s not found", rid)
			}
			return nil, fmt.Errorf("load bank row %s: %w", rid, err)
		}
		if alreadyJrnl {
			return nil, fmt.Errorf("bank row %s is already reconciled", rid)
		}
		if dismissed {
			return nil, fmt.Errorf("bank row %s is dismissed", rid)
		}
		if rd.amount <= 0 {
			return nil, fmt.Errorf("bank row %s has non-positive amount", rid)
		}
		loaded = append(loaded, rd)
	}
	texts := make([]assignRowText, 0, len(loaded))
	for _, rd := range loaded {
		texts = append(texts, assignRowText{id: rd.id, description: rd.desc, counterpart: rd.counterpart, cents: toCents(rd.amount)})
	}
	if err := refuseProviderPayouts(ctx, tx, clubID, texts...); err != nil {
		return nil, err
	}
	return loaded, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.TrimSpace(s[:n]) + "…"
}
