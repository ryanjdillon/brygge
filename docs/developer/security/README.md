# Security docs

Cross-audience navigation: see [`../../index.md`](../../index.md).

| Document | Audience | Description |
|----------|----------|-------------|
| [2fa.md](2fa.md) | Board members + Operators | Two-factor authentication: enrollment, recovery codes, admin reset, all-admins-lost recovery, configurable step-up window |
| [auth-middleware-matrix.md](auth-middleware-matrix.md) | Developers | Route × role × TOTP-gate coverage map for every registered API surface (DIL-245) |
| [member-lifecycle.md](member-lifecycle.md) | Operators + Developers | The lifecycle from self-service join to purge (applicant, grant, cancel, expiry, rejoin), the two deactivation paths, erase vs purge, the bokføringsloven §13 retention rule, and how GDPR deletion reconciles with it |
| [dev-query.md](dev-query.md) | Developers + Operators | Read-only, PII-masked `/admin/dev/query` + `just prod-query` access: the role privilege boundary and the deny/allow/mask table-classification matrix |
| [log-redaction.md](log-redaction.md) | Developers + Operators | What the Caddy and app logs redact (URL tokens, Referer), why, what ships off-host, and the one-off clearing of pre-redaction access logs |
| [crypto-inventory.md](crypto-inventory.md) | Developers + Operators | Every key and algorithm the host and app use, its post-quantum status and how to rotate it (BRY-692) |

Related:

- [`../reference/invariants.md`](../reference/invariants.md) — TOTP middleware ordering and gating invariants
- [`../../../backend/internal/middleware/README.md`](../../../backend/internal/middleware/README.md) — `RequireAdminTOTP`, `RequireFreshTOTP`, `IsFreshTOTP`
- [`../../../frontend/src/views/admin/README.md`](../../../frontend/src/views/admin/README.md) — click-time gating via `useNavGate`
