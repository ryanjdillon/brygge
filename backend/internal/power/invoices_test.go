package power

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/brygge-klubb/brygge/internal/testutil/fin"
)

// newInvoice stores a synthetic supplier invoice of the club's supplier.
func newInvoice(t *testing.T, c *fin.Club, supplierID, number, from, to string, amount float64, kwh *float64, bankRow *string) string {
	t.Helper()
	var id string
	if err := c.Pool.QueryRow(context.Background(),
		`INSERT INTO supplier_invoices (club_id, supplier_id, invoice_number, invoice_date, due_date, period_from, period_to,
		                                amount, kwh, pdf_key, pdf_filename, pdf_size, pdf_sha256, bank_import_row_id)
		 VALUES ($1, $2, $3, $5::date + 4, $5::date + 20, $4, $5, $6, $7, 'k-' || $3, $3 || '.pdf', 100, 'sha-' || $3, $8)
		 RETURNING id`,
		c.ID, supplierID, number, from, to, amount, kwh, bankRow,
	).Scan(&id); err != nil {
		t.Fatalf("supplier invoice: %v", err)
	}
	return id
}

func kwhPtr(v float64) *float64 { return &v }

func setInvoices(t *testing.T, c *fin.Club, roundID string, ids ...string) (Round, error) {
	t.Helper()
	var after Round
	err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) (err error) {
		_, after, err = SetRoundInvoices(ctx, tx, c.ID, roundID, ids)
		return err
	})
	return after, err
}

func setBankRows(t *testing.T, c *fin.Club, roundID string, ids ...string) (Round, error) {
	t.Helper()
	var after Round
	err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) (err error) {
		_, after, err = SetRoundBankRows(ctx, tx, c.ID, roundID, ids)
		return err
	})
	return after, err
}

// A round takes its cost and purchased kWh from the ticked supplier
// invoices, never counts the bank row that paid one of them as well, and an
// invoice counts in one round only (BRY-737).
func TestRoundTakesCostAndKWhFromSupplierInvoices(t *testing.T) {
	f := newBillingFixture(t)
	c := f.c
	ctx := context.Background()
	var supplierID string
	if err := c.Pool.QueryRow(ctx, `INSERT INTO suppliers (club_id, name) VALUES ($1, 'Kraftselskapet AS') RETURNING id`, c.ID).Scan(&supplierID); err != nil {
		t.Fatal(err)
	}
	oct25 := newInvoice(t, c, supplierID, "1001", "2025-10-01", "2025-10-31", 600, kwhPtr(1000), nil)
	oct26 := newInvoice(t, c, supplierID, "1002", "2026-10-01", "2026-10-31", 400, kwhPtr(1000), &f.bankRow)
	old := newInvoice(t, c, supplierID, "1003", "2024-01-01", "2024-01-31", 300, kwhPtr(500), nil)
	// No kWh, but the supplier's invoices carry kWh: offered as cost only.
	costOnly := newInvoice(t, c, supplierID, "1004", "2026-06-01", "2026-06-30", 999, nil, nil)
	// Another supplier with no kWh at all (insurance, say): not offered.
	var otherID string
	if err := c.Pool.QueryRow(ctx, `INSERT INTO suppliers (club_id, name) VALUES ($1, 'Forsikring AS') RETURNING id`, c.ID).Scan(&otherID); err != nil {
		t.Fatal(err)
	}
	newInvoice(t, c, otherID, "5001", "2026-01-01", "2026-12-31", 2000, nil, nil)

	start := day("2025-10-14")
	r := f.newRound(t, &start, "2026-11-03")
	cands, err := ListInvoiceCandidates(ctx, c.Pool, c.ID, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 3 || cands[0].ID != oct25 || cands[1].ID != costOnly || cands[2].ID != oct26 {
		t.Fatalf("candidates = %+v", cands)
	}

	// The bank row first, then the invoices it paid: the row is unticked.
	if r, err = setBankRows(t, c, r.ID, f.bankRow); err != nil || r.BankCost != 1000 {
		t.Fatalf("bank rows: %+v %v", r, err)
	}
	_, err = setInvoices(t, c, r.ID, old)
	wantCode(t, err, CodeInvoiceNotCandidate)
	r, err = setInvoices(t, c, r.ID, oct25, oct26)
	if err != nil {
		t.Fatal(err)
	}
	if r.BankCost != 0 || r.BankRowCount != 0 || r.SupplierInvoiceCost != 1000 || r.SupplierInvoiceCount != 2 ||
		r.SupplierInvoiceKWh == nil || *r.SupplierInvoiceKWh != 2000 {
		t.Fatalf("round = %+v", r)
	}
	// The row that paid a counted invoice cannot be ticked again.
	_, err = setBankRows(t, c, r.ID, f.bankRow)
	wantCode(t, err, CodeBankRowInvoiceCounted)

	p, err := BuildPreview(ctx, c.Pool, c.ID, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p.CostTotal != 1000 || p.PurchasedKWh == nil || *p.PurchasedKWh != 2000 || p.PurchasedKWhSource != "invoices" ||
		p.UnitPrice == nil || *p.UnitPrice != 0.6 {
		t.Fatalf("preview = cost %v kWh %v (%s) unit %v", p.CostTotal, p.PurchasedKWh, p.PurchasedKWhSource, p.UnitPrice)
	}

	// A typed purchased kWh wins; clearing it goes back to the invoices.
	for _, tc := range []struct {
		typed  float64
		want   float64
		source string
	}{{2500, 2500, "manual"}, {0, 2000, "invoices"}} {
		typed := tc.typed
		if err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
			_, _, err := UpdateRound(ctx, tx, c.ID, r.ID, RoundPatch{PurchasedKWh: &typed})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		p, err = BuildPreview(ctx, c.Pool, c.ID, r.ID)
		if err != nil || *p.PurchasedKWh != tc.want || p.PurchasedKWhSource != tc.source {
			t.Fatalf("typed %v: kWh %v (%s), %v", tc.typed, p.PurchasedKWh, p.PurchasedKWhSource, err)
		}
	}

	// Issue stores the kWh it used.
	res, err := f.issue(t, r.ID, p)
	if err != nil {
		t.Fatal(err)
	}
	if res.Round.PurchasedKWh == nil || *res.Round.PurchasedKWh != 2000 || *res.Round.CostTotal != 1000 {
		t.Fatalf("issued = %+v", res.Round)
	}

	// The next round cannot count the same invoices.
	r2 := f.newRound(t, nil, "2027-05-01")
	_, err = setInvoices(t, c, r2.ID, oct26)
	wantCode(t, err, CodeInvoiceNotCandidate) // October 2026 is before the new period
	if _, err := c.Pool.Exec(ctx, `UPDATE supplier_invoices SET period_to = '2026-11-30' WHERE id = $1`, oct26); err != nil {
		t.Fatal(err)
	}
	_, err = setInvoices(t, c, r2.ID, oct26)
	wantCode(t, err, CodeInvoiceTaken)
}

// A bank row ticked before its invoice is linked to it (a confirm after the
// tick) stops counting once the invoice counts: the invoice is the cost.
func TestLateLinkedBankRowIsNotCountedTwice(t *testing.T) {
	f := newBillingFixture(t)
	c := f.c
	ctx := context.Background()
	var supplierID string
	if err := c.Pool.QueryRow(ctx, `INSERT INTO suppliers (club_id, name) VALUES ($1, 'Kraftselskapet AS') RETURNING id`, c.ID).Scan(&supplierID); err != nil {
		t.Fatal(err)
	}
	inv := newInvoice(t, c, supplierID, "2001", "2026-10-01", "2026-10-31", 1000, kwhPtr(1500), nil)
	start := day("2025-10-14")
	r := f.newRound(t, &start, "2026-11-03")
	if _, err := setBankRows(t, c, r.ID, f.bankRow); err != nil {
		t.Fatal(err)
	}
	if _, err := setInvoices(t, c, r.ID, inv); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Pool.Exec(ctx, `UPDATE supplier_invoices SET bank_import_row_id = $2 WHERE id = $1`, inv, f.bankRow); err != nil {
		t.Fatal(err)
	}
	got, err := GetRound(ctx, c.Pool, c.ID, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.BankCost != 0 || got.SupplierInvoiceCost != 1000 {
		t.Fatalf("round = bank %v invoices %v, want the payment counted once", got.BankCost, got.SupplierInvoiceCost)
	}
	cands, err := ListBankCandidates(ctx, c.Pool, c.ID, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, cand := range cands {
		if cand.ID == f.bankRow && !cand.InvoiceCounted {
			t.Fatalf("candidate %+v not marked as paid for a counted invoice", cand)
		}
	}
}

// A cost-only invoice (no kWh) adds its cost but no kWh; two ticked
// invoices with kWh for the same usage raise a warning, as their kWh may be
// the same power twice (an energy and a grid invoice).
func TestCostOnlyInvoiceAndKWhOverlapWarning(t *testing.T) {
	f := newBillingFixture(t)
	c := f.c
	ctx := context.Background()
	var energy, grid string
	if err := c.Pool.QueryRow(ctx, `INSERT INTO suppliers (club_id, name) VALUES ($1, 'Energi AS') RETURNING id`, c.ID).Scan(&energy); err != nil {
		t.Fatal(err)
	}
	if err := c.Pool.QueryRow(ctx, `INSERT INTO suppliers (club_id, name) VALUES ($1, 'Nett AS') RETURNING id`, c.ID).Scan(&grid); err != nil {
		t.Fatal(err)
	}
	e := newInvoice(t, c, energy, "3001", "2026-10-01", "2026-10-31", 600, kwhPtr(1000), nil)
	gKWh := newInvoice(t, c, grid, "4001", "2026-10-01", "2026-10-31", 300, kwhPtr(1000), nil)
	gCost := newInvoice(t, c, grid, "4002", "2026-09-01", "2026-09-30", 200, nil, nil)
	start := day("2025-10-14")
	r := f.newRound(t, &start, "2026-11-03")

	got, err := setInvoices(t, c, r.ID, e, gCost)
	if err != nil {
		t.Fatal(err)
	}
	if got.SupplierInvoiceCost != 800 || got.SupplierInvoiceKWh == nil || *got.SupplierInvoiceKWh != 1000 {
		t.Fatalf("cost-only: %+v", got)
	}
	p, err := BuildPreview(ctx, c.Pool, c.ID, r.ID)
	if err != nil || len(p.Warnings) != 0 {
		t.Fatalf("warnings = %v, %v", p.Warnings, err)
	}

	if _, err := setInvoices(t, c, r.ID, e, gKWh); err != nil {
		t.Fatal(err)
	}
	p, err = BuildPreview(ctx, c.Pool, c.ID, r.ID)
	if err != nil || len(p.Warnings) != 1 || p.Warnings[0] != "invoice_kwh_overlap" {
		t.Fatalf("warnings = %v, %v", p.Warnings, err)
	}
	// A typed kWh does not use the invoices' kWh, so no warning.
	typed := 1500.0
	if err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, _, err := UpdateRound(ctx, tx, c.ID, r.ID, RoundPatch{PurchasedKWh: &typed})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	p, err = BuildPreview(ctx, c.Pool, c.ID, r.ID)
	if err != nil || len(p.Warnings) != 0 {
		t.Fatalf("warnings with a typed kWh = %v, %v", p.Warnings, err)
	}
}

// Ticking an invoice locks it until the round's transaction ends, so an
// edit (which takes the invoice FOR UPDATE) waits and then sees it counted.
func TestSetRoundInvoicesLocksTheInvoices(t *testing.T) {
	f := newBillingFixture(t)
	c := f.c
	ctx := context.Background()
	var supplierID string
	if err := c.Pool.QueryRow(ctx, `INSERT INTO suppliers (club_id, name) VALUES ($1, 'Energi AS') RETURNING id`, c.ID).Scan(&supplierID); err != nil {
		t.Fatal(err)
	}
	inv := newInvoice(t, c, supplierID, "6001", "2026-10-01", "2026-10-31", 600, kwhPtr(1000), nil)
	start := day("2025-10-14")
	r := f.newRound(t, &start, "2026-11-03")

	tx, err := c.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, _, err := SetRoundInvoices(ctx, tx, c.ID, r.ID, []string{inv}); err != nil {
		t.Fatal(err)
	}
	other, err := c.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Rollback(ctx) }()
	_, err = other.Exec(ctx, `SELECT id FROM supplier_invoices WHERE id = $1 FOR UPDATE NOWAIT`, inv)
	if err == nil {
		t.Fatal("an edit could lock the invoice while a round ticks it")
	}
}
