package openapi

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

// Supplier invoices (BRY-730). Behind the accounting feature: reads for
// every accounting reader, writes for treasurer or admin with a fresh TOTP.

type Supplier struct {
	ID               string   `json:"id" format:"uuid"`
	Name             string   `json:"name"`
	ParserKey        string   `json:"parser_key" doc:"The PDF parser that recognises the supplier's invoices; empty for none."`
	AccountCode      string   `json:"account_code" doc:"The expense account its invoices book to; empty until set."`
	AccountName      string   `json:"account_name"`
	InvoiceCount     int      `json:"invoice_count"`
	SuggestedAccount string   `json:"suggested_account" doc:"The parser's suggested expense account for a supplier with none, when the club's chart has it. Nothing books until the treasurer saves an account."`
	BankAccounts     []string `json:"bank_accounts" nullable:"false" doc:"Creditor account numbers, digits only. An outgoing bank row paid to one of them belongs to the supplier in Tildel."`
	CounterpartMatch string   `json:"counterpart_match" doc:"Text a bank row's counterpart contains (case-blind), used when no account number matches; empty for none."`
}

type SuppliersResponse struct {
	Items []Supplier `json:"items" nullable:"false"`
}

type SupplierRequest struct {
	Name             string   `json:"name" minLength:"1" maxLength:"100"`
	AccountCode      string   `json:"account_code" doc:"An active expense account, or empty."`
	BankAccounts     []string `json:"bank_accounts,omitempty" nullable:"false" maxItems:"10" doc:"Creditor account numbers; only the digits are kept, 6 to 34 each. Left out: an update keeps the stored list."`
	CounterpartMatch *string  `json:"counterpart_match,omitempty" maxLength:"100" doc:"Text a bank row's counterpart contains, 3 to 100 characters, or empty for none. Left out: an update keeps the stored text."`
}

type SupplierInvoice struct {
	ID             string   `json:"id" format:"uuid"`
	SupplierID     *string  `json:"supplier_id" format:"uuid"`
	SupplierName   string   `json:"supplier_name"`
	InvoiceNumber  string   `json:"invoice_number"`
	InvoiceDate    *string  `json:"invoice_date" format:"date"`
	DueDate        *string  `json:"due_date" format:"date"`
	PeriodFrom     *string  `json:"period_from" format:"date" doc:"First day of the usage period the invoice bills."`
	PeriodTo       *string  `json:"period_to" format:"date" doc:"Last day of the usage period (inclusive)."`
	Amount         *float64 `json:"amount" doc:"The amount to pay, kr."`
	KID            string   `json:"kid"`
	KWh            *float64 `json:"kwh"`
	PDFFilename    string   `json:"pdf_filename"`
	PDFSize        int64    `json:"pdf_size"`
	ParseSource    string   `json:"parse_source" enum:"parsed,manual"`
	ParseError     string   `json:"parse_error" enum:",no_text,timeout,failed" doc:"Why the PDF's text was not read: no_text (a scan or unreadable file), timeout or failed (the reader was stopped at its time or memory limit). Empty when it was read."`
	ParserKey      string   `json:"parser_key"`
	Status         string   `json:"status" enum:"incomplete,unmatched,reference,booked" doc:"incomplete: a field the booking needs is missing. reference: dated in a reference year, never booked."`
	Missing        []string `json:"missing" nullable:"false" enum:"supplier,invoice_number,invoice_date,due_date,amount"`
	JournalEntryID *string  `json:"journal_entry_id" format:"uuid" doc:"The posted bilag that books the invoice."`
	EntryNumber    *int     `json:"entry_number"`
	BankRowID      *string  `json:"bank_row_id" format:"uuid" doc:"The bank row that paid it."`
	BankRowDate    *string  `json:"bank_row_date" format:"date"`
	PowerRoundID   *string  `json:"power_round_id" format:"uuid" doc:"The power billing round that counts the invoice (BRY-737)."`
	CreatedAt      string   `json:"created_at" format:"date-time"`
}

type SupplierInvoicesResponse struct {
	Items []SupplierInvoice `json:"items" nullable:"false"`
}

type SupplierInvoiceInput struct {
	SupplierID    string   `json:"supplier_id" doc:"Empty clears it."`
	InvoiceNumber string   `json:"invoice_number" maxLength:"40"`
	InvoiceDate   string   `json:"invoice_date" doc:"YYYY-MM-DD, or empty."`
	DueDate       string   `json:"due_date" doc:"YYYY-MM-DD, or empty."`
	PeriodFrom    string   `json:"period_from" doc:"YYYY-MM-DD, or empty. Set both ends or neither."`
	PeriodTo      string   `json:"period_to" doc:"YYYY-MM-DD, or empty."`
	Amount        *float64 `json:"amount" doc:"Above 0, or null."`
	KID           string   `json:"kid" doc:"Digits; spaces are dropped."`
	KWh           *float64 `json:"kwh" doc:"Above 0, or null."`
}

type SupplierInvoiceUploadResult struct {
	Filename   string           `json:"filename"`
	Status     string           `json:"status" enum:"created,duplicate,refused"`
	Code       string           `json:"code,omitempty" doc:"duplicate_pdf, duplicate_number, file_too_large, not_pdf, unreadable, upload_failed, internal."`
	Error      string           `json:"error,omitempty"`
	ExistingID string           `json:"existing_id,omitempty" format:"uuid" doc:"The stored invoice a duplicate points at."`
	Invoice    *SupplierInvoice `json:"invoice,omitempty"`
}

type SupplierInvoiceUploadResponse struct {
	Results []SupplierInvoiceUploadResult `json:"results" nullable:"false"`
}

type SignedURLResponse struct {
	URL string `json:"url" doc:"A link valid for one hour."`
}

type supplierInvoicePath struct {
	InvoiceID string `path:"invoiceID"`
}

type supplierPath struct {
	SupplierID string `path:"supplierID"`
}

func registerSupplierInvoiceOps(api huma.API) {
	const errors = " Refusals carry a `code`: 400 `invalid_name`, `invalid_account`, `invalid_number`, `invalid_date`, `invalid_amount`, `invalid_kid`, `invalid_kwh`, `invalid_period`; 404 `not_found`, `supplier_not_found`; 409 `name_taken`, `duplicate_number` (with `existing_id`), `invoice_booked`, `invoice_counted` (a power round counts it: its amount, kWh and period cannot change, nor can it be deleted), `supplier_has_invoices`."
	tags := []string{"Admin", "Accounting", "Supplier invoices"}
	const writers = " (treasurer, admin; fresh TOTP)"
	const base = "/api/v1/admin/accounting"

	huma.Register(api, huma.Operation{
		OperationID: "admin-list-supplier-invoices", Method: http.MethodGet, Path: base + "/supplier-invoices",
		Tags: tags, Summary: "The club's supplier invoices, newest first (undated first)", Security: BearerSecurity,
	}, stub[struct {
		Status     string `query:"status" enum:"incomplete,unmatched,reference,booked"`
		SupplierID string `query:"supplier_id"`
		Year       int    `query:"year" doc:"Year of the invoice date."`
	}, struct{ Body SupplierInvoicesResponse }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-upload-supplier-invoices", Method: http.MethodPost, Path: base + "/supplier-invoices/upload",
		Tags: tags, Summary: "Upload a batch of supplier invoice PDFs" + writers,
		Description: "multipart/form-data, field `files` (repeated): PDFs of at most 10 MB, at most 20 files and 60 MB per request. " +
			"Each file has its own result; a duplicate (the same file, or the same supplier's invoice number) is reported and not stored twice. " +
			"400 `no_files`, `too_many_files`, `upload_too_large`; 503 without object storage.",
		Security: BearerSecurity,
	}, stub[struct{}, struct{ Body SupplierInvoiceUploadResponse }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-get-supplier-invoice", Method: http.MethodGet, Path: base + "/supplier-invoices/{invoiceID}",
		Tags: tags, Summary: "One supplier invoice", Security: BearerSecurity,
	}, stub[supplierInvoicePath, struct{ Body SupplierInvoice }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-get-supplier-invoice-pdf", Method: http.MethodGet, Path: base + "/supplier-invoices/{invoiceID}/pdf",
		Tags: tags, Summary: "A short-lived link to the invoice's PDF", Security: BearerSecurity,
	}, stub[supplierInvoicePath, struct{ Body SignedURLResponse }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-update-supplier-invoice", Method: http.MethodPut, Path: base + "/supplier-invoices/{invoiceID}",
		Tags: tags, Summary: "Enter or correct an unbooked invoice's fields" + writers,
		Description: "Replaces every field; the parse source becomes manual." + errors, Security: BearerSecurity,
	}, stub[struct {
		InvoiceID string `path:"invoiceID"`
		Body      SupplierInvoiceInput
	}, struct{ Body SupplierInvoice }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-delete-supplier-invoice", Method: http.MethodDelete, Path: base + "/supplier-invoices/{invoiceID}",
		Tags: tags, DefaultStatus: http.StatusNoContent, Summary: "Delete an unbooked invoice and its PDF" + writers,
		Description: errors, Security: BearerSecurity,
	}, stub[supplierInvoicePath, struct{}]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-list-suppliers", Method: http.MethodGet, Path: base + "/suppliers",
		Tags: tags, Summary: "The club's suppliers", Security: BearerSecurity,
	}, stub[struct{}, struct{ Body SuppliersResponse }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-create-supplier", Method: http.MethodPost, Path: base + "/suppliers",
		Tags: tags, DefaultStatus: http.StatusCreated, Summary: "Add a supplier" + writers, Description: errors,
		Security: BearerSecurity,
	}, stub[struct{ Body SupplierRequest }, struct{ Body Supplier }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-update-supplier", Method: http.MethodPut, Path: base + "/suppliers/{supplierID}",
		Tags: tags, Summary: "Rename a supplier or set its expense account" + writers, Description: errors,
		Security: BearerSecurity,
	}, stub[struct {
		SupplierID string `path:"supplierID"`
		Body       SupplierRequest
	}, struct{ Body Supplier }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-delete-supplier", Method: http.MethodDelete, Path: base + "/suppliers/{supplierID}",
		Tags: tags, DefaultStatus: http.StatusNoContent, Summary: "Delete a supplier with no invoices" + writers,
		Description: errors, Security: BearerSecurity,
	}, stub[supplierPath, struct{}]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-supplier-invoice-matches", Method: http.MethodGet, Path: base + "/supplier-invoices/matches",
		Tags: tags, Summary: "Propose a bank row for each unmatched invoice",
		Description: "An outgoing row of exactly the amount, dated from 7 days before to 30 days after the due date, not dismissed, not in a reference year and paying no other invoice. " +
			"Ranked by KID in the row, then the invoice number in its text, then an unbooked row, then the date nearest the due date; each row goes to one invoice. Nothing is stored.",
		Security: BearerSecurity,
	}, stub[struct{}, struct {
		Body SupplierInvoiceMatchesResponse
	}]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-confirm-supplier-invoices", Method: http.MethodPost, Path: base + "/supplier-invoices/confirm",
		Tags: tags, Summary: "Book the confirmed matches" + writers,
		Description: "Each match in its own transaction. An unbooked row is booked as Tildel's Lag bilag does (debit the supplier's expense account, credit the bank, bank date, posted); " +
			"a row booked before is linked to its bilag. The PDF becomes the bilag's voucher when it has none. 1 to 100 items, else 400 `invalid_items`. " +
			"Per-item refusals: `not_found`, `invoice_booked`, `invoice_incomplete`, `reference_period`, `supplier_account_missing`, `invalid_account`, `bank_row_not_candidate`, `bank_row_taken`, `invoice_bank_row_counted` (a power round counts the invoice and another round the row), `booking_refused` (the Tildel booking's own refusal, e.g. a closed year), `voucher_unavailable`, `internal`.",
		Security: BearerSecurity,
	}, stub[struct{ Body SupplierInvoiceConfirmRequest }, struct {
		Body SupplierInvoiceConfirmResponse
	}]())
}

type SupplierInvoiceBankCandidate struct {
	ID            string  `json:"id" format:"uuid"`
	RowDate       string  `json:"row_date" format:"date"`
	Amount        float64 `json:"amount" doc:"The payment, a positive number."`
	Counterpart   string  `json:"counterpart"`
	Description   string  `json:"description"`
	KID           string  `json:"kid"`
	KIDHit        bool    `json:"kid_hit" doc:"The row carries the invoice's KID."`
	NumberHit     bool    `json:"number_hit" doc:"The row's text holds the invoice number."`
	DaysFromDue   int     `json:"days_from_due"`
	BookedEntryID *string `json:"booked_entry_id" format:"uuid" doc:"The bilag that already books the row; a confirm links to it."`
	BookedEntryNo *int    `json:"booked_entry_number"`
}

type SupplierInvoiceProposal struct {
	Invoice   SupplierInvoice               `json:"invoice"`
	Row       *SupplierInvoiceBankCandidate `json:"row" doc:"null when no row fits."`
	Ambiguous bool                          `json:"ambiguous" doc:"Another free row ranks the same; check the pick."`
	Others    int                           `json:"others" doc:"How many other rows fit."`
}

type SupplierInvoiceMatchesResponse struct {
	Items []SupplierInvoiceProposal `json:"items" nullable:"false"`
}

type SupplierInvoiceConfirmItem struct {
	InvoiceID string `json:"invoice_id" format:"uuid"`
	BankRowID string `json:"bank_row_id" format:"uuid"`
}

type SupplierInvoiceConfirmRequest struct {
	Items []SupplierInvoiceConfirmItem `json:"items" minItems:"1" maxItems:"100"`
}

type SupplierInvoiceConfirmResult struct {
	InvoiceID      string `json:"invoice_id" format:"uuid"`
	BankRowID      string `json:"bank_row_id" format:"uuid"`
	JournalEntryID string `json:"journal_entry_id" format:"uuid"`
	EntryNumber    int    `json:"entry_number"`
	AccountCode    string `json:"account_code"`
	Linked         bool   `json:"linked" doc:"The row was booked before; the invoice is linked to that bilag."`
}

type SupplierInvoiceConfirmOutcome struct {
	InvoiceID string                        `json:"invoice_id"`
	Status    string                        `json:"status" enum:"booked,linked,refused"`
	Code      string                        `json:"code,omitempty"`
	Error     string                        `json:"error,omitempty"`
	Result    *SupplierInvoiceConfirmResult `json:"result,omitempty"`
	Voucher   string                        `json:"voucher,omitempty" enum:"attached,kept,none,failed" doc:"attached: the PDF is now the bilag's voucher; kept: the bilag had one; none: no voucher allowed (reference year); failed: the booking stands but the PDF copy could not be stored or linked."`
}

type SupplierInvoiceConfirmResponse struct {
	Results []SupplierInvoiceConfirmOutcome `json:"results" nullable:"false"`
}
