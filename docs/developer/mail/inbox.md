# Role-gated shared inbox

A role-gated shared inbox lets the club's board read and reply to the role mailboxes (`leiar@`, `kasserar@`, `styre@`, …) from the admin portal at `/admin/inbox`, without each member needing personal webmail credentials. Access converges automatically from the `user_roles` table — when a Brygge user is granted `treasurer`, they gain access to `kasserar@`; when the role is revoked, access drops within ~5 minutes.

Parent issue: [DIL-275](https://linear.app/dillonteknisk/issue/DIL-275). Sub-phases: DIL-276 (reconciler), DIL-277 (read UI), DIL-278 (send), DIL-321 (user provisioning), DIL-322 (secret hashing).

This doc is the **operational + design reference** for the feature. For day-to-day Stalwart admin (DKIM, role-mailbox primitives, deliverability) see [setup.md](setup.md). For Stalwart 0.15's protocol quirks see [stalwart-internals.md](stalwart-internals.md).

---

## Components

```
                ┌───────────────────────────────────────────────────────┐
                │                       brygge                          │
                │                                                       │
  user logs in  │  ┌──────────────────────┐                             │
   (magic link) │  │ UserProvisioner      │ ── creates Stalwart         │
        ─────────▶ │ (DIL-321)            │    principal `bu<12hex>@    │
                │  │                      │    <club_domain>` + bcrypt  │
                │  └──────────────────────┘    secret in DB             │
                │                                                       │
  role granted  │  ┌──────────────────────┐                             │
   on user      │  │ Reconciler (DIL-276) │ ── JMAP Mailbox/set         │
        ─────────▶ │ event + 5-min cron   │    shareWith on the role    │
                │  └──────────────────────┘    principal's Inbox        │
                │                                                       │
  user opens    │  ┌──────────────────────┐                             │
   /admin/inbox │  │ InboxHandler         │ ── authenticates JMAP as    │
        ─────────▶ │ (DIL-277)            │    the user; cross-account  │
                │  │  read + mark/archive │    Mailbox/get on the role  │
                │  └──────────────────────┘    account (Stalwart honors │
                │                              shareWith)               │
                │                                                       │
  user clicks   │  ┌──────────────────────┐                             │
   reply        │  │ InboxHandler.Send    │ ── authenticates JMAP as    │
        ─────────▶ │ (DIL-278)            │    the SHARED principal     │
                │  │  TOTP-fresh gate     │    (kasserar) using its     │
                │  └──────────────────────┘    service password         │
                │                                                       │
                └───────────────────────────────────────────────────────┘
```

**Two parallel auth tracks:**

- **User authenticates as themselves** for *reading* — Stalwart's `shareWith` grants cross-account access, so the user's JMAP session includes the shared accounts they have rights to.
- **Backend authenticates as the shared principal** for *sending* — outbound mail must be `From: kasserar@…` and JMAP submission requires acting as the account that owns the message. The `X-Brygge-Actor: <user-id>` header preserves accountability.

Why two tracks? Because Stalwart 0.15 doesn't support an OAuth grant that lets admin mint tokens for other principals (verified — both `password` and `token-exchange` grants return `invalid_grant`). The simplest path that actually works is per-principal Basic auth, with service passwords for the shared accounts kept in a root-owned file outside `/nix/store`. See [stalwart-internals.md § auth model](stalwart-internals.md#auth-model) for the full backstory.

---

## Spec format

The role → mailbox mapping lives in `terraform/terraform.tfvars.json` under `board_mailboxes`:

```json
{
  "board_mailboxes": [
    {
      "address": "kasserar@klokkarvikbaatlag.no",
      "role": "treasurer",
      "display_name": "Kasserar",
      "type": "shared",
      "send_as": true,
      "bcc_members": false,
      "managed": true
    },
    ...
  ]
}
```

Fields:

| Field | Notes |
|---|---|
| `address` | Full email at the club's mail domain. Must match a Stalwart principal (provisioned by `stalwart-mailbox-config.service`). |
| `role` | A value of the `user_role` Postgres enum. Holders of this role get reader/contributor `shareWith` on the address's Inbox. |
| `display_name` | Short sidebar label and the principal's Stalwart `description`. The sender name is `mail.SenderName`: club name first, then this label (`"<club name> – Kasserar"`); the uppercased club slug stands in when the club name is unset. |
| `from_brand_only` | When `true`, the sender name is the bare club name (for the general mailbox, e.g. `post@`). Default `false`. |
| `receives_bounces` | When `true`, this mailbox is the envelope sender (Return-Path) of the app's own SMTP mail, so DSNs and remote bounces land here. At most one entry, and only `type = "shared"` (evaluation fails otherwise). With none flagged, bounces go to `postmaster@`. See [setup.md § Where bounces for app mail go](setup.md#where-bounces-for-app-mail-go). Default `false`. |
| `type` | `"shared"` for portal-readable mailboxes. `"list"` for pure forwarding aliases (not touched by the reconciler). |
| `send_as` | Reserved for DIL-278 future polish — account-level delegation, not currently honored at JMAP layer. |
| `bcc_members` | When `true`, outgoing sends include every role-holder as Bcc (each gets a personal copy). |
| `managed` | When `false`, the reconciler skips the address entirely — useful for legacy mailboxes you don't want auto-managed. |
| `read_only` | When `true`, role holders get `mayReadItems` and `maySetSeen` only, and the inbox API answers 403 to send, archive and attachment upload. Used by the `dmarc-reports@` entry below; leave it off for board mailboxes. Default `false`. |

The flake reads this file directly via `lib.fakeHash` style `tfvars = builtins.fromJSON …` and threads `boardMailboxes` through `clubConfig` into `nix/host.nix`. Editing the file and `nix run .#deploy` is the deploy flow; no `tf-apply` needed for this side of things (DNS records aren't affected).

### The dmarc-reports@ entry (BRY-713)

`nix/host.nix` appends one entry to `/etc/brygge/board-mailboxes.json` for every club, so admins read the DMARC aggregate reports in `/admin/inbox` ([ADR MAIL-7](../../adr/mail.md#mail-7-admins-read-dmarc-reports-in-the-admin-inbox-read-only)):

```json
{ "address": "dmarc-reports@<domain>", "role": "admin", "display_name": "DMARC reports",
  "type": "shared", "send_as": false, "bcc_members": false, "managed": true, "read_only": true }
```

- It is not in tfvars, and a tfvars entry for the same address fails evaluation.
- `stalwart-mailbox-config` makes the principal itself, as an individual mailbox ([ADR MAIL-6](../../adr/mail.md#mail-6-dmarc-reports-is-its-own-mailbox-and-report-parsing-stays-off-until-the-stalwart-upgrade)). Its board-mailbox loop skips this entry, so the principal is never made a group and its secret is never replaced from the loop.
- The unit copies the secret from `/etc/stalwart/dmarc-reports-password` into `board-mailbox-passwords.json` on every run (`copied dmarc-reports secret to the inbox password map` when it changes), so the reconciler can log in as `dmarc-reports`.
- Only users with the `admin` role see it (`hasInboxRole` matches the role exactly), with `mayReadItems` and `maySetSeen`. `can_send_as` is `false` and `read_only` is `true` in `GET /mailboxes`; the SPA hides reply and archive for it.

---

## Reconciler

**File**: `backend/internal/mail/reconciler.go`.

Goal: the `shareWith` set on each shared mailbox's Inbox should equal `{ user_id ∈ users with the mapped role AND a provisioned Stalwart principal }`, with reader+contributor rights (`mayReadItems` and `maySetSeen` only for a `read_only` mailbox).

Triggers:

- **Role change hook** — fires from `HandleUpdateUserRoles` and `createUserCommon` (admin user CRUD). Detached goroutine; failures don't block the HTTP response.
- **5-minute cron** — `time.NewTicker` in `cmd/api/main.go`. Catches any drift from missed hooks, manual Stalwart edits, or Stalwart restarts mid-apply.
- **Boot-time pass** — runs once 30 s after `brygge.service` starts.

Each cycle:

1. Build an index of `name → JMAP id` from admin's `Principal/get` (admin can enumerate principals even though it can't act on other accounts).
2. For each managed `type=shared` mailbox in the spec:
   1. Query `user_roles` for users holding the mapped role; JOIN `user_mail_credentials` so only users with a Stalwart principal participate.
   2. Build `shareWith: { jmap_id: ShareRights{...} }`.
   3. Authenticate JMAP as the shared principal using the password from `/etc/stalwart/board-mailbox-passwords.json`, and list its folders.
   4. **Identity sync**: `Identity/get`, then `Identity/set` the name of every Identity whose email is the mailbox address to `mail.SenderName(...)` when it differs (logs `renamed identity`). This runs before the hash check because the name is not part of the hash. A failure only warns; the ACL reconcile carries on.
   5. Compute a canonical SHA-256 hash of folders + shares. If it matches `mailbox_sync_state.applied_hash`, skip (no-op).
   6. `Mailbox/set { shareWith }` on every folder to apply.
   7. Update `mailbox_sync_state` with new hash + timestamp; write `inbox.acl_changed` audit row.

Failures land in `mailbox_sync_state.last_error` and re-attempt on the next cycle.

`BRYGGE_RECONCILER_DRY_RUN=1` in `/etc/brygge/env` short-circuits the JMAP writes and logs `dry-run: would apply ACLs address=… desired_hash=… members=N` and `dry-run: would rename identity`. Useful during cutover; flip off once the desired hash looks right.

The reconciler gets the same `CLUB_SLUG` / `CLUB_NAME` values as `InboxHandler`, so the Identity name always equals the From name the app sends.

### shareWith rights (RFC 8621 §2.5)

Each grant carries:

```go
ShareRights{
    MayReadItems:   true,
    MaySetSeen:     true,
    MaySetKeywords: true,
    MayAddItems:    true,
    MayRemoveItems: true,
}
```

A `read_only` mailbox (`dmarc-reports@`) gets `MayReadItems` and `MaySetSeen` only (`mail.ShareRightsFor`). In Stalwart 0.15.5 `maySetSeen` is the same ACL as `maySetKeywords` (`Acl::ModifyItems`), so the grant also allows other keyword and flag changes, but no add, move or delete. The API is the real limit: it refuses send, archive and upload, and its mark-read sets only `$seen`. Users never hold JMAP credentials for the mailbox ([stalwart-internals.md](stalwart-internals.md#mailboxset-sharewith)). Changing the flag changes the hash, so the next pass re-applies.

Field names match RFC 8621 exactly. `mayRead` (no `Items`) is invalid; Stalwart rejects it. See [stalwart-internals.md § Mailbox/set shareWith](stalwart-internals.md#mailboxset-sharewith).

---

## Per-user Stalwart provisioning

**File**: `backend/internal/mail/user_provisioner.go`. **Migration**: `000046_user_mail_credentials.up.sql`.

For the reconciler to share a mailbox with a user, the user needs a Stalwart principal — Brygge's user-row alone isn't enough. Provisioning happens in two paths:

1. **Lazy (preferred)**: on first successful magic-link verify, a detached goroutine calls `EnsureUserPrincipal`. Login latency unaffected.
2. **Eager**: when admin assigns any role in `boardMailboxRoles` (chair, vice_chair, treasurer, harbor_master, secretary, board, and admin for `dmarc-reports@`), synchronous. So an admin can add a treasurer who's never logged in and the reconciler's next pass populates `shareWith` immediately.
3. **On inbox use** (BRY-698): when an `/inbox` request finds no stored credential, `userJMAP` calls `EnsureUserPrincipalByID` and then runs the reconciler's role hook, so the shared-mailbox grants follow at once. This covers a passkey login (which does not provision) and the credentials migration 000146 cleared. The `/inbox` routes are role-gated, so no applicant gets a principal this way. The reconcile pass runs in the background, so the first load after a re-provisioning can show a shared mailbox with empty counts, or not at all, until the grants land and the SPA polls again (seconds).

All call `EnsureUserPrincipal(ctx, userID, email)`. The slow path holds a per-user lock (`userLocks`, which a waiter leaves when its context ends) and checks for a row again under it, so two concurrent calls for one user cannot store a password Stalwart no longer accepts, and calls for different users do not wait for each other:

1. Look up `user_mail_credentials` — if a row exists, return.
2. Build slug `bu<first-12-hex-of-userID>` (Stalwart's principal-name validator rejects dashes; alphanumeric only — see [stalwart-internals.md](stalwart-internals.md#principal-name-constraints)).
3. Generate 32-char URL-safe password via `crypto/rand`.
4. **bcrypt-hash** the password before sending (admin REST POST persists `secrets` verbatim — see [stalwart-internals.md § secret hashing](stalwart-internals.md#secret-hashing-on-create-vs-patch)).
5. Create the Stalwart principal with `type=individual`, `name=slug`, `emails=[slug@<club_domain>]`, `description="Brygge user"` and `urls=["urn:brygge:managed-by:brygge-user", "urn:brygge:user:<user uuid>"]`. The user's real email (e.g. `@gmail.com`) is NOT used for Stalwart — only on the Brygge side; the user uuid in `urls` is the non-PII correlator back to Brygge. See [stalwart-internals.md § email domain validation](stalwart-internals.md#email-domain-validation).
6. Encrypt the plaintext password with the keyring's mail-credential subkey of `TOTP_ENCRYPTION_KEY` (`keyring.MailCredentials().Encrypt`) and INSERT into `user_mail_credentials`.
7. Audit `user.mail_provisioned`.

When the principal already exists (a reclaimed orphan, or a user whose row 000146 cleared), its password is replaced with one PATCH `{"action": "set", "field": "secrets"}`. It never adds and then removes a temporary secret ([BRY-687](../security/crypto-inventory.md); `TestEnsureUserPrincipalByIDReclaimsExistingPrincipal`).

At every boot `ConvergePrincipalMetadata` walks `user_mail_credentials`, reads each `bu…` principal and PATCHes `description` / `urls` only where they differ, so principals created before this shape (whose description carried the user's real email and a `managed_by` marker) converge once and later boots are read-only. A reclaimed orphan (step 2 finds an existing principal) is converged the same way.

`Credentials(ctx, userID)` is the read-back: decrypt and return for use in the user-facing JMAP read path.

Deletion (`DeleteUserPrincipal`) fires from `HandleDeleteUser`, which always anonymises the user row in place and never deletes it, so nothing cascades: the call removes the Stalwart principal and then deletes the `user_mail_credentials` row itself, and is idempotent (a principal already gone is not an error). It runs last inside the delete's transaction; if Stalwart cannot remove the principal the delete answers 502 `mailbox_deprovision_failed` and changes nothing (see [member-lifecycle.md](../security/member-lifecycle.md#the-mailbox)). The GDPR deletion and the purge sweep do not remove the mailbox yet.

---

## Read path (DIL-277)

**File**: `backend/internal/handlers/inbox.go`. **Routes**: under `/api/v1/admin/inbox/...`, role-gated to `{chair, vice_chair, treasurer, harbor_master, secretary, board, admin}` + the standard admin TOTP 12 h step-up.

- `GET /mailboxes` — lists shared mailboxes the caller has access to, with unread counts. The handler iterates the spec, filters by `auth.hasRole(spec.role)`, fetches counts via JMAP `Mailbox/get` on each shared account using the user's session.
- `GET /:address/folders` — lists the JMAP folders that actually exist on the mailbox (id-less: `name`, `role`, `unread`, `total`), reusing `ListMailboxes`. Sorted Inbox-first then by the standard system order (BRY-190). The SPA renders these as expandable subrows under each mailbox; selecting one passes its role (or name) back as the `folder` param below.
- `GET /:address/threads?cursor=&q=&folder=` — paginated thread list. `Email/query` with `inMailbox` filter; reduces to one row per `threadId`. `folder` is a role or name resolved by `resolveFolder` (`pickFolder` matches role first, then name); an empty/`inbox`/unknown selector falls back to the Inbox so a stale URL never 404s.
- `GET /:address/threads/:thread_id` — full message list. `Thread/get` → `Email/get` with `bodyValues`. Body HTML is sent raw; the SPA sanitises with DOMPurify on render.
- `POST /:address/threads/:thread_id/mark_read?read=true|false` — toggles `$seen` on the *latest* email only (Gmail-style thread semantics).
- `POST /:address/threads/:thread_id/archive` — moves every email in the thread to the Archive folder via `Mailbox/set`. `resolveArchive` creates the Archive folder on demand (Stalwart only auto-creates Inbox on principal init, so the first archive from a mailbox has to create it — same on-demand pattern as Drafts/Sent on first send).

A `read_only` mailbox (`dmarc-reports@`) answers 403 `mailbox is read-only` on archive, send and blob upload (`authorizeWrite`). `sendAsPrincipal` refuses it too, so the bulk delivery worker cannot send as it either. Read, folders, threads, mark-read and attachment download work as for a board mailbox.

Per-address auth re-check: `authorize()` reads `claims.Roles` from the session and matches against `spec.role` on every request. URL-decodes `:address` via `url.PathUnescape` (chi v5 doesn't auto-decode percent-encoded `@`).

---

## Send path (DIL-278)

**File**: same handler. **Route**: `POST /:address/send`, gated additionally with `RequireFreshTOTP(10 * time.Minute)` — same posture as void-invoice / delete-user, since outbound mail is irreversible.

Payload:

```json
{
  "to": [{"name": "...", "email": "..."}],
  "cc": [...],
  "subject": "Re: …",
  "body_text": "...",
  "body_html": "...",
  "in_reply_to": "<Message-ID>"
}
```

Flow:

1. `authorize()` — role check + spec lookup.
2. Look up the shared principal's service password in `passwords` map.
3. Build a JMAP client authenticated as the shared principal.
4. `resolveSendMailboxes`: get accountId + Drafts/Sent ids. Stalwart 0.15 only auto-creates Inbox on principal init — Drafts/Sent are created on-demand via `Mailbox/set { create }` first time we send from a mailbox.
5. `resolveIdentity`: `Identity/get` and pick the one whose email matches the shared address (or first available). `EmailSubmission/set` requires `identityId`.
6. Build the From name with `mail.SenderName` (`"<club name> – Kasserar"`, or the bare club name with `from_brand_only`). The app sets this name on every message itself, so its sends never depend on the Identity's stored name; the SPA's `from_name` (auto-signature) comes from the same function.
7. If `spec.bcc_members` is true, query for every user with the role and add to Bcc.
8. `Email/set { create: {tmp: ...} }` + `EmailSubmission/set { create: {sub: {emailId: "#tmp", identityId, envelope}}, onSuccessUpdateEmail: {Drafts→null, Sent→true} }` — moves the message from Drafts to Sent atomically on success.
9. Audit `inbox.message_sent` with `target_address`, `recipient_count`, `in_reply_to`, `message_id`, `bcc_members`, `actor_id`.

The Email/set body shape has several gotchas — see [stalwart-internals.md § Email/set](stalwart-internals.md#emailset-create-body-shape).

---

## Deploy gate

**File**: `nix/host.nix` — `systemd.services.brygge-inbox-validate`.

Runs as the `brygge` user *between* `stalwart-mailbox-config.service` and `brygge.service`. Validates:

- `/etc/stalwart/board-mailbox-passwords.json` is readable by `brygge` (catches `/etc/stalwart` traversal-perm regressions).
- Every managed `type=shared` mailbox in the spec has a password entry. A `read_only` entry (`dmarc-reports@`) without one only logs a `WARN`: the board inbox does not wait for the DMARC report mailbox.

A failure here propagates through the systemd dependency chain → `brygge.service` doesn't start → `deploy-rs` activation exits non-zero → magic-rollback reverts. **No silent half-working state.** This was a deliberate design choice — a `WRN` line in journald is too easy to miss.

If the validate unit fails, `systemctl status brygge-inbox-validate` carries the exact error (which mailbox is missing a password, which file isn't readable as which user, etc.).

---

## Verification recipes

After a deploy, re-trigger user provisioning to pick up the latest provisioner behaviour:

```bash
sudo -u postgres psql brygge -c "TRUNCATE user_mail_credentials;"

TOKEN="probe-$(cat /proc/sys/kernel/random/uuid)"
sudo -u postgres psql brygge -c \
  "INSERT INTO magic_links (token_hash, email, club_id, expires_at, used)
     SELECT encode(sha256(convert_to('$TOKEN', 'UTF8')), 'hex'), u.email, u.club_id, now() + interval '15 min', false
       FROM users u WHERE u.email = '<your-email>';"

curl -sS -o /dev/null -w 'verify=%{http_code}\n' \
  -H 'Content-Type: application/json' -d "{\"token\":\"$TOKEN\"}" \
  "https://<domain>/api/v1/auth/verify"
```

Inspect the resulting Stalwart principal (should be `bu<12hex>` with `bu…@<club_domain>` synthetic email, bcrypt-hashed secret, `description: "Brygge user"`, and `urls` holding `urn:brygge:managed-by:brygge-user` plus `urn:brygge:user:<user uuid>`):

```bash
ADMIN=$(cat /etc/stalwart/admin-password)
SLUG=$(sudo -u postgres psql -tA brygge -c "SELECT jmap_user FROM user_mail_credentials LIMIT 1;")
curl -fsS -u "admin:$ADMIN" "http://127.0.0.1:8088/api/principal/$SLUG" | jq
```

Confirm a shared mailbox's `shareWith` after assigning a role:

```bash
PW=$(sudo -u brygge jq -r '."kasserar@klokkarvikbaatlag.no"' /etc/stalwart/board-mailbox-passwords.json)
curl -fsS -u "kasserar:$PW" -X POST -H 'Content-Type: application/json' \
  http://127.0.0.1:8088/jmap/ \
  -d '{"using":["urn:ietf:params:jmap:core","urn:ietf:params:jmap:mail"],
       "methodCalls":[["Mailbox/get",{"accountId":"<kasserar-jmap-id>","properties":["id","name","role","shareWith"]},"0"]]}' \
  | jq '.methodResponses[0][1].list[] | select(.role=="inbox")'
```

Check sync state in Postgres:

```bash
sudo -u postgres psql brygge -c \
  "SELECT address, applied_hash IS NOT NULL AS applied, last_error
     FROM mailbox_sync_state;"
```

Tail logs during reconcile / send:

```bash
journalctl -u brygge -f | grep -E 'inbox|jmap|reconciler|provisioner'
```

---

## Operational gotchas

- **First send from a mailbox** triggers Drafts + Sent folder creation. Watch for the `created Drafts folder on demand` / `created Sent folder on demand` INFO lines on the first reply — subsequent sends are silent.
- **Service-password regeneration**: `stalwart-mailbox-config.service` generates passwords on first run only (presence-check in the JSON map). Force a rotation by removing the address's entry from the file before redeploy.
- **JMAP IDs are NOT the admin REST IDs**. `Principal/get` returns alphabetic ids (`f`, `i`); admin REST returns numeric (`5`, `7`). The reconciler uses JMAP ids for `shareWith`; do not mix them. Cross-reference with `jmap_user` in `user_mail_credentials` for users.
- **Re-provisioning** (`TRUNCATE user_mail_credentials`): only DROPS the Brygge-side credential row. The Stalwart principal stays; `EnsureUserPrincipal` detects it (`principalExists`) and rotates the secret in place via PATCH. The user's JMAP id stays the same, so existing `shareWith` grants remain valid.
- **Principal `description` becomes a sender name.** Stalwart creates an account's default JMAP Identity on the first `Identity/get`, names it after the principal's `description`, and never updates it. Identities are per account and ACL-shared users can't read or use a shared mailbox's Identities, so the Identity is used by a session logged in *as* the shared principal (webmail with its service credentials). That is why descriptions are plain display text and ownership markers live in `urls` (`urn:brygge:managed-by:brygge-tf` / `…:brygge-user`), and why the reconciler renames each shared mailbox's Identity to `mail.SenderName`.
- **A new mailbox's Identity starts with the bare label.** Whichever client first calls `Identity/get` (usually the reconciler itself) creates it with the plain `display_name`; the reconciler renames it to the full sender name within one tick.
- **bcc_members fan-out**: each role member gets a personal copy of every outbound message. Off by default; enable per-mailbox in tfvars when the board wants the audit trail.

---

## Related

- [setup.md](setup.md) — base Stalwart setup, role mailboxes, deliverability foundations.
- [stalwart-internals.md](stalwart-internals.md) — Stalwart 0.15 protocol quirks (admin REST, JMAP, password hashing).
- [bimi.md](bimi.md) — BIMI logo rendering (depends on DKIM/DMARC from setup.md).
- Parent [DIL-275](https://linear.app/dillonteknisk/issue/DIL-275) — comprehensive session-context comment at the bottom captures everything discovered during DIL-276 → DIL-278.
