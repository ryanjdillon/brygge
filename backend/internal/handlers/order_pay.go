package handlers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/brygge-klubb/brygge/internal/config"
	"github.com/brygge-klubb/brygge/internal/email"
	"github.com/brygge-klubb/brygge/internal/finance"
	"github.com/brygge-klubb/brygge/internal/middleware"
	"github.com/brygge-klubb/brygge/internal/payments"
	"github.com/brygge-klubb/brygge/internal/stripe"
	"github.com/brygge-klubb/brygge/internal/vipps"
)

// errNothingToPay signals a checkout order whose invoice sources are all already
// settled and which carries no ad-hoc lines — the payer is sent back to the site
// instead of a zero-amount payment.
var errNothingToPay = errors.New("order has nothing left to pay")

// errOnlinePaymentBlocked signals a checkout order whose unpaid invoice source is
// not allowed to be paid online (BRY-283): either over the club's amount cap
// with no override, or explicitly forced off. The payer is steered to bank
// transfer (KID) instead of being charged online, so the club avoids the fee.
var errOnlinePaymentBlocked = errors.New("order has a source not payable online")

// errUnsupportedCurrency signals an order in a currency other than
// paymentCurrency. Brygge's books and both providers' reconciliation are NOK
// only, so such an order is refused rather than charged in the wrong currency
// (BRY-452).
var errUnsupportedCurrency = errors.New("order currency is not payable online")

// Error codes the admin UI matches on for the pay-link affordances.
const (
	errCodeOnlineUnavailable = "online_payment_unavailable"
	errCodeOnlineOverLimit   = "online_payment_over_limit"
	// errCodeAmountBelowMinimum is an amount under the provider's smallest
	// charge (payments.ErrAmountBelowMinimum): the chosen provider's on a pay
	// request, every configured provider's on the admin pay-link route.
	errCodeAmountBelowMinimum = "amount_below_minimum"
	// errCodeUnsupportedCurrency is an order or QR target priced in a
	// currency other than paymentCurrency.
	errCodeUnsupportedCurrency = "unsupported_currency"
)

// Payer-facing texts on the public pay routes. The Norwegian ones reach the
// payer as they are (a plain-text page, or the QR page's error), so they are
// in the club's language.
const (
	msgOnlineUnavailable     = "online payment is not available"
	msgPaymentStartFailed    = "could not start online payment"
	msgOnlineUnavailableNO   = "Nettbetaling er ikke tilgjengelig akkurat nå."
	msgPaymentStartFailedNO  = "Kunne ikke starte betalingen. Prøv igjen."
	msgUnsupportedCurrencyNO = "Nettbetaling er bare tilgjengelig i norske kroner."
)

// ensureFakturaOrderToken returns the durable token of the faktura's checkout
// order, which the PDF's QR code and the email link to. The order (an
// `orders` row with an order_sources link to the invoice) is created the
// first time the faktura should carry a pay link (create=true): when its PDF
// is rendered, or at the latest when it is sent. It is reused after that, so
// the PDF, resends and reminders keep the same link. Returns "" when no
// payment provider is configured, the invoice is over the club's
// online-payment amount cap (BRY-283), no configured provider charges an
// amount that small, it is an imported faktura whose receivable isn't in the
// GL yet (BRY-386), or nothing should be offered.
//
// The payment itself is NOT minted here: a provider's hosted page lives only
// minutes, so it is useless in a pay-later email. It is minted when the payer
// clicks pay on the /betal/{token} page. This only ensures the durable order +
// link exist.
func (h *InvoiceHandler) ensureFakturaOrderToken(ctx context.Context, clubID, invoiceID string, create bool) string {
	if !h.providers.Configured() {
		return ""
	}

	// Respect the club's online-payment amount cap: large invoices are bank-transfer
	// only, and so are those too small for every configured provider. Checked
	// before the reuse SELECT below so an invoice that already has a durable
	// order stops offering online payment once the club sets a cap under it.
	if allowed, chargeable := h.invoiceOnlineGate(ctx, clubID, invoiceID); !allowed || !chargeable {
		return ""
	}
	// Likewise before the reuse: an online charge would credit 1500 for a
	// receivable Brygge never booked. The member still owes it and pays by
	// bank transfer, which waits in Tildel until the opening balance exists.
	if !h.invoiceReceivableInGL(ctx, clubID, invoiceID) {
		return ""
	}

	// Reuse the invoice's existing checkout order so resends keep the same link.
	var token string
	err := h.db.QueryRow(ctx,
		`SELECT o.token
		   FROM orders o
		   JOIN order_sources os ON os.order_id = o.id
		  WHERE os.invoice_id = $1 AND o.club_id = $2`,
		invoiceID, clubID,
	).Scan(&token)
	if err == nil {
		return token
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		h.log.Error().Err(err).Str("invoice_id", invoiceID).Msg("order pay: load token failed")
		return ""
	}
	if !create {
		return ""
	}

	var (
		total  float64
		userID string
	)
	if err := h.db.QueryRow(ctx,
		`SELECT `+finance.AmountDueSQL("")+`, user_id FROM invoices WHERE id = $1 AND club_id = $2`,
		invoiceID, clubID,
	).Scan(&total, &userID); err != nil {
		h.log.Error().Err(err).Str("invoice_id", invoiceID).Msg("order pay: load invoice failed")
		return ""
	}

	token = genCheckoutToken()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		h.log.Error().Err(err).Str("invoice_id", invoiceID).Msg("order pay: begin tx failed")
		return ""
	}
	defer tx.Rollback(ctx)

	if err := insertFakturaOrderTx(ctx, tx, clubID, userID, invoiceID, total, token); err != nil {
		h.log.Error().Err(err).Str("invoice_id", invoiceID).Msg("order pay: insert order failed")
		return ""
	}
	if err := tx.Commit(ctx); err != nil {
		h.log.Error().Err(err).Str("invoice_id", invoiceID).Msg("order pay: commit failed")
		return ""
	}
	return token
}

// currentFakturaToken returns, for an order a recollect detached from its
// faktura (refund_documents.detached_order_id, kind recollect), the token of
// the order that pays that faktura now, creating it as the faktura's email
// would (ensureFakturaOrderToken). "" when the order was not detached, the
// faktura is linked to it again, is no longer owed, or gets no pay link. So
// every PDF QR code and email link to a faktura keeps leading to a page that
// can take its payment (ACC-20). clubID "" means the order's own club.
func (h *InvoiceHandler) currentFakturaToken(ctx context.Context, clubID, orderID string) string {
	var invoiceID, invoiceClub string
	err := h.db.QueryRow(ctx,
		`SELECT rd.invoice_id::text, i.club_id::text
		   FROM refund_documents rd
		   JOIN invoices i ON i.id = rd.invoice_id
		  WHERE rd.detached_order_id = $1 AND rd.kind = 'recollect'
		    AND ($2 = '' OR i.club_id::text = $2)
		    AND NOT EXISTS (SELECT 1 FROM order_sources os WHERE os.order_id = $1 AND os.invoice_id = rd.invoice_id)
		    AND `+finance.OwedByMemberSQL("i")+`
		  ORDER BY rd.created_at DESC
		  LIMIT 1`,
		orderID, clubID,
	).Scan(&invoiceID, &invoiceClub)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			h.log.Error().Err(err).Str("order_id", orderID).Msg("current faktura order: lookup failed")
		}
		return ""
	}
	return h.ensureFakturaOrderToken(ctx, invoiceClub, invoiceID, true)
}

// insertFakturaOrderTx stores the faktura's checkout order with token: an
// orders row and the order_sources link to the invoice. An empty token
// (no pay link) stores nothing.
func insertFakturaOrderTx(ctx context.Context, tx pgx.Tx, clubID, userID, invoiceID string, total float64, token string) error {
	if token == "" {
		return nil
	}
	var orderID string
	if err := tx.QueryRow(ctx,
		`INSERT INTO orders (club_id, user_id, total_amount, token) VALUES ($1, $2, $3, $4) RETURNING id`,
		clubID, userID, total, token,
	).Scan(&orderID); err != nil {
		return fmt.Errorf("insert order: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO order_sources (order_id, invoice_id) VALUES ($1, $2)`,
		orderID, invoiceID,
	); err != nil {
		return fmt.Errorf("insert order source: %w", err)
	}
	return nil
}

// onlinePaymentAllowedExpr is the tri-state rule deciding whether an invoice may
// offer online payment with any provider (BRY-283), given aliases i (invoices)
// and c (clubs):
//
//	Nothing owed (total ≤ 0: a credit note, or a fully exempt faktura;
//	or applied credit covers it, BRY-749) → never
//	On   (opt_in TRUE)  → always
//	Off  (opt_in FALSE) → never
//	Auto (opt_in NULL)  → iff the club has no cap or the amount due is within it
var onlinePaymentAllowedExpr = `CASE
	WHEN i.total_amount <= 0              THEN false
	WHEN ` + finance.AmountDueOreSQL("i") + ` <= 0 THEN false
	WHEN i.online_payment_opt_in IS TRUE  THEN true
	WHEN i.online_payment_opt_in IS FALSE THEN false
	WHEN c.online_max_amount IS NULL      THEN true
	ELSE ` + finance.AmountDueSQL("i") + ` <= c.online_max_amount
END`

// invoiceOnlinePaymentAllowed reports whether online payment should be offered
// for this invoice under the tri-state rule above. On error it fails open (returns true)
// rather than silently suppressing a legitimate link.
func (h *InvoiceHandler) invoiceOnlinePaymentAllowed(ctx context.Context, clubID, invoiceID string) bool {
	allowed, _ := h.invoiceOnlineGate(ctx, clubID, invoiceID)
	return allowed
}

// invoiceOnlineGate reports, from one read of the invoice, whether it may be
// paid online under the tri-state rule above (allowed) and whether some
// configured provider charges its amount (chargeable): a link whose only
// provider refuses the amount (a few kroner, under Stripe's minimum) leads to
// a page with nothing to press. On error both fail open rather than silently
// suppressing a legitimate link.
func (h *InvoiceHandler) invoiceOnlineGate(ctx context.Context, clubID, invoiceID string) (allowed, chargeable bool) {
	var total float64
	err := h.db.QueryRow(ctx,
		`SELECT `+onlinePaymentAllowedExpr+`, `+finance.AmountDueSQL("i")+`
		   FROM invoices i
		   JOIN clubs c ON c.id = i.club_id
		  WHERE i.id = $1 AND i.club_id = $2`,
		invoiceID, clubID,
	).Scan(&allowed, &total)
	if errors.Is(err, pgx.ErrNoRows) {
		// Unknown invoice — don't suppress here; the create path handles it.
		return true, true
	}
	if err != nil {
		h.log.Error().Err(err).Str("invoice_id", invoiceID).Msg("online payment allowed check failed")
		return true, true
	}
	return allowed, len(h.providersFor(toOre(total))) > 0
}

// invoiceReceivableInGL reports whether a payment today may credit 1500 for
// the invoice (finance.ImportedReceivableOpenSQL): false for an imported
// faktura with no opening balance or invoice sync carrying its receivable
// (BRY-386). Errors fail open for a Brygge faktura and closed for an
// imported one.
func (h *InvoiceHandler) invoiceReceivableInGL(ctx context.Context, clubID, invoiceID string) bool {
	// Only an imported faktura can lack its receivable, so a Brygge faktura
	// never pays for a failed check: a transient error must not drop the
	// pay link from an email that can't be sent again.
	var imported bool
	err := h.db.QueryRow(ctx,
		`SELECT import_source IS NOT NULL FROM invoices WHERE id = $1 AND club_id = $2`,
		invoiceID, clubID,
	).Scan(&imported)
	if errors.Is(err, pgx.ErrNoRows) {
		// Unknown invoice: the create path refuses it.
		return true
	}
	if err != nil {
		h.log.Error().Err(err).Str("invoice_id", invoiceID).Msg("imported receivable check: load invoice failed")
		return true
	}
	if !imported {
		return true
	}
	// For an imported faktura a failed check blocks: a missing pay link
	// still leaves bank transfer, a wrong one books a receivable never there.
	var ok bool
	if err := h.db.QueryRow(ctx,
		`SELECT `+finance.ImportedReceivableOpenSQL("i", "CURRENT_DATE")+`
		   FROM invoices i
		  WHERE i.id = $1 AND i.club_id = $2`,
		invoiceID, clubID,
	).Scan(&ok); err != nil {
		h.log.Error().Err(err).Str("invoice_id", invoiceID).Msg("imported receivable check failed")
		return false
	}
	return ok
}

// orderHasOnlineBlockedSource reports whether any still-unpaid invoice source of
// the order is not allowed to be paid online (BRY-283), or is an imported
// faktura whose receivable isn't in the GL yet (BRY-386). Used at mint time to
// refuse charging a link that was issued before the cap/override was set (or is
// already sitting in a member's inbox).
func (h *InvoiceHandler) orderHasOnlineBlockedSource(ctx context.Context, orderID string) (bool, error) {
	var blocked bool
	err := h.db.QueryRow(ctx,
		`SELECT EXISTS (
		   SELECT 1
		     FROM order_sources os
		     JOIN invoices i ON i.id = os.invoice_id
		     JOIN orders o   ON o.id = os.order_id
		     JOIN clubs c    ON c.id = o.club_id
		    WHERE os.order_id = $1
		      AND `+finance.OwedByMemberSQL("i")+`
		      AND (NOT (`+onlinePaymentAllowedExpr+`)
		           OR NOT `+finance.ImportedReceivableOpenSQL("i", "CURRENT_DATE")+`)
		 )`,
		orderID,
	).Scan(&blocked)
	return blocked, err
}

// orderPayURL builds the public, tokenised pay link put in the email. It points
// at the /betal/{token} checkout page (which itemises the faktura, lets the
// payer choose a provider, then mints a fresh payment on demand), not a
// provider directly. Empty token → empty URL (KID-only email).
func (h *InvoiceHandler) orderPayURL(token string) string {
	if token == "" {
		return ""
	}
	return h.checkoutPageURL(token)
}

// frontendBase is the trimmed public site origin used to build member-facing
// links: the configured FrontendURL, falling back to https://<Domain>.
func (h *InvoiceHandler) frontendBase() string {
	return publicSiteBase(h.config)
}

// publicSiteBase is frontendBase for handlers other than InvoiceHandler.
func publicSiteBase(cfg *config.Config) string {
	base := cfg.FrontendURL
	if base == "" {
		base = "https://" + cfg.Domain
	}
	return strings.TrimRight(base, "/")
}

// checkoutURL is the /betal/{token} pay page of the order with that token.
func checkoutURL(cfg *config.Config, token string) string {
	return publicSiteBase(cfg) + "/betal/" + token
}

type invoicePayLinkResponse struct {
	PayURL string `json:"pay_url"`
}

// HandleGetInvoicePayLink returns the durable /betal pay link for one invoice so
// staff can hand it to a member directly (SMS, chat, read it out) rather than
// only via the emailed faktura. It ensures the checkout order exists (reusing it
// on later calls), refuses voided invoices, and returns 409
// "online_payment_unavailable" when no payment provider is configured so the
// UI can hide the affordance gracefully. An
// imported faktura without its receivable in the GL is 409 with code
// imported_no_opening_balance (BRY-386).
func (h *InvoiceHandler) HandleGetInvoicePayLink(w http.ResponseWriter, r *http.Request) {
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
	if !h.providers.Configured() {
		Error(w, http.StatusConflict, errCodeOnlineUnavailable)
		return
	}

	// Club-scope the invoice and block voided ones (paying a cancelled faktura
	// makes no sense; the /betal page already refuses already-settled orders).
	var status string
	err := h.db.QueryRow(ctx,
		`SELECT status FROM invoices WHERE id = $1 AND club_id = $2`,
		invoiceID, claims.ClubID,
	).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		Error(w, http.StatusNotFound, "invoice not found")
		return
	}
	if err != nil {
		h.log.Error().Err(err).Str("invoice_id", invoiceID).Msg("pay-link: load invoice failed")
		Error(w, http.StatusInternalServerError, "internal error")
		return
	}
	if status == "voided" {
		Error(w, http.StatusConflict, "invoice is voided")
		return
	}
	if !h.invoiceReceivableInGL(ctx, claims.ClubID, invoiceID) {
		importedNoOpeningBalanceConflict(w)
		return
	}

	// Over the club's online-payment cap → bank transfer only; tell the UI distinctly so
	// it shows "over limit" rather than "not configured" (BRY-283). Likewise an
	// amount too small for every configured provider.
	allowed, chargeable := h.invoiceOnlineGate(ctx, claims.ClubID, invoiceID)
	if !allowed {
		Error(w, http.StatusConflict, errCodeOnlineOverLimit)
		return
	}
	if !chargeable {
		Error(w, http.StatusConflict, errCodeAmountBelowMinimum)
		return
	}

	url := h.orderPayURL(h.ensureFakturaOrderToken(ctx, claims.ClubID, invoiceID, true))
	if url == "" {
		Error(w, http.StatusConflict, errCodeOnlineUnavailable)
		return
	}
	JSON(w, http.StatusOK, invoicePayLinkResponse{PayURL: url})
}

// HandleOrderPayRedirect is the public GET /api/v1/betal/{token} one-tap pay
// link in faktura emails sent before they linked to the /betal/{token} page.
// With one provider configured
// it mints a fresh payment and 302-redirects to the provider's hosted page —
// that page lives only minutes so it can't be emailed directly. With several,
// the payer has a choice to make, so it redirects to the /betal/{token} page
// instead of picking for them. No auth: the token is the capability.
func (h *InvoiceHandler) HandleOrderPayRedirect(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	token := chi.URLParam(r, "token")
	if token == "" {
		http.Error(w, "Ugyldig betalingslenke.", http.StatusBadRequest)
		return
	}

	var (
		orderID string
		status  string
	)
	if err := h.db.QueryRow(ctx,
		`SELECT id, status FROM orders WHERE token = $1`,
		token,
	).Scan(&orderID, &status); err != nil {
		http.Error(w, "Fant ikke betalingen.", http.StatusNotFound)
		return
	}

	// An order detached from its faktura (a refund collected again) sends the
	// payer to the order that pays the faktura now.
	if current := h.currentFakturaToken(ctx, "", orderID); current != "" {
		http.Redirect(w, r, h.checkoutPageURL(current), http.StatusFound) // #nosec G710 -- fixed configured origin; token is a server-minted orders.token
		return
	}
	// Already captured or refunded → don't charge again; show the receipt.
	// 'pending'/'failed' fall through so an abandoned or failed attempt can retry.
	if status == "paid" || status == "refunded" {
		http.Redirect(w, r, h.receiptURL(token), http.StatusFound) // #nosec G710 -- fixed configured origin; token is a path segment that just matched a server-minted orders.token
		return
	}
	if !h.providers.Configured() {
		http.Error(w, msgOnlineUnavailableNO, http.StatusServiceUnavailable)
		return
	}
	if len(h.providers.Names()) > 1 {
		http.Redirect(w, r, h.checkoutPageURL(token), http.StatusFound) // #nosec G710 -- fixed configured origin; token is a path segment that just matched a server-minted orders.token
		return
	}

	redirectURL, err := h.mintOrderPayment(ctx, h.defaultProvider(), orderID, h.checkoutPageURL(token))
	if errors.Is(err, errNothingToPay) {
		http.Redirect(w, r, h.frontendBase(), http.StatusFound)
		return
	}
	if errors.Is(err, errUnsupportedCurrency) {
		http.Error(w, msgUnsupportedCurrencyNO, http.StatusConflict)
		return
	}
	if errors.Is(err, errOnlinePaymentBlocked) || errors.Is(err, payments.ErrAmountBelowMinimum) {
		// Not payable online, or not with the only provider → send them to
		// the checkout page, which shows KID + konto for bank transfer
		// instead of pay buttons (BRY-283).
		http.Redirect(w, r, h.checkoutPageURL(token), http.StatusFound) // #nosec G710 -- fixed configured origin; token is a path segment that just matched a server-minted orders.token
		return
	}
	if err != nil {
		h.log.Error().Err(err).Str("order_id", orderID).Msg("order pay redirect: mint payment failed")
		http.Error(w, msgPaymentStartFailedNO, http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, redirectURL, http.StatusFound) // #nosec G710 -- the provider's hosted payment page from its API response; the token only reaches the provider as our own return/cancel URLs
}

// errUnknownProvider is a payer asking for a provider this deployment has no
// credentials for.
var errUnknownProvider = errors.New("unknown payment provider")

// defaultProvider is the provider used when the payer has not chosen one:
// Vipps when it is configured, otherwise the one that is. Callers check
// Configured() first.
func (h *InvoiceHandler) defaultProvider() string {
	if _, ok := h.providers.Get(vipps.ProviderName); ok {
		return vipps.ProviderName
	}
	if names := h.providers.Names(); len(names) > 0 {
		return names[0]
	}
	return vipps.ProviderName
}

// availableProviders lists the configured providers in the order the payer
// sees them: the default first, then the rest by name. Nil when none is.
func (h *InvoiceHandler) availableProviders() []string {
	names := h.providers.Names()
	if len(names) == 0 {
		return nil
	}
	first := h.defaultProvider()
	out := make([]string, 0, len(names))
	out = append(out, first)
	for _, n := range names {
		if n != first {
			out = append(out, n)
		}
	}
	return out
}

// providersFor is availableProviders without the providers that will not
// charge amountOre (in paymentCurrency), so a payer is never offered a button
// whose provider refuses the amount.
func (h *InvoiceHandler) providersFor(amountOre int64) []string {
	var out []string
	for _, name := range h.availableProviders() {
		p, _ := h.providers.Get(name)
		if payments.CheckMinimum(p, paymentCurrency, amountOre) == nil {
			out = append(out, name)
		}
	}
	return out
}

// providerMinAmounts maps each configured provider with a minimum charge in
// paymentCurrency to that minimum in kroner, for a page whose total the payer
// changes (the QR page) to hide a provider without asking the server again.
func (h *InvoiceHandler) providerMinAmounts() map[string]float64 {
	out := map[string]float64{}
	for _, name := range h.providers.Names() {
		p, _ := h.providers.Get(name)
		if m, ok := p.(payments.MinimumAmount); ok {
			if minOre, ok := m.MinAmountOre(paymentCurrency); ok {
				out[name] = float64(minOre) / 100
			}
		}
	}
	return out
}

// toOre converts a kroner amount to øre the way a payment request does, so
// the gates and the charge agree on the amount.
func toOre(kr float64) int64 { return int64(math.Round(kr * 100)) }

// emailPayMethods is the line under an email's pay button naming the ways to
// pay online for amountKr; empty when the email carries no pay link.
func (h *InvoiceHandler) emailPayMethods(payURL string, amountKr float64) string {
	if payURL == "" {
		return ""
	}
	var hasVipps, hasCard bool
	for _, name := range h.providersFor(toOre(amountKr)) {
		switch name {
		case vipps.ProviderName:
			hasVipps = true
		case stripe.ProviderName:
			hasCard = true
		}
	}
	return email.PayMethodsLabel(hasVipps, hasCard)
}

// resolveProvider maps a payer's requested provider ("" for none) to a
// configured one.
func (h *InvoiceHandler) resolveProvider(requested string) (string, error) {
	if requested == "" {
		return h.defaultProvider(), nil
	}
	if _, ok := h.providers.Get(requested); !ok {
		return "", errUnknownProvider
	}
	return requested, nil
}

// mintOrderPayment sums the order's still-unpaid invoice sources and its ad-hoc
// lines, has the named provider create a payment for the total, and records it
// as a payment attempt whose reference the provider's webhook matches back.
// The payer returns to the order's receipt page, or to cancelURL if they back
// out where the provider tells the two apart. Returns the short-lived checkout
// URL, or errNothingToPay when nothing is outstanding.
func (h *InvoiceHandler) mintOrderPayment(ctx context.Context, providerName, orderID, cancelURL string) (string, error) {
	provider, ok := h.providers.Get(providerName)
	if !ok {
		return "", fmt.Errorf("payment provider %q is not configured", providerName)
	}

	if err := h.requirePaymentCurrency(ctx, orderID); err != nil {
		return "", err
	}

	// Refuse to charge online when an unpaid source isn't allowed (over the
	// club's cap with no override, or forced off) — closes the gap that a token
	// issued before the cap/override (or already emailed) would otherwise leave
	// open (BRY-283).
	blocked, err := h.orderHasOnlineBlockedSource(ctx, orderID)
	if err != nil {
		return "", err
	}
	if blocked {
		return "", errOnlinePaymentBlocked
	}

	total, desc, err := h.orderTotal(ctx, orderID)
	if err != nil {
		return "", err
	}
	if total <= 0 {
		return "", errNothingToPay
	}
	// Refused here rather than by the provider so no failed attempt is left
	// behind for an amount that could never be charged.
	if err := payments.CheckMinimum(provider, paymentCurrency, toOre(total)); err != nil {
		return "", err
	}

	payer, err := h.orderPayer(ctx, orderID)
	if err != nil {
		return "", err
	}

	attemptID, err := h.startPaymentAttempt(ctx, orderID, providerName, total)
	if err != nil {
		return "", err
	}
	res, err := provider.CreatePayment(ctx, payments.Request{
		OrderID:     orderID,
		AttemptID:   attemptID,
		AmountOre:   toOre(total),
		Currency:    paymentCurrency,
		Description: desc,
		IsGuest:     payer.guest,
		PayerEmail:  payer.email,
		ReturnURL:   h.receiptURL(payer.token),
		CancelURL:   cancelURL,
	})
	// The provider has answered, so record it even if the payer's request was
	// cancelled meanwhile: a reference lost here is a payment no webhook finds.
	persistCtx := context.WithoutCancel(ctx)
	if err != nil {
		h.failPaymentAttempt(persistCtx, attemptID)
		return "", err
	}
	h.recordPaymentReference(persistCtx, attemptID, res.Reference, total)
	return res.RedirectURL, nil
}

// orderPayerInfo is who pays an order, as the provider needs it.
type orderPayerInfo struct {
	token string
	// guest marks an order with no linked member. A guest checkout (QR /
	// walk-up) lets the provider ask who paid, so the harbor overview shows a
	// name instead of "Gjest" (BRY-272). Members are already known.
	guest bool
	email string
}

func (h *InvoiceHandler) orderPayer(ctx context.Context, orderID string) (orderPayerInfo, error) {
	var p orderPayerInfo
	if err := h.db.QueryRow(ctx,
		`SELECT COALESCE(o.token, ''), o.user_id IS NULL, COALESCE(u.email, '')
		   FROM orders o
		   LEFT JOIN users u ON u.id = o.user_id
		  WHERE o.id = $1`,
		orderID,
	).Scan(&p.token, &p.guest, &p.email); err != nil {
		return p, fmt.Errorf("load order payer: %w", err)
	}
	return p, nil
}

// paymentCurrency is the only currency Brygge charges in.
const paymentCurrency = "NOK"

// requirePaymentCurrency refuses an order whose currency is not
// paymentCurrency with errUnsupportedCurrency, before any provider is called.
// orders.currency is NOT NULL DEFAULT 'NOK', so an order written before the
// column mattered reads as NOK; a blank value is treated the same.
func (h *InvoiceHandler) requirePaymentCurrency(ctx context.Context, orderID string) error {
	var currency string
	if err := h.db.QueryRow(ctx, `SELECT currency FROM orders WHERE id = $1`, orderID).Scan(&currency); err != nil {
		return fmt.Errorf("load order currency: %w", err)
	}
	return checkPaymentCurrency(currency)
}

// checkPaymentCurrency is errUnsupportedCurrency unless currency is
// paymentCurrency (any case, or blank).
func checkPaymentCurrency(currency string) error {
	if c := strings.TrimSpace(currency); c != "" && !strings.EqualFold(c, paymentCurrency) {
		return fmt.Errorf("%w: %s", errUnsupportedCurrency, c)
	}
	return nil
}

// startPaymentAttempt records the attempt before the provider is called, so a
// payment the provider creates always has a row for its webhook to land on.
// Earlier attempts on the order stay, so a late capture of one still pays it.
func (h *InvoiceHandler) startPaymentAttempt(ctx context.Context, orderID, providerName string, total float64) (string, error) {
	var id string
	if err := h.db.QueryRow(ctx,
		`INSERT INTO payment_attempts (club_id, order_id, provider, amount, currency)
		 SELECT club_id, id, $2, $3, $4 FROM orders WHERE id = $1
		 RETURNING id`,
		orderID, providerName, total, paymentCurrency,
	).Scan(&id); err != nil {
		return "", fmt.Errorf("record payment attempt: %w", err)
	}
	return id, nil
}

// failPaymentAttempt marks an attempt the provider refused to create.
func (h *InvoiceHandler) failPaymentAttempt(ctx context.Context, attemptID string) {
	if _, err := h.db.Exec(ctx,
		`UPDATE payment_attempts SET status = 'failed', updated_at = now()
		  WHERE id = $1 AND status = 'created'`,
		attemptID,
	); err != nil {
		h.log.Error().Err(err).Str("attempt_id", attemptID).Msg("order pay: mark attempt failed")
	}
}

// recordPaymentReference stores the provider's reference on the attempt and
// points the order at it in one statement. orders.vipps_reference is still
// written for Vipps because the settlement reconciliation matches on it.
func (h *InvoiceHandler) recordPaymentReference(ctx context.Context, attemptID, reference string, total float64) {
	if _, err := h.db.Exec(ctx,
		`WITH a AS (
		   UPDATE payment_attempts SET provider_reference = $2, updated_at = now()
		    WHERE id = $1
		   RETURNING order_id, provider
		 )
		 UPDATE orders o
		    SET vipps_reference = CASE WHEN a.provider = $4 THEN $2 ELSE o.vipps_reference END,
		        provider = a.provider, total_amount = $3, updated_at = now()
		   FROM a
		  WHERE o.id = a.order_id`,
		attemptID, reference, total, vipps.ProviderName,
	); err != nil {
		// Payment exists at the provider but the reference didn't persist — the
		// webhook won't match it. Surface loudly but still redirect the payer.
		h.log.Error().Err(err).Str("attempt_id", attemptID).Str("reference", reference).
			Msg("order pay: created payment but failed to store reference — webhook match will miss")
	}
}

// orderTotal returns the amount still owed on a checkout order (unpaid invoice
// sources + ad-hoc lines) and a payment description for the payer.
func (h *InvoiceHandler) orderTotal(ctx context.Context, orderID string) (float64, string, error) {
	var total float64
	var parts []string

	rows, err := h.db.Query(ctx,
		`SELECT i.invoice_number, `+finance.AmountDueSQL("i")+`, `+finance.OwedByMemberSQL("i")+`
		   FROM order_sources os
		   JOIN invoices i ON i.id = os.invoice_id
		  WHERE os.order_id = $1
		  ORDER BY i.invoice_number`,
		orderID,
	)
	if err != nil {
		return 0, "", err
	}
	for rows.Next() {
		var (
			number int
			amount float64
			owed   bool
		)
		if err := rows.Scan(&number, &amount, &owed); err != nil {
			rows.Close()
			return 0, "", err
		}
		if !owed {
			continue
		}
		total += amount
		parts = append(parts, fmt.Sprintf("Faktura #%d", number))
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, "", err
	}
	rows.Close()

	lineRows, err := h.db.Query(ctx,
		`SELECT name, total_price FROM order_lines WHERE order_id = $1`,
		orderID,
	)
	if err != nil {
		return 0, "", err
	}
	defer lineRows.Close()
	for lineRows.Next() {
		var (
			name  string
			price float64
		)
		if err := lineRows.Scan(&name, &price); err != nil {
			return 0, "", err
		}
		total += price
		if name != "" {
			parts = append(parts, name)
		}
	}
	if err := lineRows.Err(); err != nil {
		return 0, "", err
	}

	desc := strings.Join(parts, ", ")
	if desc == "" {
		desc = "Betaling"
	}
	return total, desc, nil
}

// receiptURL is where the payer's browser returns after a payment: the
// order's receipt page, which polls for the webhook's verdict. A provider
// that returns there on abort too (Vipps) relies on it not assuming success.
func (h *InvoiceHandler) receiptURL(token string) string {
	if token == "" {
		return h.frontendBase()
	}
	return h.checkoutPageURL(token) + "/kvittering"
}

// checkoutPageURL is the order's /betal/{token} pay page.
func (h *InvoiceHandler) checkoutPageURL(token string) string {
	return checkoutURL(h.config, token)
}

// genCheckoutToken returns an unguessable token for the public pay link.
func genCheckoutToken() string {
	var b [24]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
