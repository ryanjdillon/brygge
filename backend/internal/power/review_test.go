package power

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog"

	"github.com/brygge-klubb/brygge/internal/accounting"
)

// countRow ticks the fixture's supplier payment in a draft round.
func (f *billingFixture) countRow(t *testing.T) Round {
	t.Helper()
	start := day("2025-10-14")
	r := f.newRound(t, &start, "2026-11-03")
	if err := inTx(t, f.c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, _, err := SetRoundBankRows(ctx, tx, f.c.ID, r.ID, []string{f.bankRow})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return r
}

// A bank row a round counts survives a re-import, cannot be dismissed and
// cannot be deleted, so the same payment never returns under a new id and
// counts again.
func TestCountedBankRowIsKept(t *testing.T) {
	f := newBillingFixture(t)
	ctx := context.Background()
	f.countRow(t)
	svc := accounting.NewService(f.c.Pool, nil, zerolog.Nop())

	var importID string
	if err := f.c.Pool.QueryRow(ctx, `SELECT bank_import_id FROM bank_import_rows WHERE id = $1`, f.bankRow).Scan(&importID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReimportBankRows(ctx, f.c.ID, importID, "", nil); err != nil {
		t.Fatal(err)
	}
	var kept, others int
	if err := f.c.Pool.QueryRow(ctx,
		`SELECT count(*) FILTER (WHERE id = $2), count(*) FILTER (WHERE id <> $2)
		   FROM bank_import_rows WHERE bank_import_id = $1`, importID, f.bankRow).Scan(&kept, &others); err != nil {
		t.Fatal(err)
	}
	if kept != 1 || others != 0 {
		t.Fatalf("after re-import: counted row kept = %d, other unbooked rows = %d (want 1, 0)", kept, others)
	}

	err := svc.DismissBankRow(ctx, f.c.ID, f.c.Treasurer.ID, f.bankRow, "duplicate")
	if !errors.Is(err, accounting.ErrBankRowInPowerRound) {
		t.Fatalf("dismiss = %v, want ErrBankRowInPowerRound", err)
	}
	if _, err := f.c.Pool.Exec(ctx, `DELETE FROM bank_import_rows WHERE id = $1`, f.bankRow); err == nil {
		t.Fatal("deleting a counted bank row succeeded")
	}
}

// A reading under 0.5 kWh is left out of the faktura and stays unbilled.
func TestTinyReadingCarriesOver(t *testing.T) {
	f := newBillingFixture(t)
	ctx := context.Background()
	var tiny UsageCreated
	if err := inTx(t, f.c.Pool, func(ctx context.Context, tx pgx.Tx) (err error) {
		tiny, err = CreateUsage(ctx, tx, f.c.ID, "", UsageInput{UserID: f.alice.ID, ReadingDate: day("2026-06-01"), KWh: 0.4})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	r := f.countRow(t)
	purchased := 2000.0
	if err := inTx(t, f.c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, _, err := UpdateRound(ctx, tx, f.c.ID, r.ID, RoundPatch{PurchasedKWh: &purchased})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	p, err := BuildPreview(ctx, f.c.Pool, f.c.ID, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range p.Members {
		for _, l := range m.Lines {
			if l.UsageID == tiny.Usage.ID || l.BilledKWh == 0 {
				t.Fatalf("0-kWh line in preview: %+v", l)
			}
		}
	}
	if _, err := f.issue(t, r.ID, p); err != nil {
		t.Fatal(err)
	}
	u, err := GetUsage(ctx, f.c.Pool, f.c.ID, tiny.Usage.ID)
	if err != nil || u.InvoiceID != nil {
		t.Fatalf("tiny reading = %+v, %v; want unbilled", u, err)
	}
}

// Deleting a draft faktura frees its readings from the round too; the
// issued round's view lists only readings still billed.
func TestDeletedDraftLeavesTheRound(t *testing.T) {
	f := newBillingFixture(t)
	ctx := context.Background()
	r := f.countRow(t)
	purchased := 2000.0
	if err := inTx(t, f.c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, _, err := UpdateRound(ctx, tx, f.c.ID, r.ID, RoundPatch{PurchasedKWh: &purchased})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	p, err := BuildPreview(ctx, f.c.Pool, f.c.ID, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	res, err := f.issue(t, r.ID, p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.c.Pool.Exec(ctx, `DELETE FROM invoices WHERE id = $1`, res.Invoices[0].InvoiceID); err != nil {
		t.Fatal(err)
	}
	var inRound int
	if err := f.c.Pool.QueryRow(ctx,
		`SELECT count(*) FROM power_usage WHERE billing_round_id = $1`, r.ID).Scan(&inRound); err != nil || inRound != 0 {
		t.Fatalf("readings still in the round = %d, %v", inRound, err)
	}
	issued, err := BuildPreview(ctx, f.c.Pool, f.c.ID, r.ID)
	if err != nil || len(issued.Members) != 0 {
		t.Fatalf("issued view = %+v, %v; want no members", issued.Members, err)
	}
}

// A preview whose readings changed is refused even when the totals match.
func TestIssueRefusesAChangedFingerprint(t *testing.T) {
	f := newBillingFixture(t)
	ctx := context.Background()
	r := f.countRow(t)
	purchased := 2000.0
	if err := inTx(t, f.c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, _, err := UpdateRound(ctx, tx, f.c.ID, r.ID, RoundPatch{PurchasedKWh: &purchased})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	p, err := BuildPreview(ctx, f.c.Pool, f.c.ID, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p.Fingerprint == "" {
		t.Fatal("no fingerprint")
	}
	stale := p
	stale.Fingerprint = "0000"
	_, err = f.issue(t, r.ID, stale)
	wantCode(t, err, CodePreviewChanged)
}

// A reading dated before the outlet's assignment is refused; a backfilled
// reading for a member with no outlet gets an assignment from its date.
func TestReadingDateAndAssignment(t *testing.T) {
	c := newClub(t)
	m, next := c.NewMember(t, "member"), c.NewMember(t, "member")
	var first UsageCreated
	if err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) (err error) {
		first, err = CreateUsage(ctx, tx, c.ID, "", UsageInput{UserID: m.ID, ReadingDate: day("2025-10-14"), KWh: 300})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if first.NewAssignment == nil || first.NewAssignment.AssignedOn != "2025-10-14" {
		t.Fatalf("backfill assignment = %+v, want from 2025-10-14", first.NewAssignment)
	}
	// The outlet moves to another member in 2026.
	if err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := ReleaseOutlet(ctx, tx, c.ID, first.Usage.OutletID, day("2026-03-31")); err != nil {
			return err
		}
		_, err := AssignOutlet(ctx, tx, c.ID, "", first.Usage.OutletID, next.ID, day("2026-04-01"))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, err := CreateUsage(ctx, tx, c.ID, "", UsageInput{UserID: next.ID, OutletID: first.Usage.OutletID,
			ReadingDate: day("2026-02-01"), KWh: 20})
		return err
	})
	wantCode(t, err, CodeReadingBeforeAssignment)
	if err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, err := CreateUsage(ctx, tx, c.ID, "", UsageInput{UserID: next.ID, ReadingDate: day("2026-05-01"), KWh: 20})
		return err
	}); err != nil {
		t.Fatalf("reading after the assignment: %v", err)
	}
}
