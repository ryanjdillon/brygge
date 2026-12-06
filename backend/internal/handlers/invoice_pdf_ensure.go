package handlers

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/jackc/pgx/v5"

	"github.com/brygge-klubb/brygge/internal/finance"
)

// ensureInvoicePDF returns a faktura's stored PDF, rendering and storing it
// first when there is none. Every faktura is rendered here after it is
// committed (the single form at once, a bulk draft on its first preview or
// send), never under the numbering lock. The delivery of a refund's credit
// note and "Ny faktura" after a refund use it too.
func (h *InvoiceHandler) ensureInvoicePDF(ctx context.Context, clubID, invoiceID string, club *clubInvoiceFields) ([]byte, int, float64, error) {
	pdf, number, total, err := h.storedInvoicePDF(ctx, clubID, invoiceID)
	if err != nil || pdf != nil {
		return pdf, number, total, err
	}
	st, err := h.loadStoredInvoicePDF(ctx, clubID, invoiceID, club)
	if err != nil {
		return nil, 0, 0, err
	}
	// A Brygge PDF must not stand in for an imported faktura's original
	// (BRY-396).
	if st.imported {
		return nil, 0, 0, errImportedNoPDF
	}
	pdf, err = finance.GeneratePDF(ctx, st.inv)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("rendering document: %w", err)
	}
	// Only a faktura that still has no PDF takes this one: when two requests
	// render at once, the first stored PDF is the faktura's, and the other
	// returns it.
	tag, err := h.db.Exec(ctx,
		`UPDATE invoices SET pdf_data = $3
		  WHERE id = $1 AND club_id = $2 AND pdf_data IS NULL AND COALESCE(s3_key, '') = ''`,
		invoiceID, clubID, pdf)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("storing document PDF: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return h.storedInvoicePDF(ctx, clubID, invoiceID)
	}
	h.uploadInvoicePDFToS3(ctx, invoiceID, clubID, pdf)
	return pdf, number, math.Round(total*100) / 100, nil
}

// storedInvoicePDF reads a faktura's stored PDF (nil when it has none), its
// number and its total.
func (h *InvoiceHandler) storedInvoicePDF(ctx context.Context, clubID, invoiceID string) ([]byte, int, float64, error) {
	var s3Key string
	var stored []byte
	var number int
	var total float64
	err := h.db.QueryRow(ctx,
		`SELECT COALESCE(s3_key, ''), pdf_data, invoice_number, total_amount FROM invoices WHERE id = $1 AND club_id = $2`,
		invoiceID, clubID,
	).Scan(&s3Key, &stored, &number, &total)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, 0, 0, errInvoiceNotFound
	}
	if err != nil {
		return nil, 0, 0, fmt.Errorf("loading document: %w", err)
	}
	pdf, _ := h.fetchInvoicePDFBytes(ctx, s3Key, stored)
	return pdf, number, math.Round(total*100) / 100, nil
}

// errImportedNoPDF: an imported faktura without its original PDF gets no
// Brygge one.
var errImportedNoPDF = errors.New("imported faktura has no stored PDF")

// invoicePDF returns the faktura's PDF for preview, send, resend and
// reminders: the stored one, else one rendered and stored now
// (ensureInvoicePDF). A faktura is never sent without its PDF.
func (h *InvoiceHandler) invoicePDF(ctx context.Context, clubID, invoiceID, s3Key string, stored []byte) ([]byte, error) {
	if pdf, _ := h.fetchInvoicePDFBytes(ctx, s3Key, stored); pdf != nil {
		return pdf, nil
	}
	club, err := loadClubInvoiceFields(ctx, h.db, clubID)
	if err != nil {
		return nil, fmt.Errorf("loading club: %w", err)
	}
	pdf, _, _, err := h.ensureInvoicePDF(ctx, clubID, invoiceID, club)
	if err != nil {
		h.log.Error().Err(err).Str("invoice_id", invoiceID).Msg("render invoice PDF")
		return nil, err
	}
	return pdf, nil
}
