package supplierinvoice

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"

	"github.com/brygge-klubb/brygge/internal/accounting"
	"github.com/brygge-klubb/brygge/internal/testutil"
	"github.com/brygge-klubb/brygge/internal/testutil/fin"
)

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

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// newClub is a club with the standard chart of accounts (6300 and friends).
func newClub(t *testing.T) *fin.Club {
	t.Helper()
	testutil.SkipIfNoDB(t)
	pool := testutil.SetupTestDB(t)
	svc := accounting.NewService(pool, nil, zerolog.Nop())
	return fin.NewClub(t, pool, fin.WithKontoplan(svc.SeedKontoplan))
}

func ptr[T any](v T) *T { return &v }

// upload stores a synthetic upload with the given text layer.
func upload(t *testing.T, c *fin.Club, sha, text string) (Invoice, error) {
	t.Helper()
	var inv Invoice
	err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) (err error) {
		inv, err = CreateInvoice(ctx, tx, c.ID, NewInvoice{
			PDFKey: "clubs/" + c.ID + "/supplier-invoices/" + sha + "-faktura.pdf", PDFFilename: "faktura.pdf",
			PDFSize: 1234, PDFSHA256: sha, Text: text, CreatedBy: c.Treasurer.ID,
		})
		return err
	})
	return inv, err
}

func newSupplier(t *testing.T, c *fin.Club, name, account string) Supplier {
	t.Helper()
	var s Supplier
	must(t, inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) (err error) {
		s, err = CreateSupplier(ctx, tx, c.ID, SupplierInput{Name: name, AccountCode: account})
		return err
	}))
	return s
}

func update(t *testing.T, c *fin.Club, id string, in InvoiceInput) (Invoice, error) {
	t.Helper()
	var after Invoice
	err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) (err error) {
		_, after, err = UpdateInvoice(ctx, tx, c.ID, id, in)
		return err
	})
	return after, err
}

func TestSuppliers(t *testing.T) {
	c := newClub(t)
	s := newSupplier(t, c, "Kraftselskapet AS", "6300")
	if s.AccountName == "" || s.ParserKey != "" {
		t.Fatalf("supplier = %+v", s)
	}
	err := inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, err := CreateSupplier(ctx, tx, c.ID, SupplierInput{Name: "kraftselskapet as"})
		return err
	})
	wantCode(t, err, CodeNameTaken)
	// A revenue account is not a cost account.
	err = inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, err := CreateSupplier(ctx, tx, c.ID, SupplierInput{Name: "Other", AccountCode: "3000"})
		return err
	})
	wantCode(t, err, CodeInvalidAccount)
	err = inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, err := CreateSupplier(ctx, tx, c.ID, SupplierInput{Name: "  "})
		return err
	})
	wantCode(t, err, CodeInvalidName)

	// A supplier with an invoice cannot be deleted.
	inv, err := upload(t, c, "aa01", "")
	must(t, err)
	_, err = update(t, c, inv.ID, InvoiceInput{SupplierID: s.ID})
	must(t, err)
	err = inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, err := DeleteSupplier(ctx, tx, c.ID, s.ID)
		return err
	})
	wantCode(t, err, CodeSupplierHasRecord)

	list, err := ListSuppliers(context.Background(), c.Pool, c.ID)
	must(t, err)
	if len(list) != 1 || list[0].InvoiceCount != 1 {
		t.Fatalf("suppliers = %+v", list)
	}
}

func TestInvoiceManualEntry(t *testing.T) {
	c := newClub(t)
	s := newSupplier(t, c, "Kraftselskapet AS", "6300")

	// An upload with no text layer waits for entry.
	inv, err := upload(t, c, "bb01", "")
	must(t, err)
	if inv.Status != StatusIncomplete || inv.ParseSource != SourceManual || len(inv.Missing) != 5 {
		t.Fatalf("new invoice = %+v", inv)
	}

	// Bad values are refused.
	for _, tc := range []struct {
		in   InvoiceInput
		code string
	}{
		{InvoiceInput{InvoiceDate: "4.7.2026"}, CodeInvalidDate},
		{InvoiceInput{Amount: ptr(-1.0)}, CodeInvalidAmount},
		{InvoiceInput{KWh: ptr(0.0)}, CodeInvalidKWh},
		{InvoiceInput{KID: "12a4"}, CodeInvalidKID},
		{InvoiceInput{PeriodFrom: "2026-06-01"}, CodeInvalidPeriod},
		{InvoiceInput{PeriodFrom: "2026-06-30", PeriodTo: "2026-06-01"}, CodeInvalidPeriod},
		{InvoiceInput{SupplierID: "00000000-0000-0000-0000-000000000000"}, CodeSupplierNotFound},
	} {
		_, err := update(t, c, inv.ID, tc.in)
		wantCode(t, err, tc.code)
	}

	full := InvoiceInput{
		SupplierID: s.ID, InvoiceNumber: "900001", InvoiceDate: "2026-07-04", DueDate: "2026-07-20",
		PeriodFrom: "2026-06-01", PeriodTo: "2026-06-30", Amount: ptr(1234.567), KID: "9000 0100 1",
		KWh: ptr(812.5),
	}
	got, err := update(t, c, inv.ID, full)
	must(t, err)
	if got.Status != StatusUnmatched || len(got.Missing) != 0 || *got.Amount != 1234.57 || got.KID != "900001001" ||
		*got.PeriodTo != "2026-06-30" || got.SupplierName != "Kraftselskapet AS" {
		t.Fatalf("entered invoice = %+v", got)
	}

	// The same supplier's number on a second invoice is a duplicate.
	other, err := upload(t, c, "bb02", "")
	must(t, err)
	full.InvoiceNumber = "900001"
	_, err = update(t, c, other.ID, full)
	wantCode(t, err, CodeDuplicateNumber)
	if e := err.(*Error); e.ExistingID != inv.ID {
		t.Fatalf("duplicate points at %q, want %q", e.ExistingID, inv.ID)
	}

	// The same file twice is a duplicate.
	_, err = upload(t, c, "bb01", "")
	wantCode(t, err, CodeDuplicatePDF)

	// Filters.
	ctx := context.Background()
	list, err := ListInvoices(ctx, c.Pool, c.ID, ListFilter{Status: StatusIncomplete})
	must(t, err)
	if len(list) != 1 || list[0].ID != other.ID {
		t.Fatalf("incomplete = %+v", list)
	}
	list, err = ListInvoices(ctx, c.Pool, c.ID, ListFilter{SupplierID: s.ID, Year: 2026})
	must(t, err)
	if len(list) != 1 || list[0].ID != inv.ID {
		t.Fatalf("by supplier and year = %+v", list)
	}

	// Delete.
	must(t, inTx(t, c.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, err := DeleteInvoice(ctx, tx, c.ID, other.ID)
		return err
	}))
	_, err = GetInvoice(ctx, c.Pool, c.ID, other.ID)
	wantCode(t, err, CodeNotFound)
}

// An invoice dated in a reference year is kept but never matched or booked.
func TestInvoiceInReferenceYear(t *testing.T) {
	c := newClub(t)
	s := newSupplier(t, c, "Kraftselskapet AS", "6300")
	_, err := c.Pool.Exec(context.Background(),
		`INSERT INTO fiscal_periods (club_id, year, start_date, end_date, status, reference_only)
		 VALUES ($1, 2025, '2025-01-01', '2025-12-31', 'open', true)`, c.ID)
	must(t, err)
	inv, err := upload(t, c, "cc01", "")
	must(t, err)
	got, err := update(t, c, inv.ID, InvoiceInput{
		SupplierID: s.ID, InvoiceNumber: "800001", InvoiceDate: "2025-11-04", DueDate: "2025-11-20", Amount: ptr(500.0),
	})
	must(t, err)
	if got.Status != StatusReference {
		t.Fatalf("status = %s, want reference", got.Status)
	}
}
