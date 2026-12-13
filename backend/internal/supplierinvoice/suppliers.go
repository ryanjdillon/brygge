package supplierinvoice

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/brygge-klubb/brygge/internal/accounting"
)

// Supplier is a company the club pays. AccountCode is the expense account
// its invoices book to ("" until set); ParserKey the PDF parser that
// recognises its invoices ("" for none).
type Supplier struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	ParserKey    string `json:"parser_key"`
	AccountCode  string `json:"account_code"`
	AccountName  string `json:"account_name"`
	InvoiceCount int    `json:"invoice_count"`
	// SuggestedAccount is the parser's suggestion for a supplier with no
	// account yet, when the club's chart has it as an active expense
	// account. The treasurer confirms it by saving it as AccountCode;
	// until then nothing books.
	SuggestedAccount string `json:"suggested_account"`
	// BankAccounts are the supplier's creditor account numbers, digits
	// only. An outgoing bank row paid to one of them belongs to the
	// supplier in Tildel (BRY-762).
	BankAccounts []string `json:"bank_accounts"`
	// CounterpartMatch is text that a bank row's counterpart contains
	// (case-blind) when no account number matches; "" for none.
	CounterpartMatch string `json:"counterpart_match"`
}

const supplierSelect = `
	SELECT s.id, s.name, s.parser_key, s.account_code, COALESCE(a.name, ''),
	       (SELECT COUNT(*) FROM supplier_invoices i WHERE i.supplier_id = s.id)::int,
	       s.bank_accounts, s.counterpart_match
	  FROM suppliers s
	  LEFT JOIN accounts a ON a.club_id = s.club_id AND a.code = s.account_code`

func scanSupplier(row pgx.Row) (Supplier, error) {
	var s Supplier
	err := row.Scan(&s.ID, &s.Name, &s.ParserKey, &s.AccountCode, &s.AccountName, &s.InvoiceCount,
		&s.BankAccounts, &s.CounterpartMatch)
	if s.BankAccounts == nil {
		s.BankAccounts = []string{}
	}
	return s, err
}

// ListSuppliers returns the club's suppliers by name.
func ListSuppliers(ctx context.Context, q Querier, clubID string) ([]Supplier, error) {
	rows, err := q.Query(ctx, supplierSelect+` WHERE s.club_id = $1 ORDER BY lower(s.name)`, clubID)
	if err != nil {
		return nil, err
	}
	out := []Supplier{}
	for rows.Next() {
		s, err := scanSupplier(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if err := suggestAccount(ctx, q, clubID, &out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// suggestAccount sets the parser's suggested account on a supplier with
// none, when the club's chart has it as an active expense account.
func suggestAccount(ctx context.Context, q Querier, clubID string, s *Supplier) error {
	if s.AccountCode != "" || s.ParserKey == "" {
		return nil
	}
	for _, p := range Parsers {
		if p.Key() != s.ParserKey || p.SuggestedAccount() == "" {
			continue
		}
		err := checkExpenseAccount(ctx, q, clubID, p.SuggestedAccount())
		if CodeOf(err) == CodeInvalidAccount {
			return nil
		}
		if err != nil {
			return err
		}
		s.SuggestedAccount = p.SuggestedAccount()
	}
	return nil
}

// GetSupplier returns one supplier of the club, or supplier_not_found.
func GetSupplier(ctx context.Context, q Querier, clubID, id string) (Supplier, error) {
	s, err := scanSupplier(q.QueryRow(ctx, supplierSelect+` WHERE s.club_id = $1 AND s.id::text = lower($2)`, clubID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Supplier{}, refuse(CodeSupplierNotFound, "supplier not found")
	}
	if err != nil {
		return Supplier{}, err
	}
	return s, suggestAccount(ctx, q, clubID, &s)
}

// SupplierInput creates or changes a supplier. BankAccounts and
// CounterpartMatch are left as they are on an update when nil, so a client
// that sends only the name and account keeps the link rule.
type SupplierInput struct {
	Name             string    `json:"name"`
	AccountCode      string    `json:"account_code"`
	BankAccounts     *[]string `json:"bank_accounts,omitempty"`
	CounterpartMatch *string   `json:"counterpart_match,omitempty"`
}

// Limits of a supplier's link rule (BRY-762), as the suppliers_link_values
// check has them.
const (
	maxBankAccounts     = 10
	counterpartMatchMin = 3
	counterpartMatchMax = 100
)

func normalizeSupplier(in SupplierInput) (SupplierInput, error) {
	name, err := cleanText(in.Name, nameMax, CodeInvalidName, "the name must be 1 to 100 characters")
	if err != nil {
		return in, err
	}
	if name == "" {
		return in, refuse(CodeInvalidName, "the name must be 1 to 100 characters")
	}
	in.Name = name
	in.AccountCode = strings.TrimSpace(in.AccountCode)
	if in.BankAccounts != nil {
		accts, err := normalizeBankAccounts(*in.BankAccounts)
		if err != nil {
			return in, err
		}
		in.BankAccounts = &accts
	}
	if in.CounterpartMatch != nil {
		m, err := cleanText(*in.CounterpartMatch, counterpartMatchMax, CodeInvalidCounterpartMatch,
			"the name match must be 3 to 100 characters")
		if err != nil {
			return in, err
		}
		if m != "" && len([]rune(m)) < counterpartMatchMin {
			return in, refuse(CodeInvalidCounterpartMatch, "the name match must be 3 to 100 characters")
		}
		in.CounterpartMatch = &m
	}
	return in, nil
}

// normalizeBankAccounts keeps the digits of each account number, drops
// empty entries and repeats, and refuses a number that is not 6 to 34 digits
// or a list of more than ten.
func normalizeBankAccounts(in []string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	for _, raw := range in {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		a := accounting.NormalizeBankAccount(raw)
		if a == "" {
			return nil, refuse(CodeInvalidBankAccount, "an account number must have 6 to 34 digits")
		}
		if !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	if len(out) > maxBankAccounts {
		return nil, refuse(CodeInvalidBankAccount, "a supplier has at most 10 account numbers")
	}
	return out, nil
}

// orEmpty returns the value behind p, or fallback when p is nil.
func orEmpty[T any](p *T, fallback T) T {
	if p == nil {
		return fallback
	}
	return *p
}

// checkExpenseAccount refuses a code that is not an active expense account
// of the club. "" (not set) passes.
func checkExpenseAccount(ctx context.Context, q Querier, clubID, code string) error {
	if code == "" {
		return nil
	}
	var ok bool
	if err := q.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM accounts WHERE club_id = $1 AND code = $2 AND is_active
		                  AND account_type = 'expense'::account_type)`, clubID, code,
	).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return refuse(CodeInvalidAccount, "the account must be an active cost account")
	}
	return nil
}

// CreateSupplier adds a supplier to the club.
func CreateSupplier(ctx context.Context, tx pgx.Tx, clubID string, in SupplierInput) (Supplier, error) {
	return createSupplier(ctx, tx, clubID, in, "")
}

func createSupplier(ctx context.Context, tx pgx.Tx, clubID string, in SupplierInput, parserKey string) (Supplier, error) {
	in, err := normalizeSupplier(in)
	if err != nil {
		return Supplier{}, err
	}
	if err := checkExpenseAccount(ctx, tx, clubID, in.AccountCode); err != nil {
		return Supplier{}, err
	}
	var id string
	err = tx.QueryRow(ctx,
		`INSERT INTO suppliers (club_id, name, parser_key, account_code, bank_accounts, counterpart_match)
		 VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
		clubID, in.Name, parserKey, in.AccountCode,
		orEmpty(in.BankAccounts, []string{}), orEmpty(in.CounterpartMatch, "")).Scan(&id)
	if isUniqueViolation(err, "idx_suppliers_club_name") {
		return Supplier{}, refuse(CodeNameTaken, "the club has a supplier with this name")
	}
	if err != nil {
		return Supplier{}, err
	}
	return GetSupplier(ctx, tx, clubID, id)
}

// UpdateSupplier renames a supplier, sets its expense account, or sets the
// rule that links bank rows to it.
func UpdateSupplier(ctx context.Context, tx pgx.Tx, clubID, id string, in SupplierInput) (before, after Supplier, err error) {
	if before, err = GetSupplier(ctx, tx, clubID, id); err != nil {
		return
	}
	if in, err = normalizeSupplier(in); err != nil {
		return
	}
	if err = checkExpenseAccount(ctx, tx, clubID, in.AccountCode); err != nil {
		return
	}
	_, err = tx.Exec(ctx,
		`UPDATE suppliers SET name = $3, account_code = $4, bank_accounts = $5, counterpart_match = $6,
		        updated_at = now()
		  WHERE club_id = $1 AND id = $2`,
		clubID, before.ID, in.Name, in.AccountCode,
		orEmpty(in.BankAccounts, before.BankAccounts), orEmpty(in.CounterpartMatch, before.CounterpartMatch))
	if isUniqueViolation(err, "idx_suppliers_club_name") {
		err = refuse(CodeNameTaken, "the club has a supplier with this name")
		return
	}
	if err != nil {
		return
	}
	after, err = GetSupplier(ctx, tx, clubID, before.ID)
	return
}

// DeleteSupplier removes a supplier that has no invoices.
func DeleteSupplier(ctx context.Context, tx pgx.Tx, clubID, id string) (Supplier, error) {
	s, err := GetSupplier(ctx, tx, clubID, id)
	if err != nil {
		return Supplier{}, err
	}
	if s.InvoiceCount > 0 {
		return Supplier{}, refuse(CodeSupplierHasRecord, "the supplier has invoices")
	}
	_, err = tx.Exec(ctx, `DELETE FROM suppliers WHERE club_id = $1 AND id = $2`, clubID, s.ID)
	if isFKViolation(err) {
		return Supplier{}, refuse(CodeSupplierHasRecord, "the supplier has invoices")
	}
	return s, err
}

// supplierForParser returns the club's supplier for a parser, and creates
// it with the parser's name the first time. Its expense account stays
// unset: the treasurer confirms the parser's suggestion (SuggestedAccount)
// once, so nothing books to an account no person chose.
func supplierForParser(ctx context.Context, tx pgx.Tx, clubID string, p Parser) (string, error) {
	var id string
	err := tx.QueryRow(ctx, `SELECT id FROM suppliers WHERE club_id = $1 AND parser_key = $2`, clubID, p.Key()).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	// A supplier the treasurer already added by the same name gets the
	// parser key instead of a second row.
	err = tx.QueryRow(ctx,
		`UPDATE suppliers SET parser_key = $3, updated_at = now()
		  WHERE club_id = $1 AND lower(name) = lower($2) AND parser_key = '' RETURNING id`,
		clubID, p.Name(), p.Key()).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	s, err := createSupplier(ctx, tx, clubID, SupplierInput{Name: p.Name()}, p.Key())
	return s.ID, err
}
