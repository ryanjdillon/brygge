# Enums and lookups reference

**One file, every Postgres enum, every Go iota set, every category vocabulary, and the bridges between them.** When two parts of the codebase disagree on what to call a thing — bookings UI says `bobil_spot` but `resources.type` says `motorhome_spot` — the bug surfaces here as a row labeled "distinct vocabularies." If you're an agent and you need a value, look here before inventing one.

**Sources of truth** (and where to edit when adding a new value):

- Postgres enums: `backend/migrations/*.up.sql` (numbered)
- Go constants: `backend/internal/<pkg>/*.go`
- Frontend vocab maps: `frontend/src/composables/usePricing.ts`, `frontend/src/composables/useAccountTypes.ts`, etc.

When you add a new enum value, edit the source first, then update this doc in the same commit. Drift to this doc shows up in PR review.

---

## Postgres enums

### `user_role` — `users.role`

```
applicant   member   slip_holder   board   harbor_master   treasurer   admin
```

Used by `middleware.RequireRole(...)`. Note: `applicant` and `member` are user-tier; `board`, `harbor_master`, `treasurer`, `admin` are admin-tier; `slip_holder` is a billing/assignment shorthand, not a permission level.

### `slip_status` — `slips.status`

```
vacant   occupied   reserved   maintenance
```

### `waiting_list_status` — `waiting_list.status`

```
active   offered   accepted   expired   withdrawn
```

### `payment_type` — `payments.type`

```
dues   harbor_membership   slip_fee   booking   merchandise
```

**`dues` is the payment-side name for annual membership.** The invoice-side `price_items.category` calls the same concept `membership`. The mapping table below resolves both.

### `payment_status` — `payments.status`

```
pending   completed   failed   refunded
```

### `resource_type` — `resources.type`

```
guest_slip   motorhome_spot   club_room   other   seasonal_rental   slip_hoist   shared_slip
```

⚠️ **Vocabulary collision**: the bookings UI uses `bobil_spot` as a *label* (`frontend/src/views/BookView.vue`, `useBookings`), but the underlying `resources.type` is `motorhome_spot`. SQL that filters `resources.type` must use `motorhome_spot`. This caused a 500 on `/admin/financials/reservations-by-month` until [DIL-369 hotfix `ae46117`].

### `booking_status` — `bookings.status`

```
pending   confirmed   cancelled   completed   no_show
```

### `event_tag` — `events.tag`

```
regatta   volunteer   social   agm   other
```

### `document_visibility` — `documents.visibility`

```
member   board
```

### `task_status` — `tasks.status`

```
todo   in_progress   done
```

### `task_priority` — `tasks.priority`

```
low   medium   high
```

### `feature_request_status` — `feature_requests.status`

```
proposed   reviewing   accepted   rejected   done
```

### `order_status` — `orders.status` (commerce)

```
pending   paid   failed   refunded
```

### `slip_assignment_type` — `slip_assignments.type` (migration 000012)

```
permanent   seasonal
```

### `journal_status` — `journal_entries.status` (accounting, migration 000006)

```
draft   posted   voided
```

**Invariant**: `posted` entries cannot be edited — only voided via `VoidJournalEntry`, which creates a balanced reversal entry. `voided` is terminal.

### `account_type` — `accounts.account_type`

```
asset   liability   revenue   expense
```

### `fiscal_period_status` — `fiscal_periods.status`

```
open   closed   locked
```

**Invariant**: `closed` periods are immutable per bokføringsloven §13. `resolvePeriod` enforces this; never bypass it.

A second, orthogonal dimension is the boolean `fiscal_periods.reference_only` (migration 000128, BRY-418, ACC-12): a year whose books of record live in another system. It is a column rather than a fourth status because the year stays `open` for cost bookings until its momskompensasjon is filed, may then be `closed`, and stays a reference year throughout; about 15 existing checks test `status != 'open'` and would refuse the cost bookings with a misleading message. See [invariants.md](invariants.md#a-reference-period-books-only-costs-and-carries-nothing-forward).

`GET /accounting/periods` also returns `reference_blocked` per period: why the toggle is unavailable (`current_year`, `opening_balance` when marking; `period_closed` when unmarking), and `open_invoice_bookings`. `POST /accounting/periods/{id}/reference` answers 409 `reference_current_year`, `reference_has_opening_balance` or `period_closed`.

Booking refusals: any booking a reference period does not take (or one dated in it) answers 409 `reference_period` with a Norwegian `error` (`accounting.ErrReferencePeriod`) on the journal create, post and void routes, the bank-row assigns, unassign, pair-refund and pair-transfer, the Vipps charge assigns and unassign, and the faktura void. The manual Stripe assigns and unassign carry it as `StripeTxnRefusal.Code` `reference_period`, and the manual payout clearing as `StripeClearRefusal.Code` `reference_period`.

### `transaction_source` — `journal_entries.source`

```
manual   bank_import   payment_sync   invoice_sync   vipps   invoice_resplit   opening_balance   stripe
```

The `source` field tags how a journal entry was created. `invoice_resplit` (migration 000101, BRY-364) marks a revenue reclassification posted against an invoice's `invoice_sync` entry; `source_id` is the invoice id. `opening_balance` (000107, BRY-370) marks the cutover entry carrying balances brought over from the previous system; a posted one debiting 1500 is what lets a booked credit note settle an imported faktura. `stripe` (000116) marks entries booked from the Stripe balance: card charges and Stripe fees (`source_table = 'stripe_balance_transactions'`, `source_id` the row), and payout clearing (`source_table = 'bank_import_rows'`, `source_id` the deposit, as the Vipps payout entries do). Filters in cash-flow / reconciliation logic depend on this (e.g. Vipps resync targets `source = 'vipps' AND status = 'draft'`).

### `mva_eligibility` — `accounts.mva_eligible`, `journal_lines.mva_eligible`

```
eligible   ineligible   partial   not_applicable
```

---

## String "enums" (TEXT columns with informal vocabularies)

These are not Postgres enums but the codebase treats them as fixed sets. New values need synchronized updates across multiple files.

### `users.kind` (CHECK since migration 000129, BRY-554)

```
person   system
```

`person` (the default) is every member, board member and admin. `system` is the club's automatic-booking actor (ACC-13): one per club (partial unique index), created by `accounting.Service.SystemActor` on first use, never by a migration, with the address `automatikk@system.invalid` and the name "Automatisk bokføring". It holds no role (a trigger on `user_roles` refuses one), never logs in and is not a member. A new value needs the same care as a new principal type: every query that lists, matches or loads users filters `kind = 'person'`, so a new kind is invisible to them until each is reviewed. See [invariants.md](invariants.md#the-system-actor-is-not-a-person).

### `price_items.category`

```
membership   harbor_membership   slip_fee   seasonal_rental   guest   motorhome   room_hire   service   other
```

Synchronized vocabularies:

- `revenueAccountMap` (`backend/internal/accounting/revenue_accounts.go`) — maps category → revenue GL code for every payment path
- `PriceItemCategories` (`backend/internal/accounting/price_hints.go`) — the vocabulary the price-item handlers accept
- `PRICE_CATEGORIES` and its label keys (`frontend/src/lib/priceCategories.ts`) — the SPA vocabulary and its `admin.pricing.category*` i18n keys

Adding a new category requires touching **all three** plus this doc. Otherwise a faktura or Vipps charge for that category routes to the fallback revenue code (3900), Vipps auto-assign leaves it for review, and the SPA shows the raw enum string.

### `price_exemptions.role` and `invoice_lines.exemption_role` (migration 000108)

```
chair   vice_chair   treasurer   secretary   harbor_master   deputy   board
```

The board roles, defined once in `backend/internal/roles` (`roles.Board`) and validated there; a subset of `user_role`. Adding a board role to `user_role` means adding it to `roles.Board` (with its Norwegian faktura label) and to the `admin.users.role.*` i18n keys. `price_exemptions.category` uses the `price_items.category` vocabulary. Board-only documents (visibility `board`) are **not** gated on `roles.Board`: `roles.CanReadBoardDocuments` keeps the narrower set board, admin, harbor_master, treasurer until the owner decides whether the other board roles should read them.

### `invoices.status` (CHECK since migration 000102)

```
open   voided
```

Enforced by `invoices_status_check` (BRY-325). This column is **not** the payment state: whether an invoice is paid lives in `payment_id` (reconciled) and `online_paid_at` (captured via the pay link by the provider in `online_paid_provider`, awaiting settlement; `vipps_paid_at` is its legacy Vipps-only copy, still written until BRY-450 drops it). Ask "is it settled?" through `finance.SettledForMemberSQL` / `SettledForGLSQL`, never with ad-hoc checks. See the invariant "Settled means one thing, defined once".

### `orders.purpose` and `invoices.purpose` (CHECK since migration 000135)

```
membership_join
```

NULL (the default) is the ordinary case: settling the order or faktura only clears what was owed. A value names a side effect of settlement. `membership_join` marks the applicant's pending checkout order, and the KID faktura issued when the applicant chooses bank payment instead (`POST /join/bank-invoice`, which clears the order's `purpose` and makes it the faktura's pay order); settling either grants membership. Enforced by `orders_purpose_check` and `invoices_purpose_check`. A new value needs its settlement hook in every settle path (Vipps, Stripe and the KID match) before anything writes it.

### `legal_documents.doc_type` and `user_consents.consent_type` (TEXT, no CHECK)

```
doc_type:      terms   privacy   statutes   harbour_rules   terms_of_sale
consent_type:  terms   privacy   statutes   harbour_rules   terms_of_sale   newsletter
```

Neither column has a CHECK. The vocabularies are `legalDocTypes` and `consentTypes` in `backend/internal/handlers/gdpr.go`: the admin legal editor and `POST /members/me/consent` refuse other values (400), and `GET /legal/{docType}` answers 404 for one. A consent to a document names that document's type and records the club's latest published version of it, resolved by the server; a `version` in the body is the version the member was shown, and `POST /members/me/consent` answers 409 `{error, code: "legal_document_stale", version}` when it is not the current one and 409 `{error, code: "legal_document_unpublished"}` when the club has published none. `newsletter` is an opt-in with no document and records an empty version. The OpenAPI enums (`get-legal-document`'s path, `record-consent`'s body) and the `gdpr.consentType.*` i18n keys follow the same lists. Rows written before the vocabulary was enforced may hold `privacy_policy`, which the old admin editor sent; `GET /legal/privacy` never serves those, and the `gdpr.consentType.privacy_policy` label stays so the admin list can show them.

### `invoices.recipient_kind`

```
private   organization
```

Drives the org-recipient block on the faktura PDF (`finance.OrgRecipient` is non-nil only for `organization`).

### `bank_imports.format`

```
sparebank-norge-v1   …
```

Bank format parsers live in `backend/internal/accounting/bankformats/`. Each format is a YAML file declaring CSV column positions, delimiter, date format, etc.

### `club_bank_accounts.role` (migration 000048)

```
drift   hoyrente   other
```

Semantic only — used by the operator to label accounts and (future) to pick the Vipps merchant settlement account. The faktura PDF picks an account by `is_default_for_invoices`, not by role.

### `developer_tokens.scope` (DIL-365, pending)

```
db_query   mcp
```

### `orders.provider` and `payment_attempts.provider` / `payment_refunds.provider` / `payment_webhook_events.provider` / `invoices.online_paid_provider`

```
vipps   stripe
```

The `payments.Provider` name (`vipps.ProviderName`, `stripe.ProviderName`). No CHECK: the vocabulary grows with the providers registered in `cmd/api/main.go`. `orders.provider` is the provider of the order's latest attempt, and of the attempt that paid it once paid.

### `payment_attempts.status` (CHECK since migration 000115)

```
created   authorized   captured   failed   cancelled
```

One payment created at a provider for an order (`handlers/order_pay.go`, `handlers/order_settle.go`). `created` on mint, before the provider is called → `authorized` when the provider reports an authorization Brygge will capture (back to `created` if the capture call fails) → `captured` when the money is taken (from any state: a capture means it was taken). `failed` when the provider refused to create it, or it was aborted, expired or terminated. `cancelled` when Brygge voided an authorization because the order was already paid or another attempt was already authorized or captured. Migration 000115 backfilled one attempt per order with a `vipps_reference`: paid or refunded → `captured`, failed → `failed`, else `created`.

### `payment_attempts.card_brand` / `card_wallet` (migration 000118, no CHECK)

Stripe's raw codes, lowercased, so a brand or wallet Stripe adds needs no migration. `card_brand`: `visa`, `mastercard`, `amex`, `diners`, `discover`, `jcb`, `unionpay`, `eftpos_au`, `unknown`, … `card_wallet` (NULL when the card was not in a wallet): `apple_pay`, `google_pay`, `link`, `samsung_pay`, `masterpass`, `visa_checkout`, `amex_express_checkout`, … Both NULL on Vipps attempts and on card attempts whose charge has not been read.

The harbor overview's `method` (`handlers/harbor_payments.go` `paymentMethod`, response only, not stored) is derived from them:

```
vipps   card   apple_pay   google_pay
```

`vipps` when the order's provider is Vipps; `apple_pay` / `google_pay` for those wallets; anything else (other wallets, no wallet, not yet read) is `card`. The frontend labels a `card` by its brand (Visa, Mastercard, …), else "Kort".

### Payment overview groups: `payment_filter_groups` (migration 000123, BRY-522)

The overview's `kind` on each payment, and the `kind` query parameter, are **group slugs**: the club's payment filter groups, no longer a fixed vocabulary in code (`recentPaymentKindSQL` is gone). The price-item category no longer drives the overview; the groups a club has were derived from its items once, at migration, and are edited on the settings page. One module decides an order's group: `internal/paymentfilters` ([README](../../../backend/internal/paymentfilters/README.md)).

| Column | Values | Notes |
|---|---|---|
| `slug` | `^[a-z0-9][a-z0-9-]{0,39}$` (CHECK `pfg_slug_format`) | Made from the name at create (`Slugify`: lowercase, æ/ø/å/ä/ö/ü transliterated, other characters a hyphen, at most 40, `-2`, `-3` on a clash), never changed by a rename. Unique per club. Reserved for item groups: `all` and `alle` (the SPA's no-filter chip; a name equal to its label in any locale is refused too, `reserved_name`), `harbor` (the old chip, expands to `guest` and `motorhome` in the SPA), `faktura`, `other` |
| `builtin` | `NULL`, `faktura`, `other` (CHECK `pfg_builtin`; `pfg_builtin_slug` makes the slug equal it) | `NULL` is an item group. `faktura` matches orders that pay a faktura; `other` is the fallback, never matched, always last, cannot be disabled (`pfg_other_enabled`) or deleted. Unique per club |
| `label_key` | `guest`, `motorhome`, `slipping`, `faktura`, `other`, or `NULL` (CHECK `pfg_label_key`) | A seeded row's default name, translated by the SPA as `recentPayments.kind.<key>`; a row needs a `name` or a `label_key` (`pfg_label`) |
| `name` | 1 to 40 characters, stored NFC and trimmed, no control or Unicode format characters (CHECK `pfg_name_len` for the length), unique per club case-insensitively | Typed by the board, shown as typed in every locale; `NULL` on a seeded row that shows its `label_key` |
| `icon` | the allow-list: `sailboat`, `van`, `forklift`, `file-text`, `store`, `circle-dollar-sign`, `anchor`, `zap`, `wrench`, `tent`, `key-round`, `shopping-bag`, `coffee`, `ticket` | The column is format-checked only (`pfg_icon_format`). The list is `paymentfilters.IconAllowList`, in the OpenAPI enum of `PaymentFilterGroup.icon`; the SPA's map (`frontend/src/lib/paymentFilterIcons.ts`) is typed against that generated enum, so an icon missing there is a compile error. Keep the three in step |

A price item is in at most one group (`payment_filter_group_items.price_item_id` is the primary key). The admin API refusal codes (`handlers/payment_filters.go`): 400 `invalid_name`, `reserved_name`, `invalid_icon`, `no_default_name`, `unknown_price_item`, `price_item_ids_required` (`PUT …/items` without the list; `[]` empties the group), `order_mismatch`; 404 `not_found`; 409 `name_taken`, `too_many_groups` (20 per club, built-ins included), `builtin_group`.

### `payment_refunds.status` (CHECK since migration 000115)

```
requested   succeeded   failed
```

`requested` is a refund Stripe has not finished (the button stored it, or Stripe reports `pending` / `requires_action`), `failed` one that did not happen (Stripe refused it, reports `failed` / `canceled`, or the sweep gave up on a request Stripe never made after 24 hours), `succeeded` one Stripe completed. The refund button writes `requested` first and moves it; the Stripe webhook maps Stripe's status onto these and writes a row for a refund made in the Dashboard (`created_by` NULL, reason "Stripe Dashboard", outcome NULL); the Stripe booking pass makes a `succeeded` row for a Dashboard refund it books before the webhook. A finished row never goes back to `requested`.

### `payment_refunds.outcome` (CHECK since migration 000119)

```
credit   recollect   (NULL)
```

What a full refund of an order with fakturas does (the refund endpoint accepts `outcome` only for the refund that completes the payment of a faktura's order, not for a duplicate capture): `credit` (and NULL, a Dashboard refund) issues credit notes; `recollect` reopens the fakturas to collect again, allowed only before any partial refund was credited (ACC-8). `request_key` (unique per club) is the key the refund button sends to Stripe in the refund's metadata, which ingest stores as `stripe_balance_transactions.refund_request_key` so the booking pass finds the request.

### `refund_documents.kind` (CHECK since migration 000119)

```
credit   recollect   refail_invoice
```

What a booked refund did to one faktura (or one order with no faktura, `invoice_id` NULL): `credit` issued the credit note in `credit_invoice_id`; `recollect` reopened the faktura and detached it from `detached_order_id`; `refail_invoice` (on a refund_failure row) issued the debit faktura in `credit_invoice_id` for the money that came back. `amount_ore` is the part of the refund (or failure) on that faktura.

### `email_sends.status` (CHECK since migration 000132)

```
sending   submitted   failed   unknown
queued   deferred   accepted   rejected_temporary   rejected   suppressed   complaint
```

The first row is set by the sender before SES has reported anything (`failed`: the submission itself failed, `unknown`: its outcome is unknown). The second is mapped from SES delivery events and only moves up in rank, so a late event never regresses it: `queued` (send, rank 1) → `deferred` (delivery_delay, 2) → `accepted` (delivery, 3) or `rejected_temporary` (transient bounce, 3) → `suppressed` (permanent bounce or complaint of subtype `OnAccountSuppressionList` / `OnTenantSuppressionList`, 4), `rejected` (other permanent bounce, reject, rendering failure, 4) → `complaint` (5). The pre-event values rank 0. For a `stalwart` row the second row is instead the journal outcome sweep's fold, written with compare-and-set and free to move down (`rejected` → `accepted` when a later MX accepts); `rejected_temporary` there is a queue expiry after 4xx answers ([invariants.md](invariants.md#a-stalwart-sends-status-is-the-journal-fold-written-with-compare-and-set)).

### `email_sends.provider` (CHECK since migration 000132)

```
ses   stalwart
```

### `email_sends.kind` (migration 000132, no CHECK)

```
magic_link   invoice   invoice_reminder   credit_note   dispute   contact
join_confirm   join_already_member   join_contact_board
membership_welcome   membership_board_notice   membership_join_refunded
membership_grant_withheld   membership_cancel_receipt   membership_cancel_board_notice
membership_cancel_undone   membership_end_refused   fiscal_year_waiting   other
```

The `email.Kind` the sender passes; the vocabulary grows with it. `related_type` (also no CHECK) names the row a send is about, e.g. `invoice`.

### `mail_delivery_events.event_type` (CHECK since migration 000132)

```
send   delivery   delivery_delay   bounce   complaint   reject   rendering_failure
```

SES's `eventType` in snake case. `bounce_type` / `bounce_subtype` / `delay_type` keep SES's own values (`Permanent`, `Transient`, `Undetermined`; `General`, `NoEmail`, `Suppressed`, `OnAccountSuppressionList`, …; `MailboxFull`, `TransientCommunicationFailure`, …) and have no CHECK.

### `deliveries.kind`

```
broadcast   invoice_reminder   invoice_refund_document
membership_welcome   membership_board_notice   membership_join_refunded
membership_grant_withheld   membership_cancel_receipt
membership_cancel_board_notice   membership_cancel_undone   membership_end_refused
accounting_fiscal_year_waiting
```

`invoice_refund_document` (BRY-446) delivers a document a card refund issued: the delivery worker renders its PDF and emails it when `email` is set (an empty `email` means PDF only, a guest with no address). The booking pass queues it in the transaction that issues the document.

The `membership_*` kinds (BRY-630, migration 000138) have neither `broadcast_id` nor `invoice_id` (the `deliveries_parent_by_kind` CHECK); they name the member by `user_id`, except a `membership_grant_withheld` row for a join source with no user (BRY-631), which has none and is sent to the board naming no member. `membership_welcome` and `membership_board_notice` are queued by the grant in the transaction that settles the join payment; `membership_join_refunded` (a refunded join payment) and `membership_grant_withheld` (a paid join the integrity check withheld; `payload.reason`) are queued once per join source, keyed by `payload->>'ref'` (`order:<id>` or `invoice:<id>`; an expired join under review, BRY-631, is a `membership_grant_withheld` row with ref `join_expired:<source>`; unique index `idx_deliveries_membership_notice_ref` on `(kind, payload->>'ref')`). The sender (`handlers.MembershipNoticeSender`) resolves the recipient when it sends: the member's current address for the welcome, the board address (`boardNotificationAddress`) for the other three; the welcome row's `email` is informational and the board rows' is empty.

The cancellation kinds (BRY-633, migration 000139) follow the same rules. `membership_cancel_receipt` (to the member: the written notice of the cancellation, with the end date and no refund) and `membership_cancel_board_notice` are queued by `POST /members/me/membership/cancel`; `membership_cancel_undone` by `POST …/undo`; `membership_end_refused` by the daily membership-end job when the member is the club's only active admin. Each is queued once per `payload->>'ref'` (`cancel:<user>:<cancelled_at>`, or `end_refused:<user>:<ends_on>`; unique index `idx_deliveries_membership_cancel_ref`), and `payload.ends_on` carries the end date the email states. The receipt goes to the member's current address, the other three to the board address.

`accounting_fiscal_year_waiting` (BRY-575, migration 000144) tells the treasurer that payments wait for a fiscal year. Like the `membership_*` kinds it has neither parent (the CHECK's `accounting_%` branch), and `user_id` and `email` are empty: the sender resolves the address when it sends. The hourly sweep queues it once per `payload->>'ref'` (unique index `idx_deliveries_fiscal_year_waiting_ref`), and puts a `failed` row back to `pending` only when its error is exactly `accounting.ErrFiscalYearResolved` and the condition holds again; the payload is `ref`, `year`, `state` (`missing` \| `closed` \| `locked`) and, for a period, `period_id`. See invariants.md "A payment waiting for a fiscal year notifies the treasurer once, derived, never stored".

### `stripe_balance_transactions.reporting_category` (CHECK since migration 000117)

```
charge   refund   refund_failure   dispute   dispute_reversal   fee   payout   payout_reversal   other_adjustment
```

Stripe's own `reporting_category` of the balance transaction; `refund_failure` (a refund whose money came back) since migration 000119, which also gave refund failures stored earlier as `other_adjustment` (`stripe_type = 'refund_failure'`) their category. Stripe's finer `type` (`charge`, `payment`, `stripe_fee`, `payout_failure`, ...) is kept verbatim in `stripe_type`, without a CHECK. A category outside this list is stored as `other_adjustment` in `needs_review` with reason `unsupported_category`, so the CHECK never rejects a row Stripe sends.

### `stripe_balance_transactions.status` (CHECK since migration 000117)

```
unbooked   booked   needs_review   dismissed
```

Booking state, set by `accounting.SyncStripeBalance` and `accounting.BookStripeBalance`. `unbooked` rows are ready to book (a charge matched to its attempt, a fee, a refund or refund failure, a dispute or dispute reversal, a payout); `needs_review` rows carry a `review_reason` (CHECK: never NULL while in review); `booked` rows have their posted journal entry (`BookStripeBalance` sets it in the same transaction as the entry; a `payout` row gets its payout's clearing entry from `ClearStripePayouts`); `dismissed` rows were set aside by a person (`DismissStripeTxn`, BRY-466). A row a person booked (`AssignStripeTxnToInvoice`, `AssignStripeTxnToAccount`) is `booked` and keeps its `review_reason`; the booking pass clears it on everything it books from an order, so a `booked` charge with a reason was booked by hand or is a duplicate capture the pass booked with its refund (it keeps the reason it was held under, so it settles nothing). A re-sync reclassifies only `needs_review` rows held for an ingest reason and never touches the others. A row the booking pass held for review (`receivable_not_open`, `imported_no_opening_balance`, `split_mismatch`, `refund_unlinked`, `refund_charge_unbooked`) is left to the booking pass, which retries it on every run; the pass's other refund reasons wait for a person and are never retried. A row a person unassigned (`unassigned`, BRY-467) is held for that person: neither ingest nor the booking pass touches it (`stripeHeldReviewReasons`).

`review_reason` (TEXT, no CHECK):

| Value | Meaning |
|---|---|
| `no_attempt` | A charge without a Stripe payment attempt of the club, by `metadata.attempt_id` on the charge or its PaymentIntent |
| `amount_mismatch` | The charge's amount differs from the attempt's (`round(amount * 100)` øre) |
| `currency` | Not NOK, or not the attempt's currency |
| `dispute_direction` | Set by the booking pass: a dispute that paid the club (amount > 0), or a dispute reversal that took money (amount < 0). Not retried: a person assigns it to an account or dismisses it |
| `dispute_account_missing` | Set by the booking pass: a dispute or dispute reversal cannot be booked because the club's dispute account (`clubs.stripe_dispute_account`, default 7830) is not an active account in its chart. Retried; dismissable by hand. The value `refund_pending_bry446` that held disputes before dispute booking (BRY-446) is gone: migration 000119 moved every row held that way to `refund_legacy` / `unsupported_category`, and migration 000120 hands the safe `refund_legacy` disputes back to the pass |
| `unsupported_category` | A Stripe reporting category Brygge has no booking for |
| `receivable_not_open` | Set by the booking pass: a faktura on the charge's order is already paid, voided or credited (`finance.OpenReceivableSQL`), most likely paid another way too |
| `imported_no_opening_balance` | Set by the booking pass: a faktura on the order is imported and its receivable is not in the GL by the charge's booking date (`finance.ImportedReceivableOpenSQL`) |
| `split_mismatch` | Set by the booking pass: the order's fakturas and lines do not add up to the charge |
| `refund_unlinked` | Set by the booking pass: the charge a refund books against (or the refund a refund failure books against) is not stored yet. Retried |
| `refund_charge_unbooked` | Set by the booking pass: that charge (or refund) is not booked, or held for review on a faktura reason. Retried |
| `refund_origin_dismissed` | Set by the booking pass: that charge (or refund) was dismissed. Waits for a person (assign to an account, or dismiss) |
| `refund_legacy` | Set by migration 000119 on refunds, disputes and refund failures held before refunds were booked. Waits for a person: rebooked (handed to the pass) or dismissed. Migration 000120 already handed back the disputes it could (NOK, no entry, not dismissed, payout not cleared in the books) |
| `refund_failure_settled` | Set by the booking pass: a refund that reopened a faktura failed, and the faktura was paid, credited or booked another way since. Waits for a person |
| `refund_failure_reissued` | Set by the booking pass: a refund that credited a faktura failed after "Ny faktura" issued it again (and the new faktura is not voided), so a debit faktura for the returned money would bill the payer twice. Waits for a person (assign to an account, or dismiss) |
| `refund_split` | Set by the booking pass: the refund cannot be divided over the charge's fakturas exactly (one was voided or credited by hand since, a refund past the charge, or collecting again after a partial was credited). Waits for a person |
| `unassigned` | Set by `UnassignStripeTxn`: a person undid the row's booking. Never retried or reclassified; the person rebooks it (`rebook`, back to `unbooked` for the pass), assigns it or dismisses it. A row booked by hand afterwards keeps it as its manual-booking marker |

### `payment_disputes.status` (TEXT, no CHECK, migration 000120)

Stripe's own word for where the dispute stands, kept as it arrives from the `charge.dispute.*` events:

```
warning_needs_response   warning_under_review   warning_closed   needs_response   under_review   won   lost   charge_refunded   prevented
```

A dispute starts as an inquiry (`warning_*`) that the bank may escalate to a chargeback under the same id (`needs_response`, with a new `evidence_due_by`), or close without taking money (`warning_closed`, which is not final: it can still escalate). `payments.UpsertDispute` only moves a dispute forward: `warning_needs_response` (1) < `warning_under_review` (2) < `warning_closed` (3) < `needs_response` (4) < `under_review` (5) < the end of a chargeback, `won` / `lost` / `charge_refunded` / `prevented` (6), which is final. An event for an earlier rank is ignored; a status this code does not know ranks 0 and is accepted unless the dispute is final; an event with no status keeps the stored one. `reason` is Stripe's reason code (`fraudulent`, `product_not_received`, ...).

`is_charge_refundable` (nullable BOOLEAN) is Stripe's own answer to whether the payment can still be refunded. `payments.OpenDisputeForAttempt` trusts it when present (false blocks a refund, true does not); without it, `needs_response`, `under_review` and `lost` block, and an inquiry (`warning_*`), `won`, `charge_refunded`, `prevented` and an unknown status do not. `notified_phase` (SMALLINT) is the last phase the treasurer was emailed about: 1 an inquiry, 2 a chargeback.

### `stripe_payouts.status` (CHECK since migration 000117)

```
pending   in_transit   paid   failed   canceled
```

Stripe's payout status, refreshed from `GET /v1/payouts/{id}`. It never moves back: `failed` and `canceled` are final, and `paid` only gives way to `failed`. A failed or cancelled payout releases its member transactions (`payout_id` → NULL) unless it was already cleared in the books.

### Stripe payout sweep results (`accounting.StripePayoutSweepResult`, no column)

`ClearStripePayouts` sorts each payout it looks at (and each Stripe deposit no payout matches) into one list, with a Norwegian `reason` shown as is:

| List | Reason (shape) | Meaning |
|---|---|---|
| `cleared` | — | The deposit is booked DR bank / CR Stripe clearing; `journal_entry_id` is the entry |
| `waiting` | `venter på bankinnbetalingen: <beløp> med Stripe-teksten, datert <fra>–<til>` | No deposit matches yet (not imported, or its text misses the descriptor) |
| `waiting` | `Stripe har ikke listet innholdet i utbetalingen ennå – kjør Synk Stripe` | `members_listed_at` is not set |
| `waiting` | `<n> kortbetaling(er) venter på bokføring`, `… til gjennomgang`, `<n> Stripe-gebyr(er) venter på bokføring`, `<n> refusjon(er) venter på bokføring`, `<n> refusjon(er) til gjennomgang`, `<n> tvist(er) venter på bokføring`, `<n> tvist(er) til gjennomgang`, `<n> annen/andre Stripe-transaksjon(er) til gjennomgang` (joined by commas) | Members not yet `booked` or `dismissed` |
| `waiting` | `ingen regnskapsperiode for <dato>`, `regnskapsperioden for <dato> er lukket` | The bank date's period is missing or not open; the sweep never creates one |
| `skipped` | `manuell utbetaling – avstem manuelt` | A manual payout; never cleared automatically |
| `skipped` | `flere Stripe-utbetalinger passer – avstem manuelt`, `flere bankrader passer – avstem manuelt` | The match is not one to one |
| `skipped` | `Stripe-transaksjonene i utbetalingen summerer til <x>, ikke <y> – avstem manuelt` | The stored members' `net_ore` does not add up to the payout |
| `skipped` | `ingen Stripe-utbetaling med dette beløpet rundt denne datoen – kjør Synk Stripe` | A Stripe deposit (no `payout_id` in the item) no candidate payout matches |
| `failed` | `kunne ikke bokføres – se loggen` | Posting failed; logged, retried by the next sweep |

`error` is set when the sweep itself could not run. Tildel's `provider_payout_reason` uses the same texts, and `klar – avstemmes ved neste synk` for a payout the next sweep will clear; `provider_payout_by_hand` is set for the `skipped` cases, which a person clears from Tildel (below). A skipped deposit is reported on every sweep until it is booked or dismissed; dismissing it silences the report.

### Manual Stripe payout clearing 409 codes (no column)

`POST /accounting/stripe/payouts/{payoutID}/clear` answers 409 with one of these as `code`. All but `busy` are refusals (`accounting.StripeClearRefusal.Code`, with a Norwegian `reason` where the sweep has one); `busy` is `ErrStripeSyncBusy`. The SPA words each in the treasurer's locale.

| Code | Meaning |
|---|---|
| `not_stripe_deposit` | The bank row does not carry the club's Stripe descriptor (or the club does not use Stripe); a Vipps settlement is this too |
| `bank_row_not_eligible` | The row is booked, dismissed, refund-paired or provisional |
| `amount_mismatch` | The row is not the payout's amount to the øre |
| `payout_not_clearable` | The payout is cleared already, not `paid`, or not NOK |
| `members_open` | A member is not `booked` or `dismissed`; the body carries `open_members` |
| `members_not_listed` | An automatic payout whose members Stripe has not listed yet (run Synk Stripe) |
| `balance_open` | A manual payout while a balance row that could have funded it (no `payout_id`, available by its arrival) is not `booked` or `dismissed`; the body carries `open_balance` |
| `no_period` | No fiscal period covers the bank date (none is created) |
| `period_closed` | The bank date's period is not open |
| `reference_period` | The bank date lies in a reference year (BRY-418): the deposit is never booked there. The sweep reports it as waiting with a Norwegian reason |
| `busy` | Another Stripe sync or booking of the club still holds its slot after a 5 s wait (`ErrStripeSyncBusy`) |

The manual assigns (assign-invoice, assign-invoice-multi, assign-account, assign-account-group) and pair-transfer answer 409 `provider_payout`, with `provider` (`vipps` / `stripe`) and `bank_row_id`, for a provider payout deposit.

### Par som overføring refusals (`POST /accounting/bank-rows/pair-transfer`, BRY-672)

409 `{error, code}`, `accounting.TransferRefusalError`; `error` is a Norwegian (nynorsk) sentence, and the SPA words each code as `admin.bankReconcile.transfer.refused.<code>`. Checked in this order, after `provider_payout`; nothing is kept on any of them.

| Code | Meaning |
|------|---------|
| `row_booked` | One row is already booked (also the loser of a race with another booking) |
| `row_dismissed` | One row is dismissed; a dismissed row cannot be paired as a transfer |
| `row_refund_paired` | One row is paired as a refund |
| `row_provisional` | One row is a provisional in-flight row; export the statement again |
| `transfer_same_account` | Both rows are on the same bank account |
| `transfer_same_sign` | Both rows go out, or both come in |
| `row_has_kid` | The incoming row carries the KID of one of the club's fakturas (`kid_number` or in its text, any faktura state): a faktura payment, not a transfer |
| `transfer_amount_mismatch` | The amounts differ (compared in øre) |
| `transfer_dates_apart` | The dates are more than 14 days apart |
| `transfer_crosses_period` | The later date's fiscal period does not cover the earlier date |
| `period_closed` | That period is closed |
| `period_locked` | That period is locked |

Then 409 `reference_period` from the journal guard (a bank-to-bank entry is never a cost). 400 for anything but two distinct row ids, 404 for a row that is not the club's.

`PATCH /accounting/bank-import/{importID}/account` answers 409 `reassign_collides_transfer` when an entry linked from the import already has a line on the target account (a transfer between the two would book DR and CR on one account).

The faktura assigns of a bank row (assign-invoice, assign-invoice-multi) and of a Vipps charge (`POST /accounting/vipps-charges/{rowID}/assign-invoice`), and the legacy Vipps reconcile confirm, answer 409 `invoice_credited` with a Norwegian `error` when the faktura is credited in full (`accounting.ErrInvoiceCredited`, BRY-508), 409 `invoice_not_debt` when it is a credit note (`accounting.ErrInvoiceNotDebt`) and 409 `invoice_voided` when it is voided (`accounting.ErrInvoiceVoided`, BRY-523); nothing is booked. The confirm also answers 409 `vipps_row_booked` when one of its Vipps rows is already booked or gone (`accounting.ErrVippsRowAlreadyBooked`), 409 `vipps_preview_stale` when its `bank_in` line names another account than the deposit's import holds now (`accounting.ErrVippsPreviewStale`, BRY-674: the import was reassigned after the preview; load the preview again), 400 `vipps_confirm_bank_line` when its lines do not carry the deposit as exactly one `bank_in` debit or post another line to a bank account (the cash range or any of the club's import or configured bank accounts; `accounting.ErrVippsConfirmBankLine`), and 409 `settlement_invoice_overpaid` when its lines link one faktura more than once or credit it above its total plus 1 kr (`accounting.ErrSettlementInvoiceOverpaid`). A faktura already paid or with a booked row recorded against it is a plain 400 carrying the message. `POST /accounting/vipps-charges/{rowID}/unassign` answers 409 `charge_in_settlement` (`accounting.ErrVippsChargeInSettlement`) for a charge booked with its Vipps settlement: undo the settlement from the bank row. It answers 409 `charge_in_cleared_settlement` (`accounting.ErrVippsChargeInClearedSettlement`, BRY-555) for a posted charge whose settlement has a posted clearing (payout row or deposit on a posted entry); the body carries `error` (a Norwegian sentence naming the clearing to undo first), `settlement_number`, `msn` and `bank_row_id` (the deposit whose `POST /bank-rows/{rowID}/unassign` undoes the clearing; omitted when no bank row carries it), and nothing is changed. `POST /accounting/journal/{entryID}/void` answers the same code for such a charge's entry, and 409 `vipps_settlement_entry` (`accounting.ErrVippsSettlementEntry`) for a Vipps settlement's fee entry (a payout entry is bank-linked: 409 `bank_entry`); the body carries `error`, a Norwegian sentence. Voiding the entry of a Vipps charge that is not refused releases the charge to the Vipps queue. The Stripe assign answers `invoice_credited` and `invoice_not_debt` in its `StripeTxnRefusal` (table above); a voided faktura is its `invoice_settled`. Imported fakturas without an opening balance answer 409 `imported_no_opening_balance` on the same routes.

### «Angre bilag» refusals (`POST /accounting/bank-rows/{rowID}/unassign`, BRY-735, no column)

The undo of a booked bank row answers 409 with one of these as `code` and a Norwegian `error` (`accounting.BankUndoRefusal`, ACC-22); nothing is changed. `GET /accounting/bank-rows/{rowID}/unassign-preview` reports the same code as `refusal_code` (with `refusal`) in a 200, and both answer 409 `not_booked` for a row with no bilag. Any other failure is 500 `internal error` (logged).

| Code | Meaning |
|---|---|
| `period_closed` | A posted bilag of the booking is in a closed or locked year (also `errors.Is(err, ErrPeriodClosed)`) |
| `reference_period` | A posted bilag is in a reference year and is not a cost entry (also `ErrReferencePeriod`) |
| `power_round` | A power billing round, draft or issued, counts the row, or a supplier invoice linked to the bilag or row |
| `provider_entry` | The bilag also books a card refund (`payment_refunds`) or a non-payout Stripe balance transaction |
| `faktura_credit` | A faktura the undo would reopen has a live credit note (`credits_invoice_id`) |
| `faktura_refund` | A faktura the undo would reopen has a card refund (`refund_documents`) |
| `faktura_membership` | A faktura the undo would reopen is a join faktura (`purpose = 'membership_join'`): its payment granted the membership, and there is no safe revoke |
| `row_changed` | Under the row lock the row no longer carries the bilag read before (another undo or a rebooking won); reload and try again |

### Stripe dismissal reasons (`stripe_balance_transactions.dismissed_reason`, no CHECK)

`accounting.IsValidStripeDismissReason`: `booked_manually` (booked another way, e.g. a ledger entry), `test_transaction`, `unidentifiable`, `refund_or_credit`, `duplicate`. The bank-row vocabulary (`internal_transfer`, `bounced`, ...) does not apply to a balance transaction and is refused. The column has no separate note: a note is stored after the code as `<reason>: <note>` (`splitStripeDismissal` reads it back), which is why the dev-query view masks the column.

### Order refund refusal codes (no column)

`POST /admin/orders/{orderID}/refund` (BRY-497) answers 409 with `code`, or 502 when Stripe refuses; `RefundRefusal` in `payments/refunds.go`. The refusal is made before anything is stored.

| Code | Meaning |
|---|---|
| `not_supported` | The attempt's provider does not implement `payments.Refunder` (Vipps, until BRY-14) |
| `not_captured` | The attempt is not `captured` |
| `disputed` | The attempt has an open dispute (`payments.OpenDisputeForAttempt`) |
| `amount_exceeds_refundable` | The amount is more than the attempt's amount less its `requested` and `succeeded` refunds (also when nothing is left) |
| `recollect_after_partial` | `outcome` `recollect` after any refund of the attempt, or when a credit note already exists among the fakturas' refund documents |
| `request_key_reused` | The request key is stored for another attempt or amount |
| `refund_failed` | 502, not 409: Stripe refused the refund; `reason` is Stripe's code (e.g. `charge_disputed`) and the row is `failed` |

A 400 is a request that is wrong whatever the state (no reason, a reason over 500 characters, a non-positive or sub-øre amount, a malformed key, an unknown `outcome`, or an `outcome` on a partial refund, a payment that paid no faktura or a duplicate capture); 404 an order or attempt the club does not have. A 202 (`awaiting_confirmation`) is not an error: Stripe's answer is not known yet.

### Refund and dispute states in the lists (no column, BRY-498)

Computed by the list handlers (`handlers/refund_surface.go`, `harbor_payments.go`); the SPA chooses a chip from them (`frontend/src/lib/refundState.ts`, `RefundStateChip.vue`).

| Field | Values | Meaning |
|---|---|---|
| `refund_state` (payment overview, faktura list, member invoice list) | `none`, `partial`, `full` | How much of the payment (overview: the confirmed refunds of the attempt that paid the order) or of the faktura (lists: its live refund credit notes, less debit fakturas failed refunds issued) went back to the card |
| `credit_state` (faktura list, in addition to the manual credit states) | `refund`, `refunded` | `refund`: a credit note a card refund issued (never `credit_owed`); `refunded`: a faktura whose refund credit notes add up to its total |
| `dispute_status` (payment overview, faktura list) | Stripe's `payment_disputes.status` | The latest dispute of the payment. Chip: `needs_response`, `under_review`, `warning_needs_response`, `warning_under_review` read *Omstridt*; `lost` *Tvist tapt*; `won` *Tvist vunnet*; the rest (`warning_closed`, `charge_refunded`, `prevented`, unknown) show no chip |

Member invoice status (`portal.invoices.status.*`) gained `refunded` (a faktura with `refund_state` `full`) and `refund_credit_note` (a credit note with `refund_document`).

### "Ny faktura" refusal codes (no column)

`POST /admin/financials/invoices/{invoiceID}/reissue-after-refund` (BRY-498) answers 409 with `code`; `accounting.ReissueRefusal`. A faktura that does not exist (or an id that is not a uuid) is 404.

| Code | Meaning |
|---|---|
| `not_refunded` | `accounting.ReissueEligible` fails, or the faktura is voided: it is a credit note, its live `credit` refund documents do not equal its total (not refunded, refunded in part, only reopened by a recollect), or it has a `refail_invoice` document (its refund failed and was billed again) |
| `already_reissued` | `invoices.reissued_as_invoice_id` names a faktura that is not voided |

### Manual Stripe transaction action codes (no column)

`StripeTxnItem.allowed_actions` (`GET /accounting/stripe/transactions?status=needs_review|dismissed|booked`) lists, per row, what the server accepts now: `assign_invoice`, `assign_account`, `dismiss`, `undismiss`, `unassign`, `rebook` (`accounting.stripeAllowedActions`; the matrix is in the accounting README). The six `POST /accounting/stripe/transactions/{txnID}/…` actions answer 409 with one of these as `code` and a Norwegian `reason` (`accounting.StripeTxnRefusal`), or `busy` (`ErrStripeSyncBusy`):

| Code | Meaning |
|---|---|
| `not_allowed` | The action is not one the row's category, status and review reason allow (a dismissed row must be undismissed first) |
| `amount_mismatch` | The charge is not the faktura total to the øre |
| `invoice_settled` | The faktura cannot take the payment: voided, paid, a booked payment recorded against it, or imported without its opening balance by the booking date |
| `invoice_credited` | The faktura is credited in full (a live credit note links to it, or its refunds' credit notes add up to its total): a payment assigned to it would credit 1500 twice (BRY-508) |
| `invoice_not_debt` | The faktura is a credit note (total not positive): money owed back, so no payment can be assigned to it (BRY-508) |
| `period_closed` | The booking date's fiscal period is closed or locked; for an unassign, the period of the entry being voided |
| `reference_period` | The booking date (or, for an unassign, the entry being voided) is in a reference year, which takes cost bookings only (BRY-418); a Stripe row never is one |
| `already_booked` | The row has its journal entry (unassign it first) |
| `payout_cleared` | Assign, undismiss or unassign of a row whose payout is cleared in the books (only dismiss remains; undo the payout's bank deposit in Tildel first) |
| `use_bank_unassign` | Unassign of a `payout` / `payout_reversal` row: its entry is the payout clearing, undone from the bank deposit (`UnassignBankRow`) |
| `refund_booked` | Unassign of a charge with a booked refund (`refunded_ore` > 0): undo the refund first |
| `credit_note_issued` | Unassign of a refund that issued credit notes (or of a refund failure that issued a debit faktura): issued documents stand (ACC-9); correct with a new faktura |
| `faktura_settled_since` | Unassign of a refund that reopened a faktura which has been paid, credited or booked another way since |
| `invalid_reason` | Not a Stripe dismissal reason |
| `invalid_account` | The account does not exist, is inactive, or is excluded (1500, 2900, a provider clearing account, 19xx or a bank account the club uses) |
| `busy` | Another Stripe sync or booking of the club still holds its slot after a 5 s wait |

A rebook answers 200 with `outcome` (`booked`, `needs_review` with the pass's review `reason`, `deferred` with `period_closed` / `no_period`, `failed`): the row is released either way, and what the pass did is reported, not refused.

### Ledger void 409 codes (no column)

`POST /accounting/journal/{entryID}/void` (`VoidLedgerEntry`) answers 409 `period_closed` for a closed or locked period 409 `stripe_entry` (with a Norwegian `reason`) for an entry sourced to a Stripe balance transaction (`source_table = 'stripe_balance_transactions'`, `ErrStripeSourcedEntry`): it is undone from the Stripe row (`unassign`); and 409 `bank_entry` (with a Norwegian `reason`) for an entry a bank row or a Stripe payout points at (`ErrBankLinkedEntry`): it is undone in Tildel (`UnassignBankRow`), which also releases the row, its faktura and the payout. Vipps charge entries are not refused.

### Admin user-lifecycle refusal codes (no column)

The `/admin/users` writes answer these as `{error, code}` (BRD-9, BRD-10). The SPA words the first two in the admin's locale (`userLifecycleErrorKey`, `admin.users.lastAdminError` / `adminRequiredError`).

| `code` | Status | Meaning |
|---|---|---|
| `last_admin` | 409 | The change (delete, deactivate, demote, or processing the GDPR deletion) would leave the club with no active admin. Nothing is changed. |
| `admin_required` | 403 | A non-admin caller acted on a member who holds `admin`, or granted the role (role change, create). The delete route itself is admin-only and answers the gate's plain 403. |
| `mailbox_deprovision_failed` | 502 | `DELETE /admin/users/{id}`: the member's Stalwart mailbox could not be removed, so the erasure was rolled back. Retry. |

### Membership join codes (no column, BRY-629)

The public join routes (`handlers/join.go`) answer refusals as `{error, code}`.

| `code` | Status | Route | Meaning |
|---|---|---|---|
| `terms_not_accepted` | 400 | `POST /join` | `accept_terms` was not true. |
| `legal_document_stale` | 409 | `POST /join` | `consent_versions` was sent and a required document's version in it is not the club's current one (or is missing). The body carries the current `versions`; nothing is stored. Same code as `POST /members/me/consent`. |
| `unsupported_media_type` | 415 | `POST /join`, `POST /join/confirm` (and `POST /auth/magic-link`, `POST /auth/verify`, `POST /auth/verify/peek`, `POST /contact`, BRY-660) | The body is not declared `application/json`. |
| `join_closed` | 409 | `POST /join`, `POST /join/confirm` | Joining is not open (see the reasons below). A confirm refused this way leaves the token usable until it expires. |
| `join_token_invalid` | 410 | `POST /join/confirm` | No application of this club has the token (never issued, another club's, or purged). |
| `join_token_used` | 410 | `POST /join/confirm` | The application was already confirmed. |
| `join_token_expired` | 410 | `POST /join/confirm` | The 24 hours are up. |
| `rejoin_blocked` | 409 | `POST /join/confirm` | The board marked the address "can't rejoin" (`users.rejoin_blocked`, BRD-15) after the request; nothing is changed and the token is spent. |
| `already_member` | 409 | `POST /join/confirm` | The address became an active user with another role after the request; nothing is created and the token is spent. |
| `rate_limit_unavailable` | 503 | `POST /join`, `POST /contact`, and the strict login routes: `POST /auth/magic-link`, `GET`/`POST /auth/verify`, `POST /auth/passkeys/login/begin`, `POST /auth/passkeys/login/finish`; and `POST /auth/verify/peek` (its own `login-peek:` limiter, BRY-660) | The per-IP limiter could not read Redis; the route fails closed (with `Retry-After: 60`) and the handler is not reached (BRY-662). |
| `address_query_invalid` | 400 | `GET /join/address-search` | `q` is not 3 to 100 characters after trimming and collapsing spaces; the register is not called. |
| `not_applicant` | 409 | `POST /join/bank-invoice` | The signed-in user holds no `applicant` role (or is deactivated); nothing is issued. |
| `no_pending_join` | 409 | `POST /join/bank-invoice` | The applicant has no owed join faktura and no pending join order to bill (it was paid, or the join expired). |
| `payment_in_progress` | 409 | `POST /join/bank-invoice` | The join order has an `authorized` or `captured` payment attempt, or a `created` one younger than Stripe's checkout session lifetime; nothing is issued. |

`GET /join/address-search` never answers an error for the register itself: a register error or timeout is 200 `{addresses: [], fallback: true}`, and the form moves to manual entry.

#### `address_verified` on `users` and `membership_applications` (migration 000140, BRY-639)

| Value | Meaning |
|---|---|
| `true` | The street, postal code and city are the Kartverket register's, re-looked up by the server from the picked id; `address_kommunenummer` and `address_verified_at` are set, and `is_local` was derived from the municipality, unless the club had no `municipality_codes` (then `is_local = false` means unknown). |
| `false` | The address was typed by hand, or the register could not confirm the picked id. Residency is unknown: `is_local` is stored `false` for the board to settle. |
| `NULL` (`users` only) | The address predates the check, was entered or edited by the board or the member, or was erased. Editing a verified address resets it to `NULL` (trigger `users_clear_stale_address_verification`). |

The address id the form sends (`address_id`) is `v:<kommunenummer>:<adressekode>:<nummer>:<bokstav>` for a street address (vegadresse) and `m:<kommunenummer>:<gnr>:<bnr>:<fnr>:<undernummer>` for a cadastral one (matrikkeladresse); an empty last part means none.

The public checkout answers 409 `order_locked` to `POST /checkout/{token}/lines` and `DELETE /checkout/{token}/lines/{lineID}` on an order with a `purpose` (fixed content; see invariants.md).

`GET /join/confirm/{token}` answers 200 `{valid: false, code}` with the three `join_token_*` codes instead of refusing.

`GET /join/status` lists why joining is closed in `missing`: `club` (no clubs row for `CLUB_SLUG`), `price_item_unset` (`clubs.join_price_item_id` is NULL), `price_item_other_club`, `price_item_inactive`, `price_item_not_flat` (`pricing_kind` is not `flat`), and the type of every required legal document (`privacy`, `statutes`, `harbour_rules`, `terms_of_sale`) the club has not published. Empty when open. The `membership.join_requested` audit `outcome` values are listed in [audit-actions.md](audit-actions.md#membership-join).

### Cross-site request refusal (no column, BRY-660)

`crossOriginGuard` (`cmd/api/crossorigin.go`, Go's `http.CrossOriginProtection`) answers before any route or rate limiter under `/api/v1`. Its body has `error` only, no `code`.

| `error` | Status | Route | Meaning |
|---|---|---|---|
| `cross_site_request` | 403 | Every POST, PUT, PATCH and DELETE under `/api/v1` except `POST /vipps/webhooks`, `POST /stripe/webhooks`, `POST /unsubscribe` and `/dev/query` | The browser marked the request `Sec-Fetch-Site: cross-site` or `same-site`, or (without that header) sent an `Origin` whose host is not the request's, and the Origin is not `FRONTEND_URL`. The handler is not reached and no rate-limit budget is spent. |

### Login link codes (no column, BRY-658, BRY-660)

`POST /auth/verify` and `POST /auth/verify/peek` refuse a token as `{error, code}` with 410; the peek's refusal carries no `account`.

| `code` | Meaning |
|---|---|
| `login_token_invalid` | No link has the token, or the link's address is no active person user of its club (deactivated since the link was sent). |
| `login_token_used` | The link has logged in once already. |
| `login_token_expired` | The 15 minutes are up. |

### Applicant and membership-end codes (no column, BRY-628, BRY-633)

| `code` | Status | Where | Meaning |
|---|---|---|---|
| `membership_not_completed` | 403 | Any session route not in `middleware.ApplicantRoutes` | The session's only role is `applicant`: the join is not paid yet (`middleware.ErrMembershipNotCompleted`). The SPA sends the user to `/join/complete`. |
| `membership_ended` | 409 | `POST /members/me/membership/undo` | The member has been deactivated, so the cancellation can no longer be undone; the board reactivates instead. |
| `membership_ended` | (skip code) | `POST /admin/financials/invoices/bulk` result, `skipped[].code` | The member's `membership_ends_on` is before the fiscal period's `start_date`, so no faktura was made; `ends_on` carries the date (`skipMembershipEnded`). |

### Club settings 400 codes (no column)

`PATCH /admin/settings/site` answers a refused value as `{error, code}` when the SPA words it next to the field; other refusals are a plain `{error}`.

| `code` | Status | Meaning |
|---|---|---|
| `invalid_vipps_portal_url` | 400 | `vipps_portal_url` is not an `https` address on exactly `portal.vippsmobilepay.com` (or has userinfo, a port, a fragment, whitespace, or is over 200 characters). Nothing is changed. The SPA shows `admin.economySettings.vippsPortalUrlInvalid`. |

### `power_usage.source` (migration 000147, BRY-721)

```
manual   import   meter
```

CHECK `power_usage_source_check`. `manual` is the harbor master's quick entry, the only source today. `import` (a file of readings) and `meter` (smart meters) are reserved; nothing writes them yet. The constants are `power.SourceManual`, `power.SourceImport` and `power.SourceMeter`; the OpenAPI enum of `PowerUsage.source` lists the same three.

### `power_billing_rounds.status` (CHECK since migration 000148, BRY-722)

```
draft   issued
```

`PowerPreview.warnings` (no column, BRY-737) lists `invoice_kwh_overlap` when two ticked invoices with kWh bill overlapping usage while the round uses the invoices' kWh. `PowerPreview.purchased_kwh_source` (no column, BRY-737) is `manual` (typed on the round), `invoices` (the ticked supplier invoices' kWh) or `''` (none yet, or an issued round). A club has at most one `draft` (partial unique index). `issued` is final: the issue snapshot columns are set (CHECK `power_billing_rounds_issued_complete`) and nothing changes the row again. The constants are `power.RoundDraft` and `power.RoundIssued`; the OpenAPI enum of `PowerRound.status` lists the same two. `PowerPreview.missing` lists `cost` and `purchased_kwh` (no column).

### Power refusal codes (no column, BRY-721)

`/admin/power/outlets` and `/admin/power/usage` answer a refused write as `{error, code}`. 400: `invalid_label` (1 to 40 characters, no control characters), `invalid_note` (over 500 characters), `invalid_kwh` (not above 0, or above 100000), `invalid_date` (not YYYY-MM-DD, a reading date after tomorrow, or a release before the assignment). 404: `not_found`, `member_not_found` (not a person in the caller's club). 409: `label_taken` (case-blind, per club), `outlet_assigned` (the outlet has an active assignment: to assign it again, to make it inactive, or to enter a reading for another member), `outlet_not_assigned`, `outlet_inactive`, `outlet_ambiguous` (the member has more than one active outlet and the entry named none), `duplicate_reading` (the outlet has a reading on that date), `usage_billed` (a faktura billed the row), `reading_before_assignment` (the reading date is before the outlet's active assignment began). Billing (BRY-722), behind the money gate: 400 `invalid_settings` (markup 0 to 1000 %, minimum 0 or more, supplier text at most 100 characters), `invalid_period` (the first round without a start, or an end before the start), `invalid_amount` (a manual cost below 0), `bank_row_not_candidate` (not an outgoing row matching the supplier text in the cost window), `invoice_not_candidate` (BRY-737: a supplier invoice with no amount or kWh, or whose usage does not overlap the period); 404 `not_found`; 409 `round_exists` (a draft round exists), `round_issued`, `bank_row_taken` (the row counts in another round), `bank_row_invoice_counted` (the row paid a supplier invoice a round counts), `invoice_taken` (the invoice counts in another round), `invoice_bank_row_counted` (the bank row that paid the invoice counts in another round), `no_cost`, `no_purchased_kwh`, `preview_changed` (the preview the treasurer saw no longer holds), `nothing_to_bill` (no member reaches the minimum). Bank rows: `POST /accounting/bank-rows/{id}/dismiss` answers 409 `power_round_bank_row` for a row a power round counts (`accounting.ErrBankRowInPowerRound`; worded in Tildel from `power.errors.power_round_bank_row`). The constants are `power.Code*`; the SPA words each under `power.errors.<code>` (`POWER_ERROR_CODES` in `composables/usePower.ts`).

### `supplier_invoices.parse_source` (migration 000149, BRY-730)

```
parsed   manual
```

CHECK `supplier_invoices_parse_source_check`. `parsed`: a parser read the fields from the PDF's text. `manual`: no parser recognised the PDF, or a person entered or corrected the fields (every manual edit sets it). The constants are `supplierinvoice.SourceParsed` and `SourceManual`; the OpenAPI enum of `SupplierInvoice.parse_source` lists the same two. `suppliers.parser_key` and `supplier_invoices.parser_key` hold a parser's `Key()` (`fjordkraft`) or `''`.

### `supplier_invoices.parse_error` (migration 000151, BRY-731)

```
''   no_text   timeout   failed
```

CHECK `supplier_invoices_parse_error_check`. Why the PDF's text was not read; the invoice then waits for manual entry. `''`: it was read (or no parser knew the layout). `no_text`: a scan, or a file the reader cannot open. `timeout`: the reading child was killed after 15 s. `failed`: the child died, usually at its memory limit. The constants are `supplierinvoice.ParseError*`; the SPA words them under `admin.supplierInvoices.parseError.<value>`.

### Supplier invoice status (derived, no column, BRY-730)

```
incomplete   unmatched   reference   booked
```

Computed on every read (`supplierinvoice.statusSQL`), in this order: `booked` when the linked bilag (`journal_entry_id`) is posted; `incomplete` when the supplier, invoice number, invoice date, due date or amount is missing (`missing` names them: `supplier`, `invoice_number`, `invoice_date`, `due_date`, `amount`); `reference` when the invoice date is in a reference year; else `unmatched`. `GET /accounting/supplier-invoices?status=` filters on it.

### Supplier invoice refusal codes (no column, BRY-730)

`/accounting/supplier-invoices` and `/accounting/suppliers` answer a refused write as `{error, code}`. 400: `invalid_name` (1 to 100 characters, no control characters), `invalid_account` (not an active expense account of the club), `invalid_number` (over 40 characters), `invalid_date` (not YYYY-MM-DD), `invalid_amount` (not above 0, or above 10 000 000), `invalid_kid` (not digits, or over 25), `invalid_kwh`, `invalid_period` (one end only, or the end before the start). 404: `not_found`, `supplier_not_found`. 409: `name_taken`, `duplicate_number` (with `existing_id`), `invoice_booked`, `invoice_counted` (BRY-737: a power billing round counts the invoice; its amount, kWh and period cannot change, nor can it be deleted), `supplier_has_invoices`. An upload answers per file in `results[]`: `status` `created`|`duplicate`|`refused` with `code` `duplicate_pdf`, `duplicate_number`, `file_too_large`, `not_pdf`, `unreadable`, `upload_failed` or `internal`; the whole request is refused with 400 `no_files`, `too_many_files` (over 20) or `upload_too_large` (over 60 MB). The constants are `supplierinvoice.Code*`.

`POST /accounting/supplier-invoices/confirm` (BRY-731) answers 400 `invalid_items` (not 1 to 100 items) for the whole request, else one result per item: `status` `booked` (a new bilag), `linked` (the row was booked in Tildel before; the invoice is linked to that bilag) or `refused`, with `code` `not_found`, `invoice_booked`, `invoice_incomplete`, `reference_period`, `supplier_account_missing`, `invalid_account`, `bank_row_not_candidate` (the row no longer fits the invoice, or is named twice in the request), `bank_row_taken`, `invoice_bank_row_counted` (BRY-737: a power round counts the invoice and another round the bank row), `booking_refused` (the Tildel booking's own refusal, its message in `error`: a closed or missing year, a provider payout row), `voucher_unavailable` (the PDF could not be read from the object store) or `internal`. `voucher` is `attached` (the PDF is now the bilag's voucher), `kept` (the bilag had one) `none` (no voucher allowed) or `failed` (the booking stands, but the PDF copy, made after the commit, could not be stored or linked). The SPA words every code under `admin.supplierInvoices.errors.<code>` (`SUPPLIER_INVOICE_ERROR_CODES` in `composables/useSupplierInvoices.ts`).

### `broadcasts.status` (migration 000069)

```
pending   complete
```

Lifecycle of a bulk send. Set to `pending` on enqueue; the delivery worker flips it to `complete` once no delivery remains `pending`/`sending`. Per-recipient failures stay visible on the delivery rows — the parent still completes. Constants in `backend/internal/broadcast/store.go` (`BroadcastPending`, `BroadcastComplete`).

### `broadcast_deliveries.status` (migration 000069)

```
pending   sending   sent   failed
```

Per-recipient delivery state. `pending` → claimed by the worker (`sending`) → `sent` or, after the retry cap, `failed`. A transient failure goes back to `pending` for reclaim. Constants in `backend/internal/broadcast/store.go` (`DeliveryPending`, `DeliverySending`, `DeliverySent`, `DeliveryFailed`).

---

## Mapping tables

### Category → revenue GL code

Source: `revenueAccountMap` in `backend/internal/accounting/revenue_accounts.go`. One map serves invoice sync, Vipps per-charge, Vipps auto-assign, the order split and the price hints.

| Key (payment_type or category) | GL code | Name (NS 4102) |
|---|---|---|
| `dues` (payment_type) | 3100 | Medlemskontingent |
| `membership` (price_items.category) | 3100 | Medlemskontingent — same account, different vocab |
| `harbor_membership` | 3110 | Havneavgift |
| `slip_fee` | 3120 | Plassleie |
| `electricity` | 3130 | Strøm |
| `booking` (payment_type) | 3200 | Gjestehavninntekter |
| `seasonal_rental` | 3120 | Plassleie (seasonal slip rent) |
| `guest` | 3200 | Gjestehavninntekter |
| `motorhome` | 3210 | Bobil/campingplass, kept apart from 3200 because it may be taxed differently under MVA |
| `room_hire` | 3220 | Lokalleie |
| `merchandise`, `service` | 3300 | Salgs- og tjenesteinntekter (seeded name; clubs seeded earlier keep "Salgsinntekter" until a treasurer renames it in Kontoplan) |
| `other` | 3900 | Andre inntekter |

Fallback when no entry matches: `fallbackRevenueCode = "3900"` (Andre inntekter), through `RevenueAccountOrFallback` on the paths that must book the money (invoice sync, including the residual, no-line and uncategorised-line cases; Vipps per-charge; order split). Invoice sync reads the category stored on each `invoice_lines` row at issue (`finance.LineCategorySQL`), falling back to the price item's current category only for a line that never stored one; every line with a price item stores it (migration 000111). `RevenueAccount` returns the code and whether the category is known; Vipps auto-assign and the price hints use it so an unknown category is never auto-booked or hinted. `TestRevenueAccountResolver` lists every key.

`PriceCategoryAccount(category)` resolves a price-item category (the ten keys in `PriceItemCategories`, the same set the price-item handlers accept) to its default account through `RevenueAccount`. Payment-type-only keys (`dues`, `booking`, `merchandise`) are not price-item categories and resolve to nothing. The accounts list (`GET /admin/accounting/accounts`) uses it to show, per account, the price items and categories that book there by default.

Every code in this table must exist in `DefaultKontoplan()`. `TestCategoryMapsResolveToDefaultKontoplan` enforces that. A code missing from the chart makes `CreateJournalEntry` fail with "account not found", and sync silently counts the invoice as skipped. That happened to 3130, 3210 and 3220 until migration `000099` (BRY-361).

### Fixed GL account constants

Source: `backend/internal/accounting/sync.go`, `revenue_accounts.go` and `vippsreconcile.go`.

| Constant | Code | Name |
|---|---|---|
| `bankAccountCode` | 1920 | Bankkonto drift |
| `receivablesAccountCode` | 1500 | Kundefordringer |
| `fallbackRevenueCode` | 3900 | Andre inntekter (fallback for every payment path; **not 2900**, see `invariants.md`) |
| `vippsFeeAccountCode` | 7700 | Bankgebyrer — default of `clubs.payment_fee_account`, which books fees for every provider |
| `vippsClearingAccountCode` | 2900 | Annen kortsiktig gjeld (legacy — kept as a constant for report compatibility, but **no new lines route here**) |

`clubs.stripe_clearing_account` defaults to **1580** Til gode betalingsformidler (Stripe), an asset in `DefaultKontoplan()` that migration 000114 seeded into every existing chart that lacked it. It holds card payments until Stripe pays them out: a charge debits it gross and credits it Stripe's fee, a fee transaction credits it, the payout clears it (`ClearStripePayouts`: DR bank / CR 1580). `clubs.stripe_payout_descriptor` (000117, default `(?i)stripe`) is the Go regular expression that recognises a Stripe payout in the bank text: matched against a deposit's description or counterpart, in Go, never in SQL.

### Price-item unit → i18n key

Source: `unitKeys` in `frontend/src/composables/usePricing.ts`.

| Unit | i18n key |
|---|---|
| `once` | `admin.pricing.unitOnce` |
| `year` | `admin.pricing.unitYear` |
| `season` | `admin.pricing.unitSeason` |
| `day` | `admin.pricing.unitDay` |
| `night` | `admin.pricing.unitNight` |
| `hour` | `admin.pricing.unitHour` |

Unknown units fall back to literal `/${unit}` so a new unit-string surfaces visibly in the UI.

### Vipps row types (CSV column `row_type`)

Source: `VippsRowType` constants in `backend/internal/accounting/vippsimport.go`.

```
payout      The "Utbetaling planlagt" row — carries settlement_number
belastning  Customer charge — amount > 0, customer_name + message set
fee         Vipps gebyr — amount < 0
other       Anything else (refunds, reversals) — left for manual review
```

`vipps_import_rows.auto_assign_rule` (CHECK, migration 000103, BRY-340) records which auto-assign rule booked a charge: `member_invoice` or `price_item`. NULL means a human booked it, or it is unbooked.

The reconciliation cascade groups `belastning` and `fee` rows by `booking_date` matching the payout row's date.

Report API rows (`vipps_imports.filename` "Vipps Report API …") map onto the same vocabulary through `classifyReportFunds`. A `capture` becomes `belastning`, the settlement payout (reference `Utb. <n> Vippsnr <msn>`) becomes `payout` with its settlement number, and the fees retained from the settlement become the per-settlement `fee` row (negative amount). The fees report's per-charge lines are also `fee` rows, but they carry their value in `fee` with `amount` 0, so they don't double-count. Report rows imported as `other` before BRY-337 are reclassified by `RepairVippsReportRows`. `message` holds the entry type for Report rows only, and the payer's free text for CSV rows, which is why the repair never touches CSV rows.

---

## What to do when

- **Adding a new `payment_type` enum value**: migration adds the value to the Postgres enum, update `revenueAccountMap`, update this doc, update `internal/handlers/invoices.go` if the new type changes invoice flow.
- **Adding a new `price_items.category` string**: no migration needed, but you must update `revenueAccountMap`, `PriceItemCategories`, the handlers' `validCategories`, `frontend/src/lib/priceCategories.ts`, `TestRevenueAccountResolver`, and this doc. Otherwise the new category routes to 3900 and the SPA shows the raw string.
- **Adding a new `resource_type`**: migration adds the value, then audit `frontend/src/views/BookView.vue` and any reservations chart filter for vocabulary mismatches (see the `bobil_spot` cautionary tale).
- **Adding a new `transaction_source`**: only audit-relevant filters in cash-flow and reconciliation depend on this; mostly safe.

When in doubt: `grep -r "<new-value>" backend/ frontend/` after the migration lands — every usage site should be intentional, not accidental.
