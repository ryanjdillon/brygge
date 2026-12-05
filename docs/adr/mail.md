# Mail decisions

See [README.md](README.md) for the format. How the mail stack is set up and operated: [developer/mail/setup.md](../developer/mail/setup.md). DNS records: `terraform/hetzner/dns.nix`.

### MAIL-1: DMARC policy is `quarantine`, with aggregate reports to `postmaster@`

- **Status:** accepted · 2026-10-30 · BRY-500, BRY-502 · the report address is superseded by MAIL-4
- **Decision:** each club publishes one `_dmarc` TXT record with `p=quarantine`, `rua=mailto:postmaster@<domain>` and `fo=1`. The policy is the `dmarc_policy` tfvars value (default `quarantine`) and is published by `terraform/hetzner/dns.nix`.
- **Why:** `quarantine` stops spoofed mail from reaching inboxes while a legitimate message that fails authentication is still delivered to spam rather than lost. The club's own mail was briefly unsigned in October 2026 (BRY-399, BRY-400), which a `reject` policy would have turned into lost invoices and login links. `none` protects nothing.
- **Consequences:**
  - Tighten to `reject` only after several weeks of aggregate reports with no DKIM or SPF failures from the club's own IPs. Change `dmarc_policy`, run `tf-apply`, and watch the next reports.
  - A domain can have only one `_dmarc` record. A service that asks the club to "add your DMARC policy" (the Stripe custom email domain dialog is one) needs no new record: the existing one applies.
  - A third-party sender may use the club's domain only if its mail passes DMARC through DKIM or SPF aligned with the club domain. Stripe's does: it signs with `d=<domain>` and uses `bounce.<domain>` as its envelope sender. See [Stripe custom email domain](../developer/mail/setup.md#stripe-custom-email-domain).

### MAIL-2: The DMARC alert stays sensitive

- **Status:** accepted · 2026-10-30 · BRY-502
- **Decision:** `DmarcDkimFailing` pages on a single DKIM failure in an aggregate report, with no count threshold and no lower severity for one failure.
- **Why:** mail to members (invoices, login links, reminders) depends on DKIM passing, and a failure is rare enough that a page is worth the noise. A report covers a past day, so an alert can fire long after the cause is fixed. The runbook says how to tell (the report's date range).

### MAIL-3: App mail goes through Amazon SES; Stalwart keeps inbound and the club mailboxes

- **Status:** accepted · 2026-11-03 · BRY-583 (spec), BRY-587, BRY-588, BRY-589, BRY-590, BRY-591, BRY-592
- **Decision:**
  - The app's own mail (magic links, fakturas, reminders, credit notes, dispute and contact mail) is sent through Amazon SES in `eu-north-1`, in the owner's AWS account, over SES's SMTP interface with the existing SMTP client. Each send carries the club's configuration set and `send_id` / `kind` message tags. It is switched per club (`ses_sending`), separately from provisioning the AWS resources (`ses_enabled`), so DNS can verify before the cutover.
  - Delivery events go SES configuration set → SNS → SQS (with a dead-letter queue) and are long-polled by a worker in the API. There is no public webhook.
  - Stalwart keeps inbound mail and the club mailboxes. Reply-To stays a club address the board reads, so replies to app mail land where the board works.
  - A magic link whose SES send fails unambiguously is sent again through Stalwart's SMTP relay, so members can still log in while SES is down.
  - Lettermint is the named fallback provider if SES has to be replaced.
  - A send whose outcome is ambiguous (the connection failed while the body was written or at the end of DATA) is recorded `unknown` and never retried automatically: SES's SMTP interface has no idempotency key, so a retry can send the message twice.
- **Why:** sending from the club host's own IP left deliverability to the reputation of one small server: Yahoo refused app mail with a 554 (BRY-586), and the only delivery signal was scraping Stalwart's journal (BRY-581). SES carries a shared, managed sending reputation, reports every outcome as a structured event, and keeps the data in the EU. Turned down:
  - **Resend:** the free tier's 100 mails a day is less than one faktura run, and data is processed in the US.
  - **Brevo:** click tracking can't be turned off, so links in fakturas and login mail would be rewritten through its tracker.
  - **Scaleway Transactional Email:** the 2 MB API message cap is too small for fakturas with PDF attachments.
  - **Lettermint:** a good fit, but about €10 a month against SES's per-message price at a club's volume; kept as the fallback.
  - **Staying on Stalwart direct:** the IP-reputation burden stays with the club host (the Yahoo 554, BRY-586), and monitoring needs journal scraping.
- **Consequences:**
  - Every send writes its `email_sends` row before the SMTP `DATA`, so a crash mid-send still leaves a record; event statuses only move forward by rank; undeliverable events go to the DLQ for a person. See [invariants § Mail](../developer/reference/invariants.md#mail) and [sesevents README](../../backend/internal/sesevents/README.md).
  - Bounces, suppressions, complaints and rejects page with the query that names the recipient domain, SMTP status and diagnostic ([alerts runbook § SesDeliveryFailed](../developer/otel/alerts-runbook.md#sesdeliveryfailed)); the Stalwart bounce alert stays for mail that still goes through Stalwart.
  - SES's account-level suppression list is authoritative: a suppressed address gets no mail until it is removed, which the board does from the app (BRY-590).
  - Stalwart relaying through SES (BRY-591) and retiring Stalwart (BRY-592) are separate decisions.
  - Setup and operation: [developer/mail/ses.md](../developer/mail/ses.md).

### MAIL-4: DMARC reports go to their own address and are not forwarded

- **Status:** accepted · 2026-12-01 · BRY-690 · the parsing part is superseded by MAIL-6; the address and no-forwarding parts stand
- **Decision:** the `_dmarc` record sends aggregate reports to `dmarc-reports@<domain>` instead of `postmaster@<domain>`. The address is an alias of the postmaster list. Stalwart parses the reports sent to it and does not deliver them (`report.analysis.addresses = [ "dmarc-reports@<domain>" ]`, `forward = false`). The rest of MAIL-1 stays.
- **Why:** the postmaster list forwards to an external mailbox, and Stalwart 0.15 forwards without SRS. A forwarded Google report keeps the envelope sender `noreply-dmarc-support@google.com` but comes from the club's IP. Gmail answered with `421 4.7.28` ("unusual rate of unsolicited mail"), the queue held the reports for days, and expired reports bounced. `forward = false` on `postmaster@` itself was turned down: 0.15.5 matches on the envelope recipient only, so it would also drop bounces and human mail to `postmaster@` ([stalwart-internals.md](../developer/mail/stalwart-internals.md)). A local mailbox for `postmaster@` was turned down: bounces and human mail would then no longer reach the operator.
- **Consequences:**
  - Read the reports under Reports in the Stalwart web admin. They are kept for 30 days (`report.analysis.store`). Do MAIL-1's check before you tighten to `reject` inside that window, or raise the retention.
  - `DmarcDkimFailing` and the `stalwart.journal.*` counts do not change: they come from the analysis, not from delivery.
  - Deploy the host before `tf-apply` changes the record, so the address exists when receivers start to use it.
  - Other google.com mail forwarded to Gmail by a list (for example a board-role list with a Gmail member) has the same risk until forwarding uses SRS.
  - No TLS-RPT record is published, so no TLS reports arrive.

### MAIL-5: DKIM is dual-signed RSA-2048 + ed25519

- **Status:** accepted · 2026-12-04 · BRY-696
- **Decision:** Stalwart signs outbound mail with two DKIM signatures: the existing RSA-2048 key (selector `mail`) and an ed25519 key (selector `mail-ed25519`, RFC 8463). RSA stays first and stays required. Both keys are always created; the ed25519 signature is added per club with `dkim_ed25519_sign` once its public key is in DNS. Reports, DSNs and Sieve mail are dual-signed the same way; ARC sealing takes one key and stays RSA.
- **Why:** ed25519 is the modern DKIM algorithm with small keys and signatures, and receivers that verify it get a second, independent signature. RSA can't be dropped, because the big mailbox providers don't verify ed25519: in [Red Sift's November 2026 test of 19 providers](https://redsift.com/blog/ed25519-dkim-support-weak-keys), Gmail returned `dkim=neutral` for the ed25519 signature, Yahoo `perm_fail`, and Microsoft 365 has no support. A second signature is therefore not free at Yahoo: it records a failing signature next to the passing RSA one. DMARC still passes on RSA (RFC 6376 §6.1). Turned down:
  - **ed25519 only:** mail to Gmail, Microsoft 365 and Yahoo would carry no signature they verify, so DMARC there would rest on SPF alone.
  - **RSA only (no change):** loses nothing today, but leaves the domain without the second algorithm when receivers start to verify it.
  - **Post-quantum as the reason:** ed25519 is not post-quantum either; this record changes the signature algorithm mix, not the crypto inventory's quantum exposure.
- **Consequences:**
  - Order matters. A receiver that verifies ed25519 and finds no key in DNS records a failing signature. DMARC still passes on RSA, but the failure shows in reports and some receivers' scoring. So the operator order is: deploy (creates the key), `get-public-key mail-ed25519`, put it in tfvars `dkim_ed25519_public_key`, `tf-apply`, check `dig`, set `dkim_ed25519_sign = true`, deploy. The flake refuses `dkim_ed25519_sign` without the key, and `stalwart-dkim-config` warns when Stalwart's key differs from tfvars. Steps: [developer/mail/setup.md § 4](../developer/mail/setup.md#4-provision-dkim).
  - `DmarcDkimFailing` ([MAIL-2](#mail-2-the-dmarc-alert-stays-sensitive)) can't see a broken ed25519 signature: reports count the DMARC-evaluated DKIM result, which the RSA signature passes. Check the ed25519 key by hand after a rotation.
  - `DkimSignerMissing` also fires when `mail-ed25519` is selected but missing, although the RSA signature still went out.
  - Every BIMI, deliverability and runbook check that reads `header.s=mail` stays valid. Gmail and Outlook show only the RSA result; Yahoo shows RSA pass and ed25519 `perm_fail`.
  - After the switch goes on, read Yahoo's aggregate reports (Stalwart web admin → Reports) for a week. If the failing ed25519 result hurts delivery to Yahoo, set `dkim_ed25519_sign = false` and deploy; the DNS record can stay.
  - A rebuilt host, or a lost Stalwart database, gets a new ed25519 key that no longer matches DNS. Set `dkim_ed25519_sign = false` before that deploy, then publish the new key and switch it on again ([developer/mail/setup.md § 4](../developer/mail/setup.md#4-provision-dkim)).

### MAIL-6: dmarc-reports@ is its own mailbox, and report parsing stays off until the Stalwart upgrade

- **Status:** accepted · 2026-12-05 · BRY-690, BRY-695 · supersedes the parsing part of MAIL-4 (`report.analysis`, "alias of the postmaster list", reading reports in the web admin)
- **Decision:** `dmarc-reports@<domain>` is an individual Stalwart principal named `dmarc-reports` with its own mailbox. It is not on the postmaster list and has no forwarding. `stalwart-mailbox-config` creates it, and takes the address off the postmaster list. `report.analysis.addresses` is set to the scalar `analysis-disabled@invalid`, which matches no recipient, so Stalwart does not parse incoming DMARC or TLS-RPT reports.
- **Why:**
  - Root cause of the MAIL-4 failure: Stalwart 0.15.5 expands a list at RCPT time. It removes the list address from the recipients and adds the members (`crates/smtp/src/inbound/rcpt.rs:374-388`). At DATA, `is_report()` (`crates/smtp/src/reporting/mod.rs:53-70`) compares only the remaining recipients with `report.analysis.addresses`, so it never saw `dmarc-reports@`. Analysis never ran, and every aggregate report was forwarded to the owner's Gmail from our IP. Gmail answered `421 4.7.28`. MAIL-4's `forward = false` had no effect for the same reason.
  - GHSA-7hw7-gq2q-796x (high, published 2026-12-03, affects Stalwart <= 1.2.2, fixed in 1.2.3): an unauthenticated sender can exhaust memory through the inbound DMARC/TLS-RPT report parser. 0.15.5 is affected, so the parser must not be reachable. Omitting the key does not help: on first boot Stalwart stores its default settings in the database, including `report.analysis.addresses = postmaster@*` (`crates/common/src/manager/boot.rs:92`), and stored keys are merged in wherever no local key has the same exact name (`boot.rs:302-320`). A TOML array renders as `report.analysis.addresses.0000`, a different key, so it does not shadow the stored one either; `properties()` reads both. So the config sets a scalar with the exact key name, which shadows the stored value, and `forward = false` explicitly (the default is true, `report.rs:90`).
- **Consequences:**
  - Reports are stored in the `dmarc-reports` mailbox, never forwarded and never parsed. Read them in webmail. The login secret is random and sits in `/etc/stalwart/dmarc-reports-password` (root, 0400).
  - There are no "DMARC report received" journal events, so `stalwart.journal.dmarc_dkim_failures` stays 0 and `DmarcDkimFailing` cannot fire. Until parsing returns, read the reports by hand after any DKIM or DNS change ([alerts-runbook.md](../developer/otel/alerts-runbook.md#dmarcdkimfailing)). Check them before you tighten to `reject` (MAIL-1).
  - The mailbox has a 100 MiB quota. Over quota is a temporary failure (`crates/email/src/message/delivery.rs:223-227`): our server has already accepted the report, so it waits in our local delivery queue (MailQueueStuck may fire). When it expires, our server sends a bounce to the reporter.
  - When Stalwart is upgraded to 1.2.3 or later (BRY-695), set `report.analysis.addresses` to the exact address `dmarc-reports@<domain>` again, still as a scalar string (as in MAIL-4; a list does not shadow the stored key). Check that the address still matches on the envelope recipient in the new version, and that the report is not also kept in the mailbox if that is unwanted. A new record then supersedes this one.
  - A list or alias must never carry a report address. Other lists with an external member forward to it without SRS and carry the MAIL-4 risk.
  - 2026-12-05 (BRY-713): admin-role users also read the mailbox in the admin inbox; see [MAIL-7](#mail-7-admins-read-dmarc-reports-in-the-admin-inbox-read-only).

### MAIL-7: Admins read dmarc-reports@ in the admin inbox, read-only

- **Status:** accepted · 2026-12-05 · BRY-713
- **Decision:** `/admin/inbox` shows `dmarc-reports@<domain>` next to the board mailboxes, with its unread count in the inbox indicator, to users with the `admin` role only. It uses the board-mailbox mechanism: `nix/host.nix` adds one entry (`role = "admin"`, `read_only = true`, `send_as = false`) to `/etc/brygge/board-mailboxes.json`, and `stalwart-mailbox-config` copies the mailbox's secret from `/etc/stalwart/dmarc-reports-password` into `/etc/stalwart/board-mailbox-passwords.json`. The reconciler grants admin-role users `mayReadItems` and `maySetSeen` only. In Stalwart 0.15.5 `maySetSeen` is `Acl::ModifyItems`, the same ACL as `maySetKeywords`, so the grant also allows other keyword and flag changes, but no add, move or delete. The API is the real limit; users never hold JMAP credentials for the mailbox. The inbox API refuses send, archive and attachment upload for the mailbox (403), and the SPA hides reply and archive for it. Nothing is forwarded, and `postmaster@` does not change.
- **Why:**
  - Since MAIL-6 the reports sit unread unless someone logs in to webmail with a root-only secret, and `DmarcDkimFailing` cannot fire. The admin inbox puts them, and an unread count, where the operator already looks.
  - Every club has the mailbox, so the entry is in nix, not tfvars; the domain comes from the club config. A separate mechanism (a second spec, a second reconciler path) was turned down: the board-mailbox spec, reconciler and inbox routes already do this, and a `read_only` flag is the only new part.
  - Read-only because a report mailbox has no reason to send, and a reply as `dmarc-reports@` would be mail from an address that receivers send reports to. Archive needs `mayAddItems`/`mayRemoveItems`, so it goes too; marking read stays so the unread count can go down. The API sets only `$seen`.
  - Forwarding to a person was turned down again for the MAIL-4/MAIL-6 reason (no SRS).
- **Consequences:**
  - The secret is now readable by the `brygge` group (`board-mailbox-passwords.json`, 0640), like the board mailboxes' service passwords. `/etc/stalwart/dmarc-reports-password` stays the source; the copy follows it on every run of the unit.
  - A missing copy only warns in `brygge-inbox-validate`; it does not stop `brygge.service`. The mailbox is then missing from the inbox and the reconciler records `last_error` in `mailbox_sync_state` every cycle.
  - Admin is now a mailbox role: granting `admin` provisions the user's Stalwart principal at once, as the board roles do.
  - The reconciler also renames the mailbox's JMAP Identity to `<club name> – DMARC reports`. Only a webmail session logged in as `dmarc-reports` uses that Identity.
  - A tfvars `board_mailboxes` entry for `dmarc-reports@<domain>` fails evaluation.
  - When report parsing returns (BRY-695), check whether Stalwart still stores a parsed report in the mailbox. If it does not, the inbox shows nothing new, and this record needs a successor.
