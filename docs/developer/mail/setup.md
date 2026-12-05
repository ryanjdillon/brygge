# Mail Server Setup

Brygge runs its own mail server on the same NixOS VM as the API:

- **Stalwart** — all-in-one SMTP + IMAP + JMAP server (Rust). Handles inbound mail, outbound relay, role mailboxes (`treasurer@<domain>`, `secretary@<domain>`, etc.), and DKIM signing.
- **Bulwark** — JMAP webmail client (Next.js, via official container). Accessed at `webmail.<domain>`.
- **Caddy** — terminates TLS for HTTPS traffic (JMAP, admin UI, webmail). Stalwart terminates TLS itself for SMTPS/IMAPS.

Role mailbox data lives on the server in RocksDB, outlasting any individual board member.

---

## Architecture

```
                    ┌───────────────────────────────────────────────┐
                    │              Hetzner CX23 VM                  │
                    │                                               │
  smtp :25      ────┼──▶ Stalwart (Rust)                            │
  smtps :465    ────┼──▶ SMTP/IMAP/JMAP server                      │
  submission :587   │   • RocksDB storage                           │
  imaps :993    ────┼──▶ • DKIM signer (rspamd-equivalent built-in) │
                    │   • Spam filter                               │
                    │                                               │
                    │     HTTP (JMAP+admin) on 127.0.0.1:8088       │
                    │                 ▲                             │
                    │                 │                             │
  https :443    ────┼──▶ Caddy ───────┤ reverse-proxy               │
                    │   (TLS)         │                             │
                    │                 └──▶ podman: bulwark (3000)   │
                    │                                               │
                    │   security.acme → /var/lib/acme/mail.<dom>/   │
                    └───────────────────────────────────────────────┘

  Public DNS (Hetzner Cloud DNS, managed by terranix):
    @          MX  10 mail.<domain>
    mail       A   <server IP>          (plus rDNS PTR → mail.<domain>)
    webmail    A   <server IP>
    @          TXT v=spf1 mx -all
    mail       TXT v=spf1 a -all     (SPF for the EHLO name: bounces have an empty sender)
    mail._domainkey TXT "v=DKIM1; k=rsa; p=<part 1>" "<part 2>"   (2048-bit, two strings)
    mail-ed25519._domainkey TXT "v=DKIM1; k=ed25519; p=<44 chars>"  (once dkim_ed25519_public_key is set)
    _dmarc     TXT v=DMARC1; p=quarantine; rua=mailto:dmarc-reports@<domain>; fo=1
    autoconfig CNAME mail.<domain>
    _imaps._tcp      SRV 0 0 993 mail.<domain>.
    _submission._tcp SRV 0 0 587 mail.<domain>.

  Optional, when Stripe sends receipts from the club's domain
  (see "Stripe custom email domain" below):
    @          TXT stripe-verification=<value>   (second string beside SPF)
    <token>._domainkey CNAME <token>.dkim.custom-email-domain.stripe.com.  (six)
    bounce     CNAME custom-email-domain.stripe.com.
```

All config lives in `nix/host.nix` under `services.stalwart` and the Caddy/oci-containers blocks. Per-club values (domain, admin email, ACME contact) come from `terraform/terraform.tfvars.json` via the flake's `clubConfig`.

---

## First-time setup

Prerequisites:

- Base [deploy flow](../deploy.md) completed up through the NixOS bootstrap and brygge itself running
- `mail.<domain>` and `webmail.<domain>` A records published (handled by `nix run .#tf-apply` — included in the standard deploy DNS set)
- Port 25 outbound unblocked by Hetzner (see [below](#hetzner-port-25))

### 1. Deploy the mail stack

```bash
nix run .#deploy -- <server-ip>
```

The first deploy with Stalwart takes ~10-15 min (new container images for Bulwark + Stalwart binary download). Subsequent deploys are much faster.

### 2. Create the bootstrap admin password

Stalwart doesn't auto-generate an admin password. Create one on the server:

```bash
PASS=$(openssl rand -base64 24)
echo "Stalwart admin password: $PASS   (save this)"

# Note: `printf '%s'` avoids the trailing newline that `<<<` would add.
# Stalwart compares the file byte-for-byte against the login input, so a
# trailing newline would make the password fail authentication.
printf '%s' "$PASS" | ssh root@<server-ip> "install -d -m 0700 -o root /etc/stalwart && install -m 0400 -o root /dev/stdin /etc/stalwart/admin-password"

ssh root@<server-ip> 'systemctl restart stalwart'
```

Verify systemd loaded the credential:

```bash
ssh root@<server-ip> 'ls /run/credentials/stalwart.service/'
# should list: admin_password
```

### 3. Log in to Stalwart admin

Open `https://mail.<domain>/` and log in as `admin` + the password from step 2.

First action in the admin UI:

**Configuration → Authentication → Principals** → create a real admin user with a new password. Optionally delete/rotate the bootstrap `admin` fallback afterwards.

DKIM is **not** configured through the UI — it's provisioned declaratively by the `stalwart-dkim-config` systemd service (defined in `nix/host.nix`). See the next two steps for the keypair-and-tfvars side of that flow.

### 4. Provision DKIM

Without a DKIM signature whose selector is published in DNS — and a signing rule that actually selects it — outbound mail goes out unsigned or with an unverifiable signature, so DMARC passes only via the weaker SPF leg. That weighs into spam scores at every major receiver and disqualifies the message from BIMI rendering on stricter providers (Yahoo / Apple).

The fix is fixed signatures, selected for outbound signing, with their public keys published in DNS: RSA-2048 with selector `mail` at `mail._domainkey.<domain>`, and ed25519 with selector `mail-ed25519` at `mail-ed25519._domainkey.<domain>`. Each signature's id is also its selector. Mail is dual-signed, RSA first ([ADR MAIL-5](../../adr/mail.md#mail-5-dkim-is-dual-signed-rsa-2048--ed25519)): Gmail, Microsoft 365 and Yahoo verify only RSA, so RSA is the one that carries DMARC, and the ed25519 signature is extra. The RSA steps come first below; the ed25519 steps follow in [Adding the ed25519 signature](#adding-the-ed25519-signature). The flow under Stalwart **0.15.x** is:

- **Stalwart side**: `nix/host.nix` → `systemd.services.stalwart-dkim-config` runs after every boot and idempotently calls `stalwart-cli dkim create rsa <domain> mail mail` and `stalwart-cli dkim create ed25519 <domain> mail-ed25519 mail-ed25519` (arguments: algorithm, domain, signature id, selector). Stalwart **generates and owns the keypair internally** — there is no way to import an externally-managed private key via the 0.15 CLI. Each signature is stored as DB keys `signature.<id>.*`; the command does not touch the signing rule (see [How signing is selected](#how-signing-is-selected)).
- **DNS side**: `terraform/hetzner/dns.nix` → `mail_dkim` publishes the RSA public key at `mail._domainkey.<domain>`, sourced from `tfvars.dkim_public_value`, and `mail_dkim_ed25519` publishes the ed25519 key at `mail-ed25519._domainkey.<domain>` from `tfvars.dkim_ed25519_public_key`. Each record exists only when its variable is non-empty. The operator copies the public halves out of Stalwart and pastes them into tfvars.

Operator one-time setup per club:

```bash
# 1. Deploy. The systemd unit creates the DKIM signature inside
#    Stalwart on first run (idempotent — repeat runs are no-ops).
#    Stalwart 0.15 generates a 2048-bit RSA keypair internally; there
#    is no flag to choose another size.
just deploy <host>

# 2. Derive the chunked TXT value on the server and save it locally.
#    Two non-obvious bits inside the SSH script:
#      a) `stalwart-cli` prints the public key to stderr, hence 2>&1.
#         The line reads `Public DKIM key for signature mail: "<base64>"`;
#         the sed keeps the bare base64 `p=` value — the `v=DKIM1; k=rsa;`
#         prefix is added below.
#      b) The CLI has no default URL/credentials — they must be passed
#         explicitly. We read the admin password from the on-disk
#         bootstrap file.
#    The awk one-liner chunks the full DNS value into ≤255-byte quoted
#    substrings (Hetzner DNS enforces RFC 1035's per-string limit;
#    a 2048-bit RSA pubkey base64-encodes to ~392 bytes — exceeds the
#    limit as a single string).
ssh root@mail.<domain> '
  ADMIN_PW=$(cat /etc/stalwart/admin-password)
  KEY=$(stalwart-cli --url http://127.0.0.1:8088 --credentials admin:"$ADMIN_PW" \
          dkim get-public-key mail 2>&1 \
          | sed -n "s/.*Public DKIM key for signature mail: \"\(.*\)\"/\1/p")
  printf "v=DKIM1; k=rsa; p=%s" "$KEY" \
    | awk "{s=\$0;o=\"\";while(length(s)>0){c=substr(s,1,255);s=substr(s,256);o=o (o==\"\"?\"\":\" \") \"\\\"\" c \"\\\"\"}print o}"
' > /tmp/dkim-value.txt

# Sanity-check: one line, ~414 bytes for a 2048-bit key.
wc -c /tmp/dkim-value.txt

# 3. Inject into tfvars via jq --rawfile (avoids any long-string
#    pasting through the terminal, which gets mangled by line-wrap).
jq --rawfile v /tmp/dkim-value.txt \
  '.dkim_public_value = ($v | rtrimstr("\n"))' \
  terraform/terraform.tfvars.json > /tmp/t && mv /tmp/t terraform/terraform.tfvars.json

# 4. Publish the public key in DNS.
nix run .#tf-apply
```

If `tf-apply` rejects with `a TXT string exceeds 255 characters`, the chunking didn't happen — re-run step 2 and inspect `/tmp/dkim-value.txt` (must contain `"chunk1" "chunk2"` with the space-separated quoted form). If `jq` errors with `control characters from U+0000 through U+001F`, the tfvars file got line-wrapped by a previous attempt — `git restore terraform/terraform.tfvars.json` and start over from step 3.

Verify the DNS record matches what Stalwart is signing with:

```bash
dig TXT mail._domainkey.<domain> @hydrogen.ns.hetzner.com +short
# expect two quoted strings: "v=DKIM1; k=rsa; p=MIIB..." "...AQAB"

# On the mail host as root (stalwart-cli is on PATH; prints to stderr):
stalwart-cli --url http://127.0.0.1:8088 \
  --credentials "admin:$(cat /etc/stalwart/admin-password)" \
  dkim get-public-key mail
# the base64 must equal the p= value above with the two strings joined
```

Verify the systemd unit:

```bash
ssh root@<server-ip> -- systemctl status stalwart-dkim-config
ssh root@<server-ip> -- journalctl -u stalwart-dkim-config -n 50 --no-pager
# First run: "DKIM signature mail (rsa) created." and
#            "DKIM signature mail-ed25519 (ed25519) created."
# Subsequent runs: "DKIM signature <id> (<algo>) already present — nothing to do."
```

End-to-end check: send a test message to a Gmail and an Outlook mailbox and look at the recipient's `Authentication-Results` ("Show original" in Gmail). It should read `dkim=pass header.d=<domain> header.s=mail`. If there is no DKIM result at all, the message went out unsigned — check the signing rule below. If it shows another selector, the unit didn't converge — see [BIMI guide § DKIM provisioning](bimi.md#dkim-provisioning) for troubleshooting.

#### Adding the ed25519 signature

The first deploy of this unit creates the `mail-ed25519` key, but Stalwart doesn't sign with it until `dkim_ed25519_sign` is `true` in tfvars. The switch exists because a receiver that verifies ed25519 and finds no key in DNS records a failing signature: DMARC still passes on RSA, but the failure shows up in reports. So the key goes into DNS first. Do this once per club, and again after an ed25519 key rotation:

```bash
# 1. Deploy. The unit creates the mail-ed25519 signature next to mail.
just deploy <host>

# 2. Read the public key on the mail host. stalwart-cli is on root's PATH
#    (systemPackages); `systemctl show -p Environment stalwart-dkim-config`
#    shows the unit's PATH with the same pinned 0.15.5 CLI. It prints
#    `Public DKIM key for signature mail-ed25519: "<base64>"` on stderr.
#    An ed25519 key is 44 base64 characters, so the whole TXT value
#    (`v=DKIM1; k=ed25519; p=<key>`, 66 bytes) fits one TXT string.
KEY=$(ssh root@mail.<domain> '
  stalwart-cli --url http://127.0.0.1:8088 \
    --credentials "admin:$(cat /etc/stalwart/admin-password)" \
    dkim get-public-key mail-ed25519 2>&1 \
    | sed -n "s/.*Public DKIM key for signature mail-ed25519: \"\(.*\)\"/\1/p"')
echo "$KEY"   # expect 44 characters ending in "="

# 3. Put the bare key in tfvars. dns.nix adds the v=DKIM1; k=ed25519; p= prefix.
jq --arg k "$KEY" '.dkim_ed25519_public_key = $k' \
  terraform/terraform.tfvars.json > /tmp/t && mv /tmp/t terraform/terraform.tfvars.json

# 4. Publish it, then check DNS serves it.
nix run .#tf-apply
dig +short TXT mail-ed25519._domainkey.<domain> @hydrogen.ns.hetzner.com
# expect "v=DKIM1; k=ed25519; p=<the same key>"

# 5. Turn on signing and deploy again.
jq '.dkim_ed25519_sign = true' \
  terraform/terraform.tfvars.json > /tmp/t && mv /tmp/t terraform/terraform.tfvars.json
just deploy <host>
```

Guards: the flake refuses to evaluate with `dkim_ed25519_sign = true` and an empty `dkim_ed25519_public_key`, or a key that isn't 44 base64 characters; Terraform validates the same format. After step 3, `stalwart-dkim-config` compares Stalwart's `mail-ed25519` key with the tfvars key on every run and logs a `WARN` when they differ, so `journalctl -u stalwart-dkim-config` after the step 5 deploy should read `ed25519 public key matches tfvars dkim_ed25519_public_key.`

Check a sent message: Gmail's "Show original" shows `dkim=pass header.s=mail` and `dkim=neutral (no key) header.s=mail-ed25519`. The `neutral (no key)` result is expected, because Gmail doesn't verify ed25519, and DMARC still passes on RSA. The raw headers carry two `DKIM-Signature:` headers, one `a=rsa-sha256; s=mail` and one `a=ed25519-sha256; s=mail-ed25519`. A receiver that verifies ed25519 (for example an [RFC 8463](https://www.rfc-editor.org/rfc/rfc8463) test service) should report `pass` for both.

To roll back, set `dkim_ed25519_sign = false` and deploy. Leave the DNS record in place: it does no harm, and turning signing on again needs it.

**Rebuilding the host or restoring Stalwart's database:** the unit then creates a new `mail-ed25519` key that does not match the DNS record, and the `WARN` above goes only to the unit's journal, which no alert reads. Set `dkim_ed25519_sign = false` before that deploy, then repeat steps 2 to 5. After the switch goes on, read Yahoo's aggregate reports for a week: Yahoo does not verify ed25519 and records `perm_fail` for it ([ADR MAIL-5](../../adr/mail.md#mail-5-dkim-is-dual-signed-rsa-2048--ed25519)).

#### How signing is selected

Creating a signature does not make Stalwart use it. Which signatures sign outbound mail is decided by the `auth.dkim.sign` expression, set in `nix/host.nix` under `services.stalwart.settings`:

```nix
auth.dkim.sign = [
  { "if" = "sender_domain == '${cfg.domain}'"; "then" = dkimSignExpr; }
  { "else" = "false"; }
];
```

`dkimSignExpr` is `"['mail']"`, or `"['mail', 'mail-ed25519']"` when `dkim_ed25519_sign` is on. Stalwart 0.15.5 evaluates the expression to a list of ids and adds one `DKIM-Signature` header per id that exists (`smtp/src/inbound/data.rs`, the "DKIM sign" loop); an id that doesn't exist is skipped with `DKIM signer not found`.

Left unset, Stalwart 0.15 defaults to `['rsa-' + sender_domain, 'ed25519-' + sender_domain]`. Neither id exists, so it logs `DKIM signer not found` and sends the message unsigned. ARC sealing (`auth.arc.seal`), DMARC/TLS report signing (`report.dmarc.sign`, `report.dmarc.aggregate.sign`, `report.tls.aggregate.sign`), DKIM/SPF failure report signing (`report.dkim.sign`, `report.spf.sign`; RFC 6591), bounce/DSN signing (`report.dsn.sign`) and Sieve-generated mail (`sieve.trusted.sign`) default to `rsa-` / `ed25519-` + `report.domain`, which don't exist either, so all of them are set to the same list. ARC sealing takes a single id and stays `mail`.

The generated TOML is the local configuration, and **a key set there shadows the same key in Stalwart's DB** at boot and on reload. So the signing rule in `host.nix` always wins; editing it in the admin UI has no effect, and Stalwart logs the expected "Database key defined in local configuration" warning. Never set `config.local-keys` — it replaces Stalwart's whole default list of local keys rather than adding to it. A change to these settings takes effect on deploy: the generated TOML is part of the unit's `ExecStart`, so the service restarts.

Read-only verification on the mail host (as root):

```bash
PW=$(cat /etc/stalwart/admin-password); U=http://127.0.0.1:8088

# The signing rule Stalwart resolved. Array entries are zero-padded:
# expect auth.dkim.sign.0000.then = "['mail']" (or "['mail', 'mail-ed25519']"
# with dkim_ed25519_sign on), auth.dkim.sign.0001.else = "false"
curl -fsS -u "admin:$PW" "$U/api/settings/keys?prefixes=auth.dkim" | jq .

# The signatures themselves, without the private keys
# (the prefix matches both mail and mail-ed25519)
curl -fsS -u "admin:$PW" "$U/api/settings/keys?prefixes=signature.mail" \
  | jq '.data |= with_entries(select(.key | endswith(".private-key") | not))'

# No missing-signer or key-file errors since the last restart
journalctl -u stalwart --since -30min | grep -iE 'signer not found|dkim|Failed to read file'
```

Then send to Gmail and Outlook as above and confirm `dkim=pass header.d=<domain> header.s=mail`.

Also confirm that the app's header From (`EMAIL_FROM`, `relay@<domain>`), its envelope sender (the bounce mailbox, see [§ 6](#where-bounces-for-app-mail-go)) and the board mailboxes use `@<domain>`. The rule only signs mail whose MAIL FROM domain — after the relay rewrite — is exactly the club domain; mail from any other domain, including a subdomain, goes out unsigned.

### 5. Role mailboxes (board addresses)

Brygge provisions board-role mailboxes (`kasserar@`, `leiar@`, `hamnesjef@`, etc.) **declaratively** via the `stalwart-mailbox-config.service` systemd unit, sourced from `terraform/terraform.tfvars.json` → `board_mailboxes`. The same unit also generates a service password per shared principal at `/etc/stalwart/board-mailbox-passwords.json` so the brygge backend can authenticate JMAP calls on behalf of the role.

Operator workflow: edit `board_mailboxes` in tfvars, `nix run .#deploy`, done. **Do NOT create board mailboxes through the Stalwart admin UI** — they'd be unmanaged and the reconciler won't apply ACL converge to them.

For everything else (single-user accounts that aren't role-mapped, like a person's personal mailbox if you choose to host one), the UI flow still works: **Management → Accounts → New**. These are unmanaged from Brygge's perspective.

The role-gated shared-inbox feature that lets board members read + reply to these mailboxes from `/admin/inbox` is documented separately in [inbox.md](inbox.md). It depends on `board_mailboxes` being populated.

### 6. Provision the brygge SMTP relay account

Brygge sends mail (magic links, invoices, broadcasts) as a dedicated `relay@<domain>` principal — separate from any human mailbox so that webmail-side renames or password changes can't break service mail.

The `relay@<domain>` principal is provisioned **declaratively** by the `stalwart-relay-account.service` systemd unit defined in `nix/host.nix`. You only have to supply its password as a server-side file:

```bash
ssh root@<server-ip> 'install -m 0400 -o root /dev/stdin /etc/stalwart/relay-password' <<< "<strong-password>"
ssh root@<server-ip> 'systemctl restart stalwart-relay-account.service'
```

The unit waits for Stalwart's admin API, then either creates the principal (first run) or updates its bcrypt secret (subsequent runs). It runs at every boot, so the principal stays in sync with the password file.

`relay@` is **send-only**: it has a 1-byte quota, so nothing can be delivered to it.

#### Where bounces for app mail go

A DSN or remote bounce goes to the envelope sender (`MAIL FROM`, later `Return-Path`). If that were `relay@`, the DSN would fail "over quota" and Stalwart would drop it as a double bounce, so delivery failures for magic links and fakturas would be invisible. `services.stalwart.settings` in `nix/host.nix` therefore sets, for the `relay` login only:

- `session.mail.rewrite` — rewrites the envelope sender to the **bounce mailbox**: the one `board_mailboxes` entry with `"receives_bounces": true` (must be `type = "shared"`; evaluation fails on two flagged entries or a flagged list), else `postmaster@<domain>`, which forwards to `admin_email`. Every other sender is left as-is. The choice and its assertions live in `nix/mail-bounce.nix`; `nix flake check` runs them against fixtures (`nix/tests/mail-bounce.nix`), since CI never sees a real tfvars.
- `session.auth.must-match-sender` — relaxed only when the login is `relay` **and** the sender is the bounce mailbox, so the check closes again if the rewrite is ever removed.

The header From (`EMAIL_FROM`) and Reply-To are unchanged, and the rewrite stays on the club domain, so SPF, DKIM (signed for the rewritten domain) and DMARC alignment are unaffected. DSNs carry an empty sender, so they can't loop. Shared-inbox sends authenticate as their own principal and keep their own Return-Path.

To route bounces to the general mailbox, set `"receives_bounces": true` on its entry (e.g. `post@`) in the local tfvars and deploy. Auto-replies ("out of office") are addressed to the header From, `relay@`, and still fail over quota — BRY-407 tracks a Bounces folder and refusing mail to `relay@` outright.

Verify after a deploy:

```bash
PW=$(cat /etc/stalwart/admin-password); U=http://127.0.0.1:8088
# The resolved rules (array entries are zero-padded): expect
# session.mail.rewrite.0000.then = "'<bounce mailbox>'" and
# session.auth.must-match-sender.0001.else = "true"
curl -fsS -u "admin:$PW" "$U/api/settings/keys?prefixes=session.mail.rewrite&prefixes=session.auth.must-match-sender" | jq .
# A magic link to a made-up mailbox at a large provider should log a DSN to
# the bounce mailbox, with no "over quota" or "double bounce"
journalctl -u stalwart --since -10min | grep -iE 'dsn|over quota|double bounce'
# postmaster@ forwards to admin_email; this must print nothing
journalctl -u stalwart-mailbox-config -b | grep 'failed to sync postmaster members'
# postmaster must be a list ("list" below) and the unit must say so
journalctl -u stalwart-mailbox-config --since -10min | grep -i postmaster   # "postmaster ok: list → <admin_email>"
curl -fsS -u "admin:$PW" "$U/api/principal/postmaster" | jq '.data.type, .data.externalMembers'
```

#### postmaster@ must be a list (BRY-409)

Stalwart expands `externalMembers` only for `type: "list"`. If `postmaster` ever existed as an individual mailbox, PATCHing `externalMembers` is accepted and ignored: app bounces land in an unread mailbox and nothing is delivered to `admin_email`. `stalwart-mailbox-config` therefore converts it: a principal's type cannot change, so it exports the mailbox, deletes the principal and recreates it as a list. The journal shows `converting postmaster from individual to list`, then `postmaster ok: list → <admin_email>, address postmaster@<domain> (not dmarc-reports@<domain>)`. A `WARN: postmaster not a list after sync` means it is still not forwarding. `dmarc-reports@<domain>` is not on this list: it is an individual mailbox of its own, made by the same unit (`created dmarc-reports@<domain> mailbox`, then `dmarc-reports ok: individual mailbox …, no forwarding`). The mailbox needs `roles: ["user"]` (without it, delivery fails with 550 and login fails); the unit sets it on create and repairs it on every run. A list address is replaced by its members at RCPT time, so a report address on the list would be forwarded and never analysed ([ADR MAIL-6](../../adr/mail.md#mail-6-dmarc-reports-is-its-own-mailbox-and-report-parsing-stays-off-until-the-stalwart-upgrade)).

**Stalwart is restarted after the conversion.** Stalwart 0.15 caches recipient lookups (directory cache, on by default, positive TTL 24 h). `postmaster@` stays cached as a mailbox after the type change, so SMTP skips list expansion and local delivery rejects with `550 5.5.0 This account is not authorized to receive email.` even though type and `externalMembers` are right. Only a restart clears the cache, so when the unit creates the list it ends by running `systemctl try-restart --no-block stalwart.service` and logs `restarted stalwart to clear its 24h recipient cache (postmaster was cached as a mailbox, or dmarc-reports@ as an unknown address)`. The same restart follows the creation of the `dmarc-reports` mailbox: lists are never cached (`crates/directory/src/core/cache.rs:46-51`), but an RCPT for `dmarc-reports@` between its removal from the postmaster list and the creation of the mailbox is cached as invalid for 1 h. The restart runs at the end of the unit (board mailbox calls need the API), is non-blocking, and happens only on a run that creates the list or the mailbox; the next run finds a list and does not restart. If you see the 550 anyway, run `systemctl restart stalwart`. Lists do not need the `email-receive` permission or any role, and `roles: ["user"]` is rejected for a list (`Principal "user" cannot be added as a member.`); do not add either.

Common miss: any principal type change (individual to list or back) needs a Stalwart restart, or a 24 h wait, before it takes effect for inbound mail.

The old messages are archived before the principal is deleted. The unit adds a throwaway secret to the principal (existing secrets are kept; a production individual `postmaster` has none) and removes it again when the export ends, success or failure. It logs in over JMAP as `postmaster` (`/jmap/session`; the session's `apiUrl` and `downloadUrl` name `http://mail.<domain>:8088`, so the unit swaps that origin for `http://127.0.0.1:8088`), lists every message in one query sorted by `receivedAt`, and downloads each as a raw `.eml` into `/var/lib/stalwart-exports/postmaster-<YYYYmmdd-HHMMSS>/` (`0700` directory, `0600` files, root only, outside `/nix/store`). It then checks that every file is non-empty, that the file count equals the server's `total`, and, immediately before the DELETE, that the total has not changed. Mail accepted in the milliseconds between that last check and the DELETE would still be lost; the window is tiny but not zero.

If anything fails the principal is left untouched, the partial export directory is removed, and the journal says `WARN: postmaster not converted (export, re-check or delete failed)`. The unit runs on every boot and deploy, so the conversion is retried each time until it succeeds. If the delete works but creating the list does not, the unit logs `ERROR: postmaster was deleted but the list could not be created` and fails, so the deploy surfaces it; the archive is kept. The export directory is not part of the nightly pg_dump backup; copy it off the host if you want it kept.

Read the archive with `scp -r` to your machine and open the `.eml` files in any mail client. Re-importing them into a mailbox is not automated. The attachments of aggregate reports are the compressed DMARC XML.

Dry run before the real conversion: on the host run `touch /etc/brygge/postmaster-export-dryrun && systemctl restart stalwart-mailbox-config`. The unit exports and verifies, removes the temporary secret, deletes nothing, and logs `dry run: would convert (N messages exported to <dir>)`. Read `journalctl -u stalwart-mailbox-config --since -5min | grep -i postmaster`, inspect the `.eml` files, then `rm /etc/brygge/postmaster-export-dryrun` and redeploy (or restart the unit) for the real conversion. The dry-run export directory is kept; the real run writes a new one. Only an existing non-list `postmaster` triggers any of this.

Verify the forwarding after the deploy: `ls -l /var/lib/stalwart-exports/` (only present if a conversion happened), then send a mail from a personal address to `postmaster@<domain>` and check `journalctl -u stalwart --since -5min` for a delivery attempt to the `admin_email` domain, and that it arrives.

Then check that the DSN appears in the bounce mailbox, and that a normal magic link still passes DKIM/SPF/DMARC with `Return-Path: <bounce mailbox>`.

### 7. Wire brygge to SMTP

Edit `/etc/brygge/env` on the server:

```
SMTP_HOST=mail.<domain>
SMTP_PORT=465
SMTP_USERNAME=relay
SMTP_PASSWORD=<same value as /etc/stalwart/relay-password>
EMAIL_FROM=<Club Name> <relay@<domain>>
EMAIL_REPLY_TO=post@<domain>
```

Notes:

- **Port 465 (implicit TLS)**, not 587. Brygge's SMTP client supports both; 465 sidesteps an intermittent STARTTLS hang in current Stalwart.
- **`SMTP_USERNAME=relay`** — the bare principal name, not the email address. Stalwart's auth lookup uses the principal slug.
- **`SMTP_HOST=mail.<domain>`** — use the public hostname so the TLS SNI matches the cert. Don't use `localhost` or `127.0.0.1`.
- **`EMAIL_FROM`** is the header From. The app also hands `relay@<domain>` to Stalwart as the envelope sender, but Stalwart rewrites that to the bounce mailbox ([§ 6](#where-bounces-for-app-mail-go)), so `Return-Path` is never `relay@`.
- **`EMAIL_REPLY_TO`** sets the `Reply-To:` header so member replies land in the monitored `post@` shared inbox instead of the send-only `relay@` account.
- **`SMTP_PASSWORD` must equal the contents of `/etc/stalwart/relay-password`.** When rotating, update both files and restart `stalwart-relay-account.service` and `brygge.service`.

Restart brygge:

```bash
ssh root@<server-ip> 'systemctl restart brygge'
```

Test by requesting a magic link against `https://<domain>/api/v1/auth/magic-link`. The email should arrive in your inbox within ~30s.

### 8. First Bulwark login

Open `https://webmail.<domain>/` — Bulwark's login screen. Enter:

- Email: one of your role mailboxes (e.g. `admin@<domain>`)
- Password: the mailbox's password (not the Stalwart admin password — those are separate)

Bulwark connects via JMAP to `https://mail.<domain>` and presents the inbox.

---

## Day 2 operations

### Role mailbox passwords (managed mailboxes)

**Do not set or rotate a managed board mailbox's password in the Stalwart
admin UI.** Managed mailboxes are those declared in tfvars `board_mailboxes`
with `managed=true` (the default). For those, `stalwart-mailbox-config.service`
owns a machine-generated service password stored in
`/etc/stalwart/board-mailbox-passwords.json` (root:brygge 0640). The Brygge
backend authenticates JMAP as the mailbox using that file's value to drive the
role-gated shared inbox (`/admin/inbox`).

**Lifecycle — when does the JSON password change?** Never automatically.
It is **not** rotated on a schedule, per deploy, or per boot. The unit is
create-if-absent: a value is written exactly once, the first time that
address has no entry in the JSON, and is then stable indefinitely. It
changes only when:

1. **The JSON entry is missing** — a brand-new mailbox, or the file was
   reset/lost. The next run of `stalwart-mailbox-config.service` mints a
   fresh random password and `PATCH`es it into Stalwart.
2. **You deliberately rotate it** — delete the address's key from the JSON
   and restart the unit (procedure below).

There is no expiry and no background rotation. A given officeholder can
keep the same mailbox password until you choose to rotate it.

The unit is **create-if-absent**: it only generates/sets a password when the
JSON has no entry for that address. Consequences:

- Setting a password in the admin UI does **not** get overwritten on the next
  deploy (the JSON entry still exists, so the unit leaves it). Instead Stalwart's
  RocksDB and the JSON file **diverge**: Bulwark/IMAP login uses the UI value,
  but Brygge's shared inbox still uses the stale JSON value and silently breaks.
- The unit only re-PATCHes a fresh random password if the JSON entry is
  **missing** (file reset, or a brand-new mailbox).

To hand a managed mailbox to an incoming officeholder, read the current
password out of the file rather than setting one in the UI:

```bash
ssh root@<server-ip> 'jq -r ".\"treasurer@<domain>\"" /etc/stalwart/board-mailbox-passwords.json'
```

To **rotate** a managed mailbox password (keeps Brygge in sync):

```bash
# Drop the entry, then let the provisioning unit regenerate + re-PATCH it.
ssh root@<server-ip> '
  jq "del(.\"treasurer@<domain>\")" /etc/stalwart/board-mailbox-passwords.json > /tmp/p \
    && install -m 0640 -o root -g brygge /tmp/p /etc/stalwart/board-mailbox-passwords.json && rm /tmp/p
  systemctl restart stalwart-mailbox-config
  systemctl restart brygge-inbox-validate brygge'
# Then read the new value back out of the JSON file (command above) and
# hand it to the officeholder.
```

Archive is preserved across rotation — they see full mail history on first
login. No NixOS deploy needed; the unit writes to RocksDB immediately.

For a **genuinely unmanaged account** (a personal mailbox, or an entry with
`managed=false` — not in `board_mailboxes`), the admin UI flow is correct and
the password persists: **Management → Accounts → set new password**.

### Adding a new role

Edit `board_mailboxes` in `terraform/terraform.tfvars.json` and
`nix run .#deploy` — same as [step 5](#5-role-mailboxes-board-addresses). The
`stalwart-mailbox-config.service` unit creates the principal and seeds its
service password. **Do not add board mailboxes through the Stalwart admin UI** —
they'd be unmanaged and the role-gated shared inbox won't see them.

### Rotating the brygge SMTP relay password

The `relay@<domain>` principal that brygge authenticates as is provisioned by `stalwart-relay-account.service` from `/etc/stalwart/relay-password`. To rotate:

```bash
NEW=$(openssl rand -base64 24)
ssh root@<server-ip> "install -m 0400 -o root /dev/stdin /etc/stalwart/relay-password" <<< "$NEW"
# Mirror the same value into brygge's env (line: SMTP_PASSWORD=...)
ssh root@<server-ip> 'systemctl restart stalwart-relay-account brygge'
```

The systemd unit re-bcrypts the new plaintext and PATCHes Stalwart's stored secret on every restart, so the principal stays in sync with the file. brygge picks up the new `SMTP_PASSWORD` from `/etc/brygge/env` on its restart.

### Rotating the DKIM keypair

The `mail`-selector keypair lives inside Stalwart's DB; DNS holds the public half. To rotate:

```bash
# 1. Delete the existing signature so the unit re-creates a fresh one.
#    (The 0.15 CLI has no `dkim rotate` shortcut; we do it manually
#    via the admin UI: Configuration → Authentication → DKIM →
#    delete the `mail` signature.)

# 2. Trigger the systemd unit to create a new one.
ssh root@mail.<domain> -- systemctl restart stalwart-dkim-config

# 3. Pull the new public key as the chunked TXT value and inject it
#    into tfvars — same script as § 4 steps 2 and 3 (the CLI needs
#    --url/--credentials, prints the bare base64 to stderr, and the
#    2048-bit value must be split into two TXT strings).

# 4. Publish the new public key.
nix run .#tf-apply
```

There is a brief window between step 2 (Stalwart begins signing with the new key) and step 4 (DNS catches up) where in-flight mail will fail DKIM. For a low-volume club, accept the gap; for higher-volume domains, publish a second selector temporarily and migrate over.

To rotate the **ed25519** key (`mail-ed25519`), stop signing with it first so no message carries a signature DNS can't verify: set `dkim_ed25519_sign = false` and deploy, delete the `mail-ed25519` signature in the admin UI, `systemctl restart stalwart-dkim-config`, then run [Adding the ed25519 signature](#adding-the-ed25519-signature) from step 2. Until step 3 there, the unit logs a `WARN` that Stalwart's key differs from tfvars; that is expected.

### Replacing the bootstrap admin password

Once a real admin is set up via the UI, the file-based fallback in `/etc/stalwart/admin-password` is dormant but still there. Either:

- Leave it (only used if DB admin is deleted)
- Rotate it periodically:

```bash
NEW=$(openssl rand -base64 24)
printf '%s' "$NEW" | ssh root@<server-ip> "install -m 0400 -o root /dev/stdin /etc/stalwart/admin-password"
ssh root@<server-ip> 'systemctl restart stalwart'
```

### Certificate lifecycle

The `mail.<domain>` certificate is issued by `security.acme` (HTTP-01 on the webroot Caddy serves) and renewed by the daily `acme-renew-mail.<domain>.timer`, which runs `acme-order-renew-mail.<domain>.service`; the reloads below are that service's `ExecStartPost`. Two services read it into memory: Caddy through the `tls <cert> <key>` file paths on the `mail.<domain>` vhost, and Stalwart through `%{file:…}%` macros for SMTP/IMAP. Neither watches the files, so the cert's `reloadServices` lists both:

- **Caddy** reloads. While `services.caddy.enableReload` is true (the default), its NixOS `ExecReload` is `caddy reload --force`; a plain reload would skip an unchanged config and keep the old certificate.
- **Stalwart** has no reload, so it restarts: a few seconds of SMTP/IMAP downtime on each renewal, at the timer's fixed random time of day.

They are told only after a renewal actually installed a new cert. To check by hand, compare what each port serves with the file:

```bash
openssl x509 -in /var/lib/acme/mail.<domain>/fullchain.pem -noout -serial -enddate
for p in 443 465 993; do
  echo | openssl s_client -connect mail.<domain>:$p -servername mail.<domain> 2>/dev/null | openssl x509 -noout -serial -enddate
done
```

If a port serves an older serial, run `systemctl reload caddy` (port 443) or `systemctl restart stalwart` (465/993). For Stalwart without a restart, `GET http://127.0.0.1:8088/api/reload/certificate` with admin credentials re-reads the files.

### Backups

Critical data:

- `/var/lib/stalwart/data` — RocksDB with messages, accounts, DKIM keys, config
- `/var/lib/acme/mail.<domain>/` — TLS cert (security.acme regenerates, so this is recoverable)
- `/etc/stalwart/admin-password` — bootstrap credential

Daily snapshot via Hetzner's built-in snapshot feature (20% surcharge on server cost) covers the VM at filesystem level.

For logical backups:

```bash
ssh root@<server-ip> 'systemctl stop stalwart && tar -czf - /var/lib/stalwart/data' | gzip > stalwart-backup-$(date +%F).tar.gz
ssh root@<server-ip> 'systemctl start stalwart'
```

Stop/start is necessary because RocksDB won't produce a consistent snapshot while the server is running.

### Verifying deliverability

After initial deploy and for the first 2 weeks of real use (see [DIL-150](https://linear.app/dillonteknisk/issue/DIL-150)):

```bash
# Full check
open "https://mxtoolbox.com/SuperTool.aspx?action=mx%3a<domain>"

# Individual queries
dig MX <domain> +short
dig TXT <domain> +short    # SPF (plus stripe-verification if set)
dig TXT _dmarc.<domain> +short
dig TXT mail._domainkey.<domain> +short
dig -x <server-ip> +short  # rDNS → mail.<domain>.

# Send test via SMTP submission
# From a third-party, send a mail to yourself, check headers for:
#   dkim=pass header.d=<domain>
#   spf=pass
#   dmarc=pass
```

Use [mail-tester.com](https://mail-tester.com) to get a spam score — aim for 9+/10.

---

### DMARC policy

Every club publishes one `_dmarc` record, built by `terraform/hetzner/dns.nix` from the `dmarc_policy` tfvars value: `v=DMARC1; p=<policy>; rua=mailto:dmarc-reports@<domain>; fo=1`. The default and the recommended value is `quarantine`; the reasoning and the rule for when to tighten to `reject` are in [adr/mail.md](../../adr/mail.md) (MAIL-1).

- **One record only.** A domain can't carry two `_dmarc` records. When a service asks for "your DMARC policy" (Stripe's custom email domain dialog does), the existing record is the answer; don't add one.
- **Changing the policy:** set `dmarc_policy` in `terraform.tfvars.json` to `none`, `quarantine` or `reject`, run `nix run .#tf-apply`, and check `dig TXT _dmarc.<domain> +short`.
- **Aggregate reports** go to `dmarc-reports@<domain>`, an individual mailbox of its own (not an alias of the postmaster list). Stalwart does not parse them and does not forward them while it is on 0.15.5 (GHSA-7hw7-gq2q-796x; [ADR MAIL-6](../../adr/mail.md#mail-6-dmarc-reports-is-its-own-mailbox-and-report-parsing-stays-off-until-the-stalwart-upgrade), which supersedes the parsing part of MAIL-4). Read them in the admin inbox (`/admin/inbox`, users with the `admin` role, read-only; [ADR MAIL-7](../../adr/mail.md#mail-7-admins-read-dmarc-reports-in-the-admin-inbox-read-only), [inbox.md](inbox.md#the-dmarc-reports-entry-bry-713)), or in webmail, logged in as `dmarc-reports` with the password in `/etc/stalwart/dmarc-reports-password` (root only; the unit copies it into `board-mailbox-passwords.json` for the API). The `DmarcDkimFailing` alert cannot fire until the Stalwart upgrade (BRY-695), so check the reports by hand after a DKIM or DNS change. When you set up a new club, deploy the host before `tf-apply`, so the address exists before the record names it. A report covers a past day, so after a fix the alert can stay up until the next clean report: compare the report's date range with the fix. See the [alert runbook](../otel/alerts-runbook.md#dmarcdkimfailing).

### Stripe custom email domain

Stripe can send its payment and refund receipts from the club's domain instead of stripe.com. The records are optional Terraform variables, empty by default:

1. In Stripe: Settings → Custom email domain → **Connect your domain**.
2. Copy into `terraform.tfvars.json`:
   - `stripe_email_verification`: the full `stripe-verification=…` value, without quotes;
   - `stripe_email_dkim_tokens`: the six DKIM tokens, the part of each name before `._domainkey`. Check one row's value: it should be `<token>.dkim.custom-email-domain.stripe.com`, which is what `terraform/hetzner/dns.nix` publishes. Exactly what to copy, with an example: [payments.md](../payments.md#receipts-from-the-clubs-domain-stripe-custom-email-domain).
3. `nix run .#tf-apply`, then **Try verifying now** in Stripe. Verification can take up to 72 hours.

Skip the dialog's `_dmarc` row: Stripe's DKIM (`d=<domain>`) and SPF (`MAIL FROM bounce.<domain>`) both align under the existing relaxed DMARC policy. The Stripe selectors don't touch the mail server's `mail._domainkey`.

## Hetzner-specific gotchas

### Port 25

Hetzner blocks outbound TCP/25 by default. Open a support ticket after your first paid invoice — their system auto-approves for legitimate mail servers. Until then, outbound mail to external MX servers fails silently; SMTPS/Submission still works inbound.

### DKIM 255-byte limit

Hetzner Cloud DNS rejects TXT strings over 255 bytes (RFC 1035's per-string limit). Stalwart 0.15 always generates a 2048-bit RSA key, whose `v=DKIM1; k=rsa; p=...` value is ~410 bytes, so it is published as one TXT record made of two quoted strings. Receivers concatenate the strings before parsing. The § 4 script does the split. The ed25519 value (`v=DKIM1; k=ed25519; p=` plus a 44-character key, 66 bytes) fits one string, so `dkim_ed25519_public_key` holds just the key and `dns.nix` adds the rest.

### IPv6 not auto-configured

Hetzner allocates a /64 IPv6 prefix per server, but NixOS's default DHCP doesn't assign a global IPv6 to the interface. We publish only IPv4 A records for `mail.<domain>` to avoid Let's Encrypt falling back to IPv6 and timing out. DIL-173 tracks wiring up IPv6 properly.

### rDNS

`46.225.99.41 → mail.<domain>` PTR is set via `hcloud_rdns` in `terraform/hetzner/server.nix`. If you change server IP or domain, terraform will update the PTR on next `tf-apply`. Gmail/Outlook heavily penalize unmatched rDNS.

---

## Troubleshooting

### "Incorrect password" when logging into Stalwart admin

Most common cause: the password file has a trailing newline. Recreate it with `printf '%s'` (not `<<<` or `echo`):

```bash
printf '%s' "$PASS" | ssh root@<server-ip> "install -m 0400 -o root /dev/stdin /etc/stalwart/admin-password"
ssh root@<server-ip> 'wc -c /etc/stalwart/admin-password'  # byte count == password length
ssh root@<server-ip> 'systemctl restart stalwart'
```

Second most common: the Nix change wasn't deployed yet. Verify systemd has the credential mapping:

```bash
ssh root@<server-ip> 'systemctl cat stalwart | grep LoadCredential'
# expect: LoadCredential=admin_password:/etc/stalwart/admin-password
```

If missing, `nix run .#deploy -- <server-ip>` again.

### `mail.<domain>` returns brygge's home page

Port collision — Stalwart and brygge both wanted `127.0.0.1:8080`. Stalwart's HTTP listener is now on `127.0.0.1:8088` (see `nix/host.nix`). If you see brygge's CSP headers on `curl -sI https://mail.<domain>/`, double-check the Stalwart `server.listener.http.bind` setting and the Caddy vhost's `reverse_proxy` port match.

### DKIM TXT record rejected by Hetzner API

Hetzner Cloud DNS requires each double-quoted string in a TXT record to be ≤255 bytes. Common errors:

- `a TXT string exceeds 255 characters` → the 2048-bit value wasn't split. Re-run the § 4 step 2 script; the value must be `"chunk1" "chunk2"`.
- `TXT records must be fully escaped with double quotes` → each string must be wrapped in double quotes, separated by a single space.
- Record exists but `dig` returns garbled content with `\010` or `\n` — JSON string has a literal newline. Use `printf` instead of pasting; see step 4.

Build the tfvars value with jq's `--arg` to get proper escaping:

```bash
jq --arg v "$VALUE" '.dkim_public_value = $v' tfvars.json
```

### Can't log in to Bulwark

Bulwark authenticates via JMAP against `https://mail.<domain>`. Failure modes:

- Wrong credentials → you're using the **Stalwart admin** password, not the mailbox password. These are separate. Use the password you set in the "New Account" screen in Stalwart admin.
- "JMAP_SERVER_URL not configured" / infinite spinner → the Bulwark container isn't reaching Stalwart. `ssh root@<server-ip> 'podman logs bulwark | tail -30'`.
- CSP/CORS errors in browser devtools → Stalwart's JMAP needs `connect-src 'self'` allowance from Bulwark's domain. Default config should handle this.

### Stalwart logs full of "Database key defined in local configuration"

Informational — Stalwart prefers most runtime config to live in its own DB (editable via admin UI) rather than in the TOML. Doesn't affect behavior: the TOML value shadows the DB value for the same key, which is what keeps settings like the DKIM signing rule (`auth.dkim.sign`) pinned. Don't silence it with `config.local-keys` — that replaces the whole default list.

Long-term fix is to move those settings to the DB via the admin UI and remove them from `nix/host.nix`. Tracked as future work; for now they're cosmetic warnings. The exception is the signing rule (`auth.dkim.sign`, `auth.arc.seal`, `report.*.sign`, `sieve.trusted.sign`): it is pinned in `host.nix` on purpose and must stay there — see [How signing is selected](#how-signing-is-selected).

### "Temporary failure in name resolution" during activation

Don't enable `mailserver.localDnsResolver` (knot-resolver). It breaks upstream DNS resolution during boot. Not relevant to Stalwart directly but noted here because it bit us during the simple-nixos-mailserver phase.

---

## What's managed where

| Thing | Managed by | Touch via |
|---|---|---|
| Server, firewall, DNS records | Terranix | `nix run .#tf-apply` |
| NixOS config (Stalwart, Caddy, Bulwark) | Nix flake | `nix run .#deploy -- <host>` |
| Stalwart admin settings (spam, TLS) | Stalwart RocksDB | Admin UI at `https://mail.<domain>/` |
| DKIM signature (`mail` selector) | Stalwart RocksDB (Stalwart owns the keypair) + `tfvars.dkim_public_value` mirrored to DNS | `deploy` creates the signature, then `stalwart-cli ... dkim get-public-key mail` → paste to tfvars → `tf-apply` (see § 4) |
| DKIM signature (`mail-ed25519` selector) | Stalwart RocksDB + `tfvars.dkim_ed25519_public_key` mirrored to DNS; signing switched by `tfvars.dkim_ed25519_sign` | `deploy` creates it; `get-public-key mail-ed25519` → tfvars → `tf-apply` → `dkim_ed25519_sign = true` → `deploy` (see [Adding the ed25519 signature](#adding-the-ed25519-signature)) |
| DKIM / ARC / report signing rule | `auth.dkim.sign`, `auth.arc.seal`, `report.*.sign`, `sieve.trusted.sign` in `nix/host.nix` (TOML shadows the DB) | Edit `host.nix` + deploy. **Not** the admin UI. |
| Managed board/role mailboxes + their passwords | `stalwart-mailbox-config.service` from `tfvars.board_mailboxes`; service password generated into `/etc/stalwart/board-mailbox-passwords.json` (root:brygge 0640) | Edit `board_mailboxes` + `nix run .#deploy`; read/rotate the password via the JSON file (see § Day 2 → Role mailbox passwords). **Not** the admin UI. |
| Unmanaged personal accounts + passwords | Stalwart RocksDB | Admin UI (Management → Accounts) |
| Mail contents | Stalwart RocksDB | IMAP / JMAP clients |
| Bootstrap admin password | `/etc/stalwart/admin-password` on the server | `install` + `systemctl restart stalwart` |
| brygge's SMTP credentials | `/etc/brygge/env` on the server | Edit + `systemctl restart brygge` |

---

## Related

- [../deploy.md](../deploy.md) — overall deploy guide
- [inbox.md](inbox.md) — role-gated shared inbox in the admin portal (`/admin/inbox`): how it works, spec format, verification recipes
- [stalwart-internals.md](stalwart-internals.md) — Stalwart 0.15-specific protocol quirks (admin REST, JMAP, password hashing). Reference for when something at the protocol layer fails.
- [bimi.md](bimi.md) — publishing the club logo for inbox rendering (DMARC + DKIM prerequisites covered there in detail)
- [DIL-141](https://linear.app/dillonteknisk/issue/DIL-141) — parent feature (self-host mail)
- [DIL-166](https://linear.app/dillonteknisk/issue/DIL-166) — first-deploy workflow simplification
- [DIL-275](https://linear.app/dillonteknisk/issue/DIL-275) — shared-inbox saga (DIL-276/277/278/321 sub-issues)
