# FDC Catalog Enrichment — Production Rollout Runbook

This is the Phase 6 production runbook for the catalog-enrichment program
(LEN-195). It runs the validated pipeline — import, activate, map, link —
against the production database at `lenaskitchen.app` using only immutable
production artifacts. Every step was rehearsed at production scale and
production resource caps; the rehearsal evidence lives in
`docs/p6rehearsal/report.json` and the phase proof on LEN-202.

Read the per-phase operator runbooks for the deep detail; this document is
the sequenced master runbook:

- `docs/fdc-import-operator.md` — import semantics, conflicts, resume behavior
- `docs/fdc-activation-operator.md` — enrichment, classification, rollback
- `docs/fdc-mapping-operator.md` — ingredient mapping + representatives
- `docs/fdc-linking-operator.md` — product-to-ingredient linking + review queue

## 0. Safety invariants

- **Nothing compiles on the VPS.** The pipeline runs inside the exact
  immutable `lena2-api` image the deployment verified — the operator
  subcommands are embedded in the `lena` binary (`lena ops …`).
- **Nothing user-owned is overwritten.** Enrichment only fills NULL fields
  on canonical rows; classification never deprecates user-created rows;
  linking only writes `ingredient_id IS NULL` rows; household overrides live
  in `userprefs` tables the pipeline never touches. These are structural
  properties with integration test coverage, not conventions.
- **Take an encrypted backup before the pipeline and after each phase.**
  The whole pipeline is designed to be reversible (deactivation + down
  migrations), but backup-first is the operating posture.
- **Production traffic keeps flowing.** The pipeline is additive; the only
  user-visible change during execution is search results improving as
  classification deprecates noise rows. The resource caps below guarantee
  the API keeps its share of the 2 GiB envelope.

## 1. Archive acquisition and hash verification

Acquire the three USDA FoodData Central archives (operator workstation, not
the VPS — the extraction streams from zip, nothing is uncompressed to disk):

| archive | rows staged (rehearsal) | zip size |
|---|---:|---:|
| `FoodData_Central_branded_food_json_2026-10-29.zip` | 434,001 | 196 MB |
| `FoodData_Central_sr_legacy_food_json_2018-04.zip` | 7,793 | 13 MB |
| `FoodData_Central_foundation_food_json_2026-10-29.zip` | 424 | 0.7 MB |

Verify SHA-256 against the values recorded at rehearsal time (see §9), then
copy to the VPS:

```bash
sha256sum FoodData_Central_*.zip   # compare with §9
scp FoodData_Central_*.zip vps:/opt/lena2/fdc-archives/
```

On the VPS the archive directory must be root-owned and read-only to the
pipeline containers — they mount it `:ro`.

## 2. Preconditions

- Production deployment of a commit that includes the `ops` subcommands
  (any image built from main after the LEN-202 merge). Confirm:
  ```bash
  sudo docker run --rm ghcr.io/jradams472/lena2-api@sha256:<DEPLOYED_DIGEST> ops 2>&1 | head -1
  # expect: error: unknown ops subcommand … — proving the subcommands exist
  ```
- Migrations are current — `db-migrate` ran as part of that deploy. Confirm:
  ```bash
  sudo docker exec lena2-db-1 psql -U lena -d lena -tAc \
    "SELECT max(version) FROM schema_migrations"   # expect 68 or higher
  ```
  Migration 68 (`item_source.item_id` index) is load-bearing for the link
  step — without it the linking scan never finishes at production scale
  (§9.6). If the deployed image predates it, deploy first.
- A verified encrypted backup exists from the same day (see §3).
- The VPS has at least 5 GB free disk: measured database growth is ~1.65
  GB, the archives need ~210 MB alongside it, and each backup artifact is
  ~100 MB post-import (§9.3).

## 3. Backup before import

```bash
LENA_COMPOSE_PROJECT=lena2 LENA_BACKUP_PUBLIC_KEY_FILE=/opt/lena2/backup-public-key.txt LENA_BACKUP_DIR=/opt/lena2/backups   bash scripts/backup-db.sh
# verify the artifact lands in /opt/lena2/backups and passes a restore drill
# per docs/backup-restore.md — a backup that has never restored is not a backup
```

## 4. Pipeline execution

Every step is a one-shot container on the internal database network with
production-matching resource caps. Set once per shell session:

```bash
IMAGE=ghcr.io/jradams472/lena2-api@sha256:<DEPLOYED_DIGEST>
DSN='postgres://lena_app:<APP_PASSWORD>@db:5432/lena?sslmode=disable'
# the one-shot container joins lena2_default, where the database is
# reachable as `db` — the compose service name, not the container name
```
runops() {
  sudo docker run --rm --network lena2_default \
    --memory 384m --cpus 0.75 \
    -v /opt/lena2/fdc-archives:/archives:ro \
    -v /opt/lena2/fdc-reports:/reports \
    "$IMAGE" ops "$@" -dsn "$DSN" -operator "$(whoami)-p6" 
}
```

### 4.1 Import — foundation, then SR Legacy, then branded

Order matters only for batch-id legibility; the batches are independent.
The branded import is the long pole (rehearsal timing in §9).

```bash
runops import -archive /archives/FoodData_Central_foundation_food_json_2026-10-29.zip -type foundation -report /reports/import-foundation.json
runops import -archive /archives/FoodData_Central_sr_legacy_food_json_2018-04.zip -type srlegacy -report /reports/import-srlegacy.json
runops import -archive /archives/FoodData_Central_branded_food_json_2026-10-29.zip -type branded -report /reports/import-branded.json
```

Each import is chunked and resumable: if the container dies, rerun the same
command and it resumes after the last committed chunk. A `-dry-run` pass is
supported for pre-validation (writes nothing):

```bash
runops import -archive /archives/FoodData_Central_branded_food_json_2026-10-29.zip -type branded -dry-run
```

Record the batch ids:

```bash
sudo docker exec lena2-db-1 psql -U lena -d lena -tAc \
  "SELECT batch_id, source_type, status FROM inventory.import_batch ORDER BY batch_id"
```

### 4.2 Activate — enrich then classify

Before activation, refresh planner statistics — the import bulk-loaded
hundreds of thousands of rows and autovacuum's analyze cadence is too slow
for a same-session pipeline. The rehearsal measured ~2x chunk-latency
improvement from this step alone:

```bash
sudo docker exec lena2-db-1 psql -U lena -d lena -c \
  'ANALYZE inventory.item_source; ANALYZE inventory.item; ANALYZE inventory.source_nutrient'
```

Then run activation across all three batch ids:

```bash
runops activate -op all -batch <id1>,<id2>,<id3> -report /reports/activate.json
```

`enrich` writes canonical nutrition/portion/statement rows onto overlapping
items (NULL-fill only) and materializes nutrient rows; `classify` deprecates
unreferenced covered duplicates out of search. User-created rows and rows
referenced by any household data are structurally preserved.

### 4.3 Map — ingredient nutrition and representatives

```bash
runops map -report /reports/map.json
```

### 4.4a Mint — ingredients for unmapped canonical foods (LEN-230)

After the map pass, rows still in `no_match` are canonical USDA foods with
no ingredient at all. The mint pass groups them by canonical identity
(preparation state collapses; variety/form survives), creates one
ingredient per distinct food, and attaches panel + portions + aliases with
the same provenance discipline as the map pass. Idempotent — re-run any
time new imports arrive or users need the coverage refreshed:

```bash
runops mint -report /reports/mint.json
```

Verify the report before accepting: `ingredientsMinted` should be in the
low thousands at most on first run, `groupsSkipped` near zero, and a second
run must mint nothing. Spot-check names in `mintedIngredients` — anything
reading like a manufactured dish rather than a cooking ingredient is a
review candidate, not an emergency (rows are reversible through the
ingredient merge/delete tooling).

### 4.4 Link — product-to-ingredient links

```bash
runops link -report /reports/link.json
```

Auto-applies high-precision links (provenance `auto_p5`) and populates the
admin review queue. Allergen evidence from ingredient statements lands in
the existing allergen-suggestion review queue — never as direct writes.

## 5. Post-import verification

```bash
# catalog shape
sudo docker exec lena2-db-1 psql -U lena -d lena -tAc "
  SELECT count(*) FILTER (WHERE deprecated_at IS NULL) AS active,
         count(*) FILTER (WHERE deprecated_at IS NOT NULL) AS deprecated,
         count(*) FILTER (WHERE ingredient_id IS NOT NULL) AS linked
  FROM inventory.item"

# review queues are visible, not error states
sudo docker exec lena2-db-1 psql -U lena -d lena -tAc \
  "SELECT count(*) FROM inventory.item_link_review"
```

Then the user-facing smoke checks: search for a handful of branded staples
in the app, confirm nutrition panels render, confirm the admin review
surfaces load (`/member/inventory/item-link-review`,
`/member/inventory/allergen-suggestions`).

## 6. Rollback and deactivation

The rollback ladder, least to most invasive:

1. **Linking**: `UPDATE inventory.item SET ingredient_id = NULL, ingredient_link_source = NULL WHERE ingredient_link_source = 'auto_p5'` — instant, touches nothing human.
2. **Classification**: un-deprecate by clearing `deprecated_at` where the activation set it (batch-scoped; see `docs/fdc-activation-operator.md`).
3. **Enrichment**: enrichment only ever NULL-filled; removal means clearing the batch's written columns, documented per the activation runbook.
4. **Full import rollback**: delete staging rows by `batch_id` — staging is fully attribution-tracked.
5. **Disaster**: restore the pre-import encrypted backup
   (`docs/backup-restore.md`). RTO is the restore drill time, rehearsed in CI.

## 7. Retention and cleanup of operator archives

After post-import verification passes:

- Delete `/opt/lena2/fdc-archives/*.zip` on the VPS — the archives are
  re-downloadable from USDA and the extracted data now lives in staging with
  full provenance. Keeping 3+ GB of operator archives on a small VPS is pure
  cost.
- Keep `/opt/lena2/fdc-reports/*.json` — they are the audit trail (small).
- The local copies under `C:\wip\MealPlan` are the owner's call; they are
  not repository content and must never be committed.

## 8. Failure handling during execution

- **Ops container dies / ssh drops**: the pipeline is chunk-transactional —
  rerun the same command; it resumes. Use `tmux`/`screen` or `nohup` for the
  branded import so a dropped session doesn't matter. Even simpler: because
  each step is a single `docker run`, `--detach` plus `docker logs -f` works.
- **Postgres memory pressure**: the db cap is 512 MiB in production. The
  rehearsal measured peak memory per phase (§9); if the VPS shows pressure,
  the escape valve is reducing `-chunk` on the import.
- **Conflicts**: import conflicts are data, not errors — they land in
  `inventory.import_conflict` and are part of the report JSON.

## 9. Rehearsal-measured reference numbers

Measured 2026-12-14 by `tools/p6rehearse/rehearse.py` on the isolated
`lena2p6` stack with production-like caps (db 512 MiB / 0.5 CPU, api 384
MiB / 0.75 CPU). Raw evidence: `docs/p6rehearsal/report.json` plus
per-step reports under `docs/p6rehearsal/reports/`. These numbers are the
time-and-resource budget the production run should be compared against —
deviations beyond ~2x warrant pausing and diagnosing before continuing.

### 9.1 Archive hashes (verify before import)

| archive | SHA-256 |
|---|---|
| foundation | `dd414cc9f1a132626bad354ef6655972c78b44aff14f16114dc899708663c579` |
| sr legacy | `0fe8ae486a2c8eb42cb96413f058deb51863a46c8fb8eeb4b1fb45006dd338ef` |
| branded | `149e0bce3477e90953d90b65b1af69b16407bfadc86926a9f4e16ba7dc227f4e` |

### 9.2 Pipeline timings and resource peaks

| step | duration | rows | db memory peak |
|---|---|---|---|
| import foundation | 1.1 s | 424 | 214 MiB |
| import sr legacy | 8.6 s | 7,793 | 257 MiB |
| import branded | 99.5 s | 434,001 (5.96M nutrient rows) | 327 MiB |
| activate (enrich + classify) | 7 min 8 s | 31.7k enriched / 73k deprecated | 469 MiB |
| map | 38 s | 288/413 ingredients, 3,420 nutrient rows, 549 portions | 337 MiB |
| link | 60 s | 7,918 auto-linked, 2,300 review-queued, 31.5k statements parsed | 426 MiB |
| **total operator pipeline** | **~11 minutes** | | peak 469 MiB of 512 MiB cap |

The db memory peak sits close to the 512 MiB cap but never pressured the
container into OOM or restart — postgres sizes its cache to what it is
given. On the production VPS (no hard cap), expect the same working set.

### 9.3 Storage growth

| measurement | before | after |
|---|---|---|
| database total size | 89 MB | 1,743 MB |
| largest table | `item` (71 MB) | `source_nutrient` (1,133 MB) |
| backup artifact (pg_dump -Fc -Z6) | 4.0 MB | 94 MB |

Backup/restore drill on the post-import database (the megaplan's required
pre-production gate): backup completed in **23 s**, restore into a fresh
database in **53 s**, and post-restore row counts matched the source
exactly (106,065 items / 434,003 staged rows / 6.62M staged nutrient
rows). Nutrient-dominant data compresses ~18x; the backup rotation
footprint stays trivially small even after enrichment.

Retention math for the VPS: at ~1.7 GB per backup artifact pair (daily +
weekly rotation per `docs/backup-restore.md`), confirm free disk before
the import — the archive itself needs another ~700 MB transiently.

### 9.4 Latency measurements (db-direct, catalogbench)

| measurement | before | after | note |
|---|---|---|---|
| search mean / p95 | 1.7 ms / 4.8 ms | 7.3 ms / 34.7 ms | trigram scans over 3x row volume |
| OCR match mean / p95 | 2.0 ms / 12.5 ms | 3.6 ms / 50.7 ms | p95 tail is the fuzzy fallback path |
| UPC scan hit rate | 0.82 | 0.82 | unchanged — barcode lookup is exact-key |

Latency grew with catalog volume but stays inside interactive budgets:
search-as-you-type at p95 ~35 ms is imperceptible in the UI.

**Headline precision numbers in the raw reports are a benchmark artifact —
read this before quoting them.** catalogbench's `benchmark.json` relevance
expectations are keyed to seed-catalog row identities. Activation renames
enriched rows (FDC-composed display names) and deprecates uncovered
barcode-bearing seed rows by design (policy D6/D6b), so 35 of the 36
expected rows simply no longer exist under their benchmark identities
(13 deprecated, 22 renamed, 1 surviving). Measured "precision@5 0.35 →
0.03" therefore compares against a dead ground truth, not user experience.
Spot-checked post-activation results are strong — `jasmine rice` returns
"100% Jasmine White Rice", "Organic California White Jasmine Rice" — the
FDC-enriched rows carrying nutrient panels. Recalibrating `benchmark.json`
against the post-rollout catalog is follow-up work (the harness's
regression value depends on it), filed as part of close-out.

### 9.5 Authenticated API probes through the production-shaped stack

Five-sample series per probe, median reported — GraphQL over the capped
api service with a real session token:

| probe | median latency |
|---|---|
| search `jasmine rice` | 2.0 ms |
| search `milk` | 14.9 ms |
| search `organic peanut butter` | 15.6 ms |
| search `zzznothing` (empty) | 15.7 ms |

No probe errored. The ~15 ms floor on high-trigram-match queries is the
ranking scan over the enlarged catalog — consistent with the db-direct
numbers above.

### 9.6 Operational lessons the rehearsal surfaced (all fixed or mitigated)

1. **Classification anti-join plan collapse** — the original OR-ed
   anti-join made postgres materialize and linearly scan the whole staged
   GTIN set per canonical row (7+ minutes per 1,000-row chunk at cap).
   Rewritten as two equality probes with bpchar-aligned casts; same chunk
   ~8 s. This fix shipped in `internal/app/fdcactivate/classify.go` and is
   required for any production run — verify the deployed image contains it.
2. **`item_source.item_id` was an unindexed FK** — the linking scan's
   per-item probe seq-scanned the 434k-row staging table per canonical
   item (EXPLAIN cost ~1.6e9; never finished). Migration 0068 adds the
   partial index; the full link pass then completes in 60 s. **The
   migration must reach production before the link step runs** — it is in
   the standard migration set, so `db-migrate` handles it.
3. **Run ANALYZE after bulk import** — the post-import step list includes
   `ANALYZE inventory.item_source; ANALYZE inventory.item` (§4.2). Fresh
   statistics halved chunk latency in the rehearsal; autovacuum's cadence
   is too slow for a same-session pipeline.
4. **Killed ops containers leave zombie backends** — `docker kill` of a
   compute-bound pipeline container does not terminate its postgres
   backend; the query keeps burning db CPU invisibly. If an ops container
   dies mid-step, check `pg_stat_activity` for orphaned queries and
   `pg_terminate_backend` them before rerunning.
5. **Production config validation rejects dev-style values** — the
   rehearsal api initially crash-looped on `http://localhost` CORS origins
   and a short session secret. Validation working as designed; production
   values must be production-shaped (the deployment docs already require
   this).
