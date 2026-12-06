package supplierinvoice

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/brygge-klubb/brygge/internal/accounting"
)

// Booking refusal codes (BRY-731).
const (
	CodeInvoiceIncomplete = "invoice_incomplete"
	CodeReferencePeriod   = "reference_period"
	CodeAccountMissing    = "supplier_account_missing"
	CodeNotCandidate      = "bank_row_not_candidate"
	CodeBankRowTaken      = "bank_row_taken"
	CodeBookingRefused    = "booking_refused"
	// CodePowerDoubleCount: a power billing round counts the invoice and
	// another round counts the bank row; linking them would count one
	// payment in two rounds (BRY-737).
	CodePowerDoubleCount = "invoice_bank_row_counted"
)

// ConfirmResult is what a confirmed match did.
type ConfirmResult struct {
	InvoiceID      string `json:"invoice_id"`
	BankRowID      string `json:"bank_row_id"`
	JournalEntryID string `json:"journal_entry_id"`
	EntryNumber    int    `json:"entry_number"`
	AccountCode    string `json:"account_code"`
	// Linked: the row was booked before (Tildel), so the invoice is linked
	// to that bilag and nothing new is posted.
	Linked bool `json:"linked"`
	// NeedsVoucher: the bilag has no voucher and may take the invoice PDF
	// (posted, outside a reference year).
	NeedsVoucher bool   `json:"-"`
	Description  string `json:"-"`
}

// bookingText is the bilag's description: the supplier, the invoice number
// and, when known, the usage period.
func bookingText(inv Invoice) string {
	s := fmt.Sprintf("%s faktura %s", inv.SupplierName, inv.InvoiceNumber)
	if inv.PeriodFrom != nil && inv.PeriodTo != nil {
		s += fmt.Sprintf(", %s–%s", noDate(*inv.PeriodFrom), noDate(*inv.PeriodTo))
	}
	return s
}

// noDate turns YYYY-MM-DD into dd.mm.yyyy.
func noDate(iso string) string {
	p := strings.Split(iso, "-")
	if len(p) != 3 {
		return iso
	}
	return p[2] + "." + p[1] + "." + p[0]
}

// Confirm books a confirmed (invoice, bank row) match on tx, which the
// caller commits. The pair must still be a candidate (candidateSQL). An
// unbooked row is booked through the Tildel path
// (accounting.AssignBankRowToAccountTx): debit the supplier's expense
// account, credit the bank, dated the bank date, posted. A row a Tildel
// "Lag bilag" booked before is linked as it is. Either way the invoice
// gets the bilag and the row. The caller then attaches the PDF when
// NeedsVoucher (LinkVoucherTx).
func Confirm(ctx context.Context, tx pgx.Tx, clubID, actorID, invoiceID, rowID string) (ConfirmResult, error) {
	inv, err := lockInvoice(ctx, tx, clubID, invoiceID)
	if err != nil {
		return ConfirmResult{}, err
	}
	switch inv.Status {
	case StatusBooked:
		return ConfirmResult{}, refuse(CodeInvoiceBooked, "the invoice is booked")
	case StatusIncomplete:
		return ConfirmResult{}, refuse(CodeInvoiceIncomplete, "the invoice lacks a field the booking needs")
	case StatusReference:
		return ConfirmResult{}, refuse(CodeReferencePeriod, "the invoice is in a reference year; it is kept, not booked")
	}
	s, err := GetSupplier(ctx, tx, clubID, *inv.SupplierID)
	if err != nil {
		return ConfirmResult{}, err
	}
	if s.AccountCode == "" {
		return ConfirmResult{}, refuse(CodeAccountMissing, "choose and save the supplier's expense account first")
	}
	if err := checkExpenseAccount(ctx, tx, clubID, s.AccountCode); err != nil {
		return ConfirmResult{}, err
	}
	pairs, err := listPairs(ctx, tx, clubID, &inv.ID, &rowID)
	if err != nil {
		return ConfirmResult{}, err
	}
	if len(pairs) != 1 {
		return ConfirmResult{}, refuse(CodeNotCandidate, "the bank row does not fit the invoice (amount, date or already used)")
	}
	row := pairs[0].row
	if err := refusePowerDoubleCount(ctx, tx, inv.ID, row.ID); err != nil {
		return ConfirmResult{}, err
	}
	res := ConfirmResult{InvoiceID: inv.ID, BankRowID: row.ID, AccountCode: s.AccountCode, Description: bookingText(inv)}

	// A link left by a voided bilag (an undone booking) does not hold the
	// row any more.
	if _, err := tx.Exec(ctx,
		`UPDATE supplier_invoices SET bank_import_row_id = NULL, journal_entry_id = NULL, booked_at = NULL,
		        booked_by = NULL, updated_at = now()
		  WHERE club_id = $1 AND bank_import_row_id = $2 AND id <> $3`, clubID, row.ID, inv.ID); err != nil {
		return ConfirmResult{}, err
	}

	if row.BookedEntryID != nil {
		res.JournalEntryID, res.Linked = *row.BookedEntryID, true
	} else {
		entryID, err := accounting.AssignBankRowToAccountTx(ctx, tx, clubID, actorID, row.ID, s.AccountCode, "expense", res.Description)
		if errors.Is(err, accounting.ErrReferencePeriod) {
			return ConfirmResult{}, refuse(CodeReferencePeriod, "the bank row is in a reference year")
		}
		if err != nil {
			return ConfirmResult{}, &Error{Code: CodeBookingRefused, Message: err.Error()}
		}
		res.JournalEntryID = entryID
	}

	var actor *string
	if actorID != "" {
		actor = &actorID
	}
	_, err = tx.Exec(ctx,
		`UPDATE supplier_invoices
		    SET journal_entry_id = $3, bank_import_row_id = $4, booked_at = now(), booked_by = $5, updated_at = now()
		  WHERE club_id = $1 AND id = $2`, clubID, inv.ID, res.JournalEntryID, row.ID, actor)
	if isUniqueViolation(err, "idx_supplier_invoices_bank_row") {
		return ConfirmResult{}, refuse(CodeBankRowTaken, "another invoice uses the bank row")
	}
	if err != nil {
		return ConfirmResult{}, err
	}
	err = tx.QueryRow(ctx,
		`SELECT je.entry_number, je.status = 'posted' AND COALESCE(je.attachment_url, '') = ''
		        AND `+accounting.NotReferenceEntrySQL("je")+`
		   FROM journal_entries je WHERE je.id = $1 AND je.club_id = $2`,
		res.JournalEntryID, clubID).Scan(&res.EntryNumber, &res.NeedsVoucher)
	return res, err
}

// LinkVoucherTx sets the bilag's voucher to key when it has none and the
// bilag may take one (accounting.LinkFirstVoucherTx). It reports whether it
// did.
func LinkVoucherTx(ctx context.Context, tx pgx.Tx, clubID, entryID, key string) (bool, error) {
	return accounting.LinkFirstVoucherTx(ctx, tx, clubID, entryID, key)
}

// refusePowerDoubleCount refuses a link between an invoice one power round
// counts and a bank row another round counts: each round would count the
// same payment. In one round the link is fine: the round then leaves the
// row out of its bank cost (power.coveredRowSQL).
func refusePowerDoubleCount(ctx context.Context, tx pgx.Tx, invoiceID, rowID string) error {
	var clash bool
	err := tx.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM power_billing_round_supplier_invoices i
		                  JOIN power_billing_round_bank_rows b ON b.bank_row_id = $2 AND b.round_id <> i.round_id
		                 WHERE i.invoice_id = $1)`, invoiceID, rowID).Scan(&clash)
	if err != nil {
		return err
	}
	if clash {
		return refuse(CodePowerDoubleCount, "a power billing round counts the invoice and another round counts the bank row")
	}
	return nil
}
