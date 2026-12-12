# FDC Import — Operator Runbook

How to run a FoodData Central archive import. Phase 1 scope: everything lands
in provenance staging tables (`inventory.item_source`, `inventory.ingredient_source`,
`inventory.source_nutrient`, `inventory.source_portion`) — **nothing becomes
user-facing**. Activation is Phase 3.

## Archives

Operator-supplied, never committed to git. Record the SHA-256 before running:

```bash
sha256sum FoodData_Central_branded_food_json_2026-10-29.zip
```

The importer keys batch identity on the zip file's SHA-256, so re-running the
same archive is always safe: a completed batch is a no-op, an interrupted one
resumes where it stopped.

## Running

```bash
go run ./tools/fdcimport \
  -archive /path/FoodData_Central_branded_food_json_2026-10-29.zip \
  -type branded \
  -dsn postgres://lena:...@host:5432/lena?sslmode=disable \
  -operator <your-name> \
  -report import-branded.json
```

- `-type` is one of `branded`, `foundation`, `srlegacy` — it must match the archive.
- `-chunk 1000` (default) rows commit per transaction; smaller chunks mean less
  work redone after a crash, larger chunks import faster.
- `-dry-run` scans and detects conflicts without writing anything — useful for
  measuring a new archive before committing to an import.

## Interruption and resume

Kill the process at any time. Committed chunks stay committed. Re-run the exact
same command: the importer finds the existing batch by archive hash and resumes
after the last committed row (`resume_after_row`). Rows are never duplicated —
`(batch_id, fdc_id)` is unique.

A batch is marked `failed` when the importer exits with an error mid-stream.
Resuming works the same way; `failed` is a state, not a dead end.

## Reading the report

The machine-readable report is written to `-report` and persisted on the batch
row (`inventory.import_batch.report`). Key fields:

| field | meaning |
|---|---|
| `rowsScanned` | archive rows read (including skipped rows on resume) |
| `rowsStaged` | rows written to staging tables |
| `rowsRejected` | rows dropped as malformed (missing `fdcId`, unparseable) |
| `rowsConflicted` | rows flagged with at least one conflict |
| `overlapMatches` | GTINs matching existing catalog products — the enrichment population |
| `conflictsByType` | histogram of `malformed_row`, `gtin_duplicate`, `gtin_nonnumeric`, `upc_collision`, `name_brand_conflict`, `overlong_field` |
| `nutrientRows` / `portionRows` | child rows written |
| `storageEstimateBytes` | conservative table+index footprint estimate |

Individual conflicts are queryable:

```sql
SELECT conflict_type, count(*) FROM inventory.import_conflict
WHERE batch_id = <id> GROUP BY 1 ORDER BY 2 DESC;

SELECT * FROM inventory.import_conflict
WHERE batch_id = <id> AND conflict_type = 'upc_collision' LIMIT 20;
```

## Batch lifecycle states

`running` → `completed` | `failed`; `deactivated` is reserved for Phase 3
rollback (a batch whose activation was reverted — staging rows are never
deleted, so every import stays auditable and reversible).

## Memory behavior

The importer streams the zip one JSON element at a time. Heap stays bounded by
the chunk size regardless of archive size — verified in Phase 1 against the
full 3.2 GiB branded archive (see LEN-197 proof).
