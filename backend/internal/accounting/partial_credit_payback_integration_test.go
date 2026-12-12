package accounting

import (
	"context"
	"testing"

	"github.com/brygge-klubb/brygge/internal/testutil/fin"
)

// Review fixes on BRY-749. Synthetic data only.

// Paying the credit back closes it: it is no longer offered or deducted,
// and it is closed once.
func TestCreditPaidBackClosesCredit(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	member := f.club.NewMember(t, "member")
	paid := f.bookedFaktura(t, member, 375000, true)
	pc, err := f.issueCredit(t, paid.ID, 75000)
	if err != nil {
		t.Fatalf("issue credit: %v", err)
	}
	pb, err := f.svc.MarkCreditPaidBack(ctx, f.clubID, f.userID, pc.ID)
	if err != nil || pb.AmountOre != 75000 || pb.Number != pc.Number {
		t.Fatalf("paid back = %+v, %v; want 750 kr closed", pb, err)
	}
	var by *string
	var ore *int64
	if err := f.pool.QueryRow(ctx,
		`SELECT credit_paid_back_by::text, credit_paid_back_ore FROM invoices WHERE id = $1 AND credit_paid_back_at IS NOT NULL`, pc.ID,
	).Scan(&by, &ore); err != nil || by == nil || *by != f.userID || ore == nil || *ore != 75000 {
		t.Errorf("stored payback = %v %v, %v", by, ore, err)
	}
	if credit, _ := f.svc.ListUsableCredits(ctx, f.clubID, member.ID); len(credit) != 0 {
		t.Errorf("paid-back credit still offered: %+v", credit)
	}
	if _, err := f.svc.MarkCreditPaidBack(ctx, f.clubID, f.userID, pc.ID); creditRefusalCode(err) != CreditCodeAlreadyPaidBack {
		t.Errorf("second payback err = %v, want %s", err, CreditCodeAlreadyPaidBack)
	}
	next := f.club.NewInvoice(t, fin.InvoiceOpts{Member: &member, Cents: 400000})
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := PlanCreditApplicationsTx(ctx, tx, f.clubID, member.ID, []string{pc.ID}, next.TotalCents); creditRefusalCode(err) != CreditCodeNotUsable {
		t.Errorf("apply after payback err = %v, want %s", err, CreditCodeNotUsable)
	}
}

// A credit note linked by hand to a paid faktura (BRY-342) is not credit
// carried to another faktura, and cannot be marked as paid back.
func TestHandLinkedCreditNoteIsNotUsable(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	member := f.club.NewMember(t, "member")
	paid := f.bookedFaktura(t, member, 80000, true)
	cn := f.club.NewInvoice(t, fin.InvoiceOpts{Member: &member, Cents: -80000})
	if got, err := f.svc.BookInvoice(ctx, f.clubID, cn.ID, f.userID); err != nil || got != InvoiceBooked {
		t.Fatalf("book credit note = %q, %v", got, err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE invoices SET credits_invoice_id = $2 WHERE id = $1`, cn.ID, paid.ID); err != nil {
		t.Fatalf("link: %v", err)
	}
	if credit, _ := f.svc.ListUsableCredits(ctx, f.clubID, member.ID); len(credit) != 0 {
		t.Errorf("hand-linked credit note offered as credit: %+v", credit)
	}
	if _, err := f.svc.MarkCreditPaidBack(ctx, f.clubID, f.userID, cn.ID); creditRefusalCode(err) != CreditCodeNotUsable {
		t.Errorf("payback err = %v, want %s", err, CreditCodeNotUsable)
	}
}

// A card payment of a faktura with credit deducted is the net; refunding
// all of it divides over the net and books, instead of waiting in review.
func TestCardRefundOfNetPaidFakturaBooks(t *testing.T) {
	sf := newStripeFixture(t)
	f := &syncFixture{club: sf.club, pool: sf.club.Pool, svc: sf.svc, clubID: sf.club.ID,
		userID: sf.club.Treasurer.ID, periodID: sf.club.PeriodID}
	ctx := context.Background()
	member := f.club.NewMember(t, "member")
	old := f.bookedFaktura(t, member, 375000, true)
	pc, err := f.issueCredit(t, old.ID, 7500)
	if err != nil {
		t.Fatalf("issue credit: %v", err)
	}
	inv := f.club.NewInvoice(t, fin.InvoiceOpts{Member: &member, Lines: []fin.Line{
		{Category: "membership", Cents: 30000}, {Category: "slip_fee", Cents: 15000},
	}})
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	plan, err := PlanCreditApplicationsTx(ctx, tx, f.clubID, member.ID, []string{pc.ID}, inv.TotalCents)
	if err == nil {
		err = InsertCreditApplicationsTx(ctx, tx, f.clubID, f.userID, inv.ID, plan)
	}
	if err != nil {
		t.Fatalf("apply credit: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
	net := inv
	net.TotalCents = 37500
	sf.passBookedCharge(t, "txn_test_net_charge", net)
	sf.refundTxn("txn_test_net_refund", 300, 37500, "txn_test_net_charge", nil)
	sf.sync(t)
	res := sf.book(t)
	if res.RefundsBooked != 1 || len(res.Errors) != 0 || len(res.NeedsReview) != 0 {
		t.Fatalf("result = %+v, want the refund of the net booked", res)
	}
	docs := sf.refundDocs(t, sf.rowOf(t, "txn_test_net_refund"))
	if len(docs) != 1 || docs[0].amountOre != 37500 {
		t.Errorf("documents = %+v, want one 375 kr credit note", docs)
	}
}
