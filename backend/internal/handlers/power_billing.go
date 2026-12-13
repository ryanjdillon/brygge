package handlers

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/brygge-klubb/brygge/internal/audit"
	"github.com/brygge-klubb/brygge/internal/middleware"
	"github.com/brygge-klubb/brygge/internal/power"
)

// PowerAmountRoles may see what each reading costs the member (BRY-760):
// the roles that bill, which the SPA mirrors as WRITE_ROLES.money.
var PowerAmountRoles = []string{"treasurer", "admin"}

// PowerBillingGates are the gates of the billing routes: Read for every
// read (any admin viewer), Write for every write (the accounting moneyGate).
type PowerBillingGates struct {
	Read  func(http.Handler) http.Handler
	Write []func(http.Handler) http.Handler
}

const (
	powerRoundResource    = "power_billing_round"
	powerSettingsResource = "club"
)

func (h *PowerHandler) mountBilling(r chi.Router, g *PowerBillingGates) {
	r.Group(func(r chi.Router) {
		r.Use(g.Read)
		r.Get("/settings", h.HandleGetPowerSettings)
		r.Get("/rounds", h.HandleListRounds)
		r.Get("/rounds/{roundID}/bank-rows", h.HandleListRoundBankRows)
		r.Get("/rounds/{roundID}/supplier-invoices", h.HandleListRoundInvoices)
		// The reads that show what a member pays (BRY-760): only the roles
		// that bill, as the Avregning tab. The harbor master and the other
		// board members see kWh only.
		r.Group(func(r chi.Router) {
			r.Use(middleware.RequireRole(PowerAmountRoles...))
			r.Get("/rounds/{roundID}", h.HandleGetRound)
			r.Get("/rounds/{roundID}/preview", h.HandlePreviewRound)
			r.Get("/usage/amounts", h.HandleListUsageAmounts)
		})
		r.Group(func(r chi.Router) {
			r.Use(g.Write...)
			r.Put("/settings", h.HandleUpdatePowerSettings)
			r.Post("/rounds", h.HandleCreateRound)
			r.Patch("/rounds/{roundID}", h.HandleUpdateRound)
			r.Delete("/rounds/{roundID}", h.HandleDeleteRound)
			r.Put("/rounds/{roundID}/bank-rows", h.HandleSetRoundBankRows)
			r.Put("/rounds/{roundID}/supplier-invoices", h.HandleSetRoundInvoices)
			r.Post("/rounds/{roundID}/issue", h.HandleIssueRound)
		})
	})
}

// Settings ----------------------------------------------------------------------

func (h *PowerHandler) HandleGetPowerSettings(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	s, err := power.GetSettings(r.Context(), h.db, claims.ClubID)
	if h.fail(w, err, "get settings") {
		return
	}
	JSON(w, http.StatusOK, s)
}

func (h *PowerHandler) HandleUpdatePowerSettings(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	var req power.Settings
	if !decodeBody(w, r, &req) {
		return
	}
	var before, after power.Settings
	err := h.inTx(r.Context(), func(ctx context.Context, tx pgx.Tx) (err error) {
		before, after, err = power.UpdateSettings(ctx, tx, claims.ClubID, req)
		return err
	})
	if h.fail(w, err, "update settings") {
		return
	}
	h.logAudit(r, claims, audit.ActionPowerSettingsUpdated, powerSettingsResource, claims.ClubID, map[string]any{
		"old": before, "new": after,
	})
	JSON(w, http.StatusOK, after)
}

// Rounds ------------------------------------------------------------------------

func (h *PowerHandler) HandleListRounds(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	rounds, err := power.ListRounds(r.Context(), h.db, claims.ClubID)
	if h.fail(w, err, "list rounds") {
		return
	}
	JSON(w, http.StatusOK, map[string]any{"rounds": rounds})
}

func (h *PowerHandler) HandleGetRound(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	round, err := power.GetRound(r.Context(), h.db, claims.ClubID, chi.URLParam(r, "roundID"))
	if h.fail(w, err, "get round") {
		return
	}
	invoices := []power.IssuedInvoice{}
	if round.Status == power.RoundIssued {
		if invoices, err = power.RoundInvoices(r.Context(), h.db, claims.ClubID, round.ID); h.fail(w, err, "round invoices") {
			return
		}
	}
	JSON(w, http.StatusOK, map[string]any{"round": round, "invoices": invoices})
}

type createPowerRoundRequest struct {
	PeriodStart string `json:"period_start"`
	PeriodEnd   string `json:"period_end"`
}

func (h *PowerHandler) HandleCreateRound(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	var req createPowerRoundRequest
	if !decodeBody(w, r, &req) {
		return
	}
	in := power.RoundInput{}
	end, err := power.ParseDate(req.PeriodEnd)
	if h.fail(w, err, "create round") {
		return
	}
	in.PeriodEnd = end
	if req.PeriodStart != "" {
		start, err := power.ParseDate(req.PeriodStart)
		if h.fail(w, err, "create round") {
			return
		}
		in.PeriodStart = &start
	}
	var round power.Round
	err = h.inTx(r.Context(), func(ctx context.Context, tx pgx.Tx) (err error) {
		round, err = power.CreateRound(ctx, tx, claims.ClubID, claims.UserID, in)
		return err
	})
	if h.fail(w, err, "create round") {
		return
	}
	h.logAudit(r, claims, audit.ActionPowerRoundCreated, powerRoundResource, round.ID, map[string]any{
		"period_start": round.PeriodStart, "period_end": round.PeriodEnd,
	})
	JSON(w, http.StatusCreated, round)
}

type updatePowerRoundRequest struct {
	PeriodStart    *string  `json:"period_start"`
	PeriodEnd      *string  `json:"period_end"`
	ManualCost     *float64 `json:"manual_cost"`
	ManualCostNote *string  `json:"manual_cost_note"`
	PurchasedKWh   *float64 `json:"purchased_kwh"`
}

func (h *PowerHandler) HandleUpdateRound(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	var req updatePowerRoundRequest
	if !decodeBody(w, r, &req) {
		return
	}
	p := power.RoundPatch{ManualCost: req.ManualCost, ManualCostNote: req.ManualCostNote, PurchasedKWh: req.PurchasedKWh}
	if req.PeriodStart != nil {
		t, err := power.ParseDate(*req.PeriodStart)
		if h.fail(w, err, "update round") {
			return
		}
		p.PeriodStart = &t
	}
	if req.PeriodEnd != nil {
		t, err := power.ParseDate(*req.PeriodEnd)
		if h.fail(w, err, "update round") {
			return
		}
		p.PeriodEnd = &t
	}
	var before, after power.Round
	err := h.inTx(r.Context(), func(ctx context.Context, tx pgx.Tx) (err error) {
		before, after, err = power.UpdateRound(ctx, tx, claims.ClubID, chi.URLParam(r, "roundID"), p)
		return err
	})
	if h.fail(w, err, "update round") {
		return
	}
	h.logAudit(r, claims, audit.ActionPowerRoundUpdated, powerRoundResource, after.ID, map[string]any{
		"old": roundAuditFields(before), "new": roundAuditFields(after),
	})
	JSON(w, http.StatusOK, after)
}

func roundAuditFields(r power.Round) map[string]any {
	return map[string]any{
		"period_start": r.PeriodStart, "period_end": r.PeriodEnd, "manual_cost": r.ManualCost,
		"purchased_kwh": r.PurchasedKWh, "bank_cost": r.BankCost,
		"supplier_invoice_cost": r.SupplierInvoiceCost, "supplier_invoice_kwh": r.SupplierInvoiceKWh,
	}
}

func (h *PowerHandler) HandleDeleteRound(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	var round power.Round
	err := h.inTx(r.Context(), func(ctx context.Context, tx pgx.Tx) (err error) {
		round, err = power.DeleteRound(ctx, tx, claims.ClubID, chi.URLParam(r, "roundID"))
		return err
	})
	if h.fail(w, err, "delete round") {
		return
	}
	h.logAudit(r, claims, audit.ActionPowerRoundDeleted, powerRoundResource, round.ID, map[string]any{
		"period_start": round.PeriodStart, "period_end": round.PeriodEnd,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (h *PowerHandler) HandleListRoundBankRows(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	rows, err := power.ListBankCandidates(r.Context(), h.db, claims.ClubID, chi.URLParam(r, "roundID"))
	if h.fail(w, err, "list bank rows") {
		return
	}
	JSON(w, http.StatusOK, map[string]any{"bank_rows": rows})
}

type setPowerRoundBankRowsRequest struct {
	BankRowIDs []string `json:"bank_row_ids"`
}

func (h *PowerHandler) HandleSetRoundBankRows(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	var req setPowerRoundBankRowsRequest
	if !decodeBody(w, r, &req) {
		return
	}
	var before, after power.Round
	err := h.inTx(r.Context(), func(ctx context.Context, tx pgx.Tx) (err error) {
		before, after, err = power.SetRoundBankRows(ctx, tx, claims.ClubID, chi.URLParam(r, "roundID"), req.BankRowIDs)
		return err
	})
	if h.fail(w, err, "set bank rows") {
		return
	}
	h.logAudit(r, claims, audit.ActionPowerRoundBankRowsSet, powerRoundResource, after.ID, map[string]any{
		"bank_row_ids": req.BankRowIDs, "old_bank_cost": before.BankCost, "new_bank_cost": after.BankCost,
	})
	JSON(w, http.StatusOK, after)
}

// HandleListRoundInvoices lists the supplier invoices the round may take
// its cost and purchased kWh from (BRY-737).
func (h *PowerHandler) HandleListRoundInvoices(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	items, err := power.ListInvoiceCandidates(r.Context(), h.db, claims.ClubID, chi.URLParam(r, "roundID"))
	if h.fail(w, err, "list supplier invoices") {
		return
	}
	JSON(w, http.StatusOK, map[string]any{"supplier_invoices": items})
}

type setPowerRoundInvoicesRequest struct {
	InvoiceIDs []string `json:"invoice_ids"`
}

func (h *PowerHandler) HandleSetRoundInvoices(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	var req setPowerRoundInvoicesRequest
	if !decodeBody(w, r, &req) {
		return
	}
	var before, after power.Round
	err := h.inTx(r.Context(), func(ctx context.Context, tx pgx.Tx) (err error) {
		before, after, err = power.SetRoundInvoices(ctx, tx, claims.ClubID, chi.URLParam(r, "roundID"), req.InvoiceIDs)
		return err
	})
	if h.fail(w, err, "set supplier invoices") {
		return
	}
	h.logAudit(r, claims, audit.ActionPowerRoundInvoicesSet, powerRoundResource, after.ID, map[string]any{
		"invoice_ids": req.InvoiceIDs, "old_invoice_cost": before.SupplierInvoiceCost, "new_invoice_cost": after.SupplierInvoiceCost,
		"old_invoice_kwh": before.SupplierInvoiceKWh, "new_invoice_kwh": after.SupplierInvoiceKWh,
		"old_bank_cost": before.BankCost, "new_bank_cost": after.BankCost,
	})
	JSON(w, http.StatusOK, after)
}

func (h *PowerHandler) HandlePreviewRound(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	p, err := power.BuildPreview(r.Context(), h.db, claims.ClubID, chi.URLParam(r, "roundID"))
	if h.fail(w, err, "preview round") {
		return
	}
	JSON(w, http.StatusOK, p)
}

type issuePowerRoundRequest struct {
	DueDate              string  `json:"due_date"`
	ExpectedUnitPrice    float64 `json:"expected_unit_price"`
	ExpectedInvoiceCount int     `json:"expected_invoice_count"`
	ExpectedTotal        float64 `json:"expected_total"`
	ExpectedFingerprint  string  `json:"expected_fingerprint"`
}

// HandleIssueRound creates the round's draft fakturas in one transaction.
// A second call (a double click) waits for the first and answers 200 with
// already_issued; the first answers 201.
func (h *PowerHandler) HandleIssueRound(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	var req issuePowerRoundRequest
	if !decodeBody(w, r, &req) {
		return
	}
	due, err := power.ParseDate(req.DueDate)
	if h.fail(w, err, "issue round") {
		return
	}
	var res power.IssueResult
	err = h.inTx(r.Context(), func(ctx context.Context, tx pgx.Tx) (err error) {
		res, err = power.IssueRound(ctx, tx, claims.ClubID, claims.UserID, chi.URLParam(r, "roundID"), power.IssueInput{
			DueDate: due, ExpectedUnitPrice: req.ExpectedUnitPrice,
			ExpectedInvoiceCount: req.ExpectedInvoiceCount, ExpectedTotal: req.ExpectedTotal,
			ExpectedFingerprint: req.ExpectedFingerprint,
		})
		return err
	})
	if h.fail(w, err, "issue round") {
		return
	}
	if res.AlreadyIssued {
		JSON(w, http.StatusOK, res)
		return
	}
	ids := make([]string, 0, len(res.Invoices))
	for _, inv := range res.Invoices {
		ids = append(ids, inv.InvoiceID)
	}
	h.logAudit(r, claims, audit.ActionPowerRoundIssued, powerRoundResource, res.Round.ID, map[string]any{
		"invoice_ids": ids, "invoice_count": len(ids), "unit_price": res.Round.UnitPrice,
		"base_rate": res.Round.BaseRate, "markup_percent": res.Round.MarkupPercent,
		"cost_total": res.Round.CostTotal, "purchased_kwh": res.Round.PurchasedKWh,
		"billed_kwh": res.Round.BilledKWh, "due_date": res.Round.DueDate,
	})
	JSON(w, http.StatusCreated, res)
}

// HandleListUsageAmounts prices the readings that GET /usage returns for
// the same filter and page (BRY-760), with the price per kWh of the
// unbilled ones and the round it comes from.
func (h *PowerHandler) HandleListUsageAmounts(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	f, _, ok := usageFilter(w, r)
	if !ok {
		return
	}
	out, err := power.ListUsageAmounts(r.Context(), h.db, claims.ClubID, f)
	if h.fail(w, err, "list usage amounts") {
		return
	}
	JSON(w, http.StatusOK, out)
}
