package power

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/brygge-klubb/brygge/internal/testutil/fin"
)

type billingFixture struct {
	c                *fin.Club
	alice, bob, carl fin.Member
	bankRow          string
}

// newBillingFixture is a club with markup 20 %, a 50 kr minimum and the
// supplier text "Kraftselskap"; three members with readings; and bank rows:
// one supplier payment in the cost window, and others that must not count.
func newBillingFixture(t *testing.T) *billingFixture {
	t.Helper()
	c := newClub(t)
	f := &billingFixture{c: c, alice: c.NewMember(t, "member"), bob: c.NewMember(t, "member"), carl: c.NewMember(t, "member")}
	if err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, _, err := UpdateSettings(ctx, tx, c.ID, Settings{MarkupPercent: 20, MinInvoiceAmount: 50, SupplierMatch: "kraftselskap"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var real Outlet
	if err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) (err error) {
		if real, err = CreateOutlet(ctx, tx, c.ID, OutletInput{Label: "B-07"}); err != nil {
			return err
		}
		_, err = AssignOutlet(ctx, tx, c.ID, "", real.ID, f.alice.ID, day("2025-01-01"))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	entry := func(m fin.Member, outlet, date string, kwh float64) {
		t.Helper()
		if err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
			_, err := CreateUsage(ctx, tx, c.ID, "", UsageInput{UserID: m.ID, OutletID: outlet, ReadingDate: day(date), KWh: kwh})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	entry(f.alice, real.ID, "2025-10-14", 312.4) // 312 kWh
	entry(f.alice, real.ID, "2026-11-03", 100.5) // 101 kWh: half rounds up
	entry(f.bob, "", "2026-11-03", 10)           // 6 kr: under the minimum, placeholder outlet
	entry(f.carl, "", "2026-11-20", 500)         // after the period end

	imp := c.NewBankImport(t)
	f.bankRow = c.NewBankRow(t, imp, fin.BankRowOpts{Date: day("2026-11-20"), Cents: -100000, Counterpart: "Kraftselskapet AS"})
	c.NewBankRow(t, imp, fin.BankRowOpts{Date: day("2026-12-20"), Cents: -90000, Counterpart: "Kraftselskapet AS"}) // after the window
	c.NewBankRow(t, imp, fin.BankRowOpts{Date: day("2026-06-01"), Cents: 50000, Counterpart: "Kraftselskapet AS"})  // incoming
	c.NewBankRow(t, imp, fin.BankRowOpts{Date: day("2026-06-01"), Cents: -20000, Counterpart: "Some shop"})         // other payee
	return f
}

func (f *billingFixture) newRound(t *testing.T, start *time.Time, end string) Round {
	t.Helper()
	var r Round
	if err := inTx(t, f.c.Pool, func(ctx context.Context, tx pgx.Tx) (err error) {
		r, err = CreateRound(ctx, tx, f.c.ID, f.c.Treasurer.ID, RoundInput{PeriodStart: start, PeriodEnd: day(end)})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return r
}

func (f *billingFixture) issue(t *testing.T, roundID string, p Preview) (IssueResult, error) {
	t.Helper()
	var res IssueResult
	err := inTx(t, f.c.Pool, func(ctx context.Context, tx pgx.Tx) (err error) {
		res, err = IssueRound(ctx, tx, f.c.ID, f.c.Treasurer.ID, roundID, IssueInput{
			DueDate: time.Now().AddDate(0, 0, 14), ExpectedUnitPrice: *p.UnitPrice,
			ExpectedInvoiceCount: p.InvoiceCount, ExpectedTotal: p.TotalAmount, ExpectedFingerprint: p.Fingerprint,
		})
		return err
	})
	return res, err
}

func TestSettingsDefaultToNothing(t *testing.T) {
	c := newClub(t)
	s, err := GetSettings(context.Background(), c.Pool, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s != (Settings{}) {
		t.Fatalf("defaults = %+v, want zero", s)
	}
	err = inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, _, err := UpdateSettings(ctx, tx, c.ID, Settings{MarkupPercent: -1})
		return err
	})
	wantCode(t, err, CodeInvalidSettings)
}

func TestBillingRoundIssuesDraftFakturas(t *testing.T) {
	f := newBillingFixture(t)
	ctx := context.Background()

	// The first round needs a start date.
	err := inTx(t, f.c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, err := CreateRound(ctx, tx, f.c.ID, "", RoundInput{PeriodEnd: day("2026-11-03")})
		return err
	})
	wantCode(t, err, CodeInvalidPeriod)

	start := day("2025-10-14")
	r := f.newRound(t, &start, "2026-11-03")

	// Only one draft at a time.
	err = inTx(t, f.c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, err := CreateRound(ctx, tx, f.c.ID, "", RoundInput{PeriodStart: &start, PeriodEnd: day("2026-11-03")})
		return err
	})
	wantCode(t, err, CodeRoundExists)

	// Only the outgoing supplier payment inside period + 1 month is offered.
	cands, err := ListBankCandidates(ctx, f.c.Pool, f.c.ID, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 1 || cands[0].ID != f.bankRow || cands[0].Amount != 1000 {
		t.Fatalf("candidates = %+v", cands)
	}

	// Without cost and purchased kWh the preview says what is missing.
	p, err := BuildPreview(ctx, f.c.Pool, f.c.ID, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Missing) != 2 || p.UnitPrice != nil {
		t.Fatalf("missing = %v", p.Missing)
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

	p, err = BuildPreview(ctx, f.c.Pool, f.c.ID, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	// 1000 kr / 2000 kWh = 0.50000; + 20 % = 0.60 kr per kWh.
	if p.CostTotal != 1000 || *p.BaseRate != 0.5 || *p.UnitPrice != 0.6 {
		t.Fatalf("cost %v base %v unit %v", p.CostTotal, *p.BaseRate, *p.UnitPrice)
	}
	// Alice: 312 + 101 = 413 kWh = 247.80 kr. Bob: 10 kWh = 6 kr, under 50 kr.
	// Carl's reading is after the period end.
	if p.InvoiceCount != 1 || p.BilledKWh != 413 || p.TotalAmount != 247.8 || p.SkippedCount != 1 || p.SkippedKWh != 10 {
		t.Fatalf("preview = %+v", p)
	}
	if p.Members[0].UserID != f.alice.ID || p.Members[1].UserID != f.bob.ID || !p.Members[1].Skipped {
		t.Fatalf("members = %+v", p.Members)
	}

	// A preview that no longer holds is refused.
	stale := p
	unit := 0.59
	stale.UnitPrice = &unit
	_, err = f.issue(t, r.ID, stale)
	wantCode(t, err, CodePreviewChanged)

	res, err := f.issue(t, r.ID, p)
	if err != nil {
		t.Fatal(err)
	}
	if res.AlreadyIssued || len(res.Invoices) != 1 || res.Invoices[0].UserID != f.alice.ID || res.Invoices[0].Total != 247.8 {
		t.Fatalf("issue = %+v", res)
	}
	if res.Round.Status != RoundIssued || *res.Round.UnitPrice != 0.6 || *res.Round.MarkupPercent != 20 || *res.Round.InvoiceCount != 1 {
		t.Fatalf("round = %+v", res.Round)
	}

	// The faktura is a draft with one electricity line per reading.
	inv := res.Invoices[0].InvoiceID
	var sent *time.Time
	if err := f.c.Pool.QueryRow(ctx, `SELECT sent_at FROM invoices WHERE id = $1`, inv).Scan(&sent); err != nil || sent != nil {
		t.Fatalf("sent_at = %v, %v; want a draft", sent, err)
	}
	rows, err := f.c.Pool.Query(ctx,
		`SELECT description, quantity, unit_price::float8, line_total::float8, category FROM invoice_lines
		  WHERE invoice_id = $1 ORDER BY description`, inv)
	if err != nil {
		t.Fatal(err)
	}
	type line struct {
		desc      string
		qty       int
		unit, sum float64
		cat       string
	}
	lines, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (line, error) {
		var l line
		return l, r.Scan(&l.desc, &l.qty, &l.unit, &l.sum, &l.cat)
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []line{
		{"Strøm, forbruk til avlesning 03.11.2026: 101 kWh (uttak B-07)", 101, 0.6, 60.6, "electricity"},
		{"Strøm, forbruk til avlesning 14.10.2025: 312 kWh (uttak B-07)", 312, 0.6, 187.2, "electricity"},
	}
	if len(lines) != len(want) {
		t.Fatalf("lines = %+v", lines)
	}
	for i := range want {
		if lines[i] != want[i] {
			t.Errorf("line %d = %+v, want %+v", i, lines[i], want[i])
		}
		if strings.Contains(strings.ToLower(lines[i].desc), "mva") {
			t.Errorf("line %d mentions MVA", i)
		}
	}

	// Billed rows are linked; Bob's and Carl's wait.
	unbilled, err := ListUsage(ctx, f.c.Pool, f.c.ID, UsageFilter{Billed: "unbilled"})
	if err != nil {
		t.Fatal(err)
	}
	if len(unbilled) != 2 {
		t.Fatalf("unbilled = %+v", unbilled)
	}

	// A second issue (a double click) returns the first result.
	again, err := f.issue(t, r.ID, p)
	if err != nil || !again.AlreadyIssued || len(again.Invoices) != 1 || again.Invoices[0].InvoiceID != inv {
		t.Fatalf("again = %+v, %v", again, err)
	}
	// An issued round cannot change.
	err = inTx(t, f.c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, _, err := UpdateRound(ctx, tx, f.c.ID, r.ID, RoundPatch{PurchasedKWh: &purchased})
		return err
	})
	wantCode(t, err, CodeRoundIssued)

	// The next round starts where this one ended, and the bank row is taken.
	next := f.newRound(t, nil, "2027-05-01")
	if next.PeriodStart != "2026-11-03" || !next.StartFixed {
		t.Fatalf("next round = %+v", next)
	}
	cands, err = ListBankCandidates(ctx, f.c.Pool, f.c.ID, next.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 2 || cands[0].ID != f.bankRow || cands[0].TakenBy == nil || *cands[0].TakenBy != r.ID {
		t.Fatalf("next candidates = %+v", cands)
	}
	err = inTx(t, f.c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, _, err := SetRoundBankRows(ctx, tx, f.c.ID, next.ID, []string{f.bankRow})
		return err
	})
	wantCode(t, err, CodeBankRowTaken)

	// Deleting the draft faktura frees its readings for the next round.
	if _, err := f.c.Pool.Exec(ctx, `DELETE FROM invoices WHERE id = $1`, inv); err != nil {
		t.Fatal(err)
	}
	unbilled, err = ListUsage(ctx, f.c.Pool, f.c.ID, UsageFilter{Billed: "unbilled"})
	if err != nil || len(unbilled) != 4 {
		t.Fatalf("after delete: %d unbilled, %v", len(unbilled), err)
	}
}

// Two issues of one round at once make one set of fakturas: the second
// waits on the round's row lock and returns the first one's result.
func TestIssueRoundConcurrently(t *testing.T) {
	f := newBillingFixture(t)
	ctx := context.Background()
	start := day("2025-10-14")
	r := f.newRound(t, &start, "2026-11-03")
	manual := 1000.0
	purchased := 2000.0
	if err := inTx(t, f.c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, _, err := UpdateRound(ctx, tx, f.c.ID, r.ID, RoundPatch{ManualCost: &manual, PurchasedKWh: &purchased})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	p, err := BuildPreview(ctx, f.c.Pool, f.c.ID, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make([]IssueResult, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = f.issue(t, r.ID, p)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if results[0].AlreadyIssued == results[1].AlreadyIssued {
		t.Fatalf("already_issued = %v, %v; want exactly one", results[0].AlreadyIssued, results[1].AlreadyIssued)
	}
	var n int
	if err := f.c.Pool.QueryRow(ctx,
		`SELECT count(DISTINCT invoice_id) FROM power_usage WHERE billing_round_id = $1`, r.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("fakturas = %d, %v", n, err)
	}
}

func TestLineDescriptionHidesPlaceholders(t *testing.T) {
	d := day("2025-10-14")
	if got := LineDescription(d, 312, "U-003", true); got != "Strøm, forbruk til avlesning 14.10.2025: 312 kWh" {
		t.Errorf("placeholder line = %q", got)
	}
	if got := LineDescription(d, 312, "A-1", false); got != "Strøm, forbruk til avlesning 14.10.2025: 312 kWh (uttak A-1)" {
		t.Errorf("real line = %q", got)
	}
}
