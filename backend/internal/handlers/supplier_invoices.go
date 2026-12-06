package handlers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"

	"github.com/brygge-klubb/brygge/internal/audit"
	"github.com/brygge-klubb/brygge/internal/auth"
	"github.com/brygge-klubb/brygge/internal/middleware"
	"github.com/brygge-klubb/brygge/internal/storage"
	"github.com/brygge-klubb/brygge/internal/supplierinvoice"
)

// Upload limits of POST /accounting/supplier-invoices/upload. A file is at
// most a voucher's size; a request holds at most maxSupplierUploadFiles
// files and maxSupplierUploadBytes in all. The SPA sends a large batch in
// several requests.
const (
	maxSupplierPDFBytes     = 10 << 20
	maxSupplierUploadFiles  = 20
	maxSupplierUploadBytes  = 60 << 20
	supplierUploadMemoryCap = 16 << 20
)

// supplierInvoiceStore is the part of the object store supplier invoices
// use; *storage.Client implements it, tests substitute an in-memory one.
type supplierInvoiceStore interface {
	attachmentStore
	Get(ctx context.Context, key string) ([]byte, error)
}

// SupplierInvoiceHandler is the treasurer's API for the invoices the club
// pays (BRY-730): upload the PDFs, enter missing fields, keep the club's
// suppliers. The rules live in internal/supplierinvoice; this handler
// decodes, stores the PDFs, runs each write in one transaction and audits
// it.
type SupplierInvoiceHandler struct {
	db    *pgxpool.Pool
	s3    supplierInvoiceStore // nil when no object store was given
	audit *audit.Service
	log   zerolog.Logger
}

func NewSupplierInvoiceHandler(db *pgxpool.Pool, s3 *storage.Client, auditSvc *audit.Service, log zerolog.Logger) *SupplierInvoiceHandler {
	h := &SupplierInvoiceHandler{db: db, audit: auditSvc, log: log.With().Str("handler", "supplier_invoices").Logger()}
	if s3 != nil {
		h.s3 = s3
	}
	return h
}

// MountRoutes registers /supplier-invoices and /suppliers under the
// accounting router, which already admits every accounting reader.
// moneyGate (treasurer or admin, fresh TOTP) wraps every write: an upload
// creates records a booking acts on, and a supplier's account decides where
// its invoices book.
func (h *SupplierInvoiceHandler) MountRoutes(r chi.Router, moneyGate ...func(http.Handler) http.Handler) {
	r.Route("/supplier-invoices", func(r chi.Router) {
		r.Get("/", h.HandleList)
		r.With(moneyGate...).Post("/upload", h.HandleUpload)
		r.Get("/{invoiceID}", h.HandleGet)
		r.Get("/{invoiceID}/pdf", h.HandleGetPDF)
		r.With(moneyGate...).Put("/{invoiceID}", h.HandleUpdate)
		r.With(moneyGate...).Delete("/{invoiceID}", h.HandleDelete)
	})
	r.Route("/suppliers", func(r chi.Router) {
		r.Get("/", h.HandleListSuppliers)
		r.With(moneyGate...).Post("/", h.HandleCreateSupplier)
		r.With(moneyGate...).Put("/{supplierID}", h.HandleUpdateSupplier)
		r.With(moneyGate...).Delete("/{supplierID}", h.HandleDeleteSupplier)
	})
}

const (
	supplierInvoiceResource = "supplier_invoice"
	supplierResource        = "supplier"
)

func (h *SupplierInvoiceHandler) claims(w http.ResponseWriter, r *http.Request) (*auth.Claims, bool) {
	claims := middleware.GetClaims(r.Context())
	if claims == nil {
		Error(w, http.StatusUnauthorized, "authentication required")
		return nil, false
	}
	return claims, true
}

func (h *SupplierInvoiceHandler) inTx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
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

func (h *SupplierInvoiceHandler) logAudit(r *http.Request, claims *auth.Claims, action, resource, id string, details map[string]any) {
	if h.audit == nil {
		return
	}
	h.audit.LogAction(r.Context(), claims.ClubID, claims.UserID, r.RemoteAddr, action, resource, id, details)
}

// supplierInvoiceStatus maps a refusal code to its HTTP status; the rest
// are 400.
var supplierInvoiceStatus = map[string]int{
	supplierinvoice.CodeNotFound:          http.StatusNotFound,
	supplierinvoice.CodeSupplierNotFound:  http.StatusNotFound,
	supplierinvoice.CodeNameTaken:         http.StatusConflict,
	supplierinvoice.CodeDuplicateNumber:   http.StatusConflict,
	supplierinvoice.CodeDuplicatePDF:      http.StatusConflict,
	supplierinvoice.CodeInvoiceBooked:     http.StatusConflict,
	supplierinvoice.CodeSupplierHasRecord: http.StatusConflict,
}

// fail answers a failed request and reports whether it did: a refusal with
// its code (and the existing invoice of a duplicate), anything else as a
// logged 500.
func (h *SupplierInvoiceHandler) fail(w http.ResponseWriter, err error, what string) bool {
	if err == nil {
		return false
	}
	var refused *supplierinvoice.Error
	if errors.As(err, &refused) {
		status, ok := supplierInvoiceStatus[refused.Code]
		if !ok {
			status = http.StatusBadRequest
		}
		body := map[string]any{"error": refused.Message, "code": refused.Code}
		if refused.ExistingID != "" {
			body["existing_id"] = refused.ExistingID
		}
		JSON(w, status, body)
		return true
	}
	h.log.Error().Err(err).Str("op", what).Msg("supplier invoices: request failed")
	Error(w, http.StatusInternalServerError, "internal error")
	return true
}

func (h *SupplierInvoiceHandler) storeReady(w http.ResponseWriter) bool {
	if h.s3 == nil || !h.s3.IsConfigured() {
		Error(w, http.StatusServiceUnavailable, "object storage not configured")
		return false
	}
	return true
}

// Invoices ----------------------------------------------------------------------

func (h *SupplierInvoiceHandler) HandleList(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	f := supplierinvoice.ListFilter{
		Status:     r.URL.Query().Get("status"),
		SupplierID: r.URL.Query().Get("supplier_id"),
	}
	if y := r.URL.Query().Get("year"); y != "" {
		n, err := strconv.Atoi(y)
		if err != nil || n < 1900 || n > 2200 {
			Error(w, http.StatusBadRequest, "year must be a year")
			return
		}
		f.Year = n
	}
	switch f.Status {
	case "", supplierinvoice.StatusIncomplete, supplierinvoice.StatusUnmatched,
		supplierinvoice.StatusReference, supplierinvoice.StatusBooked:
	default:
		Error(w, http.StatusBadRequest, "unknown status")
		return
	}
	items, err := supplierinvoice.ListInvoices(r.Context(), h.db, claims.ClubID, f)
	if h.fail(w, err, "list invoices") {
		return
	}
	JSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *SupplierInvoiceHandler) HandleGet(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	inv, err := supplierinvoice.GetInvoice(r.Context(), h.db, claims.ClubID, chi.URLParam(r, "invoiceID"))
	if h.fail(w, err, "get invoice") {
		return
	}
	JSON(w, http.StatusOK, inv)
}

// supplierInvoicePrefix is the folder every supplier invoice PDF of the
// club is stored under. An upload adds "<uuid>-<filename>", so an object is
// never overwritten.
func supplierInvoicePrefix(clubID string) string {
	return fmt.Sprintf("clubs/%s/supplier-invoices/", clubID)
}

// HandleGetPDF answers a short-lived link to the invoice's PDF.
func (h *SupplierInvoiceHandler) HandleGetPDF(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok || !h.storeReady(w) {
		return
	}
	inv, err := supplierinvoice.GetInvoice(r.Context(), h.db, claims.ClubID, chi.URLParam(r, "invoiceID"))
	if h.fail(w, err, "get invoice pdf") {
		return
	}
	key := inv.PDFKey()
	if !strings.HasPrefix(key, supplierInvoicePrefix(claims.ClubID)) {
		h.log.Warn().Str("invoice_id", inv.ID).Msg("supplier invoice key outside the club's folder; not served")
		Error(w, http.StatusNotFound, "no pdf")
		return
	}
	params := url.Values{}
	params.Set("response-content-type", "application/pdf")
	params.Set("response-content-disposition", fmt.Sprintf("inline; filename=%q", inv.PDFFilename))
	signed, err := h.s3.PresignedURLWithParams(r.Context(), key, time.Hour, params)
	if err != nil || signed == "" {
		h.log.Error().Err(err).Str("invoice_id", inv.ID).Msg("failed to presign supplier invoice URL")
		Error(w, http.StatusInternalServerError, "failed to generate download URL")
		return
	}
	JSON(w, http.StatusOK, map[string]string{"url": signed})
}

// uploadResult is one file's outcome in a batch upload.
type uploadResult struct {
	Filename   string                   `json:"filename"`
	Status     string                   `json:"status"` // created | duplicate | refused
	Code       string                   `json:"code,omitempty"`
	Error      string                   `json:"error,omitempty"`
	ExistingID string                   `json:"existing_id,omitempty"`
	Invoice    *supplierinvoice.Invoice `json:"invoice,omitempty"`
}

// HandleUpload stores a batch of invoice PDFs (multipart field "files").
// Each file is handled on its own: a refused or duplicate file does not
// stop the others. Duplicates (the same file, or the same supplier's
// invoice number) are reported and not stored twice.
func (h *SupplierInvoiceHandler) HandleUpload(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok || !h.storeReady(w) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxSupplierUploadBytes)
	if err := r.ParseMultipartForm(supplierUploadMemoryCap); err != nil { // #nosec G120 -- body capped by MaxBytesReader above
		JSON(w, http.StatusBadRequest, map[string]string{
			"error": "the upload is too large or not a multipart form", "code": "upload_too_large",
		})
		return
	}
	defer func() { _ = r.MultipartForm.RemoveAll() }()
	files := r.MultipartForm.File["files"]
	if len(files) == 0 {
		JSON(w, http.StatusBadRequest, map[string]string{"error": "no files", "code": "no_files"})
		return
	}
	if len(files) > maxSupplierUploadFiles {
		JSON(w, http.StatusBadRequest, map[string]string{
			"error": fmt.Sprintf("at most %d files per upload", maxSupplierUploadFiles), "code": "too_many_files",
		})
		return
	}
	results := make([]uploadResult, 0, len(files))
	for _, fh := range files {
		results = append(results, h.uploadOne(r, claims, fh))
	}
	JSON(w, http.StatusOK, map[string]any{"results": results})
}

func refusedUpload(name, code, msg string) uploadResult {
	return uploadResult{Filename: name, Status: "refused", Code: code, Error: msg}
}

func (h *SupplierInvoiceHandler) uploadOne(r *http.Request, claims *auth.Claims, fh *multipart.FileHeader) uploadResult {
	ctx := r.Context()
	name := voucherFilename(fh.Filename, "application/pdf")
	if fh.Size <= 0 || fh.Size > maxSupplierPDFBytes {
		return refusedUpload(name, "file_too_large", "a PDF is at most 10 MB")
	}
	f, err := fh.Open()
	if err != nil {
		return refusedUpload(name, "unreadable", "the file could not be read")
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSupplierPDFBytes+1))
	if err != nil || int64(len(data)) > maxSupplierPDFBytes {
		return refusedUpload(name, "file_too_large", "a PDF is at most 10 MB")
	}
	if _, ok := verifyVoucherType(bytes.NewReader(data), "application/pdf"); !ok {
		return refusedUpload(name, "not_pdf", "only PDF files are accepted")
	}
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	if id, err := supplierinvoice.ExistingByPDF(ctx, h.db, claims.ClubID, sha); err != nil {
		h.log.Error().Err(err).Msg("supplier invoice upload: duplicate check")
		return refusedUpload(name, "internal", "internal error")
	} else if id != "" {
		return uploadResult{Filename: name, Status: "duplicate", Code: supplierinvoice.CodeDuplicatePDF, ExistingID: id}
	}

	text := h.extractText(data)

	key := supplierInvoicePrefix(claims.ClubID) + uuid.NewString() + "-" + name
	if err := h.s3.Upload(ctx, key, bytes.NewReader(data), int64(len(data)), "application/pdf"); err != nil {
		h.log.Error().Err(err).Str("s3_key", key).Msg("supplier invoice upload failed")
		return refusedUpload(name, "upload_failed", "the PDF could not be stored")
	}
	var inv supplierinvoice.Invoice
	err = h.inTx(ctx, func(ctx context.Context, tx pgx.Tx) (err error) {
		inv, err = supplierinvoice.CreateInvoice(ctx, tx, claims.ClubID, supplierinvoice.NewInvoice{
			PDFKey: key, PDFFilename: name, PDFSize: int64(len(data)), PDFSHA256: sha, Text: text,
			CreatedBy: claims.UserID,
		})
		return err
	})
	if err != nil {
		h.removeObject(ctx, key)
		var refused *supplierinvoice.Error
		if errors.As(err, &refused) {
			status := "refused"
			if refused.Code == supplierinvoice.CodeDuplicatePDF || refused.Code == supplierinvoice.CodeDuplicateNumber {
				status = "duplicate"
			}
			return uploadResult{Filename: name, Status: status, Code: refused.Code, Error: refused.Message, ExistingID: refused.ExistingID}
		}
		h.log.Error().Err(err).Msg("supplier invoice upload: store record")
		return refusedUpload(name, "internal", "internal error")
	}
	h.logAudit(r, claims, audit.ActionSupplierInvoiceUploaded, supplierInvoiceResource, inv.ID, map[string]any{
		"filename": name, "size": len(data), "parse_source": inv.ParseSource, "parser_key": inv.ParserKey,
		"supplier_id": inv.SupplierID, "invoice_number": inv.InvoiceNumber, "amount": inv.Amount,
	})
	return uploadResult{Filename: name, Status: "created", Invoice: &inv}
}

// extractText returns the PDF's text layer for the parsers, or "" when it
// has none (BRY-731 adds the reader).
func (h *SupplierInvoiceHandler) extractText(_ []byte) string { return "" }

// removeObject deletes an object nothing links to, logging a failure.
func (h *SupplierInvoiceHandler) removeObject(ctx context.Context, key string) {
	delCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := h.s3.Delete(delCtx, key); err != nil {
		h.log.Warn().Err(err).Str("s3_key", key).Msg("failed to remove unlinked supplier invoice upload")
	}
}

func invoiceAuditFields(i supplierinvoice.Invoice) map[string]any {
	return map[string]any{
		"supplier_id": i.SupplierID, "invoice_number": i.InvoiceNumber, "invoice_date": i.InvoiceDate,
		"due_date": i.DueDate, "period_from": i.PeriodFrom, "period_to": i.PeriodTo, "amount": i.Amount,
		"kid": i.KID, "kwh": i.KWh,
	}
}

func (h *SupplierInvoiceHandler) HandleUpdate(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	var req supplierinvoice.InvoiceInput
	if !decodeBody(w, r, &req) {
		return
	}
	var before, after supplierinvoice.Invoice
	err := h.inTx(r.Context(), func(ctx context.Context, tx pgx.Tx) (err error) {
		before, after, err = supplierinvoice.UpdateInvoice(ctx, tx, claims.ClubID, chi.URLParam(r, "invoiceID"), req)
		return err
	})
	if h.fail(w, err, "update invoice") {
		return
	}
	h.logAudit(r, claims, audit.ActionSupplierInvoiceUpdated, supplierInvoiceResource, after.ID, map[string]any{
		"old": invoiceAuditFields(before), "new": invoiceAuditFields(after),
	})
	JSON(w, http.StatusOK, after)
}

func (h *SupplierInvoiceHandler) HandleDelete(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	var inv supplierinvoice.Invoice
	err := h.inTx(r.Context(), func(ctx context.Context, tx pgx.Tx) (err error) {
		inv, err = supplierinvoice.DeleteInvoice(ctx, tx, claims.ClubID, chi.URLParam(r, "invoiceID"))
		return err
	})
	if h.fail(w, err, "delete invoice") {
		return
	}
	if h.s3 != nil && h.s3.IsConfigured() && strings.HasPrefix(inv.PDFKey(), supplierInvoicePrefix(claims.ClubID)) {
		h.removeObject(r.Context(), inv.PDFKey())
	}
	details := invoiceAuditFields(inv)
	details["filename"] = inv.PDFFilename
	h.logAudit(r, claims, audit.ActionSupplierInvoiceDeleted, supplierInvoiceResource, inv.ID, details)
	w.WriteHeader(http.StatusNoContent)
}

// Suppliers ---------------------------------------------------------------------

func (h *SupplierInvoiceHandler) HandleListSuppliers(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	items, err := supplierinvoice.ListSuppliers(r.Context(), h.db, claims.ClubID)
	if h.fail(w, err, "list suppliers") {
		return
	}
	JSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *SupplierInvoiceHandler) HandleCreateSupplier(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	var req supplierinvoice.SupplierInput
	if !decodeBody(w, r, &req) {
		return
	}
	var s supplierinvoice.Supplier
	err := h.inTx(r.Context(), func(ctx context.Context, tx pgx.Tx) (err error) {
		s, err = supplierinvoice.CreateSupplier(ctx, tx, claims.ClubID, req)
		return err
	})
	if h.fail(w, err, "create supplier") {
		return
	}
	h.logAudit(r, claims, audit.ActionSupplierCreated, supplierResource, s.ID, map[string]any{
		"name": s.Name, "account_code": s.AccountCode,
	})
	JSON(w, http.StatusCreated, s)
}

func (h *SupplierInvoiceHandler) HandleUpdateSupplier(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	var req supplierinvoice.SupplierInput
	if !decodeBody(w, r, &req) {
		return
	}
	var before, after supplierinvoice.Supplier
	err := h.inTx(r.Context(), func(ctx context.Context, tx pgx.Tx) (err error) {
		before, after, err = supplierinvoice.UpdateSupplier(ctx, tx, claims.ClubID, chi.URLParam(r, "supplierID"), req)
		return err
	})
	if h.fail(w, err, "update supplier") {
		return
	}
	h.logAudit(r, claims, audit.ActionSupplierUpdated, supplierResource, after.ID, map[string]any{
		"old": map[string]any{"name": before.Name, "account_code": before.AccountCode},
		"new": map[string]any{"name": after.Name, "account_code": after.AccountCode},
	})
	JSON(w, http.StatusOK, after)
}

func (h *SupplierInvoiceHandler) HandleDeleteSupplier(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claims(w, r)
	if !ok {
		return
	}
	var s supplierinvoice.Supplier
	err := h.inTx(r.Context(), func(ctx context.Context, tx pgx.Tx) (err error) {
		s, err = supplierinvoice.DeleteSupplier(ctx, tx, claims.ClubID, chi.URLParam(r, "supplierID"))
		return err
	})
	if h.fail(w, err, "delete supplier") {
		return
	}
	h.logAudit(r, claims, audit.ActionSupplierDeleted, supplierResource, s.ID, map[string]any{
		"name": s.Name, "account_code": s.AccountCode,
	})
	w.WriteHeader(http.StatusNoContent)
}
