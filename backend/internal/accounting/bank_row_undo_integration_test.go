package accounting

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/brygge-klubb/brygge/internal/testutil"
	"github.com/brygge-klubb/brygge/internal/testutil/fin"
)

// «Angre bilag» (BRY-735, ACC-22): the undo of a booked bank row reverses
// its bilag (the original stays, voided, with a reversal), puts the row back
// in Tildel, releases what the booking carried, and refuses what it must
// not break. All data is synthetic.

func undoExec(t *testing.T, c *fin.Club, sql string, args ...any) {
	t.Helper()
	if _, err := c.Pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}

// undoSupplierInvoice seeds a supplier and a supplier invoice linked to the
// entry and row, as a confirmed match leaves it (BRY-731).
func undoSupplierInvoice(t *testing.T, c *fin.Club, entryID, rowID string, amount float64) string {
	t.Helper()
	ctx := context.Background()
	var supplierID, id string
	if err := c.Pool.QueryRow(ctx,
		`INSERT INTO suppliers (club_id, name, account_code) VALUES ($1, 'Synthetic Supplies AS', '6600') RETURNING id`,
		c.ID).Scan(&supplierID); err != nil {
		t.Fatalf("supplier: %v", err)
	}
	if err := c.Pool.QueryRow(ctx,
		`INSERT INTO supplier_invoices (club_id, supplier_id, invoice_number, invoice_date, due_date, amount,
		                                pdf_key, pdf_filename, pdf_size, pdf_sha256,
		                                journal_entry_id, bank_import_row_id, booked_at, booked_by)
		 VALUES ($1, $2, 'SYN-1001', make_date($3, 8, 20), make_date($3, 9, 3), $4,
		         'clubs/synthetic/supplier-invoices/syn.pdf', 'syn.pdf', 1234, $5, $6, $7, now(), $8)
		 RETURNING id`,
		c.ID, supplierID, c.Year, amount, testutil.RandomHex(32), entryID, rowID, c.Treasurer.ID,
	).Scan(&id); err != nil {
		t.Fatalf("supplier invoice: %v", err)
	}
	return id
}

type undoEntryState struct {
	status    string
	reversals int
}

func readUndoEntry(t *testing.T, c *fin.Club, entryID string) undoEntryState {
	t.Helper()
	var s undoEntryState
	if err := c.Pool.QueryRow(context.Background(),
		`SELECT status::text,
		        (SELECT count(*) FROM journal_entries r WHERE r.reverses_entry_id = je.id AND r.status = 'posted')
		   FROM journal_entries je WHERE je.id = $1`, entryID,
	).Scan(&s.status, &s.reversals); err != nil {
		t.Fatalf("read entry %s: %v", entryID, err)
	}
	return s
}

func inTildel(t *testing.T, svc *Service, c *fin.Club, rowID string) bool {
	t.Helper()
	rows, err := svc.ListUnmatchedBankRows(context.Background(), c.ID, "", "", 0, 200, 0)
	if err != nil {
		t.Fatalf("Tildel: %v", err)
	}
	return slices.ContainsFunc(rows, func(r BankRowSummary) bool { return r.ID == rowID })
}

// The concrete case: an outgoing supplier payment was booked as the outgoing
// side of a refund pair (bilag DR 1500 / CR 1920, its incoming row DR 1920 /
// CR 1500), and the supplier invoice was then linked to that bilag. Undoing
// the outgoing row reverses both bilag of the pair, puts the outgoing row
// back in Tildel, sends the incoming row back to the Refusjoner list and
// lets the supplier invoice be matched again, PDF kept.
func TestUndoRefundPairReleasesBothRowsAndTheSupplierInvoice(t *testing.T) {
	svc, c := newStickyClub(t)
	ctx := context.Background()
	imp := c.NewBankImport(t)
	in := c.NewBankRow(t, imp, fin.BankRowOpts{Date: day(c.Year, 9, 1), Cents: 45000, Description: "Synthetic double payment"})
	out := c.NewBankRow(t, imp, fin.BankRowOpts{Date: day(c.Year, 9, 2), Cents: -45000, Description: "Synthetic Supplies AS"})
	if err := svc.DismissBankRow(ctx, c.ID, c.Treasurer.ID, in, "double_payment"); err != nil {
		t.Fatalf("dismiss: %v", err)
	}
	inEntry, outEntry, err := svc.PairRefund(ctx, c.ID, c.Treasurer.ID, in, out)
	if err != nil {
		t.Fatalf("PairRefund: %v", err)
	}
	supplierInv := undoSupplierInvoice(t, c, outEntry, out, 450)

	preview, err := svc.PreviewUnassignBankRow(ctx, c.ID, c.Treasurer.ID, out)
	if err != nil || preview.RefusalCode != "" {
		t.Fatalf("preview = %+v, %v; want no refusal", preview, err)
	}
	if len(preview.Entries) != 2 || len(preview.Rows) != 2 || len(preview.SupplierInvoices) != 1 ||
		preview.SupplierInvoices[0].Supplier != "Synthetic Supplies AS" {
		t.Fatalf("preview = %+v; want both bilag, both rows and the supplier invoice", preview)
	}
	// The preview writes nothing.
	if s := readUndoEntry(t, c, outEntry); s.status != "posted" || s.reversals != 0 {
		t.Fatalf("after the preview the bilag is %+v, want posted and unreversed", s)
	}

	res, err := svc.UnassignBankRowReported(ctx, c.ID, c.Treasurer.ID, out)
	if err != nil {
		t.Fatalf("undo: %v", err)
	}
	if !slices.Equal(res.SiblingRowIDs, []string{in}) {
		t.Errorf("siblings = %v, want the pair's incoming row", res.SiblingRowIDs)
	}
	for _, e := range []string{inEntry, outEntry} {
		if s := readUndoEntry(t, c, e); s.status != "voided" || s.reversals != 1 {
			t.Errorf("bilag %s = %+v, want voided with one posted reversal", e, s)
		}
	}
	for _, r := range []string{in, out} {
		st := readTransferRow(t, c, r)
		if st.entry != "" || st.ref || st.autoMatched || !st.declined {
			t.Errorf("row %s = %+v, want unbooked, unpaired and declined", r, st)
		}
	}
	if !readTransferRow(t, c, in).dismissed {
		t.Error("the incoming row lost its dismissal")
	}
	if !inTildel(t, svc, c, out) {
		t.Error("the outgoing row is not back in Tildel")
	}
	pending, err := svc.ListPendingRefunds(ctx, c.ID)
	if err != nil {
		t.Fatalf("pending refunds: %v", err)
	}
	if !slices.ContainsFunc(pending, func(p RefundPendingRow) bool { return p.ID == in }) {
		t.Error("the incoming row is not back on the Refusjoner list")
	}
	var entry, row *string
	var bookedAt *time.Time
	var pdf string
	if err := c.Pool.QueryRow(ctx,
		`SELECT journal_entry_id::text, bank_import_row_id::text, booked_at, pdf_key FROM supplier_invoices WHERE id = $1`,
		supplierInv).Scan(&entry, &row, &bookedAt, &pdf); err != nil {
		t.Fatalf("supplier invoice: %v", err)
	}
	if entry != nil || row != nil || bookedAt != nil || pdf == "" {
		t.Errorf("supplier invoice = entry %v row %v booked %v pdf %q; want unbooked with its PDF", entry, row, bookedAt, pdf)
	}

	// The released row books again from Tildel, here to the supplier's cost
	// account, and the person's booking lifts the decline.
	if _, err := svc.AssignBankRowToAccount(ctx, c.ID, c.Treasurer.ID, out, "6600", "expense", "Synthetic Supplies AS faktura SYN-1001"); err != nil {
		t.Fatalf("book again: %v", err)
	}
}

// A posted bilag in a closed year is refused with its own code and Norwegian
// text (it still matches ErrPeriodClosed), and nothing changes; the preview
// reports the same refusal.
func TestUndoRefusedInClosedYear(t *testing.T) {
	svc, c := newStickyClub(t)
	ctx := context.Background()
	row := c.NewBankRow(t, c.NewBankImport(t), fin.BankRowOpts{Date: day(c.Year, 5, 2), Cents: -12000})
	entry, err := svc.AssignBankRowToAccount(ctx, c.ID, c.Treasurer.ID, row, "6600", "expense", "Synthetic cost")
	if err != nil {
		t.Fatalf("book: %v", err)
	}
	undoExec(t, c, `UPDATE fiscal_periods SET status = 'closed' WHERE id = $1`, c.PeriodID)

	preview, err := svc.PreviewUnassignBankRow(ctx, c.ID, c.Treasurer.ID, row)
	if err != nil || preview.RefusalCode != BankUndoPeriodClosed || preview.Refusal == "" {
		t.Fatalf("preview = %+v, %v; want period_closed", preview, err)
	}
	_, err = svc.UnassignBankRowReported(ctx, c.ID, c.Treasurer.ID, row)
	var refusal *BankUndoRefusal
	if !errors.As(err, &refusal) || refusal.Code != BankUndoPeriodClosed || !errors.Is(err, ErrPeriodClosed) {
		t.Fatalf("undo err = %v, want a period_closed refusal matching ErrPeriodClosed", err)
	}
	if s := readUndoEntry(t, c, entry); s.status != "posted" || s.reversals != 0 {
		t.Errorf("bilag = %+v, want untouched", s)
	}
	if st := readTransferRow(t, c, row); st.entry != entry || st.declined {
		t.Errorf("row = %+v, want still booked and not declined", st)
	}
}

// A faktura paid from the bank goes back to unpaid; one with a credit note
// is not reopened (the credit would be owed for a faktura nobody paid).
func TestUndoReopensFakturaAndRefusesUnderCreditNote(t *testing.T) {
	svc, c := newStickyClub(t)
	ctx := context.Background()
	imp := c.NewBankImport(t)

	inv := c.NewInvoice(t, fin.InvoiceOpts{Cents: 75000})
	row := c.NewBankRow(t, imp, fin.BankRowOpts{Date: day(c.Year, 4, 2), Cents: 75000, KID: inv.KID})
	if _, err := svc.AssignBankRowToInvoice(ctx, c.ID, c.Treasurer.ID, row, inv.ID); err != nil {
		t.Fatalf("assign: %v", err)
	}
	res, err := svc.UnassignBankRowReported(ctx, c.ID, c.Treasurer.ID, row)
	if err != nil {
		t.Fatalf("undo: %v", err)
	}
	if len(res.Fakturas) != 1 || res.Fakturas[0].InvoiceNumber != inv.Number {
		t.Errorf("fakturas = %+v, want faktura %d", res.Fakturas, inv.Number)
	}
	var paid bool
	if err := c.Pool.QueryRow(ctx, `SELECT payment_id IS NOT NULL FROM invoices WHERE id = $1`, inv.ID).Scan(&paid); err != nil {
		t.Fatalf("faktura: %v", err)
	}
	if paid {
		t.Error("the faktura still reads as paid")
	}

	credited := c.NewInvoice(t, fin.InvoiceOpts{Cents: 60000})
	row2 := c.NewBankRow(t, imp, fin.BankRowOpts{Date: day(c.Year, 4, 3), Cents: 60000, KID: credited.KID})
	entry2, err := svc.AssignBankRowToInvoice(ctx, c.ID, c.Treasurer.ID, row2, credited.ID)
	if err != nil {
		t.Fatalf("assign: %v", err)
	}
	cn := c.NewInvoice(t, fin.InvoiceOpts{Cents: -10000, Member: &fin.Member{ID: credited.MemberID}})
	undoExec(t, c, `UPDATE invoices SET credits_invoice_id = $1 WHERE id = $2`, credited.ID, cn.ID)

	_, err = svc.UnassignBankRowReported(ctx, c.ID, c.Treasurer.ID, row2)
	var refusal *BankUndoRefusal
	if !errors.As(err, &refusal) || refusal.Code != BankUndoFakturaCredit {
		t.Fatalf("undo err = %v, want faktura_credit", err)
	}
	if s := readUndoEntry(t, c, entry2); s.status != "posted" || s.reversals != 0 {
		t.Errorf("bilag = %+v, want untouched", s)
	}
}

// A payment a power billing round counts as cost is not undone: the round
// would count a payment whose booking is gone (ACC-18).
func TestUndoRefusedForPowerRoundRow(t *testing.T) {
	svc, c := newStickyClub(t)
	ctx := context.Background()
	row := c.NewBankRow(t, c.NewBankImport(t), fin.BankRowOpts{Date: day(c.Year, 3, 5), Cents: -250000})
	if _, err := svc.AssignBankRowToAccount(ctx, c.ID, c.Treasurer.ID, row, "6300", "expense", "Synthetic power"); err != nil {
		t.Fatalf("book: %v", err)
	}
	var round string
	if err := c.Pool.QueryRow(ctx,
		`INSERT INTO power_billing_rounds (club_id, period_start, period_end, created_by)
		 VALUES ($1, make_date($2, 1, 1), make_date($2, 3, 31), $3) RETURNING id`,
		c.ID, c.Year, c.Treasurer.ID).Scan(&round); err != nil {
		t.Fatalf("round: %v", err)
	}
	undoExec(t, c, `INSERT INTO power_billing_round_bank_rows (round_id, bank_row_id, club_id, amount) VALUES ($1, $2, $3, 2500)`,
		round, row, c.ID)
	_, err := svc.UnassignBankRowReported(ctx, c.ID, c.Treasurer.ID, row)
	var refusal *BankUndoRefusal
	if !errors.As(err, &refusal) || refusal.Code != BankUndoPowerRound {
		t.Fatalf("undo err = %v, want power_round", err)
	}
}

// The undo is a person's: the automatic booking run leaves the row alone
// afterwards, so it is not booked again the same way.
func TestUndoDeclinesRowForAutomaticBooking(t *testing.T) {
	f := newSlotFixture(t)
	ctx := context.Background()
	f.autoOn(t)
	row, inv := f.kidRow(t, day(f.club.Year, 6, 1), 30000)
	if res := f.runAuto(t, nil); res.KIDMatched != 1 {
		t.Fatalf("first run matched %d KID rows, want 1", res.KIDMatched)
	}
	if _, err := f.svc.UnassignBankRowReported(ctx, f.club.ID, f.club.Treasurer.ID, row); err != nil {
		t.Fatalf("undo: %v", err)
	}
	f.runAuto(t, nil)
	if f.bankRowEntry(t, row) != "" {
		t.Fatal("the automatic run booked the undone row again")
	}
	if !declinedBank(t, f.club, row) {
		t.Error("the undone row is not declined")
	}
	var paid bool
	if err := f.club.Pool.QueryRow(ctx, `SELECT payment_id IS NOT NULL FROM invoices WHERE id = $1`, inv.ID).Scan(&paid); err != nil {
		t.Fatalf("faktura: %v", err)
	}
	if paid {
		t.Error("the faktura is paid again")
	}
}

// A join faktura's bank payment granted the membership; reopening it would
// leave a member who has not paid, so the undo is refused (also in the
// preview) and nothing changes.
func TestUndoRefusedForMembershipJoinFaktura(t *testing.T) {
	svc, c := newStickyClub(t)
	ctx := context.Background()
	inv := c.NewInvoice(t, fin.InvoiceOpts{Cents: 50000})
	undoExec(t, c, `UPDATE invoices SET purpose = 'membership_join' WHERE id = $1`, inv.ID)
	row := c.NewBankRow(t, c.NewBankImport(t), fin.BankRowOpts{Date: day(c.Year, 4, 2), Cents: 50000, KID: inv.KID})
	entry, err := svc.AssignBankRowToInvoice(ctx, c.ID, c.Treasurer.ID, row, inv.ID)
	if err != nil {
		t.Fatalf("assign: %v", err)
	}
	preview, err := svc.PreviewUnassignBankRow(ctx, c.ID, c.Treasurer.ID, row)
	if err != nil || preview.RefusalCode != BankUndoMembershipJoin {
		t.Fatalf("preview = %+v, %v; want faktura_membership", preview, err)
	}
	_, err = svc.UnassignBankRowReported(ctx, c.ID, c.Treasurer.ID, row)
	var refusal *BankUndoRefusal
	if !errors.As(err, &refusal) || refusal.Code != BankUndoMembershipJoin {
		t.Fatalf("undo err = %v, want faktura_membership", err)
	}
	if s := readUndoEntry(t, c, entry); s.status != "posted" || s.reversals != 0 {
		t.Errorf("bilag = %+v, want untouched", s)
	}
}

// A bilag already voided (before the ledger refused bank-linked voids) is
// not reversed again and not reported as reversed; the row is released.
func TestUndoOfAlreadyVoidedBilagReleasesTheRow(t *testing.T) {
	svc, c := newStickyClub(t)
	ctx := context.Background()
	row := c.NewBankRow(t, c.NewBankImport(t), fin.BankRowOpts{Date: day(c.Year, 5, 2), Cents: -8000})
	entry, err := svc.AssignBankRowToAccount(ctx, c.ID, c.Treasurer.ID, row, "6600", "expense", "Synthetic cost")
	if err != nil {
		t.Fatalf("book: %v", err)
	}
	undoExec(t, c, `UPDATE journal_entries SET status = 'voided', voided_at = now() WHERE id = $1`, entry)
	res, err := svc.UnassignBankRowReported(ctx, c.ID, c.Treasurer.ID, row)
	if err != nil {
		t.Fatalf("undo: %v", err)
	}
	if len(res.Entries) != 1 || res.Entries[0].Status != "voided" {
		t.Errorf("entries = %+v, want the one bilag reported as voided", res.Entries)
	}
	if s := readUndoEntry(t, c, entry); s.reversals != 0 {
		t.Errorf("an already voided bilag got %d reversals", s.reversals)
	}
	if st := readTransferRow(t, c, row); st.entry != "" {
		t.Errorf("row still booked: %+v", st)
	}
}
