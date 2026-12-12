package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/brygge-klubb/brygge/internal/accounting"
	"github.com/brygge-klubb/brygge/internal/audit"
	"github.com/brygge-klubb/brygge/internal/email"
	"github.com/brygge-klubb/brygge/internal/middleware"
)

// Credit notes made from a sent faktura, for part or all of it, and the
// credit a member is owed (BRY-749, ACC-21). The booking and the limits
// live in accounting (IssuePartialCreditNoteTx, PlanCreditApplicationsTx);
// here are the routes, the PDF and the email.

// writeCreditRefusal answers 409 with the refusal's code when err is an
// *accounting.CreditRefusal, and reports whether it did.
func writeCreditRefusal(w http.ResponseWriter, err error) bool {
	var refusal *accounting.CreditRefusal
	if !errors.As(err, &refusal) {
		return false
	}
	creditConflict(w, refusal.Code, refusal.Msg)
	return true
}

// creditableResponse is a faktura as the credit note dialog shows it.
// Amounts are in kr.
type creditableResponse struct {
	InvoiceID     string           `json:"invoice_id"`
	InvoiceNumber int              `json:"invoice_number"`
	Total         float64          `json:"total"`
	Credited      float64          `json:"credited"`
	Remaining     float64          `json:"remaining"`
	AmountDue     float64          `json:"amount_due"`
	Paid          bool             `json:"paid"`
	Lines         []creditableLine `json:"lines"`
	// RefusalCode and Refusal say why no credit note can be made from it
	// now; both empty when one can.
	RefusalCode string `json:"refusal_code,omitempty"`
	Refusal     string `json:"refusal,omitempty"`
}

type creditableLine struct {
	LineID         string  `json:"line_id"`
	Description    string  `json:"description"`
	SubDescription string  `json:"sub_description"`
	Amount         float64 `json:"amount"`
	Credited       float64 `json:"credited"`
	Remaining      float64 `json:"remaining"`
}

func oreKr(ore int64) float64 { return float64(ore) / 100 }

// HandleGetCreditable answers GET /invoices/{invoiceID}/credit-note: the
// faktura's lines with what is left to credit of each.
func (h *InvoiceHandler) HandleGetCreditable(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	claims := middleware.GetClaims(ctx)
	if claims == nil {
		Error(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if h.ledger == nil {
		Error(w, http.StatusServiceUnavailable, "accounting is not enabled")
		return
	}
	invoiceID := chi.URLParam(r, "invoiceID")
	if _, err := uuid.Parse(invoiceID); err != nil {
		Error(w, http.StatusNotFound, "invoice not found")
		return
	}
	ci, err := h.ledger.LoadCreditableInvoice(ctx, claims.ClubID, invoiceID)
	if errors.Is(err, pgx.ErrNoRows) {
		Error(w, http.StatusNotFound, "invoice not found")
		return
	}
	if err != nil {
		h.log.Error().Err(err).Msg("credit note: load faktura")
		Error(w, http.StatusInternalServerError, "internal error")
		return
	}
	out := creditableResponse{
		InvoiceID:     ci.InvoiceID,
		InvoiceNumber: ci.Number,
		Total:         oreKr(ci.TotalOre),
		Credited:      oreKr(ci.CreditedOre),
		Remaining:     oreKr(ci.RemainingOre),
		AmountDue:     oreKr(ci.AmountDueOre),
		Paid:          ci.Paid,
		Lines:         make([]creditableLine, 0, len(ci.Lines)),
	}
	if ci.Refusal != nil {
		out.RefusalCode, out.Refusal = ci.Refusal.Code, ci.Refusal.Msg
	}
	for _, l := range ci.Lines {
		out.Lines = append(out.Lines, creditableLine{
			LineID:         l.LineID,
			Description:    l.Description,
			SubDescription: l.SubDescription,
			Amount:         oreKr(l.AmountOre),
			Credited:       oreKr(l.CreditedOre),
			Remaining:      oreKr(l.RemainingOre),
		})
	}
	JSON(w, http.StatusOK, out)
}

type issueCreditNoteRequest struct {
	Lines []struct {
		LineID string  `json:"line_id"`
		Amount float64 `json:"amount"`
	} `json:"lines"`
	Reason    string `json:"reason"`
	SendEmail bool   `json:"send_email"`
}

type issueCreditNoteResponse struct {
	CreditNoteID     string  `json:"credit_note_id"`
	CreditNoteNumber int     `json:"credit_note_number"`
	InvoiceNumber    int     `json:"invoice_number"`
	Amount           float64 `json:"amount"`
	// AppliedToInvoice is what of it settled the faktura itself (it was
	// unpaid); CreditOwed is the rest, credit the club owes the member.
	AppliedToInvoice float64 `json:"applied_to_invoice"`
	CreditOwed       float64 `json:"credit_owed"`
	Emailed          bool    `json:"emailed"`
	// PDFError is set when the credit note is booked but its PDF could not
	// be made; Regenerer PDF makes it later.
	PDFError string `json:"pdf_error,omitempty"`
	// InvoicePDFError is set when the unpaid faktura's PDF, which must now
	// show the deduction, was not made again.
	InvoicePDFError string `json:"invoice_pdf_error,omitempty"`
}

// HandleIssueCreditNote answers POST /invoices/{invoiceID}/credit-note
// (treasurer/admin, fresh TOTP): it makes, issues and books a credit note
// for the chosen part of the faktura's lines, dated today, then renders its
// PDF and, when asked, emails it to the payer.
func (h *InvoiceHandler) HandleIssueCreditNote(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	claims := middleware.GetClaims(ctx)
	if claims == nil {
		Error(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if h.ledger == nil {
		Error(w, http.StatusServiceUnavailable, "accounting is not enabled")
		return
	}
	invoiceID := chi.URLParam(r, "invoiceID")
	if _, err := uuid.Parse(invoiceID); err != nil {
		Error(w, http.StatusNotFound, "invoice not found")
		return
	}
	var req issueCreditNoteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		Error(w, http.StatusBadRequest, "invalid request body")
		return
	}
	lines := make([]accounting.PartialCreditLine, 0, len(req.Lines))
	for _, l := range req.Lines {
		ore := math.Round(l.Amount * 100)
		if math.Abs(l.Amount*100-ore) > 1e-6 {
			Error(w, http.StatusBadRequest, "amounts have at most two decimals")
			return
		}
		lines = append(lines, accounting.PartialCreditLine{LineID: l.LineID, AmountOre: int64(ore)})
	}

	tx, err := h.db.Begin(ctx)
	if err != nil {
		h.log.Error().Err(err).Msg("credit note: begin")
		Error(w, http.StatusInternalServerError, "internal error")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	pc, err := accounting.IssuePartialCreditNoteTx(ctx, tx, claims.ClubID, claims.UserID, invoiceID, lines, req.Reason, time.Now())
	if errors.Is(err, pgx.ErrNoRows) {
		Error(w, http.StatusNotFound, "invoice not found")
		return
	}
	if writeCreditRefusal(w, err) {
		return
	}
	if err != nil {
		h.log.Error().Err(err).Str("invoice_id", invoiceID).Msg("credit note: issue")
		Error(w, http.StatusInternalServerError, "internal error")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		if isCreditOverTotal(err) {
			creditConflict(w, accounting.CreditCodeOverRemaining, "the credit notes would credit more than the faktura's total")
			return
		}
		h.log.Error().Err(err).Msg("credit note: commit")
		Error(w, http.StatusInternalServerError, "internal error")
		return
	}

	out := issueCreditNoteResponse{
		CreditNoteID:     pc.ID,
		CreditNoteNumber: pc.Number,
		InvoiceNumber:    pc.InvoiceNumber,
		Amount:           oreKr(pc.AmountOre),
		AppliedToInvoice: oreKr(pc.AppliedOre),
		CreditOwed:       oreKr(pc.AmountOre - pc.AppliedOre),
	}
	if h.audit != nil {
		h.audit.LogAction(ctx, claims.ClubID, claims.UserID, r.RemoteAddr,
			audit.ActionInvoiceCreditNoteIssued, "invoice", pc.ID,
			map[string]any{
				"credit_note_number": pc.Number,
				"invoice_id":         invoiceID,
				"invoice_number":     pc.InvoiceNumber,
				"amount":             out.Amount,
				"applied_to_invoice": out.AppliedToInvoice,
				"credit_owed":        out.CreditOwed,
				"lines":              len(lines),
			})
	}

	h.deliverCreditNote(r, claims.ClubID, claims.UserID, invoiceID, pc, req.SendEmail, &out)
	JSON(w, http.StatusCreated, out)
}

// deliverCreditNote renders and stores a booked credit note's PDF and, when
// asked and the payer has an address, emails it. A failure leaves a booked
// credit note without a PDF, which Regenerer PDF makes, so it is reported in
// out rather than failing the request.
func (h *InvoiceHandler) deliverCreditNote(r *http.Request, clubID, actorID, invoiceID string, pc *accounting.PartialCredit,
	sendEmail bool, out *issueCreditNoteResponse) {
	ctx := r.Context()
	club, err := loadClubInvoiceFields(ctx, h.db, clubID)
	if err != nil {
		h.log.Error().Err(err).Msg("credit note: load club for PDF")
		out.PDFError = "club details could not be read"
		return
	}
	pdf, number, total, err := h.ensureInvoicePDF(ctx, clubID, pc.ID, club)
	if err != nil {
		h.log.Error().Err(err).Str("credit_note_id", pc.ID).Msg("credit note: render PDF")
		out.PDFError = "the PDF could not be made"
		return
	}
	// Credit applied to the unpaid faktura itself: its stored PDF asks for
	// the full total, so it is made again with the deduction and the net
	// (the previous one is archived), and a resend or reminder attaches it.
	if pc.AppliedOre > 0 {
		if err := h.regenerateOnePDF(ctx, clubID, actorID, r.RemoteAddr, invoiceID, club, ""); err != nil {
			h.log.Error().Err(err).Str("invoice_id", invoiceID).Msg("credit note: regenerate the faktura's PDF")
			out.InvoicePDFError = "the faktura's PDF was not made again; use Regenerer PDF"
		}
	}
	if !sendEmail || pc.DeliverTo == "" || h.email == nil {
		return
	}
	subject, body := email.CreditNoteSubject(club.Name, number), email.CreditNoteBody(pc.DisplayName, club.Name, number, total)
	mailCtx := h.invoiceMailContext(ctx, email.KindInvoice, clubID, pc.ID, "", total)
	if err := h.email.SendWithAttachment(mailCtx, pc.DeliverTo, subject, body, fmt.Sprintf("kreditnota-%d.pdf", number), pdf); err != nil {
		h.log.Error().Err(err).Str("credit_note_id", pc.ID).Msg("credit note: email")
		return
	}
	out.Emailed = true
	if h.audit != nil {
		h.audit.LogAction(ctx, clubID, actorID, r.RemoteAddr,
			audit.ActionInvoiceEmailed, "invoice", pc.ID,
			map[string]any{"email": pc.DeliverTo, "invoice_number": number})
	}
}

// usableCreditResponse is a credit note with credit left for the member.
type usableCreditResponse struct {
	ID                   string  `json:"id"`
	InvoiceNumber        int     `json:"invoice_number"`
	IssueDate            string  `json:"issue_date"`
	CreditsInvoiceNumber int     `json:"credits_invoice_number"`
	Reason               string  `json:"reason"`
	Available            float64 `json:"available"`
}

// HandleListUsableCredits answers GET /users/{userID}/credit-notes: the
// member's credit notes with credit left to deduct from a new faktura.
func (h *InvoiceHandler) HandleListUsableCredits(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	claims := middleware.GetClaims(ctx)
	if claims == nil {
		Error(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if h.ledger == nil {
		JSON(w, http.StatusOK, map[string]any{"items": []usableCreditResponse{}})
		return
	}
	userID := chi.URLParam(r, "userID")
	if _, err := uuid.Parse(userID); err != nil {
		Error(w, http.StatusNotFound, "user not found")
		return
	}
	credits, err := h.ledger.ListUsableCredits(ctx, claims.ClubID, userID)
	if err != nil {
		h.log.Error().Err(err).Msg("list usable credit")
		Error(w, http.StatusInternalServerError, "internal error")
		return
	}
	out := make([]usableCreditResponse, 0, len(credits))
	for _, c := range credits {
		out = append(out, usableCreditResponse{
			ID:                   c.ID,
			InvoiceNumber:        c.Number,
			IssueDate:            c.IssueDate.Format("2006-01-02"),
			CreditsInvoiceNumber: c.CreditsInvoiceNumber,
			Reason:               c.Reason,
			Available:            oreKr(c.AvailableOre),
		})
	}
	JSON(w, http.StatusOK, map[string]any{"items": out})
}

type creditPaidBackResponse struct {
	CreditNoteNumber int     `json:"credit_note_number"`
	Amount           float64 `json:"amount"`
}

// HandleMarkCreditPaidBack answers POST /invoices/{invoiceID}/credit-note/paid-back
// (treasurer/admin, fresh TOTP): the club paid the credit note's remaining
// credit back from the bank, so it is closed and never deducted again. It
// books nothing; the bank row is booked in Tildel.
func (h *InvoiceHandler) HandleMarkCreditPaidBack(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	claims := middleware.GetClaims(ctx)
	if claims == nil {
		Error(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if h.ledger == nil {
		Error(w, http.StatusServiceUnavailable, "accounting is not enabled")
		return
	}
	creditNoteID := chi.URLParam(r, "invoiceID")
	if _, err := uuid.Parse(creditNoteID); err != nil {
		Error(w, http.StatusNotFound, "credit note not found")
		return
	}
	pb, err := h.ledger.MarkCreditPaidBack(ctx, claims.ClubID, claims.UserID, creditNoteID)
	if errors.Is(err, pgx.ErrNoRows) {
		Error(w, http.StatusNotFound, "credit note not found")
		return
	}
	if writeCreditRefusal(w, err) {
		return
	}
	if err != nil {
		h.log.Error().Err(err).Str("credit_note_id", creditNoteID).Msg("credit paid back")
		Error(w, http.StatusInternalServerError, "internal error")
		return
	}
	if h.audit != nil {
		h.audit.LogAction(ctx, claims.ClubID, claims.UserID, r.RemoteAddr,
			audit.ActionInvoiceCreditPaidBack, "invoice", creditNoteID,
			map[string]any{"credit_note_number": pb.Number, "amount": oreKr(pb.AmountOre)})
	}
	JSON(w, http.StatusOK, creditPaidBackResponse{CreditNoteNumber: pb.Number, Amount: oreKr(pb.AmountOre)})
}
