# LENA — Deployment Guide

## 1. Runtime

- **Go monolith**: single binary compiled from `cmd/lena/main.go`.
- **PostgreSQL 18** via `pgvector/pgvector` (recipe embeddings).
- **Caddy 2** reverse proxy. In the lenaskitchen.app production deployment
  it is an internal HTTP upstream behind the VPS-wide AdamsPNW Caddy; no
  LENA container publishes a host port.
- Optional workers: **Ollama** (AI assistant + OCR parsing + embeddings)
  and the **ocr** sidecar (pdf2image + tesseract). They are excluded from
  the small production launch.

`docker-compose.yml` plus the production overlay is the source of truth;
this document describes its contract rather than copying it, so the two
can't drift.

## 2. Compose topology

`docker-compose.yml` is the base local/development topology. The production
launch shape is:

```bash
docker compose -p lena2 --env-file .env \
  -f docker-compose.yml \
  -f docker-compose.prod.yml \
  -f docker-compose.apple.yml up -d
```

Service map after the production overlay:

| Service | Role | Production host ports | Restart |
|---|---|---|---|
| `db` | pgvector Postgres 18 | none | `unless-stopped` |
| `db-migrate` | one-shot golang-migrate `up` | none | one-shot |
| `db-grant` | one-shot: `ALTER ROLE lena_app` password | none | one-shot |
| `db-seed` | one-shot: optional reference data (`--profile seed`) | none | one-shot |
| `api` | Go monolith, prebuilt GHCR image | none | `unless-stopped` |
| `web` | Next.js client, prebuilt GHCR image | none | `unless-stopped` |
| `caddy` | internal application upstream | none | `unless-stopped` |

**No LENA container publishes a host port in production.** The VPS-wide
AdamsPNW Caddy owns public ports 80/443, TLS, host routing, and the outer
edge controls. Only `lena2-caddy` joins the dedicated external `lena2-edge`
network. The debug overlay (`docker-compose.debug.yml`) re-adds loopback-only
forwards for api `8080`, web `3000`, db `5432` — never run it in production
(see below).

Production traffic flow:

```text
internet
  -> adams-caddy (public TLS edge)
    -> lena2-caddy:80 on lena2-edge
      -> web:3000 / api:8080 on the internal app network
        -> postgres on the internal default network
```

**Networks are segmented.** `lena2-edge` contains only the central AdamsPNW
Caddy and `lena2-caddy`; `app` carries caddy -> api/web; `default` carries
api -> db. The api is the only long-running service bridged between `app`
and `default` — web and caddy cannot reach the database, and api/web/db are
not visible to sibling applications on `lena2-edge`.

Third-party images are digest-pinned (`pgvector:0.8.7-pg18@sha256:...`,
`migrate:v4.20.1@sha256:...`, `caddy:2.11.9-alpine@sha256:...`). Production
api/web references must be immutable GHCR commit-sha tags or digests —
never `latest` — and nothing builds on the VPS.

Starting production resource envelope:

| Service | Memory cap | CPU cap | PIDs cap |
|---|---:|---:|---:|
| Postgres | 512 MiB | 0.50 | — |
| Go API | 384 MiB | 0.75 | 256 |
| Next.js web | 256 MiB | 0.50 | 256 |
| internal Caddy | 64 MiB | 0.25 | — |
| **Total** | **~1.2 GiB** | **2.0 CPU** | — |

These caps are the starting rehearsal envelope, not final operational truth;
Phase 6 validates them with `docker stats` under load.

**Containers are locked down.** `no-new-privileges`, `cap_drop: ALL`
(caddy re-adds only `NET_BIND_SERVICE` to bind :80), read-only root
filesystems with `tmpfs /tmp`, non-root users, and bounded json-file logs.
Caddy keeps writable `/data` and `/config` volumes despite its read-only
root.

**Runtime images are shell-less.** The api runs on
`gcr.io/distroless/static-debian12:nonroot` and web on
`gcr.io/distroless/nodejs24-debian13:nonroot`. The api healthcheck can't
shell out, so the binary self-probes: `lena -healthcheck` hits `/ready`
(database-verified), not just `/health` (process liveness). Dockerfiles put
the production target last, and CI explicitly selects `runtime`/`runner`;
an untargeted or mistargeted build can no longer silently produce a debug
image.

The static production contract is verified locally and in CI by:

```bash
bash scripts/validate-production-compose.sh
```

It renders the base and Apple secret variants, rejects host ports, optional
services, mutable images, missing resource caps, broad trusted proxies,
inherited edge IPAM, disabled-feature drift, and hardening regressions, and
runs `caddy validate` against `deploy/caddy/Caddyfile.production`.

## 3. Boot order

```
db (healthy) → db-migrate → db-grant → api (ready) → caddy
                                          ↑
                                         web
```

- **`db-migrate`** runs all `migrations/*.up.sql` as the **POSTGRES_USER
  superuser role** (`postgres://${POSTGRES_USER}:${POSTGRES_PASSWORD}`).
  Migrations create schemas, extensions, roles, and DDL — they need a
  DDL-capable role, which is why the connection string is the superuser
  and not `lena_app`.
- **`db-grant`** runs immediately after migrations and executes
  `ALTER ROLE lena_app WITH PASSWORD …` so the application role's
  password comes from `.env` rather than being baked into a migration.
  The password is passed through a `psql -v` variable (`:'pw'` quoting),
  so special characters can't break the statement.
- **`db-seed`** (optional, `--profile seed`) applies
  `migrations/seed/*.sql` once each, tracked in `public.schema_seed`.
  The api does **not** wait on it — the schema stands alone without
  reference data.
- **`api`** waits on `db-migrate` *and* `db-grant` completing
  successfully, then runs `LENA_DATABASE_URL` as `lena_app`.

## 4. Caddy / TLS

There are two Caddy configurations with different jobs:

- `Caddyfile` — the base local/development edge. It may publish ports and
  can terminate TLS directly when `CADDY_ADDR` is a hostname.
- `deploy/caddy/Caddyfile.production` — the lenaskitchen.app internal
  upstream behind the VPS-wide AdamsPNW Caddy. It listens only on plain
  HTTP `:80` inside Docker networks and never publishes host ports.

Content-Security-Policy is owned by `clients/web/proxy.ts`, which issues a
per-request nonce. Neither Caddyfile sets a static CSP because that would
shadow or conflict with the web tier. Both configurations do set the other
security headers (X-Frame-Options, Referrer-Policy, X-Content-Type-Options,
Permissions-Policy, HSTS).

Routing is deliberately narrower than `/auth/*`: the API owns `/graphql`,
`/health`, `/auth/session*`, `/auth/identities`, and `/auth/link`; provider
callback pages such as `/auth/apple/callback` belong to the Next.js client.
Everything else proxies to web.

### Base/development TLS

`CADDY_ADDR` selects local HTTP vs direct TLS:

| Value | Result |
|---|---|
| `:80` (default) | Local HTTP only. |
| `example.com` | Caddy provisions a Let's Encrypt cert, serves HTTPS on 443 (+HTTP/3 over UDP), and redirects :80 -> https. DNS must already resolve to the host and ports 80+443 must be internet-reachable for the ACME challenge. |

Never set `CADDY_ADDR=:443` alone — a bare port has no hostname for the
certificate, so TLS is dead and nothing is served.

### Production double-proxy chain

For lenaskitchen.app the outer AdamsPNW Caddy terminates TLS and forwards
HTTP to `lena2-caddy:80`. The inner LENA Caddy does not perform ACME and
must not be given a public hostname.

The inner proxy trusts forwarding headers only from the exact outer proxy
address:

```caddy
servers {
    trusted_proxies static {$LENA_OUTER_PROXY_CIDRS}
    trusted_proxies_strict
}
```

`LENA_OUTER_PROXY_CIDRS` is derived from `LENA_EDGE_OUTER_PROXY_IP` and is
an exact `/32`, never `private_ranges` or a subnet. Strict right-to-left
processing matters: if a visitor supplies a spoofed left-most
`X-Forwarded-For` entry, the outer-observed visitor address remains the
rate-limit identity instead of the attacker-controlled value.

The API trusts exactly two proxy hops:

```text
<inner lena2-caddy app-network IP>/32,
<outer adams-caddy lena2-edge IP>/32
```

The production overlay derives that value from `LENA_APP_CADDY_IP` and
`LENA_EDGE_OUTER_PROXY_IP`; do not set `LENA_TRUSTED_PROXY_CIDRS` manually
for this deployment. Keep the subnet, fixed IPs, AdamsPNW edge config, and
these variables in agreement.

Because the inner listener is plain HTTP by design, the production
Caddyfile explicitly sets `X-Forwarded-Proto: https` on API upstream
requests. Otherwise secure-cookie and redirect logic could mistake the
internal hop for the public scheme.

Upload/import endpoints are disabled in this deployment, so the inner
proxy also applies a 1 MB request-body cap. The outer edge applies its own
coarse cap as flood absorption; this is the application boundary.

## 5. Optional overlays

| Overlay | Adds | Invocation |
|---|---|---|
| `docker-compose.prod.yml` | production image pins, internal edge, network isolation, feature posture, and resource caps | required for lenaskitchen.app; see §§2, 7 |
| `docker-compose.import.yml` | `ocr` sidecar + `ollama` + `ollama-pull` under `--profile import`; `ollama` alone under `--profile ai` | `LENA_RECIPE_SCAN_IMPORT_ENABLED=true LENA_NUTRITION_OCR_ENABLED=true docker compose -f docker-compose.yml -f docker-compose.import.yml --profile import up -d` |
| `docker-compose.gpu.yml` | NVIDIA device reservation for ollama | append `-f docker-compose.gpu.yml` to the import/ai invocation |
| `docker-compose.debug.yml` | debug images (shell + curl), loopback port forwards | see below |
| `docker-compose.logging.yml` | Seq/GELF centralized logging (loopback-only) | `-f docker-compose.logging.yml` |
| `docker-compose.telemetry.yml` | Jaeger/OTLP tracing | `-f docker-compose.telemetry.yml` |
| `docker-compose.apple.yml` | read-only Docker secret mount for the Apple `.p8` key | `LENA_APPLE_PRIVATE_KEY_SOURCE=/secure/path/AuthKey_<id>.p8` + `-f docker-compose.apple.yml` |
| `docker-compose.e2e.yml` | Playwright test stack + local OIDC issuer | CI only |
| `docker-compose.sonarqube.yml` | local SonarQube on `127.0.0.1:9000` | analysis only |

**Ollama is CPU-only by default** so `--profile import`/`--profile ai`
work on any host. GPU acceleration requires an NVIDIA card plus the
Container Toolkit; layer `docker-compose.gpu.yml` (compose cannot
env-toggle a `deploy.reservations` block, so it lives in its own file).
The `ollama-pull` one-shot pre-pulls both `LENA_OLLAMA_MODEL` and
`LENA_AI_EMBED_MODEL` against the bundled instance.

**Upload/OCR mutations are fail-closed.** Starting the `import` profile
only starts the workers; the API still rejects `submitRecipeScan` and
`submitItemNutritionPhoto` with `UNAVAILABLE` unless
`LENA_RECIPE_SCAN_IMPORT_ENABLED=true` and/or
`LENA_NUTRITION_OCR_ENABLED=true` are explicitly set. Recipe-scan import
requires both `LENA_OCR_SERVICE_URL` and `LENA_OLLAMA_URL`; nutrition OCR
requires `LENA_OCR_SERVICE_URL`. The `ai` profile by itself never enables
image upload or OCR processing.

**Debug overlay (local only):**

```powershell
docker compose -f docker-compose.yml -f docker-compose.debug.yml `
  -f docker-compose.import.yml -f docker-compose.logging.yml `
  -f docker-compose.telemetry.yml --profile import up -d --build
```

It swaps api/web to alpine `debug` targets (shell + curl), lifts
`read_only`, and adds loopback port forwards. Those direct ports bypass
the edge proxy's XFF handling — never run it in production.

## 6. Required Environment Variables

Copy `.env.example` to `.env` and fill in:

```env
POSTGRES_USER=lena
POSTGRES_PASSWORD=<strong-superuser-password>   # db + db-migrate + db-grant
POSTGRES_DB=lena
LENA_DB_PASSWORD=<strong-app-password>          # lena_app role, set by db-grant

LENA_GOOGLE_CLIENT_ID=<client-id>.apps.googleusercontent.com
LENA_AUTH_AUDIENCES=<same client-id>
NEXT_PUBLIC_GOOGLE_CLIENT_ID=<same client-id>   # REQUIRED — baked into the
                                              # web build; missing = no
                                              # Google sign-in button
```

### Google + Apple-only production sign-in

`lenaskitchen.app` uses Google and Apple only. Start from
`.env.production.example`; it captures the production variable shape and
leaves Discord, Microsoft, and Facebook empty. Empty public client IDs mean
those buttons never render, and empty server credentials mean those verifier
endpoints stay unregistered.

Configure the provider portals with these exact production values:

- **Google Cloud console:** authorized JavaScript origin
  `https://lenaskitchen.app`. The same Google client ID is used for
  `LENA_GOOGLE_CLIENT_ID`, `LENA_AUTH_AUDIENCES`, and
  `NEXT_PUBLIC_GOOGLE_CLIENT_ID`.
- **Apple Developer console:** the Sign in with Apple **Services ID** is
  `LENA_APPLE_CLIENT_ID`/`NEXT_PUBLIC_APPLE_CLIENT_ID`; its return URL must
  be exactly `https://lenaskitchen.app/auth/apple/callback`, which is also
  `LENA_APPLE_REDIRECT_URI` and `NEXT_PUBLIC_APPLE_REDIRECT_URI`. The
  identifier must be a Services ID, not the app/bundle ID. Enable Sign in
  with Apple on the primary App ID, group the Services ID to that primary,
  register domain `lenaskitchen.app`, and save the full configuration. If
  Apple answers `invalid_client` while the browser is sending the exact
  Services ID, that chain is incomplete or still propagating; the `.p8`,
  Team ID, and Key ID are not used until after Apple returns an
  authorization code.

Apple's `.p8` private key is never committed, logged, or copied into the API
image. Put it on the host outside the checkout and mount it with the
optional overlay:

```bash
LENA_APPLE_PRIVATE_KEY_SOURCE=/secure/path/AuthKey_<key-id>.p8 \
  docker compose -p lena2 --env-file .env \
    -f docker-compose.yml -f docker-compose.prod.yml -f docker-compose.apple.yml \
    up -d
```

The overlay exposes it read-only at `/run/secrets/apple_signin_p8`; only
that path appears in `LENA_APPLE_PRIVATE_KEY_FILE`. Compose ignores secret
`uid`/`gid`/`mode` outside Swarm, so ownership must be set on the host file;
for the distroless production API user use `root:65532` with mode `0440` or a
stricter equivalent. In production the API
fails startup when a configured Apple key cannot be loaded, and incomplete
Apple web configuration fails validation. The published web image is also
fail-closed: CI refuses to publish it unless both
`NEXT_PUBLIC_GOOGLE_CLIENT_ID` and `NEXT_PUBLIC_APPLE_CLIENT_ID` repository
variables are set. `NEXT_PUBLIC_APPLE_REDIRECT_URI` may be set as a
repository variable for explicitness; when omitted the browser uses the
same-origin `/auth/apple/callback` URL.

Recommended/optional additions:

```env
# Base/development direct-edge TLS only — a real hostname, not :443 (see
# §4). The production overlay forces the inner Caddy to :80 because the
# outer AdamsPNW Caddy owns TLS for lenaskitchen.app.
CADDY_ADDR=example.com

# Production validation is fail-closed. In this mode the API refuses to
# boot without a strong session secret, explicit trusted proxy CIDRs, HTTPS
# CORS origins, and real (non-placeholder) OAuth issuer/audience/client IDs.
LENA_ENV=production
LENA_CORS_ALLOWED_ORIGINS=https://example.com

# Long-lived sessions (rotating refresh tokens); required when
# LENA_ENV=production, optional in development.
LENA_SESSION_SECRET=<openssl rand -hex 32>

# Server-side image upload/OCR processing. Omit or leave false for small
# production deployments; the mutations return UNAVAILABLE and the web
# upload affordance hides itself through recipeScanImportAvailable.
LENA_RECIPE_SCAN_IMPORT_ENABLED=false
LENA_NUTRITION_OCR_ENABLED=false
LENA_OCR_SERVICE_URL=

# Extra sign-in providers — each is disabled until its id+secret are set.
# lenaskitchen.app leaves Discord/Microsoft/Facebook empty; see the Google +
# Apple-only production sign-in subsection above for the launch shape.
# LENA_DISCORD_CLIENT_ID= / LENA_DISCORD_CLIENT_SECRET=
# LENA_MICROSOFT_CLIENT_ID= / LENA_MICROSOFT_CLIENT_SECRET= (+ LENA_MICROSOFT_TENANT=consumers)
# LENA_FACEBOOK_CLIENT_ID= / LENA_FACEBOOK_CLIENT_SECRET=
# LENA_APPLE_CLIENT_ID=<Services ID>
# LENA_APPLE_TEAM_ID=<team id>
# LENA_APPLE_KEY_ID=<key id>
# LENA_APPLE_PRIVATE_KEY_FILE=/run/secrets/apple_signin_p8
# LENA_APPLE_REDIRECT_URI=https://lenaskitchen.app/auth/apple/callback
# LENA_APPLE_BUNDLE_ID=<iOS bundle id — trusts native tokens>
# Matching *_REDIRECT_URI values must be registered in each provider portal,
# and LENA_*_MOBILE_REDIRECT_URI=lena://oauth/<provider> is the app's
# deep-link sign-in flow (Apple is native — no mobile URI needed).

# AI assistant + semantic recipe search — each disabled until set.
# The `ai` compose profile starts a bundled Ollama and pre-pulls both models.
LENA_AI_PROVIDER=ollama          # or mock for deterministic e2e
LENA_OLLAMA_URL=http://ollama:11434
LENA_OLLAMA_MODEL=qwen2.5:7b-instruct  # also feeds OCR; chat default when AI_MODEL empty
LENA_AI_MODEL=                         # optional chat-model override
LENA_AI_EMBED_MODEL=nomic-embed-text   # must emit 768-dim vectors

# Security knobs (defaults shown); see .env.example for the full list.
# Base topology only: MUST equal the base Caddy pinned IP. The production
# overlay derives the two-hop value from LENA_APP_CADDY_IP and
# LENA_EDGE_OUTER_PROXY_IP instead.
LENA_TRUSTED_PROXY_CIDRS=172.31.0.10/32
LENA_AUTH_CODE_EXCHANGE_RATE_LIMIT_PER_MINUTE=60  # global bucket on /auth/session/:provider
LENA_GRAPHQL_DISABLE_INTROSPECTION=false       # introspection is admin-only either way

# Mobile push notifications — default provider is `log` (writes the rendered
# payload to the server log; the outbox still drains, useful for dev/e2e).
# `fcm` requires a Firebase service-account JSON, mounted as a secret.
LENA_PUSH_PROVIDER=log
LENA_PUSH_POLL_INTERVAL=5s
LENA_PUSH_MAX_ATTEMPTS=5
# LENA_FCM_CREDENTIALS_FILE=/run/secrets/fcm-service-account.json

# Shopping-link provider (Instacart Developer Platform). Empty key disables
# the feature — `shopperProviders` returns [] and clients hide the action.
LENA_INSTACART_API_KEY=
LENA_INSTACART_BASE_URL=https://connect.dev.instacart.tools  # dev server; swap for prod
LENA_INSTACART_TIMEOUT=10s
```

## 7. Build & Run

### Local/development

```bash
cp .env.example .env
# edit .env with real values
docker compose up -d --build
```

The GraphQL endpoint is available at `http://localhost/graphql`
(`https://<domain>/graphql` when the base Caddy `CADDY_ADDR` is a domain).

### lenaskitchen.app production shape

One-time network setup on the VPS (the subnet must match the fixed
production addresses in `.env`):

```bash
docker network create --subnet 192.168.48.0/24 lena2-edge
```

Deploy with prebuilt immutable images — never build on the VPS:

```bash
cp .env.production.example .env
# edit .env: passwords, session secret, provider values, exact GHCR image
# commit tags/digests, fixed proxy addresses, and the host path to the Apple .p8
docker compose -p lena2 --env-file .env \
  -f docker-compose.yml -f docker-compose.prod.yml -f docker-compose.apple.yml \
  up -d
```

Before the central AdamsPNW route exists, smoke the internal edge from a
throwaway container attached only to `lena2-edge`:

```bash
docker run --rm --network lena2-edge curlimages/curl -fsS http://lena2-caddy/health
```

Reference seed data (catalog categories, nutrient types, wine regions) is
opt-in and runs once — tracked in `public.schema_seed`. Use the same compose
file set when seeding production:

```bash
docker compose -p lena2 --env-file .env \
  -f docker-compose.yml -f docker-compose.prod.yml -f docker-compose.apple.yml \
  --profile seed up db-seed
```

The first VPS launch must follow `docs/production-rehearsal.md`: it pins the
exact rehearsal image digests, verifies network isolation and runtime state,
measures the resource envelope, and proves backup behavior under concurrent
availability probes before launch sign-off.

### Deploying an update

The update ordering is **checkout first, pins second, images third** —
reversing any pair of these is how a deploy half-applies while every
container stays healthy on the old release:

```bash
cd /opt/lena2/app

# 1. Checkout first — migrations and compose definitions come from the
#    work tree, so everything downstream is meaningless while it is stale.
#    (One-time, if `git pull` complains about missing tracking information:
#    git branch --set-upstream-to=origin/main main)
git fetch origin && git merge --ff-only origin/main

# 2. Pins second — point .env at the exact immutable images for this
#    release before touching any container.
$EDITOR .env   # LENA_API_IMAGE / LENA_WEB_IMAGE commit tags or digests

# 3. Images third — pull, recreate, and re-run the one-shot migration
#    containers. A plain `up -d` does NOT re-run db-migrate when it
#    already exited, so force it whenever the release ships migrations:
docker compose -p lena2 --env-file .env   -f docker-compose.yml -f docker-compose.prod.yml -f docker-compose.apple.yml pull
docker compose -p lena2 --env-file .env   -f docker-compose.yml -f docker-compose.prod.yml -f docker-compose.apple.yml   up -d --force-recreate db-migrate db-grant
docker compose -p lena2 --env-file .env   -f docker-compose.yml -f docker-compose.prod.yml -f docker-compose.apple.yml up -d
```

Then verify — the script checks deploy correctness (checkout matches
`origin/main`, `.env` pins match the running containers, image provenance
matches the checkout commit, migrations are applied) on top of runtime
health. A half-applied deploy fails loudly with the specific cause:

```bash
bash scripts/vps-verify-production.sh
```

Centralized Seq/GELF logging is opt-in and binds to loopback only. It is not
part of the initial 2 GiB production envelope:

```bash
export SEQ_FIRSTRUN_ADMINPASSWORDHASH=<salted-hash>
docker compose -f docker-compose.yml -f docker-compose.logging.yml up -d
```

## 8. Local Development (no Docker)

```bash
# Start Postgres locally, create the lena database and lena_app role.
migrate -path ./migrations -database "postgres://lena_app:password@localhost:5432/lena?sslmode=disable" up
go run ./cmd/lena
```

See `docs/migration-runbook.md` for migration and seeding details.

## 9. Backup, restore, and rollback

Production backups are encrypted custom-format `pg_dump` artifacts. The VPS
stores only ciphertext and the age public key; the private key stays offline.
Plaintext dump data is streamed through memory rather than written to the
host filesystem.

```bash
LENA_COMPOSE_PROJECT=lena2 \
LENA_BACKUP_PUBLIC_KEY_FILE=/opt/lena2/backup-public-key.txt \
LENA_BACKUP_DIR=/opt/lena2/backups \
  bash scripts/backup-db.sh
```

Every production deployment or rollback requires a successful pre-change
backup. Restore drills are mandatory. They always target an isolated scratch
Postgres container/volume, never the live database:

```bash
LENA_BACKUP_PRIVATE_KEY_FILE=/secure/offline/path/lena2-backup-key.txt \
  bash scripts/restore-db.sh /opt/lena2/backups/lena2-YYYYMMDD-HHMMSS.dump.age
```

Retention keeps the newest artifact for the 7 most recent backup dates and
the newest artifact for the 12 most recent backup months. See
`docs/backup-restore.md` for key generation, copy-pasteable commands,
retention, off-site copies, exact rollback image pinning, and the database
promotion warning.

## 10. Health & Monitoring

- `/health` — process liveness (fast, no dependencies).
- `/ready` — readiness; verifies the database link. The compose
  healthcheck runs `lena -healthcheck` which probes this.
- Logs are structured JSON to stdout; the default `json-file` driver
  rotates at 10 MiB × 3. Centralized logging via
  `docker-compose.logging.yml` ships to Seq over GELF (loopback-only
  endpoint, daemon-side — unaffected by compose network segmentation).

## 11. Scaling

The monolith is stateless (sessions and idempotency records live in
Postgres); run multiple `api` replicas behind a load balancer if needed.
Postgres is the single source of truth. If you scale the api, keep
X-Forwarded-For trust scoped to the exact proxy addresses.
