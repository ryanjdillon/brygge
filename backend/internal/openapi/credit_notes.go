package openapi

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

// Credit notes made from a sent faktura, and a member's unused credit
// (BRY-749). Amounts are in kr.

type CreditableLine struct {
	LineID         string  `json:"line_id" format:"uuid"`
	Description    string  `json:"description"`
	SubDescription string  `json:"sub_description"`
	Amount         float64 `json:"amount" doc:"The line net of its role exemptions"`
	Credited       float64 `json:"credited" doc:"What credit notes made from the faktura credited of this line"`
	Remaining      float64 `json:"remaining" doc:"What is left to credit of this line, also capped by what is left of the faktura"`
}

type CreditableInvoice struct {
	InvoiceID     string           `json:"invoice_id" format:"uuid"`
	InvoiceNumber int              `json:"invoice_number"`
	Total         float64          `json:"total"`
	Credited      float64          `json:"credited" doc:"What all live credit notes credit of the faktura, card refunds included"`
	Remaining     float64          `json:"remaining" doc:"What is left to credit of the faktura"`
	AmountDue     float64          `json:"amount_due" doc:"Total less the credit applied to it"`
	Paid          bool             `json:"paid" doc:"A payment is linked or captured online. A credit note made from a paid faktura is credit owed to the member; one made from an unpaid faktura is deducted from it."`
	Lines         []CreditableLine `json:"lines"`
	RefusalCode   string           `json:"refusal_code,omitempty" enum:"voided,not_debt,refund_document,imported,not_issued,not_booked,nothing_left" doc:"Set when no credit note can be made from the faktura now"`
	Refusal       string           `json:"refusal,omitempty"`
}

type IssueCreditNoteLine struct {
	LineID string  `json:"line_id" format:"uuid" doc:"A line from the creditable lines"`
	Amount float64 `json:"amount" exclusiveMinimum:"0" doc:"Kr to credit of the line, at most two decimals and at most its remaining amount"`
}

type IssueCreditNoteRequest struct {
	Lines     []IssueCreditNoteLine `json:"lines" minItems:"1"`
	Reason    string                `json:"reason" minLength:"1" maxLength:"200" doc:"Printed on each line of the credit note"`
	SendEmail bool                  `json:"send_email" doc:"Email the credit note to the payer once it is made"`
}

type IssuedCreditNote struct {
	CreditNoteID     string  `json:"credit_note_id" format:"uuid"`
	CreditNoteNumber int     `json:"credit_note_number" doc:"Its number in the faktura series"`
	InvoiceNumber    int     `json:"invoice_number" doc:"The faktura it credits"`
	Amount           float64 `json:"amount"`
	AppliedToInvoice float64 `json:"applied_to_invoice" doc:"What of it settles the faktura itself, which was unpaid"`
	CreditOwed       float64 `json:"credit_owed" doc:"The rest: credit the club owes the member, to deduct from a new faktura or pay back"`
	Emailed          bool    `json:"emailed"`
	PDFError         string  `json:"pdf_error,omitempty" doc:"The credit note is booked but its PDF was not made; Regenerer PDF makes it"`
}

type UsableCredit struct {
	ID                   string  `json:"id" format:"uuid"`
	InvoiceNumber        int     `json:"invoice_number" doc:"The credit note's number"`
	IssueDate            string  `json:"issue_date" format:"date"`
	CreditsInvoiceNumber int     `json:"credits_invoice_number" doc:"The faktura it credits"`
	Reason               string  `json:"reason"`
	Available            float64 `json:"available" doc:"Credit left to deduct from a new faktura"`
}

type CreditPaidBack struct {
	CreditNoteNumber int     `json:"credit_note_number"`
	Amount           float64 `json:"amount" doc:"The credit that was left and is now closed"`
}

type UsableCreditsResponse struct {
	Items []UsableCredit `json:"items"`
}

func registerCreditNoteOps(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "admin-get-creditable-invoice",
		Method:      http.MethodGet,
		Path:        "/api/v1/admin/financials/invoices/{invoiceID}/credit-note",
		Tags:        []string{"Admin", "Financials"},
		Summary:     "A sent faktura's lines with what is left to credit (treasurer/admin)",
		Security:    BearerSecurity,
	}, stub[struct {
		InvoiceID string `path:"invoiceID" format:"uuid"`
	}, struct{ Body CreditableInvoice }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-issue-credit-note",
		Method:      http.MethodPost,
		Path:        "/api/v1/admin/financials/invoices/{invoiceID}/credit-note",
		Tags:        []string{"Admin", "Financials"},
		Summary:     "Make a credit note for part or all of a sent faktura (treasurer/admin, fresh TOTP)",
		Description: "Numbers the credit note in the faktura series, dated today, names the faktura on its PDF (\"Krediterer faktura NN\") and books it in today's open fiscal year: DR the revenue accounts of the credited lines / CR 1500. What all credit notes credit of a faktura can never be more than its total; the database refuses it too. When the faktura is unpaid the credit is deducted from it; when it is paid the credit is owed to the member. 201 the credit note; 404 no such faktura; 409 refused with a `code`: `voided`, `not_debt`, `refund_document`, `imported`, `not_issued`, `not_booked`, `nothing_left`, `over_remaining`, `bad_line`, `no_lines`, `reason_required`, `period_closed`, `reference_period`.",
		Security:    BearerSecurity,
	}, stub[struct {
		InvoiceID string `path:"invoiceID" format:"uuid"`
		Body      IssueCreditNoteRequest
	}, struct{ Body IssuedCreditNote }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-mark-credit-paid-back",
		Method:      http.MethodPost,
		Path:        "/api/v1/admin/financials/invoices/{invoiceID}/credit-note/paid-back",
		Tags:        []string{"Admin", "Financials"},
		Summary:     "Mark a credit note's remaining credit as paid back from the bank (treasurer/admin, fresh TOTP)",
		Description: "Closes the credit owed to the member, so it is never deducted from a faktura again, and stores when, by whom and how much. Books nothing: book the outgoing bank row in Tildel to 1500. 200 the closed credit; 404 no such credit note; 409 refused with a `code`: `already_paid_back`, `credit_not_usable` (not a credit note made from a paid faktura), `nothing_left`.",
		Security:    BearerSecurity,
	}, stub[struct {
		InvoiceID string `path:"invoiceID" format:"uuid"`
	}, struct{ Body CreditPaidBack }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-list-member-credit",
		Method:      http.MethodGet,
		Path:        "/api/v1/admin/financials/users/{userID}/credit-notes",
		Tags:        []string{"Admin", "Financials"},
		Summary:     "A member's credit notes with credit left to deduct from a new faktura (treasurer/admin)",
		Description: "Send their ids as `apply_credit_note_ids` when creating the faktura; the credit is deducted oldest first until the faktura is covered.",
		Security:    BearerSecurity,
	}, stub[struct {
		UserID string `path:"userID" format:"uuid"`
	}, struct{ Body UsableCreditsResponse }]())
}
