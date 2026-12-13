# FDC Activation — Operator Runbook

How to run catalog activation (Phase 3): applying staged FDC rows to the
canonical, user-facing catalog. This is the runbook for the production run —
it assumes the staging imports from `docs/fdc-import-operator.md` are complete
and verified.

**Never run activation in production before a full rehearsal** (`tools/fdcrehearse`)
has completed cleanly against the same archive SHAs. The rehearsal is the only
environment where the numbers below are pre-measured rather than discovered.

## What activation does

Three operations, in order:

1. **Overlap enrichment** — staged FDC rows whose GTIN-14 matches an existing
   catalog barcode enrich that row: composed display name, shelf brand,
   serving size/unit, household serving text, ingredients statement, and the
   canonical nutrient panel replace whatever the legacy catalog had
   (policy D2: FDC wins for catalog-sourced rows). The catalog row keeps its
   identity — `item_id` never changes, so every pantry row, recipe, grocery
   list, and meal plan reference survives untouched.
2. **Classification** — rows no FDC batch covers are classified
   food/household/beauty/pet/cleaning by keyword taxonomy.
3. **Deprecation** — unreferenced, uncovered rows are deprecated: hidden from
   default search, never deleted. The deprecation population is precisely
   (policy D6b):
   - rows **with a barcode** FDC doesn't cover, plus
   - **non-food** rows regardless of barcode,
   - minus anything referenced by user data (pantry, grocery lists, recipes,
     meal plans, favorites, events) — referenced rows are never deprecated.
   - barcode-less food rows (the generic-ingredient substrate) are
     **classified but never deprecated** — they are counted as
     `deprecationExempt` in the report for review.

Deprecation is reversible state with batch provenance, not deletion.
Reactivation paths, all automatic: exact barcode scan of the product,
"include legacy items" search + use, or the rollback procedure below.

User-submitted rows (`submitted_by_user_id` set) are **never** overwritten —
they are flagged `user_sovereign` in `import_conflict` for manual review.

## Prerequisites

```sql
-- All three batches completed; note the batch ids.
SELECT batch_id, source_type, status, rows_staged, rows_conflicted
FROM inventory.import_batch ORDER BY batch_id;
```

Confirm migration 0065 is applied (it ships with the release — db-migrate runs
it before the API starts). Confirm you have a database backup or snapshot
procedure ready; the rollback section below assumes one.

## Running

Enrichment runs per batch; classification once, attributed to the last batch
(so deprecation provenance names a real batch):

```bash
go run ./tools/fdcactivate -op all \
  -batch <brandedBatch>,<foundationBatch>,<srlegacyBatch> \
  -dsn postgres://lena:...@host:5432/lena?sslmode=disable \
  -operator <your-name> \
  -report activation.json
```

`-op enrich` and `-op classify` run the phases separately if you want a
verification pause between them. Everything is idempotent — an interrupted
run resumes by simply re-running the same command; already-enriched rows and
already-classified rows are skipped by their own state, not by bookkeeping.

## Expected scale (from rehearsal)

Fill in from the rehearsal report before production; the magnitudes measured
on the 2026-10-29 archives:

| metric | rehearsal measurement (2026-10-29 archives, 106k seed catalog) |
|---|---|
| overlap candidates (branded) | 33,000 |
| enriched rows / nutrient rows written | 31,703 / 370,603 |
| enrichment duration | 6m28s (~82 rows/s, per-row transactions by design — collisions must not poison neighbors) |
| enrichment conflicts (quarantined, retriable) | 1,297 — dominated by composed-name collisions |
| classification/deprecation duration | 44s at 106k catalog rows |
| deprecated population | 74,363 (64k food-with-barcode, 5k beauty, 2.3k household, 2.1k cleaning, 0.7k pet) |
| deprecationExempt / referencedPreserved | 0 / 0 on a fresh catalog — production will show real referenced-preserved counts |
| import-on-pick pool after activation | 402,296 unactivated USDA rows |
| full rehearsal wall time (import + activation) | 7m16s, 99 MB peak heap |
| user-sovereign flags | 0 on seed data — production users' submissions are the real population |

**Growth impact** (measured on the rehearsal database, production will differ
by user-data volume): staging storage is dominated by raw nutrients —
`source_nutrient` ~1.1 GB, `item_source` ~343 MB; canonical `food_nutrient`
grew from zero rows to 370k (~16 MB including indexes); all `item` indexes
together ~53 MB. Backup growth is dominated by staging, which is why batch
deactivation — not row deletion — is the retention lever. Activation peak
heap: 99 MB.

**Convergence note:** a second enrichment pass is expected to retry the
conflicted population (they are unlinked by definition) and may successfully
enrich a handful of rows that failed the first pass — composed-name collisions
self-heal as the colliding rows are themselves renamed by their own enrichment.
This is convergent fixpoint behavior, not flip-flopping: enrichment is
overwriting, so repeated runs never duplicate or oscillate. The rehearsal
measured 4 such self-healed rows out of 1,297 retries. An activation-error
count that does not shrink across two consecutive runs is the review queue.

**Search latency effect** (measured in rehearsal, same queries before/after
activation): 36–68ms before, 1–2.6ms after — deprecation shrinks the default
search space, and non-food queries like "paper towels" correctly return zero
default results post-activation (the rows resurface under include-legacy).

## Reading the activation report

| field | meaning |
|---|---|
| `overlapCandidates` | staged rows whose barcode matched a catalog row |
| `enriched` | catalog rows actually rewritten with FDC data |
| `enrichConflicts` | rows that failed enrichment (unique-name collisions etc.) — quarantined in `import_conflict`, never silently dropped |
| `skippedUserSovereign` | overlap rows left untouched because a user submitted them |
| `nutrientRowsWritten` | canonical nutrient rows inserted |
| `deprecated` / `deprecationExempt` / `referencedPreserved` | the classification-pass population split |
| `classifiedCounts` | non-food taxonomy histogram |

## Verification queries

```sql
-- Enrichment landed: staging rows linked to their canonical rows.
SELECT activation, count(*) FROM inventory.item_source GROUP BY 1;

-- Deprecation population shape — expect dominated by barcode-bearing
-- non-food and long-tail product rows, zero barcode-less food rows.
SELECT coalesce(classification, 'unclassified'), count(*)
FROM inventory.item WHERE deprecated_at IS NOT NULL GROUP BY 1 ORDER BY 2 DESC;

-- Deprecation exemption audit: the protected generic-ingredient substrate.
SELECT count(*) FROM inventory.item
WHERE deprecated_at IS NULL AND classification = 'food'
  AND upc12 IS NULL AND upc14 IS NULL;

-- Conflict review queue.
SELECT conflict_type, count(*) FROM inventory.import_conflict
WHERE conflict_type IN ('user_sovereign', 'name_brand_conflict', 'activation_error', 'nutrient_outlier')
GROUP BY 1;

-- Nutrient coverage on enriched rows.
SELECT count(DISTINCT food_id) FROM inventory.food_nutrient;
```

Spot-check five products you actually buy: barcode-scan one of them in the
app and confirm the FDC name/brand/nutrition appear.

## Rollback

Activation never deletes rows, so rollback is data-state reversal, not
restore-from-catastrophe. In order of preference:

1. **Reverse deprecation only** (most surgical — the only operation that
   changes visibility):
   ```sql
   UPDATE inventory.item
   SET deprecated_at = NULL, deprecated_by_batch = NULL
   WHERE deprecated_by_batch = <batch>;
   ```
2. **Reverse enrichment** for a batch: enrichment preserves nothing of the
   old row content (FDC-wins means the old values are gone by design). If
   enrichment itself must be reversed, restore the pre-activation backup —
   this is why the backup is a prerequisite, not a suggestion.
3. **Full schema rollback**: migration `0065_catalog_activation.down.sql`
   drops the activation columns. Do this only after deciding the feature
   itself is reverted — it destroys the deprecation state and enrichment
   provenance, and deletes activation-time conflict rows
   (`user_sovereign`/`activation_error`/`nutrient_outlier`) so the
   import-time constraint taxonomy can be restored.

## Nutrient outliers

The branded archive contains physically impossible nutrient amounts in
scientific notation (1e6+ mg sodium per 100 g — manufacturer data-entry junk
that cannot fit `numeric(10,4)` and could not exist in real food). Activation
drops those individual nutrient entries into `import_conflict` as
`nutrient_outlier` and enriches the rest of the row normally — junk data is
the norm in this dataset and must never crash a batch. Expect a few hundred
outliers per full run; a count in the thousands means the source data shape
changed and warrants investigation.

## Batch deactivation

Deactivating or removing a batch can never affect pre-existing or enriched
catalog rows — activation *copies* into the canonical catalog; the staging
linkage is provenance, not a data dependency (`item_source.item_id` references
the item, not the reverse; `ON DELETE CASCADE` only ever flows batch →
staging). What deactivation costs is the batch's **unactivated** rows — the
import-on-pick pool for that source — plus conflict forensics. Since the pool
is the feature, deactivation is correct only when retiring a source entirely
or reclaiming the ~1.4 GB staging footprint after deciding the tail is not
worth keeping; re-importing the archive restores it. Enriched rows keep their
names, brands, serving data, and nutrient panels regardless.

## What users see after activation

- Search results for overlapping products show composed FDC names
  ("Morton Coarse Kosher Salt", not "MORTON COARSE KOSHER SALT, SALT").
- Deprecated rows vanish from default search; the items browse page has an
  "Include legacy items" switch that brings them back.
- Pickers (grocery list first, others as they adopt the pattern) offer
  unactivated USDA rows badged "new from USDA"; picking one materializes
  the catalog row on the spot.
- Scanning the barcode of a deprecated product reactivates it automatically.
