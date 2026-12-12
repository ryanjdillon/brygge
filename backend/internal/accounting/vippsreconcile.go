package accounting

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/brygge-klubb/brygge/internal/finance"
)

// Account codes used by the Vipps reconciliation draft bilag.
const (
	vippsFeeAccountCode = "7700" // Bankgebyrer
	// vippsClearingAccountCode is the legacy account name kept for
	// backwards-compat with any operator-written reports that still
	// reference 2900. New lines route to fallbackRevenueCode.
	vippsClearingAccountCode = "2900"
)

// VippsSettlementPattern extracts (settlement_number, msn) from a bank row description.
// Bank rows for Vipps payouts look like: "Utb. 2000591 Vippsnr 698382".
var VippsSettlementPattern = regexp.MustCompile(`(?i)Utb\.\s*(\d+)\s+Vippsnr\s+(\d+)`)

// vippsSettlementPatternSQL is VippsSettlementPattern for Postgres'
// regexp_match(description, pattern, 'i'), with the same two groups. It is a
// fixed constant: imported text is matched against it, never made part of
// it. Whitespace is spelled out as Go's \s ([ \t\n\f\r]) rather than \s,
// whose meaning in Postgres depends on the database's LC_CTYPE (a no-break
// space can count there and never does in Go). Two tests guard the two
// against drift: TestVippsSettlementPatternSQLMatchesGo and
// TestVippsSettlementPatternSQLMatchesPostgres.
const vippsSettlementPatternSQL = `Utb\.[ \t\n\f\r]*([0-9]+)[ \t\n\f\r]+Vippsnr[ \t\n\f\r]+([0-9]+)`

// VippsReconcileLine is one proposed line in the draft journal entry.
type VippsReconcileLine struct {
	VippsRowID       string  `json:"vipps_row_id,omitempty"`
	Kind             string  `json:"kind"` // bank_in | receivable | revenue | fee | clearing | fallback_revenue
	AccountCode      string  `json:"account_code"`
	Debit            float64 `json:"debit"`
	Credit           float64 `json:"credit"`
	Description      string  `json:"description"`
	CustomerName     string  `json:"customer_name,omitempty"`
	ResolvedMemberID string  `json:"resolved_member_id,omitempty"`
	// LinkedInvoiceID, when set, tells ReconcileVippsConfirm to also
	// insert a payments row and back-link invoices.payment_id after
	// posting the journal entry — so dashboard faktura widgets reflect
	// the Vipps-paid invoice. See DIL-367 sub 4.
	LinkedInvoiceID string `json:"linked_invoice_id,omitempty"`
	Resolved        bool   `json:"resolved"`
}

// VippsReconcilePreview is the response of the preview endpoint.
type VippsReconcilePreview struct {
	BankRowID        string               `json:"bank_row_id"`
	BankAmount       float64              `json:"bank_amount"`
	BankDate         string               `json:"bank_date"`
	SettlementNumber string               `json:"settlement_number"`
	MSN              string               `json:"msn"`
	PayoutAmount     float64              `json:"payout_amount"`
	TotalCharges     float64              `json:"total_charges"`
	TotalFees        float64              `json:"total_fees"`
	UnresolvedCount  int                  `json:"unresolved_count"`
	Balanced         bool                 `json:"balanced"`
	Reason           string               `json:"reason,omitempty"`
	// PeriodYear is the year of the resolved fiscal period (or the bank row's
	// year if the period would be auto-created).
	PeriodYear int `json:"period_year"`
	// PeriodClosed is true when the target fiscal period exists and is
	// closed or locked — confirming the bilag will fail. The UI uses this to
	// disable the confirm button.
	PeriodClosed bool                 `json:"period_closed"`
	Lines        []VippsReconcileLine `json:"lines"`
	// PeriodLocked is true when that period is locked, which cannot be
	// reopened in Brygge; the UI words the notice by it.
	PeriodLocked bool `json:"period_locked"`
	// PeriodMissing is true when no fiscal period covers the bank row's
	// date. Bank sync's legacy pass skips the row before locking any
	// faktura, since it never opens a year (BRY-578).
	PeriodMissing bool `json:"period_missing"`
}

// ReconcileVippsPreview reads a bank row, extracts the Utb./Vippsnr key from its
// description, finds the matching settlement, and proposes a balanced bilag.
func (s *Service) ReconcileVippsPreview(ctx context.Context, clubID, bankRowID string) (*VippsReconcilePreview, error) { //nolint:gocognit,cyclop // classifies every charge against the match cascade in one pass; split tracked in BRY-424
	var (
		bankDate    time.Time
		description string
		bankAmount  float64
		bankAccount string
		existing    *string
	)
	err := s.db.QueryRow(ctx,
		`SELECT bir.row_date, bir.description, bir.amount, bi.bank_account_code, bir.journal_entry_id
		 FROM bank_import_rows bir
		 JOIN bank_imports bi ON bi.id = bir.bank_import_id
		 WHERE bir.id = $1 AND bir.club_id = $2`,
		bankRowID, clubID,
	).Scan(&bankDate, &description, &bankAmount, &bankAccount, &existing)
	if err == pgx.ErrNoRows {
		return nil, fmt.Errorf("bank row not found")
	}
	if err != nil {
		return nil, fmt.Errorf("loading bank row: %w", err)
	}
	if existing != nil {
		return nil, fmt.Errorf("bank row already linked to journal entry %s", *existing)
	}

	matches := VippsSettlementPattern.FindStringSubmatch(description)
	if len(matches) != 3 {
		return nil, fmt.Errorf("bank row description does not look like a Vipps payout: %q", description)
	}
	settlement := matches[1]
	msn := matches[2]

	// Only the "Utbetaling planlagt" row in Vipps' CSV carries the
	// settlement_number. The belastning + fee rows for the same payout
	// are linked by sharing the payout's booking_date and MSN.
	rows, err := s.db.Query(ctx,
		`WITH payout AS (
		   SELECT booking_date
		   FROM vipps_import_rows
		   WHERE club_id = $1 AND msn = $3 AND row_type = 'payout' AND settlement_number = $2
		   LIMIT 1
		 )
		 SELECT vir.id, vir.row_type, vir.amount, vir.fee, vir.net_amount, vir.customer_name, vir.message,
		        COALESCE(vir.booking_date, vir.tx_at::date)
		 FROM vipps_import_rows vir, payout p
		 WHERE vir.club_id = $1 AND vir.msn = $3
		   AND (
		     (vir.row_type = 'payout' AND vir.settlement_number = $2)
		     OR (vir.row_type IN ('belastning', 'fee') AND vir.booking_date = p.booking_date)
		   )
		 ORDER BY CASE vir.row_type
		   WHEN 'belastning' THEN 1
		   WHEN 'fee' THEN 2
		   WHEN 'payout' THEN 3
		   ELSE 4
		 END, vir.tx_at NULLS LAST, vir.id`,
		clubID, settlement, msn,
	)
	if err != nil {
		return nil, fmt.Errorf("querying settlement rows: %w", err)
	}
	defer rows.Close()

	type vrow struct {
		ID                             string
		RowType, CustomerName, Message string
		Amount, Fee, NetAmount         float64
		Date                           *time.Time
	}
	var detail []vrow
	for rows.Next() {
		var v vrow
		if err := rows.Scan(&v.ID, &v.RowType, &v.Amount, &v.Fee, &v.NetAmount, &v.CustomerName, &v.Message, &v.Date); err != nil {
			return nil, fmt.Errorf("scanning row: %w", err)
		}
		detail = append(detail, v)
	}
	if len(detail) == 0 {
		return nil, fmt.Errorf("no Vipps settlement rows found for Utb. %s Vippsnr %s — import the Vipps export first", settlement, msn)
	}

	preview := &VippsReconcilePreview{
		BankRowID:        bankRowID,
		BankAmount:       bankAmount,
		BankDate:         bankDate.Format("2006-01-02"),
		SettlementNumber: settlement,
		MSN:              msn,
		PeriodYear:       bankDate.Year(),
		Lines:            []VippsReconcileLine{},
	}

	// Check the target period without auto-creating it (preview shouldn't
	// have side effects). If a closed or locked period covers the bank-row
	// date, flag it so the UI can disable confirm; if none does, flag that
	// so bank sync leaves the row for the year to be created.
	var periodStatus string
	perr := s.db.QueryRow(ctx,
		`SELECT status FROM fiscal_periods
		 WHERE club_id = $1 AND $2::date BETWEEN start_date AND end_date
		 ORDER BY start_date DESC
		 LIMIT 1`,
		clubID, bankDate.Format("2006-01-02"),
	).Scan(&periodStatus)
	switch {
	case errors.Is(perr, pgx.ErrNoRows):
		preview.PeriodMissing = true
	case perr != nil:
		return nil, fmt.Errorf("loading fiscal period: %w", perr)
	case periodStatus != "open":
		preview.PeriodClosed = true
		preview.PeriodLocked = periodStatus == "locked"
	}

	if bankAccount == "" {
		bankAccount = bankAccountCode
	}

	// DR bank
	preview.Lines = append(preview.Lines, VippsReconcileLine{
		Kind:        "bank_in",
		AccountCode: bankAccount,
		Debit:       bankAmount,
		Description: fmt.Sprintf("Vipps utbetaling %s (Vippsnr %s)", settlement, msn),
	})

	// A faktura is offered to the first charge that matches it; a second
	// charge of the same amount from the same payer falls through.
	linkedInvoices := map[string]bool{}
	for _, v := range detail {
		switch VippsRowType(v.RowType) {
		case VippsRowBelastning:
			preview.TotalCharges += v.Amount
			// Include the payer's free-form Vipps message when it
			// adds signal beyond the customer name — that's usually
			// where the harbor master / walk-up payer typed the
			// purpose ("Gjest A12 5.juli", "Sesong sommer", invoice
			// number). See DIL-367.
			desc := fmt.Sprintf("Vipps innbetaling: %s", v.CustomerName)
			if msg := strings.TrimSpace(v.Message); msg != "" {
				desc = fmt.Sprintf("Vipps innbetaling: %s — %s", v.CustomerName, msg)
			}
			line := VippsReconcileLine{
				VippsRowID:   v.ID,
				Credit:       v.Amount,
				Description:  desc,
				CustomerName: v.CustomerName,
			}

			// Classification cascade — order matters here.
			//
			// (1) Member + matching open invoice → CR 1500, mark
			//     LinkedInvoiceID so confirm back-links payment_id.
			//     This must beat the price-article matcher because
			//     a member paying their medlemskap by Vipps has both
			//     a member match AND a matching price-article; the
			//     invoice link is the more useful answer.
			// (2) amount → price-article (the workhorse: Vipps is
			//     mostly guest slips, motorhomes, slipping where the
			//     payer is non-member but the amount is a clean
			//     multiple of a published price).
			// (3) Member resolved but no matching invoice or
			//     price-article → CR 1500 so the treasurer can
			//     match it manually.
			// (4) Nothing matched → fallback 3900 so the balance
			//     sheet stays honest. See DIL-367.
			memberID, err := s.resolveCustomerToMember(ctx, clubID, v.CustomerName, v.Message)
			if err != nil {
				return nil, err
			}
			var invoiceID string
			if memberID != "" {
				chargeDate := bankDate
				if v.Date != nil {
					chargeDate = *v.Date
				}
				invoiceID = s.findOpenInvoiceForMember(ctx, clubID, memberID, v.Amount, chargeDate)
				if linkedInvoices[invoiceID] {
					invoiceID = ""
				}
			}
			if invoiceID != "" {
				linkedInvoices[invoiceID] = true
			}
			switch {
			case invoiceID != "":
				line.Kind = "receivable"
				line.AccountCode = receivablesAccountCode
				line.ResolvedMemberID = memberID
				line.LinkedInvoiceID = invoiceID
				line.Resolved = true
			default:
				if account := s.matchVippsMessageRule(ctx, clubID, v.Message); account != "" {
					line.Kind = "revenue"
					line.AccountCode = account
					line.Resolved = true
				} else if account, name, err := s.matchVippsAmountToPriceArticle(ctx, clubID, v.Amount); err != nil {
					return nil, err
				} else if account != "" {
					line.Kind = "revenue"
					line.AccountCode = account
					line.Resolved = true
					if name != "" {
						line.Description = fmt.Sprintf("%s (%s)", desc, name)
					}
				} else if memberID != "" {
					// Known member, no matching invoice/article —
					// park in receivables so the treasurer can
					// reconcile to whatever they owe.
					line.Kind = "receivable"
					line.AccountCode = receivablesAccountCode
					line.ResolvedMemberID = memberID
					line.Resolved = true
				} else {
					line.Kind = "fallback_revenue"
					line.AccountCode = fallbackRevenueCode
					preview.UnresolvedCount++
				}
			}
			preview.Lines = append(preview.Lines, line)
		case VippsRowFee:
			// Fee rows carry negative amount; DR the fee expense for the absolute value.
			fee := v.Amount
			if fee < 0 {
				fee = -fee
			}
			preview.TotalFees += fee
			preview.Lines = append(preview.Lines, VippsReconcileLine{
				VippsRowID:  v.ID,
				Kind:        "fee",
				AccountCode: vippsFeeAccountCode,
				Debit:       fee,
				Description: "Vipps gebyr",
			})
		case VippsRowPayout:
			preview.PayoutAmount += -v.Amount
		default:
			// Unknown row type — surface but don't include in bilag.
		}
	}

	var dr, cr float64
	for _, l := range preview.Lines {
		dr += l.Debit
		cr += l.Credit
	}
	preview.Balanced = floatNear(dr, cr, 0.005)
	if !preview.Balanced {
		preview.Reason = fmt.Sprintf("debit %.2f != credit %.2f", dr, cr)
	}
	if preview.PayoutAmount != 0 && !floatNear(preview.PayoutAmount, bankAmount, 0.005) {
		preview.Reason = fmt.Sprintf("vipps payout %.2f != bank deposit %.2f", preview.PayoutAmount, bankAmount)
		preview.Balanced = false
	}

	return preview, nil
}

// vippsInvoiceToleranceCents is how far a charge may differ from the faktura
// it pays (1 kr), as in findOpenInvoiceForMember and AssignVippsChargeToInvoice.
const vippsInvoiceToleranceCents = 100

// ErrSettlementInvoiceOverpaid means a settlement confirm links one faktura
// from more than one line, or credits it with more than its total. Nothing is
// booked; the handlers answer 409 settlement_invoice_overpaid. Shown as is, so
// a full Norwegian sentence.
var ErrSettlementInvoiceOverpaid = errors.New( //nolint:staticcheck // ST1005: a user-facing sentence, see above
	"Oppgjøret knytter samme faktura til flere linjer, eller krediterer fakturaen med mer enn dens beløp. Rediger linjene og prøv igjen.")

// ErrVippsRowAlreadyBooked means a settlement confirm found one of its Vipps
// rows already booked (per charge, or by another settlement) or gone. Nothing
// is booked; the handlers answer 409 vipps_row_booked. Shown as is, so a full
// Norwegian sentence.
var ErrVippsRowAlreadyBooked = errors.New( //nolint:staticcheck // ST1005: a user-facing sentence, see above
	"En Vipps-rad i oppgjøret er allerede bokført, så oppgjøret kan ikke bokføres. Last oppgjøret på nytt.")

// ErrVippsPreviewStale means the import's bank account changed (a reassign)
// after the preview the confirm carries: its bank_in line names another
// account than the one read under the import lock. Nothing is booked; the
// handlers answer 409 vipps_preview_stale, and bank sync leaves the deposit
// for its next run. Shown as is, so a full Norwegian sentence.
var ErrVippsPreviewStale = errors.New( //nolint:staticcheck // ST1005: a user-facing sentence, see above
	"Bankkontoen til importen er endret etter forhåndsvisningen. Last forhåndsvisningen på nytt og prøv igjen.")

// ErrVippsConfirmBankLine means a confirm's lines do not carry the deposit as
// exactly one bank_in debit, or post another line to a bank account. Nothing
// is booked; the handler answers 400 vipps_confirm_bank_line. Shown as is, so
// a full Norwegian sentence.
var ErrVippsConfirmBankLine = errors.New( //nolint:staticcheck // ST1005: a user-facing sentence, see above
	"Oppgjøret må ha nøyaktig én banklinje (debet), og ingen andre linjer kan føres på en bankkonto. Last forhåndsvisningen på nytt.")

// checkVippsConfirmBankLine refuses lines that do not book the deposit as
// exactly one bank_in debit, or that post any other line to a bank account
// (isBank), and returns the bank_in line's account.
func checkVippsConfirmBankLine(lines []VippsReconcileLine, isBank func(code string) bool) (string, error) {
	var code string
	n := 0
	for _, l := range lines {
		if l.Kind == "bank_in" {
			n++
			code = l.AccountCode
			if l.Debit <= 0 || l.Credit != 0 {
				return "", ErrVippsConfirmBankLine
			}
			continue
		}
		if isBank(l.AccountCode) {
			return "", ErrVippsConfirmBankLine
		}
	}
	if n != 1 {
		return "", ErrVippsConfirmBankLine
	}
	return code, nil
}

// ReconcileVippsConfirm books a (possibly edited) preview as a posted journal
// entry (BRY-339). The caller is responsible for passing the final line set.
// If periodOverride is empty, the period is auto-resolved from the bank row's
// date (and auto-created as calendar-year if missing): it is a person's
// confirm, so it may open the year, and it books a deposit or charge a
// person's undo declined (lifting the decline). Bank sync's automatic pass
// calls reconcileVippsConfirm with automaticBooking instead.
//
// The preview may be stale or edited, so every faktura a line settles is
// locked and re-checked inside the booking transaction, as a manual assign
// does (lockManual): a faktura voided, credited, paid or booked since the
// preview is refused with nothing booked.
func (s *Service) ReconcileVippsConfirm(ctx context.Context, clubID, bankRowID, periodOverride, createdBy string, lines []VippsReconcileLine) (string, error) {
	return s.reconcileVippsConfirm(ctx, clubID, bankRowID, periodOverride, createdBy, lines, true, personBooking)
}

// reconcileVippsConfirm is ReconcileVippsConfirm with posting optional.
// ResyncVippsBilags re-creates existing draft bilags and keeps them drafts:
// posting a pre-existing backlog is a supervised step (BRY-341), not a side
// effect of reclassifying it.
//
// mode.policy says whether the booking may open the bank row's fiscal year:
// periodMayCreate for a person's confirm and the supervised resync,
// periodExistingOnly for bank sync, which then gets *noFiscalYearError for a
// year that does not exist and *periodNotOpenError for one closed or locked,
// with nothing booked (BRY-578). mode.auto (bank sync, automaticBooking)
// refuses a deposit or charge a person declined: the guarded links add
// auto_declined_at IS NULL, and a link lost to a decline is errAutoDeclined.
// Every link lifts the decline in the same statement (the transaction rolls
// it back with the entry).
func (s *Service) reconcileVippsConfirm(ctx context.Context, clubID, bankRowID, periodOverride, createdBy string, lines []VippsReconcileLine, post bool, mode bookingMode) (string, error) { //nolint:gocognit,cyclop // re-checks and posts each previewed match in one transaction; split tracked in BRY-424
	if len(lines) == 0 {
		return "", fmt.Errorf("at least one line is required")
	}

	// Lines are client-editable. A faktura is settled by the one charge that
	// links it, and its linked credit may not exceed it (the preview's own
	// amount tolerance), or 1500 would be credited twice.
	linkedCents := map[string]int64{}
	for _, l := range lines {
		if l.LinkedInvoiceID == "" {
			continue
		}
		if l.VippsRowID == "" {
			return "", fmt.Errorf("a line linked to faktura %s names no Vipps charge", l.LinkedInvoiceID)
		}
		if _, dup := linkedCents[l.LinkedInvoiceID]; dup {
			return "", ErrSettlementInvoiceOverpaid
		}
		linkedCents[l.LinkedInvoiceID] = toCents(l.Credit)
	}

	var dr, cr float64
	entryLines := make([]CreateJournalLineInput, 0, len(lines))
	for _, l := range lines {
		dr += l.Debit
		cr += l.Credit
		entryLines = append(entryLines, CreateJournalLineInput{
			AccountCode: l.AccountCode,
			Debit:       l.Debit,
			Credit:      l.Credit,
			Description: l.Description,
		})
	}
	if !floatNear(dr, cr, 0.005) {
		return "", fmt.Errorf("lines do not balance: debit %.2f != credit %.2f", dr, cr)
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// A bank account is the cash range or any account the club books bank
	// movements to (its imports' and configured bank accounts), read on tx.
	banks, err := bankAccountCodesIn(ctx, tx, clubID)
	if err != nil {
		return "", err
	}
	previewBank, err := checkVippsConfirmBankLine(lines, func(code string) bool { return inCashRange(code) || banks[code] })
	if err != nil {
		return "", err
	}

	var (
		bankDate    time.Time
		description string
		existing    *string
		declined    bool
	)
	if err := tx.QueryRow(ctx,
		`SELECT row_date, description, journal_entry_id, auto_declined_at IS NOT NULL
		 FROM bank_import_rows WHERE id = $1 AND club_id = $2`,
		bankRowID, clubID,
	).Scan(&bankDate, &description, &existing, &declined); err != nil {
		return "", fmt.Errorf("loading bank row: %w", err)
	}
	if existing != nil {
		return "", fmt.Errorf("bank row already linked to journal entry")
	}
	if mode.auto && declined {
		return "", errAutoDeclined
	}

	// Fakturas before the period and the entry. An imported faktura is
	// checked against its charge's date (BRY-386), else the bank row's.
	var settled []settledInvoice
	for _, l := range lines {
		if l.LinkedInvoiceID == "" {
			continue
		}
		date := bankDate
		if l.VippsRowID != "" {
			var chargeDate *time.Time
			if err := tx.QueryRow(ctx,
				`SELECT COALESCE(booking_date, tx_at::date) FROM vipps_import_rows
				  WHERE id::text = $1 AND club_id = $2`,
				l.VippsRowID, clubID,
			).Scan(&chargeDate); err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return "", fmt.Errorf("loading charge date: %w", err)
			}
			if chargeDate != nil {
				date = *chargeDate
			}
		}
		settled = append(settled, settledInvoice{id: l.LinkedInvoiceID, bookingDate: date})
	}
	totals, err := lockInvoicesForManualAssign(ctx, tx, clubID, settled)
	if err != nil {
		return "", err
	}
	for id, cents := range linkedCents {
		if cents > totals[id]+vippsInvoiceToleranceCents {
			return "", ErrSettlementInvoiceOverpaid
		}
	}
	// Then the bank row, before the period and the bilag number (the booking
	// lock order), re-checked under the lock, with its import FOR SHARE: the
	// bank_in line must name the account read there, so a bank-account
	// reassign (which locks the import FOR NO KEY UPDATE) either swaps this committed
	// entry or commits first and refuses a preview made before it
	// (ErrVippsPreviewStale, BRY-674).
	var (
		lockedBooked, lockedDeclined bool
		lockedCode                   string
	)
	if err := tx.QueryRow(ctx,
		`SELECT bir.journal_entry_id IS NOT NULL, bir.auto_declined_at IS NOT NULL, bi.bank_account_code
		   FROM bank_import_rows bir
		   JOIN bank_imports bi ON bi.id = bir.bank_import_id
		  WHERE bir.id = $1 AND bir.club_id = $2
		    FOR UPDATE OF bir FOR SHARE OF bi`,
		bankRowID, clubID,
	).Scan(&lockedBooked, &lockedDeclined, &lockedCode); err != nil {
		return "", fmt.Errorf("locking bank row: %w", err)
	}
	if lockedCode == "" {
		lockedCode = bankAccountCode
	}
	if previewBank != lockedCode {
		return "", ErrVippsPreviewStale
	}
	if lockedBooked {
		return "", fmt.Errorf("bank row already linked to journal entry")
	}
	if mode.auto && lockedDeclined {
		return "", errAutoDeclined
	}

	// On tx, which holds the faktura locks (BRY-433).
	var periodID string
	if mode.policy == periodMayCreate {
		var periodStatus string
		periodID, periodStatus, err = resolvePeriodIn(ctx, tx, clubID, bankDate, periodOverride)
		if err != nil {
			return "", fmt.Errorf("resolving fiscal period: %w", err)
		}
		if periodStatus != "open" {
			return "", periodNotOpenConfirmError(bankDate.Year(), periodStatus)
		}
	} else if periodID, err = openPeriodIn(ctx, tx, clubID, bankDate, periodOverride); err != nil {
		return "", err
	}

	sourceID := bankRowID
	sourceTable := "bank_import_rows"
	entry, err := createJournalEntryTx(ctx, tx, CreateJournalEntryInput{
		FiscalPeriodID: periodID,
		EntryDate:      bankDate.Format("2006-01-02"),
		Description:    fmt.Sprintf("Vipps reconciliation: %s", description),
		Source:         "vipps",
		SourceID:       &sourceID,
		SourceTable:    &sourceTable,
		CreatedBy:      createdBy,
		ClubID:         clubID,
		Lines:          entryLines,
	})
	if err != nil {
		return "", fmt.Errorf("creating journal entry: %w", err)
	}

	guard := ""
	if mode.auto {
		guard = ` AND auto_declined_at IS NULL`
	}
	tag, err := tx.Exec(ctx,
		`UPDATE bank_import_rows SET journal_entry_id = $1, auto_matched = true, auto_declined_at = NULL
		  WHERE id = $2 AND club_id = $3 AND journal_entry_id IS NULL`+guard,
		entry.ID, bankRowID, clubID,
	)
	if err != nil {
		return "", fmt.Errorf("linking bank row: %w", err)
	}
	if tag.RowsAffected() == 0 {
		if mode.auto {
			if d, derr := bankRowDeclinedIn(ctx, tx, clubID, []string{bankRowID}); derr != nil {
				return "", derr
			} else if d {
				return "", errAutoDeclined
			}
		}
		return "", fmt.Errorf("bank row is already booked")
	}

	// Each charge records the faktura it settles in this commit, so a
	// booking that waited for the faktura lock sees it.
	for _, l := range lines {
		if l.VippsRowID == "" {
			continue
		}
		var invoiceID *string
		if l.LinkedInvoiceID != "" {
			invoiceID = &l.LinkedInvoiceID
		}
		tag, err := tx.Exec(ctx,
			`UPDATE vipps_import_rows SET journal_entry_id = $1, invoice_id = $4::uuid, auto_declined_at = NULL
			  WHERE id = $2 AND club_id = $3 AND journal_entry_id IS NULL`+guard,
			entry.ID, l.VippsRowID, clubID, invoiceID,
		)
		if err != nil {
			return "", fmt.Errorf("linking vipps row: %w", err)
		}
		if tag.RowsAffected() != 1 {
			if mode.auto {
				var d bool
				if derr := tx.QueryRow(ctx,
					`SELECT EXISTS (SELECT 1 FROM vipps_import_rows
					                 WHERE id::text = $1 AND club_id = $2 AND journal_entry_id IS NULL AND auto_declined_at IS NOT NULL)`,
					l.VippsRowID, clubID,
				).Scan(&d); derr != nil {
					return "", fmt.Errorf("reading the charge's decline: %w", derr)
				} else if d {
					return "", errAutoDeclined
				}
			}
			return "", ErrVippsRowAlreadyBooked
		}
	}

	if post {
		if err := postJournalEntryTx(ctx, tx, clubID, entry.ID, createdBy); err != nil {
			return "", fmt.Errorf("posting journal entry: %w", err)
		}
	}
	// The back-links below update the fakturas, so they run once the commit
	// has released the locks.
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("commit vipps reconcile: %w", err)
	}

	// Back-link any invoice that this reconciliation paid off so the
	// dashboard's faktura-status widgets reflect the payment. Best-
	// effort: the GL is already correct if this fails. See DIL-367.
	for _, l := range lines {
		if l.LinkedInvoiceID == "" {
			continue
		}
		if err := s.linkInvoicePayment(ctx, clubID, l.LinkedInvoiceID, bankDate); err != nil {
			s.log.Warn().Err(err).
				Str("invoice_id", l.LinkedInvoiceID).
				Str("journal_entry_id", entry.ID).
				Msg("vipps reconciliation: invoice payment back-link failed")
		}
	}

	return entry.ID, nil
}

// periodNotOpenConfirmError is a person's booking refused for a period that
// is not open: the settlement confirm, a manual Vipps charge (Lag bilag, Søk
// faktura, rebook, cutover) and a refund pair. A closed period can be
// reopened; a locked one cannot be reopened in Brygge, so its message does
// not suggest it. The error is a *manualPeriodNotOpenError, so a caller can
// tell it apart with errors.As. It deliberately does not wrap ErrPeriodClosed:
// the person paths answer it with 400 and its text, not the 409 period_closed.
func periodNotOpenConfirmError(year int, status string) error {
	return &manualPeriodNotOpenError{year: year, status: status}
}

// manualPeriodNotOpenError is periodNotOpenConfirmError's refusal.
type manualPeriodNotOpenError struct {
	year   int
	status string
}

func (e *manualPeriodNotOpenError) Error() string {
	if e.status == "locked" {
		return fmt.Sprintf("fiscal period %d is locked and cannot be reopened in Brygge — pick a different period", e.year)
	}
	return fmt.Sprintf("fiscal period %d is %s — reopen it or pick a different period", e.year, e.status)
}

// matchVippsAmountToPriceArticle returns the GL revenue account and a
// human-readable price-item name when exactly ONE active price_items
// row produces the supplied amount, and produces it as a single unit
// (an exact once / year / season price, or one night/day/hour). Its
// callers book without a human, so an amount that fits only as a whole
// number of per-time units ("3 nights × 250") is no match: it is as
// likely a one-off price no item lists. Multiples stay suggestions
// (priceItemAccountSuggestions).
//
// If zero or more than one price_item produces the amount, or the one
// that does needs a multiple, returns "" so the caller falls through to
// the next pass in the cascade. See DIL-367.
func (s *Service) matchVippsAmountToPriceArticle(ctx context.Context, clubID string, amount float64) (accountCode, name string, err error) {
	matches, err := s.priceArticleCandidates(ctx, clubID, amount)
	if err != nil {
		return "", "", err
	}
	if len(matches) != 1 || matches[0].multiplier != 1 {
		return "", "", nil
	}
	m := matches[0]
	return RevenueAccountOrFallback(m.category), m.label(), nil
}

// priceArticleCandidate is one active price item that produces an amount,
// either exactly or as a whole number of per-time units.
type priceArticleCandidate struct {
	name, category, audience string
	multiplier               int
	// perUnit is true for prices charged per night/day/hour, which match
	// any whole multiple of the unit price.
	perUnit bool
}

func (c priceArticleCandidate) label() string {
	if c.multiplier > 1 {
		return fmt.Sprintf("%dx %s", c.multiplier, c.name)
	}
	return c.name
}

// priceArticleCandidates returns every active price item that produces the
// amount: an exact match (once / year / season units) or an integer multiple
// of a per-time unit (night, day, hour; 2–60×, so a guest slip at 250/night
// fits 750 as three nights).
func (s *Service) priceArticleCandidates(ctx context.Context, clubID string, amount float64) ([]priceArticleCandidate, error) {
	if amount <= 0 {
		return nil, nil
	}
	rows, err := s.db.Query(ctx,
		`SELECT name, category, COALESCE(audience, 'all'), amount, unit
		   FROM price_items
		  WHERE club_id = $1 AND is_active = TRUE AND amount > 0
		  ORDER BY sort_order, name`,
		clubID,
	)
	if err != nil {
		return nil, fmt.Errorf("querying price items: %w", err)
	}
	defer rows.Close()

	// A partial list could turn a tie between categories into a single
	// category, so any error ends the lookup instead of being skipped.
	var matches []priceArticleCandidate
	for rows.Next() {
		var n, cat, aud, unit string
		var unitAmount float64
		if err := rows.Scan(&n, &cat, &aud, &unitAmount, &unit); err != nil {
			return nil, fmt.Errorf("scanning price item: %w", err)
		}
		perUnit := unit == "night" || unit == "day" || unit == "hour"
		if floatNear(unitAmount, amount, 0.005) {
			matches = append(matches, priceArticleCandidate{name: n, category: cat, audience: aud, multiplier: 1, perUnit: perUnit})
			continue
		}
		if perUnit {
			mult := int(amount/unitAmount + 0.0001)
			if mult < 2 || mult > 60 {
				continue
			}
			if floatNear(float64(mult)*unitAmount, amount, 0.005) {
				matches = append(matches, priceArticleCandidate{name: n, category: cat, audience: aud, multiplier: mult, perUnit: true})
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading price items: %w", err)
	}
	return matches, nil
}

// resolveCustomerToMember tries to map a Vipps customer to a member.
// Resolution cascade:
//
//  0. KID in the free-form message → invoice.user_id. It beats a taught
//     alias: the KID names the faktura being paid, the alias only who
//     usually pays. An alias naming a different member is a conflict
//     (memberPassConflict) and resolves to no one (BRY-383).
//  1. Exact match in vipps_customer_aliases (treasurer-taught)
//  2. Normalized exact match on users.full_name
//  3. Normalized exact match on first_name + ' ' + last_name
//     (2 and 3 only when exactly one member carries that name; a name two
//     members share falls through to the weak passes)
//  4. Last-name-only when exactly one member in the club has that
//     normalized last name (catches "Per Hansen" when the Vipps CSV
//     dropped the first name and only "Per Hansen" exists)
//  5. Levenshtein-1 on full name / first+last
//  6. Email local-part
//
// Normalization handles æøå / accents / hyphens / case so common
// Norwegian spelling variants don't block the match. See DIL-367.
func (s *Service) resolveCustomerToMember(ctx context.Context, clubID, customerName, message string) (string, error) {
	id, _, err := s.resolveCustomerToMemberPass(ctx, clubID, customerName, message)
	return id, err
}

// Resolution passes, strongest first. Passes up to memberPassFirstLast are
// exact (a taught alias, a KID, or the whole normalized name of exactly one
// member) and safe to act on without a human; the later ones are heuristics
// the auto-assign rules never act on.
const (
	memberPassAlias = iota
	memberPassKID
	memberPassFullName
	memberPassFirstLast
	memberPassLastName
	memberPassFuzzy
	memberPassEmail
	memberPassNone
	// memberPassConflict: the message's KID and the payer's taught alias
	// name different members. Nobody is resolved, and auto-assign leaves
	// the charge for a human rather than classifying it by amount.
	memberPassConflict
)

// resolveCustomerToMemberPass is resolveCustomerToMember that also reports
// which pass matched (memberPassNone when none did, memberPassConflict when
// the KID and the alias disagree).
func (s *Service) resolveCustomerToMemberPass(ctx context.Context, clubID, customerName, message string) (string, int, error) {
	aliasUserID, err := aliasMember(ctx, s.db, clubID, customerName)
	if err != nil {
		return "", memberPassNone, err
	}
	if kid := extractKID(message); kid != "" {
		var memberID string
		err := s.db.QueryRow(ctx,
			`SELECT i.user_id FROM invoices i
			 WHERE i.club_id = $1 AND i.kid_number = $2 AND i.user_id IS NOT NULL
			 ORDER BY i.issue_date DESC LIMIT 1`,
			clubID, kid,
		).Scan(&memberID)
		// No faktura carries the KID: fall through to the alias and names.
		// Any other error must not read as "no KID": the KID outranks an
		// alias, so a swallowed failure could pick the wrong member.
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return "", memberPassNone, fmt.Errorf("looking up the KID: %w", err)
		}
		if err == nil && memberID != "" {
			if aliasUserID != "" && aliasUserID != memberID {
				return "", memberPassConflict, nil
			}
			return memberID, memberPassKID, nil
		}
	}
	// A taught alias skips all fuzzy work.
	if aliasUserID != "" {
		return aliasUserID, memberPassAlias, nil
	}

	if normalizeName(customerName) == "" {
		return "", memberPassNone, nil
	}

	// Load all members (small set per club) and match in Go so we can
	// run the cascade without three round-trips and without depending
	// on a Postgres fuzzy-string extension.
	cands, err := loadMemberCands(ctx, s.db, clubID)
	if err != nil {
		return "", memberPassNone, err
	}
	id, pass := matchMemberName(cands, customerName)
	return id, pass, nil
}

// levenshteinWithin1 reports whether a and b are within Levenshtein
// distance 1 (equal, or one insertion/deletion/substitution apart).
// normalizeName has already folded both to ASCII, so byte comparison is
// safe. Cheap early-outs keep it O(len) for the common near-equal case.
func levenshteinWithin1(a, b string) bool {
	la, lb := len(a), len(b)
	if la == lb {
		diff := 0
		for i := 0; i < la; i++ {
			if a[i] != b[i] {
				if diff == 1 {
					return false
				}
				diff++
			}
		}
		return true
	}
	if la > lb {
		a, b = b, a
		la, lb = lb, la
	}
	if lb-la != 1 {
		return false
	}
	// b is one char longer: allow a single skip in b.
	i, j, skipped := 0, 0, false
	for i < la && j < lb {
		if a[i] == b[j] {
			i++
			j++
			continue
		}
		if skipped {
			return false
		}
		skipped = true
		j++
	}
	return true
}

// normalizeName lowercases, replaces Norwegian/Swedish/Danish accented
// characters with their ASCII equivalents, swaps hyphens for spaces,
// and collapses whitespace. Used by the Vipps customer-to-member
// matcher so spelling variants don't block the link. See DIL-367.
func normalizeName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	r := strings.NewReplacer(
		"æ", "ae", "ø", "o", "å", "a",
		"ä", "a", "ö", "o", "ü", "u",
		"é", "e", "è", "e", "ê", "e",
		"á", "a", "à", "a", "â", "a",
		"í", "i", "ì", "i",
		"ó", "o", "ò", "o", "ô", "o",
		"ú", "u", "ù", "u",
		"ñ", "n", "ç", "c",
		"-", " ", "_", " ",
		".", "", ",", "",
	)
	s = r.Replace(s)
	return strings.Join(strings.Fields(s), " ")
}

// findOpenInvoiceForMember returns the single open invoice for the
// supplied member whose total matches the Vipps payment amount within
// ±1.00 NOK and was issued in the last 90 days. Returns "" when zero
// or multiple matches — ambiguity is left for the next pass in the
// cascade or the review queue. An imported faktura whose receivable isn't
// in the GL by chargeDate is never offered (BRY-386).
func (s *Service) findOpenInvoiceForMember(ctx context.Context, clubID, memberID string, amount float64, chargeDate time.Time) string {
	rows, err := s.db.Query(ctx,
		`SELECT i.id FROM invoices i
		  WHERE i.club_id = $1
		    AND i.user_id = $2
		    AND `+finance.OwedByMemberSQL("i")+`
		    AND `+finance.ImportedReceivableOpenSQL("i", "$4::date")+`
		    AND NOT `+invoiceBookedRowSQL("i")+`
		    AND ABS(`+finance.AmountDueSQL("i")+` - $3) < 1.00
		    AND i.issue_date > CURRENT_DATE - INTERVAL '90 days'
		  ORDER BY i.issue_date DESC
		  LIMIT 2`,
		clubID, memberID, amount, chargeDate,
	)
	if err != nil {
		return ""
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	if len(ids) != 1 {
		return ""
	}
	return ids[0]
}

var kidPattern = regexp.MustCompile(`\b(\d{6,25})\b`)

func extractKID(s string) string {
	m := kidPattern.FindStringSubmatch(s)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

func floatNear(a, b, tol float64) bool {
	diff := a - b
	if diff < 0 {
		diff = -diff
	}
	return diff <= tol
}
