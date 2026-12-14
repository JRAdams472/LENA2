# FDC product-to-ingredient linking — operator runbook (P5)

This is the operator procedure for megaplan Phase 5: deterministic
high-precision linking of catalog items to their dominant ingredient,
allergen evidence extraction from ingredient statements, and the review
queue for rows the engine refuses to decide. It runs **after** the P3
activation runbook (`fdc-activation-operator.md`) so activated branded
rows carry the category/statement evidence the linker uses.

Everything here is deterministic and reversible. The engine never
overwrites a human decision — not curated seed links, not admin links,
not household overrides — and machine-derived allergen evidence reaches
user-facing flags only through the existing admin review queue.

## What the linking pass does

One run of `tools/fdclink`:

1. Loads the active ingredient catalog with its P4 alias table.
2. Scans every non-deprecated catalog item whose `ingredient_id` is NULL
   (already-linked rows are skipped by construction).
3. Decides each item by deterministic rules, in precedence order:
   - **exact_name** — the normalized product name (brand prefix and
     trailing pack/size/form noise stripped) equals an ingredient name or
     alias.
   - **single_ingredient_statement** — the ingredients statement has
     exactly one term matching an ingredient, consistent with the name.
   - **head_dominance** — the ingredient's tokens form the tail of the
     product name ("Guida's Whole Milk" -> milk). Multi-token candidates
     win on specificity ("jasmine rice" beats "rice"). Compound-food
     guards block the classic false links: "coconut milk" never links
     dairy milk, "cocoa butter" never links butter.
   - Anything weaker — a head match on a long marketing name without
     corroborating category/statement evidence, multiple tied candidates,
     statement-first dominance — goes to the **review queue**, never
     auto-links.
4. Writes accepted links with `ingredient_link_source = 'auto_p5'`. The
   UPDATE itself carries `WHERE ingredient_id IS NULL`, so even a
   concurrent human edit can never be overwritten.
5. Replaces the review queue wholesale: rows now decided leave it, rows
   still undecided are refreshed.
6. Parses every ingredient statement in the catalog and proposes allergen
   flags into `allergen_suggestion` with `source = 'statement_p5'`,
   rationale carrying the clause and matched term. Proposals skip
   allergens already covered by a direct item flag or the linked
   ingredient's flags — the runtime union makes those redundant.

The pass is idempotent: a second run auto-links zero rows and stacks no
duplicate suggestions (the partial unique index on open proposals).

## Provenance model

`inventory.item.ingredient_link_source`:

| value    | meaning                                              |
|----------|------------------------------------------------------|
| curated  | pre-existing link at migration time — human-driven   |
| admin    | written through the admin UI or review resolution    |
| auto_p5  | written by the deterministic linker                  |
| NULL     | no link                                              |

Household overrides (`userprefs.household_item_ingredient`) are a separate
table the engine never writes — the never-overwrite guarantee is
structural, not a code path that could regress.

## Running it

```
go run ./tools/fdclink -dsn postgres://... -report out/link-report.json
```

The report carries counts by rule, review reasons, statements parsed,
suggestions written, and duration.

## Measuring precision and coverage

`tools/fdclinkrehearse` is the evidence harness. Against a database with
the full seed catalog it runs the pass twice and emits:

- precision vs. the hand-labeled sample (`tools/fdclinkrehearse/labels.go`)
- linked coverage before/after, by-rule breakdown, review queue size
- idempotency proof (second run must auto-link zero)
- the curation artifact: the full review queue with candidates, exported
  as JSON for offline human curation

```
go run ./tools/fdclinkrehearse -dsn postgres://... -out outdir
```

The curation artifact is operational — regenerate it against the target
database when curating; do not commit database snapshots to the repo.

### P5 evidence at full seed-catalog scale (106,065 items)

- 4,302 items auto-linked, **precision 1.000** on the hand-labeled
  sample — zero wrong links
- recall 0.333 on the sample's positive rows: misses are dominantly
  genuine hard cases (word-order inversion "Refried Red Beans", flavor
  suffixes "Hot & Spicy", source misspellings "Jazmine"), and half of
  them land in the review queue rather than going invisible
- review queue: 6,869 rows — the human curation workload, visible in
  admin UI at Inventory -> Link Review
- coverage 0% -> 4.1% of the catalog; the catalog is dominated by
  composite and non-food products for which no-link is the CORRECT
  outcome, so coverage is bounded by the linkable population, not the
  catalog size
- second run: zero new links — exact convergence

## Operating the review queue

The queue renders in the admin UI (Inventory -> Link Review). Each row
shows the item, the reason, and candidate ingredients:

- **Accept** a candidate — writes the catalog link with 'admin'
  provenance.
- **Correct…** — pick any catalog ingredient beyond the candidates.
- **Dismiss** — the product is not a single ingredient (composite,
  prepared, non-food). Dismissal is not permanent: a future linker run
  may re-queue the row if its evidence changes, which is correct —
  dismissal is a judgment about current evidence.

The queue is also queryable directly:

```
SELECT i.name, r.reason, r.candidates FROM inventory.item_link_review r
JOIN inventory.item i ON i.item_id = r.item_id ORDER BY r.reason, i.name;
```

## Allergen evidence

Statement-derived proposals land in the same review queue admins already
use (Inventory -> Allergen Suggestions), source `statement_p5`, with the
clause and matched term as rationale. Accepting writes the flag under the
reviewer's attribution exactly like LLM proposals. The parser is
conservative by design — coconut milk is not dairy, nutmeg is not tree
nuts, cocoa butter is not butter — and a conservative miss is honest
because the resolution model treats missing data as "no information",
never "safe".

## Rollback

Migration 0067 down: clears auto_p5 links (curated/admin survive), drops
the review queue, removes statement-sourced suggestions, restores the
allergen-suggestion source constraint. The pre-P5 linkage state is
restored exactly.

## Known limitations

- Word-order inversions ("Refried Red Beans" vs. ingredient "refried
  beans") do not link — contiguous-tail matching is the precision
  mechanism, and relaxing it is where false links live.
- Percent-claims and flavor suffixes ("100% Italian", "Hot & Spicy")
  block tail matching; affected rows fall to no-link rather than the
  review queue when no ingredient tail survives. This is the recall
  frontier — safe to improve, dangerous to relax blindly.
- Seed rows carry no category/statement evidence, so long marketing names
  can never auto-link on name tokens alone — they queue for review.
  Activated branded rows corroborate with FDC category and statement.
