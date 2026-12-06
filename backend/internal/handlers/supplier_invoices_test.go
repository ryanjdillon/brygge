package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/go-pdf/fpdf"
	"github.com/rs/zerolog"

	"github.com/brygge-klubb/brygge/internal/accounting"
	"github.com/brygge-klubb/brygge/internal/middleware"
	"github.com/brygge-klubb/brygge/internal/testutil"
	"github.com/brygge-klubb/brygge/internal/testutil/fin"
)

// Get lets memStore stand in for the supplier invoice store.
func (m *memStore) Get(_ context.Context, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.objects[key]
	if !ok {
		return nil, fmt.Errorf("memStore: no %s", key)
	}
	return append([]byte(nil), b...), nil
}

// supplierInvoiceRouter composes the gates the way cmd/api does: session
// auth, the /admin step-up, the accounting read gate, then the mounts with
// the moneyGate.
func supplierInvoiceRouter(h *SupplierInvoiceHandler) *chi.Mux {
	r := chi.NewRouter()
	r.Route("/admin", func(r chi.Router) {
		r.Use(testAuthMiddleware)
		r.Use(testSessionState)
		r.Use(middleware.RequireAdminTOTP(nil))
		r.Use(panicAsTeapot)
		r.Route("/accounting", func(r chi.Router) {
			r.Use(middleware.RequireRoleOrBoardRead("treasurer", "board", "admin"))
			h.MountRoutes(r, middleware.RequireRole("treasurer", "admin"), middleware.RequireFreshTOTPDefault())
		})
	})
	return r
}

var supplierInvoiceCalls = []powerRouteCall{
	{http.MethodGet, "/admin/accounting/supplier-invoices", nil, false},
	{http.MethodPost, "/admin/accounting/supplier-invoices/upload", moneyRoles, true},
	{http.MethodGet, "/admin/accounting/supplier-invoices/matches", nil, false},
	{http.MethodPost, "/admin/accounting/supplier-invoices/confirm", moneyRoles, true},
	{http.MethodGet, "/admin/accounting/supplier-invoices/i-1", nil, false},
	{http.MethodGet, "/admin/accounting/supplier-invoices/i-1/pdf", nil, false},
	{http.MethodPut, "/admin/accounting/supplier-invoices/i-1", moneyRoles, true},
	{http.MethodDelete, "/admin/accounting/supplier-invoices/i-1", moneyRoles, true},
	{http.MethodGet, "/admin/accounting/suppliers", nil, false},
	{http.MethodPost, "/admin/accounting/suppliers", moneyRoles, true},
	{http.MethodPut, "/admin/accounting/suppliers/s-1", moneyRoles, true},
	{http.MethodDelete, "/admin/accounting/suppliers/s-1", moneyRoles, true},
}

// Every accounting reader lists supplier invoices; every write is the
// treasurer's or admin's with a fresh TOTP (BRY-730).
func TestSupplierInvoiceRouteGates(t *testing.T) {
	r := supplierInvoiceRouter(&SupplierInvoiceHandler{log: zerolog.Nop()})
	walked := 0
	if err := chi.Walk(r, func(_, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if strings.HasPrefix(route, "/admin/accounting/supplier") {
			walked++
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if walked != len(supplierInvoiceCalls) {
		t.Fatalf("mounted %d supplier routes, test covers %d", walked, len(supplierInvoiceCalls))
	}
	reached := func(code int) bool { return code != http.StatusUnauthorized && code != http.StatusForbidden }
	for _, c := range supplierInvoiceCalls {
		name := c.method + " " + c.path
		if rec := servePower(r, c, nil, sessFresh); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s without auth: %d, want 401", name, rec.Code)
		}
		if rec := servePower(r, c, []string{"member"}, sessFresh); rec.Code != http.StatusForbidden {
			t.Errorf("%s as member: %d, want 403", name, rec.Code)
		}
		if c.writers == nil {
			// Every board role reads the books.
			for _, role := range []string{"board", "harbor_master", "treasurer", "admin"} {
				if rec := servePower(r, c, []string{role}, sessStepUp); !reached(rec.Code) {
					t.Errorf("%s as %s: %d, want handler reached", name, role, rec.Code)
				}
			}
			continue
		}
		for _, role := range []string{"board", "harbor_master"} {
			if rec := servePower(r, c, []string{role}, sessFresh); rec.Code != http.StatusForbidden {
				t.Errorf("%s as %s: %d, want 403", name, role, rec.Code)
			}
		}
		if rec := servePower(r, c, []string{"treasurer"}, sessFresh); !reached(rec.Code) {
			t.Errorf("%s as treasurer: %d, want handler reached", name, rec.Code)
		}
		rec := servePower(r, c, []string{"treasurer"}, sessStepUp)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"totp_fresh_required"`) {
			t.Errorf("%s with a stale TOTP: %d %s, want totp_fresh_required", name, rec.Code, rec.Body.String())
		}
	}
}

// syntheticPDF is a one-page PDF with the given lines of text.
func syntheticPDF(t *testing.T, lines ...string) []byte {
	t.Helper()
	p := fpdf.New("P", "mm", "A4", "")
	p.AddPage()
	p.SetFont("Helvetica", "", 10)
	tr := p.UnicodeTranslatorFromDescriptor("")
	for _, l := range lines {
		p.CellFormat(0, 6, tr(l), "", 1, "L", false, 0, "")
	}
	var buf bytes.Buffer
	if err := p.Output(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type uploadFile struct {
	name, contentType string
	data              []byte
}

func uploadRequest(t *testing.T, clubID string, files ...uploadFile) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, f := range files {
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="files"; filename=%q`, f.name))
		h.Set("Content-Type", f.contentType)
		w, err := mw.CreatePart(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write(f.data)
	}
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/supplier-invoices/upload", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req.WithContext(withTestClaims(req.Context(), "", clubID, []string{"treasurer"}))
}

// A batch upload stores each PDF once: a second copy of a file is reported
// as a duplicate, and a file that is not a PDF is refused, without stopping
// the others.
func TestSupplierInvoiceUploadBatch(t *testing.T) {
	testutil.SkipIfNoDB(t)
	pool := testutil.SetupTestDB(t)
	svc := accounting.NewService(pool, nil, zerolog.Nop())
	club := fin.NewClub(t, pool, fin.WithKontoplan(svc.SeedKontoplan))
	store := newMemStore()
	h := &SupplierInvoiceHandler{db: pool, s3: store, log: zerolog.Nop()}
	r := chi.NewRouter()
	h.MountRoutes(r)

	a := syntheticPDF(t, "Invoice A", "Amount 100,00")
	b := syntheticPDF(t, "Invoice B", "Amount 200,00")
	req := uploadRequest(t, club.ID,
		uploadFile{"a.pdf", "application/pdf", a},
		uploadFile{"b.pdf", "application/pdf", b},
		uploadFile{"a-copy.pdf", "application/pdf", a},
		uploadFile{"notes.txt", "application/pdf", []byte("not a pdf at all")},
	)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body.String())
	}
	var res struct {
		Results []uploadResult `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, x := range res.Results {
		got = append(got, x.Status)
	}
	if strings.Join(got, ",") != "created,created,duplicate,refused" {
		t.Fatalf("statuses = %v (%s)", got, rec.Body.String())
	}
	if res.Results[2].ExistingID != res.Results[0].Invoice.ID || res.Results[3].Code != "not_pdf" {
		t.Fatalf("results = %+v", res.Results)
	}
	if len(store.uploads) != 2 {
		t.Fatalf("stored %d objects, want 2", len(store.uploads))
	}
	for _, k := range store.uploads {
		if !strings.HasPrefix(k, supplierInvoicePrefix(club.ID)) {
			t.Fatalf("key %s outside the club's folder", k)
		}
	}
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM supplier_invoices WHERE club_id = $1`, club.ID).Scan(&n); err != nil || n != 2 {
		t.Fatalf("records = %d, %v", n, err)
	}

	// More files than a request takes is refused whole.
	many := make([]uploadFile, maxSupplierUploadFiles+1)
	for i := range many {
		many[i] = uploadFile{fmt.Sprintf("f%d.pdf", i), "application/pdf", a}
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, uploadRequest(t, club.ID, many...))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "too_many_files") {
		t.Fatalf("too many files: %d %s", rec.Code, rec.Body.String())
	}
}
