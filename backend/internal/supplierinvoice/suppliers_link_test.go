package supplierinvoice

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog"

	"github.com/brygge-klubb/brygge/internal/accounting"
	"github.com/brygge-klubb/brygge/internal/testutil/fin"
)

// The link rule a supplier stores (BRY-762) is normalised and validated, an
// update that leaves it out keeps it, and Tildel's list links rows by it.
func TestSupplierLinkRule(t *testing.T) {
	c := newClub(t)
	var s Supplier
	must(t, inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) (err error) {
		s, err = CreateSupplier(ctx, tx, c.ID, SupplierInput{
			Name: "Synthetic Power AS", AccountCode: "6300",
			BankAccounts:     ptr([]string{"1111.22.22333", " ", "11112222333"}),
			CounterpartMatch: ptr("  synthpower "),
		})
		return err
	}))
	if len(s.BankAccounts) != 1 || s.BankAccounts[0] != "11112222333" || s.CounterpartMatch != "synthpower" {
		t.Fatalf("supplier = %+v, want one digits-only account and a trimmed match", s)
	}

	// An update with only the name and account keeps the rule.
	var after Supplier
	must(t, inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) (err error) {
		_, after, err = UpdateSupplier(ctx, tx, c.ID, s.ID, SupplierInput{Name: s.Name, AccountCode: "6300"})
		return err
	}))
	if len(after.BankAccounts) != 1 || after.CounterpartMatch != "synthpower" {
		t.Fatalf("after update = %+v, want the rule kept", after)
	}

	for _, in := range []SupplierInput{
		{Name: s.Name, BankAccounts: ptr([]string{"12-34"})},
		{Name: s.Name, BankAccounts: ptr([]string{
			"10000000001", "10000000002", "10000000003", "10000000004", "10000000005", "10000000006",
			"10000000007", "10000000008", "10000000009", "10000000010", "10000000011",
		})},
	} {
		err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
			_, _, err := UpdateSupplier(ctx, tx, c.ID, s.ID, in)
			return err
		})
		wantCode(t, err, CodeInvalidBankAccount)
	}
	err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, _, err := UpdateSupplier(ctx, tx, c.ID, s.ID, SupplierInput{Name: s.Name, CounterpartMatch: ptr("ab")})
		return err
	})
	wantCode(t, err, CodeInvalidCounterpartMatch)

	// Tildel: one row paid to the account, one by name, one unrelated, one
	// incoming from the same account.
	imp := c.NewBankImport(t)
	byAccount := c.NewBankRow(t, imp, fin.BankRowOpts{Cents: -125000, ToAccount: "1111.22.22333", Counterpart: "Other Name"})
	byName := c.NewBankRow(t, imp, fin.BankRowOpts{Cents: -48050, Counterpart: "SYNTHPOWER NORGE"})
	other := c.NewBankRow(t, imp, fin.BankRowOpts{Cents: -9900, Counterpart: "Someone Else", ToAccount: "99990000111"})
	incoming := c.NewBankRow(t, imp, fin.BankRowOpts{Cents: 5000, FromAccount: "11112222333", Counterpart: "synthpower"})

	svc := accounting.NewService(c.Pool, nil, zerolog.Nop())
	rows, err := svc.ListUnmatchedBankRows(context.Background(), c.ID, "", "", 0, 50, 0)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	got := map[string]accounting.BankRowSummary{}
	for _, r := range rows {
		got[r.ID] = r
	}
	for _, id := range []string{byAccount, byName} {
		r := got[id]
		if r.SupplierID != s.ID || r.SupplierName != "Synthetic Power AS" || r.SupplierAccountCode != "6300" {
			t.Errorf("row %s supplier = %q %q %q, want the supplier", id, r.SupplierID, r.SupplierName, r.SupplierAccountCode)
		}
	}
	for _, id := range []string{other, incoming} {
		if r := got[id]; r.SupplierID != "" {
			t.Errorf("row %s linked to %q, want no supplier", id, r.SupplierID)
		}
	}
}
