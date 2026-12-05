# Adding a new HTTP route

Six steps. Skipping the audit one is the most common mistake (silent gap in the trail); skipping the i18n one is the most visible (raw key string in the UI).

## 1. Handler

Pick the right file in `backend/internal/handlers/`. Convention is one file per resource — `invoices.go`, `accounting.go`, etc. Bulk-action variants live in `*_bulk_actions.go` siblings.

Standard handler shape:

```go
func (h *XHandler) HandleSomething(w http.ResponseWriter, r *http.Request) {
    ctx := r.Context()
    claims := middleware.GetClaims(ctx)
    if claims == nil {
        Error(w, http.StatusUnauthorized, "authentication required")
        return
    }
    // … do the work …
    if h.audit != nil {
        h.audit.LogAction(ctx, claims.ClubID, claims.UserID, r.RemoteAddr,
            audit.ActionXyz, "resource", resourceID,
            map[string]any{"key": value})
    }
    JSON(w, http.StatusOK, result)
}
```

Use `Error(w, status, msg)` for failures; never bare `http.Error`. Use `JSON(w, status, body)` for success; never hand-marshal.

## 2. Route registration

Register in `backend/cmd/api/routes.go` (`newRouter`; `main.go` builds the handlers it is wired from) under the right route group (ledger routes — journal, sync, bank import — go in `AccountingHandler.MountLedgerRoutes`, whose test fails on an ungated write unless you allowlist it). Pattern:

```go
r.With(
    middleware.RequireRole("treasurer", "admin"),
    middleware.RequireFreshTOTPDefault(),
).Post("/some/path", xHandler.HandleSomething)
```

- Role middleware always present for admin routes
- Admin routes live under `/admin` (inherits the 12-hour `RequireAdminTOTP`). A route outside it that returns member PII or changes who gets what skips that step-up (the waiting list did until BRY-477)
- TOTP gate for any mutation more sensitive than a lookup
- Use `RequireFreshTOTPDefault()` (configured window) unless you specifically need a custom duration
- A session route is closed to applicant-only sessions by `AuthenticateSession`. If an unpaid applicant must reach it (their own profile, fakturas, consents, or the path to paying), add it to `middleware.ApplicantRoutes`; `TestApplicantRouteTable` walks the router and fails on a route an applicant reaches off the list

## 3. Audit action

If the route writes data, add an `audit.Action*` constant in `backend/internal/audit/audit.go` and use it from the handler. See [`add-audit-action.md`](add-audit-action.md) for the constant-naming convention.

## 4. Tests

Add at least one test in `backend/internal/handlers/<resource>_test.go`. For integration tests, use `testutil.SkipIfNoDB(t)` + `testutil.SetupTestDB(t)` + `testutil.SeedClub(t, db)`. For finance routes, prefer the `internal/testutil/fin` builders.

If the handler depends on the audit service, pass `audit.NewService(db, zerolog.Nop())`.

## 5. Frontend wiring

If the SPA calls this endpoint:

- Add a typed helper in `frontend/src/composables/use<Resource>.ts` (or extend an existing one)
- Add i18n keys for any button labels, confirm dialogs, error messages, result toasts — en + nb + nn at minimum
- For TOTP-gated mutations, use `useFreshTotp().totpAwareFetch(...)` instead of bare fetch — it re-prompts and replays on 403 transparently

## 6. Docs

Update the subsystem README in `backend/internal/<pkg>/README.md` if the new route changes the package's public surface. If the route adds a new audit action, also update [`../reference/audit-actions.md`](../reference/audit-actions.md). If it touches an invariant, [`../reference/invariants.md`](../reference/invariants.md).

## Common misses

- **A route that calls a provider is stored first.** A route that asks a payment provider to move money (the refund button, `POST /admin/orders/{orderID}/refund`) stores the request in a transaction that holds the row locks, commits, and only then calls the provider with an idempotency key derived from a client-made request key; a retry returns the stored row and never re-sends under a new key (see the refund rule in [`../reference/invariants.md`](../reference/invariants.md)).
- **A list that shows a button decides it on the server.** Add the flag (`can_refund`, `refund_order_id`) to the list response for the roles that may act, so the SPA never re-derives permission or state; the frontend hides the control with `useCan()` as well.

- **A route that issues a faktura reuses the create form's tail.** Number it through `accounting.CreateInvoiceTx` (under the per-club lock), then render the PDF (`ensureInvoicePDF`) and send, stamp and book it through `InvoiceHandler.emailNewInvoice`, after the commit, so it ends as an ordinary sent faktura. "Ny faktura" after a refund (`invoice_reissue.go`) is the example; a copy of that block drifts from the form.
- **A once-only action stores its marker in the same transaction, under the row's lock** (`invoices.reissued_as_invoice_id`, checked after `FOR UPDATE`), so two clicks issue one document; test it with concurrent requests.
- **A public route that sends mail or otherwise costs something goes on the strict limiter.** `routes.go` has `strictRL` (5/min per IP), `standardRL` (30/min) and `authedRL`; the contact form (`POST /contact`) sits in its own group because each submission sends an email. Give such a route its own limiter key (`middleware.NewRateLimiter(..., func(r) string { return "contact:" + middleware.IPBucket(r.RemoteAddr) })`; `RemoteAddr` is already the client IP after `middleware.ClientIP`), because `strictRL` keys on the IP bucket and a shared bucket would let abuse of one route lock the same IP out of magic-link login. Never key on bare `r.RemoteAddr`: `IPBucket` puts an IPv6 client's whole /64 in one bucket, without which it rotates addresses past the limit. `standardRL` and `authedRL` fail open when Redis errors, so they are a budget, not a guarantee; `strictRL` (`StrictRateLimitByIP`) and a route where every request costs something real (`POST /contact`, `POST /join` mail) chain `.FailClosed()` so an outage answers 503 `rate_limit_unavailable` instead of lifting the budget. Keep anything that must answer during a Redis outage (`/health`, `/features`) off a fail-closed limiter.
- **A route another site or a server calls needs a cross-site bypass.** Every POST, PUT, PATCH and DELETE under `/api/v1` passes `http.CrossOriginProtection` (`cmd/api/crossorigin.go`, BRY-660), which refuses a browser request marked cross-site or same-site, or carrying a foreign `Origin`, with 403 `cross_site_request`. A route whose caller sends a browser-like `Origin` or `Sec-Fetch-Site` (a third-party page, a mail client; a server that sends neither passes anyway) needs a pattern in `crossOriginBypass` (`"POST /api/v1/…"`) and its own authentication (a signature, a per-recipient token, a bearer token). Never bypass a cookie-authenticated route: for a same-site sibling (such as webmail) the guard is its only protection. Add the route to `TestCrossOriginGuardBypass`. A route the SPA calls needs nothing: same-origin requests pass. See [PLAT-3](../../adr/platform.md) and the invariant "Cross-site requests are refused in layers".
- **A route under `/api` but outside `/api/v1` needs its own registration in `newRouter`.** `/api` and `/api/*` answer a JSON 404 for any method (BRY-707), so such a path never reaches the SPA; a more specific mount (as `/api/docs`) wins over it. Under `/api/v1` an unknown path or method already answers JSON 404 or 405; do not set a different `NotFound` on a sub-router.
- **A public POST takes JSON only.** An unauthenticated POST that sends mail, logs in or creates something calls `requireJSON` first (415 otherwise), the second cross-site layer; check that the SPA sends `Content-Type: application/json` there.
- **A CSV upload goes through `readCSVUpload`** (`handlers/csv_upload.go`). It drops Excel's BOM (left in, it hides the first column), rejects anything that is not UTF-8 (Excel's default Norwegian CSV is Windows-1252, which would garble æ, ø and å), and reads ',' or ';'. The user import and the harbor share import both use it.
- **A preview-then-apply import applies what was previewed.** The dry run returns a token of its plan; the apply re-plans in its transaction and answers 409 `plan_changed` if the token differs, and each UPDATE repeats its precondition in the `WHERE` so a change that lands mid-transaction is caught too. The harbor share import (`POST /admin/users/harbor-shares/import`) is the example. Its audit rows are written in the same transaction, so a refused apply leaves none.
- **Forgot to gate on role**: route works for any authenticated user. Test with a member-tier session to catch it.
- **Forgot the audit log**: trail has a hole. The handler tests should assert the audit row exists.
- **Forgot the i18n keys**: SPA shows `admin.something.title` as raw text instead of the translation.
- **TOTP gate on a GET**: usually wrong — GETs shouldn't need step-up. Either the read is genuinely sensitive (in which case ok) or the gate should be on a sibling write.
