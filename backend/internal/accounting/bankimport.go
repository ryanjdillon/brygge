package accounting

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"gopkg.in/yaml.v3"
)

// BankRow is the internal normalized representation of a bank transaction.
// All parsers (CSV, API) produce this same struct.
type BankRow struct {
	Date        time.Time
	Description string
	Amount      float64 // positive = inflow, negative = outflow
	Balance     *float64
	Reference   string
	KID         string
	Counterpart string
	FromAccount string // sender bank account number (for intra-bank transfer detection)
	ToAccount   string // receiver bank account number
}

// BankFormat defines how to parse a specific bank's CSV format.
// Loaded from YAML manifests in formats/*.yaml.
type BankFormat struct {
	Code               string   `yaml:"code"`
	Name               string   `yaml:"name"`
	Delimiter          string   `yaml:"delimiter"`
	DateColumn         string   `yaml:"date_column"`
	DateFormat         string   `yaml:"date_format"`
	DescriptionColumns []string `yaml:"description_columns"`
	AmountColumn       string   `yaml:"amount_column"`
	AmountSign         string   `yaml:"amount_sign"` // positive_in (default) | negated_out
	DebitColumn        string   `yaml:"debit_column"`
	CreditColumn       string   `yaml:"credit_column"`
	BalanceColumn      string   `yaml:"balance_column"`
	KIDColumn          string   `yaml:"kid_column"`
	RefColumn          string   `yaml:"ref_column"`
	CounterpartColumns []string `yaml:"counterpart_columns"`
	FromAccountColumn  string   `yaml:"from_account_column"`
	ToAccountColumn    string   `yaml:"to_account_column"`
	SkipRows           int      `yaml:"skip_rows"`
	// CounterpartCharset names a legacy encoding used only by the payer-name
	// field (some Norwegian banks store names via a 7-bit giro subsystem while
	// the rest of the file is UTF-8). "iso646-no" reverses that substitution.
	CounterpartCharset string `yaml:"counterpart_charset"`
}

func (f BankFormat) delimRune() rune {
	if f.Delimiter == "" {
		return ';'
	}
	return rune(f.Delimiter[0])
}

//go:embed formats/*.yaml
var formatFiles embed.FS

// BankFormats is the registry of available bank formats, keyed by code.
// Populated at init from embedded YAML manifests.
var BankFormats = map[string]BankFormat{}

func init() {
	if err := loadFormats(formatFiles, "formats"); err != nil {
		panic(fmt.Errorf("loading bank formats: %w", err))
	}
}

func loadFormats(fsys fs.FS, dir string) error {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		data, err := fs.ReadFile(fsys, dir+"/"+e.Name())
		if err != nil {
			return fmt.Errorf("%s: %w", e.Name(), err)
		}
		var f BankFormat
		if err := yaml.Unmarshal(data, &f); err != nil {
			return fmt.Errorf("%s: %w", e.Name(), err)
		}
		if f.Code == "" {
			return fmt.Errorf("%s: missing code", e.Name())
		}
		if _, dup := BankFormats[f.Code]; dup {
			return fmt.Errorf("duplicate bank format code: %s", f.Code)
		}
		BankFormats[f.Code] = f
	}
	return nil
}

// CSVParser parses a bank CSV file using a specific BankFormat configuration.
type CSVParser struct {
	Format BankFormat
}

// Parse reads a CSV and returns normalized BankRows.
func (p *CSVParser) Parse(reader io.Reader) ([]BankRow, error) {
	r := csv.NewReader(reader)
	r.Comma = p.Format.delimRune()
	r.LazyQuotes = true
	r.TrimLeadingSpace = true
	r.FieldsPerRecord = -1

	for i := 0; i < p.Format.SkipRows; i++ {
		if _, err := r.Read(); err != nil {
			return nil, fmt.Errorf("skipping header row %d: %w", i, err)
		}
	}

	header, err := r.Read()
	if err != nil {
		return nil, fmt.Errorf("reading header: %w", err)
	}

	colIdx := make(map[string]int)
	for i, col := range header {
		colIdx[strings.TrimSpace(stripBOM(col))] = i
	}

	dateIdx := findCol(colIdx, p.Format.DateColumn)
	descIdxs := findCols(colIdx, p.Format.DescriptionColumns)
	amountIdx := findCol(colIdx, p.Format.AmountColumn)
	debitIdx := findCol(colIdx, p.Format.DebitColumn)
	creditIdx := findCol(colIdx, p.Format.CreditColumn)
	balanceIdx := findCol(colIdx, p.Format.BalanceColumn)
	kidIdx := findCol(colIdx, p.Format.KIDColumn)
	refIdx := findCol(colIdx, p.Format.RefColumn)
	counterIdxs := findCols(colIdx, p.Format.CounterpartColumns)
	fromAcctIdx := findCol(colIdx, p.Format.FromAccountColumn)
	toAcctIdx := findCol(colIdx, p.Format.ToAccountColumn)

	if dateIdx < 0 {
		return nil, fmt.Errorf("date column %q not found in header", p.Format.DateColumn)
	}
	if len(descIdxs) == 0 {
		return nil, fmt.Errorf("no description columns matched in header: %v", p.Format.DescriptionColumns)
	}

	var rows []BankRow
	for {
		record, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			continue
		}

		date, err := time.Parse(p.Format.DateFormat, strings.TrimSpace(safeGet(record, dateIdx)))
		if err != nil {
			continue
		}

		var amount float64
		switch {
		case amountIdx >= 0:
			amount = parseNorwegianNumber(safeGet(record, amountIdx))
			if p.Format.AmountSign == "negated_out" {
				amount = -amount
			}
		default:
			debitVal := parseNorwegianNumber(safeGet(record, debitIdx))
			creditVal := parseNorwegianNumber(safeGet(record, creditIdx))
			if debitVal != 0 {
				amount = -debitVal
			} else {
				amount = creditVal
			}
		}

		counterpart := firstNonEmpty(record, counterIdxs)
		if p.Format.CounterpartCharset == "iso646-no" {
			counterpart = decodeISO646NOName(counterpart)
		}

		row := BankRow{
			Date:        date,
			Description: joinNonEmpty(record, descIdxs, " · "),
			Amount:      amount,
			Reference:   strings.TrimSpace(safeGet(record, refIdx)),
			KID:         strings.TrimSpace(safeGet(record, kidIdx)),
			Counterpart: counterpart,
			FromAccount: strings.TrimSpace(safeGet(record, fromAcctIdx)),
			ToAccount:   strings.TrimSpace(safeGet(record, toAcctIdx)),
		}

		if balanceIdx >= 0 {
			balStr := strings.TrimSpace(safeGet(record, balanceIdx))
			if balStr != "" {
				bal := parseNorwegianNumber(balStr)
				row.Balance = &bal
			}
		}

		rows = append(rows, row)
	}

	return rows, nil
}

// ListBankFormats returns the available bank format codes, sorted for stable output.
func ListBankFormats() []string {
	names := make([]string, 0, len(BankFormats))
	for k := range BankFormats {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// ImportResult summarizes one bank-import call.
type ImportResult struct {
	Imported      int
	SkippedDup    int
	Matched       int
	Transfers     int      // intra-bank transfer pairs auto-linked
	ClosedPeriods []string // labels of closed periods that prevented auto-match (e.g. "2025")
	// MissingPeriods lists the years (e.g. "2027") of rows the automatic
	// passes left unbooked because no fiscal period exists for them: an
	// import never opens a year (BRY-578). The rows wait, without a
	// RowErrors entry, and are booked by the first sync after the treasurer
	// creates the year.
	MissingPeriods []string
	// RowErrors lists rows whose auto-match failed after an invoice was
	// found. The row stays unmatched for manual Tildel; the reason is
	// surfaced instead of being swallowed.
	RowErrors []ImportRowError
	// KIDSkippedSettled counts rows the KID cascade matched to a faktura
	// that turned out to be settled once it was locked (most likely a
	// double payment); each also has a RowErrors entry.
	KIDSkippedSettled int
	// Refreshed counts provisional rows updated in place with the settled
	// text of an incoming row carrying the same bank reference
	// (refreshProvisionalByReference).
	Refreshed int
	// ReferenceMismatches lists provisional rows whose settled row, under
	// the same bank reference, came with another amount or date; both are
	// left for the treasurer.
	ReferenceMismatches []ReferenceMismatch
	// Superseded counts provisional rows (provisionalRowSQL) dismissed
	// because their settled row is now imported; ProvisionalAmbiguous lists
	// provisional rows that could not be paired one to one.
	Superseded           int
	ProvisionalAmbiguous []ProvisionalBankRow
	// LastRowDate is the statement's last day (bank_imports.period_to), and
	// ProvisionalRows the unbooked provisional rows this import still holds
	// on that day. A statement exported on the day it ends can carry
	// in-flight transfers as provisional rows.
	LastRowDate     string
	ProvisionalRows int
	// AutoAssign reports the KID-less deposits the bank auto-assign rule
	// booked after the import; nil when the club has not opted in.
	AutoAssign *AutoAssignResult
	// StripeBooking reports the Stripe charges and fees booked after the
	// import; nil when there was nothing to book or no importing user.
	StripeBooking *StripeBookResult
	// StripePayouts reports the Stripe payout sweep after that booking;
	// nil when there was nothing to look at or no importing user.
	StripePayouts *StripePayoutSweepResult
	// VippsPayouts reports the Vipps payout sweep after the import, so a
	// deposit uploaded after its charges clears on upload; nil on the legacy
	// model, without an importing user, or when BookingDeferred.
	VippsPayouts *VippsPayoutSweepResult
	// BookingDeferred is true when the Vipps booking slot stayed busy past
	// the person's wait (another Vipps booking holds it): the import stands
	// and the payouts are cleared by the next sync.
	BookingDeferred bool
}

// ImportRowError is one auto-match failure on an imported bank row.
type ImportRowError struct {
	RowID  string  `json:"row_id"`
	Date   string  `json:"date"`
	Amount float64 `json:"amount"`
	Reason string  `json:"reason"`
}

func (r *ImportResult) rowError(rowID string, row BankRow, reason string) {
	r.RowErrors = append(r.RowErrors, ImportRowError{
		RowID:  rowID,
		Date:   row.Date.Format("2006-01-02"),
		Amount: row.Amount,
		Reason: reason,
	})
}

// ReimportResult reports a re-import that replaced only the unmatched rows of
// an existing import.
type ReimportResult struct {
	ImportResult
	Deleted       int64 // unmatched/non-dismissed rows removed before re-parse
	SkippedBooked int   // parsed rows skipped because a kept row (booked, dismissed or declined) already represents them
}

// ReimportBankRows re-parses a corrected upload for an existing import and
// replaces ONLY its unmatched, non-dismissed, non-refund-paired rows that no
// person's undo declined (a declined row carries that decision, ACC-13(b):
// re-inserted from the file it would lose it and be booked again). Matched
// rows carry a booked bilag + payment and are never touched. A parsed row that
// a surviving kept row (booked, or unbooked but dismissed or declined by a
// person) already represents — keyed on (date, amount, arkivref found in
// EITHER reference or kid_number, so an originally mis-parsed match is still
// recognised) — is skipped, so a re-import can never duplicate an
// already-matched payment, nor put an undecided twin next to a row a person
// dismissed or declined (a twin with another hash would be booked by the
// automatic passes the declined row is kept out of). Fresh rows go through the normal insert + auto-match
// cascade.
func (s *Service) ReimportBankRows(ctx context.Context, clubID, importID, periodOverride string, rows []BankRow) (ReimportResult, error) {
	var res ReimportResult
	if err := s.recordStatementPeriod(ctx, clubID, importID, rows); err != nil {
		return res, err
	}

	tag, err := s.db.Exec(ctx,
		`DELETE FROM bank_import_rows
		  WHERE bank_import_id = $1
		    AND journal_entry_id IS NULL
		    AND dismissed_at IS NULL
		    AND refund_paired_with IS NULL
		    AND auto_declined_at IS NULL
		    AND NOT `+InPowerRoundSQL("bank_import_rows"),
		importID,
	)
	if err != nil {
		return res, fmt.Errorf("clearing unmatched rows: %w", err)
	}
	res.Deleted = tag.RowsAffected()

	fresh, skipped, err := s.skipRowsAlreadyBooked(ctx, clubID, "", rows)
	if err != nil {
		return res, err
	}
	res.SkippedBooked = skipped

	imp, err := s.ImportBankRows(ctx, clubID, importID, periodOverride, fresh)
	if err != nil {
		return res, err
	}
	res.ImportResult = imp
	return res, nil
}

// skipRowsAlreadyBooked drops any parsed row that a surviving row the reimport
// keeps already represents — same booking (row_date + amount + arkivref/KID)
// with a journal entry attached, or unbooked but dismissed or declined
// (auto_declined_at) by a person. It returns the rows safe to re-insert plus
// the number skipped. This is what stops a re-import from duplicating a booked
// payment when the file's date range overlaps transactions that were
// previously mis-parsed and separately booked, and from adding an unmarked
// twin of a dismissed or declined row when the corrected file changes its
// hash. Rows without an arkivref are not matched: amount and date alone are no
// evidence of the same booking. A "-" counts as no arkivref, on either side.
// A kept row's kid_number is compared only when that row has no arkivref of
// its own (the mis-parse case); a kept row with a real arkivref is matched on
// it alone, so another booking whose KID happens to equal this row's arkivref
// is not mistaken for it. bankAccountCode, when set (the account reimport),
// limits the kept rows to that bank account; "" means any.
func (s *Service) skipRowsAlreadyBooked(ctx context.Context, clubID, bankAccountCode string, rows []BankRow) ([]BankRow, int, error) {
	var fresh []BankRow
	skipped := 0
	for _, row := range rows {
		ref := strings.TrimSpace(row.Reference)
		if ref != "" && ref != "-" {
			var booked bool
			if err := s.db.QueryRow(ctx,
				`SELECT EXISTS (
				    SELECT 1 FROM bank_import_rows bir
				      JOIN bank_imports bi ON bi.id = bir.bank_import_id
				     WHERE bir.club_id = $1
				       AND (bir.journal_entry_id IS NOT NULL
				            OR bir.dismissed_at IS NOT NULL
				            OR bir.auto_declined_at IS NOT NULL
				            OR `+InPowerRoundSQL("bir")+`)
				       AND bir.row_date = $2
				       AND bir.amount = $3
				       AND ($4 = bir.reference
				            OR (COALESCE(NULLIF(btrim(bir.reference), '-'), '') = '' AND $4 = bir.kid_number))
				       AND ($5 = '' OR bi.bank_account_code = $5)
				 )`,
				clubID, row.Date, row.Amount, ref, bankAccountCode,
			).Scan(&booked); err != nil {
				return nil, 0, fmt.Errorf("checking booked duplicate: %w", err)
			}
			if booked {
				skipped++
				continue
			}
		}
		fresh = append(fresh, row)
	}
	return fresh, skipped, nil
}

// ReimportAccountBankRows does a full-account reconcile from one complete CSV.
// It clears the account's unmatched ghost rows *only within the date range the
// CSV actually covers* — rows outside that window are left alone (this file
// doesn't re-provide them), and booked rows (bilag + payment) are never touched
// regardless, nor are dismissed, refund-paired or declined rows (a person's
// undo, ACC-13(b), which a re-inserted row would lose). It then imports the supplied rows into targetImportID; a booked
// transaction that reappears in the file is skipped so no payment is
// duplicated. Use for a periodic "import everything since Jan 1 for this
// account" cleanup pass. See BRY-222.
func (s *Service) ReimportAccountBankRows(ctx context.Context, clubID, bankAccountCode, targetImportID, periodOverride string, rows []BankRow) (ReimportResult, error) {
	var res ReimportResult

	// Nothing parsed → clear nothing. Deleting on an empty file would be an
	// unbounded wipe with no replacement.
	if len(rows) == 0 {
		return res, nil
	}

	from, to := rows[0].Date, rows[0].Date
	for _, row := range rows {
		if row.Date.Before(from) {
			from = row.Date
		}
		if row.Date.After(to) {
			to = row.Date
		}
	}

	tag, err := s.db.Exec(ctx,
		`DELETE FROM bank_import_rows
		  WHERE journal_entry_id IS NULL
		    AND dismissed_at IS NULL
		    AND refund_paired_with IS NULL
		    AND auto_declined_at IS NULL
		    AND NOT `+InPowerRoundSQL("bank_import_rows")+`
		    AND row_date BETWEEN $3 AND $4
		    AND bank_import_id IN (
		      SELECT id FROM bank_imports WHERE club_id = $1 AND bank_account_code = $2
		    )`,
		clubID, bankAccountCode, from, to,
	)
	if err != nil {
		return res, fmt.Errorf("clearing unmatched account rows: %w", err)
	}
	res.Deleted = tag.RowsAffected()
	if err := s.recordStatementPeriod(ctx, clubID, targetImportID, rows); err != nil {
		return res, err
	}

	fresh, skipped, err := s.skipRowsAlreadyBooked(ctx, clubID, bankAccountCode, rows)
	if err != nil {
		return res, err
	}
	res.SkippedBooked = skipped

	imp, err := s.ImportBankRows(ctx, clubID, targetImportID, periodOverride, fresh)
	if err != nil {
		return res, err
	}
	res.ImportResult = imp
	return res, nil
}

// enrichBankRow recovers what a statement row leaves out of its own columns.
// Norwegian banks often leave the KID column empty for rows whose payer typed
// the reference into the description ("Forklaring") instead, so the KID is
// recovered from the description. And the Motpart column for inbound
// transfers often carries the club's own account label rather than the
// payer's name; when the description carries "Fra: <Name> Betalt:", that
// name is the counterpart. The dedup hash is computed on the raw row, before
// this, so re-imports of the same statement still dedup.
func enrichBankRow(row BankRow) BankRow {
	if row.KID == "" {
		if extracted := ExtractKIDFromDescription(row.Description); extracted != "" {
			row.KID = extracted
		}
	}
	if payer := ExtractPayerFromDescription(row.Description); payer != "" {
		row.Counterpart = payer
	}
	return row
}

// BankRowHash computes the dedup hash for a normalized bank row, scoped per club.
// Recipe must stay in sync with the SQL backfill in the dedup migration.
func BankRowHash(clubID string, row BankRow) string {
	parts := []string{
		row.Date.Format("2006-01-02"),
		strconv.FormatFloat(row.Amount, 'f', 2, 64),
		row.Reference,
		row.Description,
		row.Counterpart,
	}
	h := sha256.Sum256([]byte(strings.ToLower(strings.Join(parts, "|"))))
	return hex.EncodeToString(h[:])
}

// ImportBankRows stores parsed bank rows (dedup by club_id + row_hash) and runs
// KID auto-matching on newly inserted rows. Each created journal entry is
// posted to the existing fiscal period whose date range contains the row's
// date; a missing period is never created (BRY-578). Rows whose target period
// is missing, closed or locked are stored but not auto-matched.
//
// The optional periodOverride argument, if non-empty, forces every row to
// land in that one period regardless of date — kept for migration / special
// cases where the treasurer needs to consolidate.
// kidMatchCandidates returns the distinct non-empty KID-like values worth
// matching a bank row against an invoice's kid_number: the parsed KID, the
// arkivref (some giro-med-melding exports carry the KID there), and any KID
// embedded in the description. Matching is exact-equality against real invoice
// KIDs, so trying extra candidates can't produce a false match.
func kidMatchCandidates(row BankRow) []string {
	seen := map[string]bool{}
	var out []string
	for _, c := range []string{row.KID, row.Reference, ExtractKIDFromDescription(row.Description)} {
		c = strings.TrimSpace(c)
		if c != "" && !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out
}

// ImportBankRows stores a bank statement's rows and runs the cascade that
// brings the books up to date as the importing user: the KID match, transfers,
// bank auto-assign, the Stripe booking and payout sweep, and the Vipps payout
// sweep (in the club's Vipps booking slot; ImportResult.BookingDeferred when it
// stays busy past a person's wait, the import itself standing).
func (s *Service) ImportBankRows(ctx context.Context, clubID, importID, periodOverride string, rows []BankRow) (ImportResult, error) { //nolint:gocognit,cyclop // per-row import and cascade in one pass; split tracked in BRY-424
	var res ImportResult
	closedYears := map[int]bool{}
	missingYears := map[int]bool{}

	bankAccount := bankAccountCode
	var importedBy string
	if err := s.db.QueryRow(ctx,
		`SELECT bank_account_code, imported_by FROM bank_imports WHERE id = $1 AND club_id = $2`,
		importID, clubID,
	).Scan(&bankAccount, &importedBy); err != nil {
		// Fall back to default if the column isn't readable (pre-migration data).
		bankAccount = bankAccountCode
	}
	imp, err := s.statementImportFor(ctx, clubID, importID, bankAccount, rows)
	if err != nil {
		return res, err
	}
	// With bank auto-assign on, the name+amount step below stands down and
	// the rule runs once the rows are stored.
	bankAuto, err := s.BankAutoAssignEnabled(ctx, clubID)
	if err != nil {
		return res, err
	}

	for _, row := range rows {
		var balance *float64
		if row.Balance != nil {
			balance = row.Balance
		}

		// Compute the dedup hash on the RAW CSV row state — the
		// recipe is documented to stay in lockstep with the
		// migration that backfilled hashes for existing data.
		// Enrichment (KID + payer extraction below) happens after
		// so re-imports of the same CSV still dedup correctly.
		hash := BankRowHash(clubID, row)

		row = enrichBankRow(row)

		// Arkivref (bank's canonical booking ID) is stable across
		// re-exports even when Sparebank reformats the description
		// text. Check it before the hash insert so overlapping CSV
		// date ranges never create a second row for the same booking.
		// The one exception refreshes a provisional in-flight row with
		// its settled text (refreshProvisionalByReference).
		if handled, rerr := s.importByReference(ctx, clubID, importedBy, imp, row, hash, &res); rerr != nil {
			return res, rerr
		} else if handled {
			continue
		}

		var rowID string
		err := s.db.QueryRow(ctx,
			`INSERT INTO bank_import_rows
			   (bank_import_id, club_id, row_date, description, amount, balance, reference, kid_number, counterpart, row_hash, from_account, to_account)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
			 ON CONFLICT (club_id, row_hash) DO NOTHING
			 RETURNING id`,
			importID, clubID, row.Date, row.Description, row.Amount, balance,
			row.Reference, row.KID, row.Counterpart, hash, row.FromAccount, row.ToAccount,
		).Scan(&rowID)
		if err == pgx.ErrNoRows {
			res.SkippedDup++
			if rerr := s.markReseenByHash(ctx, clubID, imp, row, hash); rerr != nil {
				return res, rerr
			}
			continue
		}
		if err != nil {
			return res, fmt.Errorf("inserting bank row: %w", err)
		}
		res.Imported++

		// A rejected-KID notice ("KID … ble ikke akseptert") is the bank
		// saying the money never arrived; it is stored for Tildel but never
		// matched, as in bank sync.
		if row.Amount <= 0 || IsRejectedKIDDescription(row.Description) {
			continue
		}

		invoiceID := s.findCascadeInvoice(ctx, clubID, row, !bankAuto)
		if invoiceID == "" {
			continue
		}

		// Posting needs a real user for posted_by (FK to users). Without
		// one the entry would be left as an unposted orphan draft while the
		// row stays unmatched — and a later bank sync books it again.
		if importedBy == "" {
			res.rowError(rowID, row, "import has no importing user; match it manually")
			continue
		}

		err = s.bookKIDCascadeMatch(ctx, clubID, kidCascadeMatch{
			rowID: rowID, invoiceID: invoiceID,
			actorID: importedBy, bankAccount: bankAccount,
			kid: row.KID, desc: row.Description, date: row.Date, amount: row.Amount,
			periodOverride: periodOverride,
		})
		switch {
		case err == nil:
			res.Matched++
		case errors.Is(err, errInvoiceSettled):
			res.KIDSkippedSettled++
			res.rowError(rowID, row, "faktura already settled; possible double payment")
		case errors.Is(err, errInvoiceNotOpen):
			res.rowError(rowID, row, "faktura no longer open")
		case errors.Is(err, ErrImportedNoOpeningBalance):
			// Not a double payment: the row waits in Tildel until the
			// opening balance carries the imported faktura's receivable.
			res.rowError(rowID, row, ErrImportedNoOpeningBalance.Error())
		case errors.Is(err, errKIDRowTaken):
			// A concurrent sync booked (or the treasurer dismissed) this
			// very row; it is not in Tildel, so there is nothing to report.
		case errors.Is(err, errKIDPeriodClosed):
			closedYears[row.Date.Year()] = true
		case errors.Is(err, errNoFiscalPeriod):
			// No fiscal year for the row yet: not an error, the row waits
			// for the treasurer to create the year (BRY-578).
			missingYears[row.Date.Year()] = true
		default:
			res.rowError(rowID, row, err.Error())
		}
	}

	// Infer this import's own bank account number from the imported rows
	// (it's the value that appears across many rows' from/to columns) and
	// persist it on bank_imports so the transfer detector can use it.
	if num := inferOwnAccountNumber(rows); num != "" {
		_, _ = s.db.Exec(ctx,
			`UPDATE bank_imports SET bank_account_number = $1 WHERE id = $2 AND bank_account_number = ''`,
			num, importID,
		)
	}

	// Settle provisional rows before transfer detection, so a stale
	// in-flight row is never paired as one side of a transfer.
	s.settleProvisionalRows(ctx, clubID, importedBy, imp, &res)

	// Detect intra-bank transfers: rows on this import that match an
	// unmatched row on another of the club's bank imports (different
	// bank_account_code), same date, opposite amounts, account numbers
	// crossing. Auto-link both rows to a single draft entry.
	if importedBy != "" {
		transfers, skipped, missing, derr := s.detectIntraBankTransfers(ctx, clubID, importID, periodOverride, importedBy)
		if derr != nil {
			return res, fmt.Errorf("intra-bank transfer detection: %w", derr)
		}
		res.Transfers = transfers
		addYears(closedYears, skipped)
		addYears(missingYears, missing)
	}

	// Book the unambiguous KID-less deposits (BRY-366). Club-wide, so rows
	// an earlier import left in Tildel are booked too; without an importing
	// user nothing is booked and the rows are reported as no_actor.
	res.AutoAssign = s.AutoAssignBankDepositsReported(ctx, clubID, importedBy, BankAutoAssignOpts{
		Trigger:        BankAutoAssignTriggerImport,
		ImportID:       importID,
		PeriodOverride: periodOverride,
	})
	addYears(missingYears, res.AutoAssign.noPeriodYears())
	addYears(closedYears, res.AutoAssign.closedPeriodYears())

	// Book the Stripe charges and fees that are ready and clear the payouts
	// this upload brought the deposits of, as the bank sync does, so an
	// upload alone brings the books up to date.
	res.StripeBooking, res.StripePayouts = s.BookStripeBalanceReported(ctx, clubID, importedBy)

	// Clear the Vipps payouts this upload brought the deposits of, symmetric
	// with Stripe: a deposit uploaded after its charges are booked clears on
	// upload, not at the next sync. The sweep only opens existing periods and
	// skips a settlement that is not posted, referenced or netting, as in a
	// sync. Without an importing user nothing is booked.
	if importedBy != "" {
		if perCharge, perr := s.VippsPerChargeEnabled(ctx, clubID); perr != nil {
			s.log.Warn().Err(perr).Str("club_id", clubID).Msg("bank import: checking the vipps model failed; payout sweep skipped")
		} else if perCharge {
			res.VippsPayouts, res.BookingDeferred = s.sweepVippsPayoutsInSlot(ctx, clubID, importedBy)
			addYears(missingYears, res.VippsPayouts.noPeriodYears())
			addYears(closedYears, res.VippsPayouts.closedPeriodYears())
		}
	}

	res.ClosedPeriods = yearLabels(closedYears)
	res.MissingPeriods = yearLabels(missingYears)

	return res, nil
}

// resolvePeriod returns the fiscal period that should hold an entry for the
// given row date. If override is non-empty, it's used verbatim. Otherwise
// the period containing the date is found-or-created.
func (s *Service) resolvePeriod(ctx context.Context, clubID string, date time.Time, override string) (id, status string, err error) {
	return resolvePeriodIn(ctx, s.db, clubID, date, override)
}

// resolvePeriodIn is resolvePeriod on q, so a transaction holding a lock
// resolves the period on its own connection.
func resolvePeriodIn(ctx context.Context, q dbtx, clubID string, date time.Time, override string) (id, status string, err error) {
	if override != "" {
		err = q.QueryRow(ctx,
			`SELECT id, status FROM fiscal_periods WHERE id = $1 AND club_id = $2`,
			override, clubID,
		).Scan(&id, &status)
		if err != nil {
			return "", "", fmt.Errorf("loading override period: %w", err)
		}
		return id, status, nil
	}
	return resolvePeriodForDate(ctx, q, clubID, date)
}

// InferOwnAccountNumber picks the bank account number that this CSV
// represents by counting which value appears most often across the
// from_account and to_account columns of all rows. The bank itself
// always sits on one side of every transaction it lists.
func InferOwnAccountNumber(rows []BankRow) string {
	return inferOwnAccountNumber(rows)
}

func inferOwnAccountNumber(rows []BankRow) string {
	counts := map[string]int{}
	for _, r := range rows {
		if r.FromAccount != "" {
			counts[r.FromAccount]++
		}
		if r.ToAccount != "" {
			counts[r.ToAccount]++
		}
	}
	var best string
	var bestN int
	for k, n := range counts {
		if n > bestN {
			best = k
			bestN = n
		}
	}
	return best
}

// detectIntraBankTransfers pairs unmatched rows on this import with
// unmatched rows on another import (different bank_account_code) where:
//   - dates match
//   - amounts sum to zero (opposite signs)
//   - the two rows' from_account/to_account references identify the
//     other import's bank account number
//
// For each pair, create one draft journal entry crediting the sending
// account and debiting the receiving account, then link both rows.
//
// It runs from import and bank sync, both automatic, so it never creates a
// fiscal period (BRY-578): a pair dated in a year with no period is left
// unpaired and its year returned in missingYears; one in a closed or locked
// period is left and its year returned in skippedClosedYears. An import's
// period override is loaded, never created. A row a person's undo declined
// (auto_declined_at, ACC-13(b): an undone transfer marks both rows), a row a
// person dismissed (the "Intern overføring" workaround for a pair booked by
// hand) and a row paired as a refund are never paired, on either side, in
// the candidate query or in the guarded link.
//
// The draft and the link of both rows commit together (pairIntraBankTransfer),
// so a lost race or a cancelled context never leaves an orphan draft.
func (s *Service) detectIntraBankTransfers(ctx context.Context, clubID, importID, periodOverride, createdBy string) (matched int, skippedClosedYears, missingYears []int, _ error) {
	rows, err := s.db.Query(ctx,
		`WITH this_import AS (
		   SELECT bank_account_code, bank_account_number FROM bank_imports WHERE id = $1
		 )
		 SELECT r1.id, r1.row_date, r1.amount, r2.id, r1.description
		 FROM bank_import_rows r1
		 CROSS JOIN this_import ti
		 JOIN bank_import_rows r2 ON r2.club_id = r1.club_id
		   AND r2.row_date  = r1.row_date
		   AND r2.amount    = -r1.amount
		   AND r2.journal_entry_id IS NULL
		   AND r2.auto_declined_at IS NULL
		   AND r2.dismissed_at IS NULL
		   AND r2.refund_paired_with IS NULL
		   AND r2.id <> r1.id
		 JOIN bank_imports bi2 ON bi2.id = r2.bank_import_id
		   AND bi2.bank_account_code <> ti.bank_account_code
		   AND (bi2.bank_account_number = '' OR ti.bank_account_number = '' OR (
		         (r1.from_account = bi2.bank_account_number OR r1.to_account = bi2.bank_account_number)
		         AND (r2.from_account = ti.bank_account_number OR r2.to_account = ti.bank_account_number)
		       ))
		 WHERE r1.bank_import_id = $1
		   AND r1.club_id        = $2
		   AND r1.journal_entry_id IS NULL
		   AND r1.auto_declined_at IS NULL
		   AND r1.dismissed_at IS NULL
		   AND r1.refund_paired_with IS NULL
		   AND NOT `+referenceDateSQL("r1.club_id", "r1.row_date")+`
		   AND NOT `+referenceDateSQL("r2.club_id", "r2.row_date"),
		importID, clubID,
	)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("querying transfer candidates: %w", err)
	}
	defer rows.Close()

	// The bank accounts only select the candidates here; the booking reads
	// them under the import lock (pairIntraBankTransfer, BRY-674).
	type pair struct {
		r1ID, r2ID, desc string
		date             time.Time
		amount           float64
	}
	var pairs []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.r1ID, &p.date, &p.amount, &p.r2ID, &p.desc); err != nil {
			s.log.Warn().Err(err).Msg("transfer detect scan error")
			continue
		}
		pairs = append(pairs, p)
	}
	rows.Close()

	closedYearSet := map[int]bool{}
	missingYearSet := map[int]bool{}
	used := map[string]bool{}
	for _, p := range pairs {
		if used[p.r1ID] || used[p.r2ID] {
			continue
		}
		// A cancelled request or run stops here with what it paired.
		if ctx.Err() != nil {
			break
		}
		amount := p.amount
		if amount < 0 {
			amount = -amount
		}
		// The bank accounts read above only chose the candidates: the booking
		// reads them again under the import lock (BRY-674).
		err := s.pairIntraBankTransfer(ctx, clubID, createdBy, periodOverride, intraBankPair{
			r1ID: p.r1ID, r2ID: p.r2ID, r1Incoming: p.amount > 0,
			desc: p.desc, date: p.date, amount: amount,
		})
		switch {
		case err == nil:
		case errors.Is(err, errNoFiscalPeriod):
			missingYearSet[p.date.Year()] = true
			continue
		case errors.Is(err, ErrVippsPeriodClosed), errors.Is(err, ErrPeriodClosed):
			// Closed or locked, also when closed between the period read and
			// the entry insert.
			closedYearSet[p.date.Year()] = true
			continue
		case errors.Is(err, errTransferRowTaken), errors.Is(err, errTransferOneAccount):
			// One side was booked, dismissed, refund-paired or declined
			// concurrently, or a reassign put both rows on one bank account: a
			// transfer needs both rows on two accounts, and nothing was kept.
			continue
		default:
			s.log.Warn().Err(err).Str("bank_row_id", p.r1ID).Msg("intra-bank transfer: pairing failed; rows stay unmatched")
			continue
		}
		used[p.r1ID] = true
		used[p.r2ID] = true
		matched++
	}
	for y := range closedYearSet {
		skippedClosedYears = append(skippedClosedYears, y)
	}
	for y := range missingYearSet {
		missingYears = append(missingYears, y)
	}
	return matched, skippedClosedYears, missingYears, nil
}

// errTransferRowTaken means one row of a transfer pair was booked,
// dismissed, refund-paired or declined after the candidate query.
var errTransferRowTaken = errors.New("transfer row was taken concurrently")

// errTransferOneAccount means both rows of a detected pair are on one bank
// account under the import lock: a reassign moved one import onto the
// other's account after the candidate query.
var errTransferOneAccount = errors.New("transfer rows are on one bank account")

// intraBankPair is one transfer to book: both rows, the GL codes the entry
// debits and credits, and the amount (positive). The detector sets
// r1Incoming instead of the codes; pairIntraBankTransfer reads them under
// the import lock.
type intraBankPair struct {
	r1ID, r2ID, debitCode, creditCode, desc string
	r1Incoming                              bool
	date                                    time.Time
	amount                                  float64
}

// transferRowEligibleSQL is true for a row transfer pairing may link: not
// booked, not declined by a person's undo, not dismissed and not paired as a
// refund.
const transferRowEligibleSQL = `journal_entry_id IS NULL AND auto_declined_at IS NULL AND dismissed_at IS NULL AND refund_paired_with IS NULL`

// pairIntraBankTransfer books one transfer pair as a draft bilag and links
// both rows to it, in one transaction. The rows are locked in id order with
// their imports FOR SHARE, and each row's bank account is read there, not
// taken from the candidate query, so a bank-account reassign either swaps
// the committed draft or is seen by it, never in between (BRY-674). The
// period is read on that transaction (existing and open only, BRY-578), and
// the draft and the guarded link of both rows commit together
// (bookTransferPairTx, transferLinkAutomatic). A row taken meanwhile is
// errTransferRowTaken, two rows a reassign put on one account
// errTransferOneAccount, and nothing is kept, so neither a lost race nor a
// cancelled context leaves an orphan draft behind.
func (s *Service) pairIntraBankTransfer(ctx context.Context, clubID, createdBy, periodOverride string, p intraBankPair) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	ids := []string{p.r1ID, p.r2ID}
	sort.Strings(ids)
	type lockedRow struct{ ID, Code string }
	// The eligibility is transferRowEligibleSQL, qualified for the join.
	locked, err := tx.Query(ctx,
		`SELECT bir.id::text, bi.bank_account_code
		   FROM bank_import_rows bir
		   JOIN bank_imports bi ON bi.id = bir.bank_import_id
		  WHERE bir.id = ANY($1::uuid[]) AND bir.club_id = $2
		    AND bir.journal_entry_id IS NULL AND bir.auto_declined_at IS NULL
		    AND bir.dismissed_at IS NULL AND bir.refund_paired_with IS NULL
		  ORDER BY bir.id FOR UPDATE OF bir FOR SHARE OF bi`,
		ids, clubID,
	)
	if err != nil {
		return fmt.Errorf("locking transfer rows: %w", err)
	}
	eligible, err := pgx.CollectRows(locked, pgx.RowToStructByPos[lockedRow])
	if err != nil {
		return fmt.Errorf("locking transfer rows: %w", err)
	}
	if len(eligible) != 2 {
		return errTransferRowTaken
	}
	codes := map[string]string{eligible[0].ID: eligible[0].Code, eligible[1].ID: eligible[1].Code}
	r1Code, r2Code := codes[p.r1ID], codes[p.r2ID]
	if r1Code == r2Code {
		return errTransferOneAccount
	}
	p.debitCode, p.creditCode = r2Code, r1Code
	if p.r1Incoming {
		p.debitCode, p.creditCode = r1Code, r2Code
	}

	periodID, err := openPeriodIn(ctx, tx, clubID, p.date, periodOverride)
	if err != nil {
		return err
	}
	if _, err := bookTransferPairTx(ctx, tx, clubID, createdBy, p, periodID, transferLinkAutomatic,
		fmt.Sprintf("Intra-bank transfer: %s", p.desc)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("committing transfer: %w", err)
	}
	return nil
}

// transferLink is how bookTransferPairTx links a transfer's two rows.
type transferLink int

const (
	// transferLinkAutomatic is transfer pairing by an upload, Synkroniser
	// and the automatic run: the entry stays a draft a person posts, both
	// rows are marked auto_matched, and the link is guarded by
	// transferRowEligibleSQL, so it never links a row a person declined.
	transferLinkAutomatic transferLink = iota
	// transferLinkPerson is Tildel's Par som overføring (PairBankTransfer,
	// BRY-672): a person's booking, so the entry is posted at once, both
	// rows get auto_matched = false and their decline is lifted
	// (linkAndPostBankRowsTx).
	transferLinkPerson
)

// bookTransferPairTx is the one transaction core both transfer paths book
// through. The caller has locked both rows in id order and resolved periodID
// on tx, each by its own rules. It creates the entry (debit the receiving
// bank account, credit the sending one, sourced to p.r1ID, dated p.date) and
// links both rows with a guarded update that must hit both: otherwise
// errTransferRowTaken (automatic) or errBankRowRaced (person), and the
// caller's rollback keeps nothing.
func bookTransferPairTx(ctx context.Context, tx pgx.Tx, clubID, actorID string, p intraBankPair, periodID string, link transferLink, description string) (string, error) {
	ids := []string{p.r1ID, p.r2ID}
	sort.Strings(ids)
	sourceID := p.r1ID
	sourceTable := "bank_import_rows"
	entry, err := createJournalEntryTx(ctx, tx, CreateJournalEntryInput{
		FiscalPeriodID: periodID,
		EntryDate:      p.date.Format("2006-01-02"),
		Description:    description,
		Source:         "bank_import",
		SourceID:       &sourceID,
		SourceTable:    &sourceTable,
		CreatedBy:      actorID,
		ClubID:         clubID,
		Lines: []CreateJournalLineInput{
			{AccountCode: p.debitCode, Debit: p.amount, Credit: 0},
			{AccountCode: p.creditCode, Debit: 0, Credit: p.amount},
		},
	})
	if err != nil {
		return "", fmt.Errorf("creating transfer entry: %w", err)
	}
	if link == transferLinkPerson {
		if err := linkAndPostBankRowsTx(ctx, tx, clubID, actorID, entry.ID, ids, nil, false); err != nil {
			return "", err
		}
		return entry.ID, nil
	}
	tag, err := tx.Exec(ctx,
		`UPDATE bank_import_rows SET journal_entry_id = $1, auto_matched = true
		  WHERE id = ANY($2::uuid[]) AND club_id = $3 AND `+transferRowEligibleSQL,
		entry.ID, ids, clubID,
	)
	if err != nil {
		return "", fmt.Errorf("linking transfer rows: %w", err)
	}
	if tag.RowsAffected() != 2 {
		return "", errTransferRowTaken
	}
	return entry.ID, nil
}

// addYears adds years to set.
func addYears(set map[int]bool, years []int) {
	for _, y := range years {
		set[y] = true
	}
}

// yearLabels is the sorted year labels ("2027") of set, for a result's
// ClosedPeriods or MissingPeriods; nil when set is empty.
func yearLabels(set map[int]bool) []string {
	var out []string
	for y := range set {
		out = append(out, fmt.Sprintf("%d", y))
	}
	sort.Strings(out)
	return out
}

// kidMatchDescription is the description every payment-match entry (bank
// import and bank sync, KID / invoice-number / counterpart cascade) carries.
// Bank sync's stranded-draft heal recognises these entries by this exact
// shape, so it must stay in step with kidMatchDescriptionSQL.
func kidMatchDescription(kid, desc string) string {
	if kid == "" {
		return fmt.Sprintf("Innbetaling: %s", desc)
	}
	return fmt.Sprintf("Innbetaling KID %s: %s", kid, desc)
}

// kidMatchDescriptionSQL is kidMatchDescription over a bank_import_rows
// alias b.
const kidMatchDescriptionSQL = `CASE WHEN b.kid_number <> ''
	THEN 'Innbetaling KID ' || b.kid_number || ': ' || b.description
	ELSE 'Innbetaling: ' || b.description END`

// discardDraft removes a draft journal entry an auto-match created but
// could not complete, so a failed match leaves no orphan behind. Posted
// entries are never touched.
func (s *Service) discardDraft(ctx context.Context, clubID, entryID string) {
	if _, err := s.db.Exec(ctx,
		`DELETE FROM journal_entries WHERE id = $1 AND club_id = $2 AND status = 'draft'`,
		entryID, clubID,
	); err != nil {
		s.log.Error().Err(err).Str("entry_id", entryID).Msg("failed to discard orphan draft")
	}
}

func parseNorwegianNumber(s string) float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, ",", ".")
	f, _ := strconv.ParseFloat(s, 64)
	return f
}

func findCol(idx map[string]int, name string) int {
	if name == "" {
		return -1
	}
	if i, ok := idx[name]; ok {
		return i
	}
	return -1
}

func findCols(idx map[string]int, names []string) []int {
	out := make([]int, 0, len(names))
	for _, n := range names {
		if i := findCol(idx, n); i >= 0 {
			out = append(out, i)
		}
	}
	return out
}

func safeGet(record []string, idx int) string {
	if idx < 0 || idx >= len(record) {
		return ""
	}
	return record[idx]
}

func joinNonEmpty(record []string, idxs []int, sep string) string {
	parts := make([]string, 0, len(idxs))
	for _, i := range idxs {
		v := collapseWhitespace(safeGet(record, i))
		if v != "" {
			parts = append(parts, v)
		}
	}
	return strings.Join(parts, sep)
}

// collapseWhitespace trims and replaces any run of whitespace
// (incl. newlines and tabs) with a single space. Bank CSV "Melding"
// fields sometimes embed multi-line tabular blocks (e.g. Norsk
// Tipping invoice details) that look like garbage in the row table.
func collapseWhitespace(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := false
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		b.WriteRune(r)
		prevSpace = false
	}
	return b.String()
}

func firstNonEmpty(record []string, idxs []int) string {
	for _, i := range idxs {
		if v := strings.TrimSpace(safeGet(record, i)); v != "" {
			return v
		}
	}
	return ""
}

func stripBOM(s string) string {
	return strings.TrimPrefix(s, "\ufeff")
}

// iso646NONameSubst maps each 7-bit substitution symbol some Norwegian banks
// use in the payer-name field (a legacy giro subsystem, while the rest of the
// CSV is UTF-8) to its Norwegian letter as {word-start, mid-word}. A person or
// company name never legitimately contains these ASCII symbols, so the mapping
// is unambiguous *in the name field only* \u2014 it must not be applied to free-text
// meldings (which can carry a real "@" in an email). Confirmed against real
// Sparebank Norge names.
var iso646NONameSubst = map[rune][2]rune{
	'@': {'\u00d8', '\u00f8'},
	'|': {'\u00d8', '\u00f8'},
	'}': {'\u00c5', '\u00e5'},
	'{': {'\u00c6', '\u00e6'},
}

// decodeISO646NOName restores Norwegian letters in a bank-provided payer name.
// The bank upper-cases the name and then title-cases it with the substitution
// symbols treated as word boundaries, so the letter right after a symbol is
// spuriously capitalised ("Lok\u00f8y"\u2192"Lok@Y", "\u00d8ygarden"\u2192"@Ygarden",
// "B\u00e5tlag"\u2192"B}Tlag"). This reverses both effects: the Norwegian letter is
// upper-case only at a word start, and the letter following a symbol is
// lower-cased back.
func decodeISO646NOName(s string) string {
	runes := []rune(s)
	out := make([]rune, 0, len(runes))
	lowerNext := false
	for i, r := range runes {
		if pair, ok := iso646NONameSubst[r]; ok {
			if i == 0 || runes[i-1] == ' ' {
				out = append(out, pair[0]) // word start \u2192 upper-case
			} else {
				out = append(out, pair[1]) // mid-word \u2192 lower-case
			}
			lowerNext = true
			continue
		}
		if lowerNext {
			r = unicode.ToLower(r)
			lowerNext = false
		}
		out = append(out, r)
	}
	return string(out)
}
