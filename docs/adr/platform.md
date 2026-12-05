# Platform decisions

Cross-cutting product rules. See [README.md](README.md) for the format.

### PLAT-1: Every feature is configurable per club, with no defaults copied from one club

- **Status:** accepted · 2026-10-16 · BRY-351
- **Decision:** Brygge is built to be deployed by any club. A choice that differs between clubs is per-club configuration that starts empty (or at a neutral default), never a seeded value copied from the reference club's practice. Where it's cheap, the configuration is made general (role × any price item, rather than "free slip for the board").
- **Consequences:** a fix that comes out of one club's data is split into a general feature and a separate operator step for that club.

### PLAT-2: Every view works on phones and tablets (ratchet)

- **Status:** accepted · 2026-10-28 · BRY-464
- **Decision:** every view that is added or changed must work at 375px, 768px and desktop widths: no horizontal page scroll, wide tables become cards on small screens, touch targets of at least 44px, single-column forms and full-screen dialogs on phones. A view that is touched is left no worse on mobile than it was. Remaining gaps are tracked on BRY-464.
- **Why:** board members do much of their work from a phone, at the harbour.
- **Consequences:** the detailed rule is in `AGENTS.md` under Code Conventions.

### PLAT-3: Login links name their account, and cross-site writes are refused by the standard-library guard

- **Status:** accepted · 2026-11-07 · BRY-660 (recommended by the security review, adopted)
- **Decision:** the login-link page shows the full address the link logs in as before it offers the login button, from a peek that never consumes the token; the join confirm page names the applicant's address the same way. Every unsafe request under `/api/v1` passes Go's standard-library `http.CrossOriginProtection`, applied globally, trusting only the configured frontend origin, with four exemptions: the Vipps and Stripe webhooks, the one-click unsubscribe POST and the bearer-token dev query.
- **Why:**
  - **Full address, not a mask.** A masked address (`m***@e***.test`) can be matched by a lookalike address an attacker registers and requests a link for, so it does not tell the victim whose account the link is for. The full address is unique in the club, and whoever holds the token already has it: the link was mailed to that inbox.
  - **Binding the link to the browser that requested it** (a cookie nonce set on request and checked on verify) was considered and deferred. It would stop a forwarded link outright, but it also breaks the common case of requesting a link on a computer and opening the mail on a phone. The account line covers the attack without that cost; the nonce can be revisited if forwarded-link abuse appears.
  - **The standard-library guard over a custom middleware.** `http.CrossOriginProtection` (Go 1.25.1+; 1.25.0 had CVE-2025-47910, where a bypass pattern could exempt more paths than it named, fixed in 1.25.1; the module builds with 1.26) implements the Sec-Fetch-Site and Origin rules that browsers are specified to send, is maintained with the language, and is small to configure (trusted origin, bypass patterns, deny handler). A hand-written check would be another thing to get subtly wrong.
  - **Global, with listed exemptions.** Guarding only the routes known to matter would leave every new route unguarded by default. Global protection makes an exemption the deliberate act: each exempt route authenticates by signature or token, not by cookie. Same-site requests (the webmail and matrix subdomains) are refused too, since they are other applications. JSON-only bodies with a single-origin CORS allow-list and the `SameSite=Lax` cookie stay in place as further layers against other sites; against a same-site sibling on a cookie-authenticated route the guard is the only layer, so such a route is never exempted.
- **Consequences:** a new route whose caller sends a browser-like `Origin` or `Sec-Fetch-Site` (another site's page, a mail client; a server that sends neither passes anyway) needs an entry in `crossOriginBypass` (`backend/cmd/api/crossorigin.go`) and its own authentication; see [add-route.md](../developer/checklists/add-route.md). Rules: [invariants.md](../developer/reference/invariants.md) "The login page shows the account before it offers the login, and the peek consumes nothing" and "Cross-site requests are refused in layers".

### PLAT-4: Post-quantum key exchange first; an inventory of every key

- **Status:** accepted · 2026-12-04 · BRY-692
- **Decision:** every channel the club controls uses a post-quantum hybrid key exchange where the software supports it: HTTPS (Caddy, X25519MLKEM768 by default) and SSH (mlkem768x25519 and sntrup761x25519 only, no classical fallback). The SSH host key is Ed25519 only; no new RSA keys are added anywhere. Short-lived signatures (TLS certificates, DKIM) are not rotated now. Every key and algorithm is listed in [developer/security/crypto-inventory.md](../developer/security/crypto-inventory.md), which changes in the same commit as the key.
- **Why:** NSA (2 Dec 2026) asks for an immediate move to post-quantum crypto, and NIST IR 8547 deprecates quantum-vulnerable public-key algorithms after 2030. The near-term risk is recorded traffic decrypted later, which only the key exchange protects against. There is no public evidence that RSA-2048 is broken, so rotating signatures in a hurry buys nothing. An inventory makes the next algorithm change cheap.
- **Consequences:** an SSH client without mlkem768x25519 or sntrup761x25519 cannot connect; the way back is the previous NixOS generation ([developer/rescue-recover-ssh-access.md](../developer/rescue-recover-ssh-access.md)). Stalwart's mail TLS stays classical X25519 until Stalwart supports X25519MLKEM768 (BRY-695). DKIM gets an ed25519 signature next to RSA when Stalwart supports two signers (BRY-696).

### PLAT-5: The Matrix forum and Dendrite are removed

- **Status:** accepted · 2026-12-04 · BRY-704
- **Decision:** Brygge has no forum and runs no Matrix homeserver. The Dendrite service, the `matrix.<domain>` virtual host and DNS record, the forum API, the portal forum pages, the `matrix_rooms` table, the Dendrite configuration variables and the `gen-dendrite-token` app are removed.
- **Why:** the forum was disabled in BRY-191 and nobody used it. Dendrite still cost a database, a service, a signing key, a secret and a subdomain to run, update and back up. The owner may add a forum again later; that is a new decision, made from the git history, not from code kept in the tree.
- **Consequences:** a deploy stops `dendrite.service`, but the `dendrite` database and role, `/var/lib/private/dendrite` (linked from `/var/lib/dendrite`; the unit used DynamicUser) and `/etc/dendrite` stay on the host until the operator removes them. The `matrix` A record goes when the operator applies terraform. Migration `000145` drops `matrix_rooms`. The cross-origin guard (PLAT-3) is unchanged; webmail is now the only same-site sibling. BRY-700 (the `DENDRITE_INTERNAL_URL` default) is moot.

### PLAT-6: One subkey per purpose from `TOTP_ENCRYPTION_KEY`, with a rotation path

- **Status:** accepted · 2026-12-05 · BRY-698
- **Decision:** the server master key `TOTP_ENCRYPTION_KEY` is used only through `backend/internal/keyring`, which derives one HKDF-SHA256 subkey per purpose (TOTP secrets, mail credentials, unsubscribe tokens; the join email key keeps its BRY-629 derivation). New ciphertexts carry a `v2:` prefix. Values encrypted with the raw key before BRY-698 get a clean break (owner decision 2026-12-05): migration 000146 clears the TOTP secrets and ends the sessions of those users (as the admin TOTP reset does; developer tokens stay) and clears the stored mail credentials, and the code no longer decrypts them. Unsubscribe tokens are the exception: verification still accepts the raw-key HMAC so links already sent keep working, until 2027-03-05 (BRY-709). An optional `TOTP_ENCRYPTION_KEY_PREVIOUS` makes rotation possible: decrypt and verify accept it, encrypt and sign never use it, and while it is set each API start rewrites stored values under the current subkey. Without it nothing is rewritten.
- **Why:** one raw key both encrypted data and keyed an HMAC, and it could not be rotated without locking every admin out of 2FA and losing every mailbox credential. Keeping a raw-key decrypt path would keep the master key in use for encryption; one re-enrolment per admin is cheaper than carrying it. A sent link cannot be re-signed, so the unsubscribe exception is time-boxed instead.
- **Consequences:** every TOTP user logs in again and enrols again at the next admin step-up (a passkey still steps up); the old session would otherwise let anyone holding its cookie enrol a new secret. The inbox provisions a missing mail credential when the board member opens it, so mail needs no action. A rollback needs one operator step: the old build has no 000146 file, so its migrate unit fails and the API does not start until the version is set back to 145. The data then needs no restore: the old build reads the cleared rows as "not enrolled" and "not provisioned"; only `v2:` values written after the deploy need clearing. With the version at 145, the next deploy runs 000146 again by itself. Removing `TOTP_ENCRYPTION_KEY_PREVIOUS` ends the validity of unsubscribe links signed with the old key. The runbook is in [developer/security/crypto-inventory.md](../developer/security/crypto-inventory.md#rotating-totp_encryption_key).
