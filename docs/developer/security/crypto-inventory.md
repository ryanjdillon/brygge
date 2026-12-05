# Crypto inventory

Every key and cryptographic algorithm the brygge host and app use, with its post-quantum (PQ) status and how to rotate it. This is the "inventory" step of the post-quantum transition (BRY-692, decision [PLAT-4](../../adr/platform.md)). Update this page in the same commit as any change to a key, an algorithm or a TLS setting.

**PQ status** means:

- **PQ hybrid**: the key exchange uses ML-KEM or sntrup761 together with X25519. Traffic recorded today stays secret if a quantum computer breaks X25519 later.
- **Symmetric**: no public-key step. A quantum computer at most halves the effective key size, so 256-bit keys and HMAC-SHA256 stay safe.
- **Classical**: elliptic-curve or RSA public-key crypto. A large quantum computer would break it. For a signature that is valid only for a short time this matters less than for key exchange.

Last checked on 2026-12-04 against klokkarvikbaatlag.no, with the clients OpenSSL 3.6.4 and OpenSSH 10.5. The host runs OpenSSH 10.6.

## Transport (key exchange)

| What | Algorithm | PQ status | Where it is set | Check |
|------|-----------|-----------|-----------------|-------|
| HTTPS (Caddy, :443) | TLS 1.3, X25519MLKEM768 | PQ hybrid | Caddy defaults (Go 1.24+ enables X25519MLKEM768) | `openssl s_client -connect <domain>:443 -groups X25519MLKEM768` prints `Negotiated TLS1.3 group: X25519MLKEM768` |
| SSH (:22) | mlkem768x25519-sha256, sntrup761x25519-sha512 only | PQ hybrid | `services.openssh.settings.KexAlgorithms` in `nix/host.nix` (BRY-693) | `ssh -v root@<host> true 2>&1 \| grep "kex: algorithm"` |
| Mail (Stalwart SMTPS :465, submission :587, IMAPS :993) | TLS 1.3, X25519 | Classical | Stalwart 0.15.5 (rustls) defaults; it refuses an X25519MLKEM768-only offer | Same `openssl` probe on `mail.<domain>:993`; follow-up BRY-695 |
| SMTP between mail servers (:25) | Opportunistic STARTTLS | Classical at best | The sending and receiving MTAs | None; out of our control |
| Outbound from the Go backend (Vipps, Stripe, SES, S3, SMTP relay) | TLS 1.3 with X25519MLKEM768 when the peer offers it | PQ hybrid where the peer supports it | Go standard library defaults. No `tls.Config` sets `CurvePreferences` or `MaxVersion`, and nothing sets `GODEBUG=tlsmlkem=0`. Keep it that way | `grep -rn "CurvePreferences\|tlsmlkem" backend/internal` is empty |

## Long-lived public keys and signatures

| Key | Algorithm | Lives in | Rotation |
|-----|-----------|----------|----------|
| SSH host key | Ed25519 (since BRY-693; the old `/etc/ssh/ssh_host_rsa_key{,.pub}` stays on disk unused and can be deleted) | `/etc/ssh/ssh_host_ed25519_key` on the host | Delete the file and restart sshd (NixOS makes a new one), then replace the line for the host in every client `known_hosts` |
| SSH admin keys | Ed25519 | `admin_ssh_keys` in `terraform/terraform.tfvars.json`: root's `authorized_keys` (via `clubConfig.adminSshKeys`) and the Hetzner `hcloud_ssh_key` resources | Add the new key, `just deploy` and `nix run .#tf-apply`, log in with it, then remove the old key the same way. Only `ssh-ed25519` keys |
| TLS certificates | ECDSA P-256 | Web (apex, `status.`, `webmail.`): Caddy's built-in ACME (Let's Encrypt, ZeroSSL fallback). Mail (`mail.<domain>`): `security.acme` (default `keyType` ec256, not overridden) | Automatic renewal every 60–90 days |
| DKIM | RSA-2048, selector `mail`, and ed25519, selector `mail-ed25519`: every message carries both signatures once `dkim_ed25519_sign` is on ([ADR MAIL-5](../../adr/mail.md#mail-5-dkim-is-dual-signed-rsa-2048--ed25519)). Neither is post-quantum | Stalwart's database; the public keys in `terraform/hetzner/dns.nix` | [../mail/setup.md § Rotating the DKIM keypair](../mail/setup.md#rotating-the-dkim-keypair) |
| Web Push (VAPID) | ECDSA P-256 (RFC 8292 requires it) | `VAPID_PRIVATE_KEY` in `/etc/brygge/env` | New key pair, update the env file, restart. Every browser must subscribe again |
| Passkeys (WebAuthn) | The authenticator's choice, usually ES256 or EdDSA | Public keys in the `webauthn_credentials` table; private keys on the members' devices | Members register a new passkey |
| Provider TLS and API keys (Vipps ePayment, Stripe) | The provider's choice | The provider | Not ours to rotate. Vipps Login is not used (removed in DIL-28) |

## Symmetric secrets

| Secret | Algorithm | Lives in | Rotation |
|--------|-----------|----------|----------|
| `TOTP_ENCRYPTION_KEY` (master key; no code uses it directly) | HKDF-SHA256 gives one 32-byte subkey per purpose (`backend/internal/keyring`, BRY-698). Info `brygge/totp-secret/v1`: AES-256-GCM of `users.totp_secret_encrypted`. Info `brygge/mail-credential/v1`: AES-256-GCM of `user_mail_credentials.jmap_password_encrypted`. Info `brygge/unsubscribe-token/v1`: HMAC-SHA256 of the unsubscribe tokens. Info `brygge/join-email-hmac` (from the hex text of the key, unchanged since BRY-629): the join email key. A value sealed with a subkey starts with `v2:`; a value without it was sealed with the raw key before BRY-698. Decrypt and verify still accept the raw key, so old values and links keep working | `/etc/brygge/env` | [Rotating `TOTP_ENCRYPTION_KEY`](#rotating-totp_encryption_key) below. No data is lost and nobody enrols again |
| `TOTP_ENCRYPTION_KEY_PREVIOUS` (optional) | The master key before the last rotation. Decrypt and verify try the current key first, then this one (subkeys and raw key). Encrypt and sign never use it | `/etc/brygge/env`, only during a rotation | Remove it when the rotation is complete |
| TOTP codes | HMAC-SHA1 (RFC 6238) | Authenticator apps | Symmetric; no change needed |
| Sessions | 32 random bytes from `crypto/rand`, stored server-side in Redis | `backend/internal/auth/session.go` | Flush Redis to log everyone out |
| Developer query tokens | 32 random bytes; only SHA-256 of the token is stored | `backend/internal/devtoken` | Revoke and issue a new token |
| Webhook signatures (Vipps, Stripe) | HMAC-SHA256 | `VIPPS_WEBHOOK_SECRET`, `STRIPE_WEBHOOK_SECRET` in `/etc/brygge/env` | Register the webhook again at the provider and update the env file |
| TOTP recovery codes | bcrypt | `backend/internal/handlers/totp.go` | The admin generates new codes |
| Login links and join links (single use) | Random tokens; only SHA-256 is stored | `backend/internal/handlers/tokenhash.go` | Short-lived; nothing to rotate |
| Name pseudonymisation key (`dev_private.token_key`) | HMAC, 32 random bytes in the database (migration 000098) | The database | `just rotate-name-token-key` |
| SES SMTP password | Derived from the AWS secret key with HMAC-SHA256 (AWS SigV4 conversion, `backend/internal/email/ses.go`) | The AWS key pair in `/etc/brygge/env` | A new AWS access key gives a new password |
| Stalwart principal passwords | bcrypt (hashed before the API call) | Stalwart's database | Set a new password; never add and then remove a temporary secret on a principal that has a real password (BRY-687) |
| Provider API secrets | Shared secrets sent over TLS: `VIPPS_CLIENT_SECRET`, `VIPPS_SUBSCRIPTION_KEY`, `STRIPE_SECRET_KEY`, `ANTHROPIC_API_KEY` | `/etc/brygge/env` | Make a new secret in the provider's portal, update the env file, restart `brygge` |
| Object storage keys | `S3_ACCESS_KEY` / `S3_SECRET_KEY` (documents) and `BACKUP_S3_*` (backups) | `/etc/brygge/env` on the host (since BRY-699; before, the Nix config put them in the world-readable `/nix/store`). `hetzner_s3_*` in the local `terraform.tfvars.json` is the Terraform state backend key | New key in the Hetzner console; update `/etc/brygge/env` and `systemctl restart brygge`; update tfvars if the same key serves the state backend; delete the old key |
| Hetzner Cloud API token, Terraform state key, AWS keys | `hcloud_token`, `hetzner_s3_*`, `aws_*` in the local `terraform/terraform.tfvars.json` | The deployer's working copy only. Until BRY-699 the deployed closure carried the whole repo source, so these were in the host's world-readable `/nix/store`; `nix/package.nix` now ships only `backend/migrations` | New token or key in the Hetzner or AWS console, update tfvars, delete the old one |
| Mail service secrets | `SMTP_PASSWORD` (relay principal), the Stalwart admin password (`/etc/stalwart/admin-password`) and the shared-mailbox passwords (`/etc/stalwart/board-mailbox-passwords.json`) | Files on the host; the relay password must match `/etc/stalwart/relay-password` | See [../mail/setup.md](../mail/setup.md) |
| Database backups | No client-side encryption. Transport is TLS to the S3-compatible store | `nix/backup.nix` | Not applicable. Client-side encryption of the dumps is not done today |

## Rotating `TOTP_ENCRYPTION_KEY`

Do this when the key may have leaked, or as routine hygiene. The API keeps working during the whole rotation.

Rotate only on a build that has BRY-698 and has passed its deploy-rs confirm window, and do not combine a rotation with a deploy. A rotation rewrites every stored value in the `v2:` format. If deploy-rs then rolls back to a build from before BRY-698, that build cannot read those values, and every TOTP check and per-user mailbox fails until you restore the two columns ([below](#rolling-back-past-bry-698)).

1. Take a snapshot: `systemctl start brygge-pre-deploy-backup` (it writes `/var/lib/brygge/backups/pre-deploy/brygge-predeploy-<UTC timestamp>.dump`).
2. Make a new key: `openssl rand -hex 32`. In `/etc/brygge/env` on the host, move the current value to `TOTP_ENCRYPTION_KEY_PREVIOUS=` and put the new value in `TOTP_ENCRYPTION_KEY=`. Then `systemctl restart brygge`. A malformed key (not 64 hex characters) stops the API at start, so check the journal at once.
3. While `TOTP_ENCRYPTION_KEY_PREVIOUS` is set, each start rewrites every stored TOTP secret and mail credential that is not under the current subkey (`keyring.Rekey`). This includes values from before BRY-698. Without `TOTP_ENCRYPTION_KEY_PREVIOUS` the pass does not run. Check that the pass is done:

   ```bash
   journalctl -u brygge --since -10min | grep 'keyring: rekey pass done'
   ```

   Each table logs one line with `checked`, `rewritten` and `failed`. `failed` must be `0`. A value that no key opens is left as it is: find it before you go on (the row was unreadable before the rotation too, or `TOTP_ENCRYPTION_KEY_PREVIOUS` is wrong). After one more restart every line shows `rewritten=0`.
4. Keep `TOTP_ENCRYPTION_KEY_PREVIOUS` while unsubscribe links signed with the old key must work. Those links are in members' mailboxes and cannot be re-signed. Keep it for at least 90 days after a routine rotation. After a leak, remove it as soon as step 3 shows `failed=0`: an old link then fails, and the member unsubscribes from the profile page instead.
5. Remove `TOTP_ENCRYPTION_KEY_PREVIOUS` from `/etc/brygge/env` and `systemctl restart brygge`.

To undo a rotation on a BRY-698 build, swap the two values (the old key back in `TOTP_ENCRYPTION_KEY`, the new key in `TOTP_ENCRYPTION_KEY_PREVIOUS`) and restart. The pass moves every value back to the old key.

What a rotation does not cover:

- The join email key follows the current key only. The join throttle counters start again, and the audit `email_hmac` of one address differs before and after the rotation.
- Database backups taken before the rotation still hold values under the old key. After a leak, treat those backups as exposed too.

### Rolling back past BRY-698

A build from before BRY-698 reads only values without the `v2:` prefix.

- **No rotation has run** (the normal case after the BRY-698 deploy): the deploy rewrites nothing. Values from before BRY-698 stay as they are and are read through the legacy path. Only values written after the deploy use `v2:`: new TOTP enrolments and new mail credentials. After a rollback, only those users are affected. Reset their TOTP so they enrol again ([2fa.md § Admin reset](2fa.md#admin-reset-lost-authenticator-and-recovery-codes)), and delete their `user_mail_credentials` row so the next login provisions the mailbox again. To find them:

  ```sql
  SELECT id, email FROM users WHERE substring(totp_secret_encrypted FROM 1 FOR 3) = 'v2:'::bytea;
  SELECT user_id FROM user_mail_credentials WHERE substring(jmap_password_encrypted FROM 1 FOR 3) = 'v2:'::bytea;
  ```

  (About one value in 16 million from before BRY-698 starts with these bytes by chance. A false hit costs only one extra enrolment or provisioning.)

- **A rotation has run:** every value is in `v2:`. Restore the two columns from the snapshot of step 1, then put the old key back in `TOTP_ENCRYPTION_KEY`. `UPDATE … FROM` cannot read another database, so copy the columns out of a scratch restore:

  ```bash
  ssh root@<host>
  systemctl stop brygge
  DUMP=/var/lib/brygge/backups/pre-deploy/brygge-predeploy-<timestamp>.dump   # the snapshot from before the rotation
  WORK=$(mktemp -d) && chown brygge "$WORK" && chmod 700 "$WORK"
  sudo -u postgres createdb -O brygge brygge_keyrestore
  sudo -u brygge pg_restore --no-owner --no-privileges \
    -d "postgres:///brygge_keyrestore?host=/run/postgresql" "$DUMP"
  sudo -u brygge psql "postgres:///brygge_keyrestore?host=/run/postgresql" -v ON_ERROR_STOP=1 \
    -c "\copy (SELECT id, totp_secret_encrypted FROM users WHERE totp_secret_encrypted IS NOT NULL) TO '$WORK/totp.csv' CSV" \
    -c "\copy (SELECT user_id, jmap_password_encrypted FROM user_mail_credentials) TO '$WORK/mail.csv' CSV"
  sudo -u brygge psql "postgres:///brygge?host=/run/postgresql" -v ON_ERROR_STOP=1 <<SQL
  BEGIN;
  CREATE TEMP TABLE old_totp (id uuid PRIMARY KEY, v bytea NOT NULL);
  \copy old_totp FROM '$WORK/totp.csv' CSV
  CREATE TEMP TABLE old_mail (user_id uuid PRIMARY KEY, v bytea NOT NULL);
  \copy old_mail FROM '$WORK/mail.csv' CSV
  UPDATE users u SET totp_secret_encrypted = o.v
    FROM old_totp o WHERE u.id = o.id AND u.totp_secret_encrypted IS NOT NULL;
  UPDATE user_mail_credentials m SET jmap_password_encrypted = o.v, updated_at = now()
    FROM old_mail o WHERE m.user_id = o.user_id;
  COMMIT;
  SQL
  shred -u "$WORK"/*.csv && rmdir "$WORK"
  sudo -u postgres dropdb brygge_keyrestore
  # /etc/brygge/env: old key in TOTP_ENCRYPTION_KEY, remove TOTP_ENCRYPTION_KEY_PREVIOUS
  systemctl start brygge
  ```

  The `IS NOT NULL` guard keeps a TOTP that was disabled after the snapshot disabled. Users who enrolled, or got a mail credential, after the snapshot still hold `v2:` values: treat them as in the first case.

## Rules

- Do not set `CurvePreferences`, `MaxVersion` or `GODEBUG=tlsmlkem=0` in Go code. The defaults give PQ hybrid key exchange.
- Do not add RSA keys: new SSH keys are `ssh-ed25519`, new TLS keys are ECDSA (ACME default).
- Add a new key or secret here when you add it to the code or the env file.
- Use `TOTP_ENCRYPTION_KEY` only through `backend/internal/keyring`: a new purpose gets its own HKDF info label and accessor there, and a new encrypted column goes in `keyring.storedColumns` ([invariants.md](../reference/invariants.md#totp_encryption_key-is-used-only-through-internalkeyring)).
