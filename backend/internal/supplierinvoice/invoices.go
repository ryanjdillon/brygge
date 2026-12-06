package supplierinvoice

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/brygge-klubb/brygge/internal/accounting"
)

// Invoice is a supplier invoice as the API shows it. Status and Missing are
// derived on read.
type Invoice struct {
	ID            string   `json:"id"`
	SupplierID    *string  `json:"supplier_id"`
	SupplierName  string   `json:"supplier_name"`
	InvoiceNumber string   `json:"invoice_number"`
	InvoiceDate   *string  `json:"invoice_date"`
	DueDate       *string  `json:"due_date"`
	PeriodFrom    *string  `json:"period_from"`
	PeriodTo      *string  `json:"period_to"`
	Amount        *float64 `json:"amount"`
	KID           string   `json:"kid"`
	KWh           *float64 `json:"kwh"`
	PDFFilename   string   `json:"pdf_filename"`
	PDFSize       int64    `json:"pdf_size"`
	ParseSource   string   `json:"parse_source"`
	// ParseError says why the PDF's text could not be read ("" when it
	// was): no_text, timeout or failed.
	ParseError     string   `json:"parse_error"`
	ParserKey      string   `json:"parser_key"`
	Status         string   `json:"status"`
	Missing        []string `json:"missing"`
	JournalEntryID *string  `json:"journal_entry_id"`
	EntryNumber    *int     `json:"entry_number"`
	BankRowID      *string  `json:"bank_row_id"`
	BankRowDate    *string  `json:"bank_row_date"`
	// PowerRoundID is the power billing round that counts the invoice as
	// cost and kWh (BRY-737), if any.
	PowerRoundID *string `json:"power_round_id"`
	CreatedAt    string  `json:"created_at"`

	pdfKey string
}

// PDFKey is the object store key of the invoice's PDF.
func (i Invoice) PDFKey() string { return i.pdfKey }

// statusSQL derives an invoice's status (alias si, its posted bilag je).
func statusSQL() string {
	return `CASE
	   WHEN je.status = 'posted' THEN '` + StatusBooked + `'
	   WHEN si.supplier_id IS NULL OR si.invoice_number = '' OR si.invoice_date IS NULL
	        OR si.due_date IS NULL OR si.amount IS NULL THEN '` + StatusIncomplete + `'
	   WHEN ` + accounting.ReferenceDateSQL("si.club_id", "si.invoice_date") + ` THEN '` + StatusReference + `'
	   ELSE '` + StatusUnmatched + `' END`
}

func invoiceSelect() string {
	return `
	SELECT si.id, si.supplier_id, COALESCE(s.name, ''), si.invoice_number, si.invoice_date, si.due_date,
	       si.period_from, si.period_to, si.amount::float8, si.kid, si.kwh::float8,
	       si.pdf_filename, si.pdf_size, si.parse_source, si.parse_error, si.parser_key, ` + statusSQL() + `,
	       CASE WHEN je.status = 'posted' THEN je.id END, CASE WHEN je.status = 'posted' THEN je.entry_number END,
	       CASE WHEN je.status = 'posted' THEN si.bank_import_row_id END,
	       CASE WHEN je.status = 'posted' THEN bir.row_date END,
	       (SELECT p.round_id FROM power_billing_round_supplier_invoices p WHERE p.invoice_id = si.id),
	       si.created_at, si.pdf_key
	  FROM supplier_invoices si
	  LEFT JOIN suppliers s ON s.id = si.supplier_id
	  LEFT JOIN journal_entries je ON je.id = si.journal_entry_id
	  LEFT JOIN bank_import_rows bir ON bir.id = si.bank_import_row_id`
}

func scanInvoice(row pgx.Row) (Invoice, error) {
	var (
		i                                   Invoice
		invDate, due, from, to, bankRowDate *time.Time
		created                             time.Time
	)
	if err := row.Scan(&i.ID, &i.SupplierID, &i.SupplierName, &i.InvoiceNumber, &invDate, &due, &from, &to,
		&i.Amount, &i.KID, &i.KWh, &i.PDFFilename, &i.PDFSize, &i.ParseSource, &i.ParseError, &i.ParserKey, &i.Status,
		&i.JournalEntryID, &i.EntryNumber, &i.BankRowID, &bankRowDate, &i.PowerRoundID, &created, &i.pdfKey); err != nil {
		return Invoice{}, err
	}
	i.InvoiceDate, i.DueDate = formatDatePtr(invDate), formatDatePtr(due)
	i.PeriodFrom, i.PeriodTo = formatDatePtr(from), formatDatePtr(to)
	i.BankRowDate = formatDatePtr(bankRowDate)
	i.CreatedAt = created.UTC().Format(time.RFC3339)
	i.Missing = missing(i)
	return i, nil
}

// missing lists the fields a booking needs that the invoice lacks.
func missing(i Invoice) []string {
	out := []string{}
	if i.SupplierID == nil {
		out = append(out, "supplier")
	}
	if i.InvoiceNumber == "" {
		out = append(out, "invoice_number")
	}
	if i.InvoiceDate == nil {
		out = append(out, "invoice_date")
	}
	if i.DueDate == nil {
		out = append(out, "due_date")
	}
	if i.Amount == nil {
		out = append(out, "amount")
	}
	return out
}

// ListFilter narrows ListInvoices. Empty fields do not filter.
type ListFilter struct {
	Status     string
	SupplierID string
	Year       int
}

// ListInvoices returns the club's invoices, newest invoice date first
// (invoices without a date first, as they need entry).
func ListInvoices(ctx context.Context, q Querier, clubID string, f ListFilter) ([]Invoice, error) {
	// The derived status is filtered in the WHERE clause.
	q2, args := listSQL(clubID, f)
	rows, err := q.Query(ctx, q2, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Invoice{}
	for rows.Next() {
		i, err := scanInvoice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

func listSQL(clubID string, f ListFilter) (string, []any) {
	where := ` WHERE si.club_id = $1`
	args := []any{clubID}
	if f.Status != "" {
		args = append(args, f.Status)
		where += ` AND ` + statusSQL() + ` = $` + itoa(len(args))
	}
	if f.SupplierID != "" {
		args = append(args, f.SupplierID)
		where += ` AND si.supplier_id::text = lower($` + itoa(len(args)) + `)`
	}
	if f.Year != 0 {
		args = append(args, f.Year)
		where += ` AND EXTRACT(YEAR FROM COALESCE(si.invoice_date, si.created_at::date)) = $` + itoa(len(args))
	}
	return invoiceSelect() + where + ` ORDER BY si.invoice_date DESC NULLS FIRST, si.created_at DESC`, args
}

func itoa(n int) string { return strconv.Itoa(n) }

// GetInvoice returns one invoice of the club, or not_found.
func GetInvoice(ctx context.Context, q Querier, clubID, id string) (Invoice, error) {
	i, err := scanInvoice(q.QueryRow(ctx, invoiceSelect()+` WHERE si.club_id = $1 AND si.id::text = lower($2)`, clubID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Invoice{}, refuse(CodeNotFound, "supplier invoice not found")
	}
	return i, err
}

// lockInvoice locks the invoice row and returns it.
func lockInvoice(ctx context.Context, tx pgx.Tx, clubID, id string) (Invoice, error) {
	var got string
	err := tx.QueryRow(ctx,
		`SELECT id FROM supplier_invoices WHERE club_id = $1 AND id::text = lower($2) FOR UPDATE`, clubID, id).Scan(&got)
	if errors.Is(err, pgx.ErrNoRows) {
		return Invoice{}, refuse(CodeNotFound, "supplier invoice not found")
	}
	if err != nil {
		return Invoice{}, err
	}
	return GetInvoice(ctx, tx, clubID, got)
}

// existingByNumber returns the invoice with the supplier's number, if any.
func existingByNumber(ctx context.Context, q Querier, clubID, supplierID, number, exceptID string) (string, error) {
	var id string
	err := q.QueryRow(ctx,
		`SELECT id FROM supplier_invoices
		  WHERE club_id = $1 AND supplier_id = $2 AND lower(invoice_number) = lower($3) AND id::text <> $4`,
		clubID, supplierID, number, exceptID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// ExistingByPDF returns the club's invoice stored from the same file (by
// SHA-256), or "".
func ExistingByPDF(ctx context.Context, q Querier, clubID, sha string) (string, error) {
	var id string
	err := q.QueryRow(ctx, `SELECT id FROM supplier_invoices WHERE club_id = $1 AND pdf_sha256 = $2`, clubID, sha).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func duplicate(code, msg, existing string) error {
	return &Error{Code: code, Message: msg, ExistingID: existing}
}

// NewInvoice is an uploaded PDF, already in the object store. Text is its
// text layer ("" when it has none); ParseError says why it has none.
type NewInvoice struct {
	ParseError  string
	PDFKey      string
	PDFFilename string
	PDFSize     int64
	PDFSHA256   string
	Text        string
	CreatedBy   string
}

// CreateInvoice stores an uploaded invoice. A parser that recognises the
// text fills the fields it finds; the rest wait for manual entry. The same
// file, or the same supplier's invoice number, is refused as a duplicate
// (duplicate_pdf, duplicate_number) with the stored invoice's id.
func CreateInvoice(ctx context.Context, tx pgx.Tx, clubID string, in NewInvoice) (Invoice, error) {
	if id, err := ExistingByPDF(ctx, tx, clubID, in.PDFSHA256); err != nil {
		return Invoice{}, err
	} else if id != "" {
		return Invoice{}, duplicate(CodeDuplicatePDF, "this PDF is stored already", id)
	}
	var (
		supplierID *string
		f          Fields
		source     = SourceManual
		parserKey  string
	)
	if p := detect(in.Text); p != nil {
		id, err := supplierForParser(ctx, tx, clubID, p)
		if err != nil {
			return Invoice{}, err
		}
		supplierID, parserKey = &id, p.Key()
		f = sanitizeFields(p.Parse(in.Text))
		source = SourceParsed
		if f.InvoiceNumber != "" {
			dup, err := existingByNumber(ctx, tx, clubID, id, f.InvoiceNumber, "")
			if err != nil {
				return Invoice{}, err
			}
			if dup != "" {
				return Invoice{}, duplicate(CodeDuplicateNumber, "the supplier's invoice number is stored already", dup)
			}
		}
	}
	var creator *string
	if in.CreatedBy != "" {
		creator = &in.CreatedBy
	}
	var id string
	err := tx.QueryRow(ctx,
		`INSERT INTO supplier_invoices (club_id, supplier_id, invoice_number, invoice_date, due_date, period_from,
		                                period_to, amount, kid, kwh, pdf_key, pdf_filename, pdf_size, pdf_sha256,
		                                parse_source, parser_key, created_by, parse_error)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18) RETURNING id`,
		clubID, supplierID, f.InvoiceNumber, f.InvoiceDate, f.DueDate, f.PeriodFrom, f.PeriodTo, f.Amount, f.KID,
		f.KWh, in.PDFKey, in.PDFFilename, in.PDFSize, in.PDFSHA256, source, parserKey, creator, in.ParseError,
	).Scan(&id)
	switch {
	case isUniqueViolation(err, "idx_supplier_invoices_pdf"):
		return Invoice{}, duplicate(CodeDuplicatePDF, "this PDF is stored already", "")
	case isUniqueViolation(err, "idx_supplier_invoices_number"):
		return Invoice{}, duplicate(CodeDuplicateNumber, "the supplier's invoice number is stored already", "")
	case err != nil:
		return Invoice{}, err
	}
	return GetInvoice(ctx, tx, clubID, id)
}

// sanitizeFields drops a parsed value the table would refuse, so a parser
// that misread one field still stores the others.
func sanitizeFields(f Fields) Fields {
	if n, err := cleanText(f.InvoiceNumber, numberMax, CodeInvalidNumber, ""); err != nil {
		f.InvoiceNumber = ""
	} else {
		f.InvoiceNumber = n
	}
	if k, err := NormalizeKID(f.KID); err != nil {
		f.KID = ""
	} else {
		f.KID = k
	}
	if f.Amount != nil && (*f.Amount <= 0 || *f.Amount > MaxAmount) {
		f.Amount = nil
	}
	if f.Amount != nil {
		a := roundTo(*f.Amount, 2)
		f.Amount = &a
	}
	if f.KWh != nil && (*f.KWh <= 0 || *f.KWh > MaxKWh) {
		f.KWh = nil
	}
	if f.PeriodFrom != nil && f.PeriodTo != nil && f.PeriodTo.Before(*f.PeriodFrom) {
		f.PeriodFrom, f.PeriodTo = nil, nil
	}
	return f
}

// InvoiceInput is the manual entry of an invoice's fields. It replaces
// them all; an empty date or a nil number clears the field.
type InvoiceInput struct {
	SupplierID    string   `json:"supplier_id"`
	InvoiceNumber string   `json:"invoice_number"`
	InvoiceDate   string   `json:"invoice_date"`
	DueDate       string   `json:"due_date"`
	PeriodFrom    string   `json:"period_from"`
	PeriodTo      string   `json:"period_to"`
	Amount        *float64 `json:"amount"`
	KID           string   `json:"kid"`
	KWh           *float64 `json:"kwh"`
}

func optDate(s string) (*time.Time, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	d, err := ParseDate(s)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// UpdateInvoice sets an unbooked invoice's fields by hand. The source
// becomes manual. A booked invoice is refused (invoice_booked).
func UpdateInvoice(ctx context.Context, tx pgx.Tx, clubID, id string, in InvoiceInput) (before, after Invoice, err error) {
	if before, err = lockInvoice(ctx, tx, clubID, id); err != nil {
		return
	}
	if before.Status == StatusBooked {
		err = refuse(CodeInvoiceBooked, "the invoice is booked; it cannot change")
		return
	}
	var supplierID *string
	if strings.TrimSpace(in.SupplierID) != "" {
		var s Supplier
		if s, err = GetSupplier(ctx, tx, clubID, in.SupplierID); err != nil {
			return
		}
		supplierID = &s.ID
	}
	number, err := cleanText(in.InvoiceNumber, numberMax, CodeInvalidNumber, "the invoice number is at most 40 characters")
	if err != nil {
		return
	}
	kid, err := NormalizeKID(in.KID)
	if err != nil {
		return
	}
	invDate, due, from, to, err := inputDates(in)
	if err != nil {
		return
	}
	amount, err := checkAmount(in.Amount)
	if err != nil {
		return
	}
	kwh, err := checkKWh(in.KWh)
	if err != nil {
		return
	}
	if err = refuseCountedChange(before, amount, kwh, from, to); err != nil {
		return
	}
	if supplierID != nil && number != "" {
		var dup string
		if dup, err = existingByNumber(ctx, tx, clubID, *supplierID, number, before.ID); err != nil {
			return
		}
		if dup != "" {
			err = duplicate(CodeDuplicateNumber, "the supplier's invoice number is stored already", dup)
			return
		}
	}
	_, err = tx.Exec(ctx,
		`UPDATE supplier_invoices
		    SET supplier_id = $3, invoice_number = $4, invoice_date = $5, due_date = $6, period_from = $7,
		        period_to = $8, amount = $9, kid = $10, kwh = $11, parse_source = 'manual', updated_at = now()
		  WHERE club_id = $1 AND id = $2`,
		clubID, before.ID, supplierID, number, invDate, due, from, to, amount, kid, kwh)
	if isUniqueViolation(err, "idx_supplier_invoices_number") {
		err = duplicate(CodeDuplicateNumber, "the supplier's invoice number is stored already", "")
		return
	}
	if err != nil {
		return
	}
	after, err = GetInvoice(ctx, tx, clubID, before.ID)
	return
}

// inputDates parses the input's four dates and checks the period.
func inputDates(in InvoiceInput) (invDate, due, from, to *time.Time, err error) {
	for _, d := range []struct {
		s   string
		dst **time.Time
	}{{in.InvoiceDate, &invDate}, {in.DueDate, &due}, {in.PeriodFrom, &from}, {in.PeriodTo, &to}} {
		if *d.dst, err = optDate(d.s); err != nil {
			return
		}
	}
	if (from == nil) != (to == nil) || (from != nil && to.Before(*from)) {
		err = refuse(CodeInvalidPeriod, "the period needs a start and an end, the end on or after the start")
	}
	return
}

func checkAmount(v *float64) (*float64, error) {
	if v == nil {
		return nil, nil
	}
	if math.IsNaN(*v) || math.IsInf(*v, 0) || *v <= 0 || *v > MaxAmount {
		return nil, refuse(CodeInvalidAmount, "the amount must be above 0")
	}
	r := roundTo(*v, 2)
	return &r, nil
}

func checkKWh(v *float64) (*float64, error) {
	if v == nil {
		return nil, nil
	}
	if math.IsNaN(*v) || math.IsInf(*v, 0) || *v <= 0 || *v > MaxKWh {
		return nil, refuse(CodeInvalidKWh, "the kWh must be above 0")
	}
	r := roundTo(*v, 3)
	return &r, nil
}

// DeleteInvoice removes an unbooked invoice and returns it, so the caller
// can remove its PDF from the object store.
func DeleteInvoice(ctx context.Context, tx pgx.Tx, clubID, id string) (Invoice, error) {
	i, err := lockInvoice(ctx, tx, clubID, id)
	if err != nil {
		return Invoice{}, err
	}
	if i.Status == StatusBooked {
		return Invoice{}, refuse(CodeInvoiceBooked, "the invoice is booked; it cannot be deleted")
	}
	if i.PowerRoundID != nil {
		return Invoice{}, refuse(CodeInvoiceCounted, "a power billing round counts the invoice")
	}
	_, err = tx.Exec(ctx, `DELETE FROM supplier_invoices WHERE club_id = $1 AND id = $2`, clubID, i.ID)
	return i, err
}

func sameFloat(a, b *float64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return math.Abs(*a-*b) < 0.0005
}

func sameDate(a *string, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == b.Format(DateLayout)
}

// refuseCountedChange refuses a change to the amount, kWh or usage period
// of an invoice a power billing round counts (BRY-737): the round stored
// them when it was ticked, and its price per kWh rests on them.
func refuseCountedChange(before Invoice, amount, kwh *float64, from, to *time.Time) error {
	if before.PowerRoundID == nil {
		return nil
	}
	if sameFloat(before.Amount, amount) && sameFloat(before.KWh, kwh) &&
		sameDate(before.PeriodFrom, from) && sameDate(before.PeriodTo, to) {
		return nil
	}
	return refuse(CodeInvoiceCounted, "a power billing round counts the invoice; untick it there first")
}
