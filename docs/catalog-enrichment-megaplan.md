# Catalog Enrichment Megaplan — FoodData Central Branded, Foundation, and SR Legacy

> **Status: PROPOSED** — planning artifact. No implementation has started.
>
> **Linear:** [LEN-195](https://linear.app/jradams472-lenna/issue/LEN-195/catalog-enrichment-fooddata-central-branded-items-and-ingredient) parent →
> [LEN-196](https://linear.app/jradams472-lenna/issue/LEN-196/p0-catalog-measurement-harness-and-source-profiling) P0 ·
> [LEN-197](https://linear.app/jradams472-lenna/issue/LEN-197/p1-fdc-provenance-schema-and-streaming-importer) P1 ·
> [LEN-198](https://linear.app/jradams472-lenna/issue/LEN-198/p2-large-catalog-search-and-matching-infrastructure) P2 ·
> [LEN-199](https://linear.app/jradams472-lenna/issue/LEN-199/p3-branded-catalog-normalization-and-controlled-activation) P3 ·
> [LEN-200](https://linear.app/jradams472-lenna/issue/LEN-200/p4-ingredient-nutrition-aliases-and-usda-mapping) P4 ·
> [LEN-201](https://linear.app/jradams472-lenna/issue/LEN-201/p5-product-to-ingredient-linking-and-ingredient-statement-intelligence) P5 ·
> [LEN-202](https://linear.app/jradams472-lenna/issue/LEN-202/p6-production-rollout-rehearsal-and-close-out) P6

## Objective

Use USDA FoodData Central (FDC) to materially improve LENA's food catalog without wiping or destabilizing the existing catalog:

- increase branded-product and barcode lookup coverage;
- improve serving-size, nutrient, ingredients-statement, and category metadata;
- preserve and strengthen the curated generic-ingredient model;
- improve item/ingredient matching precision as well as recall;
- make imports repeatable, idempotent, observable, and reversible;
- keep production within the validated 2 GiB VPS resource envelope.

This is explicitly **not** a wipe-and-replace project. Existing catalog rows, user-submitted rows, household references, and user data are preserved.

## Verified current-state findings

The following measurements came from the actual local archives in `C:\wip\MealPlan` and the current LENA2 repository on 2026-12-07.

### Current catalog

- `migrations/seed/Grocery_UPC_Database.csv`: **110,436 rows**.
- **110,436 unique UPC-12 values**, **110,436 unique UPC-14 values**, **9,079 brands**.
- The catalog contains non-food household, beauty, pet, and cleaning products as well as food.
- The starter generic ingredient catalog has **413 rows** across five broad categories.
- `inventory.food_nutrient` is currently item-level only; generic ingredients have no direct nutrient table.
- `inventory.item.ingredient_id` is a single conceptual product-to-ingredient link, not a full composition model.
- Item search is SQL substring search plus engagement-aware paging; the implementation was optimized around the current approximately 110k-row catalog.
- OCR/recipe-import matching builds an in-memory catalog snapshot and fuzzy-scores every item sharing a content word.

### FDC Foundation Foods archive

- `FoodData_Central_foundation_food_json_2026-10-29.zip`: **681 KiB compressed**, about **8.9 MiB uncompressed**.
- **424 rows**.
- Average of about **52 nutrient values per row**; 291 rows include portions.
- Categories are weighted toward vegetables, grains, fruit, dairy/eggs, legumes, fish, nuts, and meats.
- Only 2 rows are in Spices and Herbs and only 2 in Soups, Sauces, and Gravies.
- Only **1 exact normalized match** against the 413-row starter ingredient catalog; only about **149** have even a crude token-level counterpart.
- It is a nutrient/portion source, not a standalone canonical ingredient catalog.

### FDC Branded Foods archive

- `FoodData_Central_branded_food_json_2026-10-29.zip`: **187 MiB compressed**, about **3.03 GiB uncompressed**.
- **434,001 rows** and **433,996 unique normalized GTIN/UPC values**.
- **99.5%** of rows include an ingredients statement.
- Every row includes serving-size fields.
- Most rows are US-market products.
- Approximately **34,775** normalized barcode values overlap the existing catalog.
- Approximately **399k** FDC barcode values are not in the existing catalog.
- Approximately **75.7k** existing barcode values are not in FDC Branded Foods.
- More than **51k** rows share a normalized description + brand owner with another row; many are legitimate package variants, but raw display would be noisy.
- Units are inconsistent (`g`, `GRM`, `GM`, `ml`, `MLT`, `MG`, `IU`, others).
- `brandOwner` is often a corporation or retailer rather than a consumer-facing brand.
- Common terms produce very large candidate sets: approximately 30k cheese rows, 16k milk rows, 14k chicken rows, 8k rice rows.

### Architectural constraints

- `inventory.item` and `inventory.ingredient` are referenced by recipes, meal plans, grocery rows, pantry rows, events, allergens, notifications, deltas, and household overrides. Deletes can cascade into user data or fail outright.
- Seed scripts are versioned one-time operations; changing seed files does not rebuild existing databases.
- FDC JSON represents `gtinUpc` numerically, so leading-zero semantics are not self-evident. A canonical barcode normalization policy is required before upserting into `upc12`/`upc14`.
- The production database has a 512 MiB memory cap and the production host is intentionally small. Full nutrient normalization can create millions of rows; import size and backup growth must be measured before production rollout.
- The 3 GiB branded archive must never be committed to the repository.

## Decisions proposed for owner approval

These are the plan's working decisions. Phase 0 exists partly to validate the few that remain uncertain.

1. **No wipe.** Existing rows and references are preserved; FDC is merged through provenance-aware upserts.
2. **Curated ingredients remain canonical.** Generic ingredients stay one-concept-one-row. USDA descriptions become source records, aliases, mappings, or nutrient evidence — not raw replacements.
3. **Add SR Legacy.** Foundation alone is insufficient for ingredient coverage. SR Legacy (~7,793 generic foods) is required for the ingredient nutrition/canonical-food layer.
4. **Measure before activating.** Build a recall/precision/performance benchmark before the full branded catalog becomes searchable.
5. **Search infrastructure before full activation.** Indexing, normalization, ranking, and bounded candidate selection land before users are exposed to a fourfold-larger catalog.
6. **No source archives in git.** Operators supply versioned local archives; import records store archive hashes and metadata.
7. **No irreversible deletion.** Existing rows are deprecated, hidden, or merged only through auditable mappings — never blindly deleted.
8. **Production rollout is gated.** The full import runs only after local and rehearsal evidence shows acceptable query latency, memory, storage, backup size, and match quality.

### Open product questions

These need answers before the final import policy is locked:

1. Should non-food household, beauty, pet, and cleaning products remain first-class grocery-catalog items, or should they be separated/hidden from food-first search?
2. Should branded import include every FDC row, or filter initially to US-market rows with a GTIN and plausible food category?
3. Should LENA initially import only the existing core nutrient set or the full branded label nutrient panel?
4. How should consumer-facing product names be composed when `brandOwner` is a retailer/manufacturer rather than the shelf brand?
5. What barcode normalization should be canonical when source GTINs have ambiguous leading zeros?

Recommended default answers: keep existing non-food rows but classify them; initially import US-market GTIN-bearing food rows; import the core nutrient panel plus enough extra label nutrients to support existing UI; preserve raw source fields while testing display-name composition; normalize GTINs as digit strings with leading-zero-aware source metadata rather than destructive integer conversion.

## Target end state

### Branded items

- Existing and FDC products coexist in one canonical `inventory.item` catalog.
- Every imported row has source provenance, import batch, normalized barcode, source category, serving metadata, ingredients statement, and display-name normalization metadata.
- Rows present in both sources are enriched rather than duplicated.
- Rows unique to the old catalog remain available, classified, and searchable according to product-scope rules.
- Users see a small number of meaningful product variants rather than pages of indistinguishable duplicates.
- Barcode lookup remains exact and fast; text search becomes tolerant of naming differences without sacrificing ranking quality.

### Generic ingredients

- `inventory.ingredient` remains curated and canonical.
- Ingredient aliases map user language and USDA descriptions to canonical rows.
- Foundation and SR Legacy source records map to ingredients through explicit, auditable mappings.
- Ingredient-level nutrients and portions exist where appropriate, rather than overloading branded-item nutrition.
- Meal/recipe nutrition resolution prefers direct ingredient nutrition and falls back to representative items only when necessary.

### Matching

- Interactive item search uses indexed normalized text and ranking rather than unbounded scans.
- OCR/recipe-import matching uses bounded database-side candidate selection rather than scoring tens of thousands of in-memory rows.
- Product-to-ingredient links are created through high-precision deterministic rules first, with lower-confidence cases held for review.
- Ingredient statements support allergen analysis and evidence display, but are not confused with single-concept product mapping.

### Operations

- Imports are streaming, chunked, resumable, idempotent, and observable.
- Import input archives are validated by size/hash and recorded in an import-batch table.
- Rollback means deactivating or removing an import batch without touching pre-existing rows.
- Production migration/import runbooks include backup, dry-run, verification, and rollback steps.

## Phase plan

### Phase 0 — Measurement harness and source profiling

**Goal:** establish the baseline and make the remaining import-policy decisions with evidence rather than intuition.

Scope:

- Build a repeatable catalog-evaluation harness outside the production write path.
- Create a small representative fixture extracted from the FDC archives; do not commit the full archives.
- Add SR Legacy to the source analysis and download/verify the current archive out-of-band.
- Build a benchmark set of:
  - real recipe-ingredient lines;
  - common product search terms;
  - known UPCs present in current-only, FDC-only, overlapping, and non-food slices;
  - duplicate/variant-heavy products;
  - allergen-relevant products.
- Measure baseline:
  - barcode hit rate;
  - item search recall/precision at top 5/top 10;
  - OCR exact/suggested/unmatched rates;
  - OCR matcher latency and memory;
  - current database table/index sizes;
  - backup size.
- Profile FDC data quality in detail:
  - GTIN length distribution and leading-zero behavior;
  - brand-owner/display-name patterns;
  - duplicate description/brand clusters;
  - serving-unit normalization cases;
  - category distribution;
  - recent/obsolete/update-log indicators;
  - nutrient payload size if importing core vs full panels.
- Produce a written import-policy decision record.

Acceptance criteria:

- Benchmark harness runs locally and outputs machine-readable plus human-readable results.
- Baseline metrics are recorded in the ticket proof.
- Open product questions have explicit owner-approved answers.
- A small redacted/generated fixture is committed; no large source archive is committed.
- No production schema or data changes.

### Phase 1 — Provenance schema, staging model, and streaming importer

**Goal:** create the data architecture needed to ingest FDC safely without affecting the live catalog.

Scope:

- Add migrations for source/import provenance. Exact names can be refined during implementation, but the model must cover:
  - import batch metadata: source type, archive version/date, sha256, row counts, operator, started/completed state;
  - item-source extension rows: `fdc_id`, data type, GTIN/source barcode, branded category, brand owner, serving fields, household serving text, ingredients statement, publication/modification dates, raw normalization metadata;
  - ingredient-source mappings: source FDC record, data type, canonical ingredient, priority/representative flag, review state;
  - optional ingredient nutrition/portion tables if the schema design confirms they belong in this phase rather than Phase 4.
- Implement a streaming importer that can read the large JSON zip line-by-line without loading the full archive into memory.
- Implement staging writes first; canonical upserts are either disabled or dry-run-only in this phase.
- Make imports chunked, transactional per chunk, resumable, and idempotent.
- Add conflict detection for:
  - duplicate GTINs;
  - UPC collisions with different existing products;
  - `(name, brand_id)` uniqueness conflicts;
  - malformed/incomplete source rows;
  - overlong names/categories/units.
- Add structured import metrics/logging and a machine-readable import report.
- Tests use generated small archives and malformed-input fixtures.

Acceptance criteria:

- Migration applies and rolls back cleanly in testcontainers.
- Importer processes the full branded archive locally in staging mode without materializing it in memory.
- Re-running the same batch is a no-op or a controlled update, never a duplicate load.
- Failed chunks are reported and resumable.
- Import report captures row counts, conflicts, rejects, hash, duration, and storage estimates.
- No FDC rows are activated into user-facing search in this phase.
- CI covers importer unit/integration tests.

### Phase 2 — Large-catalog search and matching infrastructure

**Goal:** make search and matching safe for hundreds of thousands of branded rows before activation.

Scope:

- Add normalized searchable-name/brand fields or generated expressions as appropriate.
- Add database indexing for large-scale substring/fuzzy search; evaluate PostgreSQL `pg_trgm` and/or full-text search with real benchmark data.
- Preserve exact barcode lookup as a separate exact-match path.
- Rework item search ranking so relevant exact/brand/product matches outrank broad keyword noise.
- Design duplicate/variant grouping or ranking so package-size variants do not dominate result pages.
- Rework OCR/recipe-import candidate generation:
  - database-side token/inverted-index or trigram preselection;
  - strict candidate caps;
  - exact normalized ingredient alias lookup before fuzzy product search;
  - no unbounded in-memory sweep across the full branded catalog.
- Preserve engagement ranking semantics from the current implementation.
- Add query-performance tests/explain plans for small, medium, and full-catalog-scale datasets.
- Update web/mobile search behavior only where needed to expose improved ranking or variant information.

Acceptance criteria:

- Benchmark top-5/top-10 precision is no worse than baseline on the evaluation set.
- Search latency remains within an agreed budget derived from Phase 0 baseline measurements.
- OCR matcher latency/memory remain bounded when confronted with high-frequency terms such as cheese, milk, and chicken.
- Exact barcode lookups do not regress.
- Migration/index creation is production-safe and documented.
- CI and integration tests pass.

### Phase 3 — Branded catalog normalization, enrichment, and controlled activation

**Goal:** merge FDC branded products into the canonical item catalog while preserving existing rows and improving user-facing coverage.

Scope:

- Implement normalization rules for:
  - display case and punctuation;
  - brand owner/display brand;
  - package sizes/counts;
  - categories;
  - serving units;
  - barcode normalization and zero-padding policy.
- Implement canonical upsert behavior:
  - exact barcode match enriches the existing row and records FDC provenance;
  - FDC-only rows are inserted;
  - current-only rows are preserved and classified;
  - conflicts are quarantined/reported rather than overwritten blindly.
- Implement duplicate/variant handling according to the Phase 0 policy.
- Import agreed nutrient fields into item-level nutrition rows.
- Activate the catalog first in a local or isolated rehearsal database.
- Re-run the Phase 0 benchmark and compare before/after results.
- Add or update UI display only where necessary for source/serving/variant clarity.
- Prepare the production import runbook and rollback procedure.

Acceptance criteria:

- Every pre-existing item reference remains valid.
- No pre-existing row is deleted as part of activation.
- Existing valid barcode coverage is preserved.
- FDC-only barcode coverage is measurably increased.
- Top-level search precision does not regress; recall improves on the benchmark set.
- Duplicate clusters are grouped/ranked according to policy.
- Import batch can be deactivated or removed without touching pre-existing rows.
- Database size, index size, query latency, memory use, and backup-size impact are documented.
- User-facing changes have Playwright screenshots and CI proof.

### Phase 4 — Generic-ingredient nutrition, aliases, and USDA canonical-food mapping

**Goal:** use Foundation and SR Legacy to strengthen the curated ingredient layer rather than replace it.

Scope:

- Add/verify the final schema for ingredient-source mappings, aliases, nutrition, and portions.
- Import Foundation and SR Legacy source metadata into staging/canonical source tables.
- Build deterministic canonicalization for USDA descriptions:
  - singular/plural handling;
  - preparation/state modifiers;
  - comma-inverted USDA names;
  - form distinctions such as raw/cooked/frozen/canned;
  - category-aware mapping.
- Map high-confidence USDA records to existing ingredients.
- Create missing canonical ingredients only after review; avoid one-row-per-USDA-form pollution.
- Add alias rows for useful USDA descriptions and common user phrasing.
- Populate ingredient-level nutrient/portion data from representative source rows.
- Update nutrition resolution so ingredient-first recipe/meal rows can use direct ingredient nutrition where available, falling back to representative branded items only when necessary.
- Provide an admin/review surface for unresolved or low-confidence mappings if needed.

Acceptance criteria:

- The original 413-row starter ingredient catalog remains present and stable.
- High-confidence mappings are deterministic, auditable, and reversible.
- Ingredient aliases improve exact/suggested match rates on the benchmark set.
- Ingredient-level nutrition coverage is measured and documented.
- Recipe/meal nutrition resolution has regression tests for ingredient-only, branded-only, and mixed lines.
- No low-confidence automatic ingredient merge is applied without review state.
- CI and integration tests pass.

### Phase 5 — Product-to-ingredient linking and ingredient-statement intelligence

**Goal:** use the richer branded catalog to improve the conceptual item-to-ingredient layer and allergen evidence without conflating composition with product identity.

Scope:

- Build deterministic high-precision linking rules using:
  - product name tokens;
  - FDC category;
  - serving/category hints;
  - existing ingredient aliases;
  - curated exception rules.
- Use ingredients statements for:
  - allergen detection/evidence;
  - conflict signals;
  - review explanations;
  - optional multi-ingredient evidence display.
- Do **not** treat every ingredient-statement term as `item.ingredient_id`; that field remains the product's dominant conceptual ingredient.
- Generate a reviewed curation artifact similar to the prior ingredient-layer artifact.
- Auto-apply only high-precision links; queue ambiguous or low-confidence rows for review.
- Add metrics for linked coverage by category and ingredient.
- Improve scan/edit/review UX so users can confirm or correct links where useful.

Acceptance criteria:

- Link precision is evaluated against a hand-labeled sample and documented.
- High-confidence auto-links do not overwrite household overrides.
- User-created/manual links are never silently replaced.
- Ingredient-statement allergen evidence has negative-case tests.
- Linked coverage improves measurably over the current baseline.
- Review queues/artifacts make unresolved cases visible.
- CI, integration tests, and relevant UI proof pass.

### Phase 6 — Production rollout, rehearsal, close-out, and documentation

**Goal:** promote the validated catalog enrichment safely and leave the system operable.

Scope:

- Produce the final production runbook:
  - source archive acquisition and hash verification;
  - backup before import;
  - migration order;
  - dry-run/staging validation;
  - chunked execution;
  - post-import verification;
  - rollback/deactivation procedure;
  - retention/cleanup of operator-supplied archives.
- Rehearse the full path on an isolated copy or rehearsal database.
- Measure production-like:
  - database/index growth;
  - backup artifact growth;
  - memory/CPU during import;
  - search latency;
  - OCR matching latency;
  - API behavior under catalog load.
- Deploy through the normal ticket-prefixed PR process.
- Run the production import only with explicit owner approval.
- Post production verification evidence to Linear.
- Update README, deployment docs, backup/restore notes, wiki/docs pages, feature history, and screenshots where user-facing behavior changed.
- Close out per repo rules, including branch cleanup and follow-up tickets.

Acceptance criteria:

- Full rehearsal passes before production execution.
- Production verification confirms no port/network/security posture regression.
- Runtime remains within the approved resource envelope or the owner approves revised caps before rollout.
- Backup/restore is validated after the enlarged catalog lands.
- Benchmark improvements and operational costs are documented with real numbers.
- Parent close-out includes the required size/coverage report and follow-up backlog tickets.

## Cross-cutting engineering requirements

- Every phase gets a ticket-prefixed branch and exactly one PR.
- Each phase posts run logs, CI links, and Playwright screenshots for user-facing changes before merge approval.
- No phase merges without explicit owner approval.
- Importer code must avoid memory growth proportional to archive size.
- Database writes must be batched and resumable; one malformed row must not invalidate an entire archive.
- Import provenance must make it possible to distinguish pre-existing rows, FDC-enriched rows, FDC-inserted rows, user-submitted rows, and manually corrected rows.
- No destructive catalog rewrite is allowed as a hidden side effect of a migration.
- Large migrations/index builds need production-safe timing notes.
- Secrets and private user data must never appear in import logs or Linear proof.

## Risks and mitigations

| Risk | Impact | Mitigation |
|---|---|---|
| Raw FDC branded data is noisy | Search precision/regression in UX | profiling, normalization, duplicate grouping, benchmark gate |
| `brandOwner` is not shelf brand | Poor recognition and ranking | preserve raw owner, derive display name cautiously, benchmark real queries |
| GTIN leading zeros are ambiguous | Wrong barcode matches or collisions | explicit normalization policy, preserve source value, conflict quarantine |
| Duplicate package variants overwhelm results | Users cannot choose products | grouping/ranking/dedupe policy |
| Full nutrient normalization grows database heavily | Backup/import/runtime cost | core nutrient selection first, measure full-panel cost separately |
| OCR matcher scales poorly | CPU/memory spikes | bounded DB-side candidate selection before activation |
| Ingredient statements are multi-ingredient compositions | Wrong `item.ingredient_id` links | dominant-ingredient mapping only; statement used as evidence/allergen data |
| Existing non-food products are outside FDC | Coverage loss if wiped | preserve/classify existing rows |
| Foreign keys cascade into user data | Data loss | no wipe; provenance-aware upserts; reversible batch model |
| Production VPS is small | Import/query instability | rehearsal, batching, measured caps, explicit owner gate |
| Source freshness/update cadence unclear | Catalog becomes stale | record source version/hash; design repeatable update batches |

## Out of scope for this plan

- Replacing the curated ingredient catalog with raw USDA descriptions.
- Treating ingredient statements as a full normalized recipe/composition graph.
- Live FDC API synchronization in the first implementation.
- Broad grocery-store pricing, availability, or location data.
- Wine/cellar catalog replacement.
- AI-generated unsupervised catalog merges.
- Committing or distributing the full USDA archives through the git repository.

## Initial verification matrix

| Check | Phase | Required evidence |
|---|---|---|
| Baseline benchmark exists | 0 | machine-readable report + ticket summary |
| Importer handles full archive stream | 1 | local full-archive dry-run report |
| Migration reversibility | 1+ | testcontainers migration tests |
| Search precision no regression | 2,3 | before/after benchmark |
| Search recall improvement | 3 | before/after benchmark |
| Exact barcode lookup preservation | 3 | UPC benchmark |
| Ingredient match improvement | 4 | recipe-line benchmark |
| Item-ingredient link precision | 5 | hand-labeled sample report |
| Production resource envelope | 6 | rehearsal resource measurements |
| Backup/restore viability | 6 | post-import restore drill |
| User-facing regression check | 3–6 | Playwright screenshots + CI |

## Suggested first decision gate

Before Phase 0 implementation begins, approve or adjust these working positions:

1. Proceed with enrichment rather than replacement.
2. Include SR Legacy in the source set.
3. Preserve existing non-food products but classify them separately from food.
4. Make search/matching infrastructure a hard gate before full branded activation.
5. Treat ingredient-level nutrition as part of this program rather than a distant future enhancement.
