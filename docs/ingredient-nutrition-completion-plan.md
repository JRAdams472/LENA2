# Ingredient Nutrition Completion Plan

> **Linear parent:** TBD — created after this document, per project workflow.
> **Origin:** post-launch review of the matzo-meal gap (LEN-228/LEN-229 era).
> The catalog enrichment megaplan mapped USDA rows onto *existing*
> ingredients only; foods with no ingredient row yet were left unmapped, and
> hand-created ingredients start nutritionally empty. This plan closes both
> ends: bulk creation for everything USDA already knows, and a guided
> nutrient-attaching flow every time a human mints an ingredient.

## Measured baseline (production rehearsal, 2026-12-13)

- 8,217 USDA Foundation/SR Legacy source rows scanned by the map pass.
- 2,273 rows auto-mapped onto **288 of 413** starter ingredients (3,420
  nutrient rows, 549 portion rows, 528 aliases).
- **4,921 rows `no_match`** — canonical foods with no ingredient at all.
  They canonicalize to a much smaller set of distinct foods (raw/cooked/
  form variants collapse), but that set is still large: most of the USDA
  canonical catalog is absent from LENA's ingredient layer.
- Ingredients created inline by users start with zero nutrient data and
  can only resolve through branded fallbacks — if any are linked.

## Resolution-chain context (why this matters)

Per recipe line, nutrition resolves in order:

1. the ingredient's own panel (`inventory.ingredient_nutrient`, per-100g);
2. the line's explicit preferred brand;
3. the representative chain (household usual → first linked item);
4. otherwise honestly unmeasured mass.

Every ingredient that gains a panel upgrades every recipe using it from
fallback-or-nothing to level 1 — no per-line work needed.

## Phase 1 — Bulk: mint ingredients for unmapped USDA canonical foods

**Goal:** every distinct canonical food in the SR Legacy/Foundation archives
gets an ingredient with panel, portions, and aliases — once, auditably.

Scope:

- Extend the fdcmap engine with a creation pass (new `ops` subcommand or
  `map -create-missing` flag): group `no_match` rows by canonical identity
  (the existing `ParsedDescription.IdentityTokens` machinery — raw/cooked/
  preparation modifiers already collapse; variety/cut/form distinctions
  survive), then per distinct identity:
  - get-or-create the ingredient by normalized canonical name (never
    duplicates an existing row — a collision becomes a mapping instead);
  - select the lowest-penalty representative row;
  - copy its nutrient panel + portions, write canonical aliases, record
    FDC provenance exactly as the existing apply pass does.
- Guardrails from the megaplan survive: branded rows, disqualified
  analogues (imitation/meatless), and non-food rows never mint; ambiguous
  identities stay in the review queue rather than polluting the catalog.
- Machine-readable report: identities examined, ingredients minted,
  collisions folded into mappings, rows still unmapped with reason codes.
- Rehearse against the production-copy database first; measure the
  resulting coverage (`withNutrientPanel / total`).

Acceptance:

- Rehearsal report shows the minted-ingredient count, collision count, and
  post-pass coverage; artifact is idempotent across a second run.
- Spot-check sample (20 random minted ingredients) shows correct names,
  panels, portions.
- Integration tests: mint path, collision-fold path, guardrail exclusions.
- Production runbook updated with the one-shot command.

## Phase 2 — Runtime: direct USDA match on manual ingredient creation

**Goal:** an ingredient minted by a user never stays empty when USDA
already knows the food.

Scope:

- Server-side hook in ingredient creation (the member-facing
  `getOrCreateIngredient` path): when a **new** ingredient is minted,
  canonicalize its name with the fdcmap machinery and scan unmapped (or
  all) Foundation/SR Legacy source rows for a direct canonical match.
  - Hit → copy the representative panel + portions + aliases in the same
    transaction; provenance recorded as FDC-derived.
  - Miss → nothing; the ingredient stays empty and honest.
- The GraphQL response gains enough metadata for the client to know which
  case happened (`created: Boolean`, `nutritionAttached: Boolean` or a
  small payload object) so the UI only opens the guided popup (P3) when
  creation happened **and** no nutrition attached.
- ~~Matzo meal becomes the canonical regression test~~ — **corrected by
  the P1 rehearsal discovery**: the USDA archives contain no canonical
  matzo meal food at all (only matzo crackers), so it can never
  direct-hit. The regression tests use synthetic archive rows instead;
  matzo meal is the P3/P4 path's canonical case.

Acceptance:

- Integration tests: direct-hit creation carries a panel; miss creates a
  bare ingredient; existing-ingredient dedupe never re-copies.
- No measurable latency regression on the create path (the scan is over a
  few thousand indexed rows, single query).

## Phase 3 — Guided popup: pick a branded nutrient source

**Goal:** when USDA can't help, the user is offered the next-best thing at
the moment of creation — not three screens later.

Scope:

- After inline creation without attached nutrition, the recipe editor
  (and the admin ingredients page, if creation exists there) opens a small
  dialog: *"No nutrition data found for X"* with branded-item search
  results matching the ingredient name.
- Picking one **pulls its nutrient panel onto the ingredient** (copied as
  curated rows with item provenance, so every future recipe line resolves
  at level 1) and links the item to the ingredient — the representative
  chain then agrees with the panel.
- Skipping is frictionless: the ingredient stays empty and honest, and the
  dialog never nags again for the same ingredient in the same session.
- Permission design: `getOrCreateIngredient` is already member-facing and
  ingredients are global rows, so nutrient curation follows the same
  precedent — member-writable, provenance-stamped. Revisit if multi-tenant
  hosting ever materializes.

Acceptance:

- Jest: popup appears on the no-nutrition creation path, not on the
  direct-hit path; selecting an item writes the panel + link; skip path
  leaves nothing behind.
- Playwright proof of all three branches (match, no-match-with-items,
  no-match-at-all).

## Phase 4 — Manual nutrient entry window

**Goal:** the last resort is first-class: when nothing can be pulled, the
cook can write the panel themselves.

Scope:

- New `setIngredientNutrients` mutation (ingredient-scoped sibling of the
  item mutation that survived the Food Nutrients page removal) — validated
  nutrient ids, per-100g basis, provenance `curated`.
- A nutrient entry dialog: nutrient rows with units from `nutrient_type`,
  add/remove rows, amounts per 100 g. Reused from the P3 popup's
  no-matches branch and reachable later from the ingredient admin surface
  so panels can be corrected after the fact.
- Portions stay out of scope for the manual window (count/volume lines for
  a hand-entered ingredient honestly report as unmeasurable until portion
  data exists) — noted in the dialog copy.

Acceptance:

- GraphQL integration tests for the mutation (write, replace, validation
  errors).
- Jest + Playwright proof of the manual window end-to-end: create
  ingredient with no matches → open window → enter calories/protein →
  recipe editor nutrition dialog shows the values.

## Non-goals

- No changes to the branded item catalog or its import pipeline.
- No nutrient editing for branded items (that surface decision is already
  settled — item panels are display-only post-LEN-226).
- No auto-creation on search-as-you-type: only deliberate creation runs
  the match/attach flow.
- Mobile parity — the guided popup and nutrient window are web surfaces
  for now; filing a follow-up ticket.

## Sequencing note

P1 first because it shrinks every downstream path: after the bulk pass,
most real creations hit P2's direct match and P3/P4 become rare-but-needed
fallbacks. P2 before P3 because the popup's trigger condition depends on
the creation-response metadata P2 introduces.
