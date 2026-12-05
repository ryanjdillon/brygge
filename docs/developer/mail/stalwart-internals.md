# Stalwart 0.15 — protocol quirks reference

This is a focused reference for the Stalwart-specific behaviours Brygge's code depends on. **Read this when something at the JMAP/admin-REST layer fails unexpectedly**, not for first-time setup (see [setup.md](setup.md)) or feature design (see [inbox.md](inbox.md)).

Everything below was discovered by probing the running 0.15.x build on `mail.klokkarvikbaatlag.no`. None of it is in Stalwart's official docs at the time of writing — when you upgrade Stalwart, re-verify the same probes.

---

## Auth model

### Admin REST

Authenticate with HTTP Basic against the bootstrap admin (`/etc/stalwart/admin-password`) or any principal that holds the `admin` role. The base URL is `http://127.0.0.1:8088`. Useful endpoints:

- `GET /api/principal/<name>` — read a principal. Returns 200 with `{"data": {...}}` on hit, 200 with `{"data": null}` on miss (NOT 404). Brygge's `LookupPrincipal` handles both shapes.
- `POST /api/principal` — create.
- `PATCH /api/principal/<name>` — update via patch-action array: `[{"action": "set", "field": "secrets", "value": [...]}]`.
- `DELETE /api/principal/<name>` — delete.
- `GET /api/principal` — list all.

### JMAP

Path: **`/jmap/`** (trailing slash, no `/api` suffix). The standard discovery endpoint is `/jmap/session` and its `apiUrl` field points to `/jmap/`. Use HTTP Basic; bearer tokens are not supported on this build (see [§ no OAuth grant](#no-oauth-grant)).

A JMAP session is scoped to the authenticated principal: the `session.accounts` map only includes that principal's own account, plus any accounts that have granted the principal `shareWith` access. **Admin auth does not enumerate other accounts** — admin's session lists only the admin account.

This is the central constraint that drives Brygge's auth design: to act on `kasserar@`'s mailbox, you have to authenticate as `kasserar` (or as a principal that's been `shareWith`'d on `kasserar`'s mailboxes).

### No OAuth grant

Neither standard OAuth flow works for admin-as-other-principal token mint on this build:

```bash
# Both return: {"error":"invalid_grant"}
curl -isS -X POST -H 'Content-Type: application/x-www-form-urlencoded' \
  http://127.0.0.1:8088/auth/token \
  -d 'grant_type=password&username=<other>&password=<other-pw>'

curl -isS -u "admin:$ADMIN" -X POST \
  -H 'Content-Type: application/x-www-form-urlencoded' \
  http://127.0.0.1:8088/auth/token \
  -d 'grant_type=urn:ietf:params:oauth:grant-type:token-exchange&subject_token=<other>&subject_token_type=urn:ietf:params:oauth:token-type:access_token'
```

Stalwart 0.15 may support other OAuth shapes, but neither password-grant nor token-exchange of the above forms returns a token. Practical consequence: Brygge stores a service password per shared principal at `/etc/stalwart/board-mailbox-passwords.json` (root:brygge 0640) and authenticates as the principal directly. Same pattern as the long-existing `relay@` account.

---

## Principal-name constraints

Stalwart validates principal names. **Empirically allowed**: lowercase alphanumeric. **Empirically rejected**: dashes (probe showed silent-but-failed POST).

Brygge's user-principal slug is `bu<12hex>` (e.g. `bu7d674b4b002c`) — alphanumeric, 14 chars, derived from the first 12 hex chars of the user's UUIDv4. Earlier versions used `bu-<12hex>` and the POST appeared to succeed but the principal never materialised because of the silent envelope error pattern (see § next section).

Other characters not verified — when in doubt, stick to `[a-z0-9]`.

---

## Error envelope inside 200 OK

The admin REST API sometimes returns `200 OK` with a JSON body of the shape:

```json
{"error": "notFound", "item": "example.invalid"}
```

This happens when the request was well-formed but Stalwart rejected the operation — e.g. POSTing a principal whose email isn't on a domain Stalwart serves. **Status-code-only checks miss this entirely.**

Brygge's `AdminClient.doJSON` parses the envelope:

```go
if len(raw) > 0 {
    var env struct {
        Error string `json:"error"`
        Item  string `json:"item"`
    }
    if json.Unmarshal(raw, &env) == nil && env.Error != "" {
        return fmt.Errorf("stalwart %s %s: %s (%s)", method, path, env.Error, env.Item)
    }
}
```

Any future direct admin-REST call must do the same. The naïve `if resp.StatusCode >= 400 { ... }` pattern is silently broken.

---

## Email domain validation

Stalwart only accepts a principal's `emails` array containing addresses on a domain it actually serves. POSTing a principal with `emails: ["foo@gmail.com"]` returns the error envelope `{"error":"notFound","item":"gmail.com"}`.

For Brygge user provisioning, the user's real address (whatever they typed at signup) lives in `users.email` and is used by Brygge's auth flow (magic links). The Stalwart principal carries a synthetic local address `<slug>@<club_domain>` — see `UserProvisioner.createPrincipal`. The user authenticates JMAP by `name` (slug) + password; their real email plays no role on the Stalwart side.

---

## Secret hashing on create vs PATCH

When you POST a principal with `secrets: ["plaintext"]`, Stalwart persists the value **verbatim** in RocksDB. No server-side hashing.

When you PATCH the same field on an existing principal with `[{"action":"set","field":"secrets","value":["plaintext"]}]`, Stalwart **does** hash server-side (to `$6$...$...` SHA-512-crypt format).

This is asymmetric and undocumented. Two principal-creation paths in the repo handled it differently before it was noticed:

- `stalwart-relay-account.service` pre-hashes with `mkpasswd -sm bcrypt` before its POST. Survived fine.
- `UserProvisioner` initially POSTed plaintext for principal creation, then PATCHed plaintext on rotation. The first-time-created principals had plaintext-in-RocksDB until the next rotation hashed it. DIL-322 fixed this — both `createPrincipal` and `setSecret` now bcrypt the password with `golang.org/x/crypto/bcrypt` before sending. Stalwart accepts the `$2a$10$…` bcrypt format alongside SHA-512-crypt.

---

## Folder auto-creation

When a principal is first created, Stalwart only auto-creates the **Inbox** folder. Drafts, Sent, Trash, etc. are created lazily as JMAP clients write to them — Bulwark and Thunderbird do this on first compose. A server-side flow like Brygge's send path has to create them itself via `Mailbox/set { create: { mboxid1: { name: "Drafts", role: "drafts" }}}` (`JMAPClient.CreateMailbox` does this idempotently — re-runs find the existing folder and skip).

This bit DIL-278's send path on first reply — the `Email/set` was rejecting with `invalidProperties` because the resolved `Drafts`/`Sent` IDs were empty.

---

## JMAP / RFC 8621 — body shape gotchas

### `Email/set` create body shape

Stalwart's enforcement of RFC 8621 §4.1 is strict. Things that tripped DIL-278:

1. **Custom headers go via property-name patches, not a `headers` array.**

   ```json
   // ❌ Wrong — `headers` is read-only on Email
   { "headers": [{"name": "X-Brygge-Actor", "value": "<uid>"}] }

   // ✅ Right — property-name patch syntax
   { "header:X-Brygge-Actor:asText": "<uid>" }
   ```

   The form suffixes (`asText`, `asRaw`, `asAddresses`, `asMessageIds`, `asDate`, `asURLs`) come from RFC 8621 §4.1.2.3. Use `asText` for arbitrary free-form custom headers.

2. **Reply-To is a proper property**, not a custom header.

   ```json
   { "replyTo": [{"email": "kasserar@…"}] }
   ```

3. **`charset` belongs on the BodyPart**, not the EmailBodyValue. AND **must not appear on inline parts** (those that reference `partId` + `bodyValues`). Stalwart's exact rejection:

   ```
   Email/set: invalidProperties: Cannot specify a character set
   when providing a "partId". [textBody/charset]
   ```

   The charset of inline bodies is implicit UTF-8 from the JSON string in `bodyValues`. `charset` is only valid on parts that reference a `blobId` (uploaded attachments).

   ```json
   // ❌ Wrong on both sides
   {
     "bodyValues": { "text": { "value": "...", "charset": "utf-8" } },
     "textBody":   [{ "partId": "text", "type": "text/plain", "charset": "utf-8" }]
   }

   // ✅ Right
   {
     "bodyValues": { "text": { "value": "..." } },
     "textBody":   [{ "partId": "text", "type": "text/plain" }]
   }
   ```

4. **Mailbox role values are lowercase strings**: `"inbox"`, `"drafts"`, `"sent"`, `"archive"`, `"trash"`, `"junk"`. The id strings themselves are alphabetic (see [§ ID encoding](#id-encoding)).

5. **The error envelope on `Email/set`** includes a `notCreated.<id>.properties` array listing exactly which fields the server rejected. Surface it in your error messages — otherwise every iteration costs a journald round-trip:

   ```go
   var emailSet struct {
       NotCreated map[string]struct {
           Type        string   `json:"type"`
           Description string   `json:"description"`
           Properties  []string `json:"properties"`
       } `json:"notCreated"`
   }
   ```

### `EmailSubmission/set` requirements

Both `emailId` and `identityId` are required (RFC 8621 §7.2). Missing identityId is the most common omission — the JMAP `Identity` object represents a "valid sender" for the account, and Stalwart auto-creates a default one per principal but you still have to look it up:

```go
identities, _ := jmap.ListIdentities(ctx, accountID)  // Identity/get with submission capability
// Pick the one whose email matches the From address, else the first available.
```

The default Identity is created lazily, on the account's first `Identity/get`, with `name` copied from the principal's `description` (`crates/jmap/src/identity/get.rs` in 0.15.5). It is never updated afterwards — changing the description later does not rename it. Rename it with `Identity/set { update: { <id>: { name } } }` (`JMAPClient.SetIdentityName`, which surfaces `notUpdated.<id>.description`). So a principal's `description` must be display text: anything put there (a provisioning marker, a personal email) ends up as the From name of every client that sends with the default Identity. Brygge keeps ownership markers in the principal's `urls` list instead.

The `emailId` can use JMAP's creation-id back-reference (`"#tmp"`) when chained after an `Email/set { create: { tmp: ... } }` in the same request — Stalwart honours this correctly.

### `Mailbox/set` shareWith

Per RFC 8621 §2.5, rights are named **with** the `Items` suffix where applicable:

```json
{
  "shareWith": {
    "<jmap-account-id>": {
      "mayReadItems": true,
      "mayAddItems": true,
      "mayRemoveItems": true,
      "maySetSeen": true,
      "maySetKeywords": true,
      "mayCreateChild": false,
      "mayRename": false,
      "mayDelete": false,
      "maySubmit": false
    }
  }
}
```

`mayRead` (without `Items`) is invalid — DIL-276 caught this with the verbatim error `Invalid permission "mayRead"`.

`maySetSeen` and `maySetKeywords` are one ACL in 0.15.5: both map to `Acl::ModifyItems` (`crates/jmap-proto/src/object/mailbox.rs:455`). A grant of `maySetSeen` alone therefore also allows any other keyword or flag change. The read-only `dmarc-reports@` grant (`mayReadItems` + `maySetSeen`, BRY-713) relies on the API for the narrower limit: Brygge sets only `$seen` and refuses send, archive and upload, and users never hold JMAP credentials for the mailbox.

`maySubmit` is per-mailbox right, NOT the same as account-level send delegation. There's no per-mailbox `send_as` in RFC 8621; the closest equivalent is to authenticate as the shared principal directly when sending. The spec's `send_as` flag is currently unenforced — it'll be re-examined for DIL-279.

---

## ID encoding

Stalwart uses **two different ID encodings** for principals depending on which surface you ask:

- **Admin REST** returns numeric IDs: `"id": 5`, `"id": 7`.
- **JMAP** returns short alphabetic IDs: `"f"`, `"i"`, `"m"`.

These are different representations of the same principal. `shareWith` and any JMAP method's `accountId` must use the alphabetic form. The admin REST `LookupPrincipal` returns the numeric form, which is useless for JMAP — Brygge resolves both via JMAP `Principal/get` (which returns alphabetic) and discards the admin numeric.

Same principle: `Mailbox.id` is alphabetic too (e.g. Inbox is `"a"` typically).

---

## Probes for verification

When something at the protocol layer fails, run these from the server to triangulate:

```bash
ADMIN=$(cat /etc/stalwart/admin-password)

# Discovery: what does the JMAP session look like for admin?
curl -fsS -u "admin:$ADMIN" http://127.0.0.1:8088/jmap/session | jq '{apiUrl, accounts: (.accounts | keys), primaryAccounts}'

# Probe a principal directly (replace <slug>)
curl -fsS -u "admin:$ADMIN" http://127.0.0.1:8088/api/principal/<slug> | jq

# Enumerate all principals via JMAP (admin can see them even though it can't act on them)
curl -fsS -u "admin:$ADMIN" -X POST -H 'Content-Type: application/json' \
  http://127.0.0.1:8088/jmap/ \
  -d '{"using":["urn:ietf:params:jmap:core","urn:ietf:params:jmap:principals"],
       "methodCalls":[["Principal/get",{"accountId":"<admin-account-id>","properties":["id","name","email","type"]},"0"]]}' \
  | jq '.methodResponses[0][1].list'

# Authenticate AS a shared principal and check its mailboxes
PW=$(sudo -u brygge jq -r '."kasserar@klokkarvikbaatlag.no"' /etc/stalwart/board-mailbox-passwords.json)
curl -fsS -u "kasserar:$PW" http://127.0.0.1:8088/jmap/session | jq '.accounts'
curl -fsS -u "kasserar:$PW" -X POST -H 'Content-Type: application/json' \
  http://127.0.0.1:8088/jmap/ \
  -d '{"using":["urn:ietf:params:jmap:core","urn:ietf:params:jmap:mail"],
       "methodCalls":[["Mailbox/get",{"accountId":"<kasserar-jmap-id>","properties":["id","name","role","shareWith"]},"0"]]}' \
  | jq
```

---

## Outbound queue listing

The API's queue monitor ([../otel/instrumentation.md § Mail queue](../otel/instrumentation.md#mail-queue-stalwart)) reads Stalwart's outbound queue with one admin-REST request:

```
GET /api/queue/messages?values=1&limit=1
→ {"data": {"total": <messages in the whole queue>, "items": [{"id": …, "created": "<RFC 3339>", …}]}}
```

What it relies on, as of the 0.15.5 source:

- **Empty-valued query parameters are dropped.** Stalwart's query parser ignores `values` with no value, so `?values&limit=1` returns bare ids without `created`. The flag must carry a value; any non-empty value works, `1` is used.
- **Items come in ascending queue-id order, and queue ids are time-ordered** (snowflake ids). With `limit=1` the one item is the oldest message, while `total` still counts the whole queue. An empty queue returns `total: 0` and no items.
- The usual [error envelope](#error-envelope-inside-200-ok) applies; `AdminClient.doJSON` handles it.

By hand, as root on the mail host:

```bash
PW=$(cat /etc/stalwart/admin-password)
curl -fsS -u "admin:$PW" "http://127.0.0.1:8088/api/queue/messages?values=1&limit=1" | jq '.data.total, .data.items[0].created'
```

---

## DKIM signatures

`stalwart-dkim-config` (`nix/host.nix`) and the dual-signing setup ([ADR MAIL-5](../../adr/mail.md#mail-5-dkim-is-dual-signed-rsa-2048--ed25519)) rely on this, as of the 0.15.5 source:

- **Create.** `stalwart-cli dkim create <ALGORITHM> <DOMAIN> [SIGNATURE_ID] [SELECTOR]`, with `ALGORITHM` `rsa` or `ed25519` (`crates/cli/src/modules/cli.rs`, `DkimCommands::Create`). The CLI posts to `POST /api/dkim`; the server (`crates/http/src/management/dkim.rs`, `create_dkim_key`) generates RSA-2048 (`a=rsa-sha256`, PKCS#1 PEM) or ed25519 (`a=ed25519-sha256`, PKCS#8 PEM) and writes `signature.<id>.{private-key,domain,selector,algorithm,canonicalization,headers.*,report}` into the settings store. An existing `signature.<id>.private-key` is refused with an "already exists" error whose payload includes that private key, so never log the CLI's output. Without an id or selector the server picks `<algo>-<domain>` and a date-based selector; Brygge always passes both.
- **Public key.** `GET /api/dkim/<id>` (CLI: `dkim get-public-key <id>`, printed on stderr) returns `{"data": "<base64>"}`: the bare `p=` value with no `v=DKIM1; k=…;` prefix. For RSA it is the PKCS#1 public key (about 392 base64 characters, split into two TXT strings); for ed25519 it is the raw 32-byte key, 44 base64 characters (`obtain_dkim_public_key`).
- **Signing.** `auth.dkim.sign` evaluates to a list of ids. For each id, in order, Stalwart looks up the signer and adds its `DKIM-Signature` header; an id with no signature logs `DKIM signer not found` and is skipped, the rest still sign (`crates/smtp/src/inbound/data.rs`, "DKIM sign"; `crates/common/src/core.rs`, `get_dkim_signer`). The default rule is `['rsa-' + sender_domain, 'ed25519-' + sender_domain]` (`crates/common/src/config/smtp/auth.rs`).
- **Loading.** Signatures are read from the config when Stalwart starts or reloads (`auth.rs`, "Parse signatures"), so a new one needs `GET /api/reload`; the unit calls it after a create. The parser assumes each id's keys are contiguous in sorted order and starts a new id at `signature.<id>.algorithm`; ids without dots (`mail`, `mail-ed25519`) satisfy that.
- **Aggregate reports.** The `DKIMFAIL` count on `DMARC report received with warnings` is the report's DMARC-evaluated DKIM result (`crates/smtp/src/reporting/analysis.rs`, `dmarc_dkim_result`), which passes when any aligned signature passes. A failing ed25519 signature next to a passing RSA one isn't counted.

## Journal events the collector counts

The host collector turns some Stalwart journal records into metrics ([local-collector.md § Stalwart journal signals](../otel/local-collector.md#stalwart-journal-signals)). It matches them on `MESSAGE`, which the `journal` tracer fills with the event's description string from `crates/trc/src/event/description.rs`, and reads event keys as upper-cased fields. These strings are a contract with Stalwart 0.15.5:

| Event | `MESSAGE` | Fields used |
|---|---|---|
| `DeliveryEvent::MessageRejected` | `Message rejected by remote server` | `HOSTNAME`, `CODE` (absent when the rejection is a connection/TLS error) |
| `IncomingReportEvent::DmarcReportWithWarnings` | `DMARC report received with warnings` | `DKIMFAIL` |
| `DkimEvent::SignerNotFound` | `DKIM signer not found` | — |
| `DeliveryEvent::DsnPermFail` | `DSN permanent failure notification` | — |
| `DeliveryEvent::DoubleBounce` | `Discarding message after double bounce` | — |

`DmarcReportWithWarnings` fires for any reject, quarantine, DKIM fail or SPF fail in a report, hence the `DKIMFAIL > 0` check. DMARC events exist only for reports Stalwart analyses, and analysis is OFF on 0.15.5 ([ADR MAIL-6](../../adr/mail.md#mail-6-dmarc-reports-is-its-own-mailbox-and-report-parsing-stays-off-until-the-stalwart-upgrade), GHSA-7hw7-gq2q-796x): `report.analysis.addresses` is a never-matching scalar (`analysis-disabled@invalid`) in `nix/host.nix`, so the events below are not logged and the `DmarcReportWithWarnings` row is dormant until the Stalwart upgrade (BRY-695). Reports arrive in the `dmarc-reports` mailbox. It is set in the TOML rather than the web admin because local TOML keys shadow the same keys in the settings store on every boot and reload (the store's entries are merged in only where no local key exists), so the value can't drift — the same reason as the `auth.dkim.sign` comment in `nix/host.nix`.

Side effects of enabling analysis:

- With analysis on (not on 0.15.5 for now, see above), parsed reports are kept for 30 days (`report.analysis.store`, default `30d`) and are visible under Reports in the web admin. Today the raw reports stay in the `dmarc-reports` mailbox until someone deletes them.
- 0.15.5 matches `report.analysis.addresses` on the envelope recipient only (`is_report` in `crates/smtp/src/reporting/mod.rs:53-70`), and only on the recipients that are left after list expansion. At RCPT time a list address is popped from `rcpt_to` and its members are pushed (`crates/smtp/src/inbound/rcpt.rs:374-388`), so an address that is an alias of a list never reaches `is_report()`: the report is delivered to the list members, here forwarded to Gmail, and never analysed. This is why `dmarc-reports@` is an individual mailbox and not a list address ([ADR MAIL-6](../../adr/mail.md#mail-6-dmarc-reports-is-its-own-mailbox-and-report-parsing-stays-off-until-the-stalwart-upgrade); MAIL-4 had assumed the list worked). Leaving `report.analysis.addresses` unset does not keep the parser off: Stalwart writes its default settings into the database on first boot, including `report.analysis.addresses = postmaster@*` (`crates/common/src/manager/boot.rs:92`, `349-372`), and merges stored keys in only where no local key has the exact same name (`boot.rs:302-320`). A TOML array renders as `report.analysis.addresses.0000`, which does not shadow the stored key. So `nix/host.nix` sets a scalar string with the exact key name that matches no address, and `forward = false` (the default is true, `report.rs:90`). Use a scalar again when the real address is set. When it is set again after the upgrade: with `report.analysis.forward = false`, `crates/smtp/src/inbound/data.rs` answers `250` to a matching message and delivers it to no recipient, also to the other recipients of the same message and also when it holds no report. So name an exact report-only address, never `postmaster@`, and not a pattern such as `dmarc-reports@*`, which also matches mail to that local part at other domains. Newer Stalwart docs describe other behaviour; check this on every upgrade.
- The exemption that stops Stalwart sending DMARC failure reports about incoming reports relies on `is_report()` (`crates/smtp/src/inbound/data.rs:306`). With analysis off it no longer holds for `dmarc-reports@`. This is minor: our `_dmarc` record has no `ruf`, and failure reports are only sent where the sender's policy asks for them.

---

## Faktura delivery log

Since the SES send log (BRY-590) this journal path only answers for faktura sends from before the faktura's first `email_sends` row and for rows sent through Stalwart; SES sends come from `mail_delivery_events` ([ses.md § Leveringslogg](ses.md#leveringslogg-and-the-suppression-list)). It is read-only legacy and goes away with the `brygge-mail-log` units 35 days after the SES cutover (BRY-594).

The delivery log on a sent faktura (Leveringslogg) reads the same journal through `brygge-mail-log`, a socket-activated helper in `nix/host.nix`: the API writes one recipient address, and `nix/mail-log-helper.sh` (a dynamic user in `systemd-journal`) answers with that recipient's delivery events as JSON lines, then `{"__end":true}`. The API has no journal access ([invariants § The API never reads the system journal](../reference/invariants.md#the-api-never-reads-the-system-journal-the-faktura-delivery-log-asks-a-one-recipient-helper)).

What the journal tracer gives, and what the log relies on:

- `MESSAGE` is the event description only; every event key is its own upper-cased field (`TO`, `QUEUEID`, `SPANID`, `HOSTNAME`, `CODE`, `DETAILS`, `NEXTRETRY`, `CAUSEDBY`). Lists are written `[a, b]`; `NEXTRETRY` is unix seconds.
- No span context is written. An attempt's outcome events (`Message delivered`, `SMTP RCPT TO rejected`, `Connection error`, `Message rescheduled for delivery`, …) carry only the attempt's `SPANID`, which leads to `QUEUEID` through `Delivery attempt started`. The `SPANID` on `Queued message submission for delivery` is the inbound session, so the submission is placed by `QUEUEID` alone.
- Events with `TO` are kept when `TO` names the recipient; events without `TO` are kept when their `SPANID` is an attempt to the recipient.
- `SMTP RCPT TO command` with only `TO` and `SPANID` is Brygge's own submission to Stalwart (inbound), not the remote server's answer; the helper does not ask for it.
- `DSN success notification` is logged for every delivered recipient whatever `NOTIFY` says; it does not mean a DSN was sent.

The API groups the events by queue id and pairs each submission with a send it knows of (`invoices.sent_at`, and `invoice.reminded` / resend `invoice.emailed` audit rows) within three minutes. Outcome: `Message delivered` → accepted; `DSN permanent failure notification` or `Delivery failed` → rejected, except a `Delivery failed` whose latest coded attempt error is 4xx, which is a queue expiry → `rejected_temporary`; otherwise the latest attempt error decides, deferred for 4xx or no code and rejected for 5xx. The delivered, DSN and delivery-failed events are terminal (`mailOutcome.Final`); a 5xx attempt without a DSN is not, since a later MX may still accept. The event strings live in `backend/internal/handlers/mail_journal.go` and in the helper's journal matches; keep them together.

### Outcome sweep (`JournalSweep`)

Only the SES event worker writes outcomes into `email_sends`, so a Stalwart send would stay `submitted` and its bounce would never reach the faktura badge or the member list's bounce flag. `JournalSweep` (`backend/internal/handlers/mail_journal_sweep.go`, started in `cmd/api/main.go` only when `MAIL_LOG_SOCKET` is set) folds the journal into the rows with the same `outcome()` the delivery log uses. It is legacy with the helper and goes away with it (BRY-594).

- **Schedule.** One goroutine, serial runs every 5 minutes. Each run takes at most 5 recipients (each helper call scans 35 days of journal with a 20 s timeout), never-checked rows first, then the least recently checked, then the oldest.
- **Candidates.** `provider = 'stalwart'`, no `outcome_final_at`, not `failed`, `created_at` between 7 days and 2 minutes ago, and past the back-off: `outcome_checked_at` older than a quarter of the row's age, capped at an hour. A row still `submitted`/`unknown` that was checked and is over an hour old is dropped: the journal would have had it by then, and the delivery log shows it as no record.
- **Pairing.** All of the recipient's Stalwart rows in the window except `failed` ones (not only candidates; a `failed` row was refused before the relay took it, so it owns no submission and would steal the next send's) are walked in `created_at` order; each takes the earliest unclaimed submission from 1 s before its `created_at` to three minutes after. Not the delivery log's closest-pair rule: `created_at` is stamped before the relay is dialled, so a second send to the same address lands just after the first one's submission and closest-pair would swap them. Submissions the app did not make (board replies from a shared mailbox) stay unclaimed.
- **Write-back.** A compare-and-set on the status read (`WHERE id = $1 AND status = $seen`), not the SES rank rule: the fold re-reads the whole history, so a 5xx attempt that a later MX accepts moves the row from `rejected` to `accepted`. `queued` is written only over `submitted`/`unknown`. The row gets `last_event_at` (the outcome time), `outcome_detail` (`"<code> <detail>"`, the latest coded attempt error when the terminal event has no code, capped at 500 bytes on a rune boundary), `outcome_checked_at`, and `outcome_final_at` when the outcome is final. An unmatched candidate only gets `outcome_checked_at`. A helper error skips the recipient without stamping, so the next run retries it.
- **Metric.** `brygge.email.stalwart_outcome{kind, result, recipient_domain_class}`, counted when a row's status actually changes ([instrumentation.md](../otel/instrumentation.md#stalwart-delivery-outcomes)).

The 7-day window depends on Stalwart's queue expiry, 5 days by default and not overridden in `nix/host.nix`: a longer expiry set there needs a longer window, or the final `Delivery failed` is never read.

---

## Upgrading Stalwart

When bumping Stalwart in nixpkgs / the flake input:

1. Re-run the probes in [§ probes for verification](#probes-for-verification) and confirm responses haven't changed shape.
2. Check the error-envelope behaviour (§ error envelope) still applies — a future Stalwart might use proper status codes.
3. Re-test `Email/set` charset placement (§ Email/set § 3) — the strictness might loosen.
4. Re-test the OAuth grants (§ no OAuth grant) — if any grant starts returning tokens, replace the service-password approach with per-user token mint per the DIL-322 follow-up.
5. Verify principal-name validation hasn't changed (§ principal-name constraints) — if dashes become allowed, no code change needed but the next slug-encoder author should know.
6. Diff the `MESSAGE` strings and field names in [§ journal events the collector counts](#journal-events-the-collector-counts) against the new `crates/trc/src/event/description.rs` and the event call sites. A changed string silently zeroes the matching `stalwart.journal.*` metric — update `filter/stalwart-signals`, `transform/stalwart-signals` and `count/stalwart` in `nix/host.nix` together. Also confirm the journal tracer is still the module default and `report.analysis.addresses` is still read.
7. Re-run the [§ outbound queue listing](#outbound-queue-listing) request on a queue with at least two messages: `total` counts all of them, the single item is the oldest (compare `created` with the web admin's queue view), and the item still has `created`. If the order or the parameter handling changed, `brygge_mail_queue_oldest_age_seconds` is wrong and MailQueueStuck misfires — fix `AdminClient.QueueSummary` in `backend/internal/mail/queue_monitor.go`.
8. Re-check [§ DKIM signatures](#dkim-signatures): `stalwart-cli dkim create --help` still takes `<ALGORITHM> <DOMAIN> [SIGNATURE_ID] [SELECTOR]`, a create of an existing id still fails with "already exists", and `auth.dkim.sign` with two ids still adds two `DKIM-Signature` headers (send one message and read its raw headers). The CLI is pinned separately (`nixpkgs-stalwart-cli` in `flake.nix`).
9. Diff the event strings and fields in [§ faktura delivery log](#faktura-delivery-log) the same way, then open Leveringslogg on a faktura sent after the upgrade: it must show the send as accepted. A changed string turns every send into "no delivery record", and the outcome sweep stops writing outcomes. Check the queue expiry too (see [§ outcome sweep](#outcome-sweep-journalsweep)).

The session-context comment on [DIL-275](https://linear.app/dillonteknisk/issue/DIL-275) captures the specific probes + their results at the time of writing. Use that as the regression baseline.
