package accounting

import (
	"context"
	"fmt"
	"strings"
)

// Supplier links for Tildel (BRY-762). An outgoing bank row belongs to a
// registered supplier when its creditor account (to_account) has the same
// digits as one of the supplier's bank accounts. When no account matches, a
// supplier whose counterpart_match text the row's counterpart contains
// (case-blind) is the link; a row with no counterpart is matched on its
// description instead. A rule that two suppliers satisfy links neither:
// the treasurer then books the row from the flat list as before.

// BankAccountMinDigits and BankAccountMaxDigits bound a stored creditor
// account number: a Norwegian account has 11 digits, an IBAN at most 34
// characters.
const (
	BankAccountMinDigits = 6
	BankAccountMaxDigits = 34
)

// NormalizeBankAccount keeps the digits of an account number, so
// "1234.56.78903" and "12345678903" are the same account. It returns "" when
// fewer than BankAccountMinDigits or more than BankAccountMaxDigits remain.
func NormalizeBankAccount(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	if b.Len() < BankAccountMinDigits || b.Len() > BankAccountMaxDigits {
		return ""
	}
	return b.String()
}

// SupplierLink is the supplier a Tildel row belongs to.
type SupplierLink struct {
	ID          string
	Name        string
	AccountCode string
	// BankAccounts are normalised (digits only).
	BankAccounts []string
	// CounterpartMatch is "" when the supplier has none.
	CounterpartMatch string
}

// LinkSupplier returns the supplier an outgoing row belongs to, or nil. An
// exact creditor-account match wins over a name match; a match that more
// than one supplier makes links nothing. An incoming row never links.
func LinkSupplier(amount float64, toAccount, counterpart, description string, suppliers []SupplierLink) *SupplierLink {
	if amount >= 0 || len(suppliers) == 0 {
		return nil
	}
	if acct := NormalizeBankAccount(toAccount); acct != "" {
		if s, ok := onlyMatch(suppliers, func(s *SupplierLink) bool {
			for _, a := range s.BankAccounts {
				if a == acct {
					return true
				}
			}
			return false
		}); ok {
			return s
		}
	}
	name := strings.ToLower(strings.TrimSpace(counterpart))
	if name == "" {
		name = strings.ToLower(strings.TrimSpace(description))
	}
	if name == "" {
		return nil
	}
	s, _ := onlyMatch(suppliers, func(s *SupplierLink) bool {
		m := strings.ToLower(s.CounterpartMatch)
		return m != "" && strings.Contains(name, m)
	})
	return s
}

// onlyMatch returns the one supplier that match accepts. ok is true when
// any supplier matched, so an ambiguous account match does not fall through
// to the name rule and pick one of the two by name.
func onlyMatch(suppliers []SupplierLink, match func(*SupplierLink) bool) (found *SupplierLink, ok bool) {
	for i := range suppliers {
		if !match(&suppliers[i]) {
			continue
		}
		if found != nil {
			return nil, true
		}
		found = &suppliers[i]
	}
	return found, found != nil
}

// loadSupplierLinks reads the club's suppliers that have a link rule.
func (s *Service) loadSupplierLinks(ctx context.Context, clubID string) ([]SupplierLink, error) {
	rows, err := s.db.Query(ctx,
		`SELECT id::text, name, account_code, bank_accounts, counterpart_match
		   FROM suppliers
		  WHERE club_id = $1 AND (cardinality(bank_accounts) > 0 OR counterpart_match <> '')
		  ORDER BY lower(name)`, clubID)
	if err != nil {
		return nil, fmt.Errorf("load supplier links: %w", err)
	}
	defer rows.Close()
	var out []SupplierLink
	for rows.Next() {
		var l SupplierLink
		if err := rows.Scan(&l.ID, &l.Name, &l.AccountCode, &l.BankAccounts, &l.CounterpartMatch); err != nil {
			return nil, fmt.Errorf("scan supplier link: %w", err)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// markSuppliers sets the supplier fields on the listed outgoing rows.
func (s *Service) markSuppliers(ctx context.Context, clubID string, rows []BankRowSummary) error {
	links, err := s.loadSupplierLinks(ctx, clubID)
	if err != nil || len(links) == 0 {
		return err
	}
	for i := range rows {
		r := &rows[i]
		if r.DismissedAt != nil {
			continue
		}
		if l := LinkSupplier(r.Amount, r.toAccount, r.Counterpart, r.Description, links); l != nil {
			r.SupplierID, r.SupplierName, r.SupplierAccountCode = l.ID, l.Name, l.AccountCode
		}
	}
	return nil
}
