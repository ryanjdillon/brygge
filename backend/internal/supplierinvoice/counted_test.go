package supplierinvoice

import (
	"context"
	"testing"

	"github.com/brygge-klubb/brygge/internal/testutil/fin"

	"github.com/jackc/pgx/v5"
)

// An invoice a power billing round counts keeps its amount, kWh and period
// and cannot be deleted; its supplier and number may still be corrected
// (BRY-737).
func TestCountedInvoiceKeepsItsCost(t *testing.T) {
	c := newClub(t)
	ctx := context.Background()
	s := newSupplier(t, c, "Kraftselskapet AS", "6300")
	inv := completeInvoice(t, c, "gg01", s.ID, "55001", "2026-03-05", "2026-03-20", 900, "")
	var roundID string
	must(t, c.Pool.QueryRow(ctx,
		`INSERT INTO power_billing_rounds (club_id, period_start, period_end) VALUES ($1, '2026-01-01', '2026-03-31') RETURNING id`,
		c.ID).Scan(&roundID))
	_, err := c.Pool.Exec(ctx,
		`INSERT INTO power_billing_round_supplier_invoices (round_id, invoice_id, club_id, amount) VALUES ($1, $2, $3, 900)`,
		roundID, inv.ID, c.ID)
	must(t, err)

	got, err := GetInvoice(ctx, c.Pool, c.ID, inv.ID)
	must(t, err)
	if got.PowerRoundID == nil || *got.PowerRoundID != roundID {
		t.Fatalf("power round = %v", got.PowerRoundID)
	}
	in := InvoiceInput{
		SupplierID: s.ID, InvoiceNumber: "55001-A", InvoiceDate: "2026-03-05", DueDate: "2026-03-21",
		PeriodFrom: "2026-02-01", PeriodTo: "2026-02-28", Amount: ptr(900.0),
	}
	_, err = update(t, c, inv.ID, in)
	must(t, err)
	in.Amount = ptr(950.0)
	_, err = update(t, c, inv.ID, in)
	wantCode(t, err, CodeInvoiceCounted)
	err = inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, err := DeleteInvoice(ctx, tx, c.ID, inv.ID)
		return err
	})
	wantCode(t, err, CodeInvoiceCounted)
}

// A confirm refuses to link an invoice one power round counts to a bank row
// another round counts: the payment would count in both (BRY-737).
func TestConfirmRefusesAPowerDoubleCount(t *testing.T) {
	c := newClub(t)
	ctx := context.Background()
	s := newSupplier(t, c, "Kraftselskapet AS", "6300")
	inv := completeInvoice(t, c, "hh01", s.ID, "57001", "2026-03-05", "2026-03-20", 700, "")
	row := c.NewBankRow(t, c.NewBankImport(t), fin.BankRowOpts{Date: day("2026-03-20"), Cents: -70000})
	var issued, draft string
	must(t, c.Pool.QueryRow(ctx,
		`INSERT INTO power_billing_rounds (club_id, period_start, period_end, status, issued_at, unit_price, base_rate,
		                                   cost_total, purchased_kwh, due_date)
		 VALUES ($1, '2025-10-01', '2026-02-28', 'issued', now(), 1, 1, 700, 700, '2026-03-31') RETURNING id`,
		c.ID).Scan(&issued))
	must(t, c.Pool.QueryRow(ctx,
		`INSERT INTO power_billing_rounds (club_id, period_start, period_end) VALUES ($1, '2026-02-28', '2026-06-30') RETURNING id`,
		c.ID).Scan(&draft))
	_, err := c.Pool.Exec(ctx,
		`INSERT INTO power_billing_round_supplier_invoices (round_id, invoice_id, club_id, amount) VALUES ($1, $2, $3, 700)`,
		issued, inv.ID, c.ID)
	must(t, err)
	_, err = c.Pool.Exec(ctx,
		`INSERT INTO power_billing_round_bank_rows (round_id, bank_row_id, club_id, amount) VALUES ($1, $2, $3, 700)`,
		draft, row, c.ID)
	must(t, err)
	_, err = confirm(t, c, inv.ID, row)
	wantCode(t, err, CodePowerDoubleCount)

	// In the same round the link is allowed.
	_, err = c.Pool.Exec(ctx, `UPDATE power_billing_round_bank_rows SET round_id = $1 WHERE bank_row_id = $2`, issued, row)
	must(t, err)
	_, err = confirm(t, c, inv.ID, row)
	must(t, err)
}

// The first Fjordkraft upload makes the supplier with no expense account:
// the parser's 6300 is only a suggestion until the treasurer saves it.
func TestParsedSupplierWaitsForTheTreasurersAccount(t *testing.T) {
	c := newClub(t)
	ctx := context.Background()
	inv, err := upload(t, c, "jj01", fixtureText())
	must(t, err)
	if inv.ParseSource != SourceParsed || inv.SupplierID == nil {
		t.Fatalf("upload = %+v", inv)
	}
	s, err := GetSupplier(ctx, c.Pool, c.ID, *inv.SupplierID)
	must(t, err)
	if s.AccountCode != "" || s.SuggestedAccount != "6300" || s.ParserKey != "fjordkraft" {
		t.Fatalf("supplier = %+v", s)
	}
	row := c.NewBankRow(t, c.NewBankImport(t), fin.BankRowOpts{Date: day("2026-03-20"), Cents: -245560})
	_, err = confirm(t, c, inv.ID, row)
	wantCode(t, err, CodeAccountMissing)

	must(t, inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, _, err := UpdateSupplier(ctx, tx, c.ID, s.ID, SupplierInput{Name: s.Name, AccountCode: s.SuggestedAccount})
		return err
	}))
	_, err = confirm(t, c, inv.ID, row)
	must(t, err)
}
