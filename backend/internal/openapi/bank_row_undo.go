package openapi

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

// «Angre bilag»: the undo of a booked bank row (BRY-735, ACC-22). Amounts
// are in kr.

type BankUndoEntry struct {
	ID          string  `json:"id" format:"uuid"`
	EntryNumber int     `json:"entry_number"`
	Status      string  `json:"status" enum:"draft,posted,voided" doc:"posted: reversed by a new bilag; draft: deleted (never in the ledger); voided: already reversed, skipped"`
	EntryDate   string  `json:"entry_date" format:"date"`
	Amount      float64 `json:"amount" doc:"The bilag's total debit"`
	Description string  `json:"description"`
}

type BankUndoRow struct {
	ID          string  `json:"id" format:"uuid"`
	RowDate     string  `json:"row_date" format:"date"`
	Amount      float64 `json:"amount"`
	Description string  `json:"description"`
	Dismissed   bool    `json:"dismissed" doc:"The incoming side of a refund pair: it keeps its dismissal and goes back to the Refusjoner list, not Tildel"`
}

type BankUndoFaktura struct {
	ID            string `json:"id" format:"uuid"`
	InvoiceNumber int    `json:"invoice_number"`
}

type BankUndoSupplierInvoice struct {
	ID            string   `json:"id" format:"uuid"`
	Supplier      string   `json:"supplier"`
	InvoiceNumber string   `json:"invoice_number"`
	Amount        *float64 `json:"amount"`
}

type BankUndoPreview struct {
	Entries          []BankUndoEntry           `json:"entries"`
	Rows             []BankUndoRow             `json:"rows"`
	Fakturas         []BankUndoFaktura         `json:"fakturas" doc:"Fakturas whose bank payment is removed, so they read as unpaid"`
	SupplierInvoices []BankUndoSupplierInvoice `json:"supplier_invoices" doc:"Supplier invoices unlinked from the bilag; they wait for a bank payment again and keep their PDF"`
	VippsRows        int                       `json:"vipps_rows" doc:"Vipps rows of a legacy settlement released with the row"`
	StripePayout     bool                      `json:"stripe_payout" doc:"A Stripe payout clearing is released"`
	RefusalCode      string                    `json:"refusal_code,omitempty" enum:"period_closed,reference_period,power_round,faktura_credit,faktura_refund,faktura_membership,provider_entry,row_changed" doc:"Set when the undo would be refused; nothing can be undone then"`
	Refusal          string                    `json:"refusal,omitempty" doc:"Why, as a Norwegian sentence"`
}

type BankUndoRequest struct {
	Confirm bool `json:"confirm" doc:"Must be true"`
}

type BankUndoResult struct {
	Status           string                    `json:"status" enum:"unassigned"`
	Entries          []BankUndoEntry           `json:"entries"`
	Rows             []BankUndoRow             `json:"rows"`
	Fakturas         []BankUndoFaktura         `json:"fakturas"`
	SupplierInvoices []BankUndoSupplierInvoice `json:"supplier_invoices"`
}

func registerBankRowUndoOps(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "admin-preview-bank-row-undo",
		Method:      http.MethodGet,
		Path:        "/api/v1/admin/accounting/bank-rows/{rowID}/unassign-preview",
		Tags:        []string{"Admin", "Accounting"},
		Summary:     "What «Angre bilag» on a booked bank row would reverse and release (treasurer/admin, fresh TOTP)",
		Description: "A dry run of the undo: it runs in a transaction that is rolled back. 200 the preview, with `refusal_code` set when the undo would be refused; 404 no such row; 409 `not_booked` when the row has no bilag.",
		Security:    BearerSecurity,
	}, stub[struct {
		RowID string `path:"rowID" format:"uuid"`
	}, struct{ Body BankUndoPreview }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-undo-bank-row",
		Method:      http.MethodPost,
		Path:        "/api/v1/admin/accounting/bank-rows/{rowID}/unassign",
		Tags:        []string{"Admin", "Accounting"},
		Summary:     "«Angre bilag»: reverse a booked bank row's bilag and put the row back in Tildel (treasurer/admin, fresh TOTP)",
		Description: "One transaction: each posted bilag gets a reversing bilag in its own (open) period and stays in the ledger; a draft is deleted. The row, its faktura siblings, rows on the same bilag and the other row of a refund pair are released and declined for the automatic booking. Fakturas the bilag settled read as unpaid, supplier invoices linked to it wait for a payment again, and a Stripe payout clearing is released. 200 what was undone; 404 no such row; 409 with a `code`: `not_booked`, `period_closed`, `reference_period`, `power_round`, `faktura_credit`, `faktura_refund`, `faktura_membership`, `provider_entry`, `row_changed` (nothing changed).",
		Security:    BearerSecurity,
	}, stub[struct {
		RowID string `path:"rowID" format:"uuid"`
		Body  BankUndoRequest
	}, struct{ Body BankUndoResult }]())
}
