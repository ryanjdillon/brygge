package openapi

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

// Power billing (BRY-722). Behind the accounting feature: reads for any
// admin viewer, writes for treasurer or admin with a fresh TOTP. The reads
// that show what a member pays (a round, its preview, the reading amounts)
// are for treasurer and admin only (BRY-760).

type PowerSettings struct {
	MarkupPercent    float64 `json:"markup_percent" minimum:"0" maximum:"1000" doc:"Added to cost ÷ purchased kWh. Default 0."`
	MinInvoiceAmount float64 `json:"min_invoice_amount" minimum:"0" doc:"No faktura under this amount (kr); the usage waits for the next round. Default 0."`
	SupplierMatch    string  `json:"supplier_match" maxLength:"100" doc:"Outgoing bank rows whose payee or text contains this (case-blind) are offered as cost. Empty offers none."`
}

type PowerRound struct {
	ID                   string   `json:"id" format:"uuid"`
	Status               string   `json:"status" enum:"draft,issued"`
	PeriodStart          string   `json:"period_start" format:"date"`
	PeriodEnd            string   `json:"period_end" format:"date"`
	StartFixed           bool     `json:"start_fixed" doc:"The start is the previous issued round's end and cannot change."`
	ManualCost           float64  `json:"manual_cost"`
	ManualCostNote       string   `json:"manual_cost_note"`
	BankCost             float64  `json:"bank_cost" doc:"Sum of the ticked bank rows, less any row that paid a supplier invoice a round counts."`
	BankRowCount         int      `json:"bank_row_count"`
	SupplierInvoiceCost  float64  `json:"supplier_invoice_cost" doc:"Sum of the ticked supplier invoices (BRY-737)."`
	SupplierInvoiceCount int      `json:"supplier_invoice_count"`
	SupplierInvoiceKWh   *float64 `json:"supplier_invoice_kwh" doc:"Sum of the ticked supplier invoices' kWh; null when none."`
	PurchasedKWh         *float64 `json:"purchased_kwh" doc:"The kWh typed on the round; null uses supplier_invoice_kwh. Set at issue to the kWh used."`
	CostTotal            *float64 `json:"cost_total" doc:"Set at issue."`
	BaseRate             *float64 `json:"base_rate" doc:"Cost ÷ purchased kWh, 5 decimals. Set at issue."`
	MarkupPercent        *float64 `json:"markup_percent" doc:"Set at issue."`
	UnitPrice            *float64 `json:"unit_price" doc:"Base rate plus markup, whole øre. Set at issue."`
	MinInvoiceAmount     *float64 `json:"min_invoice_amount" doc:"Set at issue."`
	BilledKWh            *int     `json:"billed_kwh"`
	InvoiceCount         *int     `json:"invoice_count"`
	DueDate              *string  `json:"due_date" format:"date"`
	IssuedAt             *string  `json:"issued_at" format:"date-time"`
	CreatedAt            string   `json:"created_at" format:"date-time"`
}

type PowerRoundsResponse struct {
	Rounds []PowerRound `json:"rounds" nullable:"false"`
}

type PowerIssuedInvoice struct {
	InvoiceID     string  `json:"invoice_id" format:"uuid"`
	InvoiceNumber int     `json:"invoice_number"`
	UserID        string  `json:"user_id" format:"uuid"`
	MemberName    string  `json:"member_name"`
	Total         float64 `json:"total"`
}

type PowerRoundDetailResponse struct {
	Round    PowerRound           `json:"round"`
	Invoices []PowerIssuedInvoice `json:"invoices" nullable:"false"`
}

type PowerBankCandidate struct {
	ID             string  `json:"id" format:"uuid"`
	RowDate        string  `json:"row_date" format:"date"`
	Amount         float64 `json:"amount" doc:"The cost, a positive number."`
	Counterpart    string  `json:"counterpart"`
	Description    string  `json:"description"`
	Selected       bool    `json:"selected"`
	TakenBy        *string `json:"taken_by" format:"uuid" doc:"Another round that counts the row; it cannot be ticked here."`
	InvoiceCounted bool    `json:"invoice_counted" doc:"The row paid a supplier invoice a round counts; the invoice is the cost, so the row cannot be ticked."`
}

type PowerInvoiceCandidate struct {
	ID            string   `json:"id" format:"uuid"`
	SupplierName  string   `json:"supplier_name"`
	InvoiceNumber string   `json:"invoice_number"`
	InvoiceDate   *string  `json:"invoice_date" format:"date"`
	PeriodFrom    *string  `json:"period_from" format:"date"`
	PeriodTo      *string  `json:"period_to" format:"date"`
	Amount        float64  `json:"amount"`
	KWh           *float64 `json:"kwh" doc:"null: a cost-only invoice of a power supplier (for example a separate grid invoice); it adds cost, no kWh."`
	Selected      bool     `json:"selected"`
	TakenBy       *string  `json:"taken_by" format:"uuid" doc:"Another round that counts the invoice."`
	BankRowID     *string  `json:"bank_row_id" format:"uuid" doc:"The bank row that paid the invoice, once a confirmed match links it."`
	BankRowRound  *string  `json:"bank_row_round_id" format:"uuid" doc:"The round that counts the bank row that paid the invoice. Ticking the invoice in that round unticks the row; in another round it is refused."`
}

type PowerInvoiceCandidatesResponse struct {
	SupplierInvoices []PowerInvoiceCandidate `json:"supplier_invoices" nullable:"false"`
}

type SetPowerRoundInvoicesRequest struct {
	InvoiceIDs []string `json:"invoice_ids" format:"uuid" doc:"The complete set; [] clears it."`
}

type PowerBankCandidatesResponse struct {
	BankRows []PowerBankCandidate `json:"bank_rows" nullable:"false"`
}

type PowerPreviewLine struct {
	UsageID     string  `json:"usage_id" format:"uuid"`
	OutletLabel string  `json:"outlet_label"`
	Placeholder bool    `json:"outlet_is_placeholder"`
	ReadingDate string  `json:"reading_date" format:"date"`
	KWh         float64 `json:"kwh"`
	BilledKWh   int     `json:"billed_kwh" doc:"kWh rounded half up to whole kWh: the line's quantity."`
	Amount      float64 `json:"amount"`
	Description string  `json:"description" doc:"The faktura line text."`
}

type PowerPreviewMember struct {
	UserID     string             `json:"user_id" format:"uuid"`
	MemberName string             `json:"member_name"`
	Lines      []PowerPreviewLine `json:"lines" nullable:"false"`
	BilledKWh  int                `json:"billed_kwh"`
	Amount     float64            `json:"amount"`
	Skipped    bool               `json:"skipped" doc:"Under the minimum: no faktura, the usage waits."`
}

type PowerPreview struct {
	Round              PowerRound           `json:"round"`
	CostTotal          float64              `json:"cost_total"`
	PurchasedKWh       *float64             `json:"purchased_kwh" doc:"The kWh the cost is divided by."`
	PurchasedKWhSource string               `json:"purchased_kwh_source" enum:"manual,invoices," doc:"manual: typed on the round; invoices: the ticked supplier invoices' kWh; empty: none yet (or an issued round)."`
	BaseRate           *float64             `json:"base_rate"`
	MarkupPercent      float64              `json:"markup_percent"`
	UnitPrice          *float64             `json:"unit_price"`
	MinInvoiceAmount   float64              `json:"min_invoice_amount"`
	Members            []PowerPreviewMember `json:"members" nullable:"false" doc:"Billable members first, then skipped ones."`
	InvoiceCount       int                  `json:"invoice_count"`
	BilledKWh          int                  `json:"billed_kwh"`
	TotalAmount        float64              `json:"total_amount"`
	SkippedCount       int                  `json:"skipped_count"`
	SkippedKWh         int                  `json:"skipped_kwh"`
	Missing            []string             `json:"missing" nullable:"false" enum:"cost,purchased_kwh" doc:"What the round needs before it can be issued."`
	Warnings           []string             `json:"warnings" nullable:"false" enum:"invoice_kwh_overlap" doc:"Things to check before issuing: invoice_kwh_overlap when two ticked invoices with kWh bill overlapping usage and their kWh is the purchased kWh."`
	Fingerprint        string               `json:"fingerprint" doc:"Hash of the billed readings, their whole kWh, their members and the unit price; send it back as expected_fingerprint."`
}

type PowerIssueResult struct {
	Round         PowerRound           `json:"round"`
	Invoices      []PowerIssuedInvoice `json:"invoices" nullable:"false"`
	AlreadyIssued bool                 `json:"already_issued" doc:"The round was issued before this call (a double click)."`
}

type CreatePowerRoundRequest struct {
	PeriodStart string `json:"period_start,omitempty" format:"date" doc:"Only for the club's first round; later rounds start at the previous round's end."`
	PeriodEnd   string `json:"period_end" format:"date"`
}

type UpdatePowerRoundRequest struct {
	PeriodStart    *string  `json:"period_start,omitempty" format:"date"`
	PeriodEnd      *string  `json:"period_end,omitempty" format:"date"`
	ManualCost     *float64 `json:"manual_cost,omitempty" minimum:"0"`
	ManualCostNote *string  `json:"manual_cost_note,omitempty" maxLength:"500"`
	PurchasedKWh   *float64 `json:"purchased_kwh,omitempty" minimum:"0" doc:"0 clears it."`
}

type SetPowerRoundBankRowsRequest struct {
	BankRowIDs []string `json:"bank_row_ids" format:"uuid" doc:"The complete set; [] clears it."`
}

type IssuePowerRoundRequest struct {
	DueDate              string  `json:"due_date" format:"date"`
	ExpectedUnitPrice    float64 `json:"expected_unit_price" doc:"From the preview the treasurer saw."`
	ExpectedInvoiceCount int     `json:"expected_invoice_count"`
	ExpectedTotal        float64 `json:"expected_total"`
	ExpectedFingerprint  string  `json:"expected_fingerprint" doc:"The preview's fingerprint."`
}

// PowerReadingPrice is the price per kWh the Forbruk list uses for the
// unbilled readings (BRY-760).
type PowerReadingPrice struct {
	UnitPrice   float64 `json:"unit_price" doc:"Kr per kWh, in whole øre, as the round preview computes it."`
	Source      string  `json:"source" enum:"open_round,last_round" doc:"open_round: the draft round's price. last_round: the open round has no price, so the last issued round's; the amounts are estimates."`
	RoundID     string  `json:"round_id" format:"uuid"`
	PeriodStart string  `json:"period_start" format:"date"`
	PeriodEnd   string  `json:"period_end" format:"date"`
}

type PowerUsageAmount struct {
	UsageID  string   `json:"usage_id" format:"uuid"`
	Amount   *float64 `json:"amount" doc:"Kr. Billed: the faktura line's amount. Unbilled: whole kWh times the price. Null with no price, or under 0.5 kWh (no line yet)."`
	Estimate bool     `json:"estimate" doc:"The price will not bill this reading: the last round's price, a reading after the open round's period end, or a waiting reading."`
	Waiting  bool     `json:"waiting" doc:"The open round's preview skips the member (a total under the club's minimum), so the reading waits for a later round."`
}

type PowerUsageAmountsResponse struct {
	Price *PowerReadingPrice `json:"price" doc:"Null when the club has no round with a price."`
	Items []PowerUsageAmount `json:"items" nullable:"false" doc:"In the order of GET /admin/power/usage for the same query."`
}

type powerRoundPath struct {
	RoundID string `path:"roundID"`
}

func registerPowerBillingOps(api huma.API) {
	const errors = " Refusals carry a `code`: 400 `invalid_settings`, `invalid_period`, `invalid_amount`, `invalid_kwh`, `invalid_date`, `invalid_note`, `bank_row_not_candidate`, `invoice_not_candidate`; 404 `not_found`; 409 `round_exists`, `round_issued`, `bank_row_taken`, `bank_row_invoice_counted`, `invoice_taken`, `invoice_bank_row_counted`, `no_cost`, `no_purchased_kwh`, `preview_changed`, `nothing_to_bill`."
	tags := []string{"Admin", "Power"}
	const writers = " (treasurer, admin; fresh TOTP)"

	huma.Register(api, huma.Operation{
		OperationID: "admin-get-power-settings", Method: http.MethodGet, Path: "/api/v1/admin/power/settings",
		Tags: tags, Summary: "The club's power billing settings", Security: BearerSecurity,
	}, stub[struct{}, struct{ Body PowerSettings }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-update-power-settings", Method: http.MethodPut, Path: "/api/v1/admin/power/settings",
		Tags: tags, Summary: "Set the club's power billing settings" + writers, Description: errors, Security: BearerSecurity,
	}, stub[struct{ Body PowerSettings }, struct{ Body PowerSettings }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-list-power-rounds", Method: http.MethodGet, Path: "/api/v1/admin/power/rounds",
		Tags: tags, Summary: "The club's billing rounds, newest first", Security: BearerSecurity,
	}, stub[struct{}, struct{ Body PowerRoundsResponse }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-create-power-round", Method: http.MethodPost, Path: "/api/v1/admin/power/rounds",
		Tags: tags, DefaultStatus: http.StatusCreated, Summary: "Start a draft billing round" + writers,
		Description: "One draft per club." + errors, Security: BearerSecurity,
	}, stub[struct{ Body CreatePowerRoundRequest }, struct{ Body PowerRound }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-get-power-round", Method: http.MethodGet, Path: "/api/v1/admin/power/rounds/{roundID}",
		Tags: tags, Summary: "A billing round and, once issued, its fakturas (treasurer, admin)", Security: BearerSecurity,
	}, stub[powerRoundPath, struct{ Body PowerRoundDetailResponse }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-update-power-round", Method: http.MethodPatch, Path: "/api/v1/admin/power/rounds/{roundID}",
		Tags: tags, Summary: "Change a draft round's period, manual cost or purchased kWh" + writers,
		Description: "Moving the period drops ticked bank rows outside the new cost window." + errors, Security: BearerSecurity,
	}, stub[struct {
		RoundID string `path:"roundID"`
		Body    UpdatePowerRoundRequest
	}, struct{ Body PowerRound }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-delete-power-round", Method: http.MethodDelete, Path: "/api/v1/admin/power/rounds/{roundID}",
		Tags: tags, DefaultStatus: http.StatusNoContent, Summary: "Delete a draft round" + writers,
		Description: errors, Security: BearerSecurity,
	}, stub[powerRoundPath, struct{}]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-list-power-round-bank-rows", Method: http.MethodGet, Path: "/api/v1/admin/power/rounds/{roundID}/bank-rows",
		Tags: tags, Summary: "Outgoing bank rows that match the supplier text in the cost period plus one month",
		Security: BearerSecurity,
	}, stub[powerRoundPath, struct{ Body PowerBankCandidatesResponse }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-set-power-round-bank-rows", Method: http.MethodPut, Path: "/api/v1/admin/power/rounds/{roundID}/bank-rows",
		Tags: tags, Summary: "Set the bank rows a draft round counts as cost" + writers,
		Description: "A bank row counts in one round only." + errors, Security: BearerSecurity,
	}, stub[struct {
		RoundID string `path:"roundID"`
		Body    SetPowerRoundBankRowsRequest
	}, struct{ Body PowerRound }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-list-power-round-supplier-invoices", Method: http.MethodGet, Path: "/api/v1/admin/power/rounds/{roundID}/supplier-invoices",
		Tags: tags, Summary: "Supplier invoices with an amount whose usage overlaps the cost period, with kWh or from a supplier whose invoices carry kWh (BRY-737)",
		Security: BearerSecurity,
	}, stub[powerRoundPath, struct {
		Body PowerInvoiceCandidatesResponse
	}]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-set-power-round-supplier-invoices", Method: http.MethodPut, Path: "/api/v1/admin/power/rounds/{roundID}/supplier-invoices",
		Tags: tags, Summary: "Set the supplier invoices a draft round counts as cost and kWh" + writers,
		Description: "An invoice counts in one round only. A bank row of this round that paid a ticked invoice is unticked." + errors, Security: BearerSecurity,
	}, stub[struct {
		RoundID string `path:"roundID"`
		Body    SetPowerRoundInvoicesRequest
	}, struct{ Body PowerRound }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-preview-power-round", Method: http.MethodGet, Path: "/api/v1/admin/power/rounds/{roundID}/preview",
		Tags: tags, Summary: "What issuing the round would bill (an issued round: what it billed) (treasurer, admin)",
		Security: BearerSecurity,
	}, stub[powerRoundPath, struct{ Body PowerPreview }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-list-power-usage-amounts", Method: http.MethodGet, Path: "/api/v1/admin/power/usage/amounts",
		Tags: tags, Summary: "What each reading costs the member (treasurer, admin)",
		Description: "Prices the readings GET /admin/power/usage lists for the same query (BRY-760), with the same function as the round preview.",
		Security:    BearerSecurity,
	}, stub[struct {
		Billed   string `query:"billed" enum:"unbilled,billed" required:"false"`
		UserID   string `query:"user_id" format:"uuid" required:"false"`
		OutletID string `query:"outlet_id" format:"uuid" required:"false"`
		Limit    int    `query:"limit" required:"false" maximum:"500"`
		Offset   int    `query:"offset" required:"false"`
	}, struct{ Body PowerUsageAmountsResponse }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-issue-power-round", Method: http.MethodPost, Path: "/api/v1/admin/power/rounds/{roundID}/issue",
		Tags: tags, DefaultStatus: http.StatusCreated, Summary: "Create one draft faktura per member" + writers,
		Description: "One transaction. Members under the minimum are skipped and keep their usage. A second call answers 200 with already_issued." + errors,
		Security:    BearerSecurity,
	}, stub[struct {
		RoundID string `path:"roundID"`
		Body    IssuePowerRoundRequest
	}, struct{ Body PowerIssueResult }]())
}
