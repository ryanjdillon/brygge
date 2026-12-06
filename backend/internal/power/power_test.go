package power

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/brygge-klubb/brygge/internal/testutil"
	"github.com/brygge-klubb/brygge/internal/testutil/fin"
)

func day(s string) time.Time {
	d, err := time.Parse(DateLayout, s)
	if err != nil {
		panic(err)
	}
	return d
}

// inTx runs fn in a transaction that commits when fn succeeds.
func inTx(t *testing.T, pool *pgxpool.Pool, fn func(ctx context.Context, tx pgx.Tx) error) error {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(ctx, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	if CodeOf(err) != code {
		t.Fatalf("err = %v (code %q), want code %q", err, CodeOf(err), code)
	}
}

func newClub(t *testing.T) *fin.Club {
	t.Helper()
	testutil.SkipIfNoDB(t)
	return fin.NewClub(t, testutil.SetupTestDB(t))
}

func TestPlaceholderLabelsAndRename(t *testing.T) {
	c := newClub(t)
	var a, b, real Outlet
	if err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) (err error) {
		if a, err = CreateOutlet(ctx, tx, c.ID, OutletInput{}); err != nil {
			return err
		}
		if b, err = CreateOutlet(ctx, tx, c.ID, OutletInput{}); err != nil {
			return err
		}
		real, err = CreateOutlet(ctx, tx, c.ID, OutletInput{Label: " B-12 "})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if a.Label != "U-001" || !a.IsPlaceholder || b.Label != "U-002" || !b.IsPlaceholder {
		t.Fatalf("placeholders = %q/%v, %q/%v; want U-001, U-002", a.Label, a.IsPlaceholder, b.Label, b.IsPlaceholder)
	}
	if real.Label != "B-12" || real.IsPlaceholder {
		t.Fatalf("real outlet = %q placeholder=%v", real.Label, real.IsPlaceholder)
	}

	// A label is unique whatever its case.
	err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, err := CreateOutlet(ctx, tx, c.ID, OutletInput{Label: "b-12"})
		return err
	})
	wantCode(t, err, CodeLabelTaken)

	// Setting the real ID clears the placeholder flag.
	label := "A-01"
	var after Outlet
	if err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) (err error) {
		_, after, err = UpdateOutlet(ctx, tx, c.ID, a.ID, OutletPatch{Label: &label})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if after.Label != "A-01" || after.IsPlaceholder {
		t.Fatalf("renamed = %q placeholder=%v", after.Label, after.IsPlaceholder)
	}

	// The next placeholder continues after the highest U- number.
	var next Outlet
	if err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) (err error) {
		next, err = CreateOutlet(ctx, tx, c.ID, OutletInput{})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if next.Label != "U-003" {
		t.Fatalf("next placeholder = %q, want U-003", next.Label)
	}
}

func TestAssignmentHistory(t *testing.T) {
	c := newClub(t)
	m1, m2 := c.NewMember(t, "member"), c.NewMember(t, "member")
	var o Outlet
	if err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) (err error) {
		o, err = CreateOutlet(ctx, tx, c.ID, OutletInput{Label: "C-1"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	assign := func(userID, on string) error {
		return inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
			_, err := AssignOutlet(ctx, tx, c.ID, c.Treasurer.ID, o.ID, userID, day(on))
			return err
		})
	}
	if err := assign(m1.ID, "2025-05-01"); err != nil {
		t.Fatal(err)
	}
	wantCode(t, assign(m2.ID, "2025-06-01"), CodeOutletAssigned)

	// A release before the assignment date is refused.
	err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, err := ReleaseOutlet(ctx, tx, c.ID, o.ID, day("2025-04-01"))
		return err
	})
	wantCode(t, err, CodeInvalidDate)

	// Deactivating an assigned outlet is refused.
	off := false
	err = inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, _, err := UpdateOutlet(ctx, tx, c.ID, o.ID, OutletPatch{Active: &off})
		return err
	})
	wantCode(t, err, CodeOutletAssigned)

	if err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, err := ReleaseOutlet(ctx, tx, c.ID, o.ID, day("2025-09-30"))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := assign(m2.ID, "2025-10-01"); err != nil {
		t.Fatal(err)
	}
	hist, err := ListAssignments(context.Background(), c.Pool, c.ID, o.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 2 || hist[0].UserID != m2.ID || hist[0].ReleasedOn != nil ||
		hist[1].UserID != m1.ID || hist[1].ReleasedOn == nil || *hist[1].ReleasedOn != "2025-09-30" {
		t.Fatalf("history = %+v", hist)
	}

	// Another club's outlet is not found.
	other := fin.NewClub(t, c.Pool)
	err = inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, err := ReleaseOutlet(ctx, tx, other.ID, o.ID, day("2025-10-02"))
		return err
	})
	wantCode(t, err, CodeNotFound)
}

func TestQuickEntryFindsOrMakesTheOutlet(t *testing.T) {
	c := newClub(t)
	m := c.NewMember(t, "member")
	entry := func(in UsageInput) (UsageCreated, error) {
		var res UsageCreated
		err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) (err error) {
			res, err = CreateUsage(ctx, tx, c.ID, c.Treasurer.ID, in)
			return err
		})
		return res, err
	}

	// A member with no outlet gets a placeholder outlet, assigned to them.
	first, err := entry(UsageInput{UserID: m.ID, ReadingDate: day("2025-10-14"), KWh: 312.4})
	if err != nil {
		t.Fatal(err)
	}
	if first.NewOutlet == nil || !first.NewOutlet.IsPlaceholder || first.NewAssignment == nil ||
		first.NewAssignment.UserID != m.ID {
		t.Fatalf("first entry = %+v", first)
	}
	if first.Usage.KWh != 312.4 || first.Usage.Source != SourceManual || first.Usage.UserID != m.ID ||
		first.Usage.OutletID != first.NewOutlet.ID {
		t.Fatalf("usage = %+v", first.Usage)
	}

	// The next entry uses the member's outlet.
	second, err := entry(UsageInput{UserID: m.ID, ReadingDate: day("2026-11-03"), KWh: 1200})
	if err != nil {
		t.Fatal(err)
	}
	if second.NewOutlet != nil || second.NewAssignment != nil || second.Usage.OutletID != first.NewOutlet.ID {
		t.Fatalf("second entry = %+v", second)
	}

	// The same outlet and date twice is a double entry.
	_, err = entry(UsageInput{UserID: m.ID, ReadingDate: day("2026-11-03"), KWh: 5})
	wantCode(t, err, CodeDuplicateReading)

	// Bad kWh and future dates are refused.
	_, err = entry(UsageInput{UserID: m.ID, ReadingDate: day("2026-01-01"), KWh: 0})
	wantCode(t, err, CodeInvalidKWh)
	_, err = entry(UsageInput{UserID: m.ID, ReadingDate: time.Now().AddDate(0, 1, 0), KWh: 3})
	wantCode(t, err, CodeInvalidDate)

	// A member with two outlets must name one.
	var extra Outlet
	if err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) (err error) {
		if extra, err = CreateOutlet(ctx, tx, c.ID, OutletInput{Label: "D-4"}); err != nil {
			return err
		}
		_, err = AssignOutlet(ctx, tx, c.ID, "", extra.ID, m.ID, day("2026-01-01"))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_, err = entry(UsageInput{UserID: m.ID, ReadingDate: day("2026-06-01"), KWh: 10})
	wantCode(t, err, CodeOutletAmbiguous)
	named, err := entry(UsageInput{UserID: m.ID, OutletID: extra.ID, ReadingDate: day("2026-06-01"), KWh: 10})
	if err != nil || named.Usage.OutletID != extra.ID {
		t.Fatalf("named entry = %+v, %v", named, err)
	}

	// An outlet assigned to someone else is refused.
	other := c.NewMember(t, "member")
	_, err = entry(UsageInput{UserID: other.ID, OutletID: extra.ID, ReadingDate: day("2026-06-02"), KWh: 10})
	wantCode(t, err, CodeOutletAssigned)

	// Another club's member is not found.
	foreign := fin.NewClub(t, c.Pool).NewMember(t, "member")
	_, err = entry(UsageInput{UserID: foreign.ID, ReadingDate: day("2026-06-01"), KWh: 1})
	wantCode(t, err, CodeMemberNotFound)

	list, err := ListUsage(context.Background(), c.Pool, c.ID, UsageFilter{Billed: "unbilled", UserID: m.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 || list[0].ReadingDate != "2026-11-03" {
		t.Fatalf("list = %+v", list)
	}
}

func TestBilledUsageIsFrozen(t *testing.T) {
	c := newClub(t)
	m := c.NewMember(t, "member")
	var res UsageCreated
	if err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) (err error) {
		res, err = CreateUsage(ctx, tx, c.ID, "", UsageInput{UserID: m.ID, ReadingDate: day("2025-10-14"), KWh: 50})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// Edit and delete work while unbilled.
	kwh := 60.0
	var after Usage
	if err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) (err error) {
		_, after, err = UpdateUsage(ctx, tx, c.ID, res.Usage.ID, UsagePatch{KWh: &kwh})
		return err
	}); err != nil || after.KWh != 60 {
		t.Fatalf("update = %+v, %v", after, err)
	}

	inv := c.NewInvoice(t, fin.InvoiceOpts{Member: &m})
	if _, err := c.Pool.Exec(context.Background(),
		`UPDATE power_usage SET invoice_id = $2 WHERE id = $1`, res.Usage.ID, inv.ID); err != nil {
		t.Fatal(err)
	}
	err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, _, err := UpdateUsage(ctx, tx, c.ID, res.Usage.ID, UsagePatch{KWh: &kwh})
		return err
	})
	wantCode(t, err, CodeUsageBilled)
	err = inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, err := DeleteUsage(ctx, tx, c.ID, res.Usage.ID)
		return err
	})
	wantCode(t, err, CodeUsageBilled)
}
