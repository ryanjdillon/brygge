## Deployment Guide

Brygge is deployed to a single Hetzner Cloud VM running **NixOS**, provisioned declaratively with **Terranix** (infrastructure) and **nixos-anywhere** + **deploy-rs** (operating system). There are no container images or long-running shell sessions — every change to the server goes through the flake. This is the only supported production install path. The docker-compose file in `deploy/` is for local development only.

---

## How it fits together

```
  ┌────────────────────────┐   tf-apply    ┌──────────────────────┐
  │ terraform/ (Terranix)  │ ────────────▶ │  Hetzner Cloud VM    │
  │  server, firewall, DNS │               │  (CX23, Debian boot) │
  └────────────────────────┘               └───────────┬──────────┘
                                                       │ rescue mode
                                              nix run .#install
                                                       │
                                                       ▼
                                           ┌─────────────────────┐
                                           │  NixOS (disko, GPT) │
                                           └───────────┬─────────┘
                                                       │ subsequent deploys
                                              nix run .#deploy
                                                       │
                                                       ▼
                                           ┌─────────────────────────────┐
                                           │ services.brygge (systemd)   │
                                           │ postgres • redis • caddy    │
                                           │ stalwart • kuma             │
                                           └─────────────────────────────┘
```

---

## Prerequisites

- A workstation with **Nix** (flakes + `nix-command` enabled)
- A **Hetzner Cloud** account with a project and the `hcloud` CLI authenticated (`hcloud context create ...`)
- A **domain name** you control the nameservers for
- At least one SSH keypair for admin access (e.g. `ssh-keygen -t ed25519 -f ~/.ssh/brygge_id_ed25519`)

---

## Initial deployment

### 1. Configure the club

All per-club config lives in **one file**: `terraform/terraform.tfvars.json`. Both terraform and the NixOS flake read it — no values are hardcoded in `nix/` or duplicated anywhere.

The file is tracked in git with placeholder values so the flake always evaluates (pure eval, no `--impure` needed). Edit it with your real values:

```bash
$EDITOR terraform/terraform.tfvars.json
```

Required values:

| Key | Used by | Purpose |
|-----|---------|---------|
| `hcloud_token` | terraform | Hetzner Cloud + DNS API token (create at console.hetzner.cloud → Security → API Tokens, **Read & Write**) |
| `admin_email` | NixOS (Caddy ACME) | **Must be a real, deliverable address.** Let's Encrypt rejects `.example` / `.invalid` TLDs. |
| `admin_ssh_keys` | terraform, NixOS | JSON array of public keys. Mirrored to the Hetzner project for rescue-mode boot and to `root`'s `authorized_keys` on the installed system. |
| `hetzner_s3_*`, `s3_bucket`, `s3_endpoint` | terraform | Object Storage for Terraform state. Create a bucket + S3 credentials under console.hetzner.cloud → Security → Object Storage. |
| `domain` | terraform, NixOS | Primary domain for the club (e.g. `klubb.no`) |
| `server_name` | terraform, NixOS | Hetzner server name + NixOS hostname |
| `server_type`, `location`, `timezone` | terraform, NixOS | Defaults: `cx23`, `nbg1`, `Europe/Oslo` |
| `dkim_public_value`, `dmarc_policy` | terraform | Mail DNS records (see [mail/setup.md](mail/setup.md)) |
| `dkim_ed25519_public_key`, `dkim_ed25519_sign` *(optional)* | terraform, NixOS | The ed25519 DKIM key next to RSA: the key publishes `mail-ed25519._domainkey` (empty publishes nothing); `dkim_ed25519_sign` (default `false`) makes Stalwart sign with it. Turn the switch on only after `tf-apply` has published the key: [mail/setup.md § 4](mail/setup.md#4-provision-dkim) |
| `stripe_email_verification`, `stripe_email_dkim_tokens` *(optional)* | terraform | Stripe custom email domain DNS records (see [mail/setup.md](mail/setup.md#stripe-custom-email-domain)). Empty publishes nothing |
| `google_site_verification` *(optional)* | terraform | The `google-site-verification=…` value from Google Postmaster Tools, published as an apex TXT record next to SPF. Empty publishes nothing |
| `club_slug` | terraform, NixOS | Short club identifier (`CLUB_SLUG`); also names the SES/SQS/IAM resources. Lowercase letters, digits, hyphens |
| `ses_enabled`, `aws_region`, `aws_access_key`, `aws_secret_key` *(optional)* | terraform, NixOS | Amazon SES app mail and its delivery-event queue. `ses_enabled` defaults to `false` (nothing created on AWS); the keys are a Terraform admin principal, never Brygge's runtime key. Keep it `true` once applied: the deploy reads it too (event worker), and switching it off fails the plan rather than tearing SES down. Account, IAM policy and keys: [aws-setup.md](aws-setup.md) |
| `ses_sending` *(optional)* | NixOS | Sends app mail through SES (`EMAIL_PROVIDER=ses`) when `ses_enabled` is also true. Defaults to `false`, so infrastructure and DNS can land and verify before the cutover. Declared in Terraform only to document it; Terraform does not use it. See [mail/ses.md § Cutover](mail/ses.md#cutover-and-rollback) |
| `ssh_user` *(optional)* | NixOS flake, `justfile` | Account that `just deploy`, `just prod-query` and the other deploy tooling SSH in as. Defaults to `root`. Overridable per run with `BRYGGE_SSH_USER`. See [SSH login account](#ssh-login-account) |
| `tailnet_domain` *(optional)* | NixOS (unbound) | Tailnet MagicDNS suffix (e.g. `tail.example.net`). The host resolver forwards only this zone to `100.100.100.100` so the OTel collector's upstream endpoint resolves. Unset or empty → telemetry export can't resolve its endpoint. See [otel/local-collector.md](otel/local-collector.md#name-resolution) |

### SSH login account

The account that deploy tooling logs into is a setting, not hardcoded `root`. It is resolved in this order:

1. `BRYGGE_SSH_USER` in the environment (one run);
2. `ssh_user` in `terraform/terraform.tfvars.json` (read by `flake.nix` as `clubConfig.sshUser`, and by the `justfile`);
3. `root`.

`just prod-query` and `just rotate-name-token-key` take the host from the positional `host` argument, else `BRYGGE_PROD_HOST`, else tfvars `domain` (`user@host` is used as is). With no host they refuse to run. `just prod-query-http` builds its `origin` (`https://<host>`) from the same `BRYGGE_PROD_HOST` / `domain`, or takes `origin=`. `just deploy <host>` still takes the host as its argument.

The resolved account always replaces a `User` set in `~/.ssh/config` for the host (default `root`, so a `User` there is ignored unless `ssh_user` matches it). `BRYGGE_SSH_USER` is the way to override the account for a deploy; don't pass `--ssh-user` through `just deploy`, because the app already adds it.

`nix run .#deploy` and `deploy-rs` both use the resolved account. `nix run .#install` always uses `root`: Hetzner rescue mode offers nothing else and the installed system does not exist yet.

A non-root account needs, on the host:

- its public key in the account's own `authorized_keys` (the NixOS config only writes `admin_ssh_keys` to `root`);
- membership in `wheel`, which gives passwordless sudo (`security.sudo.wheelNeedsPassword = false`, already set in `nix/host.nix`) and nix `trusted-users` (`@wheel`). Without `trusted-users`, deploy-rs's `nix copy` of unsigned store paths is rejected. The deploy script runs its snapshot, `systemctl`, `journalctl` and `sudo -u brygge psql` steps through `sudo`, and reads the dump (owned by `brygge`, in a 0750 directory) with `sudo cat` instead of `scp`. deploy-rs activates the system as `root` (`profiles.system.user`) through `sudo -u root`; an account whose sudo asks for a password would need deploy-rs's `interactiveSudo`, which is not enabled here;
- `just prod-query` needs `sudo -u brygge psql`, so the same sudo rights.

`nix/host.nix` does not create such an account today: only `root` has `admin_ssh_keys`. Provision the user and its key on the host before setting `ssh_user`, or the next deploy cannot log in.

**Protection against committing secrets**: a pre-commit hook at `.githooks/pre-commit` rejects any attempt to stage `terraform/terraform.tfvars.json`. The dev shell's `shellHook` auto-installs it by setting `core.hooksPath` the first time you `nix develop`. If you accept the hook, `git status` will still show the file as modified, but `git commit` (with or without `-a`) will fail:

```
ERROR: refusing to commit terraform/terraform.tfvars.json
```

Do not use `git update-index --skip-worktree` on this file — it's incompatible with Nix flakes (Nix reads the git HEAD version when skip-worktree is set, so your local edits disappear).

### 2. Provision infrastructure

```bash
nix develop             # enter dev shell (installs the pre-commit hook)
nix run .#tf-plan       # preview
nix run .#tf-apply      # creates server, firewall, DNS zone + records
```

After the first apply, switch your registrar's nameservers to Hetzner's:

- `hydrogen.ns.hetzner.com`
- `oxygen.ns.hetzner.com`
- `helium.ns.hetzner.de`

DNS propagation typically takes a few minutes. Verify:

```bash
dig +short A klubb.no                 # should return the Hetzner IP
hcloud server list                    # confirm "brygge" is running
tofu -chdir=terraform output server_ipv4
```

### 3. Boot the server into rescue mode

nixos-anywhere kexecs into the NixOS installer from Hetzner's Debian-based rescue system. First find the SSH key id that terraform uploaded:

```bash
hcloud ssh-key list
```

Then enable rescue with that key attached, and reboot:

```bash
hcloud server enable-rescue brygge --type linux64 --ssh-key <id-or-name>
hcloud server reset brygge
```

Wait ~30 seconds for rescue to come up. Clear any stale host key and connect once to accept the rescue fingerprint:

```bash
ssh-keygen -R <server-ip>
ssh -o StrictHostKeyChecking=accept-new root@<server-ip> uname -a
```

### 4. Install NixOS

```bash
nix run .#install -- <server-ip>
```

This:
1. Builds `nixosConfigurations.brygge.config.system.build.toplevel` + `diskoScript` locally
2. Passes both store paths to nixos-anywhere (`--store-paths`)
3. nixos-anywhere kexecs into the installer, runs disko to partition `/dev/sda` (GPT + EF02 BIOS-boot + ext4 root), copies the closure, installs GRUB (BIOS, not EFI — Hetzner x86 VMs boot legacy), activates, reboots

First install takes 5–10 minutes. Watch serial console via `hcloud server request-console brygge` if it stalls.

### 5. Configure SSH for the installed server

After reboot, the server has fresh host keys. Clear the rescue-mode key and set up a persistent entry:

```bash
ssh-keygen -R <server-ip>
```

Add to `~/.ssh/config`:

```
Host <server-ip> <domain> brygge
    User root
    IdentityFile ~/.ssh/brygge_id_ed25519
    IdentitiesOnly yes
```

`IdentitiesOnly yes` is critical — it prevents your SSH agent from blasting every loaded key at the server, which can trip `fail2ban` (5 failed keys = 10-minute ban).

### 6. Install secrets

The `brygge`, `brygge-migrate`, `brygge-backup` and `brygge-pre-deploy-backup` systemd units read a root-owned EnvironmentFile at `/etc/brygge/env`. The file holds the secrets and the mail settings. Do not put a value there that the NixOS unit already sets (`services.brygge.environment` and `extraEnvironment` in `nix/module.nix` and `nix/host.nix`): for example `HOST`, `PORT`, `DOMAIN`, `FRONTEND_URL`, `DATABASE_URL`, `REDIS_URL`, `CLUB_*`, `S3_ENDPOINT`, `S3_BUCKET_*`, `FEATURE_*`, `OTEL_*` and the Stalwart paths. A value in both places is the drift that AGENTS.md "Env var layering" forbids. The object storage keys are secrets and go in this file: the Nix config does not carry them, because a value there lands in the world-readable `/nix/store` (BRY-699). `just deploy` refuses to run while they are missing. [`deploy/.env.example`](../../deploy/.env.example) tags the injected lines `[nix-injected]`, and [configuration.md](configuration.md) lists the optional settings (SES, Stripe, Anthropic and others). Create the file on the server:

```bash
ssh root@<server-ip> 'install -m 0400 -o root -g root /dev/stdin /etc/brygge/env' <<EOF
# Master key for the TOTP secrets, mail credentials and unsubscribe links
# (openssl rand -hex 32). To rotate it, follow the runbook in
# docs/developer/security/crypto-inventory.md; set the old value here only
# during a rotation.
TOTP_ENCRYPTION_KEY=
# TOTP_ENCRYPTION_KEY_PREVIOUS=

# Hetzner Object Storage keys: documents (S3_*) and the nightly backup
# (BACKUP_S3_*). One key pair can serve both.
S3_ACCESS_KEY=
S3_SECRET_KEY=
BACKUP_S3_ACCESS_KEY=
BACKUP_S3_SECRET_KEY=

# Vipps ePayment (portal.vipps.no). VIPPS_WEBHOOK_SECRET comes from
# just vipps-webhook-register, after the credentials verify.
VIPPS_CLIENT_ID=
VIPPS_CLIENT_SECRET=
VIPPS_SUBSCRIPTION_KEY=
VIPPS_MSN=
VIPPS_WEBHOOK_SECRET=
# The default is true (the Vipps test environment). Production credentials need false.
VIPPS_TEST_MODE=false

# Mail (self-hosted Stalwart; see docs/developer/mail/setup.md).
# The relay@ principal is provisioned declaratively from
# /etc/stalwart/relay-password by the stalwart-relay-account
# systemd unit; SMTP_PASSWORD here must match that file.
SMTP_HOST=mail.<domain>
SMTP_PORT=465
SMTP_USERNAME=relay
SMTP_PASSWORD=
EMAIL_FROM=<Club Name> <relay@<domain>>
EMAIL_REPLY_TO=post@<domain>
# The Stalwart admin password (the same as /etc/stalwart/admin-password).
# The shared inbox and the mail queue metrics need it.
STALWART_ADMIN_PASSWORD=

# Web push
VAPID_PUBLIC_KEY=
VAPID_PRIVATE_KEY=
EOF
```

Critical notes on the env file format:

- **systemd's parser is stricter than a docker `.env` parser.** No `export` prefix, no inline `#` comments on value lines, quoted values only with `"..."` (not `'...'`).
- **Do not set the `[nix-injected]` variables** in this file, for example `DOMAIN`, `DATABASE_URL` or `REDIS_URL`. The EnvironmentFile overrides the values that the Nix module sets. A local dev `deploy/.env` names the docker hostnames `db` and `redis`, so do not copy it to the server.
- **The legal bucket's retention is yours to set.** `S3_BUCKET_LEGAL` holds faktura PDFs and bilag vouchers, which bokføringsloven requires kept for the retention period. Neither terraform nor the nix module sets a lifecycle or retention policy on it: set one on the bucket by hand (no expiry rule shorter than the legal period; object lock if you want deletes refused) and check it after any bucket change. See [configuration.md](configuration.md).

Kick off the services:

```bash
ssh root@<server-ip> 'systemctl restart brygge-migrate brygge'
ssh root@<server-ip> 'systemctl --failed'    # should be empty
```

### 7. Verify

```bash
# Watch Caddy obtain Let's Encrypt certs (first HTTPS hit triggers it)
curl -sI https://klubb.no/api/health
ssh root@<server-ip> 'journalctl -u caddy -f'
# look for "certificate obtained successfully" for each vhost
```

If Vipps credentials were filled in `/etc/brygge/env`, confirm the merchant
authenticates against the Vipps Access Token API before relying on any
payment flow. Run from a dev checkout (the NixOS VM ships only the built
binary, no Go toolchain) with the same credentials exported — for the test
merchant set `VIPPS_TEST_MODE=true`, for prod `VIPPS_TEST_MODE=false`:

```bash
VIPPS_TEST_MODE=true \
VIPPS_CLIENT_ID=... VIPPS_CLIENT_SECRET=... \
VIPPS_SUBSCRIPTION_KEY=... VIPPS_MSN=... \
just vipps-verify
# prints "OK — Vipps Access Token API handshake succeeded" on success,
# exits non-zero if Vipps rejects the credentials
```

### 8. Set up the mail server

Follow [mail/setup.md](mail/setup.md) for:

- Stalwart admin bootstrap (first password, DKIM generation)
- DNS DKIM record publishing
- Setting the `relay@<domain>` password (auto-provisioned via `stalwart-relay-account` systemd unit) + creating role mailboxes for board members
- Bulwark webmail first login

Once `SMTP_HOST`/`SMTP_PASSWORD` are filled in `/etc/brygge/env` and `brygge.service` is restarted, magic-link login via self-hosted mail works end-to-end.

Both should respond within ~60 seconds: 200 for the API, a redirect for the status page.

```bash
curl -sI https://klubb.no/api/health
curl -sI https://status.klubb.no
```

### 9. Seed demo data (optional)

```bash
ssh root@<server-ip> 'sudo -u brygge brygge-seed'
```

---

## Updating the server

Every change — app code, service config, kernel upgrade — goes through one command:

```bash
just deploy <host>    # just migrate-check, then nix run .#deploy
```

`nix run .#deploy -- <server-ip-or-hostname>` runs the deploy without the `migrate-check` gate. Under the hood, deploy-rs:
- builds the new system closure on your workstation
- copies the closure to the server
- activates it with a health check and an automatic rollback window

If activation fails the server rolls back on its own. To manually undo:

```bash
nix run .#deploy -- <host> --rollback
```

Or directly on the server: `nixos-rebuild switch --rollback`.

A rollback does not undo migrations. If the deploy applied a migration, the old build has no file for the new version, its `brygge-migrate` fails with "no migration found for version N", and `brygge` (which requires it) does not start. Set the version back to the old build's last migration as in [troubleshooting.md § Dirty migration state](troubleshooting.md#dirty-migration-state), but only when that migration's changes are safe for the old code.

### Automated flake.lock updates

`.github/workflows/update-flake-lock.yml` opens a PR every Monday that bumps the flake inputs. It opens the PR with a GitHub App token, because a PR opened with the workflow's own `GITHUB_TOKEN` doesn't trigger `ci.yml`, so the nix-check job would never check the bump. One-time setup, per fork or repo:

1. Create a GitHub App (Settings → Developer settings → GitHub Apps → New). No webhook. Repository permissions: **Contents: Read and write**, **Pull requests: Read and write**. Nothing else.
2. Install the App on this repository only.
3. Generate a private key for the App.
4. In the repo, add two Actions secrets:
   * `CI_BOT_APP_ID`: the App ID;
   * `CI_BOT_PRIVATE_KEY`: the whole `.pem` contents.
5. Run the workflow once with `gh workflow run update-flake-lock`. It should open a PR labelled `dependencies` and `automated`, and CI should start on it.

Review a bump before merging: check the closure diff for major version changes in Postgres, Stalwart and Caddy. Deploy it like any other change.

**If the bump changes glibc**, Postgres warns afterwards that each database "has a collation version mismatch". Text indexes were built in the old sort order and may misbehave until they're rebuilt. Plan a quiet moment after the deploy, take a snapshot (`systemctl start brygge-pre-deploy-backup`), then on the host:

```bash
for db in brygge postgres template1; do
  sudo -u postgres psql -d "$db" -v ON_ERROR_STOP=1 \
    -c "REINDEX DATABASE \"$db\";" \
    -c "ALTER DATABASE \"$db\" REFRESH COLLATION VERSION;"
done
sudo -u postgres psql -Atc "select datname, datcollversion from pg_database order by 1"
```

The reindex locks each table briefly. The last query should show the new glibc version for every database except `template0`.

### Pre-deploy snapshot and restoring from it

Rolling the system back does **not** roll back the database, because migrations are applied on activation. Before deploy-rs runs, the deploy script therefore:

1. starts `brygge-pre-deploy-backup.service` on the host, which writes a `pg_dump -Fc` to `/var/lib/brygge/backups/pre-deploy/brygge-predeploy-<UTC timestamp>.dump` and keeps the last 10;
2. checks that a dump newer than this deploy exists;
3. pulls a copy to `~/brygge-backups/` on your machine, also keeping the last 10.

If any of steps 1–2 fails, the deploy **aborts** and prints the real error plus the unit's recent journal. To deploy without a snapshot anyway, re-run with `SKIP_BACKUP=1`, which is loudly reported. Don't use that to paper over a broken backup.

### Pending migrations checked against prod data

`just migrate-check` only proves the migrations apply to an empty DB. After the snapshot, the deploy script runs [`scripts/deploy-migration-dryrun.sh`](../../scripts/deploy-migration-dryrun.sh), which checks the *pending* migrations against prod's real rows:

1. Reads `schema_migrations` (folded into the snapshot step's first ssh). It refuses to continue if prod is `dirty`, or if prod's version has no file in this checkout (prod is ahead). A host with no `schema_migrations` yet has nothing to check.
2. Scans the pending `*.up.sql` files and `repeatable/dev_masked.sql` **locally**, statement by statement. It skips comments, string literals and `$tag$` bodies, and it fails closed. It flags:
   - any statement that could end the transaction or touch savepoints: `BEGIN`, `START`, `COMMIT`, `END`, `ROLLBACK` (including `ROLLBACK TO`), `ABORT`, `SAVEPOINT`, `RELEASE`, `PREPARE TRANSACTION`;
   - any `SET`/`RESET` of the dry-run's timeouts, quoted or not, and any string or `$$` body that names one, such as `set_config('lock_timeout', …)`;
   - `COPY … FROM STDIN`;
   - a psql meta-command (a `\` outside a string);
   - a comment, string or `$tag$` body still open at the end of a file;
   - a statement that doesn't start with a keyword, such as `*/ COMMIT;`.

   A flagged file is never sent; the check falls back to the snapshot (below). `scripts/deploy-migration-dryrun.sh --scan <files>` runs the scan on its own.
3. Streams `BEGIN; SET LOCAL lock_timeout = '2s'; SET LOCAL statement_timeout = '15s'; SET LOCAL idle_in_transaction_session_timeout = '30s'; SAVEPOINT dryrun; CREATE TABLE public._deploy_dryrun_canary ();`. Each pending file and `dev_masked.sql` follows, between `SAVEPOINT dryrun_file;` and `RELEASE SAVEPOINT dryrun_file;` and with a `\echo '>>> <file>'` marker. The stream ends with `ROLLBACK TO SAVEPOINT dryrun; ROLLBACK;`. It goes to `psql -v ON_ERROR_STOP=1` as the `brygge` role over ssh, under a 90s local `timeout` and an 85s `timeout` on the host. On an error psql exits and the dropped connection rolls back. With nothing pending, only `dev_masked.sql` is dry-run (milliseconds).
4. Re-reads `schema_migrations` and the **canary**, whatever psql's exit code was. The canary table is created inside the dry-run's transaction. It can only exist afterwards if something committed that transaction, so finding it is exact proof that prod was modified: **exit 2, "PROD WAS MODIFIED"**. The script drops the canary; restore the pre-deploy snapshot (below) before anything else. A canary already present when a run starts is treated the same way. A `RELEASE` guard that fails (`25P01`/`3B001`) also hard-aborts with exit 2, because a file that runs `ROLLBACK` and then more statements leaves no canary but has autocommitted those statements. The run aborts if `schema_migrations` changed, which would mean another deploy or a manual migration ran at the same time. "Nothing was committed" is printed only after this read succeeded and found no canary.
5. Classifies a failure:

   | SQLSTATE / symptom | Meaning | Outcome |
   |--------------------|---------|---------|
   | canary table present | the dry-run's transaction was committed | **hard abort, exit 2. Prod was modified**: restore the pre-deploy snapshot before anything else |
   | `25P01`, `3B001` | a file ended the dry-run's transaction | **hard abort, exit 2. Prod may have been modified**: restore the pre-deploy snapshot before anything else |
   | ssh exit 255, `psql: error:` | prod or psql on the host unreachable | abort, exit 1. Says "nothing was committed" only if the canary read afterwards succeeded |
   | `55P04` | new enum value used in the same transaction | snapshot fallback |
   | `25001` | statement can't run in a transaction block (`CREATE INDEX CONCURRENTLY`, `VACUUM`) | snapshot fallback |
   | `55P03` | lock timeout: live traffic holds a conflicting lock | **"prod busy", exit 75**: retry in a minute |
   | anything else | the migration fails on prod data | abort, naming the file, line and statement |
   Printed errors never show row values. `DETAIL`, `HINT`, `CONTEXT` and `QUERY` fields are dropped together with their continuation lines, because a value can span lines. On `ERROR` lines, quoted values are redacted: `value "…" is out of range`, and a trailing `: "…"` as in `invalid input syntax for type uuid: "…"`, `date/time field value out of range: "…"` or `malformed array literal: "…"`. `Key (…)=(…)` and `Failing row contains …` are redacted wherever they appear.

The dry-run takes the same locks the real migration would. Live requests that touch a locked table wait behind it, for at most 15s per statement and 90s in all, and an `ALTER TABLE` waits at most 2s for live traffic before giving up.

The snapshot fallback is `scripts/migrate-check-prod.sh <dump>`, run with the dump the deploy just pulled to `~/brygge-backups/`, so it needs no S3 credentials. It does need the local compose DB (`just up`), and says so when that isn't running. Without a local dump (`SKIP_BACKUP=1`, or the `scp` failed) it fetches the newest S3 snapshot instead. That needs `BACKUP_S3_*` in the environment. `just deploy` loads them from the repo-root `.env`; with `nix run .#deploy` directly, export them yourself.

The dry-run runs all pending files in one transaction, while golang-migrate gives each file its own. The fallback SQLSTATEs above cover the cases where that difference matters.

| Env | Effect |
|-----|--------|
| `SKIP_PROD_CHECK=1` | skip the check, with a loud warning. For when prod's DB or the bucket is unreachable |
| `PROD_CHECK=snapshot` | skip the dry-run and run the snapshot check |

Tests run against a scratch DB in the local compose db: `just test-deploy-dryrun`.

To restore after a bad migration, roll the system back first so the old binary isn't fighting the restored schema, then restore the dump taken just before that deploy:

```bash
nix run .#deploy -- <host> --rollback
ssh root@<host>
systemctl stop brygge
ls -t /var/lib/brygge/backups/pre-deploy/        # newest first; pick the one from the bad deploy
sudo -u brygge pg_restore --clean --if-exists --no-owner --no-privileges \
  -d "postgres:///brygge?host=/run/postgresql" \
  /var/lib/brygge/backups/pre-deploy/brygge-predeploy-<timestamp>.dump
systemctl start brygge
```

`--clean --if-exists` drops and recreates the objects in the dump, which brings `schema_migrations` back to the pre-deploy version. Then fix the migration, check it with `just migrate-check-prod`, and deploy again.

### When only the env file changed

Editing `/etc/brygge/env` doesn't trigger a rebuild; restart affected units:

```bash
ssh root@<host> 'systemctl restart brygge-migrate brygge'
```

### When the ACME email changed

Caddy caches the ACME account registration on disk; changing `admin_email` in tfvars + redeploying leaves the old failed account in place. Wipe it:

```bash
ssh root@<host> 'systemctl stop caddy && rm -rf /var/lib/caddy/.local/share/caddy && systemctl start caddy'
```

---

## DNS records managed by terraform

All point to the brygge server's IPv4:

| Type  | Name                 | Purpose                                |
|-------|----------------------|----------------------------------------|
| A     | `@`                  | Main site, API                         |
| A     | `status`             | Uptime Kuma                            |
| A     | `mail`               | Stalwart (SMTP/IMAP/JMAP)              |
| A     | `webmail`            | Bulwark webmail                        |
| MX    | `@` → mail           | Inbound mail to the server             |
| TXT   | `@`                  | SPF                                    |
| TXT   | `_dmarc`             | DMARC policy                           |
| TXT   | `mail._domainkey`    | DKIM public key (RSA-2048)             |
| TXT   | `mail-ed25519._domainkey` | DKIM public key (ed25519; only with `dkim_ed25519_public_key`) |
| CNAME | `autoconfig`         | Thunderbird autoconfig                 |
| SRV   | `_imaps._tcp`        | IMAPS service record                   |
| SRV   | `_submission._tcp`   | SMTP submission service record         |
| CNAME ×3 | `<token>._domainkey` | Amazon SES Easy DKIM (only with `ses_enabled`) |
| MX, TXT | `send`             | Amazon SES custom MAIL FROM (only with `ses_enabled`); see [mail/ses.md](mail/ses.md#dns-records) |

The server also has a PTR (rDNS) record pointing at `mail.<domain>`, managed via `hcloud_rdns` in `terraform/hetzner/server.nix`.

Mail-specific DNS setup is covered in [mail/setup.md](mail/setup.md).

---

## Services on the VM

| Systemd unit          | Port             | Purpose                     |
|-----------------------|------------------|-----------------------------|
| `caddy.service`       | 80, 443          | Reverse proxy + Let's Encrypt ACME |
| `brygge.service`      | 8080 (loopback)  | Go API + embedded Vue SPA   |
| `brygge-migrate.service` | —             | Oneshot, runs before brygge |
| `postgresql.service`  | unix socket      | brygge database (peer auth) |
| `redis-brygge.service`| unix socket      | Cache, sessions, rate limit |
| `uptime-kuma.service` | 3001 (loopback)  | Status page                 |
| `stalwart.service`    | 25, 465, 587, 993 public; 8088 loopback | Stalwart mail server (SMTP/IMAP/JMAP) |
| `podman-bulwark.service` | 3000 (loopback) | Bulwark webmail (JMAP client) |
| `acme-mail.<domain>.service` | — (systemd timer) | Renews mail cert via Let's Encrypt HTTP-01 |
| `fail2ban.service`    | —                | SSH brute-force protection  |

Caddy is the sole internet-facing HTTP service and terminates TLS for each HTTPS virtualhost using the ACME email from `clubConfig.adminEmail` (→ `admin_email` in tfvars). Stalwart terminates TLS itself for SMTPS/IMAPS, reading the same Let's Encrypt cert files that security.acme issues for `mail.<domain>`.

For mail-specific configuration, admin bootstrap, DKIM, and troubleshooting, see [mail/setup.md](mail/setup.md).

---

## Operations

### Logs

```bash
ssh root@<host> journalctl -u brygge -f
ssh root@<host> journalctl -u caddy -f
ssh root@<host> journalctl -u brygge-migrate --no-pager
```

### Database

```bash
ssh root@<host> 'sudo -u brygge psql brygge'
ssh root@<host> 'sudo -u postgres psql -c "\l"'   # list all DBs
```

Peer-authenticated Unix socket, no password.

### Backups

The server itself is disposable — rebuild it from the flake at any time. Data that needs real backups:

- `/var/lib/postgresql` — the `brygge` database
- `/var/lib/uptime-kuma` — monitor config and history
- `/etc/brygge/env` — secrets file (not declared in Nix)

The host runs a nightly `pg_dump` to S3 (`services.brygge.backup`, see [database.md § Automated backups](database.md#automated-backups)). Enable **Hetzner Snapshots** (20% of server cost, daily automatic) for filesystem-level protection. For a manual logical backup:

```bash
ssh root@<host> 'sudo -u postgres pg_dumpall | gzip' > backup-$(date +%Y%m%d).sql.gz
```

### Rebuild on a new server

If the VM is destroyed, provision a replacement:

```bash
nix run .#tf-apply                          # creates new VM + updates DNS
hcloud server enable-rescue brygge --type linux64 --ssh-key <id>
hcloud server reset brygge
nix run .#install -- <new-ip>
# re-install /etc/brygge/env
zcat backup-YYYYMMDD.sql.gz | ssh root@<new-ip> 'sudo -u postgres psql'
```

---

## Cost

| Resource                           | Monthly (EUR) |
|------------------------------------|---------------|
| CX23 (x86_64, 2 vCPU, 4 GB, 40 GB) | 4.59          |
| IPv4 address                       | 0.50          |
| Hetzner snapshots (20%)            | 0.92          |
| Object Storage (10 GB docs)        | 0.52          |
| Hetzner DNS                        | free          |
| **Total**                          | **~6.53**     |

---

## Troubleshooting

### `brygge-migrate.service: Failed to load environment files`

`/etc/brygge/env` is missing. Create it (see step 6).

### `brygge-migrate-start[...]: error: failed to open database: dial tcp: lookup db`

`/etc/brygge/env` sets a `DATABASE_URL` that names a docker hostname (`db`). Remove the line: the Nix module sets the Unix socket form.

### Caddy: `contact email has invalid domain`

`admin_email` in tfvars is still the placeholder. Update it to a real, deliverable address (Let's Encrypt rejects `.example` / `.invalid` / `.local` TLDs), redeploy, and wipe Caddy's cached account (see "When the ACME email changed" above).

### `ssh: Permission denied (publickey)` after `.#install`

Your SSH client is offering the wrong key. Either:
- Set `IdentityFile` in `~/.ssh/config` (recommended — see step 5), or
- `ssh-add ~/.ssh/brygge_id_ed25519` to load it in your agent

And confirm the public key in `admin_ssh_keys` (tfvars) matches what you're offering:

```bash
jq .admin_ssh_keys terraform/terraform.tfvars.json
ssh-keygen -lf ~/.ssh/brygge_id_ed25519.pub
```

Three bad key offers in a row will trip `fail2ban` (10-minute ban). Use `IdentitiesOnly yes`.

### Kernel boots but no login prompt (console shows "booting the kernel" and freezes)

Missing virtio drivers in the initrd. The flake's `nix/host.nix` already declares them:

```nix
boot.initrd.availableKernelModules = [ "virtio_pci" "virtio_scsi" "virtio_blk" ... ];
```

If you see this on a new install, re-run `nix run .#install` — an older closure without these modules may have been deployed.

### `go-migrate` panics on startup: `failed to parse CA certificate`

The flake overlays `pkgs.go-migrate` with `tags = [ "postgres" ]` to strip out the snowflake driver, whose init function panics. If you see this, verify the overlay is in effect:

```bash
nix eval --raw .#nixosConfigurations.brygge.pkgs.go-migrate
strings $(...) | grep snowflake    # should be empty
```

### Changes to tfvars aren't picked up by Nix

If `nix eval .#nixosConfigurations.brygge.config.services.brygge.domain` returns the placeholder, something is hiding your edits from the flake:

1. `git ls-files -v terraform/terraform.tfvars.json` — if it shows `S` (skip-worktree), run `git update-index --no-skip-worktree terraform/terraform.tfvars.json`. Nix reads the git HEAD version, not your disk, when skip-worktree is set.
2. `git status` should show the file as modified.
3. `jq .domain terraform/terraform.tfvars.json` should show your real value.

---

## Scaling

The API is stateless. Production runs on one VM. For more capacity, change `server_type` in `terraform.tfvars.json` to `cx33` (4 vCPU / 8 GB) or higher and `nix run .#tf-apply` — the NixOS config is portable across Hetzner x86 instance sizes. The server is destroyed and recreated on architecture changes, so restore from pg_dump afterward.
