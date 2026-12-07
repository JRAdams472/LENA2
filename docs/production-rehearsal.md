# LENA - Production Rehearsal Runbook

This runbook is the Phase 6 rehearsal for `lenaskitchen.app`. It deploys the
real production compose shape on the VPS using prebuilt GHCR images, proves
migrations and seed data, checks network isolation and feature posture,
measures the resource envelope, and verifies backup behavior while the site
remains available.

It is deliberately manual. The owner executes the VPS commands; nothing is
deployed from a development workstation and nothing is compiled on the VPS.

## 1. Rehearsal artifacts

The first rehearsal uses the images published from `main` commit `8844acf`:

| Image | Immutable production reference |
|---|---|
| API | `ghcr.io/jradams472/lena2-api@sha256:a21a3de26932e9e402b539f12be8756402dac83e2fb656a97569552a54a09c9b` |
| Web | `ghcr.io/jradams472/lena2-web@sha256:b7526f38c5174ebba411ac8a65ca59d446bef0c37eea89eb0fb4a614320d8851` |

The same images also carry the immutable commit tag `8844acf`. Prefer the
full digest references above for the rehearsal. Never use `latest`.

## 2. Safety rules

- Do not run `docker build` or compose with `--build` on the VPS.
- Do not publish any LENA host port. Only AdamsPNW Caddy owns public 80/443.
- Do not paste real secrets into chat, tickets, shell history, or the repo.
- Do not put the age private key on the VPS. Only the age public key belongs
  there.
- Do not run `docker compose down -v` or remove `lena2_pg_data` unless the
  explicit intent is to destroy the database volume.
- Take a successful encrypted backup before every future image/config change.
  For the first empty-database deployment there is no user data to preserve,
  but the backup/restore machinery is still rehearsed before launch.


## 3. Preconditions

Before starting on the VPS, confirm these are already true:

- AdamsPNW central-edge onboarding is deployed and both Phase 5 verification
  suites pass.
- `lena2-edge` exists with subnet `192.168.48.0/24`, and AdamsPNW Caddy is at
  `192.168.48.2`.
- `lenaskitchen.app`, `www.lenaskitchen.app`, and `api.lenaskitchen.app`
  resolve to the VPS.
- Docker Compose is available in the same privilege context used below. If
  GHCR authentication is required, sign in with `sudo docker login ghcr.io`
  because these commands intentionally use `sudo docker`.

## 4. Required operator inputs

Prepare these values outside the repository before editing `.env`:

- two independent strong PostgreSQL passwords;
- `LENA_SESSION_SECRET` generated with `openssl rand -base64 48`;
- the Google web client ID;
- the Apple Services ID, Team ID, Key ID, and downloaded `.p8` file;
- the age backup public key on the VPS;
- the age backup private key stored offline for the restore drill.

Apple portal values must match Phase 2 exactly:

```text
Services ID: app.lenaskitchen.auth
Domain: lenaskitchen.app
Return URL: https://lenaskitchen.app/auth/apple/callback
```

The Services ID must have Sign in with Apple enabled and be grouped to a
primary App ID that also has the capability enabled. Authorization-stage
`invalid_client` means Apple does not recognize that chain (or a newly saved
configuration has not propagated); it is not a `.p8`/Team ID/Key ID failure.
The web flow deliberately uses Apple's required `form_post` response mode
for the requested email/name scopes; LENA's web proxy converts that form
post back into a fragment-only browser callback.

Google's authorized JavaScript origin must be exactly:

```text
https://lenaskitchen.app
```

## 5. One-time VPS layout

Use the repository-authentication method already configured for the VPS.
Example layout:

```bash
sudo install -d -m 0755 /opt/lena2 /opt/lena2/backups
sudo chown -R "$USER:$USER" /opt/lena2
git clone git@github.com:JRAdams472/LENA2.git /opt/lena2/app
cd /opt/lena2/app
```

For proof-before-merge, check out the exact Phase 6 PR head rather than the
moving branch name. The command in the review request supplies the concrete
SHA:

```bash
git fetch origin LEN-190-p6-production-rehearsal
git checkout <phase-6-pr-head-sha>
```

A detached-HEAD warning is expected. Record the pre-existing state if a LENA
checkout already exists:

```bash
git rev-parse HEAD | tee "$HOME/lena2-rehearsal-rollback-sha"
git status --short
```

## 6. Configure production secrets

```bash
cd /opt/lena2/app
cp .env.production.example .env
chmod 600 .env
```

Edit `.env` with a local editor. At minimum:

```env
POSTGRES_USER=lena
POSTGRES_PASSWORD=<strong-superuser-password>
POSTGRES_DB=lena
LENA_DB_PASSWORD=<strong-app-password>

LENA_ENV=production
LENA_SESSION_SECRET=<openssl rand -base64 48>
LENA_CORS_ALLOWED_ORIGINS=https://lenaskitchen.app
LENA_REQUIRE_MEMBER_APPROVAL=true
# Optional but recommended once the owner email is chosen:
# LENA_ADMIN_EMAILS=https://accounts.google.com:<owner-email>
# LENA_PROTECTED_EMAILS=https://accounts.google.com:<owner-email>

LENA_API_IMAGE=ghcr.io/jradams472/lena2-api@sha256:a21a3de26932e9e402b539f12be8756402dac83e2fb656a97569552a54a09c9b
LENA_WEB_IMAGE=ghcr.io/jradams472/lena2-web@sha256:b7526f38c5174ebba411ac8a65ca59d446bef0c37eea89eb0fb4a614320d8851

LENA_EDGE_OUTER_PROXY_IP=192.168.48.2
LENA_EDGE_CADDY_IP=192.168.48.10
LENA_APP_CADDY_IP=172.31.1.10
LENA_APP_SUBNET=172.31.1.0/24

LENA_GOOGLE_CLIENT_ID=<google-client-id>.apps.googleusercontent.com
LENA_AUTH_ISSUERS=https://accounts.google.com
LENA_AUTH_AUDIENCES=<same-google-client-id>
NEXT_PUBLIC_GOOGLE_CLIENT_ID=<same-google-client-id>

LENA_APPLE_CLIENT_ID=app.lenaskitchen.auth
LENA_APPLE_REDIRECT_URI=https://lenaskitchen.app/auth/apple/callback
LENA_APPLE_TEAM_ID=<apple-team-id>
LENA_APPLE_KEY_ID=<apple-key-id>
LENA_APPLE_PRIVATE_KEY_FILE=/run/secrets/apple_signin_p8
LENA_APPLE_PRIVATE_KEY_SOURCE=/secure/host/path/AuthKey_<apple-key-id>.p8
NEXT_PUBLIC_APPLE_CLIENT_ID=app.lenaskitchen.auth
NEXT_PUBLIC_APPLE_REDIRECT_URI=https://lenaskitchen.app/auth/apple/callback
```

Keep Discord, Microsoft, Facebook, OCR, Ollama, and server AI values empty
or false exactly as in `.env.production.example`.

The `NEXT_PUBLIC_*` values in the prebuilt web image were baked in by the
GitHub publish workflow. Keeping them correct in `.env` is still useful as a
configuration record and for compose validation, but editing them on the VPS
does not rebuild or alter the already-published web bundle.

Place the Apple `.p8` at the `LENA_APPLE_PRIVATE_KEY_SOURCE` path, outside
the checkout. The file is mounted into the container as a Docker secret; do
not copy it into the repository. Compose ignores secret `uid`/`gid`/`mode`
outside Swarm, so the host file itself must be readable by the production API
user without becoming world-readable:

```bash
sudo chown root:65532 /opt/lena2/secrets/apple-signin.p8
sudo chmod 0440 /opt/lena2/secrets/apple-signin.p8
```

Adjust the path if `LENA_APPLE_PRIVATE_KEY_SOURCE` differs. The numeric group
matches the distroless production API user; the group does not need to exist
as a named host group.

## 7. Prepare backup encryption

Follow `docs/backup-restore.md` to generate the age keypair on an operator
workstation. Put only the public key on the VPS, for example:

```bash
sudo install -m 0644 /dev/null /opt/lena2/backup-public-key.txt
# edit it as root so it contains exactly the age1... public key line
sudo chmod 0644 /opt/lena2/backup-public-key.txt
```

Keep the private key offline. It is needed only for the isolated restore
drill.

## 8. Pull and deploy prebuilt images

If GHCR authentication is required, sign in first with the owner's normal
GitHub credential flow. Do not paste a token into chat.

```bash
cd /opt/lena2/app

sudo docker compose -p lena2 --env-file .env \
  -f docker-compose.yml -f docker-compose.prod.yml -f docker-compose.apple.yml \
  config -q

sudo docker compose -p lena2 --env-file .env \
  -f docker-compose.yml -f docker-compose.prod.yml -f docker-compose.apple.yml \
  pull db db-migrate db-grant api web caddy

sudo docker compose -p lena2 --env-file .env \
  -f docker-compose.yml -f docker-compose.prod.yml -f docker-compose.apple.yml \
  up -d

sudo docker compose -p lena2 --env-file .env \
  -f docker-compose.yml -f docker-compose.prod.yml -f docker-compose.apple.yml \
  ps
```

No `--build` appears in either command. `db-migrate` and `db-grant` should
run once and exit 0; db/api/caddy should become healthy and web should stay
running.

For the first rehearsal, seed the reference data:

```bash
sudo docker compose -p lena2 --env-file .env \
  -f docker-compose.yml -f docker-compose.prod.yml -f docker-compose.apple.yml \
  --profile seed up db-seed
```

Expected: `db-seed` exits 0. It is tracked in `public.schema_seed`, so a
repeat run does not duplicate seed rows.

## 9. Rehearsal verification

Run the LENA production verification suite and save the evidence:

```bash
cd /opt/lena2/app
EXPECT_SEED=1 bash scripts/vps-verify-production.sh \
  | tee "$HOME/lena2-rehearsal-verify.txt"
```

The suite checks container state, exact immutable image references, no host
ports, no optional OCR/AI containers, external listeners, edge/app/default
network membership, fixed proxy IPs, resource caps, disabled-feature env,
internal proxy smoke, public double-proxy smoke, anonymous GraphQL denial,
log rotation, and panic/fatal log absence.

Then verify that the central edge still protects the sibling applications:

```bash
cd /opt/adamspnw/app
./scripts/vps-verify.sh | tee "$HOME/adamspnw-post-lena-verify.txt"
EXPECT_LENA_UPSTREAM=1 ./scripts/vps-verify-lena2-edge.sh \
  | tee "$HOME/lena2-edge-post-deploy-verify.txt"
```

Expected: both suites pass. In the second suite `lena2-caddy` must now be
attached at `192.168.48.10`, and both LENA health checks must be 200.

## 10. Resource measurement

Measure three separate windows so the evidence distinguishes idle overhead,
ordinary browser activity, and backup concurrency.

First, capture the idle baseline soon after the stack is healthy and before
signing in or browsing:

```bash
cd /opt/lena2/app
bash scripts/measure-production-resources.sh 120 5 \
  | tee "$HOME/lena2-rehearsal-resources-idle.txt"
```

Second, capture ordinary activity. Sign in through Google or Apple in a
browser and browse the main member surfaces. Keep that activity going during
the whole measurement window:

```bash
cd /opt/lena2/app
bash scripts/measure-production-resources.sh 300 5 \
  | tee "$HOME/lena2-rehearsal-resources-activity.txt"
```

The third window is backup-concurrent measurement in section 11.

Each report includes configured caps, raw per-container CPU/memory samples,
peak project memory, headroom against the 2 GiB target, host memory totals,
and best-effort cgroup throttling counter deltas. Interpretation:

- peak project memory should remain comfortably below 2048 MiB;
- no service should sit at its memory cap;
- sustained CPU should remain below the configured cap for normal use;
- nonzero throttling is not automatically fatal for brief startup bursts,
  but sustained throttling during ordinary use means the cap or workload
  needs adjustment;
- if caps are changed as a result, update `docker-compose.prod.yml`,
  `scripts/vps-verify-production.sh`, and the deployment guide together.

## 11. Backup-concurrent rehearsal

In the first shell, start a three-minute resource measurement:

```bash
cd /opt/lena2/app
bash scripts/measure-production-resources.sh 180 2 \
  | tee "$HOME/lena2-rehearsal-resources-backup.txt"
```

Immediately open a second shell and run the availability probe plus backup.
The probe intentionally continues after the backup finishes so overlap is
visible in the timestamped evidence:

```bash
cd /opt/lena2/app
{
  for i in $(seq 1 120); do
    code=$(curl -sS -o /dev/null -w '%{http_code}' --max-time 10 https://lenaskitchen.app/health || echo 000)
    echo "$(date -u +%H:%M:%S) health=$code"
    sleep 1
  done
} | tee "$HOME/lena2-backup-concurrent-availability.txt" &
probe_pid=$!

sudo env \
  LENA_COMPOSE_PROJECT=lena2 \
  LENA_BACKUP_PUBLIC_KEY_FILE=/opt/lena2/backup-public-key.txt \
  LENA_BACKUP_DIR=/opt/lena2/backups \
  bash scripts/backup-db.sh | tee "$HOME/lena2-rehearsal-backup.txt"
backup_rc=${PIPESTATUS[0]}
echo "backup_rc=$backup_rc"
wait "$probe_pid"
```

Expected:

- the artifact is written under `/opt/lena2/backups`;
- it starts with the age ciphertext header;
- `backup_rc=0`;
- the availability probe continues to return 200 during and after backup;
- the concurrent resource report shows the backup did not collapse the stack;
- no plaintext dump file appears in the backup directory.

The first rehearsal database is small, so the backup window will be short.
This proves concurrency and operational safety; it is not a large-database
throughput benchmark.

Run retention in dry-run mode as a rehearsal check:

```bash
LENA_BACKUP_DIR=/opt/lena2/backups DRY_RUN=1 \
  bash scripts/prune-backups.sh | tee "$HOME/lena2-rehearsal-prune-dry-run.txt"
```

For the restore drill, either copy the artifact to the operator workstation
and run `restore-db.sh` there without `sudo`, or use a secure temporary copy
of the offline private key on the VPS according to the backup runbook. Never
leave the private key on the VPS. The VPS form is:

```bash
sudo env LENA_BACKUP_PRIVATE_KEY_FILE=/secure/offline/path/lena2-backup-key.txt \
  bash scripts/restore-db.sh /opt/lena2/backups/lena2-<timestamp>.dump.age \
  | tee "$HOME/lena2-rehearsal-restore.txt"
```

If the drill runs on the VPS, remove the temporary private-key copy
immediately afterward and shred/wipe it according to the operator's secret
handling procedure. The live database must not be touched.

## 12. Browser checks

Using a real browser on `https://lenaskitchen.app`:

- sign in with Google; on a fresh zero-admin database this first sign-in
  should bootstrap itself as the admin rather than remaining pending;
- sign in with Apple in a separate browser/profile or after signing out;
  if the approval gate creates a pending non-admin account, use the admin
  approval flow rather than weakening the production gate;
- confirm no Discord, Microsoft, or Facebook buttons appear;
- confirm upload/scan import affordances are hidden;
- open the member assistant surface and record the local-AI capability state:
  Chrome built-in model, WebLLM/WebGPU download availability, or a clear
  unsupported-browser state. If a supported local engine is available, ask one
  small question and confirm it works without any server Ollama container;
- browse core member pages while resource measurement runs.

Do not post screenshots containing private account data. A cropped login
screen or redacted capture is enough for proof.

## 13. Evidence bundle

Keep these files for the proof comment:

```text
$HOME/lena2-rehearsal-verify.txt
$HOME/adamspnw-post-lena-verify.txt
$HOME/lena2-edge-post-deploy-verify.txt
$HOME/lena2-rehearsal-resources-idle.txt
$HOME/lena2-rehearsal-resources-activity.txt
$HOME/lena2-rehearsal-resources-backup.txt
$HOME/lena2-backup-concurrent-availability.txt
$HOME/lena2-rehearsal-backup.txt
$HOME/lena2-rehearsal-prune-dry-run.txt
$HOME/lena2-rehearsal-restore.txt
```

Also collect redacted container state:

```bash
sudo docker compose -p lena2 --env-file .env \
  -f docker-compose.yml -f docker-compose.prod.yml -f docker-compose.apple.yml \
  ps | tee "$HOME/lena2-rehearsal-ps.txt"
```

Do not paste `.env` or raw secret-bearing config anywhere.

## 14. Rollback

Because this is the first LENA deployment, rollback means stopping the LENA
application stack while leaving the database volume intact:

```bash
cd /opt/lena2/app
sudo docker compose -p lena2 --env-file .env \
  -f docker-compose.yml -f docker-compose.prod.yml -f docker-compose.apple.yml \
  down --remove-orphans
```

This returns the public LENA hostnames to the controlled `502` upstream state
without affecting AdamsPNW or deleting `lena2_pg_data`. Do not add `-v`.

For a future image rollback after production data exists, first complete a
backup, restore the previous immutable image references in `.env`, run the
same compose `up -d`, and follow `docs/backup-restore.md` if database
recovery is required. Migrations are forward-only; image rollback after new
migrations requires explicit database compatibility review.

## 15. Acceptance mapping

| Acceptance item | Evidence |
|---|---|
| Production compose deploys prebuilt images | compose `ps`, image refs in verification output |
| Migrations/grants/seed succeed | one-shot exit checks in verification output |
| Health and readiness pass | internal and public health checks |
| Network isolation holds | membership and fixed-IP checks in both verification suites |
| Resource envelope is validated | idle, activity, and backup-concurrent resource reports |
| Logs rotate and stay clean | log-driver and panic/fatal checks |
| Backup works concurrently | availability probe, backup output, concurrent resource report |
| Restore drill works | isolated restore output |
| Disabled server AI/OCR posture holds | env/container checks plus browser checks |
| Central edge and sibling apps stay healthy | AdamsPNW verification output |
