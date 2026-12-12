package accounting

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/brygge-klubb/brygge/internal/finance"
	"github.com/brygge-klubb/brygge/internal/testutil/fin"
)

// Partial credit notes and credit carried to the next faktura (BRY-749).
// Synthetic data only; the amounts follow the case the feature was built
// for (a member overpaid 750 kr on a 3750 kr slip faktura).

func (f *syncFixture) bookedFaktura(t *testing.T, member fin.Member, cents int64, paid bool) fin.Invoice {
	t.Helper()
	inv := f.club.NewInvoice(t, fin.InvoiceOpts{
		Member: &member,
		Paid:   paid,
		Lines:  []fin.Line{{Category: "slip_fee", Cents: cents}},
	})
	if got, err := f.svc.BookInvoice(context.Background(), f.clubID, inv.ID, f.userID); err != nil || got != InvoiceBooked {
		t.Fatalf("BookInvoice = %q, %v", got, err)
	}
	return inv
}

func (f *syncFixture) creditDate() time.Time {
	return time.Date(f.club.Year, 8, 1, 0, 0, 0, 0, time.UTC)
}

// issueCredit makes a credit note for amountOre of the faktura's only line.
func (f *syncFixture) issueCredit(t *testing.T, invoiceID string, amountOre int64) (*PartialCredit, error) {
	t.Helper()
	ctx := context.Background()
	ci, err := f.svc.LoadCreditableInvoice(ctx, f.clubID, invoiceID)
	if err != nil {
		t.Fatalf("LoadCreditableInvoice: %v", err)
	}
	if len(ci.Lines) != 1 {
		t.Fatalf("creditable lines = %d, want 1", len(ci.Lines))
	}
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	pc, err := IssuePartialCreditNoteTx(ctx, tx, f.clubID, f.userID, invoiceID,
		[]PartialCreditLine{{LineID: ci.Lines[0].LineID, AmountOre: amountOre}}, "Feil pris", f.creditDate())
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return pc, nil
}

func creditRefusalCode(err error) string {
	var r *CreditRefusal
	if errors.As(err, &r) {
		return r.Code
	}
	return ""
}

func (f *syncFixture) amountDueOre(t *testing.T, invoiceID string) int64 {
	t.Helper()
	var due int64
	if err := f.pool.QueryRow(context.Background(),
		`SELECT `+finance.AmountDueOreSQL("i")+` FROM invoices i WHERE i.id = $1`, invoiceID,
	).Scan(&due); err != nil {
		t.Fatalf("amount due: %v", err)
	}
	return due
}

func (f *syncFixture) owed(t *testing.T, invoiceID string) bool {
	t.Helper()
	var owed bool
	if err := f.pool.QueryRow(context.Background(),
		`SELECT `+finance.OwedByMemberSQL("i")+` FROM invoices i WHERE i.id = $1`, invoiceID,
	).Scan(&owed); err != nil {
		t.Fatalf("owed: %v", err)
	}
	return owed
}

// The case: a paid 3750 kr faktura is credited 750 kr; the credit note
// books DR revenue / CR 1500, is owed to the member, and is deducted from
// the member's next faktura, which books its full revenue and asks for the
// net.
func TestPartialCreditOfPaidFakturaCarriesToNextFaktura(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	member := f.club.NewMember(t, "member")
	summer := f.bookedFaktura(t, member, 375000, true)

	pc, err := f.issueCredit(t, summer.ID, 75000)
	if err != nil {
		t.Fatalf("issue credit: %v", err)
	}
	if pc.AmountOre != 75000 || pc.AppliedOre != 0 || pc.InvoiceNumber != summer.Number {
		t.Errorf("credit note = %+v, want 750 kr owed to the member for faktura %d", pc, summer.Number)
	}
	if pc.Number <= summer.Number {
		t.Errorf("credit note number %d, want the next number in the faktura series", pc.Number)
	}
	var total float64
	var credits *string
	var reason *string
	if err := f.pool.QueryRow(ctx,
		`SELECT total_amount, credits_invoice_id::text, credit_reason FROM invoices WHERE id = $1`, pc.ID,
	).Scan(&total, &credits, &reason); err != nil {
		t.Fatalf("load credit note: %v", err)
	}
	if total != -750 || credits == nil || *credits != summer.ID || reason == nil || *reason != "Feil pris" {
		t.Errorf("credit note row = %v %v %v", total, credits, reason)
	}
	if lines := f.entryLines(t, pc.ID); lines["3120"] != [2]float64{750, 0} || lines["1500"] != [2]float64{0, 750} {
		t.Errorf("credit note booking = %v, want DR 3120 750 / CR 1500 750", lines)
	}

	credit, err := f.svc.ListUsableCredits(ctx, f.clubID, member.ID)
	if err != nil || len(credit) != 1 || credit[0].AvailableOre != 75000 || credit[0].CreditsInvoiceNumber != summer.Number {
		t.Fatalf("usable credit = %+v, %v; want 750 kr from faktura %d", credit, err, summer.Number)
	}
	if again, err := f.svc.LoadCreditableInvoice(ctx, f.clubID, summer.ID); err != nil || again.RemainingOre != 300000 ||
		again.Lines[0].CreditedOre != 75000 || again.Lines[0].RemainingOre != 300000 {
		t.Errorf("creditable after = %+v, %v; want 3000 kr left", again, err)
	}

	// The next faktura: 4000 kr, with the credit deducted.
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	plan, err := PlanCreditApplicationsTx(ctx, tx, f.clubID, member.ID, []string{pc.ID}, 400000)
	if err != nil || len(plan) != 1 || plan[0].AmountOre != 75000 {
		t.Fatalf("plan = %+v, %v; want 750 kr", plan, err)
	}
	memberID := member.ID
	next, err := CreateInvoiceTx(ctx, tx, f.clubID, InvoiceDraft{
		UserID: &memberID, IssueDate: f.creditDate(), DueDate: f.creditDate().AddDate(0, 0, 21), Sent: true,
		Lines: []InvoiceDraftLine{{Description: "Plassleie", Quantity: 1, UnitPrice: 4000, Category: strPtr("slip_fee")}},
	})
	if err != nil {
		t.Fatalf("CreateInvoiceTx: %v", err)
	}
	if err := InsertCreditApplicationsTx(ctx, tx, f.clubID, f.userID, next.ID, plan); err != nil {
		t.Fatalf("InsertCreditApplicationsTx: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if due := f.amountDueOre(t, next.ID); due != 325000 {
		t.Errorf("amount due = %d øre, want 325000", due)
	}
	if !f.owed(t, next.ID) {
		t.Error("the next faktura is not owed before it is paid")
	}
	if credit, _ := f.svc.ListUsableCredits(ctx, f.clubID, member.ID); len(credit) != 0 {
		t.Errorf("credit still offered after it was used: %+v", credit)
	}
	if got, err := f.svc.BookInvoice(ctx, f.clubID, next.ID, f.userID); err != nil || got != InvoiceBooked {
		t.Fatalf("BookInvoice next = %q, %v", got, err)
	}
	if lines := f.entryLines(t, next.ID); lines["1500"] != [2]float64{4000, 0} || lines["3120"] != [2]float64{0, 4000} {
		t.Errorf("next faktura booking = %v, want its full revenue DR 1500 4000 / CR 3120 4000", lines)
	}
	applied, err := LoadAppliedCredits(ctx, f.pool, next.ID)
	if err != nil || len(applied) != 1 || applied[0].CreditNoteNumber != pc.Number || applied[0].Amount != 750 {
		t.Errorf("applied credit = %+v, %v", applied, err)
	}

	// The payment of the net settles it, and is recorded for the net.
	if err := linkInvoicePaymentIn(ctx, f.pool, f.clubID, next.ID, f.creditDate()); err != nil {
		t.Fatalf("link payment: %v", err)
	}
	var paid float64
	if err := f.pool.QueryRow(ctx,
		`SELECT p.amount FROM invoices i JOIN payments p ON p.id = i.payment_id WHERE i.id = $1`, next.ID,
	).Scan(&paid); err != nil || paid != 3250 {
		t.Errorf("payment amount = %v, %v; want 3250", paid, err)
	}
	if f.owed(t, next.ID) {
		t.Error("the next faktura is still owed after its net was paid")
	}
}

// A faktura whose total credit covers it needs no payment.
func TestAppliedCreditCoveringFakturaSettlesIt(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	member := f.club.NewMember(t, "member")
	paid := f.bookedFaktura(t, member, 375000, true)
	pc, err := f.issueCredit(t, paid.ID, 75000)
	if err != nil {
		t.Fatalf("issue credit: %v", err)
	}
	small := f.club.NewInvoice(t, fin.InvoiceOpts{Member: &member, Cents: 50000})
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	plan, err := PlanCreditApplicationsTx(ctx, tx, f.clubID, member.ID, []string{pc.ID}, 50000)
	if err != nil || len(plan) != 1 || plan[0].AmountOre != 50000 {
		t.Fatalf("plan = %+v, %v; want 500 kr (the faktura total)", plan, err)
	}
	if err := InsertCreditApplicationsTx(ctx, tx, f.clubID, f.userID, small.ID, plan); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if f.owed(t, small.ID) {
		t.Error("a faktura covered by credit is still owed")
	}
	credit, _ := f.svc.ListUsableCredits(ctx, f.clubID, member.ID)
	if len(credit) != 1 || credit[0].AvailableOre != 25000 {
		t.Errorf("usable credit = %+v, want 250 kr left", credit)
	}
}

// A credit note from an unpaid faktura reduces what is due on it, and is
// never offered as credit for another faktura.
func TestPartialCreditOfUnpaidFakturaReducesIt(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	member := f.club.NewMember(t, "member")
	open := f.bookedFaktura(t, member, 375000, false)

	pc, err := f.issueCredit(t, open.ID, 75000)
	if err != nil {
		t.Fatalf("issue credit: %v", err)
	}
	if pc.AppliedOre != 75000 {
		t.Errorf("applied to the faktura = %d, want 75000", pc.AppliedOre)
	}
	if due := f.amountDueOre(t, open.ID); due != 300000 {
		t.Errorf("amount due = %d, want 300000", due)
	}
	if !f.owed(t, open.ID) {
		t.Error("the rest of the faktura is not owed")
	}
	if credit, _ := f.svc.ListUsableCredits(ctx, f.clubID, member.ID); len(credit) != 0 {
		t.Errorf("credit of an unpaid faktura offered for another: %+v", credit)
	}
	// Crediting the rest settles the faktura.
	if _, err := f.issueCredit(t, open.ID, 300000); err != nil {
		t.Fatalf("credit the rest: %v", err)
	}
	if f.owed(t, open.ID) {
		t.Error("a faktura credited in full is still owed")
	}
}

// What credit notes credit can never pass the faktura total: the issue
// path refuses it, and so does the database for any other writer.
func TestCreditNotesNeverExceedFakturaTotal(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	member := f.club.NewMember(t, "member")
	inv := f.bookedFaktura(t, member, 375000, true)

	if _, err := f.issueCredit(t, inv.ID, 375001); creditRefusalCode(err) != CreditCodeOverRemaining {
		t.Fatalf("over-credit err = %v, want %s", err, CreditCodeOverRemaining)
	}
	if _, err := f.issueCredit(t, inv.ID, 300000); err != nil {
		t.Fatalf("issue 3000: %v", err)
	}
	if _, err := f.issueCredit(t, inv.ID, 75001); creditRefusalCode(err) != CreditCodeOverRemaining {
		t.Fatalf("second over-credit err = %v, want %s", err, CreditCodeOverRemaining)
	}

	// Another writer linking one more credit note is refused by the trigger.
	other := f.club.NewInvoice(t, fin.InvoiceOpts{Member: &member, Cents: -100000})
	_, err := f.pool.Exec(ctx, `UPDATE invoices SET credits_invoice_id = $2 WHERE id = $1`, other.ID, inv.ID)
	if !isConstraintViolation(err, "invoices_credit_within_total") {
		t.Fatalf("trigger err = %v, want invoices_credit_within_total", err)
	}
	// Exactly the rest is allowed.
	rest := f.club.NewInvoice(t, fin.InvoiceOpts{Member: &member, Cents: -75000})
	if _, err := f.pool.Exec(ctx, `UPDATE invoices SET credits_invoice_id = $2 WHERE id = $1`, rest.ID, inv.ID); err != nil {
		t.Fatalf("linking the exact rest: %v", err)
	}
	if ci, _ := f.svc.LoadCreditableInvoice(ctx, f.clubID, inv.ID); ci.Refusal == nil || ci.Refusal.Code != CreditCodeNothingLeft {
		t.Errorf("refusal = %+v, want %s", ci.Refusal, CreditCodeNothingLeft)
	}
}

// Credit is used once: a second faktura cannot take what the first took.
func TestCreditIsAppliedOnce(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	member := f.club.NewMember(t, "member")
	inv := f.bookedFaktura(t, member, 375000, true)
	pc, err := f.issueCredit(t, inv.ID, 75000)
	if err != nil {
		t.Fatalf("issue credit: %v", err)
	}
	apply := func(target fin.Invoice) error {
		tx, err := f.pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		plan, err := PlanCreditApplicationsTx(ctx, tx, f.clubID, member.ID, []string{pc.ID}, target.TotalCents)
		if err != nil {
			return err
		}
		if err := InsertCreditApplicationsTx(ctx, tx, f.clubID, f.userID, target.ID, plan); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	first := f.club.NewInvoice(t, fin.InvoiceOpts{Member: &member, Cents: 400000})
	second := f.club.NewInvoice(t, fin.InvoiceOpts{Member: &member, Cents: 400000})
	if err := apply(first); err != nil {
		t.Fatalf("first apply: %v", err)
	}
	if err := apply(second); creditRefusalCode(err) != CreditCodeNotUsable {
		t.Fatalf("second apply err = %v, want %s", err, CreditCodeNotUsable)
	}
	// Another member cannot use it either.
	stranger := f.club.NewMember(t, "member")
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := PlanCreditApplicationsTx(ctx, tx, f.clubID, stranger.ID, []string{pc.ID}, 100000); creditRefusalCode(err) != CreditCodeNotUsable {
		t.Fatalf("stranger apply err = %v, want %s", err, CreditCodeNotUsable)
	}
}

// A credit note dates in an open fiscal year; a closed one refuses it.
func TestPartialCreditRefusedInClosedYear(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	member := f.club.NewMember(t, "member")
	inv := f.bookedFaktura(t, member, 375000, true)
	if _, err := f.pool.Exec(ctx, `UPDATE fiscal_periods SET status = 'closed' WHERE id = $1`, f.periodID); err != nil {
		t.Fatalf("close period: %v", err)
	}
	if _, err := f.issueCredit(t, inv.ID, 75000); creditRefusalCode(err) != CreditCodePeriodClosed {
		t.Fatalf("err = %v, want %s", err, CreditCodePeriodClosed)
	}
	var n int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM invoices WHERE credits_invoice_id = $1`, inv.ID).Scan(&n); err != nil || n != 0 {
		t.Errorf("credit notes after a refusal = %d, %v; want none", n, err)
	}
}

// An unsent or imported faktura is never credited this way.
func TestPartialCreditRefusesUnsentAndImported(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	draft := f.club.NewInvoice(t, fin.InvoiceOpts{Unsent: true, Cents: 375000})
	if ci, err := f.svc.LoadCreditableInvoice(ctx, f.clubID, draft.ID); err != nil || ci.Refusal == nil || ci.Refusal.Code != CreditCodeNotIssued {
		t.Errorf("draft refusal = %+v, %v", ci, err)
	}
	imported := f.club.NewInvoice(t, fin.InvoiceOpts{Imported: true, Cents: 375000})
	if ci, err := f.svc.LoadCreditableInvoice(ctx, f.clubID, imported.ID); err != nil || ci.Refusal == nil || ci.Refusal.Code != CreditCodeImported {
		t.Errorf("imported refusal = %+v, %v", ci, err)
	}
	unbooked := f.club.NewInvoice(t, fin.InvoiceOpts{Cents: 375000})
	if ci, err := f.svc.LoadCreditableInvoice(ctx, f.clubID, unbooked.ID); err != nil || ci.Refusal == nil || ci.Refusal.Code != CreditCodeNotBooked {
		t.Errorf("unbooked refusal = %+v, %v", ci, err)
	}
}
