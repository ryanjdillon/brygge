package accounting

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/brygge-klubb/brygge/internal/finance"
)

// Partial credit notes and credit carried to the next faktura (BRY-749,
// ACC-21).
//
// The treasurer makes a credit note from a sent faktura for part of one or
// more of its lines. It is the credit-note path card refunds and the join
// expiry use (CreateInvoiceTx, documentDraftLine, bookInvoiceEntryTx): the
// faktura's lines net of exemptions, negated, to the same payer, numbered in
// the faktura series, issued (sent) and booked on the same transaction (DR
// the lines' revenue accounts / CR 1500). It names its faktura in
// credits_invoice_id, as a full credit link does, and carries the reason in
// credit_reason, which marks it as issued against that faktura: it is never
// unlinked or voided (ACC-9).
//
// Its credit settles a receivable through invoice_credit_applications,
// never through a journal entry: the credit note's own entry already
// reduced 1500. A credit note made from an unpaid faktura is applied to that
// faktura at once, so the member pays the rest. One made from a paid faktura
// is credit the club owes the member, which the treasurer applies to the
// member's next faktura (PlanCreditApplicationsTx) or pays back.

// CreditRefusal is why a credit note or a credit application is refused.
// Code is stable for the API; the message is for the log and the treasurer.
type CreditRefusal struct {
	Code string
	Msg  string
}

func (e *CreditRefusal) Error() string { return e.Msg }

func creditRefusal(code, msg string) *CreditRefusal { return &CreditRefusal{Code: code, Msg: msg} }

// Refusal codes for a credit note from a faktura.
const (
	CreditCodeNotIssued       = "not_issued"
	CreditCodeImported        = "imported"
	CreditCodeNotBooked       = "not_booked"
	CreditCodeNotDebt         = "not_debt"
	CreditCodeVoided          = "voided"
	CreditCodeRefundDocument  = "refund_document"
	CreditCodeNothingLeft     = "nothing_left"
	CreditCodeOverRemaining   = "over_remaining"
	CreditCodeBadLine         = "bad_line"
	CreditCodeNoLines         = "no_lines"
	CreditCodeReasonRequired  = "reason_required"
	CreditCodePeriodClosed    = "period_closed"
	CreditCodeReferencePeriod = "reference_period"
	// CreditCodeNotUsable: a credit note named for an application is not
	// credit owed to this member, or has nothing left.
	CreditCodeNotUsable = "credit_not_usable"
	// CreditCodeAlreadyPaidBack: the credit was marked as paid back before.
	CreditCodeAlreadyPaidBack = "already_paid_back"
)

// creditReasonMaxLen caps the reason the treasurer types. It is printed on
// every line of the credit note.
const creditReasonMaxLen = 200

// CreditableLine is one line of a faktura as a credit note can credit it:
// the line net of its exemptions, what credit notes made from the faktura
// credited of it, and what is left. RemainingOre is also capped by what is
// left of the whole faktura.
type CreditableLine struct {
	LineID         string `json:"line_id"`
	Description    string `json:"description"`
	SubDescription string `json:"sub_description"`
	AmountOre      int64  `json:"amount_ore"`
	CreditedOre    int64  `json:"credited_ore"`
	RemainingOre   int64  `json:"remaining_ore"`
}

// CreditableInvoice is a faktura as a credit note sees it. Refusal is set
// when no credit note can be made from it now.
type CreditableInvoice struct {
	InvoiceID    string           `json:"invoice_id"`
	Number       int              `json:"invoice_number"`
	TotalOre     int64            `json:"total_ore"`
	CreditedOre  int64            `json:"credited_ore"`
	RemainingOre int64            `json:"remaining_ore"`
	AmountDueOre int64            `json:"amount_due_ore"`
	Paid         bool             `json:"paid"`
	Lines        []CreditableLine `json:"lines"`
	Refusal      *CreditRefusal   `json:"-"`
}

// LoadCreditableInvoice reads a faktura for the credit note dialog, with no
// lock. The issue path reads it again under the lock.
func (s *Service) LoadCreditableInvoice(ctx context.Context, clubID, invoiceID string) (*CreditableInvoice, error) {
	return loadCreditableInvoice(ctx, s.db, clubID, invoiceID, false)
}

func loadCreditableInvoice(ctx context.Context, q dbtx, clubID, invoiceID string, lock bool) (*CreditableInvoice, error) {
	if lock {
		if err := q.QueryRow(ctx,
			`SELECT id FROM invoices WHERE id = $1 AND club_id = $2 FOR NO KEY UPDATE`, invoiceID, clubID,
		).Scan(new(string)); err != nil {
			return nil, err
		}
	}
	var (
		ci                                     CreditableInvoice
		status                                 string
		sent, imported, booked, refundDocument bool
	)
	err := q.QueryRow(ctx,
		`SELECT i.id, i.invoice_number, round(i.total_amount * 100)::bigint, i.status::text,
		        i.sent_at IS NOT NULL, i.import_source IS NOT NULL,
		        EXISTS (SELECT 1 FROM journal_entries je
		                 WHERE je.club_id = i.club_id AND je.source = 'invoice_sync'
		                   AND je.source_id = i.id::text AND je.status = 'posted'),
		        EXISTS (SELECT 1 FROM refund_documents rdd WHERE rdd.credit_invoice_id = i.id),
		        `+finance.CreditedOreSQL("i")+`, `+finance.AmountDueOreSQL("i")+`,
		        (i.payment_id IS NOT NULL OR i.online_paid_at IS NOT NULL)
		   FROM invoices i
		  WHERE i.id = $1 AND i.club_id = $2`,
		invoiceID, clubID,
	).Scan(&ci.InvoiceID, &ci.Number, &ci.TotalOre, &status, &sent, &imported, &booked, &refundDocument,
		&ci.CreditedOre, &ci.AmountDueOre, &ci.Paid)
	if err != nil {
		return nil, err
	}
	ci.RemainingOre = max(ci.TotalOre-ci.CreditedOre, 0)

	switch {
	case status == "voided":
		ci.Refusal = creditRefusal(CreditCodeVoided, "the faktura is voided")
	case ci.TotalOre <= 0:
		ci.Refusal = creditRefusal(CreditCodeNotDebt, "only a faktura with a positive total can be credited")
	case refundDocument:
		ci.Refusal = creditRefusal(CreditCodeRefundDocument, "a document a card refund issued is corrected by a new document")
	case imported:
		ci.Refusal = creditRefusal(CreditCodeImported,
			"the faktura was imported from the previous system; credit it there or link a credit note by hand")
	case !sent:
		ci.Refusal = creditRefusal(CreditCodeNotIssued, "the faktura was never sent; change or delete the draft instead")
	case !booked:
		ci.Refusal = creditRefusal(CreditCodeNotBooked,
			"the faktura is not booked; run the repair sync in Bilag first, so the credit note has a receivable to reduce")
	case ci.RemainingOre <= 0:
		ci.Refusal = creditRefusal(CreditCodeNothingLeft, "the faktura is credited in full")
	}

	lines, err := loadInvoiceLinesTx(ctx, q, invoiceID)
	if err != nil {
		return nil, err
	}
	items, _ := foldExemptions(lines)
	ci.Lines = make([]CreditableLine, 0, len(items))
	for _, l := range items {
		if l.amountOre <= 0 {
			continue
		}
		var credited int64
		if err := q.QueryRow(ctx,
			`SELECT COALESCE(SUM(round(-cnl.line_total * 100)), 0)::bigint
			   FROM invoice_lines cnl
			   JOIN invoices cn ON cn.id = cnl.invoice_id AND cn.status <> 'voided'
			  WHERE cnl.credits_line_id = $1`, l.id,
		).Scan(&credited); err != nil {
			return nil, fmt.Errorf("reading what was credited of a line: %w", err)
		}
		ci.Lines = append(ci.Lines, CreditableLine{
			LineID:         l.id,
			Description:    l.description,
			SubDescription: l.subDescription,
			AmountOre:      l.amountOre,
			CreditedOre:    credited,
			RemainingOre:   max(min(l.amountOre-credited, ci.RemainingOre), 0),
		})
	}
	return &ci, nil
}

// PartialCreditLine is one line of a credit note to make: which faktura
// line it credits and how much of it, in øre.
type PartialCreditLine struct {
	LineID    string
	AmountOre int64
}

// PartialCredit is a credit note IssuePartialCreditNoteTx made.
type PartialCredit struct {
	CreatedInvoice
	InvoiceNumber int
	AmountOre     int64
	// AppliedOre is what of it settled the faktura itself (an unpaid
	// faktura); the rest is credit owed to the member.
	AppliedOre int64
	// DeliverTo and DisplayName are where to email the credit note and whom
	// it is for; DeliverTo is empty for a payer with no address.
	DeliverTo   string
	DisplayName string
}

// IssuePartialCreditNoteTx makes, issues and books a credit note for part
// of a sent faktura on tx (BRY-749). Each requested line credits at most
// what is left of its faktura line; all lines together at most what is left
// of the faktura (the invoices_credit_within_total trigger enforces that
// too). The credit note is dated date and booked in that date's period,
// which must be open and not a reference year. When the faktura is still
// owed, the credit is applied to it in the same transaction.
//
// A refusal is a *CreditRefusal. Rendering and emailing the PDF stay the
// caller's, after the commit.
func IssuePartialCreditNoteTx(ctx context.Context, tx pgx.Tx, clubID, actorID, invoiceID string,
	req []PartialCreditLine, reason string, date time.Time) (*PartialCredit, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, creditRefusal(CreditCodeReasonRequired, "a reason is required")
	}
	if len([]rune(reason)) > creditReasonMaxLen {
		return nil, creditRefusal(CreditCodeReasonRequired, fmt.Sprintf("the reason is longer than %d characters", creditReasonMaxLen))
	}
	if len(req) == 0 {
		return nil, creditRefusal(CreditCodeNoLines, "choose at least one line and an amount")
	}

	ci, err := loadCreditableInvoice(ctx, tx, clubID, invoiceID, true)
	if err != nil {
		return nil, err
	}
	if ci.Refusal != nil {
		return nil, ci.Refusal
	}
	asked, sum, err := checkCreditRequest(ci, req)
	if err != nil {
		return nil, err
	}

	periodID, err := openCreditPeriodTx(ctx, tx, clubID, date)
	if err != nil {
		return nil, err
	}
	recipient, err := loadInvoiceRecipientTx(ctx, tx, clubID, invoiceID)
	if err != nil {
		return nil, err
	}
	draftLines, err := creditDraftLinesTx(ctx, tx, invoiceID, asked, reason)
	if err != nil {
		return nil, err
	}

	created, err := CreateInvoiceTx(ctx, tx, clubID, InvoiceDraft{
		UserID:                 recipient.userID,
		IssueDate:              date,
		DueDate:                date,
		FiscalPeriodID:         &periodID,
		RecipientKind:          recipient.recipientKind,
		RecipientOrgName:       recipient.orgName,
		RecipientOrgNumber:     recipient.orgNumber,
		RecipientOrgAddress:    recipient.orgAddress,
		RecipientContactPerson: recipient.contact,
		RecipientTheirRef:      recipient.theirRef,
		RecipientEmail:         recipient.email,
		RecipientID:            recipient.recipientID,
		MemberName:             recipient.memberName,
		MemberEmail:            recipient.memberEmail,
		Sent:                   true,
		Lines:                  draftLines,
	})
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE invoices SET credits_invoice_id = $3, credit_reason = $4 WHERE id = $1 AND club_id = $2`,
		created.ID, clubID, invoiceID, reason,
	); err != nil {
		if isConstraintViolation(err, "invoices_credit_within_total") {
			return nil, creditRefusal(CreditCodeOverRemaining, "the credit notes would credit more than the faktura's total")
		}
		return nil, fmt.Errorf("linking credit note %d: %w", created.Number, err)
	}
	var name *string
	if recipient.displayName != "" {
		name = &recipient.displayName
	}
	if _, err := bookInvoiceEntryTx(ctx, tx, clubID, periodID, created.ID, created.Number, created.Total,
		date.Format("2006-01-02"), name, actorID); err != nil {
		return nil, fmt.Errorf("booking credit note %d: %w", created.Number, err)
	}

	out := &PartialCredit{
		CreatedInvoice: *created,
		InvoiceNumber:  ci.Number,
		AmountOre:      sum,
		DeliverTo:      recipient.deliverTo,
		DisplayName:    recipient.displayName,
	}
	// A faktura still owed is settled in part by its own credit note, so the
	// member pays only the rest and the credit is never offered again.
	var owed bool
	if err := tx.QueryRow(ctx,
		`SELECT `+finance.OwedByMemberSQL("i")+` FROM invoices i WHERE i.id = $1`, invoiceID,
	).Scan(&owed); err != nil {
		return nil, fmt.Errorf("reading whether the faktura is owed: %w", err)
	}
	if owed && ci.AmountDueOre > 0 {
		out.AppliedOre = min(sum, ci.AmountDueOre)
		if err := insertCreditApplicationTx(ctx, tx, clubID, actorID, created.ID, invoiceID, out.AppliedOre); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// creditDraftLinesTx is the credit note's lines: each asked faktura line
// net of its exemptions, as a negative line of the asked amount that keeps
// the line's account, category and price item, in the faktura's line order.
func creditDraftLinesTx(ctx context.Context, tx pgx.Tx, invoiceID string, asked map[string]int64, reason string) ([]InvoiceDraftLine, error) {
	source, err := loadInvoiceLinesTx(ctx, tx, invoiceID)
	if err != nil {
		return nil, err
	}
	items, _ := foldExemptions(source)
	out := make([]InvoiceDraftLine, 0, len(asked))
	for _, l := range items {
		amount, ok := asked[l.id]
		if !ok {
			continue
		}
		dl := documentDraftLine(l, -amount, reason)
		id := l.id
		dl.CreditsLineID = &id
		out = append(out, dl)
	}
	return out, nil
}

// checkCreditRequest checks the requested lines against what is left of
// each line and of the faktura, read under its lock. It returns the amount
// per faktura line and their sum.
func checkCreditRequest(ci *CreditableInvoice, req []PartialCreditLine) (map[string]int64, int64, error) {
	byID := make(map[string]CreditableLine, len(ci.Lines))
	for _, l := range ci.Lines {
		byID[l.LineID] = l
	}
	asked := make(map[string]int64, len(req))
	var sum int64
	for _, r := range req {
		l, ok := byID[r.LineID]
		if !ok {
			return nil, 0, creditRefusal(CreditCodeBadLine, "a chosen line is not a creditable line of this faktura")
		}
		if _, dup := asked[r.LineID]; dup {
			return nil, 0, creditRefusal(CreditCodeBadLine, "a line is chosen twice")
		}
		if r.AmountOre <= 0 {
			return nil, 0, creditRefusal(CreditCodeBadLine, "each amount must be more than 0")
		}
		if r.AmountOre > l.RemainingOre {
			return nil, 0, creditRefusal(CreditCodeOverRemaining,
				fmt.Sprintf("%q has %s left to credit", l.Description, formatOre(l.RemainingOre)))
		}
		asked[r.LineID] = r.AmountOre
		sum += r.AmountOre
	}
	if sum > ci.RemainingOre {
		return nil, 0, creditRefusal(CreditCodeOverRemaining,
			fmt.Sprintf("the faktura has %s left to credit", formatOre(ci.RemainingOre)))
	}
	return asked, sum, nil
}

// openCreditPeriodTx is the period a credit note dated date books in: it
// may be created (a person's action), but must be open and not a
// reference year.
func openCreditPeriodTx(ctx context.Context, tx pgx.Tx, clubID string, date time.Time) (string, error) {
	periodID, status, err := resolvePeriodForDate(ctx, tx, clubID, date)
	if err != nil {
		return "", fmt.Errorf("resolving fiscal period: %w", err)
	}
	if status != "open" {
		return "", creditRefusal(CreditCodePeriodClosed,
			fmt.Sprintf("the fiscal year %d is closed; a credit note is dated today and needs an open year", date.Year()))
	}
	ref, err := periodIsReferenceIn(ctx, tx, clubID, periodID)
	if err != nil {
		return "", err
	}
	if ref {
		return "", creditRefusal(CreditCodeReferencePeriod, "the fiscal year is a reference year, which books only costs")
	}
	return periodID, nil
}

// CreditToApply is credit from one credit note to deduct from a faktura.
type CreditToApply struct {
	CreditNoteID     string
	CreditNoteNumber int
	AmountOre        int64
}

// PlanCreditApplicationsTx locks the named credit notes and works out how
// much of each to deduct from a new faktura of totalOre for userID: oldest
// credit note first, each up to what is left of it, until the faktura is
// covered. Every credit note must be usable credit of that member
// (finance.CreditUsableSQL) with something left, else a *CreditRefusal.
// The locks hold until tx ends, so the plan stays true for
// InsertCreditApplicationsTx on the same tx.
func PlanCreditApplicationsTx(ctx context.Context, tx pgx.Tx, clubID, userID string, creditNoteIDs []string, totalOre int64) ([]CreditToApply, error) {
	if len(creditNoteIDs) == 0 {
		return nil, nil
	}
	if userID == "" {
		return nil, creditRefusal(CreditCodeNotUsable, "credit can only be applied to a faktura for a member")
	}
	ids := slices.Clone(creditNoteIDs)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if err := lockInvoicesTx(ctx, tx, clubID, ids); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx,
		`SELECT cn.id::text, cn.invoice_number, `+finance.CreditAvailableOreSQL("cn")+`
		   FROM invoices cn
		  WHERE cn.club_id = $1 AND cn.id = ANY($2::uuid[]) AND cn.user_id = $3
		    AND `+finance.CreditUsableSQL("cn")+`
		  ORDER BY cn.invoice_number`,
		clubID, ids, userID)
	if err != nil {
		return nil, fmt.Errorf("reading credit notes: %w", err)
	}
	type usable struct {
		id        string
		number    int
		available int64
	}
	found, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (usable, error) {
		var u usable
		err := r.Scan(&u.id, &u.number, &u.available)
		return u, err
	})
	if err != nil {
		return nil, fmt.Errorf("reading credit notes: %w", err)
	}
	if len(found) != len(ids) {
		return nil, creditRefusal(CreditCodeNotUsable, "a chosen credit note is not unused credit of this member")
	}
	left := totalOre
	var plan []CreditToApply
	for _, u := range found {
		if u.available <= 0 {
			return nil, creditRefusal(CreditCodeNotUsable, fmt.Sprintf("credit note %d has no credit left", u.number))
		}
		if left <= 0 {
			break
		}
		amount := min(u.available, left)
		plan = append(plan, CreditToApply{CreditNoteID: u.id, CreditNoteNumber: u.number, AmountOre: amount})
		left -= amount
	}
	return plan, nil
}

// InsertCreditApplicationsTx records a plan from PlanCreditApplicationsTx
// against invoiceID on the same tx.
func InsertCreditApplicationsTx(ctx context.Context, tx pgx.Tx, clubID, actorID, invoiceID string, plan []CreditToApply) error {
	for _, p := range plan {
		if err := insertCreditApplicationTx(ctx, tx, clubID, actorID, p.CreditNoteID, invoiceID, p.AmountOre); err != nil {
			return err
		}
	}
	return nil
}

func insertCreditApplicationTx(ctx context.Context, tx pgx.Tx, clubID, actorID, creditNoteID, invoiceID string, amountOre int64) error {
	var actor *string
	if actorID != "" {
		actor = &actorID
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO invoice_credit_applications (club_id, credit_note_id, invoice_id, amount_ore, created_by)
		 VALUES ($1, $2, $3, $4, $5)`,
		clubID, creditNoteID, invoiceID, amountOre, actor,
	); err != nil {
		if isConstraintViolation(err, "invoice_credit_applications_within") {
			return creditRefusal(CreditCodeNotUsable, "the credit is used up or the faktura is covered already")
		}
		return fmt.Errorf("applying credit: %w", err)
	}
	return nil
}

// UsableCredit is a member's credit note with credit left to apply.
type UsableCredit struct {
	ID                   string    `json:"id"`
	Number               int       `json:"invoice_number"`
	IssueDate            time.Time `json:"issue_date"`
	CreditsInvoiceNumber int       `json:"credits_invoice_number"`
	Reason               string    `json:"reason"`
	AvailableOre         int64     `json:"available_ore"`
}

// ListUsableCredits lists a member's credit notes with credit left to apply
// to a new faktura, oldest first.
func (s *Service) ListUsableCredits(ctx context.Context, clubID, userID string) ([]UsableCredit, error) {
	rows, err := s.db.Query(ctx,
		`SELECT cn.id::text, cn.invoice_number, cn.issue_date,
		        (SELECT o.invoice_number FROM invoices o WHERE o.id = cn.credits_invoice_id),
		        COALESCE(cn.credit_reason, ''), `+finance.CreditAvailableOreSQL("cn")+`
		   FROM invoices cn
		  WHERE cn.club_id = $1 AND cn.user_id = $2 AND `+finance.CreditUsableSQL("cn")+`
		    AND `+finance.CreditAvailableOreSQL("cn")+` > 0
		  ORDER BY cn.invoice_number`,
		clubID, userID)
	if err != nil {
		return nil, fmt.Errorf("listing credit: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (UsableCredit, error) {
		var u UsableCredit
		err := r.Scan(&u.ID, &u.Number, &u.IssueDate, &u.CreditsInvoiceNumber, &u.Reason, &u.AvailableOre)
		return u, err
	})
}

// LoadAppliedCredits reads the credit applied to a faktura, oldest credit
// note first, as its PDF and email show it.
func LoadAppliedCredits(ctx context.Context, q dbtx, invoiceID string) ([]finance.AppliedCredit, error) {
	rows, err := q.Query(ctx,
		`SELECT cn.invoice_number, a.amount_ore
		   FROM invoice_credit_applications a
		   JOIN invoices cn ON cn.id = a.credit_note_id AND cn.status <> 'voided'
		  WHERE a.invoice_id = $1
		  ORDER BY cn.invoice_number`, invoiceID)
	if err != nil {
		return nil, fmt.Errorf("reading applied credit: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (finance.AppliedCredit, error) {
		var c finance.AppliedCredit
		var ore int64
		err := r.Scan(&c.CreditNoteNumber, &ore)
		c.Amount = oreToKr(ore)
		return c, err
	})
}

func isConstraintViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23514" && pgErr.ConstraintName == constraint
}

// PaidBackCredit is credit MarkCreditPaidBack closed.
type PaidBackCredit struct {
	Number    int
	AmountOre int64
}

// MarkCreditPaidBack records that the club paid a credit note's remaining
// credit back to the member from the bank (BRY-749): it stores when, by
// whom and how much, and the credit is never deducted again. It books
// nothing; the outgoing bank row is booked in Tildel (DR 1500 / CR bank).
// Only usable credit (finance.CreditUsableSQL) with something left can be
// closed; a refusal is a *CreditRefusal.
func (s *Service) MarkCreditPaidBack(ctx context.Context, clubID, actorID, creditNoteID string) (*PaidBackCredit, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := tx.QueryRow(ctx,
		`SELECT id FROM invoices WHERE id = $1 AND club_id = $2 FOR NO KEY UPDATE`, creditNoteID, clubID,
	).Scan(new(string)); err != nil {
		return nil, err
	}
	var (
		out      PaidBackCredit
		paidBack bool
		usable   bool
	)
	if err := tx.QueryRow(ctx,
		`SELECT cn.invoice_number, cn.credit_paid_back_at IS NOT NULL,
		        `+finance.CreditUsableSQL("cn")+`, `+finance.CreditAvailableOreSQL("cn")+`
		   FROM invoices cn WHERE cn.id = $1 AND cn.club_id = $2`,
		creditNoteID, clubID,
	).Scan(&out.Number, &paidBack, &usable, &out.AmountOre); err != nil {
		return nil, fmt.Errorf("reading credit note: %w", err)
	}
	switch {
	case paidBack:
		return nil, creditRefusal(CreditCodeAlreadyPaidBack, "the credit was marked as paid back before")
	case !usable:
		return nil, creditRefusal(CreditCodeNotUsable,
			"only credit owed to a member from a credit note made from a paid faktura can be paid back")
	case out.AmountOre <= 0:
		return nil, creditRefusal(CreditCodeNothingLeft, "the credit is used up")
	}
	if _, err := tx.Exec(ctx,
		`UPDATE invoices SET credit_paid_back_at = now(), credit_paid_back_by = $3, credit_paid_back_ore = $4
		  WHERE id = $1 AND club_id = $2`,
		creditNoteID, clubID, actorID, out.AmountOre,
	); err != nil {
		return nil, fmt.Errorf("marking credit paid back: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}
	return &out, nil
}
