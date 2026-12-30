# Alerts runbook

One section per alert in [alerts/brygge-alerts.rules.yaml](alerts/brygge-alerts.rules.yaml). Each alert's `runbook_url` points at its section here. How the alerts are wired and routed: [alerting.md](alerting.md).

Every alert carries `service_namespace` (the club domain) and `club`. Commands below run on that club's host as root unless they say otherwise; `<domain>` is the club domain. Most mail checks use the Stalwart admin API:

```bash
PW=$(cat /etc/stalwart/admin-password); U=http://127.0.0.1:8088
```

| Alert | Severity | Signal |
|---|---|---|
| [HostSilent](#hostsilent) | page | No host metrics for 30 minutes, for 10 minutes |
| [ApiSilent](#apisilent) | page | No API metrics for 15 minutes, for 10 minutes |
| [MailDeferredByProvider](#maildeferredbyprovider) | daily | A receiving server answered 4xx in each of the last two hours, for 1 hour |
| [MailQueueStuck](#mailqueuestuck) | warn | Oldest message in Stalwart's queue is older than 6 hours |
| [MailQueueUnknown](#mailqueueunknown) | warn | The API hasn't read the queue for 15 minutes |
| [DkimSignerMissing](#dkimsignermissing) | page | Stalwart sent mail without a DKIM signature |
| [DmarcDkimFailing](#dmarcdkimfailing) | page | A DMARC aggregate report shows DKIM failures |
| [EmailSendErrors](#emailsenderrors) | page | The API failed to hand 3+ messages to the relay in 15 minutes |
| [MailBounced](#mailbounced) | daily | Stalwart gave up on a message |
| [SesDeliveryFailed](#sesdeliveryfailed) | page | Amazon SES reported a bounce, suppression, complaint or reject for app mail in the last hour |
| [SesEventsMissing](#seseventsmissing) | warn | App mail went out through SES but no delivery event came back |
| [SesDlqNotEmpty](#sesdlqnotempty) | warn | SES delivery events sit in the dead-letter queue |
| [TlsCertExpiring](#tlscertexpiring) | warn | A served certificate expires within 14 days |
| [TlsProbeFailing](#tlsprobefailing) | warn | The TLS probe of one endpoint has reported nothing for 30 minutes, for 15 minutes |
| [DiskFilling](#diskfilling) | warn | A filesystem is over 85 % full |
| [JournalRetentionShort](#journalretentionshort) | warn | The journal is near its size cap and keeps less than 7 days |
| [PaymentWebhookFailing](#paymentwebhookfailing) | page | A payment webhook was answered 5xx in the last hour and again 90 to 150 minutes ago |
| [PaymentAttemptStuckAuthorized](#paymentattemptstuckauthorized) | page | A payment attempt has been authorized but unsettled for over an hour |
| [VippsReportSyncStale](#vippsreportsyncstale) | warn | The Vipps Report API pull has not succeeded for 36 hours, or not since the API started |
| [VippsChargesUnbooked](#vippschargesunbooked) | warn | A Vipps payment has been in Brygge for over 7 days without a posted booking |
| [VippsPayoutNotCleared](#vippspayoutnotcleared) | warn | A Vipps payout deposit has been clearable for 48 hours but is not cleared |
| [AutomaticBookingFailed](#automaticbookingfailed) | warn | The last automatic booking run of a provider failed |

---

## HostSilent

**Meaning.** Prometheus has had no `system_memory_usage_bytes` sample from `job="<domain>/brygge-host"` for 30 minutes, and that has held for 10 minutes (`for: 10m`; with 2 minutes a deploy gap of 1 to 3 minutes paged). Every signal from the host goes through the same collector and export path, so all of the club's other alerts are blind while this fires. Causes, most likely first: the export path is broken (tailnet, DNS, upstream token), the collector is down, the VM is down.

**First checks.**

1. Is the site up? `curl -sI https://<domain>/` from anywhere. If not, the VM or its network is down: Hetzner console.
2. On the host: `systemctl status opentelemetry-collector` and `journalctl -u opentelemetry-collector --since -1h | tail`.
3. Export health: `curl -s 127.0.0.1:8888/metrics | grep otelcol_exporter_` — `send_failed_*` rising means the upstream is unreachable or refusing.
4. Name resolution: `dig @127.0.0.1 <endpoint FQDN>`. `no children to pick from` in the collector log means the endpoint didn't resolve ([local-collector.md § Common misses](local-collector.md#common-misses)).
5. Tailnet: `tailscale status`; is the node logged in and the upstream reachable on 4317?
6. Home side: is the `otel-ingress` / gateway healthy, and did other sources stop too? If everything stopped, the problem is at home, not on the VM.

**Fixes.** Restart the collector (`systemctl restart opentelemetry-collector`); re-join the tailnet ([local-collector.md § Operating](local-collector.md#operating)); rotate the token in `/etc/otel/env` if the upstream rejects it. The collector's memory queue drops data after a 10-minute outage, so a gap upstream after recovery is expected.

## ApiSilent

**Meaning.** Prometheus has had no `brygge_email_send_total` sample from `job="<domain>/brygge-api"` for 15 minutes, and that has held for 10 minutes (`for: 10m`, as HostSilent). With SMTP configured the API pre-creates those series at 0 and exports them every minute, so silence means the API is down or crash-looping, or its OTLP export to the local collector is failing. If HostSilent fires too, start there: the whole export path is down, not the API.

**First checks.**

1. `systemctl status brygge`; `journalctl -u brygge --since -30min | tail -50` — a crash loop shows as repeated start-up lines.
2. Is the site answering? `curl -sI https://<domain>/`.
3. If the API is up: `journalctl -u brygge | grep -i 'OpenTelemetry'` — `failed to initialize OpenTelemetry` at start-up means it runs without telemetry; restart it once the collector is up (`systemctl status opentelemetry-collector`).
4. A deployment that never configured SMTP has no such series at all; there the rule shouldn't be loaded ([alerting.md § Label and job contract](alerting.md#label-and-job-contract)).

**Fixes.** Fix whatever the journal shows (database, config, a bad deploy — roll back with the previous generation if needed), then `systemctl restart brygge`. The alert resolves within a couple of minutes of the first export.

## MailDeferredByProvider

**Meaning.** One receiving mail server (`server_address`) answered with a 4xx SMTP code in the last hour and in the hour before, and that has held for 1 hour (`for: 1h`), so the alert fires after about 2 hours of 4xx answers. It is `daily`, not a page: Stalwart retries for days, and as a page without `for` it flapped 78 times in 30 days. Stalwart keeps retrying, so mail to that provider is delayed, and it bounces when the message's queue lifetime runs out. The usual cause at large providers is rate limiting from poor sender reputation, e.g. Gmail's `421 … unusual rate of unsolicited mail … from your IP Netblock`, made worse when mail fails DKIM.

The rule depends on Stalwart's retry schedule: a message is only rejected when Stalwart tries it. Retries start minutes apart and stretch out; once they are more than an hour apart, an hour without an attempt resets the condition, so the alert does not fire or resolves although the message is still deferred. MailQueueStuck covers that case.

**First checks.**

1. The rejections and the provider's reply text: `journalctl -u stalwart --since -3h -o json | jq 'select(.MESSAGE == "Message rejected by remote server") | del(.__CURSOR, ._BOOT_ID, ._MACHINE_ID)'`; `HOSTNAME` and `CODE` are what the metric is keyed on.
2. What is queued, oldest first, with each recipient's status: `curl -fsS -u "admin:$PW" "$U/api/queue/messages?values=1&limit=20" | jq '.data'`.
3. Is DKIM passing? A failing signature turns a reputation problem into a block: see [DkimSignerMissing](#dkimsignermissing) and [DmarcDkimFailing](#dmarcdkimfailing).
4. Is the host's IP on a blocklist, and are PTR, SPF and DMARC intact? ([../mail/setup.md § Verifying deliverability](../mail/setup.md#verifying-deliverability)).

**Fixes.** Fix authentication first. For reputation throttling there is no switch: keep volume low, let Stalwart retry, and use the provider's postmaster tools or sender-support form (Google Postmaster Tools, Microsoft SNDS). Tell recipients at that provider their mail is delayed if it matters (invoices, magic links). A 4xx without a code (`smtp_code="none"`, a connection or TLS failure) is not counted here; look in the journal for those.

## MailQueueStuck

**Meaning.** The oldest message in Stalwart's outbound queue was created more than 6 hours ago. It is `warn`, not a page: an old message does not affect members now, and as a page it repeated every 4 hours for days. Something has been retrying for hours: a provider is deferring, a recipient domain doesn't resolve, or delivery itself is broken (port 25 egress, DNS).

**First checks.**

1. The oldest messages: `curl -fsS -u "admin:$PW" "$U/api/queue/messages?values=1&limit=5" | jq '.data.total, .data.items'` — the queue lists oldest first; look at each recipient's status and last error.
2. Is any delivery working? `journalctl -u stalwart --since -1h | grep -iE 'delivered|rejected|connection'`.
3. DNS and port 25 egress from the host: `dig MX <recipient domain>`, then `timeout 5 bash -c '</dev/tcp/<mx host>/25' && echo open` (or `curl -v telnet://<mx host>:25`, which also shows the server's banner; Ctrl-C to quit).

**Fixes.** If one provider is deferring, see [MailDeferredByProvider](#maildeferredbyprovider). A message to a dead domain or mailbox can be cancelled in the web admin (Queue) or via the admin API once you've confirmed it will never deliver; the sender gets a DSN. The alert resolves once the oldest message is younger than 6 hours, and also when the API stops reporting the gauge — then [MailQueueUnknown](#mailqueueunknown) fires instead.

## MailQueueUnknown

**Meaning.** The API's last successful poll of Stalwart's queue (`brygge_mail_queue_last_success_seconds`) is more than 15 minutes old. After 15 minutes without a good poll the API stops reporting the queue gauges, so MailQueueStuck can't fire. The alert also fires when the API stops exporting metrics at all (crashed, not running): the last reported value keeps counting for up to a day. Past that day [ApiSilent](#apisilent) still fires for a dead API, and it fires after 15 minutes anyway. Clubs that don't configure the queue monitor never report the series and never get this alert.

**First checks.**

1. Is the API running? `systemctl status brygge`.
2. The poll's warning: `journalctl -u brygge --since -1h | grep -i 'queue'` — an auth error means the admin credential (`STALWART_ADMIN_PASSWORD` / `STALWART_ADMIN_TOKEN` in `/etc/brygge/env`) is wrong; a connection error means Stalwart's admin listener is down.
3. The same request by hand: `curl -fsS -u "admin:$PW" "$U/api/queue/messages?values=1&limit=1" | jq`. The request contract is in [../mail/stalwart-internals.md § Outbound queue listing](../mail/stalwart-internals.md#outbound-queue-listing).
4. Is Stalwart up? `systemctl status stalwart`.

**Fixes.** Fix the credential or restart the failing service. If the API is down, check its journal for the crash. If the request shape stopped working after a Stalwart upgrade, see the upgrade checklist in [stalwart-internals.md](../mail/stalwart-internals.md#upgrading-stalwart).

## DkimSignerMissing

**Meaning.** Stalwart logged `DKIM signer not found` in the last hour: it picked a signature id that doesn't exist and sent the message without that signature. When the missing id is `mail` (RSA), the message went out **unsigned** for every receiver that matters, because Gmail, Microsoft 365 and Yahoo don't verify the ed25519 one ([ADR MAIL-5](../../adr/mail.md#mail-5-dkim-is-dual-signed-rsa-2048--ed25519)). When it is `mail-ed25519`, the RSA signature still carries DMARC, but the key is missing: the provisioning unit failed to create it, or someone deleted it in the admin UI while the switch was on. Fix it all the same. Unsigned mail fails DMARC at providers that enforce it and erodes reputation (unsigned mail made an earlier Gmail throttling incident worse). The signing rule is `auth.dkim.sign` in `nix/host.nix`; with it unset, Stalwart 0.15 defaults to `rsa-<domain>` / `ed25519-<domain>`, which don't exist.

**First checks.**

1. Which rule Stalwart resolved, and the signature it names: the read-only commands in [../mail/setup.md § How signing is selected](../mail/setup.md#how-signing-is-selected).
2. `journalctl -u stalwart --since -2h | grep -iE 'signer not found|dkim'` — which sender domain? The rule only signs mail whose MAIL FROM domain is exactly the club domain, so a subdomain or foreign From goes out unsigned (and is not counted as missing).
3. Did a deploy or a web-admin edit change signing settings? The local TOML shadows the DB for the same key.

**Fixes.** Restore `auth.dkim.sign` (and the report/ARC signing keys next to it) in `nix/host.nix` and deploy. If the `mail` or `mail-ed25519` signature itself is gone from Stalwart, recreate it with the provisioning unit (`systemctl restart stalwart-dkim-config`) and check the public key still matches DNS ([../mail/setup.md § 4](../mail/setup.md#4-provision-dkim)).

## DmarcDkimFailing

**Dormant today.** Report parsing is off on Stalwart 0.15.5 because of GHSA-7hw7-gq2q-796x ([ADR MAIL-6](../../adr/mail.md#mail-6-dmarc-reports-is-its-own-mailbox-and-report-parsing-stays-off-until-the-stalwart-upgrade)), so no "DMARC report received" event is logged and this alert, like the `DmarcReportWithWarnings` journal event it counts, cannot fire. Until the upgrade (BRY-695), read the aggregate reports by hand: as an admin, open `/admin/inbox` and select **DMARC reports** (read-only, [ADR MAIL-7](../../adr/mail.md#mail-7-admins-read-dmarc-reports-in-the-admin-inbox-read-only)), or open webmail as `dmarc-reports@<domain>` (the password is in `/etc/stalwart/dmarc-reports-password`, root only); open the XML (or zip/gzip) attachments of the Google, Microsoft and Yahoo reports, and look for `<dkim>fail</dkim>` or `<spf>fail</spf>` rows with a `<disposition>` other than `none`. Do this after any DKIM, DNS or signing change and before you tighten the policy to `reject`. The rest of this section describes the alert once parsing is back.

**Meaning.** A DMARC aggregate report received in the last 6 hours (Stalwart parses reports sent to `dmarc-reports@`) shows DKIM failures for mail claiming to be from the club domain. Either our own mail is failing DKIM (signing broken, key mismatch with DNS, a forwarder breaking signatures), or someone else is sending as the domain.

**First checks.**

1. The report: Stalwart web admin → Reports (parsed reports are kept 30 days), or `journalctl -u stalwart --since -7h -o json | jq 'select(.MESSAGE == "DMARC report received with warnings")'` for the reporter and counts.
2. Look at the source IPs with failures. Our host's IP → our signing is broken: go through [DkimSignerMissing](#dkimsignermissing), and check the published key: `dig +short TXT mail._domainkey.<domain>` against `stalwart-cli --url http://127.0.0.1:8088 --credentials "admin:$(cat /etc/stalwart/admin-password)" dkim get-public-key mail 2>&1` (it prints to stderr; [../mail/setup.md § 4](../mail/setup.md#4-provision-dkim)). Unknown IPs → spoofing or a forwarder; DMARC policy already handles that and no fix is needed on the host.
3. Send a test message to a Gmail or Outlook mailbox and check "Show original" for `dkim=pass header.d=<domain> header.s=mail`.

This alert can't see a failing ed25519 signature: the `DKIMFAIL` count is the report's DMARC-evaluated DKIM result, which passes when any aligned signature passes, so the RSA one hides it (`smtp/src/reporting/analysis.rs` in Stalwart 0.15.5). Check the ed25519 key by hand after a rotation: `dig +short TXT mail-ed25519._domainkey.<domain>` against `dkim get-public-key mail-ed25519`, and the `stalwart-dkim-config` journal, which warns when Stalwart's key differs from tfvars.

**Fixes.** Fix signing or the DNS record. Reports cover a past day, so the alert keeps firing for 6 hours after the last bad report even when the fix is already in; check the next day's reports. With parsing on, if no "DMARC report received" events appear in the journal and Reports in the web admin stays empty, no reports are parsed and this alert can't fire: check that `dig TXT _dmarc.<domain>` names `dmarc-reports@` and that the mailbox exists (`journalctl -u stalwart-mailbox-config | grep "dmarc-reports ok"`). `dmarc-reports@` must not be on the postmaster list: a list address is expanded at RCPT time and the report is never analysed.

## EmailSendErrors

**Meaning.** About three or more app sends (`brygge_email_send_total{result="error"}`: magic links, invoices, invoice reminders) failed to reach the SMTP relay (Stalwart) in 15 minutes. These are hand-off failures — dial, auth, or the relay refusing — not remote bounces. Members are not getting login links or invoices. Broadcast mail goes through JMAP and is not counted.

The reminder worker retries a failed delivery up to three times, so a single failing reminder can reach the threshold by itself.

**First checks.**

1. The errors: `journalctl -u brygge --since -30min | grep -iE 'send|smtp'` — the error text is only in the journal, never in the metric.
2. Which kind: in Prometheus, `sum by (kind) (increase(brygge_email_send_total{job="<domain>/brygge-api", result="error"}[30m]))`.
3. Is Stalwart up and accepting submissions? `systemctl status stalwart`; `journalctl -u stalwart --since -30min | grep -i relay`.
4. Did the relay password change? `SMTP_PASSWORD` in `/etc/brygge/env` must match the `relay` principal ([../mail/setup.md § Rotating the brygge SMTP relay password](../mail/setup.md#rotating-the-brygge-smtp-relay-password)).

**Fixes.** Restart Stalwart if it's down; re-sync the relay password; for a single bad recipient (a reminder retrying), fix or remove the address. Re-send whatever failed once the cause is fixed; the journal lines say which sends those were.

With `EMAIL_PROVIDER=ses` the relay is Amazon SES's SMTP endpoint, not Stalwart: check the SES credentials in `/etc/brygge/env` and the account's sending status (SES console → Account dashboard; a paused account refuses every send). A send whose outcome is ambiguous (the connection broke while the message body was being written or at the end of DATA) is recorded `unknown` in `email_sends`, and is never retried automatically, because SES may already have sent it; check the recipient before resending by hand.

## MailBounced

**Meaning.** A daily notice: Stalwart gave up on at least one message in the last 24 hours. `kind="dsn_permfail"` means it sent a permanent-failure notice (DSN) to the envelope sender; `kind="double_bounce"` means that notice itself couldn't be delivered and was discarded — app mail's bounce mailbox is broken, see [../mail/setup.md § Where bounces for app mail go](../mail/setup.md#where-bounces-for-app-mail-go).

**First checks.** The DSN lands in the bounce mailbox (the shared mailbox flagged `receives_bounces`, else postmaster@) and names the recipient and the remote server's answer. `journalctl -u stalwart --since -1d | grep -iE 'permanent failure|double bounce'` gives the times.

**Fixes.** Usually data: a mistyped or dead member address — correct it in the member record. Many bounces to one provider point at a block rather than bad addresses: see [MailDeferredByProvider](#maildeferredbyprovider). Double bounces need the bounce mailbox fixed.

This rule watches the Stalwart path only. With `EMAIL_PROVIDER=ses`, app mail (magic links, fakturas, reminders) goes through Amazon SES and its bounces are [SesDeliveryFailed](#sesdeliveryfailed); Stalwart still carries the club mailboxes' own outbound mail, the magic-link fallback and anything sent before the cutover, so this alert stays.

## SesDeliveryFailed

**Meaning.** Amazon SES reported at least one app message (`kind`: magic link, faktura, reminder, …) in the last hour as not delivered, and the SES events worker stored it (`brygge_email_delivery_total`). `result` is the status the event mapped to ([sesevents README § Ordering and the rank rule](../../../backend/internal/sesevents/README.md#ordering-and-the-rank-rule)):

| `result` | SES event | What it means |
|---|---|---|
| `rejected` | Bounce `Permanent` (other subtypes) or `Undetermined`, Reject, Rendering Failure | The receiving server refused the address for good (no such mailbox, domain gone), or SES itself refused the message (virus, template). SES adds a hard-bounced address to the account-level suppression list. |
| `suppressed` | Bounce `Permanent` / `OnAccountSuppressionList` | SES did not try: the address is on the account's suppression list from an earlier hard bounce or complaint. Addresses stay there until removed. |
| `rejected_temporary` | Bounce `Transient` | SES retried and gave up (mailbox full, message too large, provider throttling). A later delivery of the same send moves it back to `accepted`. |
| `complaint` | Complaint | The recipient pressed "report spam" (Gmail doesn't report these). The address is suppressed. |

`recipient_domain_class` is only `gmail`, `outlook`, `yahoo`, `icloud` or `other`, and `smtp_status_class` is the first two parts of the enhanced status (`5.1` bad mailbox, `5.7` policy or authentication refusal, `none` when SES gave none): labels are closed sets so no address or raw domain reaches the metrics backend. The details are in the database. The alert fires once per kind, result and class and resolves an hour after the last such event.

**First checks.**

1. The events, with recipient domain, SMTP status and the receiving server's diagnostic (the alert's description carries the same query; addresses come back NULL by design, correlate on `user_id` / `related_id`):

   ```bash
   just prod-query "SELECT e.event_at, s.kind, e.event_type, e.bounce_type, e.bounce_subtype, e.recipient_domain, e.smtp_status, e.diagnostic, e.remote_mta, s.related_type, s.related_id, s.user_id FROM mail_delivery_events e LEFT JOIN email_sends s ON s.id = e.send_id WHERE e.event_type IN ('bounce', 'complaint', 'reject', 'rendering_failure') AND e.received_at > now() - interval '24 hours' ORDER BY e.event_at DESC LIMIT 20"
   ```

   Without an SSH key use `just prod-query-http` with the same SQL. `raw_reject_reason`, `raw_complaint_type` and `raw_failure_message` on `mail_delivery_events` add the reject reason, the complaint feedback type and the rendering error.
2. One address or many? Several `rejected` at one `recipient_domain` with a `5.7.x` status point at a block of the sending domain or of SES's IPs at that provider, not at bad addresses: read the diagnostic, and check the account's reputation (below).
3. Account health: SES console (eu-north-1) → Reputation metrics. AWS puts the account under review at a bounce rate of 5 % or a complaint rate of 0.1 %, and may pause sending at 10 % / 0.5 % ([reputation metrics messages](https://docs.aws.amazon.com/ses/latest/dg/reputationdashboardmessages.html), [reputation metrics](https://docs.aws.amazon.com/ses/latest/dg/reputation-dashboard-dg.html)). A club sends little, so one faktura run to stale addresses can cross 5 %.

**Fixes.**

- **`rejected` with `5.1.x` (bad mailbox or domain).** Data: correct the member's address in the member record, then resend the faktura or ask the member to log in again. Don't resend to the same address: it is now suppressed.
- **`suppressed`.** The address bounced or complained before. If the member says the address works now (mailbox recreated, typo fixed at their provider), remove it from the suppression list with the board's un-suppress action (BRY-590), or by hand: SES console → Configuration → Suppression list → Remove, or `aws sesv2 delete-suppressed-destination --email-address <address>` (SESv2 `DeleteSuppressedDestination`; the address must match the stored case exactly). Then resend. [Suppression list](https://docs.aws.amazon.com/ses/latest/dg/sending-email-suppression-list.html).
- **`complaint`.** Don't remove the suppression unless the member asks for mail again; tell the board who complained (by `user_id`). Several complaints on one kind mean that mail looks like spam to members: look at what was sent.
- **`rejected_temporary`.** Usually resolves itself (a later send succeeds); a full mailbox is the member's to fix. Repeated transient bounces at one provider are throttling: see step 2.
- **Reject or rendering failure.** A bug in what the app sent: the reason is in `raw_reject_reason` / `raw_failure_message`. Fix and resend.

Event field meanings: [Contents of event data that Amazon SES publishes to Amazon SNS](https://docs.aws.amazon.com/ses/latest/dg/event-publishing-retrieving-sns-contents.html).

## SesEventsMissing

**Meaning.** The API handed app mail to Amazon SES (`brygge_email_send_total{provider="ses", result="ok"}`) in the two hours up to 15 minutes ago, and the SES events worker took nothing off its SQS queue (`brygge_ses_events_received_total`) in that time plus the 15 minutes after. SES publishes at least a Send event for every message it accepts, so the path configuration set → SNS topic → SQS queue → worker is broken somewhere. Mail itself may well be delivered; what is lost is the record of whether it was, so [SesDeliveryFailed](#sesdeliveryfailed) can't fire and the Leveringslogg shows sends stuck at `submitted`. Events SES published in the meantime wait in the queue (4 days' retention) if the break is on the worker's side.

**First checks.**

1. Is the worker running? `journalctl -u brygge --since -3h | grep -i 'SES events'` — `SES events worker started` at boot, then receive or queue-lookup warnings (`SES events receive failed`, `SQS queue URL lookup failed`: credentials, IAM policy or network). No start line: `SES_EVENTS_QUEUE_NAME` is unset ([configuration.md](../configuration.md)).
2. Is SQS holding messages? SQS console → `brygge-<slug>-ses-events` → "Messages available". Many available and nothing received: the worker side (step 1). None available: nothing is being published.
3. Did the sends carry the configuration set? Without the `X-SES-CONFIGURATION-SET` header SES publishes no events. `just prod-query "SELECT provider, status, count(*) FROM email_sends WHERE created_at > now() - interval '3 hours' GROUP BY 1, 2"` — `submitted` with no `queued`/`accepted` across the board fits this.
4. The publishing side: SES console → Configuration sets → `brygge-<slug>` → Event destinations (enabled, SNS topic `brygge-<slug>-ses-events`); SNS console → the topic's subscription to the queue (confirmed, raw message delivery on). Setup: [../mail/ses.md](../mail/ses.md).

**Fixes.** Fix the credential, policy or Terraform-managed resource that broke (`tf-apply` is the owner's step), then restart the API if the worker gave up (`systemctl restart brygge`). Events still in the queue are processed on their own; events never published are lost, and those sends stay `submitted`.

## SesDlqNotEmpty

**Meaning.** The SES events dead-letter queue (`brygge-<slug>-ses-events-dlq`) has held messages for 15 minutes (`brygge_ses_dlq_messages`, sampled each minute). A message moves there after the worker failed to store it five times: its body didn't parse as an SES event, or the database refused the write each time. Those delivery outcomes are not recorded. The DLQ keeps a message 14 days from when it first entered the source queue, then deletes it. The worker leaves the DLQ alone; only a person moves messages out.

**First checks.**

1. Why they failed: `journalctl -u brygge --since -1d | grep -E 'SES event (unparseable|not stored)'` — the line carries `sqs_message_id` and the error.
2. The messages themselves: SQS console → the DLQ → Send and receive messages → Poll for messages. The body is the SES event JSON and contains member addresses: read it there, don't paste it anywhere.

**Fixes.** Fix the cause first (a parser gap in `backend/internal/sesevents/event.go` for an event shape SES started sending, or a database problem), deploy, then redrive: SQS console → the DLQ → Start DLQ redrive → Redrive to source queue(s) (API `StartMessageMoveTask`; [configure a dead-letter queue redrive](https://docs.aws.amazon.com/AWSSimpleQueueService/latest/SQSDeveloperGuide/sqs-configure-dead-letter-queue-redrive.html)). Redriven messages are new messages to SQS, and the store drops any event it already has, so redriving twice is safe. A message that is not an SES event at all (a test message) can be deleted from the DLQ. Redriving without the fix sends it back to the DLQ after five more failures.

## TlsCertExpiring

**Meaning.** The certificate served on `tlscheck_target` (`<domain>:443`, `mail.<domain>:443` or `mail.<domain>:465`) expires within 14 days. These are what clients see, not the files on disk. Caddy (`mail.<domain>:443`) and Stalwart (465/993) each load the `mail.<domain>` certificate from `/var/lib/acme`, and the cert's `reloadServices = [ "caddy.service" "stalwart.service" ]` makes a renewal reload Caddy and restart Stalwart. So either renewal is failing, or that reload didn't happen or didn't take. The site's own certificate (`<domain>:443`) is Caddy's own ACME, separate from this. Lifecycle: [../mail/setup.md § Certificate lifecycle](../mail/setup.md#certificate-lifecycle).

**First checks.**

1. What is served: `openssl s_client -connect mail.<domain>:465 -servername mail.<domain> </dev/null 2>/dev/null | openssl x509 -noout -enddate` (same for `mail.<domain>:443`, `mail.<domain>:993` and `<domain>:443`).
2. What is on disk: `openssl x509 -noout -enddate -in /var/lib/acme/mail.<domain>/cert.pem`, and `systemctl list-timers acme-renew-mail.<domain>.timer` and `journalctl -u acme-order-renew-mail.<domain>.service`.
3. The site's certificate: `journalctl -u caddy --since -1d | grep -iE 'certificate|acme'`.

**Fixes.**

- Disk newer than served: `systemctl reload caddy` for 443 — NixOS's Caddy unit reloads with `caddy reload --force`, which re-reads certificate files even when the config is unchanged (a plain `caddy reload` would not) — and `systemctl restart stalwart` for 465/993. Re-check all ports.
- Renewal failing: fix the ACME challenge (DNS, Caddy's webroot handler for `/.well-known/acme-challenge`, rate limits) and re-run `systemctl start acme-order-renew-mail.<domain>.service`.

After a fix the alert can linger for up to 20 minutes (the probe runs every 10).

## TlsProbeFailing

**Meaning.** The host collector's `tls_check` has reported nothing for one `tlscheck_target` for 30 minutes while the host's other metrics arrive, and that has held for 15 minutes (`for: 15m`). A probe that can't complete a TLS handshake produces no data point at all, so this is the only signal for a dead listener or a broken certificate; TlsCertExpiring stays silent then. The rule lists the targets of the collector's `tls_check` config; a target added or removed there without the matching rule change shows up here as a false alert (or a missing one).

**First checks.**

1. Handshake by hand: `openssl s_client -connect <target> -servername <host part of target> </dev/null` — connection refused means the listener is down; a handshake error or no certificate means a TLS config problem.
2. The service: `systemctl status caddy` (443) or `systemctl status stalwart` (465); their journals since the last restart.
3. The collector's view: `journalctl -u opentelemetry-collector --since -1h | grep -i tls`.
4. DNS: `dig +short <host part of target>` from the host resolves to this host.

**Fixes.** Restart the failing service; if it fails to start on a certificate error, see [TlsCertExpiring](#tlscertexpiring) for the certificate files. If the target list in `nix/host.nix` changed on purpose, update the rule and re-render.

## DiskFilling

**Meaning.** A real filesystem (`mountpoint`) has been over 85 % full for 15 minutes. On a full root filesystem Postgres, Stalwart and the journal stop writing.

**First checks.** `df -h`; `du -xh --max-depth=2 / 2>/dev/null | sort -h | tail -20`; `nix path-info -Sh /run/current-system`; `journalctl --disk-usage`; Postgres size (`sudo -u brygge psql "postgres:///brygge?host=/run/postgresql" -c "select pg_size_pretty(pg_database_size('brygge'))"`); Stalwart's data under `/var/lib/stalwart`.

**Fixes.** Old NixOS generations are the usual culprit: `nix-collect-garbage --delete-older-than 14d` and `/run/current-system/bin/switch-to-configuration boot` to prune boot entries (on a small `/boot`, this is the fix). Then old backups or dumps left in place, then mail storage. Resize the volume if growth is real.

## JournalRetentionShort

**Meaning.** The journal is within 85 % of its 500M cap (`SystemMaxUse`) and its oldest archived system file is less than 7 days old. Some unit is logging so much that history needed for investigating mail problems is being rotated away — the original mail incident lost its history this way, to the OTel collector's export-error stack traces. Retention is estimated from the file's mtime (when it was sealed), so it errs short.

**First checks.** `journalctl --disk-usage`; the noisiest units in the last hour: `journalctl --since -1h -o json | jq -r '._SYSTEMD_UNIT // .SYSLOG_IDENTIFIER' | sort | uniq -c | sort -rn | head`.

**Fixes.** Quiet the noisy unit (fix its error loop, lower its log level, or give it `LogRateLimitIntervalSec`/`LogRateLimitBurst` as the collector has — [local-collector.md § Self-telemetry and log volume](local-collector.md#self-telemetry-and-log-volume)). Raising `SystemMaxUse` is a last resort. Retention recovers only as the noisy files age out.

**Known noisy sources and how they're filtered.** Steady volume, not a runaway (about 1,300 entries an hour at 1-2 KB each is roughly 330 MB a week, which a 500M cap holds for a bit under 7 days). Two sources made up almost all of it. The sshd scanner noise is filtered at journald with `LogFilterPatterns` in `nix/host.nix` (systemd 253+; deny patterns only, matched against `MESSAGE`); the other is deliberately kept:

- **`sshd.service`: internet scanner lines.** `Invalid user`, and pre-auth disconnects/closes (`... [preauth]`), plus `banner exchange:`, `error: kex_exchange_identification:`, `Timeout before authentication` and `Unable to negotiate with … [preauth]` lines (scanners without post-quantum key exchange, BRY-693). Successful logins (`Accepted ...`, `session opened`), `Failed ...` lines and other `error:`/`fatal:` lines are not matched and stay in the journal as the audit trail. The post-quantum key-exchange warning is no longer filtered: sshd accepts only PQ key exchange (BRY-693), so it cannot occur.
- **Not filtered, on purpose: Stalwart's bare `Authentication successful` line**, written for every JMAP/IMAP/webmail poll. It is a large share of Stalwart's volume, but it is also the only record of successful mailbox logins (it is shipped upstream by the collector too), so it is kept. If it ever has to go, filter exactly `^Authentication successful$` on `stalwart.service` with `LogFilterPatterns`; no collector signal or alert reads that line. Stalwart's own log level stays at its default because the signals rely on specific info-level lines.

`journalctl` cannot show dropped messages. To debug sshd, run a second daemon in the foreground with `$(command -v sshd) -D -e -p <port>` (OpenSSH re-executes itself, so it needs an absolute path; logs go to stderr, bypassing the unit; the firewall must allow the port), or temporarily remove the matching pattern and redeploy. Check that the filters work with the per-unit count above: `sshd.service` should fall well below its earlier hourly count (about 620) after a deploy. `journalctl --disk-usage` only recovers as the old, noisy journal files age out, so the alert clears days later, not at deploy time.

## PaymentWebhookFailing

**Meaning.** A payment webhook (`provider`, `event_type` on the alert) was answered 5xx in the last hour and again 90 to 150 minutes ago. A webhook answers 5xx when the database failed while it looked up the club, attempt or payment an event belongs to, stored the event, decided its authorization or wrote its settlement ([PAY-14](../../adr/payments.md); [invariants](../reference/invariants.md#a-webhook-never-acknowledges-an-event-whose-lookup-or-settlement-failed)). The provider delivers the event again, so one failure that heals is normal and does not alert. Failures that far apart mean an event is still being refused after the provider's first quick retries (Vipps makes six retries within about three minutes, then retries hourly; Stripe backs off exponentially). The two windows are an hour wide and half an hour apart so that a burst of retries, however many minutes it lasts up to half an hour, is never in both, while hourly retries keep both filled. The price is that the alert fires about 1h30 after the first failure, and resolves about 1h15 after the last (it keeps firing for 15 minutes once the condition clears, so retries drifting past the hour don't make it flap). [PaymentAttemptStuckAuthorized](#paymentattemptstuckauthorized) is the faster signal when the attempt is left `authorized`. Members affected: a payment may be taken at the provider and not booked, or an authorization left to lapse.

The counter `brygge_payment_webhook_failure_total` has no event id, so "the same event" is "the same provider and event type". Several different events of one type failing in different hours also fire it.

**First checks.**

1. The failures and their cause: `journalctl -u brygge --since -3h | grep -E 'attempt lookup failed|club lookup failed|failed to persist event|settlement failed|decision failed|release after failed capture failed|attempt failed|order failed|webhook dispute: storing failed|webhook refund: storing failed|listing the charge.s refunds failed'`. The database error text is in the log line, never in the metric.
2. Is the database healthy? `systemctl status postgresql`; `journalctl -u postgresql --since -3h | tail`. Lock timeouts and statement timeouts show up here.
3. Which payments are not settled: `just prod-query "SELECT id, provider, status, amount, now() - updated_at AS age FROM payment_attempts WHERE status IN ('created', 'authorized') AND created_at > now() - interval '3 days' ORDER BY updated_at LIMIT 50"`. An `authorized` row is a payment the provider holds or has taken ([PaymentAttemptStuckAuthorized](#paymentattemptstuckauthorized)); a `created` row whose payer says they paid is a lookup that failed before the attempt was reached.
4. Compare with the provider: Stripe Dashboard → Developers → Webhooks → the endpoint → delivery attempts for the event; Vipps portal → webhook errors.

**Fixes.** Fix the database or the statement that fails; the providers' retries then settle the events. Waiting is enough while the retry window is open ([payments.md § Webhook retry windows](../payments.md#webhook-retry-windows)). For a Stripe event that has already used up its attempts, resend it: Dashboard → the event → Resend (up to 15 days after the event), or `stripe events resend <event id> --webhook-endpoint=<endpoint id>` (up to 30 days). Redelivery is safe: the event is stored once and every settlement write is guarded. A Vipps notification has no documented manual resend; Vipps retries hourly through attempt 29 and then daily, for up to 7 days, so settle anything older by hand, as an operator step against the provider's own record of the payment.

## PaymentAttemptStuckAuthorized

**Meaning.** The oldest payment attempt in status `authorized` is more than an hour old (`brygge_payment_attempt_oldest_authorized_age_seconds`, from `payment_attempts.updated_at`). An attempt is authorized from the decision to capture it until the write that records the capture, a few seconds. One that stays authorized is a payment the provider has taken or holds and Brygge has not booked: the capture's settlement write keeps failing, the capture call failed and the release failed too, or the event that would finish it never came again. (A lookup or decision that failed is rolled back and leaves the attempt `created`, which this alert cannot see; [PaymentWebhookFailing](#paymentwebhookfailing) is the signal for that.) The age is measured from `updated_at`, which a redelivered decision does not move, so retries don't reset it. An authorized attempt also makes every later attempt on the same order be voided, so the payer cannot pay again until it is resolved. The gauge spans every club in the database and is 0 when nothing is authorized; it goes absent (and the alert resolves) while the API cannot read the database, when [PaymentWebhookFailing](#paymentwebhookfailing) and [ApiSilent](#apisilent) are the signals.

**First checks.**

1. Which attempts: `just prod-query "SELECT id, order_id, provider, provider_reference, amount, now() - updated_at AS age FROM payment_attempts WHERE status = 'authorized' ORDER BY updated_at LIMIT 20"`.
2. What the provider says about each `provider_reference`: Stripe, the Checkout Session's PaymentIntent (`requires_capture` = still held, `succeeded` = taken, `canceled` = voided); Vipps, the payment's state in the portal (AUTHORIZED, CAPTURED, CANCELLED).
3. Why Brygge did not finish: the journal lines of [PaymentWebhookFailing](#paymentwebhookfailing), and `journalctl -u brygge --since -3h | grep <provider_reference>`.

**The one legitimate long-authorized case: a partial capture.** If someone captured less than the full amount in the Stripe Dashboard, `payment_intent.succeeded` arrives with `amount_received` below the attempt's amount; the webhook logs `captured amount does not match the attempt, not marking paid`, answers 200 (a redelivery would read the same amount) and leaves the attempt `authorized` and the order unpaid, for the board to resolve. This alert then fires and keeps firing. Check the PaymentIntent in the Stripe Dashboard against the attempt's amount, and decide with the board: refund what was captured so the payer can pay the whole amount again, or settle the shortfall outside Brygge. Either way the attempt stays `authorized` (and blocks another online payment on that order) until an operator moves it off, as a reviewed step; the alert resolves only then.

**Fixes.** If the provider has the payment captured: make the event arrive again (Stripe resend, see PaymentWebhookFailing; the redelivery books it once the database accepts the write). If the provider holds it uncaptured and the order is still unpaid, resend the event that authorized it (Stripe `checkout.session.completed`) so Brygge captures it, within the provider's hold period (typically 7 days for cards). If the authorization has lapsed or was voided and nothing was taken, the attempt can only be moved off `authorized` by hand; do that as a reviewed operator step, since the order stays unpayable online until then. Never capture or void at the provider by hand without checking the order: a duplicate payment can only be refunded afterwards.

## VippsReportSyncStale

**Meaning.** The automatic booking run's Vipps Report API pull (`brygge_vipps_report_sync_last_success_seconds`, per merchant `msn`) has not succeeded for more than 36 hours, or there is no success on record for three days or since the deployment started (the alert then carries `job` instead of `msn`). The run pulls d-1 to d-4 at every start and every 24 h, so 36 h is a missed night plus slack. Nothing new from Vipps reaches Tildel, and days older than 4 are never pulled again by the job. Booking what is already in Brygge still runs. The no-success-on-record form does not fire while the whole API is silent ([ApiSilent](#apisilent) does). A deployment without Vipps Report API credentials should not load this rule ([alerting.md § Label and job contract](alerting.md#label-and-job-contract)).

**First checks.**

1. `journalctl -u brygge --since -2d | grep -E 'vipps report sync|automatic booking'`: credential, ledger (`resolve ledger failed`) or HTTP errors, and whether the run starts at all.
2. The latest summary rows (on the host: `audit_log` is not readable through `just prod-query`): `sudo -u brygge psql "postgres:///brygge?host=/run/postgresql" -c "SELECT created_at, details->'ingest' AS ingest, details->'ingest_failed' AS ingest_failed FROM audit_log WHERE action = 'accounting.auto_booking_run' ORDER BY created_at DESC LIMIT 5"`. `failed_dates` lists the days that errored; `ledger_failed` means no date was pulled. A run writes a row only when something happened, so a quiet night has none.
3. Is the API's Vipps client configured (`VIPPS_*` in `/etc/brygge/env`)? Without it the run never pulls.

**Fixes.** Fix the credentials or the network, then restart the API (`systemctl restart brygge`): the boot run pulls d-1 to d-4 at once and the alert resolves on its success. Days older than d-4 are pulled one date at a time with `POST /api/v1/accounting/vipps/report-sync` and body `{"date": "YYYY-MM-DD"}`, as a treasurer or admin with a fresh TOTP (there is no button for it); the pull is idempotent.

## VippsChargesUnbooked

**Meaning.** A Vipps payment (`msn` on the alert) has been in Brygge for more than 7 days without a posted booking (`brygge_vipps_unbooked_charge_oldest_age_seconds`, counted from when the row reached Brygge or its year was last created or reopened, whichever is later, so a late CSV import of old charges or a year opened late does not fire at once). `msn="unknown"` is a charge imported without a merchant number; zero and negative charges count too. It is ambiguous for the automatic rules, refused (the order's faktura is not open, closed period), undone by a person and not booked again ("Angre", which is final for the automatic passes), on a draft or voided entry, or automatic booking stopped working. Only clubs with automatic booking on are counted. Charges dated in a reference year, or in a missing, closed or locked fiscal year, are left out: the treasurer's fiscal year notice (BRY-575) covers what an automatic pass would book there, and the rest waits visibly in Tildel. They come back into the gauge, with a fresh clock, once the year is open.

**First checks.**

1. Which charges: `just prod-query "SELECT msn, booking_date, amount, created_at, order_id <> '' AS order_linked, auto_declined_at IS NOT NULL AS declined, journal_entry_id IS NOT NULL AS linked FROM vipps_import_rows WHERE row_type = 'belastning' AND dismissed_at IS NULL AND (journal_entry_id IS NULL OR journal_entry_id NOT IN (SELECT id FROM journal_entries WHERE status = 'posted')) ORDER BY created_at LIMIT 20"`.
2. The latest `accounting.auto_booking_run` row (on the host, as under [VippsReportSyncStale](#vippsreportsyncstale)): `details->'vipps'` has `needs_review`, `orders_skipped` and `declined_skipped`.
3. [AutomaticBookingFailed](#automaticbookingfailed) firing too means the run itself is failing.

**Fixes.** Book or dismiss them in **Tildel** (the treasurer's step; tell them). A retired merchant's leftovers are fixed the same way.

## VippsPayoutNotCleared

**Meaning.** A Vipps payout deposit has been clearable for 48 hours (`brygge_vipps_ready_payout_oldest_age_seconds`): it is unbooked, its settlement's charges are all posted or dismissed, and neither the upload sweep nor the nightly run has cleared it, so the sweep refuses it. The clock is the latest of the deposit's upload, its settlement's last posted or dismissed charge, and the last change to the years of its two dates (a year created or reopened restarts it). Left out: deposits a person declined ("Angre innbetalingen", out of the sweep on purpose), clubs with automatic booking off or on the legacy model, deposits whose own date or settlement date lies in a reference, missing, closed or locked year (the treasurer's fiscal year notice (BRY-575) covers what an automatic pass would book there, and the rest waits visibly in Tildel), and deposits whose imported payout row has no booking date (the sweep reports those with "mangler dato"). A second deposit naming a settlement that is already cleared ("allerede avstemt") also ages into this alert; that is correct, it needs a person.

**First checks.**

1. The reasons, in the latest `accounting.auto_booking_run` row, on the host: `sudo -u brygge psql "postgres:///brygge?host=/run/postgresql" -c "SELECT created_at, details->'vipps'->'payouts_failed' AS payouts_failed, details->'vipps'->'payouts_skipped' AS skipped FROM audit_log WHERE action = 'accounting.auto_booking_run' ORDER BY created_at DESC LIMIT 3"`. A settlement that does not net to 0 is listed in `payouts_failed` although the sweep itself counts it as skipped. A stuck state writes a summary row every night, so the latest row always shows it.
2. Or click **Synkroniser** and read the Vipps payout section.

**Fixes.** Per reason: the deposit is not the net payout, or the settlement does not net to 0 (check the fee rows, and a charge imported twice, BRY-560); a closed period (reopen it or book by hand); two settlements on one day, or a settlement already cleared by another deposit (clear by hand with **Avstem Vipps-utbetaling**, or dismiss the duplicate deposit).

## AutomaticBookingFailed

**Meaning.** The last automatic booking run for `provider` (`vipps` or `stripe`) failed or was aborted (`brygge_accounting_auto_booking_last_run_failed` = 1): a step returned an error, the run hit its 10-minute deadline or was cancelled, the system actor could not be resolved, or the payout sweep or bank auto-assign could not run. A busy booking slot and a failed Report API pull do not count ([VippsReportSyncStale](#vippsreportsyncstale) covers the second). The next run retries; the alert resolves after the next good one (the nightly run, the next start, or for Stripe the next event).

**First checks.**

1. The latest summary row's `errors` (and `aborted`), on the host: `sudo -u brygge psql "postgres:///brygge?host=/run/postgresql" -c "SELECT created_at, details->'errors' AS errors, details->'aborted' AS aborted, details->'vipps'->'payouts_error' AS payouts_error, details->'bank'->'error' AS bank_error FROM audit_log WHERE action = 'accounting.auto_booking_run' ORDER BY created_at DESC LIMIT 3"`.
2. `journalctl -u brygge --since -2d | grep 'automatic booking'` for the error text and the run's one summary line.
3. Is the database healthy (`systemctl status postgresql`)? A run that keeps hitting its deadline points at locks or a slow query.

**Fixes.** Fix what the error names; restart the API (`systemctl restart brygge`) to run again at once instead of waiting for the night.
