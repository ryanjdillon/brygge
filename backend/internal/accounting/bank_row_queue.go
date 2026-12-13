package accounting

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/brygge-klubb/brygge/internal/finance"
)

// ErrInvalidBankRowKind is a Tildel kind filter the queue does not know.
var ErrInvalidBankRowKind = errors.New("invalid kind")

// DIL-392 Phase 1: read paths backing the Tildel-tab UI.
//
// Counterpart of bank_row_reconcile.go (writes). Nothing in this file
// mutates state — handlers can call without the RequireFreshTOTP gate.

// BankRowSummary is the per-row payload rendered in the Tildel tab
// queue. Fields that the UI surfaces directly only — no GL ids etc.
//
// Two narrow auto-detection signals are derived per row:
//
//   - LikelyDuplicateOfMatched: another bank row with the SAME
//     `reference` (bank Arkivref. — guaranteed unique per bank
//     booking) is already journaled. Same physical transaction
//     re-exported. Safe to dismiss as `duplicate`.
//
//   - PossibleDoublePayment: another bank row with the same
//     (row_date, amount, kid_number) is already journaled BUT a
//     different non-empty `reference`. Two distinct bank operations
//     hit the same KID — the member paid twice. Money has to go back;
//     do NOT just dismiss as duplicate. UI surfaces this with a red
//     badge so the operator initiates a refund.
//
// When both `reference` and `kid_number` are empty (anonymous rows
// like "Overførsel") NEITHER signal fires — we can't reliably tell
// duplicates from coincident-amount payments without an identifier.
// Operator handles those manually.
type BankRowSummary struct {
	ID                       string     `json:"id"`
	RowDate                  time.Time  `json:"row_date"`
	Amount                   float64    `json:"amount"`
	KIDNumber                string     `json:"kid_number"`
	Reference                string     `json:"reference"`
	Counterpart              string     `json:"counterpart"`
	Description              string     `json:"description"`
	BankAccountCode          string     `json:"bank_account_code"`
	DismissedAt              *time.Time `json:"dismissed_at,omitempty"`
	DismissedReason          *string    `json:"dismissed_reason,omitempty"`
	LikelyDuplicateOfMatched bool       `json:"likely_duplicate_of_matched"`
	PossibleDoublePayment    bool       `json:"possible_double_payment"`
	// SuggestionCount is how many assignable invoices (assignableInvoiceSQL) match this incoming
	// row's amount — a cheap hint so the UI can flag which anonymous rows are
	// worth opening (vs a genuinely orphan deposit with no matching invoice).
	// Advisory only; 0 for outgoing rows.
	SuggestionCount int `json:"suggestion_count"`
	// VippsPayout is true for a batched Vipps settlement payout ("Utb. N
	// Vippsnr M"). Under the per-charge model (BRY-227) the individual charges
	// are reconciled one by one and this row auto-clears — so the Tildel UI
	// renders it as a quiet auto-clearing item rather than an unassignable
	// "Ingen fakturaforslag" deposit.
	VippsPayout bool `json:"vipps_payout"`
	// ProviderPayout names the provider whose payout the row carries
	// ("vipps" | "stripe"), or null (providerPayouts). Such a row is booked
	// only by that provider's payout clearing.
	ProviderPayout *string `json:"provider_payout"`
	// ProviderPayoutReason says, for a Stripe payout deposit, what its
	// clearing waits for or why it is left to a person, as the next payout
	// sweep would decide it (Norwegian, from the server).
	ProviderPayoutReason string `json:"provider_payout_reason,omitempty"`
	// ProviderPayoutByHand is true for a Stripe payout deposit no sweep will
	// clear (a manual payout, an ambiguous match, no payout): a person books
	// it in the ledger and dismisses the row.
	ProviderPayoutByHand bool `json:"provider_payout_by_hand,omitempty"`
	// Provisional is true for an in-flight row from a statement exported
	// while the transfer was under way (provisionalRowSQL). It is dismissed
	// on its own once a later export brings the settled row.
	Provisional bool `json:"provisional"`
	// PartnerHint is the strongest partner suggestion for the row
	// ("strong" | "weak"), or null: another unbooked row that looks like it
	// belongs with this one (BankRowPartners). Computed over the club's
	// rows, not just the listed page, so a partner on another page or in
	// another year still shows.
	PartnerHint *string `json:"partner_hint"`
	// ReferencePeriod is true for a row dated in a reference year (BRY-418).
	// Only the Referanseår filter lists such rows, and the only actions left
	// on them are booking an outgoing row to a cost account and dismissing it.
	ReferencePeriod bool `json:"reference_period"`
	// SupplierID, SupplierName and SupplierAccountCode name the registered
	// supplier an outgoing row belongs to (LinkSupplier, BRY-762), or are
	// empty. Tildel groups the rows by supplier, and Lag bilag suggests the
	// supplier's expense account ("" until the treasurer sets one).
	SupplierID          string `json:"supplier_id,omitempty"`
	SupplierName        string `json:"supplier_name,omitempty"`
	SupplierAccountCode string `json:"supplier_account_code,omitempty"`

	// toAccount is the row's creditor account, for the supplier link only.
	toAccount string
}

// ListUnmatchedBankRows returns the paginated set of rows that still
// need operator attention. kind is a comma-separated set of filters
// that combine with AND, e.g. "incoming,bank,duplicate": a direction
// ("incoming" | "outgoing" | "dismissed"), a source ("bank" | "vipps")
// and flags ("duplicate", "double_payment"). Empty or "all" means no
// filter. Only "dismissed" includes dismissed rows. "reference" is not a
// filter but a mode switch: the club's outgoing rows dated in a reference
// year, which the other kinds leave out entirely (see tildelScope). q filters
// substrings against description + counterpart or matches the raw
// amount. year (0 = no filter) restricts to rows whose row_date falls
// in that calendar year. The row set is tildelScope's, shared with the counts.
//
// Each returned row carries `likely_duplicate_of_matched` — true when
// another bank row in the same club has identical (row_date, amount,
// kid_number) AND is already journaled. The UI uses this to badge
// duplicates so the operator dismisses them as `duplicate` instead of
// re-matching the same payment.
func (s *Service) ListUnmatchedBankRows(
	ctx context.Context, clubID, kind, q string, year, limit, offset int,
) ([]BankRowSummary, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}

	where, args, err := tildelScope(clubID, kind, year)
	if err != nil {
		return nil, err
	}
	next := len(args) + 1

	if q := strings.TrimSpace(q); q != "" {
		ph := fmt.Sprintf("$%d", next)
		where = append(where,
			"(bir.description ILIKE "+ph+" OR bir.counterpart ILIKE "+ph+" OR bir.amount::text = "+fmt.Sprintf("$%d", next+1)+")")
		args = append(args, "%"+q+"%", q)
		next += 2
	}

	args = append(args, limit, offset)
	limitPh := fmt.Sprintf("$%d", next)
	offsetPh := fmt.Sprintf("$%d", next+1)

	query := `
		SELECT bir.id, bir.row_date, bir.amount,
		       COALESCE(bir.kid_number, ''),
		       COALESCE(bir.reference, ''),
		       COALESCE(bir.counterpart, ''),
		       COALESCE(bir.description, ''),
		       bi.bank_account_code,
		       bir.dismissed_at, bir.dismissed_reason,
		       -- TRUE duplicate: same Arkivref AND same counterpart on a
		       -- journaled sibling row. Requiring counterpart prevents
		       -- false-positives when two different payers coincidentally
		       -- use the same short free-text reference.
		       (bir.reference <> '' AND EXISTS (
		         SELECT 1 FROM bank_import_rows other
		          WHERE other.id <> bir.id
		            AND other.club_id = bir.club_id
		            AND other.reference = bir.reference
		            AND LOWER(COALESCE(other.counterpart, '')) = LOWER(COALESCE(bir.counterpart, ''))
		            AND other.journal_entry_id IS NOT NULL
		       )) AS likely_duplicate,
		       -- POSSIBLE double payment: same date+amount+KID matches a
		       -- journaled sibling, but a different reference (or both
		       -- references empty). Two distinct bank bookings hit the
		       -- same KID — refund required, not safe to just dismiss.
		       -- KID must be non-empty so anonymous "Overførsel" rows
		       -- don't false-fire on coincident 450-kr membership fees.
		       (bir.kid_number <> '' AND EXISTS (
		         SELECT 1 FROM bank_import_rows other
		          WHERE other.id <> bir.id
		            AND other.club_id = bir.club_id
		            AND other.row_date = bir.row_date
		            AND other.amount = bir.amount
		            AND other.kid_number = bir.kid_number
		            AND COALESCE(other.reference, '') <> COALESCE(bir.reference, '')
		            AND other.journal_entry_id IS NOT NULL
		       )) AS possible_double_payment,
		       -- Cheap "worth opening?" hint: how many assignable invoices
		       -- match this incoming row's amount. Advisory only.
		       (CASE WHEN bir.amount > 0 THEN (
		          SELECT count(*) FROM invoices i
		           WHERE i.club_id = bir.club_id
		             AND ` + assignableInvoiceSQL("i") + `
		             AND ABS(` + finance.AmountDueSQL("i") + ` - bir.amount) < 0.005
		        ) ELSE 0 END) AS suggestion_count,
		       (` + vippsPayoutRowSQL("bir") + `) AS vipps_payout,
		       (` + provisionalRowSQL("bir") + `) AS provisional,
		       ` + referenceDateSQL("bir.club_id", "bir.row_date") + ` AS reference_period,
		       COALESCE(bir.to_account, '')
		  FROM bank_import_rows bir
		  JOIN bank_imports bi ON bi.id = bir.bank_import_id
		 WHERE ` + strings.Join(where, " AND ") + `
		 ORDER BY bir.row_date DESC, bir.id
		 LIMIT ` + limitPh + ` OFFSET ` + offsetPh

	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list unmatched: %w", err)
	}
	defer rows.Close()

	out := make([]BankRowSummary, 0)
	for rows.Next() {
		var r BankRowSummary
		if err := rows.Scan(&r.ID, &r.RowDate, &r.Amount, &r.KIDNumber,
			&r.Reference, &r.Counterpart, &r.Description, &r.BankAccountCode,
			&r.DismissedAt, &r.DismissedReason, &r.LikelyDuplicateOfMatched,
			&r.PossibleDoublePayment, &r.SuggestionCount, &r.VippsPayout, &r.Provisional, &r.ReferencePeriod,
			&r.toAccount); err != nil {
			return nil, fmt.Errorf("scan: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()

	if err := s.markProviderPayouts(ctx, clubID, out); err != nil {
		return nil, err
	}
	if err := s.markSuppliers(ctx, clubID, out); err != nil {
		return nil, err
	}

	ids := make([]string, 0, len(out))
	for _, r := range out {
		if r.DismissedAt == nil {
			ids = append(ids, r.ID)
		}
	}
	hints, err := s.bankRowPartnerHints(ctx, clubID, ids)
	if err != nil {
		return nil, fmt.Errorf("partner hints: %w", err)
	}
	for i := range out {
		if h, ok := hints[out[i].ID]; ok {
			out[i].PartnerHint = &h
		}
	}
	return out, nil
}

// markProviderPayouts sets ProviderPayout on the listed rows and, for the
// Stripe payout deposits among them, the reason the payout sweep would give.
func (s *Service) markProviderPayouts(ctx context.Context, clubID string, rows []BankRowSummary) error {
	payouts, err := loadProviderPayouts(ctx, s.db, clubID)
	if err != nil {
		return err
	}
	anyStripe := false
	for i := range rows {
		r := &rows[i]
		kind := payouts.kind(r.Description, r.Counterpart, toCents(r.Amount))
		if r.VippsPayout {
			kind = ProviderPayoutVipps
		}
		if kind == "" {
			continue
		}
		r.ProviderPayout = &kind
		anyStripe = anyStripe || (kind == ProviderPayoutStripe && r.DismissedAt == nil)
	}
	if !anyStripe {
		return nil
	}
	reasons, err := s.stripePayoutRowReasons(ctx, clubID, payouts)
	if err != nil {
		return fmt.Errorf("stripe payout reasons: %w", err)
	}
	for i := range rows {
		if rows[i].ProviderPayout != nil && *rows[i].ProviderPayout == ProviderPayoutStripe {
			st := reasons[rows[i].ID]
			rows[i].ProviderPayoutReason, rows[i].ProviderPayoutByHand = st.reason, st.byHand
		}
	}
	return nil
}

// tildelScope is the one definition of what the Tildel tab lists: the club's
// bank rows that are not booked and, unless kind asks for "dismissed", not
// dismissed, narrowed by the kind filters and, when year > 0, by calendar
// year. The list and every count (the Tildel badge, the year dropdown, a
// board task) build their WHERE from it, so they cannot drift apart.
//
// It returns clauses over alias bir (FROM bank_import_rows bir) and the
// arguments they use: $1 is the club, $2 the year when there is one.
//
// A refund-paired row needs no clause of its own: pairing links its journal
// entry, so it is booked. A dismissed refund row waits on the refund tab, and
// the dismissed clause keeps it out of Tildel. Provider payout deposits stay
// in scope because the tab lists them (a quiet item that clears itself, or
// one a person clears by hand), so the badge counts them too.
//
// A row dated in a reference year (BRY-418, referenceDateSQL on the row's own
// date) is outside every default view and count. Kind "reference" lists the
// outgoing ones, the only rows of that year that can still be booked.
func tildelScope(clubID, kind string, year int) (clauses []string, args []any, err error) {
	rest, reference := splitReferenceKind(kind)
	filters, err := bankRowKindClauses(rest)
	if err != nil {
		return nil, nil, err
	}
	clauses = append([]string{"bir.club_id = $1", "bir.journal_entry_id IS NULL"}, filters...)
	if reference {
		// A mode switch, not a filter that ANDs with the rest: it swaps the
		// year exclusion for its opposite. With "dismissed" it lists the
		// dismissed ones, so a mistaken dismissal can be undone.
		clauses = append(clauses, "bir.amount < 0", referenceDateSQL("bir.club_id", "bir.row_date"))
		// A dismissal that is final is not offered for undoing (see
		// finalDismissalSQL), so those rows are left out of the dismissed list.
		clauses = append(clauses, "COALESCE(bir.dismissed_reason, '') NOT IN "+finalDismissalSQL)
	} else {
		// A reference year is out of every queue, count and badge: its rows
		// are listed only under the reference filter, which needs them.
		clauses = append(clauses, "NOT "+referenceDateSQL("bir.club_id", "bir.row_date"))
	}
	args = []any{clubID}
	if year > 0 {
		clauses = append(clauses, "EXTRACT(YEAR FROM bir.row_date)::int = $2")
		args = append(args, year)
	}
	return clauses, args, nil
}

// splitReferenceKind takes the "reference" token out of a kind set.
func splitReferenceKind(kind string) (rest string, reference bool) {
	var kept []string
	for _, tok := range strings.Split(kind, ",") {
		if strings.TrimSpace(tok) == "reference" {
			reference = true
			continue
		}
		kept = append(kept, tok)
	}
	return strings.Join(kept, ","), reference
}

// CountUnmatchedBankRows is how many rows the Tildel tab lists for the year
// (0 = all years) with no filter: the sidebar and tab badge, and the number a
// board task reports. It is ListUnmatchedBankRows's row set for kind "" (see
// tildelScope), so the two always agree.
func (s *Service) CountUnmatchedBankRows(ctx context.Context, clubID string, year int) (int, error) {
	return s.CountUnmatchedBankRowsKind(ctx, clubID, "", year)
}

// CountUnmatchedBankRowsKind is CountUnmatchedBankRows for one kind filter;
// the Referanseår chip counts kind "reference".
func (s *Service) CountUnmatchedBankRowsKind(ctx context.Context, clubID, kind string, year int) (int, error) {
	clauses, args, err := tildelScope(clubID, kind, year)
	if err != nil {
		return 0, err
	}
	var n int
	err = s.db.QueryRow(ctx,
		`SELECT count(*) FROM bank_import_rows bir WHERE `+strings.Join(clauses, " AND "),
		args...,
	).Scan(&n)
	return n, err
}

// CountUnmatchedBankRowsByYear returns the Tildel row count per calendar year
// (the rows CountUnmatchedBankRows counts, split by year), used to populate
// badges on each year option in the Tildel dropdown.
func (s *Service) CountUnmatchedBankRowsByYear(ctx context.Context, clubID string) (map[int]int, error) {
	clauses, args, err := tildelScope(clubID, "", 0)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx,
		`SELECT EXTRACT(YEAR FROM bir.row_date)::int, count(*)
		   FROM bank_import_rows bir
		  WHERE `+strings.Join(clauses, " AND ")+`
		  GROUP BY 1`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]int{}
	for rows.Next() {
		var yr, cnt int
		if err := rows.Scan(&yr, &cnt); err != nil {
			continue
		}
		out[yr] = cnt
	}
	return out, rows.Err()
}

// InvoiceSuggestion is one ranked candidate returned by the
// suggestion endpoint. The UI uses ConfidenceLabel to colour the
// card (sterk / sannsynleg / svak).
type InvoiceSuggestion struct {
	InvoiceID     string `json:"invoice_id"`
	InvoiceNumber int    `json:"invoice_number"`
	// UserID is the faktura's member ("" for none), which Tildel compares
	// with the member the payer already resolves to (BRY-383).
	UserID string `json:"user_id"`
	// PayerResolvesHere is true when the bank row's payer already resolves
	// to this faktura's member: there is no payer to remember for it.
	PayerResolvesHere bool    `json:"payer_resolves_here"`
	MemberName        string  `json:"member_name"`
	MemberEmail       string  `json:"member_email"`
	PriceItemName     string  `json:"price_item_name"`
	IssueDate         string  `json:"issue_date"`
	DueDate           string  `json:"due_date"`
	TotalAmount       float64 `json:"total_amount"`
	KIDNumber         string  `json:"kid_number"`
	Score             int     `json:"score"`
	ConfidenceLabel   string  `json:"confidence_label"`
	WhyTooltip        string  `json:"why_tooltip"`
}

// AccountSuggestion is one ranked GL account for outgoing rows.
type AccountSuggestion struct {
	Code            string `json:"code"`
	Name            string `json:"name"`
	AccountType     string `json:"account_type"`
	Score           int    `json:"score"`
	ConfidenceLabel string `json:"confidence_label"`
	WhyTooltip      string `json:"why_tooltip"`
	// Reason is "price_item" when the amount fits the price items named in
	// WhyTooltip, so the UI can say so in the viewer's language.
	Reason string `json:"reason,omitempty"`
}

// BankRowSuggestions wraps both candidate lists. Incoming rows
// populate Invoices; outgoing rows populate Accounts; "other" incoming
// rows (where the operator wants to assign to a revenue account
// instead of an invoice) also get Accounts.
type BankRowSuggestions struct {
	Invoices []InvoiceSuggestion `json:"invoices"`
	Accounts []AccountSuggestion `json:"accounts"`
	// PayerAlias is how an incoming bank row's payer resolves today, for the
	// "remember this payer" box (BRY-383). Unset for outgoing rows and
	// Vipps charges.
	PayerAlias *PayerAliasState `json:"payer_alias,omitempty"`
}

// outgoingHints — small in-memory rules for GL category guessing.
// Description regex → account code. Conservative; misses become a
// "no suggestions, search manually" experience rather than a wrong
// auto-suggestion.
var outgoingHints = []struct {
	pattern string
	code    string
	why     string
}{
	{"Strøm", "6300", "Description mentions Strøm"},
	{"Stroem", "6300", "Description mentions Stroem"},
	{"Forsikring", "6900", "Description mentions Forsikring"},
	{"Lønn", "5000", "Description mentions Lønn"},
	{"Vipps", "7780", "Description mentions Vipps"},
	{"Gebyr", BankFeeAccount, "Description mentions Gebyr (bank fee)"},
	{"Telenor", "6310", "Telephone / connectivity"},
	{"Telia", "6310", "Telephone / connectivity"},
	{"Posten", "6800", "Postal services"},
}

// BankRowSuggestionsFor returns the ranked candidate set for one bank
// row. Incoming rows: ranked invoices by amount + name + date.
// Outgoing rows: ranked accounts by description regex. Incoming rows also
// get accounts, led by the default account of any price item the amount
// fits, for when the deposit is not a faktura.
func (s *Service) BankRowSuggestionsFor(
	ctx context.Context, clubID, bankRowID string,
) (*BankRowSuggestions, error) {
	var (
		rowDate     time.Time
		rowAmount   float64
		rowDesc     string
		counterpart string
		fromAccount string
		toAccount   string
	)
	if err := s.db.QueryRow(ctx,
		`SELECT row_date, amount, COALESCE(description, ''), COALESCE(counterpart, ''),
		        COALESCE(from_account, ''), COALESCE(to_account, '')
		   FROM bank_import_rows
		  WHERE id = $1 AND club_id = $2`,
		bankRowID, clubID,
	).Scan(&rowDate, &rowAmount, &rowDesc, &counterpart, &fromAccount, &toAccount); err != nil {
		return nil, fmt.Errorf("load row: %w", err)
	}

	out := &BankRowSuggestions{Invoices: []InvoiceSuggestion{}, Accounts: []AccountSuggestion{}}

	if rowAmount > 0 {
		invs, err := s.rankIncomingInvoices(ctx, clubID, rowAmount, rowDate, counterpart)
		if err != nil {
			return nil, err
		}
		out.Invoices = invs
		var resolved string
		out.PayerAlias, resolved, err = s.bankRowPayerState(ctx, clubID, partnerRow{
			Cents: toCents(rowAmount), Description: rowDesc, Counterpart: counterpart,
			FromAccount: fromAccount, ToAccount: toAccount,
		})
		if err != nil {
			return nil, err
		}
		markPayerResolvesHere(out.Invoices, resolved)
	}

	// Account suggestions: outgoing rows get expense accounts;
	// incoming rows can ALSO show revenue suggestions as a secondary
	// "or assign to category" path when invoice suggestions miss. A provider
	// payout (Vipps settlement, Stripe payout) is the sum of many charges, so
	// its amount fitting a price item is a coincidence: it gets no
	// price_item pass.
	payouts, err := loadProviderPayouts(ctx, s.db, clubID)
	if err != nil {
		return nil, err
	}
	payout := payouts.is(rowDesc, counterpart, toCents(rowAmount))
	accs, err := s.rankAccountSuggestions(ctx, clubID, rowAmount, rowDesc, counterpart, !payout)
	if err != nil {
		return nil, err
	}
	out.Accounts = accs
	return out, nil
}

func (s *Service) rankIncomingInvoices(
	ctx context.Context, clubID string, amount float64, rowDate time.Time, counterpart string,
) ([]InvoiceSuggestion, error) {
	type candidate struct {
		ID            string
		Number        int
		UserID        string
		MemberName    string
		MemberEmail   string
		PriceItemName string
		IssueDate     time.Time
		DueDate       time.Time
		TotalAmount   float64
		KIDNumber     string
		UserFullName  string
		UserFirstName string
		UserLastName  string
	}

	rows, err := s.db.Query(ctx,
		`SELECT i.id, i.invoice_number, COALESCE(i.user_id::text, ''),
		        COALESCE(u.full_name, ''),
		        COALESCE(u.email, ''),
		        COALESCE(pi.name, ''),
		        i.issue_date, i.due_date, `+finance.AmountDueSQL("i")+`, i.kid_number,
		        COALESCE(u.full_name, ''),
		        COALESCE(u.first_name, ''),
		        COALESCE(u.last_name, '')
		   FROM invoices i
		   LEFT JOIN users u ON u.id = i.user_id
		   LEFT JOIN price_items pi ON pi.id = i.price_item_id
		  WHERE i.club_id = $1
		    AND `+assignableInvoiceSQL("i")+`
		    AND ABS(`+finance.AmountDueSQL("i")+` - $2) < 0.005
		  ORDER BY i.issue_date DESC
		  LIMIT 50`,
		clubID, amount,
	)
	if err != nil {
		return nil, fmt.Errorf("rank incoming: %w", err)
	}
	defer rows.Close()

	cps := normalizeName(counterpart)
	out := make([]InvoiceSuggestion, 0, 5)
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.ID, &c.Number, &c.UserID, &c.MemberName, &c.MemberEmail,
			&c.PriceItemName, &c.IssueDate, &c.DueDate, &c.TotalAmount, &c.KIDNumber,
			&c.UserFullName, &c.UserFirstName, &c.UserLastName); err != nil {
			continue
		}
		score := 0
		why := []string{"Beløp samsvarer"}
		if cps != "" {
			if normalizeName(c.UserFullName) == cps {
				score += 100
				why = append(why, "Eksakt namn-match")
			} else if c.UserFirstName != "" && strings.Contains(cps, normalizeName(c.UserFirstName)) {
				score += 50
				why = append(why, "Førenamn nemt i motpart")
			} else if c.UserLastName != "" && strings.Contains(cps, normalizeName(c.UserLastName)) {
				score += 50
				why = append(why, "Etternamn nemt i motpart")
			}
		}
		daysDiff := absInt(int(rowDate.Sub(c.IssueDate).Hours() / 24))
		if daysDiff <= 60 {
			score += 20
			why = append(why, "Faktura sendt nyleg")
		}
		conf := confidenceLabel(score)
		out = append(out, InvoiceSuggestion{
			InvoiceID:       c.ID,
			InvoiceNumber:   c.Number,
			UserID:          c.UserID,
			MemberName:      c.MemberName,
			MemberEmail:     c.MemberEmail,
			PriceItemName:   c.PriceItemName,
			IssueDate:       c.IssueDate.Format("2006-01-02"),
			DueDate:         c.DueDate.Format("2006-01-02"),
			TotalAmount:     c.TotalAmount,
			KIDNumber:       c.KIDNumber,
			Score:           score,
			ConfidenceLabel: conf,
			WhyTooltip:      strings.Join(why, " · "),
		})
	}
	// Highest score first.
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].Score > out[i].Score {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	if len(out) > 5 {
		out = out[:5]
	}
	return out, nil
}

// rankAccountSuggestions ranks GL accounts for a row or charge: first, when
// matchPrices, the default accounts of the price items an incoming amount
// fits; for outgoing amounts, the description hints (expense accounts, so
// never offered for money coming in); then, when neither found anything, a
// small default cohort of the row's direction. payer feeds the members-only
// audience rule.
func (s *Service) rankAccountSuggestions(
	ctx context.Context, clubID string, amount float64, desc, payer string, matchPrices bool,
) ([]AccountSuggestion, error) {
	rows, err := s.db.Query(ctx,
		`SELECT code, name, account_type::text
		   FROM accounts
		  WHERE club_id = $1 AND is_active
		  ORDER BY sort_order, code`,
		clubID,
	)
	if err != nil {
		return nil, fmt.Errorf("rank accounts: %w", err)
	}
	defer rows.Close()

	all := []suggestableAccount{}
	byCode := map[string]suggestableAccount{}
	for rows.Next() {
		var a suggestableAccount
		if err := rows.Scan(&a.code, &a.name, &a.kind); err != nil {
			continue
		}
		all = append(all, a)
		byCode[a.code] = a
	}

	suggestions := make([]AccountSuggestion, 0, 5)
	suggested := map[string]bool{}
	add := func(sug AccountSuggestion) {
		if suggested[sug.Code] {
			return
		}
		suggested[sug.Code] = true
		suggestions = append(suggestions, sug)
	}

	if matchPrices {
		priced, err := s.priceItemSuggestions(ctx, clubID, amount, desc, payer, byCode)
		if err != nil {
			return nil, err
		}
		for _, sug := range priced {
			add(sug)
		}
	}
	if amount < 0 {
		for _, sug := range descriptionHintSuggestions(desc, byCode) {
			add(sug)
		}
	}

	// If still empty, surface a small default cohort filtered by sign.
	// Outgoing → expense accounts; incoming → revenue accounts. Keeps
	// the modal from being completely empty for rows the hints missed.
	if len(suggestions) == 0 {
		wantKind := "expense"
		if amount > 0 {
			wantKind = "revenue"
		}
		count := 0
		for _, a := range all {
			if a.kind != wantKind {
				continue
			}
			add(AccountSuggestion{
				Code:            a.code,
				Name:            a.name,
				AccountType:     a.kind,
				Score:           10,
				ConfidenceLabel: "svak",
				WhyTooltip:      "Standardforslag for " + wantKind,
			})
			count++
			if count >= 5 {
				break
			}
		}
	}
	if len(suggestions) > 5 {
		suggestions = suggestions[:5]
	}
	return suggestions, nil
}

// priceItemSuggestions is the price_item pass: the default accounts of the
// price items an incoming amount fits.
func (s *Service) priceItemSuggestions(
	ctx context.Context, clubID string, amount float64, desc, payer string, accounts map[string]suggestableAccount,
) ([]AccountSuggestion, error) {
	if amount <= 0 {
		return nil, nil
	}
	cands, err := s.priceArticleCandidates(ctx, clubID, amount)
	if err != nil {
		return nil, err
	}
	knownMember := false
	for _, c := range cands {
		if c.audience == "member" {
			if knownMember, err = s.payerIsKnownMember(ctx, clubID, payer, desc); err != nil {
				return nil, err
			}
			break
		}
	}
	return priceItemAccountSuggestions(cands, knownMember, accounts), nil
}

// descriptionHintSuggestions applies outgoingHints to a row description.
func descriptionHintSuggestions(desc string, accounts map[string]suggestableAccount) []AccountSuggestion {
	var out []AccountSuggestion
	lower := strings.ToLower(desc)
	for _, h := range outgoingHints {
		if !strings.Contains(lower, strings.ToLower(h.pattern)) {
			continue
		}
		if a, ok := accounts[h.code]; ok {
			out = append(out, AccountSuggestion{
				Code:            a.code,
				Name:            a.name,
				AccountType:     a.kind,
				Score:           100,
				ConfidenceLabel: "sterk",
				WhyTooltip:      h.why,
			})
		}
	}
	return out
}

// PotentialInvoicesForRow returns open invoices filtered ONLY by
// amount equality (±0.5 NOK) — the explicit "search by amount, manual
// confirmation" path. q narrows further by invoice number or member
// name. UI banners these as unverified.
func (s *Service) PotentialInvoicesForRow(
	ctx context.Context, clubID, bankRowID, q string, limit int, amountOverride float64,
) ([]InvoiceSuggestion, error) {
	amount := amountOverride
	if amount <= 0 {
		if err := s.db.QueryRow(ctx,
			`SELECT amount FROM bank_import_rows WHERE id = $1 AND club_id = $2`,
			bankRowID, clubID,
		).Scan(&amount); err != nil {
			return nil, fmt.Errorf("load row: %w", err)
		}
		if amount <= 0 {
			return nil, fmt.Errorf("potential-invoices only applies to incoming rows")
		}
	}
	out, err := s.potentialInvoicesByAmount(ctx, clubID, q, limit, amount)
	if err != nil {
		return nil, err
	}
	resolved, err := s.bankRowResolvedMember(ctx, clubID, bankRowID)
	if err != nil {
		return nil, err
	}
	markPayerResolvesHere(out, resolved)
	return out, nil
}

// potentialInvoicesByAmount is PotentialInvoicesForRow's query: the
// assignable fakturas (assignableInvoiceSQL) of exactly amount (±0.5 øre),
// newest first, narrowed by q, with no payer resolution.
func (s *Service) potentialInvoicesByAmount(ctx context.Context, clubID, q string, limit int, amount float64) ([]InvoiceSuggestion, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	where := []string{
		"i.club_id = $1",
		assignableInvoiceSQL("i"),
		"ABS(" + finance.AmountDueSQL("i") + " - $2) < 0.005",
	}
	args := []any{clubID, amount}
	if q := strings.TrimSpace(q); q != "" {
		where = append(where,
			"(i.invoice_number::text ILIKE $3 OR u.full_name ILIKE $3 OR u.email ILIKE $3)")
		args = append(args, "%"+q+"%")
	}
	args = append(args, limit)

	query := `
		SELECT i.id, i.invoice_number, COALESCE(i.user_id::text, ''),
		       COALESCE(u.full_name, ''),
		       COALESCE(u.email, ''),
		       COALESCE(pi.name, ''),
		       i.issue_date, i.due_date, ` + finance.AmountDueSQL("i") + `, i.kid_number
		  FROM invoices i
		  LEFT JOIN users u ON u.id = i.user_id
		  LEFT JOIN price_items pi ON pi.id = i.price_item_id
		 WHERE ` + strings.Join(where, " AND ") + `
		 ORDER BY i.issue_date DESC
		 LIMIT $` + fmt.Sprintf("%d", len(args))

	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list potential: %w", err)
	}
	defer rows.Close()
	out := make([]InvoiceSuggestion, 0)
	for rows.Next() {
		var s InvoiceSuggestion
		var issue, due time.Time
		if err := rows.Scan(&s.InvoiceID, &s.InvoiceNumber, &s.UserID, &s.MemberName, &s.MemberEmail,
			&s.PriceItemName, &issue, &due, &s.TotalAmount, &s.KIDNumber); err != nil {
			continue
		}
		s.IssueDate = issue.Format("2006-01-02")
		s.DueDate = due.Format("2006-01-02")
		s.ConfidenceLabel = "potensiell"
		s.WhyTooltip = "Berre beløp samsvarer — ikkje verifisert"
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func confidenceLabel(score int) string {
	switch {
	case score >= 100:
		return "sterk"
	case score >= 40:
		return "sannsynleg"
	default:
		return "svak"
	}
}

func absInt(i int) int {
	if i < 0 {
		return -i
	}
	return i
}

const bankRowVippsClause = `(bir.counterpart ILIKE '%vipps%' OR bir.description ~* 'Utb\.\s*\d+\s+Vippsnr\s+\d+')`

// bankRowKindFilters maps each Tildel filter token to its WHERE clause.
// "dismissed" has no clause of its own: it flips the dismissed_at
// condition that every query carries.
var bankRowKindFilters = map[string]string{
	"incoming":  "bir.amount > 0",
	"outgoing":  "bir.amount < 0",
	"dismissed": "",
	"vipps":     bankRowVippsClause,
	"bank":      "NOT " + bankRowVippsClause,
	"duplicate": `bir.reference <> '' AND EXISTS (
	   SELECT 1 FROM bank_import_rows other
	    WHERE other.id <> bir.id
	      AND other.club_id = bir.club_id
	      AND other.reference = bir.reference
	      AND other.journal_entry_id IS NOT NULL
	 )`,
	"double_payment": `bir.kid_number <> '' AND EXISTS (
	   SELECT 1 FROM bank_import_rows other
	    WHERE other.id <> bir.id
	      AND other.club_id = bir.club_id
	      AND other.row_date = bir.row_date
	      AND other.amount = bir.amount
	      AND other.kid_number = bir.kid_number
	      AND COALESCE(other.reference, '') <> COALESCE(bir.reference, '')
	      AND other.journal_entry_id IS NOT NULL
	 )`,
}

// bankRowKindClauses turns a comma-separated kind set into WHERE
// clauses that AND together. Dismissed rows are hidden unless the set
// includes "dismissed".
func bankRowKindClauses(kind string) ([]string, error) {
	dismissed := false
	var clauses []string
	for _, tok := range strings.Split(kind, ",") {
		tok = strings.TrimSpace(tok)
		if tok == "" || tok == "all" {
			continue
		}
		clause, ok := bankRowKindFilters[tok]
		if !ok {
			return nil, fmt.Errorf("%w %q", ErrInvalidBankRowKind, tok)
		}
		if tok == "dismissed" {
			dismissed = true
			continue
		}
		clauses = append(clauses, clause)
	}
	if dismissed {
		return append([]string{"bir.dismissed_at IS NOT NULL"}, clauses...), nil
	}
	return append([]string{"bir.dismissed_at IS NULL"}, clauses...), nil
}
