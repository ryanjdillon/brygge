package supplierinvoice

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog"

	"github.com/brygge-klubb/brygge/internal/accounting"
	"github.com/brygge-klubb/brygge/internal/testutil/fin"
)

func day(s string) time.Time {
	d, err := time.Parse(DateLayout, s)
	if err != nil {
		panic(err)
	}
	return d
}

// completeInvoice stores an invoice and enters its fields by hand.
func completeInvoice(t *testing.T, c *fin.Club, sha, supplierID, number, invDate, due string, amount float64, kid string) Invoice {
	t.Helper()
	inv, err := upload(t, c, sha, "")
	must(t, err)
	inv, err = update(t, c, inv.ID, InvoiceInput{
		SupplierID: supplierID, InvoiceNumber: number, InvoiceDate: invDate, DueDate: due, Amount: &amount, KID: kid,
		PeriodFrom: "2026-02-01", PeriodTo: "2026-02-28",
	})
	must(t, err)
	return inv
}

func confirm(t *testing.T, c *fin.Club, invoiceID, rowID string) (ConfirmResult, error) {
	t.Helper()
	var res ConfirmResult
	err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) (err error) {
		res, err = Confirm(ctx, tx, c.ID, c.Treasurer.ID, invoiceID, rowID)
		if err != nil || !res.NeedsVoucher {
			return err
		}
		_, err = LinkVoucherTx(ctx, tx, c.ID, res.JournalEntryID, "clubs/"+c.ID+"/receipts/"+res.JournalEntryID+"/v.pdf")
		return err
	})
	return res, err
}

func proposalFor(t *testing.T, c *fin.Club, invoiceID string) Proposal {
	t.Helper()
	ps, err := Proposals(context.Background(), c.Pool, c.ID)
	must(t, err)
	for _, p := range ps {
		if p.Invoice.ID == invoiceID {
			return p
		}
	}
	t.Fatalf("no proposal entry for %s", invoiceID)
	return Proposal{}
}

func TestMatchAndBook(t *testing.T) {
	c := newClub(t)
	ctx := context.Background()
	s := newSupplier(t, c, "Kraftselskapet AS", "6300")
	inv := completeInvoice(t, c, "dd01", s.ID, "9900042", "2026-03-05", "2026-03-20", 2468.10, "990000000004217")

	imp := c.NewBankImport(t)
	byKID := c.NewBankRow(t, imp, fin.BankRowOpts{Date: day("2026-03-21"), Cents: -246810, KID: "990000000004217", Counterpart: "Kraftselskapet"})
	plain := c.NewBankRow(t, imp, fin.BankRowOpts{Date: day("2026-03-20"), Cents: -246810, Counterpart: "Kraftselskapet"})
	c.NewBankRow(t, imp, fin.BankRowOpts{Date: day("2026-05-01"), Cents: -246810}) // after the window
	c.NewBankRow(t, imp, fin.BankRowOpts{Date: day("2026-03-20"), Cents: 246810})  // incoming
	c.NewBankRow(t, imp, fin.BankRowOpts{Date: day("2026-03-20"), Cents: -246800}) // other amount

	// The KID wins over the nearer date.
	p := proposalFor(t, c, inv.ID)
	if p.Row == nil || p.Row.ID != byKID || !p.Row.KIDHit || p.Others != 1 || p.Ambiguous {
		t.Fatalf("proposal = %+v row %+v", p, p.Row)
	}

	// The supplier needs an expense account.
	_, err := c.Pool.Exec(ctx, `UPDATE suppliers SET account_code = '' WHERE id = $1`, s.ID)
	must(t, err)
	_, err = confirm(t, c, inv.ID, byKID)
	wantCode(t, err, CodeAccountMissing)
	_, err = c.Pool.Exec(ctx, `UPDATE suppliers SET account_code = '6300' WHERE id = $1`, s.ID)
	must(t, err)

	// A row that does not fit is refused.
	other := c.NewBankRow(t, imp, fin.BankRowOpts{Date: day("2026-03-20"), Cents: -100})
	_, err = confirm(t, c, inv.ID, other)
	wantCode(t, err, CodeNotCandidate)

	res, err := confirm(t, c, inv.ID, byKID)
	must(t, err)
	if res.Linked || res.JournalEntryID == "" || !res.NeedsVoucher {
		t.Fatalf("confirm = %+v", res)
	}
	// The Tildel booking: debit 6300, credit the bank, posted, linked to
	// the row, and the voucher set.
	var (
		status, desc, attachment, rowEntry string
		debit6300, credit1920              float64
	)
	must(t, c.Pool.QueryRow(ctx,
		`SELECT je.status::text, je.description, COALESCE(je.attachment_url, ''), bir.journal_entry_id::text,
		        (SELECT SUM(debit) FROM journal_lines l JOIN accounts a ON a.id = l.account_id WHERE l.journal_entry_id = je.id AND a.code = '6300')::float8,
		        (SELECT SUM(credit) FROM journal_lines l JOIN accounts a ON a.id = l.account_id WHERE l.journal_entry_id = je.id AND a.code = '1920')::float8
		   FROM journal_entries je JOIN bank_import_rows bir ON bir.id = $2
		  WHERE je.id = $1`, res.JournalEntryID, byKID,
	).Scan(&status, &desc, &attachment, &rowEntry, &debit6300, &credit1920))
	if status != "posted" || rowEntry != res.JournalEntryID || debit6300 != 2468.10 || credit1920 != 2468.10 ||
		desc != "Kraftselskapet AS faktura 9900042, 01.02.2026–28.02.2026" || attachment == "" {
		t.Fatalf("bilag: %s %q %q row=%s dr=%v cr=%v", status, desc, attachment, rowEntry, debit6300, credit1920)
	}
	got, err := GetInvoice(ctx, c.Pool, c.ID, inv.ID)
	must(t, err)
	if got.Status != StatusBooked || got.BankRowID == nil || *got.BankRowID != byKID || got.EntryNumber == nil {
		t.Fatalf("booked invoice = %+v", got)
	}

	// Booked: no second booking, no edit, no delete.
	_, err = confirm(t, c, inv.ID, plain)
	wantCode(t, err, CodeInvoiceBooked)
	_, err = update(t, c, inv.ID, InvoiceInput{})
	wantCode(t, err, CodeInvoiceBooked)
	err = inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, err := DeleteInvoice(ctx, tx, c.ID, inv.ID)
		return err
	})
	wantCode(t, err, CodeInvoiceBooked)

	// The booked row is no candidate for another invoice of the same amount.
	inv2 := completeInvoice(t, c, "dd02", s.ID, "9900043", "2026-03-06", "2026-03-20", 2468.10, "")
	p = proposalFor(t, c, inv2.ID)
	if p.Row == nil || p.Row.ID != plain {
		t.Fatalf("second proposal = %+v", p.Row)
	}
	_, err = confirm(t, c, inv2.ID, byKID)
	wantCode(t, err, CodeNotCandidate)
}

// A row Tildel booked before the invoice was stored is linked, not booked
// again, and its bilag takes the PDF when it has none.
func TestConfirmLinksRowBookedInTildel(t *testing.T) {
	c := newClub(t)
	ctx := context.Background()
	s := newSupplier(t, c, "Kraftselskapet AS", "6300")
	imp := c.NewBankImport(t)
	row := c.NewBankRow(t, imp, fin.BankRowOpts{Date: day("2026-03-20"), Cents: -50000})
	svc := accounting.NewService(c.Pool, nil, zerolog.Nop())
	entry, err := svc.AssignBankRowToAccount(ctx, c.ID, c.Treasurer.ID, row, "6300", "expense", "Kraft mars")
	must(t, err)

	inv := completeInvoice(t, c, "ee01", s.ID, "77001", "2026-03-05", "2026-03-20", 500, "")
	p := proposalFor(t, c, inv.ID)
	if p.Row == nil || p.Row.BookedEntryID == nil || *p.Row.BookedEntryID != entry {
		t.Fatalf("proposal = %+v", p.Row)
	}
	res, err := confirm(t, c, inv.ID, row)
	must(t, err)
	if !res.Linked || res.JournalEntryID != entry || !res.NeedsVoucher {
		t.Fatalf("confirm = %+v", res)
	}
	var lines int
	must(t, c.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM journal_entries WHERE club_id = $1`, c.ID).Scan(&lines))
	if lines != 1 {
		t.Fatalf("%d bilag, want the one Tildel made", lines)
	}
}

// A reference-year invoice is kept but neither proposed nor booked.
func TestReferenceYearInvoiceIsNotBooked(t *testing.T) {
	c := newClub(t)
	ctx := context.Background()
	_, err := c.Pool.Exec(ctx,
		`INSERT INTO fiscal_periods (club_id, year, start_date, end_date, status, reference_only)
		 VALUES ($1, 2025, '2025-01-01', '2025-12-31', 'open', true)`, c.ID)
	must(t, err)
	s := newSupplier(t, c, "Kraftselskapet AS", "6300")
	inv := completeInvoice(t, c, "ff01", s.ID, "66001", "2025-11-05", "2025-11-20", 300, "")
	imp := c.NewBankImport(t)
	row := c.NewBankRow(t, imp, fin.BankRowOpts{Date: day("2025-11-20"), Cents: -30000})

	ps, err := Proposals(ctx, c.Pool, c.ID)
	must(t, err)
	if len(ps) != 0 {
		t.Fatalf("proposals = %+v", ps)
	}
	_, err = confirm(t, c, inv.ID, row)
	wantCode(t, err, CodeReferencePeriod)
}

func TestAssignPicksEachRowOnce(t *testing.T) {
	row := func(id string, days int, kid bool) BankCandidate {
		return BankCandidate{ID: id, RowDate: "2026-03-20", DaysFromDue: days, KIDHit: kid}
	}
	invs := []Invoice{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	pairs := []pair{
		{"a", row("r1", 0, false)}, {"a", row("r2", 0, false)},
		{"b", row("r1", 0, true)},
		{"c", row("r1", 3, false)},
	}
	got := assign(invs, pairs)
	if got[1].Row == nil || got[1].Row.ID != "r1" {
		t.Fatalf("b = %+v, want r1 (KID)", got[1].Row)
	}
	if got[0].Row == nil || got[0].Row.ID != "r2" || got[0].Ambiguous {
		t.Fatalf("a = %+v %v, want r2, not ambiguous (r1 is taken)", got[0].Row, got[0].Ambiguous)
	}
	if got[2].Row != nil || got[2].Others != 1 {
		t.Fatalf("c = %+v", got[2])
	}
}
