# Contributing to Brygge

Thank you for your interest in contributing to Brygge. This guide covers the development environment, project structure, and workflow for making changes.

---

## 1. Prerequisites

### Recommended: Nix

The repository includes a Nix flake that provides all required tooling at pinned versions. This is the easiest way to get started and ensures your environment matches CI exactly.

Install Nix with flake support:

```bash
curl --proto '=https' --tlsv1.2 -sSf -L https://install.determinate.systems/nix | sh -s -- install
```

### Manual install

If you prefer not to use Nix, install the following tools manually:

| Tool              | Version | Purpose                          |
|-------------------|---------|----------------------------------|
| Go                | 1.26+   | Backend                          |
| Node.js           | 22+     | Frontend                         |
| sqlc              | latest  | SQL-to-Go code generation        |
| golang-migrate    | latest  | Database migration CLI           |
| golangci-lint     | latest  | Go linting                       |
| Docker + Compose  | latest  | Local services (dev stack)       |
| just              | latest  | Task runner                      |
| psql              | 16      | PostgreSQL client (optional)     |
| redis-cli         | 7       | Redis client (optional)          |

---

## 2. Getting started

```bash
git clone https://github.com/ryanjdillon/brygge.git
cd brygge

# Enter the dev shell (provides all tools)
nix develop

# Install frontend dependencies
cd frontend && npm install && cd ..

# Local env file for the dev stack
cp deploy/.env.example deploy/.env

# Start the full local stack
just up
```

`just up` starts PostgreSQL, Redis, the Go API, MailPit, the Vipps mock and the Vue dev server. It uses the local dev Compose stack (`deploy/docker-compose.dev.yml`). Production runs on NixOS, not Compose (see [docs/developer/deploy.md](docs/developer/deploy.md)).

The API is available at `http://localhost:8080` and the Vue dev server at `http://localhost:5173` (with hot module replacement).

---

## 3. Project structure

```
/
├── frontend/                   Vue 3 + TypeScript SPA
│   ├── src/
│   │   ├── components/ui/      Shadcn-vue components (source-owned)
│   │   ├── locales/            i18n translation files (8 locales, nb primary)
│   │   ├── views/              Route-level page components
│   │   ├── stores/             Pinia stores
│   │   └── router/             Vue Router configuration
│   ├── package.json
│   └── vite.config.ts
│
├── backend/                    Go API server
│   ├── cmd/api/                Application entrypoint
│   ├── cmd/seed/               Seed data loader
│   ├── internal/               Private application packages
│   │   ├── handlers/           HTTP handlers
│   │   └── web/dist/           Placeholder for embedded Vue build
│   ├── migrations/             golang-migrate SQL files
│   ├── queries/                sqlc SQL query definitions
│   ├── gen/                    sqlc-generated Go code (committed)
│   ├── embed.go                go:embed directive (production)
│   ├── embed_noembed.go        Empty FS for separate frontend deploys
│   └── sqlc.yaml               sqlc configuration
│
├── deploy/
│   ├── docker-compose.dev.yml  Local development stack
│   └── .env.example            Environment variable reference
├── dev/vipps-mock/             Vipps API mock for the dev stack
│
├── nix/                        NixOS production host and service modules
├── terraform/                  Terranix infrastructure (Hetzner VM, DNS)
├── scripts/                    Deploy dry-run, migration-check, alerts and docs-check helpers
│
├── docs/                       All docs, indexed at docs/index.md
│   ├── developer/              Setup, deploy, configuration, reference
│   ├── user/                   In-app guides
│   └── adr/                    Decision records
│
├── flake.nix                   Nix dev shell, package, NixOS host and deploy apps
├── flake.lock                  Pinned Nix inputs
├── justfile                    Task runner recipes
├── Dockerfile                  Dev API image (dev target)
└── .github/workflows/ci.yml   GitHub Actions CI pipeline
```

---

## 4. Development workflow

### Making changes

1. Create a feature branch from `main`:
   ```bash
   git checkout -b feat/your-feature
   ```

2. Make your changes. The Vue dev server hot-reloads. The dev stack mounts `backend/` into the API container, and `air` rebuilds on change. It needs `backend/.air.toml`, which is not in git yet (BRY-702).

3. Run linting and tests before committing:
   ```bash
   just lint
   just test
   ```

### Available just recipes

| Recipe            | Description                                  |
|-------------------|----------------------------------------------|
| `just up`         | Start the full local development stack       |
| `just down`       | Stop the local development stack             |
| `just test`       | Run all tests (Go + Vitest + Playwright)     |
| `just test-go`    | Run Go unit tests only                       |
| `just test-go-integration` | Run Go tests against real Postgres/Redis |
| `just test-vue`   | Run Vue component tests only                 |
| `just test-e2e`   | Run Playwright end-to-end tests              |
| `just lint`       | Lint Go and Vue code                         |
| `just fmt`        | Format all code                              |
| `just migrate`    | Run pending database migrations              |
| `just generate`   | Run sqlc code generation                     |
| `just seed`       | Load demo/seed data                          |
| `just build`      | Build Go binary with embedded Vue dist       |

---

## 5. Code style

### Go

- Format with `gofmt` (enforced by CI).
- Lint with `golangci-lint` (`just lint-go`), configured in `backend/.golangci.yml`: the default linters except `errcheck`, plus `gocognit` (> 30), `cyclop` (> 20) and `nolintlint`. CI fails on any finding.
- Suppress a finding only with `//nolint:<linter> // <reason>`. Name the linter and give the reason; `nolintlint` rejects a bare `//nolint`. Raise neither threshold to make a function pass. Existing complexity suppressions end with "split tracked in BRY-424"; split a function when you are already changing it.
- golangci-lint shows at most three findings of the same kind per run. Run `golangci-lint run --max-same-issues=0 --max-issues-per-linter=0 ./...` to see them all before assuming a fix is complete.
- `gosec` runs in CI (the `security-go` job, pinned release) and fails on any finding. Fix the finding; suppress a false positive only on the flagged line with `// #nosec <rule> -- <reason>`, e.g. `// #nosec G120 -- body capped by MaxBytesReader above`. Name one rule and say why the input cannot be hostile; never a bare `#nosec`. Run it locally from the repo root with `go run github.com/securego/gosec/v2/cmd/gosec@<tag> -exclude=G104 -exclude-dir=gen -exclude-dir=vendor -exclude-dir=.go ./backend/...`, using the tag from `.github/workflows/ci.yml`.
- gosec's G104 (unchecked error) is excluded, as `errcheck` is: most hits are response, stdout and `Close` writes with no recovery. That makes unchecked errors a review concern — a dropped `Exec`, `Scan` or `Decode` error that changes stored data, a document, or a response must be checked and logged or returned.
- Follow standard Go conventions: short variable names in small scopes, exported names documented with comments, errors wrapped with `fmt.Errorf("context: %w", err)`.
- Destructure imports into standard library, external, and internal groups.

### Vue / TypeScript

- Lint with ESLint and format with Prettier (`npm run lint` and `npm run format` in `frontend/`).
- Use the Composition API with `<script setup lang="ts">`.
- Prefer Shadcn-vue components from `src/components/ui/`. These are source-owned files you can edit directly.
- All user-facing strings must use vue-i18n (`$t('key')` in templates, `useI18n()` in script). Norwegian (`nb.json`) is the primary locale.

### SQL

- Migrations and queries use plain SQL (no ORM).
- sqlc query definitions live in `backend/queries/`. Follow existing naming conventions: one file per domain (e.g. `health.sql`, `users.sql`, `slips.sql`).
- Use `-- name: GetUser :one` style annotations. See [sqlc documentation](https://docs.sqlc.dev/) for the full syntax.

---

## 6. Testing

### Go tests

```bash
just test-go
```

Integration tests run against the real PostgreSQL and Redis named by `DATABASE_URL` and `REDIS_URL` (`just test-go-integration`), and skip when those are unset. No mocking of database calls. `testutil.SetupTestDB` gives each test its own database, cloned from a template database that holds every migration. The first test process to need the template builds it, named `brygge_tmpl_<hash>` after the migration files, so a changed migration gets a fresh template and older ones are dropped. The `DATABASE_URL` role needs `CREATEDB`. On a throwaway local server, turn off `fsync`, `synchronous_commit` and `full_page_writes` (as CI does) for a much faster run.

For finance tests (invoices, orders, bank and Vipps rows, GL), build fixtures with `internal/testutil/fin`: `fin.NewClub(t, pool, fin.WithKontoplan(svc.SeedKontoplan))` gives a club with an open fiscal period, a treasurer and a 1920 bank account. `club.NewInvoice`, `NewOrderForInvoice`, `NewBankRow` and `NewVippsRow` take amounts in integer øre. Use synthetic data only, never real members or account numbers.

### Vue component tests

```bash
just test-vue
```

Component tests use Vitest. Test files live alongside the components they test (e.g. `MyComponent.test.ts`).

### End-to-end tests

```bash
just test-e2e
```

Playwright tests run against the full stack. Install browsers first:

```bash
npx playwright install
```

On NixOS, where the downloaded browsers do not run, point Playwright at an installed Chrome or Chromium instead: `PLAYWRIGHT_CHROMIUM_PATH=$(readlink -f "$(command -v google-chrome-stable)") just test-e2e`.

Specs that need the database, Mailpit or the rate limiter (for example `e2e/magic-link-login.spec.ts`) use the helpers in `frontend/e2e/support/stack.ts`. These run `psql` through `docker exec` on the compose Postgres container and read mail from Mailpit's API, so they need no extra npm dependency. They need `just up` running (API on :8080, Vite on :5173, Postgres, Redis, Mailpit). Override the defaults with environment variables:

| Variable | Default | Purpose |
|---|---|---|
| `E2E_DB_CONTAINER` | `deploy-db-1` | Postgres container to `docker exec` into |
| `E2E_DB_NAME` | `brygge` | Database the API under test uses |
| `E2E_DB_USER` | `brygge` | Role `psql` connects as |
| `E2E_CLUB_SLUG` | `brygge` | The API's `CLUB_SLUG` |
| `MAILPIT_URL` | `http://localhost:8025` | Mailpit API. A spec that needs mail is skipped when Mailpit is down |

The helpers write to the database, so they refuse to run unless the stack is local: `DOCKER_HOST` unset or `unix://`, `docker context show` is `default`, and `BASE_URL` and `MAILPIT_URL` point at localhost. They create their own users with random `@example.test` addresses and deactivate them when the file finishes. A run also deactivates `e2e-%@example.test` users more than an hour old that an interrupted run left behind. Users are never deleted, because `audit_log` rows reference them. Login tokens are stored only as SHA-256 hashes, so a spec writes the `magic_links` row itself for a token it generated.

The auth routes are limited to 5 requests a minute per IP, and locally every request reaches the API from the Vite proxy. The API treats the proxy as a trusted proxy (`TRUSTED_PROXY_CIDRS`). For a native `go run` that is the loopback default. Under `just up` the API's peer is the docker bridge gateway, so `deploy/docker-compose.dev.yml` sets `127.0.0.0/8,::1/128,172.16.0.0/12`. `isolateRateLimit(context, workerIndex)` gives each browser context its own `X-Forwarded-For` address from 198.18.0.0/15, so each test gets its own budget and the production limits stay unchanged. The addresses are unique per worker and test within a run, offset by a per-run salt (`E2E_RUN_SALT`, set in `playwright.config.ts`). Before the first test, each worker checks that the API honours the header: it spends one address's budget, with empty tokens that write nothing, and fails with a clear message if a second address is then refused.

### CI

GitHub Actions runs the Go and Vue tests on every push and pull request to `main`. The Playwright specs are not in CI; run them locally. The CI pipeline uses the Nix flake for linting and `nix flake check` for flake integrity. Go tests run with real PostgreSQL and Redis service containers. The Postgres data lives on tmpfs with durability turned off. The jobs run in parallel; `build` does not wait for the test jobs.

---

## 7. Database migrations

Brygge uses [golang-migrate](https://github.com/golang-migrate/migrate) with plain SQL files.

### Creating a new migration

```bash
migrate create -ext sql -dir backend/migrations -seq <descriptive_name>
```

This creates two files:

- `NNNNNN_descriptive_name.up.sql` -- the forward migration
- `NNNNNN_descriptive_name.down.sql` -- the rollback

Write your SQL in the up file. Always write a corresponding down migration that reverses the change.

### Applying migrations

```bash
just migrate
```

### Updating generated Go code

After changing queries or schema:

```bash
just generate
```

This runs `sqlc generate` to regenerate type-safe Go code from your SQL queries. The generated code in `backend/gen/` is committed to the repository so that contributors without sqlc installed can still build the project.

### Migration best practices

- Each migration should be a single logical change.
- The schema starts from a consolidated baseline (`000001_init`). Give a new migration the next free number after the highest file in `backend/migrations/`.
- Never modify an existing migration that has been merged to `main`. Create a new migration instead.
- Test both up and down migrations locally.
- Avoid destructive changes (dropping columns, renaming tables) without a multi-step migration plan.
- Run `just migrate-check` before you push. It applies every migration to an empty database. CI does not lint migrations.

---

## 8. Submitting pull requests

### Branch naming

Use a prefix that describes the type of change:

| Prefix      | Use for                                  |
|-------------|------------------------------------------|
| `feat/`     | New features                             |
| `fix/`      | Bug fixes                                |
| `refactor/` | Code restructuring without behavior change |
| `docs/`     | Documentation only                       |
| `chore/`    | Build, CI, dependency updates            |

Examples: `feat/booking-calendar`, `fix/vipps-callback-timeout`, `docs/setup-guide`.

### Commit messages

Write clear, concise commit messages. Use imperative mood ("add", "fix", "update", not "added", "fixed", "updated").

```
feat: add guest slip booking availability check

The availability endpoint now returns conflicting bookings
so the frontend can show which dates are taken.
```

Keep the first line under 72 characters. Add a blank line and further explanation in the body if the change warrants it.

### CI checks

All of the following must pass before a PR can be merged:

- `lint` -- golangci-lint and ESLint
- `test-go` -- Go tests with real database
- `test-vue` -- Vitest component tests
- `security-go`, `vuln-go`, `audit-npm` -- gosec, govulncheck and `npm audit --audit-level=high`
- `api-types` -- the committed TypeScript types match the generated OpenAPI spec
- `build` -- Full production build (frontend + Go binary with embedded dist)
- `docs` -- `scripts/check-docs.sh`
- `nix-check` -- `nix flake check`

`scan-trivy` also runs, but its failures do not block a merge.

If a check fails, look at the CI output, fix the issue locally, and push again.

### Review process

- Keep PRs focused on a single concern.
- Include a brief description of what changed and why.
- If the PR includes a migration, note it explicitly so reviewers can inspect the SQL.
- Screenshots or recordings are appreciated for UI changes.
