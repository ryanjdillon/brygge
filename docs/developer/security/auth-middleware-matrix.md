# Auth middleware coverage matrix

Authoritative map of every API surface registered in
[`backend/cmd/api/main.go`](../../../backend/cmd/api/main.go) against the
authentication, authorization, and TOTP-gating middleware applied to it.
Keep this in sync when adding or moving routes — a mismatch here is the
signal that a route is under- or over-protected.

Tracking issue: **DIL-245**.

## Middleware vocabulary

| Middleware | Effect | Reject shape |
|---|---|---|
| `AuthenticateSession` | Requires a valid session cookie; loads `SessionInfo` into context. | `401 authentication required` / `401 invalid session` |
| `OptionalSessionAuth` | Loads `SessionInfo` if present; never rejects. Used where a route serves both anon and authed callers. | — |
| `RequireRole(…)` | Caller's roles must intersect the list. | `403` (structured `error`) |
| `RequireAdminViewer()` | Caller holds an admin-viewer role: any board role (`roles.Board`) or `admin` (`roles.CanViewAdmin`). Any method. | `403` |
| `RequireRoleOrBoardRead(…)` | `GET`/`HEAD`: as `RequireAdminViewer`. Every other method: as `RequireRole(…)` with the listed write roles. Lets the board browse a page whose writes keep their narrower gate (BRY-372). | `403` |
| `RequireAdminTOTP` | TOTP enrolled **and** verified within the 12 h step-up window. Applied once to the whole `/admin` subtree. | `403 totp_required` / `403 totp_not_enrolled`, or `302` for top-level browser navigations |
| `RequireFreshTOTP(window)` / `RequireFreshTOTPDefault()` | TOTP verified within a short per-action window (default 10 min, `AUTH_FRESH_TOTP_WINDOW`). For high-blast-radius mutations. | `403 totp_fresh_required` (with `window_seconds`), or `302` for browser navigations |
| `RequireFreshTOTPIfEnrolled()` | Same fresh-window check, but only for users who already have a second factor (TOTP or passkey); users with none pass. Guards TOTP `setup`/`confirm` so an existing factor can't be replaced from a stale session. Fails closed without session info. | `403 totp_fresh_required` (with `window_seconds`), or `302` for browser navigations |
| `crossOriginGuard` (`http.CrossOriginProtection`, BRY-660) | Wraps all of `/api/v1`, after CORS and before every rate limiter. Refuses POST/PUT/PATCH/DELETE a browser marks `Sec-Fetch-Site: cross-site` or `same-site`, or (no such header) whose `Origin` host is not the request's, unless the Origin is `FRONTEND_URL`. Requests with neither header pass. Bypassed for `POST /vipps/webhooks`, `POST /stripe/webhooks`, `POST /unsubscribe` and `/dev/query` (`crossOriginBypass` in `cmd/api/crossorigin.go`). | `403 {"error":"cross_site_request"}` (warn log: method and path only) |
| `RequireDevToken(svc, scope)` | Developer bearer token (`Authorization: Bearer bry_dev_…`) that is live, carries `scope`, and whose minter is still an active admin of the club (checked per request in `devtoken.Authenticate`, BRY-540). Ignores cookies entirely; injects claims for the token's creator and club with **no roles**, plus the token id. Used only on `/api/v1/dev/query` (BRY-115). | `401 developer bearer token required` / `401 invalid or expired developer token` (also when the minter is deactivated or no longer admin) / `500 token verification failed` |

Notes:
- `RequireAdminTOTP` wraps the entire `/api/v1/admin` group, so **every**
  admin route inherits the 12 h step-up. The matrix below only calls out
  the *additional* `RequireFreshTOTP` gates layered on top.
- The `/admin/totp/*` enrollment/verification endpoints are deliberately
  **outside** `RequireAdminTOTP` (chicken-and-egg: they are how you open
  the step-up window). `regenerate-codes` adds a fresh-TOTP gate.
  `setup` and `confirm` sit behind `RequireFreshTOTPIfEnrolled`: open for a
  user's first factor, but a user who already has TOTP or a passkey must
  step up fresh before replacing it.
- Reject bodies are SPA-interpretable (`totp_required` →
  redirect/enroll, `totp_fresh_required` → in-context modal). Top-level
  browser navigations get a `302` to `/admin/verify-totp?next=…` instead
  of raw JSON. See `internal/middleware/session.go`.

## Board read access (BRY-372)

Every board role — `chair`, `vice_chair`, `treasurer`, `secretary`,
`harbor_master`, `deputy`, `board` — and `admin` may **view** every admin
page except the Developer and Site pages. Viewing never grants acting:
each surface's writes keep the role set they had before, and money moves
keep `moneyGate` (treasurer/admin + fresh step-up).

- **Mechanism.** Groups and routes that serve a viewable page use
  `RequireRoleOrBoardRead(<write roles>)`: reads admit any admin viewer,
  writes check the listed roles exactly as `RequireRole` did. A `GET`
  behind it must not write. `/admin/totp` uses `RequireAdminViewer()` so
  every board role can enrol and step up to reach the admin area at all.
- **Still narrower on read.** `GET /financials/invoices/{id}/pay-link`,
  `GET /financials/users/{id}/pay-link`, `GET …/credit-candidates`,
  `GET …/delivery-log`, `GET …/delivery-statuses` (treasurer, admin), `GET /users/export.csv`
  (admin), `GET /financials/export` (treasurer, board, admin; a full payer
  list with names and emails), `GET /audit` (board, admin; actor IPs and
  security events), and every Developer and Site route keep their own
  gate: they mint a credential, feed a write dialog, export bulk PII,
  expose security data, or belong to the excluded pages.
- **Previews.** The `POST` previews (`/sync/invoices/resplit/preview`,
  `/sync/vipps-drafts/preview`, `/sync/vipps-fallback-reclass/preview`) are writes by method, so they keep the
  accounting group's write roles (treasurer, board, admin); they never
  open to the wider board.
- **PII.** Board viewers now read member data (`/admin/users`, slips,
  waiting list, boats) and finance data (fakturas, payments, bank and
  Vipps rows, ledger). This is a deliberate owner decision: the board
  already holds this information as the club's governing body.
- **Excluded pages.** Developer (`/admin/dev/query`, `/admin/dev/tokens`)
  and Site — the whole "Nettsted" sidebar group (`/admin/settings/general`,
  `/settings/security`, `/settings/site`, `/settings/faq`, `/map`,
  `/notifications`, `/gdpr`) — are admin-only in the SPA (route meta
  `adminOnly`). Their API gates are unchanged, except `/admin/gdpr/*`, which
  moved from board+admin to admin only so the API matches the page (GDPR is
  one function, admin by default: BRD-3, BRY-481); `GET /admin/settings/site`
  opens to board reads only because Havn and Økonomi pages read the same
  club row (no secrets: the Anthropic key is reported as a boolean).
- **SPA.** The router guard admits any admin viewer to `/admin`; write
  buttons on the opened money pages hide behind `useCan()` (see
  `frontend/src/views/admin/README.md`).

## Public / unauthenticated

| Route | Auth |
|---|---|
| `GET /health`, `GET /features` | none |
| `GET /pricing`, `GET /products`, `GET /boat-models`, `GET /weather`, `GET /club`, `GET /club/logo[.svg]` | none (rate-limited) |
| `POST /contact` | none (own 5/min per-IP limiter keyed `contact:<ip bucket>`, separate from the strict auth bucket; fails closed (503 `rate_limit_unavailable`) if Redis errors; JSON-only, 415 otherwise; mails the club; honeypot field `website`) |
| `GET /legal/{docType}` | none |
| `GET /map/*` | none |
| `POST /auth/magic-link`, `POST /auth/verify`, `GET /auth/verify`, `POST /auth/passkeys/login/begin`, `POST /auth/passkeys/login/finish` | none (strict rate-limit, 5/min per IP bucket (an IPv6 /64); fails closed: 503 `rate_limit_unavailable` with `Retry-After` while Redis is unreadable). `POST /auth/magic-link` and `POST /auth/verify` are JSON-only (415 otherwise; a layer of the cross-site guard with the single-origin CORS allow-list, behind `crossOriginGuard`). `POST /auth/verify` ends any session the request already carried and is the only route that consumes a login token; the GET redirects to the SPA page `/login/verify` |
| `POST /auth/verify/peek` | none (own fail-closed 10/min per-IP limiter keyed `login-peek:<ip bucket>`, separate from the strict auth bucket; 503 `rate_limit_unavailable` while Redis is unreadable). JSON-only (415). Answers the full address the login link logs in as; never consumes the token or sets a cookie; a refusal is 410 with the `login_token_*` code and no address (BRY-660) |
| `POST /vipps/webhooks`, `POST /stripe/webhooks` | none — the provider's HMAC signature is the gate; bypassed by `crossOriginGuard` |
| `GET /unsubscribe`, `POST /unsubscribe` | none (rate-limited) — the per-member token is the capability; the POST (RFC 8058 one-click) is bypassed by `crossOriginGuard` |
| `GET /harbor/layout` | `OptionalSessionAuth` |
| `POST /bookings` | `OptionalSessionAuth` (guest booking) |
| `GET /betal/{token}`, `GET /checkout/{token}*`, `GET /betal/bruker/{token}` | none — the durable token is the capability (per-invoice and per-member payables links) |
| `POST /dev/query` | `RequireDevToken(db_query)` + per-IP and per-token (60/min) rate limits. Only mounted when `DEV_QUERY_TOKENS_ENABLED`. No session, no TOTP — the short-lived token is the credential, and the handler is bounded by the read-only, PII-masked `brygge_dev_ro` role (BRY-115). Bypassed by `crossOriginGuard` |

## Authenticated member surfaces (`AuthenticateSession`, no role gate)

`/auth/me`, `/auth/session/*`, `/members/me/*`, `/portal/slip-shares/*`,
`/waiting-list/*` (member actions), `/bookings/me*`, `/push/*`,
`POST /notifications/test` (own subscriptions only, 5/min per user, BRY-682),
`/projects` + `/tasks` (read + self-join),
`/feature-requests` (read + vote), `/documents` (read + comment),
`/shopping-lists/*`. These are correctly member-scoped; ownership checks
live in the handlers.

`GET /bookings/{id}` is in this group but answers only the booking's owner
and the club's admin viewers, every board role and admin, as on
`/admin/bookings` (`canReadBooking`); everyone else, other clubs
included, gets 404, because the row carries the guest's
email and phone (BRY-551). `POST /bookings/{id}/cancel` answers the
same 404 to everyone `GET` refuses; of the callers who may read the
booking, only its owner, board and harbor_master may cancel it, and the
rest get 403 (BRY-596). A booking id that is not a uuid is 404 on every
`/bookings/{id}` route.

## Role-gated, non-admin (`AuthenticateSession` + `RequireRole`)

| Route | Roles |
|---|---|
| `PUT /harbor/layout` | board, admin, harbor_master |
| `GET /harbor/recent-payments`, `/harbor/payment-targets[/{id}/qr.png]` | any admin viewer (writes: board, admin, harbor_master). The recent-payments answer carries `groups` (the enabled filter groups) for every caller and `unassigned_items` only for the roles that may edit the groups |
| `POST /bookings/{id}/confirm` | board, harbor_master |
| `POST/PUT/DELETE /calendar/*` | board |
| `POST /projects`, project tasks; `PUT/DELETE /tasks/{id}`, assign, hours | board |
| `PUT /feature-requests/{id}/status`, promote | board |

## Admin subtree (`AuthenticateSession` + `RequireAdminTOTP` + `RequireRole`)

Everything below also carries the inherited 12 h `RequireAdminTOTP`.
The **Fresh TOTP** column marks the extra per-action gate. **Roles** are
the write roles; a row marked † uses `RequireRoleOrBoardRead`, so its
reads admit any admin viewer (see *Board read access* above).

| Route | Roles | Fresh TOTP |
|---|---|---|
| `GET /admin/audit` † | board, admin | — |
| `POST /admin/dev/query` | admin | ✅ |
| `GET /admin/dev/tokens` | admin | — |
| `POST /admin/dev/tokens` | admin | ✅ |
| `DELETE /admin/dev/tokens/{tokenID}` | admin | ✅ |
| `/admin/volunteer/*` † | board | — |
| `/admin/map/markers` (POST/PUT/DELETE) | board | — |
| `/admin/boats/*` † | board, harbor_master | — |
| `/admin/broadcast*` † | board, admin | — |
| **Financials** (`/admin/financials`) † | treasurer, board, admin | — for reads |
| `POST /financials/invoices/full`, `/bulk`, send, resend, void, **delete**, bulk-reminder, bulk-regenerate-pdf, import/uni24, delivery-log | treasurer, **admin** | ✅ |
| `POST /financials/invoices/{id}/email-sends/{sendID}/unsuppress` (SES suppression list) | treasurer, **admin** | ✅ |
| `GET /financials/invoices/delivery-statuses` (list badge; statuses only, no addresses) | treasurer, **admin** | — |
| **Users** (`/admin/users`) † | board, admin | — for reads |
| `export.csv` | admin | — |
| `POST import` (CSV) | admin | ✅ |
| create; `PATCH /users/{id}`; `PUT /users/{id}/slips` | board, admin; **admin** when the target holds `admin` (403 `admin_required`) — an admin's email is their login (BRD-9) | ✅ |
| `PUT /users/{id}/roles`; create with the `admin` role | board, admin; **admin** when the target holds `admin` or the new role set grants it (403 `admin_required`); demoting the last active admin 409 `last_admin` (BRD-9) | ✅ |
| `POST /users/{id}/deactivate`, `/reactivate` | board, admin; **admin** when the target holds `admin` (403 `admin_required`); deactivating the last active admin 409 `last_admin`; deactivation revokes the member's developer tokens | ✅ |
| **`DELETE /users/{id}`** | **admin** (route gate, BRD-9), always anonymises in place; the last active admin 409 `last_admin`; mailbox not removable 502 `mailbox_deprovision_failed` | ✅ |
| boats CRUD | admin | ✅ |
| `POST /users/{id}/totp/disable` | admin (also revokes the target's developer tokens) | ✅ |
| **Inbox** (`/admin/inbox`) | board-mailbox roles | — for reads |
| `POST /inbox/{address}/send` | (same) | ✅ |
| **Waiting list** (`/admin/waiting-list`) † | board | — for reads (the list carries name, email and phone) |
| `POST /waiting-list/enroll`, `/{entryID}/offer`, `PUT /{entryID}/position` | board | ✅ (BRY-477) |
| **Slips** (`/admin/slips`) † | board, harbor_master, admin | — for reads |
| create, update, **delete**, assignment-type, release | (same) | ✅ |
| `/admin/settings/general` | board, admin | — |
| `GET /admin/settings/site` † | treasurer, admin | — |
| `GET /admin/settings/economy/faktura-logo`, `/exemptions` † | treasurer, admin | — |
| `PUT /admin/settings/economy/exemptions` | treasurer, admin | ✅ |
| `/admin/settings/booking` † | board | — |
| `PATCH /admin/settings/site` | treasurer, admin | ✅ |
| `/admin/settings/economy/faktura-logo` (POST/DELETE) | treasurer, admin | ✅ |
| `/admin/settings/bank-accounts` † (POST/PUT/DELETE) | treasurer, admin | ✅ |
| `/admin/settings/site-logo` (POST/DELETE) | treasurer, admin | ✅ |
| `/admin/slip-shares/*` † | board, harbor_master | — |
| `/admin/pricing` † (CUD) | admin, treasurer | — |
| `/admin/payment-filter-groups` † (GET; POST, PATCH, PUT `/order`, PUT `/{slug}/items`, DELETE) | reads: any admin viewer; writes: board, harbor_master, treasurer, admin | — (BRY-522; display configuration only, like `/admin/pricing`; revisit when alerts route by group, PAY-15) |
| `/admin/products` † (CUD) | board, admin | — |
| `/admin/content-documents` † | board | — |
| `/admin/bookings` † | board, harbor_master | — |
| `/admin/documents` (upload/delete/AI) | board | — |
| `/admin/notifications/config` | board, admin | — (the test push moved to the member route `POST /notifications/test`) |
| `/admin/gdpr/*` (deletion requests, legal documents; BRY-481) | admin | — for reads and the legal editor |
| `POST /admin/gdpr/deletion-requests/{id}/process` (erases or anonymises the member) | admin | ✅ (BRY-509) |

### Accounting (`/admin/accounting`) † — write roles: treasurer, board, admin; reads: any admin viewer

| Route | Fresh TOTP | Notes |
|---|---|---|
| `/accounts` list/create/update/seed | — | |
| `DELETE /accounts/{id}` | ✅ (DIL-245) | destroys a GL account |
| `/periods` list/create | — | |
| `POST /periods/{id}/close`, `/reopen` | ✅ (DIL-245) | locks/unlocks the books |
| `POST /periods/{id}/reference` | ✅ (treasurer, admin; BRY-418) | marks or unmarks a reference year: changes what is booked and what later years carry |
| `/journal` list/get | — | |
| `POST /journal`, `/{id}/post`, `/{id}/void`, `DELETE /journal/{id}` | ✅ (treasurer, admin; BRY-370) | the double-entry ledger itself |
| `POST /sync/payments`, `/sync/invoices` (Avstem periode), `/sync/invoices/resplit`, `/sync/vipps-drafts` | ✅ (treasurer, admin; BRY-370) | book posted entries |
| `POST /sync/vipps-fallback-reclass` | ✅ (treasurer, admin; BRY-557) | voids and rebooks posted Vipps charges from 3900 to their price-item accounts |
| `POST /sync/invoices/resplit/preview`, `/sync/vipps-drafts/preview`, `/sync/vipps-fallback-reclass/preview` | — | read-only previews |
| `POST /journal/parse-receipt` | — | parses an uploaded receipt into suggested fields; writes nothing |
| `POST /journal/{id}/attachment` | — | attaches a voucher to a **draft** bilag (may replace it); a posted or voided bilag is refused with 409 `entry_posted_use_gated` (BRY-675). Checks the entry is the caller's club's before anything is uploaded |
| `POST /journal/{id}/attachment/posted` | ✅ (treasurer, admin; BRY-675) | attaches a voucher to a bilag of any status; a posted or voided bilag's existing voucher is never replaced (409 `entry_has_voucher`); open, closed and locked years alike, refused in a reference year (409 `reference_period`, ACC-15) |
| `POST /bank-sync`, `/vipps-resync` | ✅ (treasurer, admin; BRY-370) | auto-match and post (KID, Vipps order and auto-assign) |
| `POST /bank-import` | ✅ (treasurer, admin; BRY-370) | posts import-time KID matches |
| `PATCH /bank-import/{id}/account` | ✅ (treasurer, admin; BRY-370) | reassigns an import to another account; rewrites posted journal_lines |
| `POST /bank-import/account-reimport`, `/bank-import/{id}/reimport` | ✅ (treasurer, admin; BRY-370) | rerun the import cascade, which posts KID matches |
| `POST /vipps-imports` | ✅ (treasurer, admin; BRY-370) | posts order-linked and auto-assigned charges |
| `POST /bank-rows/{id}/reconcile-vipps/confirm` | ✅ (treasurer, admin; BRY-370) | posts the payout reconciliation |
| `/vipps-imports` list | — | |
| `POST /vipps/customer-aliases`, `DELETE /vipps/customer-aliases/{id}` | ✅ (treasurer, admin; BRY-383) | an alias decides which member's faktura a payer's money settles |
| `POST /vipps/message-rules`, `DELETE /vipps/message-rules/{id}` | ✅ (treasurer, admin; BRY-676) | a rule picks the revenue account the Vipps payout confirm books a charge to; `moneyGate`. `TestVippsQueueSettingWritesNeedMoneyRoleAndFreshTOTP` walks every non-GET route under both prefixes as a board session and a stale treasurer |
| `/vipps/queue`, `/vipps/customer-aliases` and `/vipps/message-rules` lists | — | reads |
| `bank-rows/{id}` suggestions/potential-invoices/partners, `vipps-charges/{id}` suggestions/potential-invoices | — | reads |
| `assign-invoice[-multi]`, assign-account, assign-account-group, `pair-transfer`, dismiss, unassign | ✅ (treasurer, admin) | manual reconcile (Tildel); `pair-transfer` (BRY-672) posts a transfer between the club's own bank accounts and uses `moneyGate`. `TestBankRowWritesNeedMoneyRoleAndFreshTOTP` walks every non-GET `/accounting/bank-rows/*` route as a board session. unassign is also «Angre bilag» on the Bilag page (BRY-735) |
| `GET bank-rows/{rowID}/unassign-preview` | ✅ (treasurer, admin) | «Angre bilag»'s dry run (BRY-735): a GET, but it runs the undo in a transaction it rolls back and takes the same locks, so it has the unassign's gate |
| `POST /bank-rows/{rowID}/undismiss` | ✅ (treasurer, admin; BRY-418) | returns a dismissed reference-year row to the Referanseår list |
| `/reports/*` (incl. momskomp save/status) | — | reporting |

**Rule (BRY-370):** every route that can create or change a *posted* GL
entry, whether directly or by auto-matching during an import or sync,
requires the treasurer or admin role **and** a fresh step-up (`moneyGate` in
`cmd/api/routes.go`). Every board role keeps read access to the books (BRY-372). The SPA asks
for the step-up at click time (`ensureFreshTotp()`). The journal, sync,
bank-import and bank-reconciliation routes are mounted by
`AccountingHandler.MountLedgerRoutes` (`internal/handlers/accounting_routes.go`);
`TestLedgerRoutesGateMoneyMovesForBoard` walks them and fails on any non-GET
route that answers a board session with anything but 403, outside a short
allowlist of previews, receipt parsing and attachment upload.

## Findings (DIL-245)

**Fixed in this change** — ledger mutations that were missing the
per-action fresh-TOTP gate while structurally identical mutations
elsewhere in the same file (invoice void/delete, bank-row assign) already
required it:

- `DELETE /admin/accounting/accounts/{id}`
- `POST /admin/accounting/periods/{id}/close` and `/reopen`
- `POST /admin/accounting/journal`, `/{id}/post`, `/{id}/void`

These are now `RequireFreshTOTPDefault()`. The change is purely additive
(re-prompts; removes no one's access) and matches the established pattern.

**Open recommendations (need a maintainer decision — deliberately not
changed here):**

1. **Role drift in the accounting block.** The manual reconcile endpoints
   (`bank-rows/.../assign-*`, dismiss, unassign) are narrowed to
   `treasurer, admin`, but the surrounding ledger mutations
   (journal/period/account/sync) still admit `board`. Either `board`
   should operate the ledger or it shouldn't — pick one and make the
   block consistent. Narrowing removes access, so it's a product call,
   not an autonomous one.
2. **`harbor_master` on financial surfaces.** `harbor_master` reaches
   `/admin/slips` and `/admin/slip-shares` (incl. rebate status, which has
   a financial effect) but not `/admin/financials`. Confirm that's
   intentional.
3. **`momskomp` save/status** (`POST /reports/momskomp`,
   `PUT /reports/momskomp/{id}/status`) is a VAT-compensation *filing*.
   Consider a fresh-TOTP gate if the saved report feeds an external
   submission.
4. **Audit-log column-shape mismatch (DIL-240 recurrence).** The issue
   notes silent 500s in `admin_pricing.go`, `admin_documents.go`, and
   `admin_slips.go` that read as auth failures from the SPA. That's an
   audit-write bug, not a middleware gap — tracked under **DIL-240**,
   verify and fix there.
5. **Frontend coverage (spec #5).** All admin mutations are reached via
   the openapi-fetch client, so the `totp_fresh_required` modal flow
   fires automatically. New direct `fetch()` calls bypassing that client
   would skip the modal — keep mutations on the typed client.
