package openapi

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

// Power outlets, assignments and usage (BRY-721). The shapes are
// internal/power's JSON types.

type PowerAssignment struct {
	ID         string  `json:"id" format:"uuid"`
	OutletID   string  `json:"outlet_id" format:"uuid"`
	UserID     string  `json:"user_id" format:"uuid"`
	MemberName string  `json:"member_name"`
	AssignedOn string  `json:"assigned_on" format:"date"`
	ReleasedOn *string `json:"released_on" format:"date" doc:"Null while the assignment is active."`
}

type PowerOutlet struct {
	ID            string           `json:"id" format:"uuid"`
	Label         string           `json:"label"`
	IsPlaceholder bool             `json:"is_placeholder" doc:"A generated label (U-001, ...) until the real ID is set. A placeholder label never shows on a faktura."`
	Note          string           `json:"note"`
	Active        bool             `json:"active"`
	Assignment    *PowerAssignment `json:"assignment" doc:"The active assignment; null when the outlet is free."`
	UnbilledKWh   float64          `json:"unbilled_kwh" doc:"kWh entered on the outlet that no faktura has billed."`
	UnbilledCount int              `json:"unbilled_count"`
}

type PowerUsage struct {
	ID                  string  `json:"id" format:"uuid"`
	OutletID            string  `json:"outlet_id" format:"uuid"`
	OutletLabel         string  `json:"outlet_label"`
	OutletIsPlaceholder bool    `json:"outlet_is_placeholder"`
	UserID              string  `json:"user_id" format:"uuid" doc:"The member the outlet was assigned to when the row was entered; the row bills this member."`
	MemberName          string  `json:"member_name"`
	ReadingDate         string  `json:"reading_date" format:"date"`
	KWh                 float64 `json:"kwh" doc:"kWh used since the previous reading, up to 3 decimals."`
	Source              string  `json:"source" enum:"manual,import,meter"`
	Note                string  `json:"note"`
	EnteredByName       *string `json:"entered_by_name"`
	InvoiceID           *string `json:"invoice_id" format:"uuid" doc:"The faktura that billed the row; null while unbilled."`
	InvoiceNumber       *int    `json:"invoice_number"`
	BillingRoundID      *string `json:"billing_round_id" format:"uuid" doc:"The round that billed the row."`
	CreatedAt           string  `json:"created_at" format:"date-time"`
}

type PowerOutletsResponse struct {
	Outlets []PowerOutlet `json:"outlets" nullable:"false"`
}

type PowerAssignmentsResponse struct {
	Assignments []PowerAssignment `json:"assignments" nullable:"false"`
}

type PowerUsageListResponse struct {
	Items   []PowerUsage `json:"items" nullable:"false"`
	Limit   int          `json:"limit"`
	Offset  int          `json:"offset"`
	HasMore bool         `json:"has_more"`
}

type PowerUsageCreatedResponse struct {
	Usage         PowerUsage       `json:"usage"`
	NewOutlet     *PowerOutlet     `json:"new_outlet" doc:"The placeholder outlet the entry created for a member with none."`
	NewAssignment *PowerAssignment `json:"new_assignment" doc:"The assignment the entry made, if any."`
}

type CreatePowerOutletRequest struct {
	Label string `json:"label,omitempty" maxLength:"40" doc:"Empty makes a placeholder outlet with the next U-NNN label."`
	Note  string `json:"note,omitempty" maxLength:"500"`
}

type UpdatePowerOutletRequest struct {
	Label  *string `json:"label,omitempty" minLength:"1" maxLength:"40" doc:"A new label is a real ID: it clears is_placeholder."`
	Note   *string `json:"note,omitempty" maxLength:"500"`
	Active *bool   `json:"active,omitempty" doc:"An assigned outlet cannot be made inactive (409 outlet_assigned)."`
}

type AssignPowerOutletRequest struct {
	UserID     string `json:"user_id" format:"uuid"`
	AssignedOn string `json:"assigned_on,omitempty" format:"date" doc:"Defaults to today."`
}

type ReleasePowerOutletRequest struct {
	ReleasedOn string `json:"released_on,omitempty" format:"date" doc:"Defaults to today."`
}

type CreatePowerUsageRequest struct {
	UserID      string  `json:"user_id" format:"uuid"`
	OutletID    string  `json:"outlet_id,omitempty" format:"uuid" doc:"Optional. Without it the member's one active outlet is used, or a new placeholder outlet is made and assigned."`
	ReadingDate string  `json:"reading_date" format:"date"`
	KWh         float64 `json:"kwh" exclusiveMinimum:"0" maximum:"100000"`
	Note        string  `json:"note,omitempty" maxLength:"500"`
}

type UpdatePowerUsageRequest struct {
	ReadingDate *string  `json:"reading_date,omitempty" format:"date"`
	KWh         *float64 `json:"kwh,omitempty" exclusiveMinimum:"0" maximum:"100000"`
	Note        *string  `json:"note,omitempty" maxLength:"500"`
}

func registerPowerOps(api huma.API) {
	const errors = " Refusals carry a `code`: 400 `invalid_label`, `invalid_note`, `invalid_kwh`, `invalid_date`; 404 `not_found`, `member_not_found`; 409 `label_taken`, `outlet_assigned`, `outlet_not_assigned`, `outlet_inactive`, `outlet_ambiguous`, `duplicate_reading`, `usage_billed`, `reading_before_assignment`."
	tags := []string{"Admin", "Power"}
	const writers = " (harbor master, admin; any admin viewer reads)"

	huma.Register(api, huma.Operation{
		OperationID: "admin-list-power-outlets",
		Method:      http.MethodGet,
		Path:        "/api/v1/admin/power/outlets",
		Tags:        tags,
		Summary:     "List the club's power outlets with their active assignment and unbilled kWh",
		Security:    BearerSecurity,
	}, stub[struct{}, struct{ Body PowerOutletsResponse }]())

	huma.Register(api, huma.Operation{
		OperationID:   "admin-create-power-outlet",
		Method:        http.MethodPost,
		Path:          "/api/v1/admin/power/outlets",
		Tags:          tags,
		DefaultStatus: http.StatusCreated,
		Summary:       "Register a power outlet" + writers,
		Description:   "An empty label makes a placeholder outlet." + errors,
		Security:      BearerSecurity,
	}, stub[struct{ Body CreatePowerOutletRequest }, struct{ Body PowerOutlet }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-update-power-outlet",
		Method:      http.MethodPatch,
		Path:        "/api/v1/admin/power/outlets/{outletID}",
		Tags:        tags,
		Summary:     "Rename, annotate, activate or deactivate a power outlet" + writers,
		Description: errors,
		Security:    BearerSecurity,
	}, stub[struct {
		OutletID string `path:"outletID"`
		Body     UpdatePowerOutletRequest
	}, struct{ Body PowerOutlet }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-list-power-outlet-assignments",
		Method:      http.MethodGet,
		Path:        "/api/v1/admin/power/outlets/{outletID}/assignments",
		Tags:        tags,
		Summary:     "The outlet's assignment history, newest first",
		Security:    BearerSecurity,
	}, stub[struct {
		OutletID string `path:"outletID"`
	}, struct{ Body PowerAssignmentsResponse }]())

	huma.Register(api, huma.Operation{
		OperationID:   "admin-assign-power-outlet",
		Method:        http.MethodPost,
		Path:          "/api/v1/admin/power/outlets/{outletID}/assign",
		Tags:          tags,
		DefaultStatus: http.StatusCreated,
		Summary:       "Assign a free outlet to a member" + writers,
		Description:   "An outlet has one active assignment." + errors,
		Security:      BearerSecurity,
	}, stub[struct {
		OutletID string `path:"outletID"`
		Body     AssignPowerOutletRequest
	}, struct{ Body PowerAssignment }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-release-power-outlet",
		Method:      http.MethodPost,
		Path:        "/api/v1/admin/power/outlets/{outletID}/release",
		Tags:        tags,
		Summary:     "End the outlet's active assignment" + writers,
		Description: errors,
		Security:    BearerSecurity,
	}, stub[struct {
		OutletID string `path:"outletID"`
		Body     ReleasePowerOutletRequest
	}, struct{ Body PowerAssignment }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-list-power-usage",
		Method:      http.MethodGet,
		Path:        "/api/v1/admin/power/usage",
		Tags:        tags,
		Summary:     "List usage rows, newest reading first",
		Security:    BearerSecurity,
	}, stub[struct {
		Billed   string `query:"billed" enum:"unbilled,billed" required:"false"`
		UserID   string `query:"user_id" format:"uuid" required:"false"`
		OutletID string `query:"outlet_id" format:"uuid" required:"false"`
		Limit    int    `query:"limit" required:"false" maximum:"500"`
		Offset   int    `query:"offset" required:"false"`
	}, struct{ Body PowerUsageListResponse }]())

	huma.Register(api, huma.Operation{
		OperationID:   "admin-create-power-usage",
		Method:        http.MethodPost,
		Path:          "/api/v1/admin/power/usage",
		Tags:          tags,
		DefaultStatus: http.StatusCreated,
		Summary:       "Enter a reading for a member (quick entry)" + writers,
		Description:   "One reading per outlet and date. A member with no outlet gets a new placeholder outlet; one with several must name it (409 outlet_ambiguous)." + errors,
		Security:      BearerSecurity,
	}, stub[struct{ Body CreatePowerUsageRequest }, struct{ Body PowerUsageCreatedResponse }]())

	huma.Register(api, huma.Operation{
		OperationID: "admin-update-power-usage",
		Method:      http.MethodPatch,
		Path:        "/api/v1/admin/power/usage/{usageID}",
		Tags:        tags,
		Summary:     "Change an unbilled usage row" + writers,
		Description: "A billed row cannot change (409 usage_billed)." + errors,
		Security:    BearerSecurity,
	}, stub[struct {
		UsageID string `path:"usageID"`
		Body    UpdatePowerUsageRequest
	}, struct{ Body PowerUsage }]())

	huma.Register(api, huma.Operation{
		OperationID:   "admin-delete-power-usage",
		Method:        http.MethodDelete,
		Path:          "/api/v1/admin/power/usage/{usageID}",
		Tags:          tags,
		DefaultStatus: http.StatusNoContent,
		Summary:       "Delete an unbilled usage row" + writers,
		Description:   errors,
		Security:      BearerSecurity,
	}, stub[struct {
		UsageID string `path:"usageID"`
	}, struct{}]())
}
