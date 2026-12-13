package accounting

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/brygge-klubb/brygge/internal/audit"
	"github.com/brygge-klubb/brygge/internal/testutil/fin"
)

// Tests of the bank fee rule in the automatic booking run (BRY-764): what it
// books to 7700, what it leaves in Tildel, the switch, a rerun, and a
// person's undo.

// feeRows seeds the rows the bank fee tests share: one row the rule books
// and one row per reason it must leave alone.
type feeRows struct {
	match, overCap, toAccount, otherText, incoming string
}

func (f *slotFixture) seedFeeRows(t *testing.T) feeRows {
	t.Helper()
	date := time.Date(f.club.Year, 3, 31, 0, 0, 0, 0, time.UTC)
	row := func(cents int64, desc, toAccount string) string {
		return f.club.NewBankRow(t, f.bankImp, fin.BankRowOpts{Date: date, Cents: cents, Description: desc, ToAccount: toAccount})
	}
	return feeRows{
		match:     row(-1250, "Transgebyr Nettbank Bedrift", ""),
		overCap:   row(-25000, "Transgebyr Nettbank Bedrift", ""),
		toAccount: row(-1000, "Transgebyr Nettbank Bedrift", "99990000001"),
		otherText: row(-1000, "Synthetic supplier payment", ""),
		incoming:  row(1000, "Transgebyr Nettbank Bedrift", ""),
	}
}

func (f *slotFixture) feesOn(t *testing.T) {
	t.Helper()
	f.autoOn(t)
	f.exec(t, `UPDATE clubs SET bank_fee_auto_book = true WHERE id = $1`, f.club.ID)
}

func (f *slotFixture) feeAudits(t *testing.T) []map[string]any {
	t.Helper()
	rows, err := f.club.Pool.Query(context.Background(),
		`SELECT details FROM audit_log WHERE club_id = $1 AND action = $2 AND details->>'rule' = 'bank_fee' ORDER BY created_at, id`,
		f.club.ID, audit.ActionBankRowAutoAssigned)
	if err != nil {
		t.Fatalf("audit rows: %v", err)
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			t.Fatalf("scan audit row: %v", err)
		}
		var d map[string]any
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatalf("audit details: %v", err)
		}
		out = append(out, d)
	}
	return out
}

// With the switch off nothing is booked and the run reports no fee result.
func TestBankFeesSwitchOffBooksNothing(t *testing.T) {
	f := newSlotFixture(t)
	f.autoOn(t)
	rows := f.seedFeeRows(t)

	res := f.runAuto(t, nil)
	if res.BankFees != nil {
		t.Errorf("BankFees = %+v with the rule off, want nil", res.BankFees)
	}
	if e := f.bankRowEntry(t, rows.match); e != "" {
		t.Errorf("fee row booked (%s) with the rule off", e)
	}
}

// A matching row books DR 7700 / CR bank as the system actor, posted and
// audited; every row outside the rule stays in Tildel; a rerun books nothing
// more.
func TestBankFeesBooksMatchOnly(t *testing.T) {
	f := newSlotFixture(t)
	f.feesOn(t)
	rows := f.seedFeeRows(t)

	res := f.runAuto(t, nil)
	if res.BankFees == nil || len(res.BankFees.Assigned) != 1 || res.BankFees.Error != "" {
		t.Fatalf("BankFees = %+v, want one booking and no error", res.BankFees)
	}
	if got := res.BankFees.ByReason[reasonOverCap]; got != 1 {
		t.Errorf("over_cap = %d, want 1 (by_reason %v)", got, res.BankFees.ByReason)
	}
	entry := f.bankRowEntry(t, rows.match)
	if entry == "" {
		t.Fatal("matching fee row not booked")
	}
	assertLines(t, f.club, entry, map[string][2]float64{BankFeeAccount: {12.5, 0}, "1920": {0, 12.5}})
	if n := f.count(t, `SELECT count(*) FROM journal_entries WHERE id = $1 AND status = 'posted' AND created_by = $2`,
		entry, f.systemActor(t)); n != 1 {
		t.Errorf("fee entry is not posted by the system actor")
	}
	for name, id := range map[string]string{
		"over cap": rows.overCap, "has to_account": rows.toAccount, "other text": rows.otherText, "incoming": rows.incoming,
	} {
		if e := f.bankRowEntry(t, id); e != "" {
			t.Errorf("%s row booked (%s), want it left in Tildel", name, e)
		}
	}
	audits := f.feeAudits(t)
	if len(audits) != 1 || audits[0]["target"] != BankFeeAccount || audits[0]["journal_entry_id"] != entry ||
		audits[0]["trigger"] != AutoBookingTriggerNightly {
		t.Errorf("fee audit rows = %v, want one for the booked entry", audits)
	}
	runs := f.autoRuns(t)
	if len(runs) != 1 || auditNum(auditSub(auditSub(runs[0].details, "bank"), "fees"), "booked") != 1 {
		t.Errorf("summary rows = %+v, want one with bank.fees.booked = 1", runs)
	}

	entries := f.entries(t)
	again := f.runAuto(t, nil)
	if again.BankFees == nil || len(again.BankFees.Assigned) != 0 {
		t.Errorf("rerun BankFees = %+v, want nothing booked", again.BankFees)
	}
	if n := f.entries(t); n != entries {
		t.Errorf("rerun made %d entries, want none", n-entries)
	}
}

// A row a person undid is left for a person: the next run counts it as
// declined and does not book it again.
func TestBankFeesUndoDeclines(t *testing.T) {
	f := newSlotFixture(t)
	f.feesOn(t)
	rows := f.seedFeeRows(t)
	if res := f.runAuto(t, nil); res.BankFees == nil || len(res.BankFees.Assigned) != 1 {
		t.Fatalf("first run BankFees = %+v, want one booking", res.BankFees)
	}
	if _, _, err := f.svc.UnassignBankRow(context.Background(), f.club.ID, f.club.Treasurer.ID, rows.match); err != nil {
		t.Fatalf("UnassignBankRow: %v", err)
	}

	res := f.runAuto(t, nil)
	if res.BankFees == nil || len(res.BankFees.Assigned) != 0 || res.BankFees.DeclinedSkipped != 1 ||
		res.BankFees.ByReason[reasonDeclined] != 1 {
		t.Errorf("BankFees after undo = %+v, want the row declined and not booked", res.BankFees)
	}
	if e := f.bankRowEntry(t, rows.match); e != "" {
		t.Errorf("declined fee row booked again (%s)", e)
	}
}

// A row in a closed year is left and its year reported as closed.
func TestBankFeesClosedPeriodLeavesRow(t *testing.T) {
	f := newSlotFixture(t)
	f.feesOn(t)
	rows := f.seedFeeRows(t)
	f.exec(t, `UPDATE fiscal_periods SET status = 'closed' WHERE club_id = $1 AND year = $2`, f.club.ID, f.club.Year)

	res := f.runAuto(t, nil)
	if res.BankFees == nil || res.BankFees.ByReason[reasonPeriodClosed] != 1 || len(res.BankFees.Assigned) != 0 {
		t.Errorf("BankFees = %+v, want the row counted as period_closed", res.BankFees)
	}
	if e := f.bankRowEntry(t, rows.match); e != "" {
		t.Errorf("row in a closed year booked (%s)", e)
	}
}

// A person's undo that lands after the rule read the row is honoured by the
// booking itself (ACC-13(b)); a person can still book the row in Tildel,
// which lifts the decline.
func TestBankFeesDeclineRaceAndPersonBooking(t *testing.T) {
	f := newSlotFixture(t)
	f.feesOn(t)
	rows := f.seedFeeRows(t)
	f.exec(t, `UPDATE bank_import_rows SET auto_declined_at = now() WHERE id = $1`, rows.match)

	ctx := context.Background()
	if _, err := f.svc.bookBankFeeRow(ctx, f.club.ID, f.systemActor(t), rows.match, "Transgebyr"); !errors.Is(err, errAutoDeclined) {
		t.Fatalf("bookBankFeeRow on a declined row = %v, want errAutoDeclined", err)
	}
	if e := f.bankRowEntry(t, rows.match); e != "" {
		t.Fatalf("declined row booked (%s)", e)
	}

	entry, err := f.svc.AssignBankRowToAccount(ctx, f.club.ID, f.club.Treasurer.ID, rows.match, BankFeeAccount, "expense", "")
	if err != nil {
		t.Fatalf("a person's booking of the declined row: %v", err)
	}
	if f.bankRowEntry(t, rows.match) != entry {
		t.Error("the person's booking did not link the row")
	}
	if n := f.count(t, `SELECT count(*) FROM bank_import_rows WHERE id = $1 AND auto_declined_at IS NULL`, rows.match); n != 1 {
		t.Error("the person's booking did not lift the decline")
	}
}

// Without an active 7700 the rule reports one error and books nothing.
func TestBankFeesInactiveAccountFailsOnce(t *testing.T) {
	f := newSlotFixture(t)
	f.feesOn(t)
	rows := f.seedFeeRows(t)
	f.exec(t, `UPDATE accounts SET is_active = false WHERE club_id = $1 AND code = $2`, f.club.ID, BankFeeAccount)

	res := f.runAuto(t, nil)
	if res.BankFees == nil || res.BankFees.Error == "" || len(res.BankFees.SkippedDetails) != 0 || !res.Failed() {
		t.Errorf("BankFees = %+v, want one error and a failed run", res.BankFees)
	}
	if e := f.bankRowEntry(t, rows.match); e != "" {
		t.Errorf("row booked to an inactive account (%s)", e)
	}
}

// A row whose year has no fiscal period is left and its year reported; the
// rule never opens a year.
func TestBankFeesNoPeriodLeavesRow(t *testing.T) {
	f := newSlotFixture(t)
	f.feesOn(t)
	date := time.Date(f.club.Year+3, 1, 31, 0, 0, 0, 0, time.UTC)
	row := f.club.NewBankRow(t, f.bankImp, fin.BankRowOpts{Date: date, Cents: -300, Description: "Transgebyr Nettbank Bedrift"})

	res := f.runAuto(t, nil)
	if res.BankFees == nil || res.BankFees.ByReason[reasonNoPeriod] != 1 {
		t.Errorf("BankFees = %+v, want the row counted as no_period", res.BankFees)
	}
	if e := f.bankRowEntry(t, row); e != "" {
		t.Errorf("row without a period booked (%s)", e)
	}
	if n := f.count(t, `SELECT count(*) FROM fiscal_periods WHERE club_id = $1 AND year = $2`, f.club.ID, date.Year()); n != 0 {
		t.Errorf("the rule opened year %d", date.Year())
	}
}
