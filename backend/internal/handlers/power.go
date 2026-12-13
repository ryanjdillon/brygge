package handlers

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"

	"github.com/brygge-klubb/brygge/internal/audit"
	"github.com/brygge-klubb/brygge/internal/auth"
	"github.com/brygge-klubb/brygge/internal/middleware"
	"github.com/brygge-klubb/brygge/internal/power"
	"github.com/brygge-klubb/brygge/internal/shared"
)

// PowerWriteRoles may register outlets, assign them and enter usage
// (BRY-721). The SPA mirrors the list as WRITE_ROLES.power; keep the two in
// step. Every admin viewer may read.
var PowerWriteRoles = []string{"harbor_master", "admin"}

// PowerHandler is the admin API for power outlets, their assignments and
// the kWh they used (BRY-721). The rules live in internal/power; this
// handler decodes, runs each write in one transaction and audits it.
type PowerHandler struct {
	db    *pgxpool.Pool
	audit *audit.Service
	log   zerolog.Logger
}

func NewPowerHandler(db *pgxpool.Pool, auditSvc *audit.Service, log zerolog.Logger) *PowerHandler {
	return &PowerHandler{db: db, audit: auditSvc, log: log.With().Str("handler", "power").Logger()}
}

// MountAdminRoutes registers everything under /power. The caller mounts it
// inside /admin, so the 12-hour step-up applies.
//
// Outlets and usage: any admin viewer reads, the roles in roleGate write.
// There is no fresh-TOTP gate: entering readings is the harbor master's
// routine work, and a reading only becomes money when a billing round is
// issued.
//
// Billing (settings, rounds) is mounted only when billing is non-nil (the
// accounting feature): any admin viewer reads through billing.Read, and
// every write takes billing.Write, the accounting moneyGate (treasurer or
// admin with a fresh TOTP), because issuing a round creates fakturas. The
// reads that show what a member pays (a round, its preview, the reading
// amounts) take PowerAmountRoles as well (BRY-760).
func (h *PowerHandler) MountAdminRoutes(r chi.Router, roleGate func(http.Handler) http.Handler, billing *PowerBillingGates) {
	r.Route("/power", func(r chi.Router) {
		r.Group(func(r chi.Router) {
			r.Use(roleGate)
			r.Get("/outlets", h.HandleListOutlets)
			r.Post("/outlets", h.HandleCreateOutlet)
			r.Patch("/outlets/{outletID}", h.HandleUpdateOutlet)
			r.Get("/outlets/{outletID}/assignments", h.HandleListAssignments)
			r.Post("/outlets/{outletID}/assign", h.HandleAssignOutlet)
			r.Post("/outlets/{outletID}/release", h.HandleReleaseOutlet)
			r.Get("/usage", h.HandleListUsage)
			r.Post("/usage", h.HandleCreateUsage)
			r.Patch("/usage/{usageID}", h.HandleUpdateUsage)
			r.Delete("/usage/{usageID}", h.HandleDeleteUsage)
		})
		if billing != nil {
			h.mountBilling(r, billing)
		}
	})
}

const (
	powerOutletResource = "power_outlet"
	powerUsageResource  = "power_usage"
)

func (h *PowerHandler) claims(w http.ResponseWriter, r *http.Request) (*auth.Claims, bool) {
	claims := middleware.GetClaims(r.Context())
	if claims == nil {
		Error(w, http.StatusUnauthorized, "authentication required")
		return nil, false
	}
	return claims, true
}

// inTx runs fn in one transaction, rolled back when it fails.
func (h *PowerHandler) inTx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(ctx, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// logAudit writes the audit row after the commit, so a rolled-back write
// leaves none.
func (h *PowerHandler) logAudit(r *http.Request, claims *auth.Claims, action, resource, resourceID string, details map[string]any) {
	if h.audit == nil {
		return
	}
	h.audit.LogAction(r.Context(), claims.ClubID, claims.UserID, r.RemoteAddr, action, resource, resourceID, details)
}

// powerStatus maps a refusal code to its HTTP status; the rest are 400.
var powerStatus = map[string]int{
	power.CodeNotFound:                http.StatusNotFound,
	power.CodeMemberNotFound:          http.StatusNotFound,
	power.CodeLabelTaken:              http.StatusConflict,
	power.CodeOutletAssigned:          http.StatusConflict,
	power.CodeOutletNotAssigned:       http.StatusConflict,
	power.CodeOutletInactive:          http.StatusConflict,
	power.CodeOutletAmbiguous:         http.StatusConflict,
	power.CodeDuplicateReading:        http.StatusConflict,
	power.CodeUsageBilled:             http.StatusConflict,
	power.CodeReadingBeforeAssignment: http.StatusConflict,
	power.CodeRoundExists:             http.StatusConflict,
	power.CodeRoundIssued:             http.StatusConflict,
	power.CodeBankRowTaken:            http.StatusConflict,
	power.CodeInvoiceTaken:            http.StatusConflict,
	power.CodeInvoiceRowCounted:       http.StatusConflict,
	power.CodeBankRowInvoiceCounted:   http.StatusConflict,
	power.CodeNoCost:                  http.StatusConflict,
	power.CodeNoPurchasedKWh:          http.StatusConflict,
	power.CodePreviewChanged:          http.StatusConflict,
	power.CodeNothingToBill:           http.StatusConflict,
}

// fail answers a failed request and reports whether it did: a refusal with
// its code, anything else as a logged 500.
func (h *PowerHandler) fail(w http.ResponseWriter, err error, what string) bool {
	if err == nil {
		return false
	}
	var refused *power.Error
	if errors.As(err, &refused) {
		status, ok := powerStatus[refused.Code]
		if !ok {
			status = http.StatusBadRequest
		}
		JSON(w, status, map[string]any{"error": refused.Message, "code": refused.Code})
		return true
	}
	h.log.Error().Err(err).Str("op", what).Msg("power: request failed")
	Error(w, http.StatusInternalServerError, "internal error")
	return true
}

// optionalDate parses a YYYY-MM-DD date; empty means today.
func optionalDate(s string) (time.Time, error) {
	if strings.TrimSpace(s) == "" {
		now := time.Now()
		return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC), nil
	}
	return power.ParseDate(s)
}

// Outlets ---------------------------------------------------------------------

func (h *PowerHandler) HandleListOutlets(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	outlets, err := power.ListOutlets(r.Context(), h.db, claims.ClubID)
	if h.fail(w, err, "list outlets") {
		return
	}
	JSON(w, http.StatusOK, map[string]any{"outlets": outlets})
}

type createPowerOutletRequest struct {
	Label string `json:"label"`
	Note  string `json:"note"`
}

// HandleCreateOutlet registers an outlet. An empty label makes a placeholder
// outlet (U-001, ...).
func (h *PowerHandler) HandleCreateOutlet(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	var req createPowerOutletRequest
	if !decodeBody(w, r, &req) {
		return
	}
	var o power.Outlet
	err := h.inTx(r.Context(), func(ctx context.Context, tx pgx.Tx) (err error) {
		o, err = power.CreateOutlet(ctx, tx, claims.ClubID, power.OutletInput{Label: strings.TrimSpace(req.Label), Note: req.Note})
		return err
	})
	if h.fail(w, err, "create outlet") {
		return
	}
	h.logAudit(r, claims, audit.ActionPowerOutletCreated, powerOutletResource, o.ID, map[string]any{
		"label": o.Label, "is_placeholder": o.IsPlaceholder,
	})
	JSON(w, http.StatusCreated, o)
}

type updatePowerOutletRequest struct {
	Label  *string `json:"label"`
	Note   *string `json:"note"`
	Active *bool   `json:"active"`
}

func (h *PowerHandler) HandleUpdateOutlet(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	var req updatePowerOutletRequest
	if !decodeBody(w, r, &req) {
		return
	}
	var before, after power.Outlet
	err := h.inTx(r.Context(), func(ctx context.Context, tx pgx.Tx) (err error) {
		before, after, err = power.UpdateOutlet(ctx, tx, claims.ClubID, chi.URLParam(r, "outletID"),
			power.OutletPatch{Label: req.Label, Note: req.Note, Active: req.Active})
		return err
	})
	if h.fail(w, err, "update outlet") {
		return
	}
	h.logAudit(r, claims, audit.ActionPowerOutletUpdated, powerOutletResource, after.ID, map[string]any{
		"old": map[string]any{"label": before.Label, "is_placeholder": before.IsPlaceholder, "active": before.Active},
		"new": map[string]any{"label": after.Label, "is_placeholder": after.IsPlaceholder, "active": after.Active},
	})
	JSON(w, http.StatusOK, after)
}

func (h *PowerHandler) HandleListAssignments(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	list, err := power.ListAssignments(r.Context(), h.db, claims.ClubID, chi.URLParam(r, "outletID"))
	if h.fail(w, err, "list assignments") {
		return
	}
	JSON(w, http.StatusOK, map[string]any{"assignments": list})
}

type assignPowerOutletRequest struct {
	UserID     string `json:"user_id"`
	AssignedOn string `json:"assigned_on"`
}

func (h *PowerHandler) HandleAssignOutlet(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	var req assignPowerOutletRequest
	if !decodeBody(w, r, &req) {
		return
	}
	on, err := optionalDate(req.AssignedOn)
	if h.fail(w, err, "assign outlet") {
		return
	}
	var a power.Assignment
	err = h.inTx(r.Context(), func(ctx context.Context, tx pgx.Tx) (err error) {
		a, err = power.AssignOutlet(ctx, tx, claims.ClubID, claims.UserID, chi.URLParam(r, "outletID"), req.UserID, on)
		return err
	})
	if h.fail(w, err, "assign outlet") {
		return
	}
	h.logAudit(r, claims, audit.ActionPowerOutletAssigned, powerOutletResource, a.OutletID, map[string]any{
		"assignment_id": a.ID, "user_id": a.UserID, "assigned_on": a.AssignedOn,
	})
	JSON(w, http.StatusCreated, a)
}

type releasePowerOutletRequest struct {
	ReleasedOn string `json:"released_on"`
}

func (h *PowerHandler) HandleReleaseOutlet(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	var req releasePowerOutletRequest
	if !decodeBody(w, r, &req) {
		return
	}
	on, err := optionalDate(req.ReleasedOn)
	if h.fail(w, err, "release outlet") {
		return
	}
	var a power.Assignment
	err = h.inTx(r.Context(), func(ctx context.Context, tx pgx.Tx) (err error) {
		a, err = power.ReleaseOutlet(ctx, tx, claims.ClubID, chi.URLParam(r, "outletID"), on)
		return err
	})
	if h.fail(w, err, "release outlet") {
		return
	}
	h.logAudit(r, claims, audit.ActionPowerOutletReleased, powerOutletResource, a.OutletID, map[string]any{
		"assignment_id": a.ID, "user_id": a.UserID, "released_on": a.ReleasedOn,
	})
	JSON(w, http.StatusOK, a)
}

// Usage -------------------------------------------------------------------------

// HandleListUsage lists usage rows, newest reading first. ?billed=unbilled
// or billed narrows them; user_id and outlet_id filter too.
func (h *PowerHandler) HandleListUsage(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	f, p, ok := usageFilter(w, r)
	if !ok {
		return
	}
	rows, err := power.ListUsage(r.Context(), h.db, claims.ClubID, f)
	if h.fail(w, err, "list usage") {
		return
	}
	JSON(w, http.StatusOK, shared.NewPaginatedResponse(rows, len(rows), p))
}

// usageFilter reads the usage list's filter and page from the query, or
// answers 400. GET /usage and GET /usage/amounts share it, so the two
// list the same readings.
func usageFilter(w http.ResponseWriter, r *http.Request) (power.UsageFilter, shared.Pagination, bool) {
	q := r.URL.Query()
	billed := q.Get("billed")
	if billed != "" && billed != "unbilled" && billed != "billed" {
		JSON(w, http.StatusBadRequest, map[string]any{"error": "billed is unbilled or billed", "code": "invalid_filter"})
		return power.UsageFilter{}, shared.Pagination{}, false
	}
	p := shared.ParsePagination(r, 100, 500)
	return power.UsageFilter{
		Billed: billed, UserID: q.Get("user_id"), OutletID: q.Get("outlet_id"), Limit: p.Limit, Offset: p.Offset,
	}, p, true
}

type createPowerUsageRequest struct {
	UserID      string  `json:"user_id"`
	OutletID    string  `json:"outlet_id"`
	ReadingDate string  `json:"reading_date"`
	KWh         float64 `json:"kwh"`
	Note        string  `json:"note"`
}

// HandleCreateUsage is the quick entry: a member, kWh and a reading date.
func (h *PowerHandler) HandleCreateUsage(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	var req createPowerUsageRequest
	if !decodeBody(w, r, &req) {
		return
	}
	reading, err := power.ParseDate(req.ReadingDate)
	if h.fail(w, err, "create usage") {
		return
	}
	var res power.UsageCreated
	err = h.inTx(r.Context(), func(ctx context.Context, tx pgx.Tx) (err error) {
		res, err = power.CreateUsage(ctx, tx, claims.ClubID, claims.UserID, power.UsageInput{
			UserID: req.UserID, OutletID: strings.TrimSpace(req.OutletID), ReadingDate: reading, KWh: req.KWh, Note: req.Note,
		})
		return err
	})
	if h.fail(w, err, "create usage") {
		return
	}
	if res.NewOutlet != nil {
		h.logAudit(r, claims, audit.ActionPowerOutletCreated, powerOutletResource, res.NewOutlet.ID, map[string]any{
			"label": res.NewOutlet.Label, "is_placeholder": res.NewOutlet.IsPlaceholder, "via": "usage_entry",
		})
	}
	if res.NewAssignment != nil {
		h.logAudit(r, claims, audit.ActionPowerOutletAssigned, powerOutletResource, res.NewAssignment.OutletID, map[string]any{
			"assignment_id": res.NewAssignment.ID, "user_id": res.NewAssignment.UserID,
			"assigned_on": res.NewAssignment.AssignedOn, "via": "usage_entry",
		})
	}
	u := res.Usage
	h.logAudit(r, claims, audit.ActionPowerUsageCreated, powerUsageResource, u.ID, map[string]any{
		"outlet_id": u.OutletID, "user_id": u.UserID, "reading_date": u.ReadingDate, "kwh": u.KWh,
	})
	JSON(w, http.StatusCreated, map[string]any{
		"usage": u, "new_outlet": res.NewOutlet, "new_assignment": res.NewAssignment,
	})
}

type updatePowerUsageRequest struct {
	ReadingDate *string  `json:"reading_date"`
	KWh         *float64 `json:"kwh"`
	Note        *string  `json:"note"`
}

func (h *PowerHandler) HandleUpdateUsage(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	var req updatePowerUsageRequest
	if !decodeBody(w, r, &req) {
		return
	}
	patch := power.UsagePatch{KWh: req.KWh, Note: req.Note}
	if req.ReadingDate != nil {
		d, err := power.ParseDate(*req.ReadingDate)
		if h.fail(w, err, "update usage") {
			return
		}
		patch.ReadingDate = &d
	}
	var before, after power.Usage
	err := h.inTx(r.Context(), func(ctx context.Context, tx pgx.Tx) (err error) {
		before, after, err = power.UpdateUsage(ctx, tx, claims.ClubID, chi.URLParam(r, "usageID"), patch)
		return err
	})
	if h.fail(w, err, "update usage") {
		return
	}
	h.logAudit(r, claims, audit.ActionPowerUsageUpdated, powerUsageResource, after.ID, map[string]any{
		"old": map[string]any{"reading_date": before.ReadingDate, "kwh": before.KWh},
		"new": map[string]any{"reading_date": after.ReadingDate, "kwh": after.KWh},
	})
	JSON(w, http.StatusOK, after)
}

func (h *PowerHandler) HandleDeleteUsage(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	var u power.Usage
	err := h.inTx(r.Context(), func(ctx context.Context, tx pgx.Tx) (err error) {
		u, err = power.DeleteUsage(ctx, tx, claims.ClubID, chi.URLParam(r, "usageID"))
		return err
	})
	if h.fail(w, err, "delete usage") {
		return
	}
	h.logAudit(r, claims, audit.ActionPowerUsageDeleted, powerUsageResource, u.ID, map[string]any{
		"outlet_id": u.OutletID, "user_id": u.UserID, "reading_date": u.ReadingDate, "kwh": u.KWh,
	})
	w.WriteHeader(http.StatusNoContent)
}
