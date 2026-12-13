package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"

	"github.com/brygge-klubb/brygge/internal/accounting"
	"github.com/brygge-klubb/brygge/internal/audit"
	"github.com/brygge-klubb/brygge/internal/auth"
	bcast "github.com/brygge-klubb/brygge/internal/broadcast"
	"github.com/brygge-klubb/brygge/internal/config"
	"github.com/brygge-klubb/brygge/internal/email"
	"github.com/brygge-klubb/brygge/internal/finance"
	"github.com/brygge-klubb/brygge/internal/middleware"
	"github.com/brygge-klubb/brygge/internal/payments"
	"github.com/brygge-klubb/brygge/internal/storage"
)

type InvoiceHandler struct {
	db      *pgxpool.Pool
	config  *config.Config
	email   email.Sender
	audit   *audit.Service
	s3Legal *storage.Client
	// providers are the online payment services this instance can charge
	// through; nil or empty means faktura are bank transfer (KID) only.
	providers *payments.Registry
	// mailJournal reads the mail server's delivery events for the
	// delivery log; nil when the host has no mail-log helper.
	mailJournal mailJournal
	// suppression removes an address from the SES suppression list; nil
	// when SES is not configured.
	suppression suppressionRemover
	log         zerolog.Logger

	// deliveries is the shared durable delivery queue (broadcasts +
	// invoice reminders). Bulk-reminder sends enqueue 'invoice_reminder'
	// rows here instead of an in-process channel, so a restart resumes the
	// batch and each send is throttled/retried by the delivery worker.
	// kickDelivery nudges that worker to drain immediately after an enqueue.
	// Both are nil until SetDeliveryQueue is called (only when SMTP is
	// configured); the bulk handler returns 503 otherwise.
	deliveries   *bcast.Store
	kickDelivery func()

	// ledger books a faktura into the GL when it is sent and reverses it
	// when it is voided. Nil when the accounting feature is off; the
	// repair sync in Bilag then remains the only booking path.
	ledger *accounting.Service

	// refunds tells the faktura list which card-paid fakturas the signed-in
	// treasurer or admin can refund; nil without refund support.
	refunds refundableOrders
}

// SetRefunds lets the faktura list mark the card-paid fakturas that can be
// refunded.
func (h *InvoiceHandler) SetRefunds(r refundableOrders) { h.refunds = r }

func NewInvoiceHandler(
	db *pgxpool.Pool,
	cfg *config.Config,
	emailClient email.Sender,
	auditService *audit.Service,
	s3Legal *storage.Client,
	providers *payments.Registry,
	log zerolog.Logger,
) *InvoiceHandler {
	return &InvoiceHandler{
		db:          db,
		config:      cfg,
		email:       emailClient,
		audit:       auditService,
		s3Legal:     s3Legal,
		providers:   providers,
		mailJournal: mailJournalFromConfig(cfg),
		log:         log.With().Str("handler", "invoices").Logger(),
	}
}

// SetDeliveryQueue wires the shared delivery store and worker-kick so
// bulk-reminder sends enqueue durably. Called at startup only when SMTP is
// configured (the invoice reminder Sender is registered on the same worker).
func (h *InvoiceHandler) SetDeliveryQueue(store *bcast.Store, kick func()) {
	h.deliveries = store
	h.kickDelivery = kick
}

// SetLedger enables booking fakturas into the GL at send and void time.
func (h *InvoiceHandler) SetLedger(svc *accounting.Service) {
	h.ledger = svc
}

// glBooking reports the GL outcome of a send. The send itself has already
// succeeded (the email went out), so a booking failure is returned here for
// the operator to see rather than failing the request; the Bilag repair
// sync books anything that was missed.
type glBooking struct {
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

// bookSentInvoice books a just-sent faktura. It never fails the caller.
func (h *InvoiceHandler) bookSentInvoice(ctx context.Context, clubID, invoiceID, actor string) *glBooking {
	if h.ledger == nil {
		return nil
	}
	status, err := h.ledger.BookInvoice(ctx, clubID, invoiceID, actor)
	if err != nil {
		h.log.Error().Err(err).Str("invoice_id", invoiceID).Msg("faktura sent but GL booking failed")
		return &glBooking{Status: "failed", Error: err.Error()}
	}
	return &glBooking{Status: string(status)}
}

type createInvoiceFullRequest struct {
	UserID         string             `json:"user_id"`
	DueDate        string             `json:"due_date"`
	FiscalPeriodID *string            `json:"fiscal_period_id,omitempty"`
	Lines          []invoiceLineInput `json:"lines"`
	SendEmail      bool               `json:"send_email"`
	// SkipExemptions bills the member in full even when one of their board
	// roles is configured as exempt for a line's price item (BRY-351).
	SkipExemptions bool `json:"skip_exemptions,omitempty"`
	// ApplyCreditNoteIDs are the member's credit notes whose unused credit
	// is deducted from this faktura (BRY-749), oldest first, until it is
	// covered. Each must be credit owed to the same member.
	ApplyCreditNoteIDs []string `json:"apply_credit_note_ids,omitempty"`

	// Optional organisation recipient. When RecipientKind is "organization"
	// the OrgName is required and the rest are optional overrides; the
	// PDF "Til:" block, address, and email destination use these fields
	// instead of the linked User's personal details. The User row is
	// still recorded as the contact owner so the invoice appears in
	// their member portal.
	RecipientKind          string  `json:"recipient_kind,omitempty"`
	RecipientOrgName       *string `json:"recipient_org_name,omitempty"`
	RecipientOrgNumber     *string `json:"recipient_org_number,omitempty"`
	RecipientOrgAddress    *string `json:"recipient_org_address,omitempty"`
	RecipientContactPerson *string `json:"recipient_contact_person,omitempty"`
	RecipientTheirRef      *string `json:"recipient_their_ref,omitempty"`
	RecipientEmail         *string `json:"recipient_email,omitempty"`
}

type invoiceLineInput struct {
	Description    string  `json:"description"`
	SubDescription string  `json:"sub_description,omitempty"`
	Quantity       int     `json:"quantity"`
	UnitPrice      float64 `json:"unit_price"`
	// AccountID is required for custom lines (lines without a price_item)
	// so journal postings can attribute revenue correctly. Optional for
	// price-item lines because the price_item carries its own account.
	AccountID   *string `json:"account_id,omitempty"`
	PriceItemID *string `json:"price_item_id,omitempty"`
	// TierCategory selects a tiered price set by category — the server
	// then looks up the matching tier slab for the chosen boat. Mutually
	// exclusive with PriceItemID; one must be set for non-custom lines.
	TierCategory *string `json:"tier_category,omitempty"`
	// BoatID is required for tiered lines (drives tier resolution) and
	// for items with requires_boat_selection=true.
	BoatID *string `json:"boat_id,omitempty"`
	// exemptionRole is set by the server on an offsetting exemption line;
	// clients cannot send it.
	exemptionRole string
	// category is the price item's category, resolved by the server when
	// the line is validated and stored on the line as it was at issue.
	category string
}

type invoiceResponse struct {
	ID            string     `json:"id"`
	InvoiceNumber int        `json:"invoice_number"`
	KID           string     `json:"kid_number"`
	UserID        string     `json:"user_id"`
	TotalAmount   float64    `json:"total_amount"`
	IssueDate     string     `json:"issue_date"`
	DueDate       string     `json:"due_date"`
	SentAt        *string    `json:"sent_at"`
	CreatedAt     time.Time  `json:"created_at"`
	GLBooking     *glBooking `json:"gl_booking,omitempty"`
	// Exemptions lists the role exemptions applied to this faktura.
	Exemptions []string `json:"exemptions,omitempty"`
	// AppliedCredits is the credit deducted from it (BRY-749); AmountDue is
	// what is left to pay.
	AppliedCredits []appliedCreditResponse `json:"applied_credits,omitempty"`
	AmountDue      float64                 `json:"amount_due"`
	// Warnings are problems that changed the outcome without failing it.
	Warnings []string `json:"warnings,omitempty"`
}

// appliedCreditResponse is credit from one credit note deducted from a
// faktura.
type appliedCreditResponse struct {
	CreditNoteID     string  `json:"credit_note_id"`
	CreditNoteNumber int     `json:"credit_note_number"`
	Amount           float64 `json:"amount"`
}

// HandleCreateInvoice generates a full invoice with KID, PDF, and optional email delivery.
func (h *InvoiceHandler) HandleCreateInvoice(w http.ResponseWriter, r *http.Request) { //nolint:gocognit,cyclop // sequential validation, pricing and insert of one faktura; split tracked in BRY-424
	ctx := r.Context()
	claims := middleware.GetClaims(ctx)
	if claims == nil {
		Error(w, http.StatusUnauthorized, "authentication required")
		return
	}

	var req createInvoiceFullRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		Error(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if req.DueDate == "" || len(req.Lines) == 0 {
		Error(w, http.StatusBadRequest, "due_date and at least one line item are required")
		return
	}
	for _, id := range req.ApplyCreditNoteIDs {
		if _, err := uuid.Parse(id); err != nil {
			Error(w, http.StatusBadRequest, "apply_credit_note_ids must be credit note ids")
			return
		}
	}
	if len(req.ApplyCreditNoteIDs) > 0 && req.UserID == "" {
		Error(w, http.StatusBadRequest, "credit can only be applied to a faktura for a member")
		return
	}

	dueDate, err := time.Parse("2006-01-02", req.DueDate)
	if err != nil {
		Error(w, http.StatusBadRequest, "invalid due_date format, use YYYY-MM-DD")
		return
	}

	// Look up member if a UserID was supplied. Member-less single
	// fakturas are valid (e.g. invoicing an external org with no
	// internal contact) — in that case the recipient name and address
	// have to come from the recipient_* override fields.
	var memberName, memberEmail string
	if req.UserID != "" {
		err = h.db.QueryRow(ctx,
			`SELECT full_name, email
			 FROM users WHERE id = $1 AND club_id = $2 AND kind = 'person'`,
			req.UserID, claims.ClubID,
		).Scan(&memberName, &memberEmail)
		if err == pgx.ErrNoRows {
			Error(w, http.StatusNotFound, "user not found")
			return
		}
		if err != nil {
			h.log.Error().Err(err).Msg("failed to look up member for invoice")
			Error(w, http.StatusInternalServerError, "internal error")
			return
		}
	}

	// Resolve and validate every line. Custom lines (no price_item_id
	// and no tier_category) must carry an account_id. Tiered lines
	// resolve to a specific price_items row matching the chosen boat's
	// beam/length on the tier_dimension. Lines whose price item flags
	// requires_boat_selection=true must include a boat_id; the server
	// auto-fills sub_description with the boat detail to mirror the
	// bulk flow's PDF output.
	resolvedLines := make([]invoiceLineInput, len(req.Lines))
	var total float64
	for i, line := range req.Lines {
		if line.Quantity < 1 {
			Error(w, http.StatusBadRequest, "quantity must be at least 1")
			return
		}
		if line.PriceItemID != nil && line.TierCategory != nil {
			Error(w, http.StatusBadRequest, "line cannot specify both price_item_id and tier_category")
			return
		}
		isCustom := line.PriceItemID == nil && line.TierCategory == nil
		if isCustom && (line.AccountID == nil || *line.AccountID == "") {
			Error(w, http.StatusBadRequest, "custom line items require an account_id")
			return
		}

		resolved := line // copy

		switch {
		case line.PriceItemID != nil:
			var pricingKind string
			var requiresBoat bool
			if err := h.db.QueryRow(ctx,
				`SELECT pricing_kind, requires_boat_selection, category
				   FROM price_items WHERE id = $1 AND club_id = $2 AND is_active`,
				*line.PriceItemID, claims.ClubID,
			).Scan(&pricingKind, &requiresBoat, &resolved.category); err != nil {
				Error(w, http.StatusBadRequest, "price item not found or inactive")
				return
			}
			if pricingKind == "tiered" {
				Error(w, http.StatusBadRequest, "tiered price items must be selected via tier_category, not price_item_id")
				return
			}
			if requiresBoat && (line.BoatID == nil || *line.BoatID == "") {
				Error(w, http.StatusBadRequest, "this price item requires a boat selection")
				return
			}
			if line.BoatID != nil && *line.BoatID != "" {
				info, err := h.boatInfo(ctx, claims.ClubID, req.UserID, *line.BoatID)
				if err != "" {
					Error(w, http.StatusBadRequest, err)
					return
				}
				if resolved.SubDescription == "" {
					resolved.SubDescription = describeSlipBoat(info)
				}
			}

		case line.TierCategory != nil:
			if line.BoatID == nil || *line.BoatID == "" {
				Error(w, http.StatusBadRequest, "tiered line items require a boat_id")
				return
			}
			info, errMsg := h.boatInfo(ctx, claims.ClubID, req.UserID, *line.BoatID)
			if errMsg != "" {
				Error(w, http.StatusBadRequest, errMsg)
				return
			}
			tier, dim, errMsg := h.resolveTier(ctx, claims.ClubID, *line.TierCategory, info)
			if errMsg != "" {
				Error(w, http.StatusBadRequest, errMsg)
				return
			}
			// Server-side resolution wins over whatever amount the client
			// computed — keeps prices canonical.
			resolved.PriceItemID = &tier.id
			resolved.category = tier.category
			resolved.TierCategory = nil
			resolved.UnitPrice = tier.amount
			if resolved.Description == "" {
				resolved.Description = tier.desc
			}
			if resolved.SubDescription == "" {
				resolved.SubDescription = describeSlipBoat(info)
			}
			_ = dim
		}

		resolvedLines[i] = resolved
		total += float64(resolved.Quantity) * resolved.UnitPrice
	}

	// Role exemptions (BRY-351): a member whose board role is exempt from a
	// line's price item gets an offsetting line right after it, booked to
	// the club's exemption expense account.
	var appliedExemptions, warnings []string
	// A credit note (negative total) never gets exemptions: an offset on a
	// negative line would be positive and cancel the credit itself.
	if req.UserID != "" && !req.SkipExemptions && total >= 0 {
		exemptions, err := loadExemptionConfig(ctx, h.db, claims.ClubID)
		if err != nil {
			h.log.Error().Err(err).Msg("failed to load exemptions")
			Error(w, http.StatusInternalServerError, "internal error")
			return
		}
		if exemptions.misconfigured() {
			warnings = append(warnings, "exemptions are configured but no valid expense account is set; the member is billed in full")
		}
		if exemptions.active() {
			held, err := memberRoles(ctx, h.db, claims.ClubID, req.UserID)
			if err != nil {
				h.log.Error().Err(err).Msg("failed to load member roles")
				Error(w, http.StatusInternalServerError, "internal error")
				return
			}
			withExemptions := make([]invoiceLineInput, 0, len(resolvedLines))
			for _, line := range resolvedLines {
				withExemptions = append(withExemptions, line)
				if line.PriceItemID == nil {
					continue
				}
				role, ok := exemptions.match(held, line.category, *line.PriceItemID)
				if !ok {
					continue
				}
				amount := float64(line.Quantity) * line.UnitPrice
				if amount <= 0 {
					continue
				}
				acct := exemptions.expenseAccountID
				offset := invoiceLineInput{
					Description:    exemptionLineDescription(role),
					SubDescription: line.Description,
					Quantity:       1,
					UnitPrice:      -amount,
					AccountID:      &acct,
					PriceItemID:    line.PriceItemID,
					exemptionRole:  role,
					category:       line.category,
				}
				withExemptions = append(withExemptions, offset)
				total -= amount
				appliedExemptions = append(appliedExemptions, role)
			}
			resolvedLines = withExemptions
		}
	}

	// Get club settings for PDF. bank_account resolution prefers the
	// row flagged is_default_for_invoices in club_bank_accounts; the
	// clubs.bank_account column is the fallback for the deprecation
	// window. See DIL-338/341.
	club, err := loadClubInvoiceFields(ctx, h.db, claims.ClubID)
	if err != nil {
		h.log.Error().Err(err).Msg("failed to get club details for invoice")
		Error(w, http.StatusInternalServerError, "internal error")
		return
	}
	clubName, bankAccount := club.Name, club.BankAccount

	// Resolve recipient overrides. recipient_org_name doubles as the
	// canonical recipient name in *both* private and organisation modes
	// — when private, it's the person's name; when organisation, it's
	// the legal entity's name. recipient_org_address is the analogous
	// address override. The org-only extras (org number, Att:, deres
	// ref.) are only consulted when recipient_kind = 'organization'.
	deref := func(p *string) string {
		if p == nil {
			return ""
		}
		return strings.TrimSpace(*p)
	}
	overrideName := deref(req.RecipientOrgName)
	overrideAddress := deref(req.RecipientOrgAddress)

	// The buyer name on the PDF for the private path: override, else the
	// member's name (loadStoredInvoicePDF reads both back from the stored
	// faktura). Without either we can't issue an invoice — the PDF needs
	// *some* "Til:" line.
	if overrideName == "" && memberName == "" && req.RecipientKind != "organization" {
		Error(w, http.StatusBadRequest, "recipient name is required (select a member or fill the recipient field)")
		return
	}

	var orgRecipient *finance.OrgRecipient
	if req.RecipientKind == "organization" {
		if overrideName == "" {
			Error(w, http.StatusBadRequest, "recipient_org_name is required when recipient_kind=organization")
			return
		}
		contact := deref(req.RecipientContactPerson)
		if contact == "" {
			contact = memberName
		}
		orgRecipient = &finance.OrgRecipient{
			Name:          overrideName,
			OrgNumber:     deref(req.RecipientOrgNumber),
			Address:       finance.SplitAddress(overrideAddress),
			ContactPerson: contact,
			TheirRef:      deref(req.RecipientTheirRef),
		}
	}

	// Store invoice. Recipient overrides (org_name, org_number, etc.)
	// are persisted alongside the linked user_id so the contact still
	// sees the invoice in their portal but reissues / PDF regenerations
	// will faithfully reproduce the org-addressed version. Lines carry
	// account_id and price_item_id so the journal posting can attribute
	// revenue and the dedup index can see which price item drove the line;
	// the item's category is stored on the line so GL booking resolves the
	// revenue account as it was at issue, and dedup and the admin chip
	// query work per line on multi-category invoices.
	draft := accounting.InvoiceDraft{
		DueDate:                dueDate,
		FiscalPeriodID:         req.FiscalPeriodID,
		RecipientKind:          req.RecipientKind,
		RecipientOrgName:       req.RecipientOrgName,
		RecipientOrgNumber:     req.RecipientOrgNumber,
		RecipientOrgAddress:    req.RecipientOrgAddress,
		RecipientContactPerson: recipientContact(req.RecipientContactPerson, orgRecipient),
		RecipientTheirRef:      req.RecipientTheirRef,
		RecipientEmail:         req.RecipientEmail,
		MemberName:             memberName,
		MemberEmail:            memberEmail,
	}
	// user_id is nullable: NULL when not supplied so the FK stays satisfied
	// for member-less invoices.
	if req.UserID != "" {
		draft.UserID = &req.UserID
	}
	for _, line := range resolvedLines {
		dl := accounting.InvoiceDraftLine{
			Description:    line.Description,
			SubDescription: line.SubDescription,
			Quantity:       line.Quantity,
			UnitPrice:      line.UnitPrice,
			AccountID:      line.AccountID,
			PriceItemID:    line.PriceItemID,
		}
		if line.PriceItemID != nil {
			c := line.category
			dl.Category = &c
		}
		if line.exemptionRole != "" {
			r := line.exemptionRole
			dl.ExemptionRole = &r
		}
		draft.Lines = append(draft.Lines, dl)
	}
	// The faktura and its lines are written in one transaction: a line the
	// database refuses fails the whole faktura instead of leaving one whose
	// total disagrees with its lines.
	tx, err := h.db.Begin(ctx)
	if err != nil {
		h.log.Error().Err(err).Msg("failed to begin invoice transaction")
		Error(w, http.StatusInternalServerError, "internal error")
		return
	}
	defer tx.Rollback(ctx)
	var creditPlan []accounting.CreditToApply
	if len(req.ApplyCreditNoteIDs) > 0 {
		totalOre := int64(math.Round(total * 100))
		if totalOre <= 0 {
			creditConflict(w, accounting.CreditCodeNotUsable, "credit can only be deducted from a faktura with something to pay")
			return
		}
		creditPlan, err = accounting.PlanCreditApplicationsTx(ctx, tx, claims.ClubID, req.UserID, req.ApplyCreditNoteIDs, totalOre)
		if writeCreditRefusal(w, err) {
			return
		}
		if err != nil {
			h.log.Error().Err(err).Msg("failed to plan credit for invoice")
			Error(w, http.StatusInternalServerError, "internal error")
			return
		}
	}
	created, err := accounting.CreateInvoiceTx(ctx, tx, claims.ClubID, draft)
	if err != nil {
		h.log.Error().Err(err).Msg("failed to store invoice")
		Error(w, http.StatusInternalServerError, "internal error")
		return
	}
	if err := accounting.InsertCreditApplicationsTx(ctx, tx, claims.ClubID, claims.UserID, created.ID, creditPlan); err != nil {
		if writeCreditRefusal(w, err) {
			return
		}
		h.log.Error().Err(err).Msg("failed to apply credit to invoice")
		Error(w, http.StatusInternalServerError, "internal error")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		h.log.Error().Err(err).Msg("failed to commit invoice")
		Error(w, http.StatusInternalServerError, "internal error")
		return
	}
	invoiceID, invoiceSeq, kid, createdAt := created.ID, created.Number, created.KID, created.CreatedAt

	// The PDF is rendered after the commit, from the stored faktura, so typst
	// never runs under the club's numbering lock (invariants.md). It stores
	// the PDF (S3 when configured) and the Betal nå checkout order the QR code
	// and the email share. A faktura whose PDF failed stays a draft without
	// one; preview and send render it again (ensureInvoicePDF).
	pdfData, _, _, pdfErr := h.ensureInvoicePDF(ctx, claims.ClubID, invoiceID, club)
	if pdfErr != nil {
		h.log.Error().Err(pdfErr).Str("invoice_id", invoiceID).Msg("render invoice PDF")
		warnings = append(warnings, "the PDF could not be made; the faktura is saved as a draft and was not sent")
	}

	// Send email if requested. Org fakturas commonly have a shared
	// invoicing inbox (e.g. faktura@org.no); when the admin supplied
	// a recipient_email override we use that, otherwise fall back to
	// the contact person's personal email.
	var sentAt *string
	deliverTo := memberEmail
	deliverName := memberName
	if req.RecipientEmail != nil && strings.TrimSpace(*req.RecipientEmail) != "" {
		deliverTo = strings.TrimSpace(*req.RecipientEmail)
	}
	if orgRecipient != nil {
		deliverName = orgRecipient.Name
	}
	var gl *glBooking
	if req.SendEmail && pdfErr == nil {
		// Invoice locale follows the requesting admin's UI language for now.
		// DIL-185 (users.preferred_locale) will swap this for per-member.
		sentAt, gl = h.emailNewInvoice(ctx, newInvoiceMail{
			clubID: claims.ClubID, actorID: claims.UserID, remoteAddr: r.RemoteAddr,
			invoiceID: invoiceID, number: invoiceSeq, kid: kid, total: total, dueDate: dueDate,
			deliverTo: deliverTo, deliverName: deliverName,
			clubName: clubName, bankAccount: bankAccount, locale: email.DetectLocale(r), pdf: pdfData,
		})
	}

	if h.audit != nil {
		h.audit.LogAction(ctx, claims.ClubID, claims.UserID, r.RemoteAddr,
			audit.ActionInvoiceCreated, "invoice", invoiceID,
			map[string]any{"invoice_number": invoiceSeq, "kid": kid, "total": total, "user_id": req.UserID,
				"exemptions": appliedExemptions})
		for _, p := range creditPlan {
			h.audit.LogAction(ctx, claims.ClubID, claims.UserID, r.RemoteAddr,
				audit.ActionInvoiceCreditApplied, "invoice", invoiceID,
				map[string]any{"invoice_number": invoiceSeq, "credit_note_id": p.CreditNoteID,
					"credit_note_number": p.CreditNoteNumber, "amount": float64(p.AmountOre) / 100})
		}
	}
	appliedResp := make([]appliedCreditResponse, 0, len(creditPlan))
	amountDue := total
	for _, p := range creditPlan {
		appliedResp = append(appliedResp, appliedCreditResponse{
			CreditNoteID: p.CreditNoteID, CreditNoteNumber: p.CreditNoteNumber, Amount: float64(p.AmountOre) / 100,
		})
		amountDue -= float64(p.AmountOre) / 100
	}

	JSON(w, http.StatusCreated, invoiceResponse{
		ID:             invoiceID,
		InvoiceNumber:  invoiceSeq,
		KID:            kid,
		UserID:         req.UserID,
		TotalAmount:    total,
		IssueDate:      time.Now().Format("2006-01-02"),
		DueDate:        req.DueDate,
		SentAt:         sentAt,
		CreatedAt:      createdAt,
		GLBooking:      gl,
		Exemptions:     appliedExemptions,
		Warnings:       warnings,
		AppliedCredits: appliedResp,
		AmountDue:      math.Round(amountDue*100) / 100,
	})
}

// newInvoiceMail is a just-created faktura on its way to its payer.
type newInvoiceMail struct {
	clubID, actorID, remoteAddr string
	invoiceID                   string
	number                      int
	kid                         string
	total                       float64
	dueDate                     time.Time
	deliverTo, deliverName      string
	clubName, bankAccount       string
	locale                      string
	pdf                         []byte
}

// emailNewInvoice is the step after a faktura is created that sends it: it
// emails the PDF with the pay link and, once the mail is out, stamps sent_at,
// books the faktura and audits the send. sentAt is nil when nothing went out
// (no mail service or address, or the mail failed); the faktura then stays a
// draft. The single create form and "Ny faktura" after a refund both use it.
func (h *InvoiceHandler) emailNewInvoice(ctx context.Context, m newInvoiceMail) (sentAt *string, gl *glBooking) {
	if h.email == nil || m.deliverTo == "" {
		return nil, nil
	}
	filename := invoiceAttachmentName(fmt.Sprintf("faktura-%d.pdf", m.number), m.total)
	subject, htmlBody := h.invoiceMessage(ctx, m.locale, m.clubID, m.invoiceID, m.deliverName, m.clubName,
		m.number, m.dueDate, m.total, m.kid, m.bankAccount, false)
	mailCtx := h.invoiceMailContext(ctx, email.KindInvoice, m.clubID, m.invoiceID, "", m.total)
	if err := h.email.SendWithAttachment(mailCtx, m.deliverTo, subject, htmlBody, filename, m.pdf); err != nil {
		// An ambiguous send is left a draft too; it shows as unknown in the
		// delivery log, which is where the treasurer decides on a resend.
		h.log.Error().Err(err).Bool("ambiguous", errors.Is(err, email.ErrDeliveryAmbiguous)).
			Str("email", m.deliverTo).Msg("failed to send invoice email")
		return nil, nil
	}
	now := time.Now().Format(time.RFC3339)
	// The email is already out, so the response still reports it sent;
	// a stale sent_at only skews the sent/unsent views until resent.
	if _, err := h.db.Exec(ctx, `UPDATE invoices SET sent_at = NOW() WHERE id = $1`, m.invoiceID); err != nil {
		h.log.Error().Err(err).Str("invoice_id", m.invoiceID).Msg("invoice emailed but sent_at not recorded")
	}
	gl = h.bookSentInvoice(ctx, m.clubID, m.invoiceID, m.actorID)
	if h.audit != nil {
		h.audit.LogAction(ctx, m.clubID, m.actorID, m.remoteAddr,
			audit.ActionInvoiceEmailed, "invoice", m.invoiceID,
			map[string]any{"email": m.deliverTo, "invoice_number": m.number})
	}
	return &now, gl
}

// invoiceMessage is the subject and HTML body of the email that carries an
// issued faktura or credit note. A credit note (negative total) asks for
// nothing: no payment details and no pay link, so a recipient is never
// prompted to pay one. So does the faktura a failed card refund issued, which
// is settled when it is issued; settled is true for it (refundRefailInvoiceSQL,
// read by the caller with the rest of the faktura).
func (h *InvoiceHandler) invoiceMessage(ctx context.Context, locale, clubID, invoiceID, memberName, clubName string,
	number int, dueDate time.Time, total float64, kid, bankAccount string, settled bool) (subject, body string) {
	if isCreditTotal(total) {
		return email.CreditNoteSubject(clubName, number), email.CreditNoteBody(memberName, clubName, number, total)
	}
	// Credit deducted from the faktura (BRY-749): the email asks for what is
	// due, as the PDF does, and lists the deduction under the lines.
	credits := h.appliedCredits(ctx, invoiceID)
	for _, c := range credits {
		total -= c.Amount
	}
	total = math.Round(total*100) / 100
	// The faktura a failed refund issued is paid already: it is told as such,
	// with no KID, account or pay link to act on.
	if settled {
		return email.RefundDocumentSubject(clubName, number, total), email.RefundDocumentBody(memberName, clubName, number, total)
	}
	// Offer online payment as a secondary option; the email frames bank
	// transfer with KID as preferred. Non-fatal: an empty URL (whenever
	// ensureFakturaOrderToken offers no link) just renders the KID-only
	// email. The durable link is usually made when the PDF is rendered (its
	// QR code); the email reuses it, and so do resends and reminders.
	payURL := h.orderPayURL(h.ensureFakturaOrderToken(ctx, clubID, invoiceID, true))
	return email.InvoiceSubject(locale, clubName, number),
		email.InvoiceBody(locale, memberName, clubName, number, dueDate, total, kid, bankAccount, payURL, h.emailPayMethods(payURL, total),
			h.invoiceEmailLines(ctx, invoiceID))
}

// appliedCredits is the credit deducted from a faktura. Best effort: a
// failed read is logged and the email asks for the faktura total, as it did
// before credit could be applied; the PDF still shows the deduction.
func (h *InvoiceHandler) appliedCredits(ctx context.Context, invoiceID string) []finance.AppliedCredit {
	if h.db == nil {
		return nil
	}
	credits, err := accounting.LoadAppliedCredits(ctx, h.db, invoiceID)
	if err != nil {
		h.log.Warn().Err(err).Str("invoice_id", invoiceID).Msg("applied credit not loaded for email")
		return nil
	}
	return credits
}

// invoiceEmailLines is a faktura's lines for the "Gjelder" list of its email.
// Best effort: without them the email only omits the list, and the attached
// PDF still has every line.
func (h *InvoiceHandler) invoiceEmailLines(ctx context.Context, invoiceID string) []email.InvoiceLine {
	if h.db == nil {
		return nil
	}
	lines, err := h.loadInvoiceLinesForPDF(ctx, invoiceID)
	if err != nil {
		h.log.Warn().Err(err).Str("invoice_id", invoiceID).Msg("invoice lines not loaded for email; sending without them")
		return nil
	}
	out := make([]email.InvoiceLine, len(lines))
	for i, l := range lines {
		// The PDF's line total, so the email and the attachment agree.
		out[i] = email.InvoiceLine{
			Description:    l.Description,
			SubDescription: l.SubDescription,
			Amount:         float64(l.Quantity) * l.UnitPrice,
		}
	}
	for _, c := range h.appliedCredits(ctx, invoiceID) {
		out = append(out, email.InvoiceLine{
			Description: fmt.Sprintf("Fratrekk kreditnota %d", c.CreditNoteNumber),
			Amount:      -c.Amount,
		})
	}
	return out
}

// recipientContact is the "Att:" contact stored with an organisation
// faktura: the form's contact, or the member it defaults to, so the PDF
// rendered from the stored faktura prints the same line.
func recipientContact(req *string, org *finance.OrgRecipient) *string {
	if org == nil || org.ContactPerson == "" {
		return req
	}
	c := org.ContactPerson
	return &c
}

// isCreditTotal is true for the total of a credit note.
func isCreditTotal(total float64) bool {
	return math.Round(total*100) < 0
}

// invoiceMailContext tags ctx for the email that carries a faktura, so the
// send is logged against it (email_sends) and its member. kind is the
// faktura's own kind; a credit note (negative total) is logged as one.
// userID may be empty, in which case the faktura's member is looked up.
func (h *InvoiceHandler) invoiceMailContext(ctx context.Context, kind email.Kind, clubID, invoiceID, userID string, total float64) context.Context {
	if userID == "" && h.db != nil {
		// Best effort: without it the row is only unlinked from the member.
		_ = h.db.QueryRow(ctx,
			`SELECT COALESCE(user_id::text, '') FROM invoices WHERE id = $1 AND club_id = $2`,
			invoiceID, clubID,
		).Scan(&userID)
	}
	if kind == email.KindInvoice && isCreditTotal(total) {
		kind = email.KindCreditNote
	}
	return email.WithSendMeta(ctx, email.SendMeta{
		ClubID: clubID, Kind: kind, UserID: userID,
		RelatedType: "invoice", RelatedID: invoiceID,
	})
}

// invoiceAttachmentName renames a faktura's PDF filename for a credit note.
func invoiceAttachmentName(name string, total float64) string {
	if rest, ok := strings.CutPrefix(name, "faktura-"); ok && isCreditTotal(total) {
		return "kreditnota-" + rest
	}
	return name
}

// boatInfo loads the boat + matching slip context (if any) for a
// boat_id chosen on a single-faktura line. Verifies the boat belongs
// to the user and club. Falls back to slipBoatInfo so describeSlipBoat
// can render a unified sub-description.
func (h *InvoiceHandler) boatInfo(ctx context.Context, clubID, userID, boatID string) (*slipBoatInfo, string) {
	var (
		ownerID     *string
		beam        *float64
		length      *float64
		boatName    *string
		mfg         *string
		model       *string
		slipSection *string
		slipNumber  *string
	)
	err := h.db.QueryRow(ctx,
		`SELECT b.user_id, b.beam_m, b.length_m, b.name, b.manufacturer, b.model,
		        s.section, s.number
		   FROM boats b
		   LEFT JOIN slip_assignments sa ON sa.boat_id = b.id AND sa.released_at IS NULL
		   LEFT JOIN slips s ON s.id = sa.slip_id
		  WHERE b.id = $1 AND b.club_id = $2`,
		boatID, clubID,
	).Scan(&ownerID, &beam, &length, &boatName, &mfg, &model, &slipSection, &slipNumber)
	if err == pgx.ErrNoRows {
		return nil, "boat not found"
	}
	if err != nil {
		h.log.Error().Err(err).Msg("boat lookup failed")
		return nil, "boat lookup failed"
	}
	if ownerID == nil || *ownerID != userID {
		return nil, "boat does not belong to selected member"
	}
	info := &slipBoatInfo{beam: beam, length: length}
	if boatName != nil {
		info.boatName = *boatName
	}
	if mfg != nil {
		info.mfg = *mfg
	}
	if model != nil {
		info.model = *model
	}
	if slipSection != nil && slipNumber != nil {
		if len(*slipNumber) > 0 && len(*slipSection) > 0 && string((*slipNumber)[0]) != *slipSection {
			info.slipLbl = *slipSection + *slipNumber
		} else {
			info.slipLbl = *slipNumber
		}
	}
	return info, ""
}

// resolveTier picks the tier slab in `category` whose min/max range
// covers the boat's beam or length per the category's tier_dimension.
// Returns the chosen priceTier and the dimension actually used, or an
// error message if no tier matched / the dimension data is missing.
func (h *InvoiceHandler) resolveTier(ctx context.Context, clubID, category string, info *slipBoatInfo) (priceTier, string, string) {
	rows, err := h.db.Query(ctx,
		`SELECT id, category, amount, description, metadata, tier_dimension
		   FROM price_items
		  WHERE club_id = $1 AND category = $2 AND is_active
		    AND pricing_kind = 'tiered'`,
		clubID, category,
	)
	if err != nil {
		h.log.Error().Err(err).Msg("tier lookup failed")
		return priceTier{}, "", "tier lookup failed"
	}
	defer rows.Close()
	var dimension string
	var tiers []priceTier
	for rows.Next() {
		var t priceTier
		var meta json.RawMessage
		var dim *string
		if err := rows.Scan(&t.id, &t.category, &t.amount, &t.desc, &meta, &dim); err != nil {
			return priceTier{}, "", "tier scan failed"
		}
		var m struct {
			BeamMin   *float64 `json:"beam_min"`
			BeamMax   *float64 `json:"beam_max"`
			LengthMin *float64 `json:"length_min"`
			LengthMax *float64 `json:"length_max"`
		}
		_ = json.Unmarshal(meta, &m)
		if dim != nil && *dim == "length" {
			t.tierMin = m.LengthMin
			t.tierMax = m.LengthMax
			dimension = "length"
		} else {
			t.tierMin = m.BeamMin
			t.tierMax = m.BeamMax
			dimension = "beam"
		}
		tiers = append(tiers, t)
	}
	if len(tiers) == 0 {
		return priceTier{}, "", "no tiered items in category " + category
	}
	var measure *float64
	if dimension == "length" {
		measure = info.length
	} else {
		measure = info.beam
	}
	if measure == nil {
		return priceTier{}, dimension, "boat has no " + dimension + " recorded"
	}
	for i := range tiers {
		t := &tiers[i]
		if t.tierMin == nil || t.tierMax == nil {
			continue
		}
		if *measure >= *t.tierMin && *measure < *t.tierMax {
			return *t, dimension, ""
		}
	}
	return priceTier{}, dimension, dimension + " has no matching tier"
}

// HandleGetInvoicePDF returns the stored PDF for an invoice.
func (h *InvoiceHandler) HandleGetInvoicePDF(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	claims := middleware.GetClaims(ctx)
	if claims == nil {
		Error(w, http.StatusUnauthorized, "authentication required")
		return
	}

	invoiceID := chi.URLParam(r, "invoiceID")
	if invoiceID == "" {
		Error(w, http.StatusBadRequest, "invoice ID is required")
		return
	}

	var pdfData []byte
	var s3Key string
	var invoiceNumber int
	var memberLast, memberFirst string
	var fiscalYear *int
	err := h.db.QueryRow(ctx,
		`SELECT COALESCE(i.s3_key, ''), i.pdf_data, i.invoice_number,
		        COALESCE(u.last_name, ''), COALESCE(u.first_name, ''),
		        fp.year
		   FROM invoices i
		   LEFT JOIN users u ON u.id = i.user_id
		   LEFT JOIN fiscal_periods fp ON fp.id = i.fiscal_period_id
		  WHERE i.id = $1 AND i.club_id = $2`,
		invoiceID, claims.ClubID,
	).Scan(&s3Key, &pdfData, &invoiceNumber, &memberLast, &memberFirst, &fiscalYear)
	if err == pgx.ErrNoRows {
		Error(w, http.StatusNotFound, "invoice not found")
		return
	}
	if err != nil {
		h.log.Error().Err(err).Msg("failed to fetch invoice PDF")
		Error(w, http.StatusInternalServerError, "internal error")
		return
	}

	pdfBytes, fetchErr := h.invoicePDF(ctx, claims.ClubID, invoiceID, s3Key, pdfData)
	if fetchErr != nil || pdfBytes == nil {
		Error(w, http.StatusNotFound, "PDF not available for this invoice")
		return
	}

	// Default to inline so clicking "preview" opens the PDF in the
	// browser viewer. Append ?download=1 to force a save dialog.
	disposition := "inline"
	if r.URL.Query().Get("download") != "" {
		disposition = "attachment"
	}
	filename := buildInvoiceFilename(invoiceNumber, memberLast, memberFirst, fiscalYear)
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`%s; filename="%s"`, disposition, filename))
	w.Write(pdfBytes)
}

// HandleGetMyInvoicePDF serves a member their own invoice PDF, inline by
// default. Scoped to the authenticated user (and to sent/imported open
// invoices, mirroring HandleListMyInvoices) so a member can only open
// fakturas that are actually theirs and visible to them.
//
//	GET /members/me/invoices/{invoiceID}/pdf
func (h *InvoiceHandler) HandleGetMyInvoicePDF(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	claims := middleware.GetClaims(ctx)
	if claims == nil {
		Error(w, http.StatusUnauthorized, "authentication required")
		return
	}

	invoiceID := chi.URLParam(r, "invoiceID")
	if invoiceID == "" {
		Error(w, http.StatusBadRequest, "invoice ID is required")
		return
	}

	var pdfData []byte
	var s3Key string
	var invoiceNumber int
	var memberLast, memberFirst string
	var fiscalYear *int
	err := h.db.QueryRow(ctx,
		`SELECT COALESCE(i.s3_key, ''), i.pdf_data, i.invoice_number,
		        COALESCE(u.last_name, ''), COALESCE(u.first_name, ''),
		        fp.year
		   FROM invoices i
		   LEFT JOIN users u ON u.id = i.user_id
		   LEFT JOIN fiscal_periods fp ON fp.id = i.fiscal_period_id
		  WHERE i.id = $1 AND i.club_id = $2 AND i.user_id = $3
		    AND i.status = 'open'
		    AND (i.sent_at IS NOT NULL OR i.import_source IS NOT NULL)`,
		invoiceID, claims.ClubID, claims.UserID,
	).Scan(&s3Key, &pdfData, &invoiceNumber, &memberLast, &memberFirst, &fiscalYear)
	if err == pgx.ErrNoRows {
		Error(w, http.StatusNotFound, "invoice not found")
		return
	}
	if err != nil {
		h.log.Error().Err(err).Msg("failed to fetch my invoice PDF")
		Error(w, http.StatusInternalServerError, "internal error")
		return
	}

	pdfBytes, fetchErr := h.fetchInvoicePDFBytes(ctx, s3Key, pdfData)
	if fetchErr != nil || pdfBytes == nil {
		Error(w, http.StatusNotFound, "PDF not available for this invoice")
		return
	}

	disposition := "inline"
	if r.URL.Query().Get("download") != "" {
		disposition = "attachment"
	}
	filename := buildInvoiceFilename(invoiceNumber, memberLast, memberFirst, fiscalYear)
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`%s; filename="%s"`, disposition, filename))
	w.Write(pdfBytes)
}

// buildInvoiceFilename produces a descriptive, ASCII-safe filename
// such as "faktura-0001-dillon-ryan-2026.pdf" so a folder of saved
// invoices sorts and searches sensibly.
func buildInvoiceFilename(num int, last, first string, year *int) string {
	parts := []string{fmt.Sprintf("faktura-%04d", num)}
	if s := slugify(last); s != "" {
		parts = append(parts, s)
	}
	if s := slugify(first); s != "" {
		parts = append(parts, s)
	}
	if year != nil && *year > 0 {
		parts = append(parts, fmt.Sprintf("%d", *year))
	}
	return strings.Join(parts, "-") + ".pdf"
}

// nilIfEmpty returns nil when s is empty, otherwise s. Useful for
// nullable TEXT columns that should be NULL rather than an empty string.
func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// invoicePDFKey returns the S3 key for a live invoice PDF.
func invoicePDFKey(clubID, invoiceID string) string {
	return fmt.Sprintf("clubs/%s/invoices/%s.pdf", clubID, invoiceID)
}

// uploadInvoicePDFToS3 uploads pdfData to S3 and nulls invoices.pdf_data.
// Non-fatal: logs on failure and leaves pdf_data intact as a fallback.
func (h *InvoiceHandler) uploadInvoicePDFToS3(ctx context.Context, invoiceID, clubID string, pdfData []byte) {
	if h.s3Legal == nil || !h.s3Legal.IsConfigured() {
		return
	}
	key := invoicePDFKey(clubID, invoiceID)
	if err := h.s3Legal.Upload(ctx, key, bytes.NewReader(pdfData), int64(len(pdfData)), "application/pdf"); err != nil {
		h.log.Warn().Err(err).Str("invoice_id", invoiceID).Msg("S3 upload failed; PDF retained in DB")
		return
	}
	if _, err := h.db.Exec(ctx,
		`UPDATE invoices SET pdf_data = NULL, s3_key = $1 WHERE id = $2`,
		key, invoiceID,
	); err != nil {
		h.log.Warn().Err(err).Str("invoice_id", invoiceID).Msg("failed to wipe pdf_data after S3 upload")
	}
}

// fetchInvoicePDFBytes returns the PDF bytes for an invoice, preferring S3
// over the legacy pdf_data column.
func (h *InvoiceHandler) fetchInvoicePDFBytes(ctx context.Context, s3Key string, pdfData []byte) ([]byte, error) {
	if s3Key != "" && h.s3Legal != nil && h.s3Legal.IsConfigured() {
		data, err := h.s3Legal.Get(ctx, s3Key)
		if err == nil {
			return data, nil
		}
		h.log.Warn().Err(err).Str("key", s3Key).Msg("S3 get failed; falling back to DB")
	}
	return pdfData, nil
}

func slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == 'å':
			b.WriteString("aa")
		case r == 'æ':
			b.WriteString("ae")
		case r == 'ø':
			b.WriteString("oe")
		case r == ' ' || r == '-' || r == '_':
			b.WriteRune('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

type draftInvoiceRow struct {
	ID            string    `json:"id"`
	InvoiceNumber int       `json:"invoice_number"`
	UserID        *string   `json:"user_id"`
	MemberName    string    `json:"member_name"`
	MemberEmail   string    `json:"member_email"`
	MemberPhone   string    `json:"member_phone"`
	TotalAmount   float64   `json:"total_amount"`
	IssueDate     string    `json:"issue_date"`
	DueDate       string    `json:"due_date"`
	PriceItemName string    `json:"price_item_name"`
	FiscalYear    *int      `json:"fiscal_year"`
	Description   string    `json:"description"`
	CreatedAt     time.Time `json:"created_at"`
}

// invoiceListRow is one faktura of the list.
type invoiceListRow struct {
	draftInvoiceRow
	SentAt *time.Time `json:"sent_at"`
	Status string     `json:"status"`
	Paid   bool       `json:"paid"`
	// Imported is set on a faktura migrated from a previous system
	// (import_source). It has no lines or PDF in Brygge.
	Imported       bool       `json:"imported"`
	LastReminderAt *time.Time `json:"last_reminder_at"`
	OnlinePaidAt   *time.Time `json:"online_paid_at"`
	OnlineOptIn    *bool      `json:"online_payment_opt_in"`
	// Credit-note links (BRY-342). CreditsInvoiceNumber is set on a
	// credit note linked to the faktura it credits; CreditState is
	// "settled_pair" (that faktura was owed), "credit_owed" (it was
	// already paid, so the member is owed the credit) or "unlinked".
	// CreditedByNumber is set on a faktura settled by a credit note.
	// A credit note a card refund issued has CreditState "refund" and
	// CreditsInvoiceNumber the faktura it credits (none for an order
	// with no faktura); it is never linked or unlinked by hand.
	// RefundDocument marks it, and the debit faktura a failed refund
	// issued, so neither offers a void.
	CreditsInvoiceNumber *int    `json:"credits_invoice_number"`
	CreditState          *string `json:"credit_state"`
	CreditedByNumber     *int    `json:"credited_by_invoice_number"`
	RefundDocument       bool    `json:"refund_document"`
	// Credit notes made from a faktura (BRY-749). On such a credit note
	// CreditState is "issued": it was issued against its faktura and is
	// never unlinked or voided. CreditAvailable is the credit of a credit
	// note the member is owed and that can still be applied to a new
	// faktura. On a faktura: CreditedAmount is what credit notes credited
	// of it, PartialCreditNumbers the credit notes made from it,
	// AppliedCredit the credit deducted from it (AppliedCreditNumbers the
	// credit notes), AmountDue what is left to pay, and CanCredit whether a
	// credit note can be made from it.
	CreditAvailable float64 `json:"credit_available"`
	// CreditPaidBack is the credit the club marked as paid back (BRY-749).
	CreditPaidBack       float64 `json:"credit_paid_back"`
	CreditedAmount       float64 `json:"credited_amount"`
	PartialCreditNumbers []int64 `json:"partial_credit_numbers"`
	AppliedCredit        float64 `json:"applied_credit"`
	AppliedCreditNumbers []int64 `json:"applied_credit_numbers"`
	AmountDue            float64 `json:"amount_due"`
	CanCredit            bool    `json:"can_credit"`
	// RefundOrderID is the order to open the refund dialog for: set on a
	// faktura paid by card that the caller may refund, with money left.
	RefundOrderID *string `json:"refund_order_id"`
	// What card refunds did to a faktura (BRY-498), from the credit
	// notes they issued: RefundState is none, partial (RefundedAmount of
	// it is back on the card, the faktura stays paid) or full, in which
	// case CreditState is "refunded". RefundCreditNotes are the notes.
	RefundState       string             `json:"refund_state"`
	RefundedAmount    float64            `json:"refunded_amount"`
	RefundCreditNotes []refundCreditNote `json:"refund_credit_notes"`
	// "Ny faktura" after a full refund: CanReissue is set for the
	// treasurer or admin while none was issued; ReissuedInvoice* name
	// the faktura that was, and ReissueOfNumber the credited faktura
	// this one replaces.
	CanReissue            bool    `json:"can_reissue"`
	ReissuedInvoiceID     *string `json:"reissued_invoice_id"`
	ReissuedInvoiceNumber *int    `json:"reissued_invoice_number"`
	ReissueOfNumber       *int    `json:"reissue_of_invoice_number"`
	// The latest dispute against the card payment, in Stripe's words.
	DisputeStatus *string    `json:"dispute_status"`
	DisputeDueBy  *time.Time `json:"dispute_due_by"`
	// Stripe Dashboard links, for the treasurer and admin only.
	DisputeURL string `json:"dispute_url,omitempty"`
	PaymentURL string `json:"payment_url,omitempty"`
}

// setCredit fills the row's credit amounts (BRY-749) from what the list
// query read, in øre.
func (d *invoiceListRow) setCredit(availableOre, creditedOre, appliedOre int64, imported bool) {
	d.CreditAvailable = float64(availableOre) / 100
	d.CreditedAmount = float64(creditedOre) / 100
	d.AppliedCredit = float64(appliedOre) / 100
	d.AmountDue = math.Round((d.TotalAmount-d.AppliedCredit)*100) / 100
	d.CanCredit = d.Status == "open" && d.SentAt != nil && !imported && !d.RefundDocument &&
		d.TotalAmount > 0 && creditedOre < int64(math.Round(d.TotalAmount*100))
}

// setCreditState says what a credit note is for the list: issued by a card
// refund, made from a faktura, linked to a paid or an open faktura, or not
// linked.
func (d *invoiceListRow) setCreditState(issuedAgainst bool, creditTargetPaid *bool, refundTargetNumber *int) {
	state := "unlinked"
	switch {
	case d.RefundDocument:
		state = creditRefund
		d.CreditsInvoiceNumber = refundTargetNumber
	case issuedAgainst:
		state = creditIssued
	case d.CreditsInvoiceNumber != nil && creditTargetPaid != nil && *creditTargetPaid:
		state = creditOwed
	case d.CreditsInvoiceNumber != nil:
		state = creditSettledPair
	}
	d.CreditState = &state
}

// HandleListInvoices returns invoices for the club filtered by a
// lifecycle status passed via ?status=. Supported values:
//
//   - "draft" (default): unsent, NON-imported open invoices
//     (sent_at IS NULL AND status='open' AND import_source IS NULL)
//   - "sent":             sent open invoices  (sent_at IS NOT NULL AND status='open')
//   - "voided":           any voided invoice  (status='voided')
//   - "imported":         invoices migrated from a previous system
//     (import_source IS NOT NULL AND status='open') — these were sent by the
//     old system, so they are historicals, not working drafts. See BRY-239.
//   - "all":              every invoice, of every lifecycle status.
//
// ?user_id= limits the list to one member's invoices, newest issue date
// first: the faktura history on the admin member card (BRY-759).
//
// Used by the tabbed Faktura page (DIL-257). The legacy
// "/invoices/drafts" route maps to status=draft for back-compat.
func (h *InvoiceHandler) HandleListInvoices(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	claims := middleware.GetClaims(ctx)
	if claims == nil {
		Error(w, http.StatusUnauthorized, "authentication required")
		return
	}

	status := r.URL.Query().Get("status")
	var where string
	switch status {
	case "", "draft":
		// Imported historicals were already sent by the previous system, so
		// they must not clutter the working drafts queue (BRY-239).
		where = "i.sent_at IS NULL AND i.status = 'open' AND i.import_source IS NULL"
		status = "draft"
	case "sent":
		where = "i.sent_at IS NOT NULL AND i.status = 'open'"
	case "voided":
		where = "i.status = 'voided'"
	case "imported":
		where = "i.import_source IS NOT NULL AND i.status = 'open'"
	case "all":
		where = "TRUE"
	default:
		Error(w, http.StatusBadRequest, "status must be one of: draft, sent, voided, imported, all")
		return
	}

	args := []any{claims.ClubID}
	orderBy := "i.created_at DESC"
	if userID := r.URL.Query().Get("user_id"); userID != "" {
		if _, err := uuid.Parse(userID); err != nil {
			Error(w, http.StatusBadRequest, "user_id must be a UUID")
			return
		}
		args = append(args, userID)
		where += " AND i.user_id = $2"
		// Imported fakturas carry the import time in created_at, so the
		// member's history sorts on the date the faktura was issued.
		orderBy = "i.issue_date DESC, i.invoice_number DESC"
	}

	// LEFT JOIN users so member-less (org-only) invoices still appear
	// in the list. The recipient name is taken from recipient_org_name
	// when no user is linked, and the email column similarly falls
	// back to recipient_email so the list-row "to" field is always
	// populated.
	rows, err := h.db.Query(ctx,
		`SELECT i.id, i.invoice_number, i.user_id,
		        COALESCE(NULLIF(i.recipient_org_name, ''),
		                 NULLIF(i.member_name, ''),
		                 u.full_name,
		                 u.first_name || ' ' || u.last_name,
		                 ''),
		        COALESCE(NULLIF(i.recipient_email, ''), NULLIF(i.member_email, ''), u.email, ''),
		        COALESCE(u.phone, ''),
		        i.total_amount, i.issue_date, i.due_date,
		        COALESCE(pi.name, ''), fp.year,
		        COALESCE((SELECT description FROM invoice_lines WHERE invoice_id = i.id LIMIT 1), ''),
		        i.created_at, i.sent_at, i.status,
		        (i.payment_id IS NOT NULL) AS paid,
		        (SELECT MAX(created_at) FROM audit_log
		           WHERE club_id = i.club_id
		             AND resource  = 'invoice'
		             AND resource_id = i.id::text
		             AND action = 'invoice.reminded') AS last_reminder_at,
		        i.online_paid_at, i.online_payment_opt_in,
		        (SELECT o.invoice_number FROM invoices o WHERE o.id = i.credits_invoice_id),
		        (SELECT o.payment_id IS NOT NULL OR o.online_paid_at IS NOT NULL
		           FROM invoices o WHERE o.id = i.credits_invoice_id),
		        CASE WHEN `+finance.CreditedSQL("i")+` THEN
		          (SELECT MIN(cn.invoice_number) FROM invoices cn
		            WHERE cn.credits_invoice_id = i.id AND cn.status <> 'voided') END,
		        `+refundDocumentSQL("i")+`,
		        (SELECT o.invoice_number FROM refund_documents rd JOIN invoices o ON o.id = rd.invoice_id
		          WHERE rd.credit_invoice_id = i.id LIMIT 1),
		        (SELECT n.id::text FROM invoices n WHERE n.id = i.reissued_as_invoice_id AND n.status <> 'voided'),
		        (SELECT n.invoice_number FROM invoices n WHERE n.id = i.reissued_as_invoice_id AND n.status <> 'voided'),
		        (SELECT o.invoice_number FROM invoices o WHERE o.reissued_as_invoice_id = i.id),
		        i.credit_reason IS NOT NULL, i.import_source IS NOT NULL,
		        CASE WHEN `+finance.CreditUsableSQL("i")+` THEN `+finance.CreditAvailableOreSQL("i")+` ELSE 0 END,
		        CASE WHEN i.total_amount > 0 THEN `+finance.CreditedOreSQL("i")+` ELSE 0 END,
		        ARRAY(SELECT pcn.invoice_number::bigint FROM invoices pcn
		               WHERE pcn.credits_invoice_id = i.id AND pcn.status <> 'voided' AND pcn.credit_reason IS NOT NULL
		               ORDER BY pcn.invoice_number),
		        CASE WHEN i.total_amount > 0 THEN `+finance.AppliedCreditOreSQL("i")+` ELSE 0 END,
		        ARRAY(SELECT acn.invoice_number::bigint FROM invoice_credit_applications aca
		                JOIN invoices acn ON acn.id = aca.credit_note_id AND acn.status <> 'voided'
		               WHERE aca.invoice_id = i.id ORDER BY acn.invoice_number),
		        COALESCE(i.credit_paid_back_ore, 0)
		   FROM invoices i
		   LEFT JOIN users u ON u.id = i.user_id
		   LEFT JOIN price_items pi ON pi.id = i.price_item_id
		   LEFT JOIN fiscal_periods fp ON fp.id = i.fiscal_period_id
		  WHERE i.club_id = $1 AND `+where+`
		  ORDER BY `+orderBy,
		args...,
	)
	if err != nil {
		h.log.Error().Err(err).Msg("list invoices")
		Error(w, http.StatusInternalServerError, "internal error")
		return
	}
	defer rows.Close()

	out := make([]invoiceListRow, 0)
	for rows.Next() {
		var d invoiceListRow
		var issue, due time.Time
		var creditTargetPaid *bool
		var refundTargetNumber *int
		var issuedAgainst bool
		var availableOre, creditedOre, appliedOre, paidBackOre int64
		if err := rows.Scan(&d.ID, &d.InvoiceNumber, &d.UserID,
			&d.MemberName, &d.MemberEmail, &d.MemberPhone,
			&d.TotalAmount, &issue, &due,
			&d.PriceItemName, &d.FiscalYear, &d.Description, &d.CreatedAt,
			&d.SentAt, &d.Status, &d.Paid, &d.LastReminderAt, &d.OnlinePaidAt, &d.OnlineOptIn,
			&d.CreditsInvoiceNumber, &creditTargetPaid, &d.CreditedByNumber,
			&d.RefundDocument, &refundTargetNumber,
			&d.ReissuedInvoiceID, &d.ReissuedInvoiceNumber, &d.ReissueOfNumber,
			&issuedAgainst, &d.Imported, &availableOre, &creditedOre, &d.PartialCreditNumbers,
			&appliedOre, &d.AppliedCreditNumbers, &paidBackOre); err != nil {
			h.log.Error().Err(err).Msg("scan invoice row")
			Error(w, http.StatusInternalServerError, "internal error")
			return
		}
		d.IssueDate = issue.Format("2006-01-02")
		d.DueDate = due.Format("2006-01-02")
		d.setCredit(availableOre, creditedOre, appliedOre, d.Imported)
		d.CreditPaidBack = float64(paidBackOre) / 100
		if d.TotalAmount < 0 {
			d.setCreditState(issuedAgainst, creditTargetPaid, refundTargetNumber)
		}
		out = append(out, d)
	}
	rows.Close()

	var paidOnline []string
	for _, d := range out {
		if d.OnlinePaidAt != nil {
			paidOnline = append(paidOnline, d.ID)
		}
	}
	refundOrders := h.refundOrdersFor(ctx, claims, paidOnline)
	for i := range out {
		if orderID, ok := refundOrders[out[i].ID]; ok {
			out[i].RefundOrderID = &orderID
		}
	}
	h.addRefundState(ctx, claims, out)

	JSON(w, http.StatusOK, map[string]any{"items": out, "status": status})
}

// refundOrdersFor maps the card-paid fakturas the caller may refund to the
// order that paid them. Empty for a caller who may not refund, without refund
// support, or when the lookup fails (the buttons stay hidden).
func (h *InvoiceHandler) refundOrdersFor(ctx context.Context, claims *auth.Claims, invoiceIDs []string) map[string]string {
	if h.refunds == nil || !mayRefund(claims.Roles) || len(invoiceIDs) == 0 {
		return nil
	}
	rows, err := h.db.Query(ctx,
		`SELECT os.invoice_id::text, os.order_id::text
		   FROM order_sources os JOIN orders o ON o.id = os.order_id
		  WHERE o.club_id = $1 AND o.status = 'paid' AND os.invoice_id = ANY($2::uuid[])`,
		claims.ClubID, invoiceIDs)
	if err != nil {
		h.log.Warn().Err(err).Msg("list invoices: refund orders lookup failed")
		return nil
	}
	type pair struct{ invoice, order string }
	pairs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (pair, error) {
		var p pair
		err := row.Scan(&p.invoice, &p.order)
		return p, err
	})
	if err != nil {
		h.log.Warn().Err(err).Msg("list invoices: refund orders lookup failed")
		return nil
	}
	orderIDs := make([]string, len(pairs))
	for i, p := range pairs {
		orderIDs[i] = p.order
	}
	refundable, err := h.refunds.RefundableOrders(ctx, claims.ClubID, orderIDs)
	if err != nil {
		h.log.Warn().Err(err).Msg("list invoices: refundable lookup failed")
		return nil
	}
	out := map[string]string{}
	for _, p := range pairs {
		if refundable[p.order] {
			out[p.invoice] = p.order
		}
	}
	return out
}

// HandleCountImportedInvoices returns how many open invoices were migrated
// from a previous system (import_source IS NOT NULL). The Faktura page uses it
// to show the "Importert" tab only when a club actually has imported
// historicals, so the tab never appears as cruft on a fresh deployment. See
// BRY-239.
func (h *InvoiceHandler) HandleCountImportedInvoices(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	claims := middleware.GetClaims(ctx)
	if claims == nil {
		Error(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var n int
	if err := h.db.QueryRow(ctx,
		`SELECT count(*) FROM invoices
		  WHERE club_id = $1 AND import_source IS NOT NULL AND status = 'open'`,
		claims.ClubID,
	).Scan(&n); err != nil {
		h.log.Error().Err(err).Msg("count imported invoices")
		Error(w, http.StatusInternalServerError, "internal error")
		return
	}
	JSON(w, http.StatusOK, map[string]any{"count": n})
}

// HandleListDraftInvoices is preserved as a thin wrapper around
// HandleListInvoices defaulting to status=draft, so the legacy
// /invoices/drafts route keeps working until callers migrate.
func (h *InvoiceHandler) HandleListDraftInvoices(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	q.Set("status", "draft")
	r.URL.RawQuery = q.Encode()
	h.HandleListInvoices(w, r)
}

// HandleSendInvoice emails the stored PDF to the member and stamps
// sent_at. Idempotent: 409 if already sent.
func (h *InvoiceHandler) HandleSendInvoice(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	claims := middleware.GetClaims(ctx)
	if claims == nil {
		Error(w, http.StatusUnauthorized, "authentication required")
		return
	}
	invoiceID := chi.URLParam(r, "invoiceID")
	if invoiceID == "" {
		Error(w, http.StatusBadRequest, "invoice ID is required")
		return
	}

	var (
		invoiceNumber  int
		userID         *string
		memberName     string
		memberLast     string
		memberFirst    string
		memberEmail    string
		recipientEmail string
		fiscalYear     *int
		total          float64
		dueDate        time.Time
		kid            string
		pdfData        []byte
		s3Key          string
		alreadySent    *time.Time
		imported       bool
		refail         bool
	)
	if err := h.db.QueryRow(ctx,
		`SELECT i.invoice_number, i.user_id,
		        COALESCE(NULLIF(i.recipient_org_name, ''),
		                 NULLIF(i.member_name, ''),
		                 u.full_name,
		                 u.first_name || ' ' || u.last_name,
		                 ''),
		        COALESCE(u.last_name, ''), COALESCE(u.first_name, ''),
		        COALESCE(u.email, ''), COALESCE(i.recipient_email, ''),
		        fp.year, i.total_amount, i.due_date, i.kid_number,
		        i.pdf_data, COALESCE(i.s3_key, ''), i.sent_at, i.import_source IS NOT NULL,
		        `+refundRefailInvoiceSQL("i")+`
		   FROM invoices i
		   LEFT JOIN users u ON u.id = i.user_id
		   LEFT JOIN fiscal_periods fp ON fp.id = i.fiscal_period_id
		  WHERE i.id = $1 AND i.club_id = $2`,
		invoiceID, claims.ClubID,
	).Scan(&invoiceNumber, &userID, &memberName, &memberLast, &memberFirst, &memberEmail, &recipientEmail,
		&fiscalYear, &total, &dueDate, &kid, &pdfData, &s3Key, &alreadySent, &imported, &refail); err != nil {
		if err == pgx.ErrNoRows {
			Error(w, http.StatusNotFound, "invoice not found")
			return
		}
		h.log.Error().Err(err).Msg("load invoice for send")
		Error(w, http.StatusInternalServerError, "internal error")
		return
	}
	// The previous system sent it; its sent_at is NULL only because the
	// import doesn't know when.
	if imported {
		refuseImportedInvoice(w)
		return
	}
	if alreadySent != nil {
		Error(w, http.StatusConflict, "invoice already sent")
		return
	}
	if h.email == nil {
		Error(w, http.StatusServiceUnavailable, "email delivery not configured")
		return
	}
	// Prefer the per-invoice recipient email override (e.g. an org's
	// shared faktura@ inbox) when it was set at creation time; fall
	// back to the linked member's address otherwise.
	deliverTo := recipientEmail
	if deliverTo == "" {
		deliverTo = memberEmail
	}
	if deliverTo == "" {
		Error(w, http.StatusBadRequest, "no recipient email on this invoice (set recipient_email or link to a user with an email)")
		return
	}
	pdfBytes, _ := h.invoicePDF(ctx, claims.ClubID, invoiceID, s3Key, pdfData)
	if pdfBytes == nil {
		Error(w, http.StatusInternalServerError, "invoice has no stored PDF")
		return
	}

	var clubName, bankAccount string
	_ = h.db.QueryRow(ctx,
		`SELECT name, COALESCE(bank_account, '') FROM clubs WHERE id = $1`,
		claims.ClubID,
	).Scan(&clubName, &bankAccount)

	subject, htmlBody := h.invoiceMessage(ctx, email.DetectLocale(r), claims.ClubID, invoiceID, memberName, clubName,
		invoiceNumber, dueDate, total, kid, bankAccount, refail)
	filename := invoiceAttachmentName(buildInvoiceFilename(invoiceNumber, memberLast, memberFirst, fiscalYear), total)

	// Stamp sent_at BEFORE handing the message to the mail server, then
	// roll back to NULL if the SMTP submission fails. The reverse order
	// (send then stamp) opens a narrow race where the email succeeds but
	// the post-send UPDATE fails (DB blip, ctx cancellation), leaving an
	// invoice on disk as "draft" that the recipient already received.
	// Re-clicking send would then double-deliver. Stamping first flips
	// that failure mode to the safer one: a DB-stamped invoice whose
	// email never actually went out, which the operator can spot via
	// "no Authentication-Results" on the receiver side and recover by
	// nulling sent_at manually.
	if _, err := h.db.Exec(ctx,
		`UPDATE invoices SET sent_at = now() WHERE id = $1`, invoiceID,
	); err != nil {
		h.log.Error().Err(err).Msg("stamp sent_at pre-send")
		Error(w, http.StatusInternalServerError, "failed to mark invoice as sending")
		return
	}
	var memberID string
	if userID != nil {
		memberID = *userID
	}
	mailCtx := h.invoiceMailContext(ctx, email.KindInvoice, claims.ClubID, invoiceID, memberID, total)
	sendErr := h.email.SendWithAttachment(mailCtx, deliverTo, subject, htmlBody, filename, pdfBytes)
	// An ambiguous send may have reached the member, so the faktura is
	// treated as issued: it keeps sent_at and is audited and booked like a
	// delivered one, because rolling back would invite a second send and an
	// issued faktura missing from the ledger is a receivable nobody books.
	// The delivery log shows the send as unknown.
	ambiguous := errors.Is(sendErr, email.ErrDeliveryAmbiguous)
	if sendErr != nil && !ambiguous {
		h.log.Error().Err(sendErr).Str("email", deliverTo).Msg("send invoice email — rolling back sent_at")
		// Best-effort rollback. If this also fails we log loudly so the
		// operator can spot the stuck row; the alternative (leaving it
		// stamped) is acceptable because the recipient definitely did
		// not get the message.
		if _, rbErr := h.db.Exec(context.Background(),
			`UPDATE invoices SET sent_at = NULL WHERE id = $1`, invoiceID,
		); rbErr != nil {
			h.log.Error().Err(rbErr).Str("invoice_id", invoiceID).Msg("CRITICAL: failed to roll back sent_at after email error — manual reset required")
		}
		Error(w, http.StatusBadGateway, "failed to send email")
		return
	}

	h.issueSentInvoice(w, r, claims, invoiceID, deliverTo, invoiceNumber, sendErr)
}

// issueSentInvoice finishes HandleSendInvoice once the faktura counts as
// issued: the mail went out, or its outcome is unknown (sendErr wraps
// email.ErrDeliveryAmbiguous). Both are audited and booked; only the
// response differs.
func (h *InvoiceHandler) issueSentInvoice(w http.ResponseWriter, r *http.Request, claims *auth.Claims,
	invoiceID, deliverTo string, invoiceNumber int, sendErr error) {
	ctx := r.Context()
	if sendErr != nil {
		h.log.Error().Err(sendErr).Str("invoice_id", invoiceID).Msg("send invoice email: outcome unknown, faktura kept as sent")
	}
	if h.audit != nil {
		details := map[string]any{"email": deliverTo, "invoice_number": invoiceNumber}
		if sendErr != nil {
			details["delivery_unknown"] = true
		}
		h.audit.LogAction(ctx, claims.ClubID, claims.UserID, r.RemoteAddr,
			audit.ActionInvoiceEmailed, "invoice", invoiceID, details)
	}
	gl := h.bookSentInvoice(ctx, claims.ClubID, invoiceID, claims.UserID)
	if sendErr != nil {
		Error(w, http.StatusBadGateway, "email delivery outcome unknown")
		return
	}
	resp := map[string]any{"id": invoiceID, "sent": true}
	if gl != nil {
		resp["gl_booking"] = gl
	}
	JSON(w, http.StatusOK, resp)
}

// HandleResendInvoice resends the stored PDF to the recipient AFTER
// a previous successful send. Unlike HandleSendInvoice this is not
// gated on sent_at being NULL — the whole point is to recover from
// delivery failures (recipient claims they never got it, spam-
// filter ate it, etc.). The original sent_at is preserved so the
// audit trail of the FIRST send isn't overwritten; the resend is
// recorded only via the audit log with resend=true.
func (h *InvoiceHandler) HandleResendInvoice(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	claims := middleware.GetClaims(ctx)
	if claims == nil {
		Error(w, http.StatusUnauthorized, "authentication required")
		return
	}
	invoiceID := chi.URLParam(r, "invoiceID")
	if invoiceID == "" {
		Error(w, http.StatusBadRequest, "invoice ID is required")
		return
	}

	var (
		invoiceNumber  int
		memberName     string
		memberLast     string
		memberFirst    string
		memberEmail    string
		recipientEmail string
		fiscalYear     *int
		total          float64
		dueDate        time.Time
		kid            string
		pdfData        []byte
		s3KeyResend    string
		sentAt         *time.Time
		refail         bool
	)
	if err := h.db.QueryRow(ctx,
		`SELECT i.invoice_number,
		        COALESCE(NULLIF(i.recipient_org_name, ''),
		                 NULLIF(i.member_name, ''),
		                 u.full_name,
		                 u.first_name || ' ' || u.last_name,
		                 ''),
		        COALESCE(u.last_name, ''), COALESCE(u.first_name, ''),
		        COALESCE(u.email, ''), COALESCE(i.recipient_email, ''),
		        fp.year, i.total_amount, i.due_date, i.kid_number,
		        i.pdf_data, COALESCE(i.s3_key, ''), i.sent_at,
		        `+refundRefailInvoiceSQL("i")+`
		   FROM invoices i
		   LEFT JOIN users u ON u.id = i.user_id
		   LEFT JOIN fiscal_periods fp ON fp.id = i.fiscal_period_id
		  WHERE i.id = $1 AND i.club_id = $2`,
		invoiceID, claims.ClubID,
	).Scan(&invoiceNumber, &memberName, &memberLast, &memberFirst, &memberEmail, &recipientEmail,
		&fiscalYear, &total, &dueDate, &kid, &pdfData, &s3KeyResend, &sentAt, &refail); err != nil {
		if err == pgx.ErrNoRows {
			Error(w, http.StatusNotFound, "invoice not found")
			return
		}
		h.log.Error().Err(err).Msg("load invoice for resend")
		Error(w, http.StatusInternalServerError, "internal error")
		return
	}
	if sentAt == nil {
		// Resend only makes sense after a successful first send;
		// otherwise the operator wants the regular Send action so
		// sent_at gets stamped.
		Error(w, http.StatusBadRequest, "invoice has not been sent yet — use Send, not Resend")
		return
	}
	if h.email == nil {
		Error(w, http.StatusServiceUnavailable, "email delivery not configured")
		return
	}
	deliverTo := recipientEmail
	if deliverTo == "" {
		deliverTo = memberEmail
	}
	if deliverTo == "" {
		Error(w, http.StatusBadRequest, "no recipient email on this invoice")
		return
	}
	pdfBytesResend, _ := h.invoicePDF(ctx, claims.ClubID, invoiceID, s3KeyResend, pdfData)
	if pdfBytesResend == nil {
		Error(w, http.StatusInternalServerError, "invoice has no stored PDF")
		return
	}

	var clubName, bankAccount string
	_ = h.db.QueryRow(ctx,
		`SELECT name, COALESCE(bank_account, '') FROM clubs WHERE id = $1`,
		claims.ClubID,
	).Scan(&clubName, &bankAccount)

	subject, htmlBody := h.invoiceMessage(ctx, email.DetectLocale(r), claims.ClubID, invoiceID, memberName, clubName,
		invoiceNumber, dueDate, total, kid, bankAccount, refail)
	filename := invoiceAttachmentName(buildInvoiceFilename(invoiceNumber, memberLast, memberFirst, fiscalYear), total)

	mailCtx := h.invoiceMailContext(ctx, email.KindInvoice, claims.ClubID, invoiceID, "", total)
	if err := h.email.SendWithAttachment(mailCtx, deliverTo, subject, htmlBody, filename, pdfBytesResend); err != nil {
		h.log.Error().Err(err).Str("email", deliverTo).Msg("resend invoice email failed")
		// Say so when the relay may have the message, so nobody resends
		// again on the strength of a "failed".
		if errors.Is(err, email.ErrDeliveryAmbiguous) {
			Error(w, http.StatusBadGateway, "email delivery outcome unknown")
			return
		}
		Error(w, http.StatusBadGateway, "failed to send email")
		return
	}

	if h.audit != nil {
		h.audit.LogAction(ctx, claims.ClubID, claims.UserID, r.RemoteAddr,
			audit.ActionInvoiceEmailed, "invoice", invoiceID,
			map[string]any{
				"email":            deliverTo,
				"invoice_number":   invoiceNumber,
				"resend":           true,
				"original_sent_at": sentAt.Format(time.RFC3339),
			})
	}

	JSON(w, http.StatusOK, map[string]any{"id": invoiceID, "resent": true})
}

// importedInvoiceReadOnly is the one refusal for every attempt to change an
// imported faktura: it is the previous system's record (BRY-396).
const importedInvoiceReadOnly = "imported fakturas are the previous system's record and can't be changed in Brygge"

func refuseImportedInvoice(w http.ResponseWriter) {
	JSON(w, http.StatusConflict, map[string]string{"error": importedInvoiceReadOnly, "code": "imported"})
}

// HandleDeleteInvoice permanently removes an invoice. Allowed for
// drafts (sent_at IS NULL) and for voided invoices — sent+open
// invoices must be voided first so an audit trail of the original
// send remains until the admin explicitly retires it.
func (h *InvoiceHandler) HandleDeleteInvoice(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	claims := middleware.GetClaims(ctx)
	if claims == nil {
		Error(w, http.StatusUnauthorized, "authentication required")
		return
	}
	invoiceID := chi.URLParam(r, "invoiceID")
	if invoiceID == "" {
		Error(w, http.StatusBadRequest, "invoice ID is required")
		return
	}

	// An imported faktura has sent_at NULL like a draft, so it needs its own
	// refusal before the draft rule would let it go.
	var imported bool
	err := h.db.QueryRow(ctx,
		`SELECT import_source IS NOT NULL FROM invoices WHERE id = $1 AND club_id = $2`,
		invoiceID, claims.ClubID,
	).Scan(&imported)
	if err == pgx.ErrNoRows {
		Error(w, http.StatusNotFound, "invoice not found")
		return
	}
	if err != nil {
		h.log.Error().Err(err).Msg("delete invoice: load")
		Error(w, http.StatusInternalServerError, "internal error")
		return
	}
	if imported {
		refuseImportedInvoice(w)
		return
	}
	// A card refund's record points at the faktura (and at the documents it
	// issued); they are accounting history and stay.
	var refunded bool
	if err := h.db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM refund_documents
		                 WHERE club_id = $2 AND (invoice_id = $1 OR credit_invoice_id = $1))`,
		invoiceID, claims.ClubID,
	).Scan(&refunded); err != nil {
		h.log.Error().Err(err).Msg("delete invoice: refund documents")
		Error(w, http.StatusInternalServerError, "internal error")
		return
	}
	if refunded {
		refuseRefundDocument(w)
		return
	}

	deleted, err := h.deleteInvoiceTx(ctx, claims.ClubID, invoiceID)
	if err != nil {
		h.log.Error().Err(err).Msg("delete invoice")
		Error(w, http.StatusInternalServerError, "internal error")
		return
	}
	if !deleted {
		Error(w, http.StatusConflict, "invoice cannot be deleted — void it first")
		return
	}
	if h.audit != nil {
		h.audit.LogAction(ctx, claims.ClubID, claims.UserID, r.RemoteAddr,
			audit.ActionInvoiceCreated, "invoice", invoiceID,
			map[string]any{"deleted": true})
	}
	w.WriteHeader(http.StatusNoContent)
}

// deleteInvoiceTx deletes a draft (or voided) faktura and, in the same
// transaction, the checkout order made for its Betal nå link when nothing
// else uses it: the faktura's order_sources link goes with the faktura, and
// an order still pending, with no payment attempt, no add-on lines and no
// other source would otherwise be left with nothing to pay (ACC-20). An order
// a payer has started to pay stays, as accounting history. It reports false
// when the faktura may not be deleted.
func (h *InvoiceHandler) deleteInvoiceTx(ctx context.Context, clubID, invoiceID string) (bool, error) {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx,
		`SELECT o.id FROM orders o
		   JOIN order_sources os ON os.order_id = o.id
		  WHERE os.invoice_id = $1 AND o.club_id = $2 AND o.status = 'pending'
		    AND NOT EXISTS (SELECT 1 FROM payment_attempts pa WHERE pa.order_id = o.id)
		    AND NOT EXISTS (SELECT 1 FROM order_lines ol WHERE ol.order_id = o.id)
		    AND NOT EXISTS (SELECT 1 FROM order_sources os2 WHERE os2.order_id = o.id AND os2.invoice_id <> $1)`,
		invoiceID, clubID)
	if err != nil {
		return false, err
	}
	orderIDs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx,
		`DELETE FROM invoices
		  WHERE id = $1 AND club_id = $2 AND import_source IS NULL
		    AND (sent_at IS NULL OR status = 'voided')`,
		invoiceID, clubID,
	)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	if len(orderIDs) > 0 {
		if _, err := tx.Exec(ctx,
			`DELETE FROM orders WHERE id = ANY($1::uuid[]) AND club_id = $2`, orderIDs, clubID); err != nil {
			return false, fmt.Errorf("delete the faktura's checkout order: %w", err)
		}
	}
	return true, tx.Commit(ctx)
}

// HandleVoidInvoice flips an invoice's status to 'voided'. Voided
// invoices fall out of the bulk-faktura dedup index so the admin can
// re-issue under the same (member, category, period) without manual
// SQL. Idempotent — voiding an already-voided invoice returns 204. A
// settled invoice (finance.SettledForMemberSQL) is refused with 409.
func (h *InvoiceHandler) HandleVoidInvoice(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	claims := middleware.GetClaims(ctx)
	if claims == nil {
		Error(w, http.StatusUnauthorized, "authentication required")
		return
	}
	invoiceID := chi.URLParam(r, "invoiceID")
	if invoiceID == "" {
		Error(w, http.StatusBadRequest, "invoice ID is required")
		return
	}
	// Money has already arrived on a settled invoice (paid, or captured
	// online and awaiting settlement). Voiding it would hide a payment with
	// nothing owed against it; that needs a refund or credit note instead.
	var status string
	var settled, creditLinked, imported, refundDocument, issuedAgainst bool
	var creditedBy *int
	err := h.db.QueryRow(ctx,
		`SELECT status, `+finance.SettledForMemberSQL("")+`, credits_invoice_id IS NOT NULL,
		        (SELECT cn.invoice_number FROM invoices cn
		          WHERE cn.credits_invoice_id = invoices.id AND cn.status <> 'voided'
		          ORDER BY cn.invoice_number LIMIT 1),
		        import_source IS NOT NULL, `+refundDocumentSQL("invoices")+`, credit_reason IS NOT NULL
		   FROM invoices WHERE id = $1 AND club_id = $2`,
		invoiceID, claims.ClubID,
	).Scan(&status, &settled, &creditLinked, &creditedBy, &imported, &refundDocument, &issuedAgainst)
	if err == pgx.ErrNoRows {
		Error(w, http.StatusNotFound, "invoice not found")
		return
	}
	if err != nil {
		h.log.Error().Err(err).Msg("void invoice: load")
		Error(w, http.StatusInternalServerError, "internal error")
		return
	}
	// Before the idempotent voided check: an imported row can carry any
	// status from the previous system, and none of them is Brygge's to change.
	if imported {
		refuseImportedInvoice(w)
		return
	}
	if status == "voided" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if issuedAgainst {
		// A credit note made from a faktura is an issued sales document;
		// it is corrected by a new document, never voided (ACC-9).
		creditConflict(w, "credit_note_issued",
			"a credit note issued against a faktura is never voided; issue a new faktura for the amount instead")
		return
	}
	if refuseVoidOfSettled(w, refundDocument, creditedBy, settled, creditLinked) {
		return
	}
	// A faktura booked into a closed year can't be reversed there; voiding
	// it would leave the receivable standing in the closed accounts.
	if h.ledger != nil {
		var inClosedPeriod, inReferencePeriod bool
		if err := h.db.QueryRow(ctx,
			`SELECT COALESCE(bool_or(fp.status <> 'open'), false),
			        COALESCE(bool_or(fp.reference_only), false)
			   FROM journal_entries je
			   JOIN fiscal_periods fp ON fp.id = je.fiscal_period_id
			  WHERE je.club_id = $1 AND je.source IN ('invoice_sync', 'invoice_resplit')
			    AND je.source_id = $2 AND je.status = 'posted'`,
			claims.ClubID, invoiceID,
		).Scan(&inClosedPeriod, &inReferencePeriod); err != nil {
			h.log.Error().Err(err).Msg("void invoice: check booked period")
			Error(w, http.StatusInternalServerError, "internal error")
			return
		}
		if inClosedPeriod {
			JSON(w, http.StatusConflict, map[string]string{
				"error": "invoice is booked in a closed fiscal period; issue a credit note instead",
				"code":  "period_closed",
			})
			return
		}
		// A reference year takes cost bookings only, so the faktura's
		// receivable can't be reversed there either.
		if inReferencePeriod {
			writeReferencePeriod(w)
			return
		}
	}

	// The checks above ran on an earlier snapshot. The UPDATE repeats them,
	// so a payment, credit link or concurrent void that landed in between
	// leaves the row untouched; only a row this call actually voided is
	// audited and reversed.
	var invoiceNumber *int
	err = h.db.QueryRow(ctx,
		`UPDATE invoices SET status = 'voided'
		  WHERE id = $1 AND club_id = $2 AND status <> 'voided' AND import_source IS NULL
		    AND credits_invoice_id IS NULL
		    AND NOT `+finance.SettledForMemberSQL("")+`
		    AND NOT `+refundDocumentSQL("invoices")+`
		    AND NOT EXISTS (SELECT 1 FROM invoices vcn
		                     WHERE vcn.credits_invoice_id = invoices.id AND vcn.status <> 'voided')
		 RETURNING invoice_number`,
		invoiceID, claims.ClubID,
	).Scan(&invoiceNumber)
	if err != nil && err != pgx.ErrNoRows {
		h.log.Error().Err(err).Msg("void invoice")
		Error(w, http.StatusInternalServerError, "internal error")
		return
	}
	if err == pgx.ErrNoRows {
		JSON(w, http.StatusConflict, map[string]string{
			"error": "the faktura changed while voiding it (paid, credited or already voided); reload and try again",
			"code":  "changed",
		})
		return
	}
	// Reverse the booking in the same flow. The void has already happened,
	// so a reversal failure is reported, not returned as an error; the
	// Bilag repair sync reverses any voided faktura still booked.
	var reversals []string
	var reverseErr error
	if h.ledger != nil {
		reversals, reverseErr = h.ledger.ReverseInvoice(ctx, claims.ClubID, invoiceID, claims.UserID)
	}
	if h.audit != nil {
		details := map[string]any{"invoice_number": invoiceNumber, "reversal_entry_ids": reversals}
		if reverseErr != nil {
			details["gl_reversal_error"] = reverseErr.Error()
		}
		h.audit.LogAction(ctx, claims.ClubID, claims.UserID, r.RemoteAddr,
			audit.ActionInvoiceVoided, "invoice", invoiceID, details)
	}
	if reverseErr != nil {
		h.log.Error().Err(reverseErr).Str("invoice_id", invoiceID).Msg("faktura voided but GL reversal failed")
		JSON(w, http.StatusOK, map[string]any{
			"voided":     true,
			"gl_booking": glBooking{Status: "failed", Error: reverseErr.Error()},
		})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// refuseVoidOfSettled answers a void of an invoice that money or a credit
// settles, and reports whether it did.
func refuseVoidOfSettled(w http.ResponseWriter, refundDocument bool, creditedBy *int, settled, creditLinked bool) bool {
	switch {
	case refundDocument:
		// An issued refund document is corrected by a new document, never
		// voided (ACC-9).
		refuseRefundDocument(w)
	case creditedBy != nil:
		// A credited faktura is settled by its credit note, not by money, so
		// it gets its own answer: undo the credit link first if the void is
		// meant.
		JSON(w, http.StatusConflict, map[string]any{
			"error":              fmt.Sprintf("the faktura is credited by #%d; unlink the credit note first", *creditedBy),
			"code":               "credited",
			"credit_note_number": *creditedBy,
		})
	case settled:
		Error(w, http.StatusConflict, "invoice is already paid; refund or credit it instead of voiding")
	case creditLinked:
		// Voiding a linked credit note would silently reopen the faktura it
		// settles; the link has to be undone first, deliberately.
		JSON(w, http.StatusConflict, map[string]string{
			"error": "the credit note settles a faktura; remove the credit link before voiding it",
			"code":  "credit_linked",
		})
	default:
		return false
	}
	return true
}

type setOnlinePaymentRequest struct {
	// OptIn is the per-invoice online-payment override (BRY-283): null = Auto (follow
	// the club amount cap), true = On (always offer), false = Off (never offer).
	OptIn *bool `json:"opt_in"`
}

// HandleSetInvoiceOnlinePayment sets an invoice's online-payment override. It's a
// reversible preference (not a destructive/money-moving action), so it is
// role-gated but not fresh-TOTP gated. The effective link on every surface
// (emails, copy-link, payables page, and the member's click) then follows
// invoiceOnlinePaymentAllowed / orderHasOnlineBlockedSource.
func (h *InvoiceHandler) HandleSetInvoiceOnlinePayment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	claims := middleware.GetClaims(ctx)
	if claims == nil {
		Error(w, http.StatusUnauthorized, "authentication required")
		return
	}
	invoiceID := chi.URLParam(r, "invoiceID")
	if invoiceID == "" {
		Error(w, http.StatusBadRequest, "invoice ID is required")
		return
	}
	var req setOnlinePaymentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		Error(w, http.StatusBadRequest, "invalid request body")
		return
	}
	tag, err := h.db.Exec(ctx,
		`UPDATE invoices SET online_payment_opt_in = $1, vipps_payment_link_opt_in = $1
		  WHERE id = $2 AND club_id = $3`,
		req.OptIn, invoiceID, claims.ClubID,
	)
	if err != nil {
		h.log.Error().Err(err).Msg("set invoice online payment")
		Error(w, http.StatusInternalServerError, "internal error")
		return
	}
	if tag.RowsAffected() == 0 {
		Error(w, http.StatusNotFound, "invoice not found")
		return
	}
	if h.audit != nil {
		h.audit.LogAction(ctx, claims.ClubID, claims.UserID, r.RemoteAddr,
			audit.ActionInvoiceOnlinePaymentSet, "invoice", invoiceID,
			map[string]any{"opt_in": req.OptIn})
	}
	w.WriteHeader(http.StatusNoContent)
}
