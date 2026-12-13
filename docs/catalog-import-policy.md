# Catalog Import Policy — Decision Record

> **Status:** owner-approved direction, evidence gathered in LEN-196 (Phase 0).
> This document is the policy output required by the catalog-enrichment
> megaplan. It records what was decided, why, and the measurements behind it.
> Implementation detail lives in the phase branches; this document should not
> need to change unless a decision is revisited.

## Owner-approved positions (2026-12-11)

1. **Enrichment, not replacement** — with the amendment that **on conflicting
   fields, FDC data wins** for catalog-sourced rows. It is the higher-quality
   source. User-created rows and manual corrections remain user-sovereign.
2. **SR Legacy is in the source set** alongside Foundation and Branded.
3. **Existing non-food products stay but get classified** — household, beauty,
   pet, and cleaning rows remain first-class items with a classification that
   keeps food-first search honest.
4. **Search/matching infrastructure is a hard gate** before full branded
   activation.
5. **Ingredient-level nutrition is in scope** for this program.
6. **Initial branded import scope: US-market GTIN-bearing food rows.**
7. **Nutrient panel: full label panel**, with the storage cost measured and
   accepted knowingly (see below).

## Evidence baseline (Phase 0 measurements)

### Source archives

| Archive | Rows | SHA-256 (prefix) | Profiled |
|---|---|---|---|
| Branded Foods, Oct 2026 | 434,001 | `149e0bce…` | yes |
| Foundation Foods, Oct 2026 | 424 | `dd414cc9…` | yes |
| SR Legacy, Apr 2018 (final) | 7,793 | `0fe8ae48…` | yes |

Archives are operator-supplied, never committed. Hashes recorded in import
batch metadata at import time.

### Branded archive data quality (full profile)

- GTIN present on 100% of rows; **290,023 rows (67%) have leading-zero GTINs**.
- GTIN length distribution: 12 digits 362,466 · 13 digits 29,799 · 14 digits
  28,815 · 11 digits 9,644 · 8 digits 3,043 · other lengths (5–18 digits)
  ~230 rows including 16 non-numeric values.
- **32,423 duplicate clusters** (normalized description + brandOwner) covering
  **84,227 rows** — 19% of the archive participates in duplication.
- Serving units are inconsistent: `g` 267k, `GRM` 105k, `ml` 40k, `MLT` 15k,
  `MG` 3.5k, `GM`, `IU`, `MC`.
- 22,703 distinct brand owners; the top owners are a mix of manufacturers,
  retailers, and distributors.
- 99.5% of rows carry an ingredients statement; 97% carry household serving
  text.
- Market country: US rows dominate (421k `United States` + 11.7k `US`);
  everything else is noise-level (~1k).
- Publication recency: bulk published 2021–2023; 11.9k rows published 2026.
- Nutrients: 109 distinct nutrient types, mean 13.7 values/row, max 173.
  **Full-panel normalization ≈ 5.96M nutrient rows, estimated ~640 MiB
  table+index footprint** (rough estimate at ~112 bytes/row incl. index).

### Foundation / SR Legacy

- Foundation: 424 rows, mean **52.2** nutrient values/row, portions on 291
  rows (394 portion rows). Categories skew to raw ingredients — it is a
  nutrient and portion source, not a canonical ingredient catalog. (These
  numbers exactly match the megaplan's independent pre-measurements,
  cross-validating the profiler.)
- SR Legacy: 7,793 rows, final April 2018 release (frozen upstream by USDA
  design — it will never update). Mean **82.7 nutrient values/row** (644k
  nutrient rows total — the deepest nutrition source in the program) and
  portions on 7,533 rows (14,449 portion rows). Required for generic-
  ingredient coverage because Foundation alone is too sparse in spices,
  sauces, and prepared staples.

### Barcode overlap with the current catalog

Measured by streaming all 434k branded GTINs against the seeded catalog's
upc12/upc14 values:

| Matching policy | FDC rows matching existing catalog |
|---|---|
| Exact string (no normalization) | 30,577 |
| Numeric normalization (strip leading zeros) | 34,780 |

**4,203 products — 12% of the overlap — match only after normalization.**
Exact-string matching would silently forfeit them; naive numeric stripping
collapses genuinely different barcode lengths into false collisions.

### Current catalog baseline (harness: `tools/catalogbench`)

Measured against the real migrated+seeded database (106,065 items, 8,787
brands, 413 ingredients) in an isolated testcontainer:

| Metric | Baseline |
|---|---|
| Search precision@5 | **0.34** |
| Search precision@10 | 0.33 |
| Search recall@5 / recall@10 | 0.47 / 0.59 |
| Search latency mean / p95 | 37.8 ms / 44.9 ms |
| OCR accepted / suggested / unmatched (16 cases) | 4 / 12 / 0 |
| OCR match latency mean / p95 | 110 ms / 314 ms **per line** |
| OCR snapshot build | 294 ms, +25.5 MiB heap |
| Database total size | 53.4 MiB (item table 39.8 MiB) |
| Nutrient rows | **0** — no item nutrition in the current catalog at all |

Documented pathologies the benchmark reproduces:

- `eggs` search returns L'eggs pantyhose — non-food rows dominate substring
  matching on common food words.
- `cream cheese` top hits are jalapeño poppers and ice cream, not cream
  cheese.
- The same Tuscan heavy cream exists under three different UPCs; Morton
  kosher salt twice — package-variant duplication is already present.
- One catalog row carries the garbage UPC `000000000000`.
- Broad-term match counts (`cheese` 776 rows, `chicken`, `milk`…) already
  strain the unbounded in-memory OCR matcher: **110 ms mean per recipe line**
  — a 15-line recipe costs ~1.7 s of CPU in one request, and the OCR snapshot
  holds the entire catalog in memory. This scales linearly with catalog
  growth: activating ~400k additional rows without the Phase 2 infrastructure
  would multiply matcher cost roughly 5×.

## Decisions

### D1 — Barcode normalization: zero-padded GTIN-14 canonical, raw preserved

FDC GTINs arrive as strings of inconsistent length (11–14 digits commonly,
plus noise). The catalog's own `upc12`/`upc14` pair is already two padded
views of one product.

Policy:

- Canonical match key: digits-only value **left-padded with zeros to 14**
  (GS1 GTIN-14). Padding is injective — distinct source barcodes never
  collide under it. Numeric stripping is rejected for exactly that reason.
- The raw source value is stored verbatim in provenance (`item_source`)
  alongside the normalized key.
- Non-numeric or implausibly short/long source values are quarantined as
  conflicts, never silently dropped or coerced.
- Existing `upc12`/`upc14` columns remain for compatibility; new matching
  logic compares padded forms. The migration path for existing rows is a
  normalizing backfill, not a destructive rewrite.

### D2 — Conflict resolution: FDC wins for catalog-sourced rows

When the same product (same normalized GTIN) exists in both catalogs:

- The existing row is **enriched, never deleted, never re-keyed** — user
  references (pantry, grocery, recipes) are untouched.
- Field-level values from the old seed (name normalization, brand, serving,
  nutrients, ingredients statement, category) yield to FDC values when they
  conflict. Superseded values are recoverable through provenance, not lost.
- User-submitted rows and manually corrected fields are user-sovereign: they
  are flagged for review instead of overwritten, even when they conflict
  with FDC.

### D3 — Duplicate/variant policy: group, don't merge

32k duplicate clusters in FDC are mostly legitimate package variants (size,
count, multipack) — but raw display would drown users in near-identical
rows.

Policy:

- Variants remain separate rows (they have distinct barcodes and distinct
  serving metadata — merging loses real information).
- Search groups by normalized description+brand for display: one canonical
  hit per cluster with variant count, expanding on demand.
- The canonical representative is the row with the richest metadata
  (ingredients statement + household serving + most recent publication).

### D4 — Nutrient panel: full, measured, chunked

Owner decision: full label panel.

- Measured cost: ~5.96M nutrient rows for branded alone, ~640 MiB
  table+index estimate. This will be validated empirically in Phase 1/3
  staging — the estimate is rough, and partial panels are the fallback if
  rehearsal blows the resource envelope.
- Import writes in chunks with per-chunk transactions; nutrient rows are the
  bulk of import volume.
- Foundation/SR Legacy nutrient detail feeds the *ingredient* nutrition
  layer (Phase 4), not item rows.

### D5 — Display names: compose, don't trust raw casing

FDC descriptions are manufacturer-caps with artifacts (duplicated tokens:
`GRANOLA, CINNAMON, RAISIN, CINNAMON, RAISIN`). `brandOwner` is often a
corporation, not the shelf brand.

Policy:

- Store raw description, brand owner, brand name, and subbrand verbatim in
  provenance.
- Display name is composed: normalized-title-case description with duplicate
  trailing tokens collapsed, brand presentation resolved per-row from the
  best available of subbrand/brandName/brandOwner.
- Composition rules are deterministic and testable, tuned in Phase 3 with
  before/after benchmark evidence — not invented here.

### D6 — Non-food classification

- FDC rows are food by construction (import scope already filters to
  GTIN-bearing US food rows).
- Existing catalog rows get a classification pass (household/beauty/pet/
  cleaning vs food) driven by keyword/category heuristics, applied as data —
  not deletion.
- Food-first search ranking penalizes classified non-food for food-typical
  queries; the rows remain fully searchable and usable.

### D6b — Legacy-row deprecation with reactivation paths (owner-amended)

Existing rows **neither covered by FDC nor referenced by any user data**
(pantry, grocery, recipe, meal-plan, event, or household override) are
*deprecated* — hidden from default search, never deleted. Deprecation is a
reversible state, and every deprecation path has a reactivation path:

- **Exact barcode scan/lookup always surfaces deprecated rows.** Scanning a
  physical product is strong evidence it exists; the lookup hit reactivates
  the row.
- **Search offers an explicit "include legacy items" option** (checkbox or
  equivalent) that expands the search space on demand.
- **The manual add-item flow always checks deprecated rows.** Duplicate
  detection at creation time includes them, and matching one reactivates it
  instead of duplicating it — without this, deprecation would slowly fork
  the catalog into visible and shadow copies of the same products.
- User-referenced rows are never deprecated, however poor their data.
- Deprecation applies to whole rows; it is not a quality judgment on any
  particular field. The state is batch-auditable: every deprecated row
  carries the import-batch provenance that deprecated it, so the policy can
  be revisited or reversed wholesale.

**Implementation refinement (LEN-199, documented for owner review):** the
deprecation population is precisely (a) rows **with a barcode** that no FDC
batch covers, plus (b) **non-food-classified** rows regardless of barcode,
minus anything user-referenced. **Barcode-less food rows are classified but
never deprecated.** Rationale: coverage is established by barcode matching,
and Foundation/SR Legacy — the FDC datasets that cover generic foods — carry
no barcodes, so barcode-less staple rows ("salt", "whole milk") can never
prove coverage. Those rows are exactly the ingredient substrate recipe
matching and OCR depend on (LEN-198's ingredient-first ordering), and they
are not the noise population: the search pollution comes from barcode-bearing
product rows. Name-based coverage matching against ingredient descriptions
("Salt, table, iodized" vs "salt") is too unreliable to deprecate on. The
exempt population is counted separately in the activation report
(`deprecationExempt`) so the decision is reviewable with real numbers, and
deprecation remains reversible wholesale.

### D7 — OCR/matching must be bounded before activation

The 110 ms/line baseline at 106k items is already marginal. Activating four
times more rows without database-side candidate selection is not acceptable.

Policy (restating the hard gate): Phase 2 infrastructure — indexed
normalized text, trigram or full-text preselection, strict candidate caps,
ingredient-alias-first resolution — lands and is benchmark-proven before any
user-visible branded activation.

## Open items deliberately left to later phases

- Exact serving-unit normalization table (`GRM`/`GM`/`g`…) — Phase 3, with
  the unit-seed conventions already in the repo.
- Update cadence for future FDC releases — the batch/provenance model is
  designed for repeat imports; the first repeat-import drill is a Phase 6
  rehearsal item.
- Ingredient-statement parsing depth (multi-ingredient composition vs
  allergen evidence only) — Phase 5 scope, explicitly not a composition
  graph.
