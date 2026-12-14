# FDC ingredient mapping — operator runbook (P4)

This is the operator procedure for megaplan Phase 4: mapping Foundation and
SR Legacy USDA rows onto the curated ingredient catalog, populating
ingredient-level nutrition and portions, and writing the alias table. It
runs **after** the P3 activation runbook (`fdc-activation-operator.md`) and
assumes the Foundation/SR Legacy batches are already staged via the P1/P2
import runbook.

Everything here is deterministic and reversible. Nothing in this phase
creates, renames, or deletes catalog ingredients — the 413-row starter
catalog is the fixed target the mapping lands on.

## What the mapping pass does

One run of `tools/fdcmap`:

1. Scans every staged Foundation/SR Legacy source row.
2. Canonicalizes the USDA description: comma-inverted names are reordered
   ("Cheese, cheddar" -> "cheddar cheese"), preparation and parenthetical
   noise is stripped, plurals normalized (including potato/tomato edge
   cases), and non-generic rows (branded fast food, baby food, distribution
   notes, composite products) are excluded.
3. Matches each row against the ingredient catalog with head-noun anchored
   scoring. Rows whose identity can't be established confidently go to
   `review_state = 'unreviewed'` — nothing low-confidence auto-maps.
   Brand-shaped rows are `rejected` with a reason.
4. Selects one **representative** source row per ingredient: the canonical
   raw/whole form (e.g. "Egg, whole, raw, fresh" for eggs), preferring base
   forms over prepared/cooked/species variants.
5. Copies the representative row's nutrient panel and portion table into
   `inventory.ingredient_nutrient` / `inventory.ingredient_portion` with
   FDC provenance.
6. Writes alias rows: the canonical reordering ("cheddar cheese" for
   "Cheese, cheddar"), number/size variants, and plural forms the starter
   catalog doesn't spell that way. Aliases feed the OCR exact-ingredient
   path.

## Running it

```bash
# Rehearsal first — isolated testcontainer, full archives, measures the
# acceptance evidence (coverage, OCR improvement, idempotency):
go build -o bin/fdcmaprehearse.exe ./tools/fdcmaprehearse
./bin/fdcmaprehearse.exe \
  -foundation /path/FoodData_Central_foundation_food_json_*.zip \
  -srlegacy  /path/FoodData_Central_sr_legacy_food_json_*.zip \
  -out fdc-report/maprehearsal.json

# Production pass (after the rehearsal evidence is reviewed):
go run ./tools/fdcmap -dsn postgres://... -operator you -report fdc-report/p4-mapping.json
```

The pass is idempotent: re-running converges without duplicating rows. The
report JSON captures every number — rows scanned, auto-mapped, review-
queued, rejected, representatives chosen, nutrient/portion/alias rows
written, and the list of unmapped ingredients.

## Reviewing the queue

Rows in `review_state = 'unreviewed'` are ambiguous-but-plausible mappings
the rules refused to decide — e.g. a source row whose tokens match two
ingredients with no head-noun anchor to break the tie. Query them:

```sql
SELECT s.fdc_id, s.description, s.review_reason
FROM inventory.ingredient_source s
WHERE s.review_state = 'unreviewed'
ORDER BY s.review_reason, s.description;
```

The review workflow is deliberately manual SQL in this phase (the megaplan
makes the admin surface conditional): an operator who confirms a mapping
sets the row's `ingredient_id` and `review_state = 'reviewed'`, or
`'rejected'` with a reason. The representative/nutrient/portion population
is idempotent and re-runnable, so re-running `tools/fdcmap` after reviews
picks up confirmed rows.

## What changes for users

Nothing visible in this phase — no new screens. The effects are behavioral:

- Recipe-import OCR matches lines it previously missed: USDA canonical
  phrasing ("flour, all-purpose"), number/size variants ("1 large egg"),
  and plural forms now hit the exact-ingredient path through aliases.
- Meal-plan nutrition aggregation covers ingredient-only lines: a line
  keyed by ingredient with no branded item now resolves through the direct
  ingredient nutrient panel instead of being skipped. Count-unit lines
  ("2 each eggs") bridge through ingredient portions ("large" = 50 g).
  Branded lines are unchanged; mixed plans aggregate both.

## Reversal

`inventory.ingredient_nutrient`, `ingredient_portion`, and
`ingredient_alias` are pure P4 tables — migration 0066's down drops them.
The mapping linkage lives in `ingredient_source` columns added by
migration 0063 (`ingredient_id`, `is_representative`, `review_state`,
`review_reason`); clearing them is a plain UPDATE and loses only the
mapping, never source data:

```sql
UPDATE inventory.ingredient_source
SET ingredient_id = NULL, is_representative = false,
    review_state = 'unreviewed', review_reason = NULL;
```
