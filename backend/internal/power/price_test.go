package power

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
)

// amountsByUsage lists the amounts of every reading of the club, by id.
func amountsByUsage(t *testing.T, f *billingFixture) (UsageAmounts, map[string]UsageAmount) {
	t.Helper()
	got, err := ListUsageAmounts(context.Background(), f.c.Pool, f.c.ID, UsageFilter{})
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]UsageAmount{}
	for _, a := range got.Items {
		by[a.UsageID] = a
	}
	return got, by
}

func amountOf(a UsageAmount) float64 {
	if a.Amount == nil {
		return -1
	}
	return *a.Amount
}

// The Forbruk list's amount of a reading is the round preview's line
// amount for the same reading, before and after issue (BRY-760).
func TestReadingAmountIsThePreviewLineAmount(t *testing.T) {
	f := newBillingFixture(t)
	ctx := context.Background()

	// A reading under 0.5 kWh has no faktura line, so no amount.
	var tiny string
	if err := inTx(t, f.c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		alice, err := ListUsage(ctx, tx, f.c.ID, UsageFilter{UserID: f.alice.ID})
		if err != nil {
			return err
		}
		res, err := CreateUsage(ctx, tx, f.c.ID, "", UsageInput{
			UserID: f.alice.ID, OutletID: alice[0].OutletID, ReadingDate: day("2026-10-20"), KWh: 0.4})
		tiny = res.Usage.ID
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// No round: no price and no amounts.
	got, by := amountsByUsage(t, f)
	if got.Price != nil || len(by) != 5 {
		t.Fatalf("no round: price %+v, %d items", got.Price, len(by))
	}
	for id, a := range by {
		if a.Amount != nil {
			t.Fatalf("no round: %s has amount %v", id, *a.Amount)
		}
	}

	// A draft without a cost has no price either.
	start := day("2025-10-14")
	r := f.newRound(t, &start, "2026-11-03")
	if got, _ := amountsByUsage(t, f); got.Price != nil {
		t.Fatalf("draft without cost: price %+v", got.Price)
	}

	purchased := 2000.0
	if err := inTx(t, f.c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		if _, _, err := SetRoundBankRows(ctx, tx, f.c.ID, r.ID, []string{f.bankRow}); err != nil {
			return err
		}
		_, _, err := UpdateRound(ctx, tx, f.c.ID, r.ID, RoundPatch{PurchasedKWh: &purchased})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	p, err := BuildPreview(ctx, f.c.Pool, f.c.ID, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, by = amountsByUsage(t, f)
	if got.Price == nil || got.Price.Source != PriceOpenRound || got.Price.UnitPrice != *p.UnitPrice ||
		got.Price.RoundID != r.ID || got.Price.PeriodEnd != "2026-11-03" {
		t.Fatalf("open round price = %+v, preview unit %v", got.Price, *p.UnitPrice)
	}
	// Each amount is the preview line's. A reading of a member the preview
	// skips (Bob: 6 kr, under the 50 kr minimum) waits for a later round,
	// so it is an estimate; the others are firm.
	lines, waiting := 0, 0
	for _, m := range p.Members {
		for _, l := range m.Lines {
			lines++
			a := by[l.UsageID]
			if amountOf(a) != l.Amount || a.Waiting != m.Skipped || a.Estimate != m.Skipped {
				t.Errorf("reading %s (skipped %v): amount %v estimate %v waiting %v, preview line %v",
					l.UsageID, m.Skipped, amountOf(a), a.Estimate, a.Waiting, l.Amount)
			}
			if a.Waiting {
				waiting++
			}
		}
	}
	if lines != 3 || waiting != 1 {
		t.Fatalf("preview has %d lines and %d waiting, want 3 and 1", lines, waiting)
	}
	bob, err := ListUsage(ctx, f.c.Pool, f.c.ID, UsageFilter{UserID: f.bob.ID})
	if err != nil {
		t.Fatal(err)
	}
	if a := by[bob[0].ID]; amountOf(a) != 6 || !a.Waiting || !a.Estimate {
		t.Errorf("bob = %v estimate %v waiting %v, want 6 waiting", amountOf(a), a.Estimate, a.Waiting)
	}
	if by[tiny].Amount != nil {
		t.Errorf("tiny reading has amount %v", *by[tiny].Amount)
	}
	// Carl's 500 kWh is after the period end: priced, but an estimate.
	carl, err := ListUsage(ctx, f.c.Pool, f.c.ID, UsageFilter{UserID: f.carl.ID})
	if err != nil {
		t.Fatal(err)
	}
	if a := by[carl[0].ID]; amountOf(a) != 300 || !a.Estimate {
		t.Errorf("carl = %v estimate %v, want 300 estimate", amountOf(a), a.Estimate)
	}

	// Issue: a billed reading's amount is its faktura line's.
	res, err := f.issue(t, r.ID, p)
	if err != nil {
		t.Fatal(err)
	}
	_, by = amountsByUsage(t, f)
	billed, err := ListUsage(ctx, f.c.Pool, f.c.ID, UsageFilter{Billed: "billed"})
	if err != nil {
		t.Fatal(err)
	}
	if len(billed) != 2 {
		t.Fatalf("billed readings = %d, want 2", len(billed))
	}
	for _, u := range billed {
		var lineTotal float64
		desc := LineDescription(day(u.ReadingDate), int(u.KWh+0.5), u.OutletLabel, u.OutletIsPlaceholder)
		if err := f.c.Pool.QueryRow(ctx,
			`SELECT line_total::float8 FROM invoice_lines WHERE invoice_id = $1 AND description = $2`,
			res.Invoices[0].InvoiceID, desc).Scan(&lineTotal); err != nil {
			t.Fatalf("line of %s: %v", desc, err)
		}
		if a := by[u.ID]; amountOf(a) != lineTotal || a.Estimate {
			t.Errorf("billed %s: amount %v estimate %v, line %v", u.ID, amountOf(a), a.Estimate, lineTotal)
		}
	}

	// A new draft without a cost: the last round's price, as an estimate.
	r2 := f.newRound(t, nil, "2026-12-31")
	got, by = amountsByUsage(t, f)
	if got.Price == nil || got.Price.Source != PriceLastRound || got.Price.RoundID != r.ID ||
		got.Price.UnitPrice != 0.6 || got.Price.PeriodStart != "2025-10-14" {
		t.Fatalf("last round price = %+v (draft %s)", got.Price, r2.ID)
	}
	// No preview at the last round's price, so nothing is marked waiting.
	if a := by[bob[0].ID]; amountOf(a) != 6 || !a.Estimate || a.Waiting {
		t.Errorf("bob = %v estimate %v waiting %v, want 6 estimate", amountOf(a), a.Estimate, a.Waiting)
	}
	for _, u := range billed {
		if by[u.ID].Estimate {
			t.Errorf("billed %s is marked an estimate", u.ID)
		}
	}
}
