package accounting

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/brygge-klubb/brygge/internal/finance"
)

// isBryggeKID is `true` only for strings that match Brygge's own KID
// shape: exactly 12 ASCII digits with a valid check digit under EITHER
// scheme (mod-10 for historical KIDs, mod-11 for current ones). This is
// intentionally narrower than a bare check-digit assert because the bank's
// Melding column carries lots of free-text garbage that happens to fail
// length but might fluke a check digit — easier to reject the whole class.
func isBryggeKID(s string) bool {
	if len(s) != 12 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return finance.ValidateKIDAny(s)
}

// findInvoiceByCounterpartAndAmountErr is the tertiary auto-match path
// for the bank-sync loop: when neither KID nor invoice-number caught
// the row, look up the open unpaid invoice that belongs to the
// member whose normalized full name equals the bank counterpart and
// whose total matches the bank-row amount within 0.5 NOK. Returns
// "" when the lookup is ambiguous (2+ candidates) or finds no match
// — both cases leave the row for manual review.
//
// It runs only for clubs that have not opted into bank auto-assign
// (BRY-366); for those that have, AutoAssignBankDeposits replaces it.
//
// A failed query returns its error; findCascadeInvoice ignores it, as it
// always did, and findCascadeInvoiceErr reports it (BRY-575).
func (s *Service) findInvoiceByCounterpartAndAmountErr(ctx context.Context, clubID, counterpart string, amount float64) (string, error) {
	needle := normalizeName(counterpart)
	if needle == "" {
		return "", nil
	}
	rows, err := s.db.Query(ctx,
		`SELECT i.id, u.full_name
		   FROM invoices i
		   JOIN users u ON u.id = i.user_id
		  WHERE i.club_id = $1
		    AND `+finance.OwedByMemberSQL("i")+`
		    AND ABS(`+finance.AmountDueSQL("i")+` - $2) < 0.005
		    AND NOT EXISTS (
		      SELECT 1 FROM bank_import_rows bir
		      WHERE bir.club_id = i.club_id AND bir.kid_number = i.kid_number
		        AND bir.journal_entry_id IS NOT NULL
		    )`,
		clubID, amount,
	)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var firstMatch string
	matches := 0
	for rows.Next() {
		var id, fullName string
		if err := rows.Scan(&id, &fullName); err != nil {
			continue
		}
		if normalizeName(fullName) != needle {
			continue
		}
		matches++
		if matches == 1 {
			firstMatch = id
		}
		if matches > 1 {
			return "", nil // ambiguous — bail
		}
	}
	if matches == 1 {
		return firstMatch, rows.Err()
	}
	return "", rows.Err()
}

// BankSyncResult summarizes one full-scope bank sync run.
type BankSyncResult struct {
	KIDMatched int `json:"kid_matched"`
	// KIDSkippedSettled counts rows the KID cascade matched to a faktura
	// that turned out to be settled once it was locked (most likely a
	// double payment); they stay in Tildel.
	KIDSkippedSettled int `json:"kid_skipped_settled"`
	VippsReconciled   int `json:"vipps_reconciled"`
	VippsUnbalanced   int `json:"vipps_unbalanced"`
	// LegacyVippsDeclined counts the legacy Vipps deposits (pass 2) a
	// person's undo took out of the automatic passes (auto_declined_at,
	// ACC-13(b)). The per-charge sweep, bank auto-assign and the Stripe sweep
	// report their own declined_skipped in VippsPayouts, AutoAssign and
	// StripePayouts; the KID cascade and transfer pairing leave declined rows
	// out without a count.
	LegacyVippsDeclined int      `json:"legacy_vipps_declined"`
	TransfersLinked     int      `json:"transfers_linked"`
	PaymentsLinked      int      `json:"payments_linked"`
	DraftsReleased      int      `json:"drafts_released"`
	ClosedPeriods       []string `json:"closed_periods"`
	// MissingPeriods lists the years (e.g. "2027") of payments the sync left
	// unbooked because no fiscal period exists for them: the KID cascade,
	// the legacy Vipps pass, transfer pairing, bank auto-assign and the
	// Vipps payout sweep never open a year (BRY-578). The next sync after
	// the treasurer creates the year books them in it.
	MissingPeriods []string `json:"missing_periods"`
	// VippsPayouts reports the per-charge payout sweep (pass 5); its cleared
	// settlements are also counted in VippsReconciled. Nil on the legacy model.
	VippsPayouts *VippsPayoutSweepResult `json:"vipps_payouts,omitempty"`
	// BookingDeferred is true when pass 5 could not take the Vipps booking
	// slot within a person's wait (another Vipps booking holds it): the other
	// passes stand, the payouts are cleared by the next sync.
	BookingDeferred bool `json:"booking_deferred,omitempty"`
	// ProvisionalSuperseded counts provisional rows dismissed because their
	// settled row is imported (pass 0b); ProvisionalAmbiguous lists those
	// that could not be paired one to one.
	ProvisionalSuperseded int                  `json:"provisional_superseded"`
	ProvisionalAmbiguous  []ProvisionalBankRow `json:"provisional_ambiguous"`
	// AutoAssign reports the KID-less deposits booked by the bank
	// auto-assign rule (pass 4c); nil when the club has not opted in.
	AutoAssign *AutoAssignResult `json:"auto_assign,omitempty"`
	// StripeBooking reports the Stripe charges and fees booked by the last
	// pass (BookStripeBalanceReported); nil when there was nothing to book.
	StripeBooking *StripeBookResult `json:"stripe_booking,omitempty"`
	// StripePayouts reports the Stripe payout sweep that follows the
	// booking; nil when there was no payout or Stripe deposit to look at,
	// or the booking pass stood aside for a running Stripe sync.
	StripePayouts *StripePayoutSweepResult `json:"stripe_payouts,omitempty"`
}

// BankSync re-runs auto-correlation across every unmatched bank import row
// for the club, in three passes (after releasing rows a crashed KID match
// left linked to an unposted draft; see healStrandedKIDDrafts, and
// dismissing provisional rows whose settled row has arrived; see
// SupersedeProvisionalBankRows):
//
//  1. KID matching against open invoices.
//  2. Vipps payout reconciliation for rows whose description matches the
//     Utb./Vippsnr pattern (only when a balanced bilag can be produced
//     against an open fiscal period).
//  3. Intra-bank transfer pairing across all of the club's imports.
//
// No pass opens a fiscal year (BRY-578): a payment dated in a year with no
// period waits, and its year is listed in BankSyncResult.MissingPeriods.
//
// On the per-charge Vipps model pass 2 stands down and a final pass clears
// every payout deposit whose settlement has all its charges booked
// (ClearReadyVippsPayouts, in the club's Vipps booking slot: a slot still
// busy after a person's wait defers the pass, BankSyncResult.BookingDeferred).
// Last, the Stripe charges and fees that are
// ready are booked and the Stripe payouts that are ready cleared
// (BookStripeBalanceReported).
//
// This is the on-demand counterpart to the per-upload auto-match that
// already runs at import time. It lets the treasurer pull in matches that
// only became possible after subsequent uploads (e.g. bank first, Vipps
// later) or after fixing data (e.g. registering a member by name).
func (s *Service) BankSync(ctx context.Context, clubID, createdBy string) (*BankSyncResult, error) {
	res := &BankSyncResult{}
	closedYears := map[int]bool{}
	missingYears := map[int]bool{}

	// Pass 0: release rows a crashed KID match left linked to its unposted
	// draft, so pass 1 can match them afresh.
	healed, herr := s.healStrandedKIDDrafts(ctx, clubID)
	if herr != nil {
		s.log.Warn().Err(herr).Msg("releasing stranded KID drafts failed")
	}
	res.DraftsReleased = healed

	// Pass 0b: dismiss provisional rows whose settled row has arrived, so
	// no later pass books an in-flight placeholder.
	sup := s.SupersedeProvisionalBankRowsReported(ctx, clubID, createdBy)
	res.ProvisionalSuperseded = sup.Superseded
	res.ProvisionalAmbiguous = sup.Ambiguous

	// With bank auto-assign on, the cascade's name+amount step stands down
	// and pass 4c books KID-less deposits instead.
	bankAuto, err := s.BankAutoAssignEnabled(ctx, clubID)
	if err != nil {
		return nil, err
	}

	// Pass 1: KID auto-match on all unmatched rows.
	kid, err := s.syncKIDMatches(ctx, clubID, createdBy, !bankAuto)
	if err != nil {
		return nil, fmt.Errorf("kid sync: %w", err)
	}
	res.KIDMatched = kid.matched
	res.KIDSkippedSettled = kid.skippedSettled
	addYears(closedYears, kid.closedYears)
	addYears(missingYears, kid.missingYears)

	// Pass 2: Vipps reconciliation on all unmatched bank rows that match
	// the Utb./Vippsnr pattern. Only confirm when balanced and the
	// target period is open.
	vipps, err := s.syncVippsReconciliations(ctx, clubID, createdBy)
	if err != nil {
		return nil, fmt.Errorf("vipps sync: %w", err)
	}
	res.VippsReconciled = vipps.matched
	res.VippsUnbalanced = vipps.unbalanced
	res.LegacyVippsDeclined = vipps.declined
	addYears(closedYears, vipps.closedYears)
	addYears(missingYears, vipps.missingYears)

	// Pass 3: re-run intra-bank transfer detection across ALL of the
	// club's imports (the import-time detector only runs against the
	// current import).
	linked, closedT, missingT := s.pairIntraBankTransfersAll(ctx, clubID, createdBy)
	res.TransfersLinked = linked
	addYears(closedYears, closedT)
	addYears(missingYears, missingT)

	// Pass 4: backfill payment back-links for invoices whose bank row
	// was KID-matched at the GL level but never got the
	// `linkInvoicePayment` step — typically because the row was
	// imported before DIL-363 shipped. Self-healing: "Run sync" now
	// also retroactively reconciles these legacy mismatches.
	backfilled, berr := s.backfillUnlinkedPayments(ctx, clubID)
	if berr != nil {
		s.log.Warn().Err(berr).Msg("backfill unlinked payments failed")
	}
	res.PaymentsLinked = backfilled

	// Pass 4b: same heal, but for rows matched by invoice NUMBER in the
	// description ("Faktura 44") rather than KID — the case where a member
	// paid by typing the invoice number because their KID was rejected. The
	// KID-keyed pass above can't reach these (no KID on the row, and reissuing
	// the KID moves the invoice's KID out from under any later match), so they
	// would otherwise stay "unpaid" forever and generate false purringer.
	numBackfilled, nerr := s.backfillInvoiceNumberPayments(ctx, clubID)
	if nerr != nil {
		s.log.Warn().Err(nerr).Msg("backfill invoice-number payments failed")
	}
	res.PaymentsLinked += numBackfilled

	// Pass 4c: book the unambiguous KID-less deposits (BRY-366), after the
	// KID passes have taken every row that carries a reference.
	res.AutoAssign = s.AutoAssignBankDepositsReported(ctx, clubID, createdBy, BankAutoAssignOpts{Trigger: BankAutoAssignTriggerSync})
	addYears(missingYears, res.AutoAssign.noPeriodYears())
	addYears(closedYears, res.AutoAssign.closedPeriodYears())

	// Pass 5: per-charge model only — clear every Vipps payout deposit whose
	// settlement has all its charges booked. Legacy clubs get an empty sweep.
	if perCharge, perr := s.VippsPerChargeEnabled(ctx, clubID); perr != nil {
		return nil, fmt.Errorf("checking vipps model: %w", perr)
	} else if perCharge {
		sweep, deferred := s.sweepVippsPayoutsInSlot(ctx, clubID, createdBy)
		res.VippsPayouts = sweep
		res.BookingDeferred = deferred
		if sweep != nil {
			res.VippsReconciled += len(sweep.Cleared)
		}
		addYears(missingYears, sweep.noPeriodYears())
		addYears(closedYears, sweep.closedPeriodYears())
	}

	// Pass 6: book the Stripe charges and fees that are ready, then clear
	// the Stripe payouts whose members are all booked. Reported, so a
	// failure never undoes the bank work above.
	res.StripeBooking, res.StripePayouts = s.BookStripeBalanceReported(ctx, clubID, createdBy)

	res.ClosedPeriods = yearLabels(closedYears)
	res.MissingPeriods = yearLabels(missingYears)
	return res, nil
}

// pairIntraBankTransfersAll runs intra-bank transfer detection over every
// bank import of the club, as BankSync pass 3 and the automatic booking run
// do (the import-time detector only sees its own import). Each pair becomes
// a draft bilag. It is O(imports) indexed queries. A failing import is
// logged and the rest still run; a context that has ended stops it with what
// it linked. It returns the pairs linked and the years left closed or
// without a period.
func (s *Service) pairIntraBankTransfersAll(ctx context.Context, clubID, actor string) (linked int, closedYears, missingYears []int) {
	rows, err := s.db.Query(ctx, `SELECT id FROM bank_imports WHERE club_id = $1 ORDER BY id`, clubID)
	if err != nil {
		s.log.Warn().Err(err).Str("club_id", clubID).Msg("transfer pairing: listing bank imports failed")
		return 0, nil, nil
	}
	importIDs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		s.log.Warn().Err(err).Str("club_id", clubID).Msg("transfer pairing: listing bank imports failed")
		return 0, nil, nil
	}
	closed, missing := map[int]bool{}, map[int]bool{}
	for _, importID := range importIDs {
		if ctx.Err() != nil {
			break
		}
		n, skipped, miss, terr := s.detectIntraBankTransfers(ctx, clubID, importID, "", actor)
		if terr != nil {
			s.log.Warn().Err(terr).Str("bank_import_id", importID).Msg("bank sync: transfer detection failed")
		}
		linked += n
		addYears(closed, skipped)
		addYears(missing, miss)
	}
	for y := range closed {
		closedYears = append(closedYears, y)
	}
	for y := range missing {
		missingYears = append(missingYears, y)
	}
	return linked, closedYears, missingYears
}

// strandedDraftGrace is how old a linked KID draft must be before bank sync
// treats it as stranded rather than as an import or sync still in flight.
const strandedDraftGrace = 15 * time.Minute

// healStrandedKIDDrafts finds bank rows auto-matched to a payment-match
// draft (the KID / invoice-number / counterpart cascade of bank import and
// bank sync) that never got posted. Those paths link the row before posting
// so a posted entry never exists without its row; a crash between the two
// leaves the row looking booked while the draft counts nowhere. Such rows
// are unlinked (with the faktura the link recorded) and the draft deleted,
// in one transaction, and pass 1 then
// matches them again against the invoices as they are now.
//
// Only entries the payment-match paths created qualify: tied to the row by
// source (per row, or per import for drafts written before both paths used
// the row), crediting 1500, and carrying exactly kidMatchDescription for
// that row. Any other draft that credits 1500 (such as the mapping-rule
// drafts removed in BRY-673) never has that description; transfer drafts
// and a person's bookings are left alone too.
func (s *Service) healStrandedKIDDrafts(ctx context.Context, clubID string) (int, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("beginning transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	rows, err := tx.Query(ctx,
		`SELECT je.id FROM journal_entries je
		  WHERE je.club_id = $1 AND je.status = 'draft' AND je.source = 'bank_import'
		    AND `+notReferenceEntrySQL("je")+`
		    AND je.created_at < now() - $3::interval
		    AND EXISTS (SELECT 1 FROM bank_import_rows b
		                 WHERE b.club_id = je.club_id AND b.journal_entry_id = je.id AND b.auto_matched
		                   AND ((je.source_table = 'bank_import_rows' AND je.source_id = b.id::text)
		                     OR (je.source_table = 'bank_import' AND je.source_id = b.bank_import_id::text))
		                   AND je.description = `+kidMatchDescriptionSQL+`)
		    AND EXISTS (SELECT 1 FROM journal_lines jl JOIN accounts a ON a.id = jl.account_id
		                 WHERE jl.journal_entry_id = je.id AND a.code = $2 AND jl.credit > 0)
		  FOR UPDATE OF je SKIP LOCKED`,
		clubID, receivablesAccountCode, fmt.Sprintf("%d seconds", int(strandedDraftGrace.Seconds())),
	)
	if err != nil {
		return 0, fmt.Errorf("finding stranded drafts: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, fmt.Errorf("scanning stranded drafts: %w", err)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	if _, err := tx.Exec(ctx,
		`UPDATE bank_import_rows SET journal_entry_id = NULL, invoice_id = NULL, auto_matched = false
		  WHERE club_id = $1 AND journal_entry_id = ANY($2::uuid[])`,
		clubID, ids,
	); err != nil {
		return 0, fmt.Errorf("unlinking stranded rows: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`DELETE FROM journal_entries WHERE club_id = $1 AND status = 'draft' AND id = ANY($2::uuid[])`,
		clubID, ids,
	); err != nil {
		return 0, fmt.Errorf("deleting stranded drafts: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("committing: %w", err)
	}
	s.log.Warn().Int("count", len(ids)).Str("club_id", clubID).Msg("bank sync released rows linked to unposted KID drafts")
	return len(ids), nil
}

// backfillUnlinkedPayments fixes up invoices whose KID-matching bank
// row already has a journal entry (so the GL is correct) but whose
// `invoices.payment_id` was never set — leaving the dashboard,
// FakturaList "paid" filter, and priceItemSummary all reading them as
// unpaid. The common cause is bank rows imported before DIL-363
// wired `linkInvoicePayment` into the per-row match.
//
// Only full-amount matches are backfilled (bir.amount = the amount due, the
// total less applied credit).
// Partial payments would require a "partial" status on the payments
// table that doesn't exist yet, so those rows are left alone.
//
// An empty KID is "no KID", not a key: imported fakturas and anonymous
// bank rows all carry the empty string, so matching on it marked imported fakturas paid
// by any same-amount row, several by one (BRY-415). A non-empty KID is
// unique per club (idx_invoices_kid), so each row then names one faktura.
// The KID on a bank row is whatever the payer typed, though: a row already
// assigned to another faktura (a member paying with last year's KID) is
// that faktura's payment, not this one's.
//
// The row's own booking must be a posted payment of a receivable (CR 1500),
// as in backfillInvoiceNumberPayments: a KID row booked to another
// account, or whose entry is still a draft or was voided, paid
// nothing off the faktura (BRY-417).
func (s *Service) backfillUnlinkedPayments(ctx context.Context, clubID string) (int, error) {
	rows, err := s.db.Query(ctx,
		`SELECT DISTINCT ON (i.id) i.id, bir.row_date
		   FROM invoices i
		   JOIN bank_import_rows bir ON bir.kid_number = i.kid_number
		   JOIN bank_imports bi      ON bi.id = bir.bank_import_id
		   JOIN journal_entries je   ON je.id = bir.journal_entry_id
		                            AND je.club_id = $1 AND je.status = 'posted'
		  WHERE bi.club_id = $1
		    AND i.club_id  = $1
		    AND i.kid_number <> ''
		    AND (bir.invoice_id IS NULL OR bir.invoice_id = i.id)
		    AND i.payment_id IS NULL
		    AND i.status = 'open'
		    AND bir.amount > 0
		    AND bir.amount = `+finance.AmountDueSQL("i")+`
		    AND NOT `+referenceDateSQL("bir.club_id", "bir.row_date")+`
		    AND EXISTS (
		      SELECT 1 FROM journal_lines jl
		        JOIN accounts a ON a.id = jl.account_id
		       WHERE jl.journal_entry_id = je.id AND a.code = $2 AND jl.credit > 0)
		  ORDER BY i.id, bir.row_date ASC`,
		clubID, receivablesAccountCode,
	)
	if err != nil {
		return 0, err
	}
	type pending struct {
		invoiceID string
		paidAt    time.Time
	}
	var pendings []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.invoiceID, &p.paidAt); err != nil {
			rows.Close()
			return 0, err
		}
		pendings = append(pendings, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	n := 0
	for _, p := range pendings {
		// A cancelled request or run stops here with what it linked.
		if err := ctx.Err(); err != nil {
			return n, err
		}
		if err := s.linkInvoicePayment(ctx, clubID, p.invoiceID, p.paidAt); err != nil {
			s.log.Warn().Err(err).
				Str("invoice_id", p.invoiceID).
				Msg("backfill linkInvoicePayment failed")
			continue
		}
		n++
	}
	return n, nil
}

// backfillInvoiceNumberPayments links payments for invoices that are still
// open+unpaid but whose matched bank row references them by invoice number in
// the description (or via an explicit bank_import_rows.invoice_id) and whose
// journal entry credits receivables — i.e. the payment is booked at the GL but
// invoices.payment_id was never set. Only exact-amount matches on a genuine
// receivables (1500) credit are healed, so the (invoice_number, amount) key is
// high-confidence. Only a posted entry counts: a draft or voided booking paid
// nothing (BRY-417). The description is read only for a row no one has
// assigned: a row recorded against another faktura (invoice_id) settles that
// one, whatever its text mentions. Idempotent: linkInvoicePayment no-ops if
// already linked.
//
// This is the invoice-number counterpart to backfillUnlinkedPayments (which
// keys on KID). It exists because members whose KID was rejected paid by
// typing "Faktura NN", and a later KID reissue removed any KID linkage. See
// BRY-233.
func (s *Service) backfillInvoiceNumberPayments(ctx context.Context, clubID string) (int, error) {
	rows, err := s.db.Query(ctx,
		`SELECT DISTINCT ON (i.id) i.id, bir.row_date
		   FROM invoices i
		   JOIN bank_import_rows bir
		     ON bir.club_id = i.club_id
		    AND bir.journal_entry_id IS NOT NULL
		    AND bir.amount > 0
		    AND bir.amount = `+finance.AmountDueSQL("i")+`
		    AND (bir.invoice_id = i.id
		         OR (bir.invoice_id IS NULL
		             AND bir.description ~* ('faktura\D*' || i.invoice_number::text || '\y')))
		   JOIN journal_entries je ON je.id = bir.journal_entry_id
		                          AND je.club_id = i.club_id AND je.status = 'posted'
		   JOIN journal_lines jl ON jl.journal_entry_id = je.id
		   JOIN accounts a ON a.id = jl.account_id
		  WHERE i.club_id = $1
		    AND i.payment_id IS NULL
		    AND i.status = 'open'
		    AND a.code = $2
		    AND jl.credit > 0
		    AND NOT `+referenceDateSQL("bir.club_id", "bir.row_date")+`
		  ORDER BY i.id, bir.row_date ASC`,
		clubID, receivablesAccountCode,
	)
	if err != nil {
		return 0, err
	}
	type pending struct {
		invoiceID string
		paidAt    time.Time
	}
	var pendings []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.invoiceID, &p.paidAt); err != nil {
			rows.Close()
			return 0, err
		}
		pendings = append(pendings, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	n := 0
	for _, p := range pendings {
		// A cancelled request or run stops here with what it linked.
		if err := ctx.Err(); err != nil {
			return n, err
		}
		if err := s.linkInvoicePayment(ctx, clubID, p.invoiceID, p.paidAt); err != nil {
			s.log.Warn().Err(err).
				Str("invoice_id", p.invoiceID).
				Msg("backfill invoice-number linkInvoicePayment failed")
			continue
		}
		n++
	}
	return n, nil
}

// kidSyncResult is what syncKIDMatches booked and left.
type kidSyncResult struct {
	matched int
	// skippedSettled counts rows whose faktura was already settled once
	// the faktura lock was held; they stay in Tildel.
	skippedSettled int
	closedYears    []int
	// missingYears are the years of rows left because no fiscal period
	// exists for them; the cascade never opens one (BRY-578).
	missingYears []int
}

// recoverKIDAndPayer is a row's KID and counterpart as the KID sync pass
// keeps them: a KID that is not one of ours gives way to one found in the
// description, and a payer named in the description replaces the
// counterpart.
func recoverKIDAndPayer(kid, counterpart, desc string) (newKID, newCounterpart string) {
	newKID = strings.TrimSpace(kid)
	if newKID != "" && !isBryggeKID(newKID) {
		newKID = ""
	}
	if newKID == "" {
		newKID = ExtractKIDFromDescription(desc)
	}
	newCounterpart = counterpart
	if payer := ExtractPayerFromDescription(desc); payer != "" {
		newCounterpart = payer
	}
	return newKID, newCounterpart
}

// syncKIDMatches books unmatched incoming rows by KID, then by invoice
// number; nameMatch adds the older counterpart-name + amount step, which
// runs only while the club has bank auto-assign off, and never in the
// automatic booking run (it is the guess bank auto-assign replaces). Only
// rows passing kidCascadeEligibleSQL are considered. A context that has
// ended stops it with what it booked and the context's error.
func (s *Service) syncKIDMatches(ctx context.Context, clubID, createdBy string, nameMatch bool) (kidSyncResult, error) {
	var res kidSyncResult
	// Drop the kid_number <> '' filter so we can ALSO process rows
	// that lost their KID at import time because the bank's CSV
	// left the KID column blank and embedded the reference in the
	// description string instead (DNB online-bank rows of the
	// "Fra: <name> Betalt: <date> · <kid>" shape). Per-row we then
	// extract the KID + invoice-number from the description and
	// persist them so future passes — and the "0 received" tile
	// in oversikt — pick the row up.
	rows, err := s.db.Query(ctx,
		`SELECT bir.id, bir.row_date, bir.amount,
		        COALESCE(bir.kid_number, ''),
		        COALESCE(bir.reference, ''),
		        COALESCE(bir.counterpart, ''),
		        bir.description, bi.bank_account_code
		 FROM bank_import_rows bir
		 JOIN bank_imports bi ON bi.id = bir.bank_import_id
		 WHERE bir.club_id = $1
		   AND bir.amount > 0
		   AND `+kidCascadeEligibleSQL("bir"),
		clubID,
	)
	if err != nil {
		return res, fmt.Errorf("listing unmatched rows: %w", err)
	}
	defer rows.Close()

	type pending struct {
		rowID, kid, reference, counterpart, desc, bankAccount string
		date                                                  time.Time
		amount                                                float64
	}
	var work []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.rowID, &p.date, &p.amount, &p.kid, &p.reference, &p.counterpart, &p.desc, &p.bankAccount); err != nil {
			continue
		}
		work = append(work, p)
	}
	rows.Close()

	closedYears := map[int]bool{}
	missingYears := map[int]bool{}
	fold := func() {
		for y := range closedYears {
			res.closedYears = append(res.closedYears, y)
		}
		for y := range missingYears {
			res.missingYears = append(res.missingYears, y)
		}
	}
	for _, p := range work {
		// A cancelled request or run stops here with what it booked.
		if err := ctx.Err(); err != nil {
			fold()
			return res, err
		}
		// Rejected-on-receiving-account rows ("KID … ble ikke
		// akseptert på denne kontoen") are notification rows the bank
		// posts when a transfer to a savings/høyrente account bounces
		// at the inbound-cap. The substance is "money never arrived;
		// payer still owes." Skip entirely — neither auto-match nor
		// journal.
		if IsRejectedKIDDescription(p.desc) {
			continue
		}

		// Recover KID + payer from description if missing. The
		// Melding column from the bank carries free text for many
		// rows ("Medlemskontingent Olav Alpen", "Faktura 44", ".")
		// which is NOT a KID. Drop anything that isn't our exact
		// shape (12 digits + Luhn) and let the description-extractor
		// have a try.
		newKID, newCounterpart := recoverKIDAndPayer(p.kid, p.counterpart, p.desc)
		if newKID != p.kid || newCounterpart != p.counterpart {
			_, _ = s.db.Exec(ctx,
				`UPDATE bank_import_rows SET kid_number = $1, counterpart = $2 WHERE id = $3`,
				newKID, newCounterpart, p.rowID,
			)
			p.kid = newKID
			p.counterpart = newCounterpart
		}

		invoiceID := s.findCascadeInvoice(ctx, clubID, BankRow{
			KID: p.kid, Reference: p.reference, Description: p.desc,
			Counterpart: p.counterpart, Amount: p.amount,
		}, nameMatch)
		if invoiceID == "" {
			continue
		}

		err := s.bookKIDCascadeMatch(ctx, clubID, kidCascadeMatch{
			rowID: p.rowID, invoiceID: invoiceID,
			actorID: createdBy, bankAccount: p.bankAccount,
			kid: p.kid, desc: p.desc, date: p.date, amount: p.amount,
		})
		switch {
		case err == nil:
			res.matched++
		case errors.Is(err, errInvoiceSettled):
			res.skippedSettled++
		case errors.Is(err, errKIDPeriodClosed):
			closedYears[p.date.Year()] = true
		case errors.Is(err, errNoFiscalPeriod):
			// The row waits until the treasurer creates the year.
			missingYears[p.date.Year()] = true
		case errors.Is(err, errKIDRowTaken), errors.Is(err, errInvoiceNotOpen):
			// A concurrent booking or a dismissal won the row, or the
			// faktura was voided or credited meanwhile; the row stays in
			// Tildel for the treasurer.
		case errors.Is(err, ErrImportedNoOpeningBalance):
			// Not a double payment: the row waits in Tildel until the
			// opening balance carries the imported faktura's receivable.
			s.log.Info().
				Str("bank_row_id", p.rowID).
				Str("invoice_id", invoiceID).
				Msg("KID match refused: imported faktura has no opening balance; row stays in Tildel")
		default:
			// Most often a bank_account_code missing from the chart of
			// accounts (a bank role whose gl_code was never seeded); logged
			// loudly so the chart gets fixed instead of the row sitting
			// unmatched in silence.
			s.log.Warn().Err(err).
				Str("bank_row_id", p.rowID).
				Str("bank_account_code", p.bankAccount).
				Str("kid", p.kid).
				Msg("KID match failed; row stays unmatched")
		}
	}

	fold()
	return res, nil
}

// vippsSyncResult is what syncVippsReconciliations booked and left.
type vippsSyncResult struct {
	matched, unbalanced int
	// declined counts deposits a person's undo took out of the pass.
	declined int
	// closedYears and missingYears are the years of deposits left because
	// their fiscal period is closed or locked, or does not exist; the pass
	// never opens one (BRY-578).
	closedYears, missingYears []int
}

// syncVippsReconciliations is bank sync's legacy Vipps pass (pass 2): every
// unbooked "Utb. N Vippsnr M" deposit whose settlement previews balanced is
// confirmed as one bilag, into an existing open period only. A deposit a
// person's undo declined is skipped and counted (also when the decline lands
// while the pass previews: the confirm's guarded link refuses it).
func (s *Service) syncVippsReconciliations(ctx context.Context, clubID, createdBy string) (vippsSyncResult, error) {
	var res vippsSyncResult
	// Clubs on the per-charge model own Vipps payout reconciliation through the
	// Tildel per-charge flow + payout auto-clear (BRY-226/227). The legacy
	// single-bilag auto-match must stand down so it doesn't pre-empt them.
	perCharge, ferr := s.VippsPerChargeEnabled(ctx, clubID)
	if ferr != nil {
		return res, fmt.Errorf("checking vipps model: %w", ferr)
	}
	if perCharge {
		return res, nil
	}

	rows, qerr := s.db.Query(ctx,
		`SELECT id, row_date, auto_declined_at IS NOT NULL FROM bank_import_rows
		 WHERE club_id = $1
		   AND journal_entry_id IS NULL
		   AND description ~* '^utb\.\s*[0-9]+\s+vippsnr\s+[0-9]+'
		   AND NOT `+referenceDateSQL("bank_import_rows.club_id", "bank_import_rows.row_date"),
		clubID,
	)
	if qerr != nil {
		return res, fmt.Errorf("listing candidate rows: %w", qerr)
	}
	defer rows.Close()

	type candidate struct {
		id       string
		date     time.Time
		declined bool
	}
	var cands []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.date, &c.declined); err == nil {
			cands = append(cands, c)
		}
	}
	rows.Close()

	closedYears := map[int]bool{}
	missingYears := map[int]bool{}
	for _, c := range cands {
		if c.declined {
			res.declined++
			continue
		}
		preview, perr := s.ReconcileVippsPreview(ctx, clubID, c.id)
		if perr != nil {
			continue
		}
		if !preview.Balanced {
			res.unbalanced++
			continue
		}
		// A year with no period waits for the treasurer to create it; the
		// preview says so before any faktura is locked.
		if preview.PeriodMissing {
			missingYears[c.date.Year()] = true
			continue
		}
		if preview.PeriodClosed {
			closedYears[preview.PeriodYear] = true
			continue
		}
		_, cerr := s.reconcileVippsConfirm(ctx, clubID, c.id, "", createdBy, preview.Lines, true, automaticBooking)
		switch {
		case cerr == nil:
			res.matched++
		case errors.Is(cerr, errAutoDeclined):
			// A person undid the deposit or a charge while the pass previewed.
			res.declined++
		case errors.Is(cerr, errNoFiscalPeriod):
			// The period was deleted after the preview.
			missingYears[c.date.Year()] = true
		case errors.Is(cerr, ErrVippsPeriodClosed):
			// Closed or locked after the preview.
			closedYears[c.date.Year()] = true
		case errors.Is(cerr, ErrVippsPreviewStale):
			// The import was reassigned to another bank account after the
			// preview (BRY-674): the next sync previews and books it again.
		default:
			s.log.Warn().Err(cerr).Str("bank_row_id", c.id).Msg("legacy Vipps reconcile failed; deposit stays unmatched")
			res.unbalanced++
		}
	}

	for y := range closedYears {
		res.closedYears = append(res.closedYears, y)
	}
	for y := range missingYears {
		res.missingYears = append(res.missingYears, y)
	}
	return res, nil
}
