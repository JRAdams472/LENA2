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

| archive | rows (approx) | zip size |
|---|---:|---:|
| `FoodData_Central_branded_food_json_2026-10-29.zip` | ~1.2M | 196 MB |
| `FoodData_Central_sr_legacy_food_json_2018-04.zip` | ~7.8k | 13 MB |
| `FoodData_Central_foundation_food_json_2026-10-29.zip` | ~1.1k | 0.7 MB |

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
    "SELECT max(version) FROM schema_migrations"   # expect 67 or higher
  ```
- A verified encrypted backup exists from the same day (see §3).
- The VPS has at least 15 GB free disk for staging growth (see §9 for the
  rehearsal-measured figure).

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

Filled from `docs/p6rehearsal/report.json` — the rehearsal ran the exact
commands above against a production-shaped isolated instance:

| measurement | rehearsal value |
|---|---|
| archive SHA-256 (branded) | SEE REPORT |
| archive SHA-256 (sr legacy) | SEE REPORT |
| archive SHA-256 (foundation) | SEE REPORT |
| import durations (foundation / sr legacy / branded) | SEE REPORT |
| activation duration | SEE REPORT |
| map / link durations | SEE REPORT |
| db size before → after | SEE REPORT |
| backup artifact before → after | SEE REPORT |
| db memory peak during import | SEE REPORT |
| search latency before → after | SEE REPORT |
| OCR matching latency before → after | SEE REPORT |
| API probe latency under enriched catalog | SEE REPORT |
