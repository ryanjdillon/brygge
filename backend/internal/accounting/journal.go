package accounting

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	// ErrNegativeMVA: a line's mva_amount is an amount on the line's own side,
	// never negative; momskompensasjon signs it by the side.
	ErrNegativeMVA     = errors.New("mva_amount cannot be negative")
	ErrUnbalancedEntry = errors.New("journal entry is not balanced: total debits must equal total credits")
	ErrPeriodClosed    = errors.New("cannot post to a closed or locked period")
	ErrEntryNotDraft   = errors.New("only draft entries can be modified")
	ErrEntryNotPosted  = errors.New("only posted entries can be voided")
	ErrEntryLinked     = errors.New("draft is linked to a bank or Vipps row; unassign it from Tildel instead")
	// ErrEntryNotFound is returned for an id that doesn't exist or belongs to
	// another club; callers map it to 404 so a foreign id reveals nothing.
	ErrEntryNotFound = errors.New("journal entry not found")
	// ErrStripeSourcedEntry is a ledger void of an entry that books a Stripe
	// balance transaction; it is undone from the Stripe row
	// (UnassignStripeTxn), which also reopens its fakturas and holds the row.
	ErrStripeSourcedEntry = errors.New("the entry books a Stripe transaction; undo it from the Stripe row")
	// ErrBankLinkedEntry is a ledger void of an entry a bank row or a Stripe
	// payout points at; it is undone with "Angre bilag" on the Bilag page
	// (UnassignBankRow, BRY-735), which reverses it and also releases the
	// row, its faktura, a supplier invoice and the payout.
	ErrBankLinkedEntry = errors.New("the entry books a bank row; undo it with Angre bilag")
)

// DeleteDraftJournalEntry deletes a draft that nothing points at. Drafts are
// never reported, but they block closing their period (ClosePeriod), so an
// abandoned or unbalanced draft needs a way out. Drafts booked from a bank or
// Vipps row are refused: deleting those would orphan the row's faktura link,
// and the Tildel unassign flow undoes them properly.
func (s *Service) DeleteDraftJournalEntry(ctx context.Context, clubID, entryID string) error {
	var status string
	var linked bool
	err := s.db.QueryRow(ctx,
		`SELECT je.status,
		        EXISTS (SELECT 1 FROM bank_import_rows WHERE journal_entry_id = je.id)
		     OR EXISTS (SELECT 1 FROM vipps_import_rows WHERE journal_entry_id = je.id)
		   FROM journal_entries je WHERE je.id = $1 AND je.club_id = $2`,
		entryID, clubID,
	).Scan(&status, &linked)
	if err == pgx.ErrNoRows {
		return fmt.Errorf("journal entry not found")
	}
	if err != nil {
		return fmt.Errorf("loading entry: %w", err)
	}
	if status != "draft" {
		return ErrEntryNotDraft
	}
	if linked {
		return ErrEntryLinked
	}
	if _, err := s.db.Exec(ctx,
		`DELETE FROM journal_entries WHERE id = $1 AND club_id = $2 AND status = 'draft'`,
		entryID, clubID,
	); err != nil {
		return fmt.Errorf("deleting draft: %w", err)
	}
	return nil
}

// JournalEntry represents a bilag (voucher) with its lines. Automatic is
// derived read-only: the club's system actor (ACC-13) booked the entry, not a
// person. BankRowID is derived read-only too (GetJournalEntry and
// ListJournalEntries): a bank row the entry books. Such an entry is undone
// with "Angre bilag" (UnassignBankRow on that row, BRY-735), never voided on
// its own.
type JournalEntry struct {
	ID             string        `json:"id"`
	ClubID         string        `json:"club_id"`
	FiscalPeriodID string        `json:"fiscal_period_id"`
	EntryNumber    int           `json:"entry_number"`
	EntryDate      string        `json:"entry_date"`
	Description    string        `json:"description"`
	Status         string        `json:"status"`
	Source         string        `json:"source"`
	SourceID       *string       `json:"source_id"`
	SourceTable    *string       `json:"source_table"`
	AttachmentURL  *string       `json:"attachment_url"`
	CreatedBy      string        `json:"created_by"`
	PostedBy       *string       `json:"posted_by"`
	PostedAt       *time.Time    `json:"posted_at"`
	VoidedBy       *string       `json:"voided_by"`
	VoidedAt       *time.Time    `json:"voided_at"`
	CreatedAt      time.Time     `json:"created_at"`
	Automatic      bool          `json:"automatic"`
	BankRowID      *string       `json:"bank_row_id"`
	Lines          []JournalLine `json:"lines,omitempty"`
}

// automaticEntrySQL is the select-list expression behind JournalEntry.Automatic.
// It is an EXISTS rather than a join so the entry query keeps one row per entry
// and exposes nothing about the system user beyond this boolean. Qualified with
// the table name so it holds in INSERT ... RETURNING as well as in a plain
// SELECT.
const automaticEntrySQL = `EXISTS (SELECT 1 FROM users su WHERE su.id = journal_entries.created_by AND su.club_id = journal_entries.club_id AND su.kind = 'system')`

// bankRowEntrySQL is the select-list expression behind JournalEntry.BankRowID:
// the first (by id) bank row booked on the entry.
const bankRowEntrySQL = `(SELECT br.id::text FROM bank_import_rows br WHERE br.club_id = journal_entries.club_id AND br.journal_entry_id = journal_entries.id ORDER BY br.id LIMIT 1)`

// JournalLine represents a single debit or credit posting.
type JournalLine struct {
	ID             string         `json:"id"`
	JournalEntryID string         `json:"journal_entry_id"`
	AccountID      string         `json:"account_id"`
	AccountCode    string         `json:"account_code,omitempty"`
	AccountName    string         `json:"account_name,omitempty"`
	AccountType    string         `json:"account_type,omitempty"`
	Debit          float64        `json:"debit"`
	Credit         float64        `json:"credit"`
	Description    string         `json:"description"`
	MVAAmount      float64        `json:"mva_amount"`
	MVAEligible    MVAEligibility `json:"mva_eligible"`
}

// CreateJournalEntryInput is the input for creating a new journal entry.
type CreateJournalEntryInput struct {
	FiscalPeriodID string
	EntryDate      string
	Description    string
	Source         string
	SourceID       *string
	SourceTable    *string
	AttachmentURL  *string
	CreatedBy      string
	ClubID         string
	Lines          []CreateJournalLineInput
}

type CreateJournalLineInput struct {
	AccountCode string
	Debit       float64
	Credit      float64
	Description string
	MVAAmount   float64
}

// CreateJournalEntry creates a draft journal entry with lines.
func (s *Service) CreateJournalEntry(ctx context.Context, input CreateJournalEntryInput) (*JournalEntry, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("beginning transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	entry, err := createJournalEntryTx(ctx, tx, input)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("committing transaction: %w", err)
	}
	return entry, nil
}

// createJournalEntryTx is CreateJournalEntry inside the caller's
// transaction, for a booking that already holds a row lock and must not
// wait on a second pool connection while it does.
func createJournalEntryTx(ctx context.Context, tx pgx.Tx, input CreateJournalEntryInput) (*JournalEntry, error) {
	for _, l := range input.Lines {
		if l.MVAAmount < 0 {
			return nil, ErrNegativeMVA
		}
	}
	// Verify period is open. FOR SHARE holds the period open until this
	// entry commits, so ClosePeriod (FOR UPDATE) waits for it and then sees
	// the new draft instead of closing around it.
	var periodStatus string
	var periodReference bool
	err := tx.QueryRow(ctx,
		`SELECT status, reference_only FROM fiscal_periods WHERE id = $1 AND club_id = $2 FOR SHARE`,
		input.FiscalPeriodID, input.ClubID,
	).Scan(&periodStatus, &periodReference)
	if err == pgx.ErrNoRows {
		return nil, fmt.Errorf("fiscal period not found")
	}
	if err != nil {
		return nil, fmt.Errorf("checking period: %w", err)
	}
	if periodStatus != "open" {
		return nil, ErrPeriodClosed
	}

	// Reference-period guard. Every journal entry is inserted here (a test
	// scans for it), so this one check covers every booking path. It keys on
	// the entry date as well as the period: a deposit dated in a reference
	// year must not become income of another year by being booked into it.
	if !periodReference {
		if periodReference, err = dateInReferenceIn(ctx, tx, input.ClubID, input.EntryDate); err != nil {
			return nil, err
		}
	}
	if periodReference {
		codes := make([]string, 0, len(input.Lines))
		for _, l := range input.Lines {
			codes = append(codes, l.AccountCode)
		}
		if err := refuseNonExpenseShapeTx(ctx, tx, input.ClubID, codes); err != nil {
			return nil, err
		}
	}

	source := input.Source
	if source == "" {
		source = "manual"
	}

	// Insert journal entry under the next free bilag number.
	var entry JournalEntry
	err = insertWithNextEntryNumber(ctx, tx, input.ClubID, input.FiscalPeriodID, func(entryNumber int) error {
		return tx.QueryRow(ctx,
			`INSERT INTO journal_entries (club_id, fiscal_period_id, entry_number, entry_date, description, source, source_id, source_table, attachment_url, created_by)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			 RETURNING id, club_id, fiscal_period_id, entry_number, entry_date::text, description, status, source, source_id, source_table, attachment_url, created_by, posted_by, posted_at, voided_by, voided_at, created_at, `+automaticEntrySQL,
			input.ClubID, input.FiscalPeriodID, entryNumber, input.EntryDate, input.Description,
			source, input.SourceID, input.SourceTable, input.AttachmentURL, input.CreatedBy,
		).Scan(
			&entry.ID, &entry.ClubID, &entry.FiscalPeriodID, &entry.EntryNumber, &entry.EntryDate,
			&entry.Description, &entry.Status, &entry.Source, &entry.SourceID, &entry.SourceTable,
			&entry.AttachmentURL, &entry.CreatedBy, &entry.PostedBy, &entry.PostedAt,
			&entry.VoidedBy, &entry.VoidedAt, &entry.CreatedAt, &entry.Automatic,
		)
	})
	if err != nil {
		return nil, fmt.Errorf("inserting journal entry: %w", err)
	}

	// Insert lines
	for _, line := range input.Lines {
		// Resolve account ID from code
		var accountID string
		var mvaEligible MVAEligibility
		err = tx.QueryRow(ctx,
			`SELECT id, mva_eligible FROM accounts WHERE club_id = $1 AND code = $2 AND is_active = true`,
			input.ClubID, line.AccountCode,
		).Scan(&accountID, &mvaEligible)
		if err == pgx.ErrNoRows {
			return nil, fmt.Errorf("account %s not found", line.AccountCode)
		}
		if err != nil {
			return nil, fmt.Errorf("resolving account %s: %w", line.AccountCode, err)
		}

		// Use account's default MVA eligibility for the line
		lineEligible := mvaEligible

		var jl JournalLine
		err = tx.QueryRow(ctx,
			`INSERT INTO journal_lines (journal_entry_id, account_id, debit, credit, description, mva_amount, mva_eligible)
			 VALUES ($1, $2, $3, $4, $5, $6, $7)
			 RETURNING id, journal_entry_id, account_id, debit, credit, description, mva_amount, mva_eligible`,
			entry.ID, accountID, line.Debit, line.Credit, line.Description, line.MVAAmount, lineEligible,
		).Scan(&jl.ID, &jl.JournalEntryID, &jl.AccountID, &jl.Debit, &jl.Credit, &jl.Description, &jl.MVAAmount, &jl.MVAEligible)
		if err != nil {
			return nil, fmt.Errorf("inserting journal line: %w", err)
		}
		jl.AccountCode = line.AccountCode
		entry.Lines = append(entry.Lines, jl)
	}

	return &entry, nil
}

// LinkFirstVoucherTx sets a posted bilag's voucher to key when it has none,
// on the caller's transaction, and reports whether it did. It is ACC-15's
// rule for a first voucher: never on a bilag in a reference year (its
// period is one, or its date lies in one), never replacing one. The
// supplier invoice confirm (BRY-731) attaches the invoice PDF through it.
// The key must lie under the entry's own folder, which the caller builds.
func LinkFirstVoucherTx(ctx context.Context, tx pgx.Tx, clubID, entryID, key string) (bool, error) {
	tag, err := tx.Exec(ctx,
		`UPDATE journal_entries je SET attachment_url = $3, updated_at = now()
		  WHERE je.id = $1 AND je.club_id = $2 AND je.status = 'posted'
		    AND COALESCE(je.attachment_url, '') = '' AND `+notReferenceEntrySQL("je"),
		entryID, clubID, key)
	if err != nil {
		return false, fmt.Errorf("linking voucher: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// PostJournalEntry validates balance and finalizes the entry. The entry must
// belong to clubID; another club's id is reported as ErrEntryNotFound.
func (s *Service) PostJournalEntry(ctx context.Context, clubID, entryID, postedBy string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("beginning transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	if err := postJournalEntryTx(ctx, tx, clubID, entryID, postedBy); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// postJournalEntryTx is PostJournalEntry inside the caller's transaction,
// which then holds the entry and its period until it ends.
func postJournalEntryTx(ctx context.Context, tx pgx.Tx, clubID, entryID, postedBy string) error {
	// Get entry and verify it's draft
	var status, periodID, entryDate string
	err := tx.QueryRow(ctx,
		`SELECT status, fiscal_period_id, entry_date::text FROM journal_entries WHERE id = $1 AND club_id = $2 FOR UPDATE`,
		entryID, clubID,
	).Scan(&status, &periodID, &entryDate)
	if err == pgx.ErrNoRows {
		return ErrEntryNotFound
	}
	if err != nil {
		return fmt.Errorf("getting entry: %w", err)
	}
	if status != "draft" {
		return ErrEntryNotDraft
	}

	// Verify period is still open
	var periodStatus string
	var periodReference bool
	err = tx.QueryRow(ctx,
		`SELECT status, reference_only FROM fiscal_periods WHERE id = $1 AND club_id = $2 FOR SHARE`,
		periodID, clubID,
	).Scan(&periodStatus, &periodReference)
	if err != nil {
		return fmt.Errorf("checking period: %w", err)
	}
	if periodStatus != "open" {
		return ErrPeriodClosed
	}
	if err := refuseIfReferenceEntryTx(ctx, tx, clubID, entryID, entryDate, periodReference); err != nil {
		return err
	}

	// Balance check: sum debits must equal sum credits
	var totalDebit, totalCredit float64
	err = tx.QueryRow(ctx,
		`SELECT COALESCE(SUM(debit), 0), COALESCE(SUM(credit), 0) FROM journal_lines WHERE journal_entry_id = $1`,
		entryID,
	).Scan(&totalDebit, &totalCredit)
	if err != nil {
		return fmt.Errorf("checking balance: %w", err)
	}

	if math.Abs(totalDebit-totalCredit) > 0.001 {
		return ErrUnbalancedEntry
	}

	// Post
	_, err = tx.Exec(ctx,
		`UPDATE journal_entries SET status = 'posted', posted_by = $2, posted_at = now(), updated_at = now()
		 WHERE id = $1`,
		entryID, postedBy,
	)
	if err != nil {
		return fmt.Errorf("posting entry: %w", err)
	}
	return nil
}

// VoidJournalEntry creates a reversal entry and marks the original as voided.
//
// The reversal is written into the original entry's own period, so the void
// is refused with ErrPeriodClosed when that period is closed or locked. It
// never lands in a later open period instead: a closed year's figures have
// been reported, and a correction must either reopen the period deliberately
// or be booked as a new entry (e.g. a credit note) in the current one. The
// period row is locked FOR SHARE so ClosePeriod cannot close it mid-void.
// The entry must belong to clubID; another club's id is ErrEntryNotFound.
func (s *Service) VoidJournalEntry(ctx context.Context, clubID, entryID, voidedBy string) (*JournalEntry, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("beginning transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	reversal, err := voidJournalEntryTx(ctx, tx, clubID, entryID, voidedBy)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("committing transaction: %w", err)
	}
	return reversal, nil
}

// VoidLedgerEntry is VoidJournalEntry for a person voiding an entry in the
// ledger. An entry that books a Stripe balance transaction is refused with
// ErrStripeSourcedEntry: voiding it there would leave the row booked, its
// fakturas paid and the booking pass blind to it, so it is undone from the
// Stripe row instead. An entry a bank row or a Stripe payout points at is
// refused with ErrBankLinkedEntry for the same reason: the row would stay
// booked against a voided entry, its faktura paid and the payout cleared,
// so it is undone with "Angre bilag" (UnassignBankRow). A Vipps settlement's fee or payout entry is
// refused with VippsSettlementEntryError. A reversal bilag (one whose
// reverses_entry_id is set) is refused with ReversalEntryError. Vipps charge entries are refused
// only once the charge's settlement is cleared
// (ErrVippsChargeInClearedSettlement): an order-booked Vipps charge is
// otherwise undone by voiding its bilag here (UnassignVippsCharge refuses it),
// which releases the charge to the Vipps queue and reopens the fakturas it
// settled. The checks read the entry under the
// lock the void takes. Internal paths (the unassigns, faktura reversal)
// call voidJournalEntryTx or VoidJournalEntry directly.
//
// Person-only (ACC-13(b)): a released charge is marked auto_declined_at, so
// no automatic pass books it again until a person does. Its caller is the
// ledger's void (HandleVoidJournalEntry); an automatic pass must never call it
// (BRY-567).
func (s *Service) VoidLedgerEntry(ctx context.Context, clubID, entryID, voidedBy string) (*JournalEntry, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("beginning transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// A Vipps charge's entry is voided here only for an order-booked charge
	// (see above). Voiding it releases the charge (back to the Vipps queue)
	// and reopens the fakturas it settled, in this transaction. Once the
	// charge's settlement is cleared the void would leave 2900 off by the
	// charge (BRY-555), so the fakturas and then the settlement's payout rows
	// are locked before the entry, as UnassignVippsCharge does, and the
	// refusal below reads their answer.
	var chargeRowID *string
	if err := tx.QueryRow(ctx,
		`SELECT id::text FROM vipps_import_rows
		  WHERE club_id = $1 AND journal_entry_id = $2 AND row_type = 'belastning' LIMIT 1`,
		clubID, entryID,
	).Scan(&chargeRowID); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("checking vipps charge: %w", err)
	}
	var clearedCharge *ChargeInClearedSettlementError
	var chargeFakturas []string
	if chargeRowID != nil {
		if chargeFakturas, err = chargeFakturaIDsTx(ctx, tx, clubID, *chargeRowID); err != nil {
			return nil, err
		}
		if err = lockFakturasTx(ctx, tx, clubID, chargeFakturas); err != nil {
			return nil, err
		}
		if clearedCharge, err = clearedSettlementOfChargeTx(ctx, tx, clubID, *chargeRowID); err != nil {
			return nil, err
		}
	}

	var sourceTable, status string
	var reversesID *string
	err = tx.QueryRow(ctx,
		`SELECT COALESCE(source_table, ''), status, reverses_entry_id::text FROM journal_entries WHERE id = $1 AND club_id = $2 FOR UPDATE`,
		entryID, clubID,
	).Scan(&sourceTable, &status, &reversesID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrEntryNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("getting entry: %w", err)
	}
	if err := refuseReversalOrStripeEntryTx(ctx, tx, clubID, sourceTable, reversesID); err != nil {
		return nil, err
	}
	var bankLinked bool
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM bank_import_rows WHERE club_id = $1 AND journal_entry_id = $2)
		     OR EXISTS (SELECT 1 FROM stripe_payouts WHERE club_id = $1 AND journal_entry_id = $2)`,
		clubID, entryID,
	).Scan(&bankLinked); err != nil {
		return nil, fmt.Errorf("checking bank links: %w", err)
	}
	if bankLinked {
		return nil, ErrBankLinkedEntry
	}
	// A settlement's fee or payout entry is not undone on its own: the fee
	// rows would stay linked to a voided entry, and the sweep never books a
	// fee again.
	if err := refuseVippsSettlementEntryTx(ctx, tx, clubID, entryID); err != nil {
		return nil, err
	}
	if clearedCharge != nil && status == "posted" {
		return nil, clearedCharge
	}
	reversal, err := voidJournalEntryTx(ctx, tx, clubID, entryID, voidedBy)
	if err != nil {
		return nil, err
	}
	if chargeRowID != nil {
		if err := releaseVoidedChargeTx(ctx, tx, clubID, *chargeRowID, entryID, chargeFakturas); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("committing transaction: %w", err)
	}
	return reversal, nil
}

// ReversalEntryError is a ledger void of a reversal bilag, the entry a void
// or a reclassification posted to cancel another. Voiding it would re-instate
// the original booking and leave a void of a void with no explicit link, so a
// correction is a new entry instead. The handlers answer 409 reversal_entry.
// Its text is a full Norwegian sentence.
type ReversalEntryError struct {
	// OriginalID and OriginalNumber identify the entry the reversal cancels.
	OriginalID     string
	OriginalNumber int
}

func (e *ReversalEntryError) Error() string {
	return fmt.Sprintf("Bilaget er reverseringen av bilag #%d og kan ikke annulleres. "+
		"Annullering ville gjeninnsatt det opprinnelige bilaget; bokfør i stedet et nytt korrigerende bilag.",
		e.OriginalNumber)
}

// Is makes errors.Is(err, ErrReversalEntry) hold.
func (e *ReversalEntryError) Is(target error) bool { return target == ErrReversalEntry }

// ErrReversalEntry matches a *ReversalEntryError.
var ErrReversalEntry = errors.New("the entry reverses another entry")

// refuseReversalOrStripeEntryTx applies the two refusals that read the
// entry's own columns: a reversal bilag (reversesID set) and an entry that
// books a Stripe balance transaction.
func refuseReversalOrStripeEntryTx(ctx context.Context, tx pgx.Tx, clubID, sourceTable string, reversesID *string) error {
	if reversesID != nil {
		e := &ReversalEntryError{OriginalID: *reversesID}
		if err := tx.QueryRow(ctx,
			`SELECT entry_number FROM journal_entries WHERE id = $1 AND club_id = $2`, e.OriginalID, clubID,
		).Scan(&e.OriginalNumber); err != nil {
			return fmt.Errorf("reading the reversed entry: %w", err)
		}
		return e
	}
	if sourceTable == "stripe_balance_transactions" {
		return ErrStripeSourcedEntry
	}
	return nil
}

// voidJournalEntryTx is VoidJournalEntry inside the caller's transaction, so
// several voids (an invoice's entry family, a bank row's entries) commit or
// roll back together while each holds its period FOR SHARE until the end.
func voidJournalEntryTx(ctx context.Context, tx pgx.Tx, clubID, entryID, voidedBy string) (*JournalEntry, error) {
	// Get entry and verify it's posted
	var entry JournalEntry
	err := tx.QueryRow(ctx,
		`SELECT id, club_id, fiscal_period_id, entry_number, entry_date::text, description, status, created_by
		 FROM journal_entries WHERE id = $1 AND club_id = $2 FOR UPDATE`,
		entryID, clubID,
	).Scan(&entry.ID, &entry.ClubID, &entry.FiscalPeriodID, &entry.EntryNumber, &entry.EntryDate,
		&entry.Description, &entry.Status, &entry.CreatedBy)
	if err == pgx.ErrNoRows {
		return nil, ErrEntryNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("getting entry: %w", err)
	}
	if entry.Status != "posted" {
		return nil, ErrEntryNotPosted
	}

	var periodStatus string
	var periodReference bool
	if err := tx.QueryRow(ctx,
		`SELECT status, reference_only FROM fiscal_periods WHERE id = $1 AND club_id = $2 FOR SHARE`,
		entry.FiscalPeriodID, clubID,
	).Scan(&periodStatus, &periodReference); err != nil {
		return nil, fmt.Errorf("checking period: %w", err)
	}
	if periodStatus != "open" {
		return nil, ErrPeriodClosed
	}
	// The reversal has the original's accounts and date, so it has its shape.
	if err := refuseIfReferenceEntryTx(ctx, tx, clubID, entryID, entry.EntryDate, periodReference); err != nil {
		return nil, err
	}

	// Get original lines
	rows, err := tx.Query(ctx,
		`SELECT account_id, debit, credit, description, mva_amount, mva_eligible FROM journal_lines WHERE journal_entry_id = $1`,
		entryID,
	)
	if err != nil {
		return nil, fmt.Errorf("getting lines: %w", err)
	}
	defer rows.Close()

	type origLine struct {
		accountID   string
		debit       float64
		credit      float64
		description string
		mvaAmount   float64
		mvaEligible MVAEligibility
	}
	var origLines []origLine
	for rows.Next() {
		var l origLine
		if err := rows.Scan(&l.accountID, &l.debit, &l.credit, &l.description, &l.mvaAmount, &l.mvaEligible); err != nil {
			return nil, fmt.Errorf("scanning line: %w", err)
		}
		origLines = append(origLines, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating lines: %w", err)
	}

	// Mark original as voided
	_, err = tx.Exec(ctx,
		`UPDATE journal_entries SET status = 'voided', voided_by = $2, voided_at = now(), updated_at = now()
		 WHERE id = $1`,
		entryID, voidedBy,
	)
	if err != nil {
		return nil, fmt.Errorf("voiding entry: %w", err)
	}

	// Create reversal entry (same period, next entry number)
	var reversal JournalEntry
	err = insertWithNextEntryNumber(ctx, tx, entry.ClubID, entry.FiscalPeriodID, func(nextNumber int) error {
		return tx.QueryRow(ctx,
			`INSERT INTO journal_entries (club_id, fiscal_period_id, entry_number, entry_date, description, status, source, created_by, posted_by, posted_at, reverses_entry_id)
			 VALUES ($1, $2, $3, $4, $5, 'posted', 'manual', $6, $6, now(), $7)
			 RETURNING id, club_id, fiscal_period_id, entry_number, entry_date::text, description, status, source, created_by, posted_by, posted_at, created_at, `+automaticEntrySQL,
			entry.ClubID, entry.FiscalPeriodID, nextNumber, entry.EntryDate,
			fmt.Sprintf("Reversering av bilag #%d: %s", entry.EntryNumber, entry.Description),
			voidedBy, entryID,
		).Scan(
			&reversal.ID, &reversal.ClubID, &reversal.FiscalPeriodID, &reversal.EntryNumber,
			&reversal.EntryDate, &reversal.Description, &reversal.Status, &reversal.Source,
			&reversal.CreatedBy, &reversal.PostedBy, &reversal.PostedAt, &reversal.CreatedAt, &reversal.Automatic,
		)
	})
	if err != nil {
		return nil, fmt.Errorf("creating reversal entry: %w", err)
	}

	// Insert reversed lines (swap debit/credit)
	for _, l := range origLines {
		_, err = tx.Exec(ctx,
			`INSERT INTO journal_lines (journal_entry_id, account_id, debit, credit, description, mva_amount, mva_eligible)
			 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			reversal.ID, l.accountID, l.credit, l.debit, l.description, l.mvaAmount, l.mvaEligible,
		)
		if err != nil {
			return nil, fmt.Errorf("inserting reversal line: %w", err)
		}
	}

	return &reversal, nil
}

// GetJournalEntry returns a journal entry with its lines, or nil when the id
// doesn't exist or belongs to another club.
func (s *Service) GetJournalEntry(ctx context.Context, clubID, entryID string) (*JournalEntry, error) {
	var entry JournalEntry
	err := s.db.QueryRow(ctx,
		`SELECT id, club_id, fiscal_period_id, entry_number, entry_date::text, description, status, source,
		        source_id, source_table, attachment_url, created_by, posted_by, posted_at, voided_by, voided_at, created_at,
		        `+automaticEntrySQL+`, `+bankRowEntrySQL+`
		 FROM journal_entries WHERE id = $1 AND club_id = $2`,
		entryID, clubID,
	).Scan(
		&entry.ID, &entry.ClubID, &entry.FiscalPeriodID, &entry.EntryNumber, &entry.EntryDate,
		&entry.Description, &entry.Status, &entry.Source, &entry.SourceID, &entry.SourceTable,
		&entry.AttachmentURL, &entry.CreatedBy, &entry.PostedBy, &entry.PostedAt,
		&entry.VoidedBy, &entry.VoidedAt, &entry.CreatedAt, &entry.Automatic, &entry.BankRowID,
	)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("getting entry: %w", err)
	}

	lines, err := s.getEntryLines(ctx, entryID)
	if err != nil {
		return nil, err
	}
	entry.Lines = lines

	return &entry, nil
}

func (s *Service) getEntryLines(ctx context.Context, entryID string) ([]JournalLine, error) {
	rows, err := s.db.Query(ctx,
		`SELECT jl.id, jl.journal_entry_id, jl.account_id, a.code, a.name, a.account_type, jl.debit, jl.credit, jl.description, jl.mva_amount, jl.mva_eligible
		 FROM journal_lines jl
		 JOIN accounts a ON a.id = jl.account_id
		 WHERE jl.journal_entry_id = $1
		 ORDER BY jl.debit DESC, jl.credit DESC`,
		entryID,
	)
	if err != nil {
		return nil, fmt.Errorf("getting lines: %w", err)
	}
	defer rows.Close()

	var lines []JournalLine
	for rows.Next() {
		var l JournalLine
		if err := rows.Scan(&l.ID, &l.JournalEntryID, &l.AccountID, &l.AccountCode, &l.AccountName, &l.AccountType,
			&l.Debit, &l.Credit, &l.Description, &l.MVAAmount, &l.MVAEligible); err != nil {
			return nil, fmt.Errorf("scanning line: %w", err)
		}
		lines = append(lines, l)
	}
	return lines, rows.Err()
}

// JournalFilters for listing journal entries.
type JournalFilters struct {
	PeriodID  string
	Status    string
	StartDate string
	EndDate   string
	Q         string
	Source    string
	SortBy    string
	SortDir   string
}

var journalSortCols = map[string]string{
	"entry_number": "entry_number",
	"entry_date":   "entry_date",
	"description":  "description",
	"status":       "status",
	"source":       "source",
}

// ListJournalEntries returns journal entries for a club with optional filters.
func (s *Service) ListJournalEntries(ctx context.Context, clubID string, filters JournalFilters) ([]JournalEntry, error) {
	query := `SELECT id, club_id, fiscal_period_id, entry_number, entry_date::text, description, status, source,
	                  source_id, source_table, attachment_url, created_by, posted_by, posted_at, voided_by, voided_at, created_at,
	                  ` + automaticEntrySQL + `, ` + bankRowEntrySQL + `
	           FROM journal_entries WHERE club_id = $1`
	args := []any{clubID}
	argIdx := 2

	if filters.PeriodID != "" {
		query += fmt.Sprintf(` AND fiscal_period_id = $%d`, argIdx)
		args = append(args, filters.PeriodID)
		argIdx++
	}
	if filters.Status != "" {
		query += fmt.Sprintf(` AND status = $%d`, argIdx)
		args = append(args, filters.Status)
		argIdx++
	}
	if filters.Source != "" {
		query += fmt.Sprintf(` AND source = $%d`, argIdx)
		args = append(args, filters.Source)
		argIdx++
	}
	if filters.StartDate != "" {
		query += fmt.Sprintf(` AND entry_date >= $%d`, argIdx)
		args = append(args, filters.StartDate)
		argIdx++
	}
	if filters.EndDate != "" {
		query += fmt.Sprintf(` AND entry_date <= $%d`, argIdx)
		args = append(args, filters.EndDate)
		argIdx++
	}
	if filters.Q != "" {
		query += fmt.Sprintf(` AND description ILIKE $%d`, argIdx)
		args = append(args, "%"+filters.Q+"%")
	}

	col := journalSortCols[filters.SortBy]
	if col == "" {
		col = "entry_number"
	}
	dir := "DESC"
	if filters.SortDir == "asc" {
		dir = "ASC"
	}
	query += fmt.Sprintf(` ORDER BY %s %s LIMIT 500`, col, dir)

	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("listing journal entries: %w", err)
	}
	defer rows.Close()

	var entries []JournalEntry
	for rows.Next() {
		var e JournalEntry
		if err := rows.Scan(
			&e.ID, &e.ClubID, &e.FiscalPeriodID, &e.EntryNumber, &e.EntryDate,
			&e.Description, &e.Status, &e.Source, &e.SourceID, &e.SourceTable,
			&e.AttachmentURL, &e.CreatedBy, &e.PostedBy, &e.PostedAt,
			&e.VoidedBy, &e.VoidedAt, &e.CreatedAt, &e.Automatic, &e.BankRowID,
		); err != nil {
			return nil, fmt.Errorf("scanning entry: %w", err)
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for i := range entries {
		lines, err := s.getEntryLines(ctx, entries[i].ID)
		if err != nil {
			return nil, err
		}
		entries[i].Lines = lines
	}

	return entries, nil
}

// entryNumberAttempts bounds how often a bilag number is re-read after a
// concurrent writer took it. Each failed attempt waited for that writer to
// commit, so the bound only needs to exceed the writers that can be in
// flight in one period at once.
const entryNumberAttempts = 25

// insertWithNextEntryNumber runs insert with the period's next bilag number
// (MAX+1). The period is only share-locked, so two writers can read the
// same MAX; the loser's insert hits the (club, period, entry_number) unique
// key. That attempt is rolled back to a savepoint and retried with a fresh
// MAX, which by then includes the winner's committed number. Any other
// error, including other unique keys, is returned as is.
func insertWithNextEntryNumber(ctx context.Context, tx pgx.Tx, clubID, periodID string, insert func(entryNumber int) error) error {
	var lastErr error
	for attempt := 0; attempt < entryNumberAttempts; attempt++ {
		if _, err := tx.Exec(ctx, `SAVEPOINT entry_number`); err != nil {
			return fmt.Errorf("savepoint: %w", err)
		}
		var n int
		if err := tx.QueryRow(ctx,
			`SELECT COALESCE(MAX(entry_number), 0) + 1 FROM journal_entries
			  WHERE club_id = $1 AND fiscal_period_id = $2`,
			clubID, periodID,
		).Scan(&n); err != nil {
			return fmt.Errorf("getting next entry number: %w", err)
		}
		err := insert(n)
		if err == nil {
			if _, rerr := tx.Exec(ctx, `RELEASE SAVEPOINT entry_number`); rerr != nil {
				return fmt.Errorf("release savepoint: %w", rerr)
			}
			return nil
		}
		if !isEntryNumberCollision(err) {
			return err
		}
		lastErr = err
		if _, rerr := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT entry_number`); rerr != nil {
			return fmt.Errorf("rollback to savepoint: %w", rerr)
		}
	}
	return fmt.Errorf("allocating a bilag number: %w", lastErr)
}

func isEntryNumberCollision(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && strings.Contains(pgErr.ConstraintName, "entry_number")
}
