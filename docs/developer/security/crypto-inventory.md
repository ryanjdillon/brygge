# Crypto inventory

Every key and cryptographic algorithm the brygge host and app use, with its post-quantum (PQ) status and how to rotate it. This is the "inventory" step of the post-quantum transition (BRY-692, decision [PLAT-4](../../adr/platform.md)). Update this page in the same commit as any change to a key, an algorithm or a TLS setting.

**PQ status** means:

- **PQ hybrid**: the key exchange uses ML-KEM or sntrup761 together with X25519. Traffic recorded today stays secret if a quantum computer breaks X25519 later.
- **Symmetric**: no public-key step. A quantum computer at most halves the effective key size, so 256-bit keys and HMAC-SHA256 stay safe.
- **Classical**: elliptic-curve or RSA public-key crypto. A large quantum computer would break it. For a signature that is valid only for a short time this matters less than for key exchange.

Last checked on 2026-12-04 with OpenSSL 3.6.4 and OpenSSH 10.5 against klokkarvikbaatlag.no.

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
| SSH host key | Ed25519 (the RSA host key is no longer used, BRY-693) | `/etc/ssh/ssh_host_ed25519_key` on the host | Delete the file and restart sshd (NixOS makes a new one), then replace the line for the host in every client `known_hosts` |
| SSH admin keys | Ed25519 | `admin_ssh_keys` in `terraform/terraform.tfvars.json`: root's `authorized_keys` (via `clubConfig.adminSshKeys`) and the Hetzner `hcloud_ssh_key` resources | Add the new key, `just deploy` and `nix run .#tf-apply`, log in with it, then remove the old key the same way. Only `ssh-ed25519` keys |
| TLS certificates (web and mail) | ECDSA P-256, Let's Encrypt | `security.acme` (default `keyType` ec256, not overridden) | Automatic renewal every 60–90 days |
| DKIM | RSA-2048, selector `mail` | Stalwart's database; the public key in `terraform/hetzner/dns.nix` | [../mail/setup.md § 4](../mail/setup.md#4-provision-dkim). An added ed25519 signature is BRY-696 |
| Web Push (VAPID) | ECDSA P-256 (RFC 8292 requires it) | `VAPID_PRIVATE_KEY` in `/etc/brygge/env` | New key pair, update the env file, restart. Every browser must subscribe again |
| Passkeys (WebAuthn) | The authenticator's choice, usually ES256 or EdDSA | Public keys in the `webauthn_credentials` table; private keys on the members' devices | Members register a new passkey |
| Provider keys (Vipps Login RS256, Stripe) | The provider's choice | The provider | Not ours to rotate |

## Symmetric secrets

| Secret | Algorithm | Lives in | Rotation |
|--------|-----------|----------|----------|
| TOTP secrets at rest | AES-256-GCM | `TOTP_ENCRYPTION_KEY` in `/etc/brygge/env` (`backend/internal/auth/encrypt.go`) | No re-encryption tool exists yet. A new key makes every stored TOTP secret unreadable, so every admin must enrol again |
| TOTP codes | HMAC-SHA1 (RFC 6238) | Authenticator apps | Symmetric; no change needed |
| Sessions | 32 random bytes from `crypto/rand`, stored server-side in Redis | `backend/internal/auth/session.go` | Flush Redis to log everyone out |
| Developer query tokens | 32 random bytes; only SHA-256 of the token is stored | `backend/internal/devtoken` | Revoke and issue a new token |
| Webhook signatures (Vipps, Stripe) | HMAC-SHA256 | `VIPPS_WEBHOOK_SECRET`, `STRIPE_WEBHOOK_SECRET` in `/etc/brygge/env` | Register the webhook again at the provider and update the env file |
| Unsubscribe tokens, join email keys | HMAC-SHA256 | Keys from `/etc/brygge/env` | A new key makes unsubscribe links already sent stop working |
| SES SMTP password | Derived from the AWS secret key with HMAC-SHA256 (AWS SigV4 conversion, `backend/internal/email/ses.go`) | The AWS key pair in `/etc/brygge/env` | A new AWS access key gives a new password |
| Stalwart principal passwords | bcrypt (hashed before the API call) | Stalwart's database | Set a new password; never add and then remove a temporary secret on a principal that has a real password (BRY-687) |
| Database backups | No client-side encryption. Transport is TLS to the S3-compatible store | `nix/backup.nix` | Not applicable. Client-side encryption of the dumps is not done today |

## Rules

- Do not set `CurvePreferences`, `MaxVersion` or `GODEBUG=tlsmlkem=0` in Go code. The defaults give PQ hybrid key exchange.
- Do not add RSA keys: new SSH keys are `ssh-ed25519`, new TLS keys are ECDSA (ACME default).
- Add a new key or secret here when you add it to the code or the env file.
