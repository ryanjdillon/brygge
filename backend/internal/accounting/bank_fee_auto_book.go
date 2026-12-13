package accounting

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/brygge-klubb/brygge/internal/audit"
)

// Automatic booking of bank fees (BRY-764). The bank takes a small fee each
// month ("Transgebyr Nettbank Bedrift" in a SpareBank 1 export). The
// automatic booking run books such a row to 7700 Bankgebyrer, debit 7700 and
// credit the bank account. The bank statement row is the documentation, so
// no separate faktura is needed (owner decision 2026-12-13, docs/adr/
// accounting.md).
//
// The rule is narrow on purpose. A row is booked only when all of these hold:
//
//   - it is outgoing, unbooked, undismissed, not refund-paired, not a
//     provider payout and not provisional (partnerEligibleSQL);
//   - it has no counterpart account (to_account empty): the money stays with
//     the bank;
//   - its description matches the club's pattern (clubs.bank_fee_pattern);
//   - its amount is at most the club's cap (clubs.bank_fee_max_amount);
//   - no person undid its booking (auto_declined_at, ACC-13(b));
//   - its date is in an existing open fiscal period, not a reference year;
//   - it has no strong partner row (a reversal of the fee, for example).
//
// It is opt-in per club (clubs.bank_fee_auto_book, off by default) and runs
// only inside RunAutomaticBooking, after bank auto-assign. Each booking is
// audited as bank_row.auto_assigned with rule bank_fee and is undone with
// UnassignBankRow, after which the pass leaves the row for a person.

const (
	// BankFeeAccount is the account a bank fee is booked to.
	BankFeeAccount = "7700"
	// BankFeeMaxCapKr is the highest cap a club may set, in kr. The CHECK
	// clubs_bank_fee_max_amount_range holds the same limit.
	BankFeeMaxCapKr = 1000
	// BankFeeMaxPatternLen caps the pattern's length; the CHECK
	// clubs_bank_fee_pattern_len holds the same limit.
	BankFeeMaxPatternLen = 200

	autoAssignRuleBankFee = "bank_fee"
	// reasonOverCap: the row matches the pattern but costs more than the cap.
	reasonOverCap = "over_cap"
)

const bankFeeFailedText = "Automatisk bokføring av bankgebyr feilet – prøv igjen, eller se loggen"

// ValidateBankFeePattern reports whether p can be a club's bank fee pattern:
// 1-BankFeeMaxPatternLen characters (the caller trims it first), and a valid
// Go regular expression.
func ValidateBankFeePattern(p string) error {
	if p == "" || utf8.RuneCountInString(p) > BankFeeMaxPatternLen {
		return fmt.Errorf("the pattern must be 1-%d characters", BankFeeMaxPatternLen)
	}
	if _, err := regexp.Compile(p); err != nil {
		return errors.New("the pattern is not a valid regular expression")
	}
	return nil
}

// bankFeeConfig is a club's bank fee settings.
type bankFeeConfig struct {
	enabled  bool
	pattern  string
	capCents int64
}

func (s *Service) bankFeeConfig(ctx context.Context, clubID string) (bankFeeConfig, error) {
	var c bankFeeConfig
	err := s.db.QueryRow(ctx,
		`SELECT bank_fee_auto_book, bank_fee_pattern, round(bank_fee_max_amount * 100)::bigint
		   FROM clubs WHERE id = $1`, clubID,
	).Scan(&c.enabled, &c.pattern, &c.capCents)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, fmt.Errorf("club not found")
	}
	if err != nil {
		return c, fmt.Errorf("loading bank fee settings: %w", err)
	}
	return c, nil
}

// bankFeeRow is a candidate row as the rule sees it.
type bankFeeRow struct {
	id, desc, importID, periodStatus string
	date                             time.Time
	cents                            int64
	declined                         bool
}

// BookBankFees books the club's bank fee rows to BankFeeAccount as actorID
// and reports what it booked and why the rest stays in Tildel. It never
// fails its caller: a failure is logged and set as the result's Error. A
// context that ended stops it with what it booked and no Error (the caller
// reports its own abort). It returns nil when the club has the rule off.
func (s *Service) BookBankFees(ctx context.Context, clubID, actorID, trigger string) *AutoAssignResult {
	cfg, err := s.bankFeeConfig(ctx, clubID)
	if err != nil {
		s.log.Error().Err(err).Str("club_id", clubID).Msg("bank fees: loading the settings failed")
		return &AutoAssignResult{Source: AutoAssignSourceBank, Assigned: []AutoAssignItem{}, SkippedDetails: []SkippedItem{}, Error: bankFeeFailedText}
	}
	if !cfg.enabled {
		return nil
	}
	res, err := s.bookBankFees(ctx, clubID, actorID, trigger, cfg)
	if err != nil {
		if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
			s.log.Warn().Err(err).Str("club_id", clubID).Msg("bank fees stopped: the run ended")
			return res
		}
		s.log.Error().Err(err).Str("club_id", clubID).Msg("bank fees failed")
		res.Error = bankFeeFailedText
	}
	return res
}

func (s *Service) bookBankFees(ctx context.Context, clubID, actorID, trigger string, cfg bankFeeConfig) (*AutoAssignResult, error) {
	res := &AutoAssignResult{Source: AutoAssignSourceBank, Enabled: true, Assigned: []AutoAssignItem{}, SkippedDetails: []SkippedItem{}, ByReason: map[string]int{}}
	re, err := regexp.Compile(cfg.pattern)
	if err != nil {
		return res, fmt.Errorf("compiling the bank fee pattern: %w", err)
	}
	rows, err := s.loadBankFeeRows(ctx, clubID, re)
	if err != nil {
		return res, err
	}
	res.NeedsReview = len(rows)
	if len(rows) == 0 {
		return res, nil
	}
	if actorID == "" {
		return res, errors.New("no actor to book bank fees as")
	}
	// Checked once, so a club without an active 7700 gets one error per run
	// instead of a failed booking per row.
	var accountOK bool
	if err := s.db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM accounts WHERE club_id = $1 AND code = $2 AND is_active)`,
		clubID, BankFeeAccount,
	).Scan(&accountOK); err != nil {
		return res, fmt.Errorf("checking account %s: %w", BankFeeAccount, err)
	}
	if !accountOK {
		return res, fmt.Errorf("account %s is missing or inactive in the chart of accounts", BankFeeAccount)
	}

	decided := make([]bankFeeRow, 0, len(rows))
	for _, r := range rows {
		reason := decideBankFee(r, cfg.capCents)
		if reason == "" {
			decided = append(decided, r)
			continue
		}
		res.ByReason[reason]++
		switch reason {
		case reasonDeclined:
			res.DeclinedSkipped++
		case reasonNoPeriod:
			res.addNoPeriodYear(r.date.Year())
		case reasonPeriodClosed:
			res.addClosedPeriodYear(r.date.Year())
		}
	}
	decided, err = s.dropPartneredFees(ctx, clubID, decided, res)
	if err != nil {
		return res, err
	}

	touched := map[string]bool{}
	defer func() {
		rctx, cancel := postCommitContext(ctx)
		s.refreshMatchedCounts(rctx, clubID, touched)
		cancel()
	}()
	for _, r := range decided {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		entryID, err := s.bookBankFeeRow(ctx, clubID, actorID, r.id, r.desc)
		if errors.Is(err, errAutoDeclined) {
			res.ByReason[reasonDeclined]++
			res.DeclinedSkipped++
			continue
		}
		if err != nil {
			s.log.Warn().Err(err).Str("bank_row_id", r.id).Msg("bank fees: booking failed; row stays in Tildel")
			res.ByReason[reasonBookingFailed]++
			res.addPeriodYearFor(err, r.date.Year())
			res.SkippedDetails = append(res.SkippedDetails, SkippedItem{
				Ref:    fmt.Sprintf("%s %.2f kr", r.date.Format("2006-01-02"), float64(r.cents)/100),
				Reason: err.Error(),
			})
			continue
		}
		item := AutoAssignItem{
			Source: AutoAssignSourceBank, RowID: r.id, Date: r.date.Format("2006-01-02"),
			Amount: float64(r.cents) / 100, Rule: autoAssignRuleBankFee, Target: BankFeeAccount, EntryID: entryID,
		}
		res.Assigned = append(res.Assigned, item)
		res.NeedsReview--
		touched[r.importID] = true
		s.logBankFeeBooked(ctx, clubID, actorID, r.id, entryID, trigger)
	}
	return res, nil
}

// decideBankFee is the per-row check; "" books the row.
func decideBankFee(r bankFeeRow, capCents int64) string {
	switch {
	case r.declined:
		return reasonDeclined
	case -r.cents > capCents:
		return reasonOverCap
	case r.periodStatus == "":
		return reasonNoPeriod
	case r.periodStatus != "open":
		return reasonPeriodClosed
	}
	return ""
}

// dropPartneredFees leaves a row with a strong partner (BRY-380), such as the
// bank paying the fee back, for a person: booking it alone is their call.
func (s *Service) dropPartneredFees(ctx context.Context, clubID string, rows []bankFeeRow, res *AutoAssignResult) ([]bankFeeRow, error) {
	if len(rows) == 0 {
		return rows, nil
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.id
	}
	partners, err := s.partnersFor(ctx, s.db, clubID, ids)
	if err != nil {
		return nil, fmt.Errorf("checking partners: %w", err)
	}
	kept := rows[:0]
	for _, r := range rows {
		if hasStrongPartner(partners[r.id]) {
			res.ByReason[reasonHasPartner]++
			continue
		}
		kept = append(kept, r)
	}
	return kept, nil
}

// bookBankFeeRow books one row to BankFeeAccount on its own transaction, as
// an automatic booking: an existing open period only, never a declined row.
func (s *Service) bookBankFeeRow(ctx context.Context, clubID, actorID, rowID, desc string) (string, error) {
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return "", fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)
	entryID, err := assignBankRowToAccountTx(ctx, tx, clubID, actorID, rowID, BankFeeAccount, "expense",
		"Bankgebyr: "+truncate(desc, 200), automaticBooking)
	if err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("commit bank fee: %w", err)
	}
	return entryID, nil
}

// loadBankFeeRows loads the club's outgoing rows without a counterpart
// account whose description matches re. Each carries the status of the
// fiscal period of its date ("" when none exists) and whether a person
// declined it: such a row is read, not filtered out, so the rule can count
// it. A row dated in a reference year is not a candidate (BRY-418).
func (s *Service) loadBankFeeRows(ctx context.Context, clubID string, re *regexp.Regexp) ([]bankFeeRow, error) {
	rows, err := s.db.Query(ctx,
		`SELECT bir.id, bir.row_date, round(bir.amount * 100)::bigint, COALESCE(bir.description, ''),
		        bir.bank_import_id::text, COALESCE(fp.status::text, ''),
		        bir.auto_declined_at IS NOT NULL
		   FROM bank_import_rows bir
		   LEFT JOIN LATERAL (
		        SELECT p.status, p.reference_only FROM fiscal_periods p
		         WHERE p.club_id = bir.club_id AND bir.row_date BETWEEN p.start_date AND p.end_date
		         ORDER BY p.start_date DESC
		         LIMIT 1) fp ON true
		  WHERE bir.club_id = $1 AND bir.amount < 0
		    AND btrim(COALESCE(bir.to_account, '')) = ''
		    AND `+partnerEligibleSQL("bir")+`
		    AND NOT `+referenceDateSQL("bir.club_id", "bir.row_date")+`
		    AND NOT COALESCE(fp.reference_only, false)
		  ORDER BY bir.row_date, bir.id`,
		clubID,
	)
	if err != nil {
		return nil, fmt.Errorf("listing bank fee rows: %w", err)
	}
	defer rows.Close()
	var out []bankFeeRow
	for rows.Next() {
		var r bankFeeRow
		if err := rows.Scan(&r.id, &r.date, &r.cents, &r.desc, &r.importID, &r.periodStatus, &r.declined); err != nil {
			return nil, fmt.Errorf("scanning bank fee row: %w", err)
		}
		if re.MatchString(r.desc) {
			out = append(out, r)
		}
	}
	return out, rows.Err()
}

// logBankFeeBooked writes a booking's bank_row.auto_assigned audit row. It
// follows the booking's commit, so it runs on postCommitContext.
func (s *Service) logBankFeeBooked(ctx context.Context, clubID, actorID, rowID, entryID, trigger string) {
	if s.audit == nil {
		return
	}
	ctx, cancel := postCommitContext(ctx)
	defer cancel()
	s.audit.LogAction(ctx, clubID, actorID, "", audit.ActionBankRowAutoAssigned, "bank_import_row", rowID,
		map[string]any{
			"rule":             autoAssignRuleBankFee,
			"target":           BankFeeAccount,
			"journal_entry_id": entryID,
			"trigger":          trigger,
		})
}
