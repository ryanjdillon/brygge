# Tech stack

A high level inventory. For why and how the pieces connect see [architecture.md](architecture.md).

## Backend

- **Go 1.26** with `chi/v5` for routing and `Huma` for OpenAPI 3.1 generation
- **PostgreSQL 16** via `pgx/v5` — raw SQL with `sqlc` codegen, no ORM
- **Redis 7** — rate limiting and ephemeral state (sessions are in PostgreSQL)
- Server-side sessions (session cookie); login by magic link or passkey, TOTP step-up for admin actions. Vipps is used for payments only
- Three-tier rate limiting: 5/min strict, 30/min standard, 120/min authenticated
- Feature flags gate entire route groups (`FEATURE_BOOKINGS`, `FEATURE_PROJECTS`, `FEATURE_CALENDAR`, `FEATURE_COMMERCE`, `FEATURE_ACCOUNTING`)

## Frontend

- **Vue 3.5** with Composition API and `<script setup lang="ts">`
- **openapi-fetch** typed client (types regenerated from the live OpenAPI spec)
- **TanStack Vue Query** for server state, **Pinia** for client state
- **vue-i18n** — Norwegian is the primary locale, English is the fallback (German, French, Italian, Dutch, Polish are partial). Version 11, Composition API only (`legacy: false`): plurals use `t(key, params, n)` or `t(key, n)`; `tc`/`$tc` no longer exist in v11
- **Shadcn-vue** components in `frontend/src/components/ui/` (source-owned, edit them directly)
- **TailwindCSS 4** + **MapLibre GL** for the harbour map

## Infrastructure

- **NixOS** on one Hetzner VM, deployed from the flake (`just deploy`); **Caddy** is the edge proxy (auto TLS via Let's Encrypt)
- The production binary embeds the Vue dist via `go:embed`; Nix builds it
- **Docker Compose** runs the local dev stack only (`deploy/docker-compose.dev.yml`)
- **Dendrite** (Matrix) for the integrated forum in the member portal
- **Stalwart** for self-hosted SMTP; **MailPit** in dev so nothing ever escapes the host
- **GitHub Actions** for lint, test, security scan, build and `nix flake check`. Deploys run from a workstation (`just deploy`)
- **Hetzner CX23 (x86_64, 2 vCPU, 4 GB)** is the default server type (`server_type` in tfvars). It is sufficient for a club of a few hundred members
