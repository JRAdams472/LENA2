# FDC ingredient minting — operator runbook (LEN-230 P1)

This is the operator procedure for the mint pass: creating catalog
ingredients for canonical USDA foods that the mapping pass
(`fdc-mapping-operator.md`) could not match — rows left in
`review_state = 'no_match'`. It runs **after** the map pass and reuses its
canonicalization, representative-selection, and alias machinery.

Where the map pass never creates ingredients (the starter catalog is its
fixed target), the mint pass is the one place new catalog rows come from.
Everything is deterministic, provenance-tracked, and idempotent.

## What the mint pass does

One run of `lena ops mint`:

1. Loads every source row still in `review_state = 'no_match'`.
2. Groups rows by canonical identity: preparation state collapses (raw /
   cooked / braised / frozen are the same food), and institutional spec
   noise collapses with it — USDA grade/trim permutations ("separable lean
   only, trimmed to 0\" fat, choice" vs "select") and cooking-method
   segments ("dry heat") are neither preparation nor culinary identity, so
   a beef cut is one ingredient no matter how many spec rows describe it.
   Variety and form survive: brown rice and white rice stay distinct.
3. Mints one ingredient per distinct food. Display names are built from
   the raw surface forms of the comma-inverted USDA segments — never the
   singularized match tokens — so they read the way a cook would write
   them ("Rice, white, long-grain" -> "white long grain rice"). Hypernym
   containers invert fully ("Fish, salmon, atlantic, wild" -> "salmon
   atlantic wild").
4. Folds into an existing ingredient when the normalized name collides —
   starter catalog rows, hand-minted ingredients, or an earlier group in
   the same run — instead of violating uniqueness.
5. Attaches the group's rows as `auto_mapped`, then applies the mapping
   pass's machinery verbatim: one representative row per ingredient (the
   rawest form, Foundation preferred at ties), nutrient panel and portion
   table copied with FDC provenance, alias rows written.

Re-running is safe: the first run leaves no `no_match` rows behind, so a
second run is a no-op (measured: 8 ms in rehearsal). Run it again whenever
new FDC imports arrive.

## Running it

```bash
# Production (inside the app container or via runops on the VPS):
runops mint -report /reports/mint.json
```

## Verifying the report before accepting

- `ingredientsMinted` in the low thousands at most on first run;
  `groupsSkipped` near zero. The 2026-12 rehearsal minted 3,017
  ingredients from 4,921 no-match rows, folded 86 collisions, skipped 0.
- A second run must mint nothing (`noMatchRowsScanned: 0`).
- Spot-check names in `mintedIngredients`. Expect spec-sheet artifacts on
  manufactured foods (infant formula, fast-food sandwiches) — they are
  review candidates, not emergencies: rows are reversible through the
  ingredient merge/delete tooling and the nutrients are correct regardless
  of how the name reads.
- Rows describing non-food analogues or branded products were already
  `rejected` by the map pass and never reach minting.

## Known limitations

- **The USDA archives do not cover every food.** "Matzo meal" has no
  canonical Foundation/SR Legacy row at all (only matzo crackers, which
  map onto the crackers ingredient) — foods like it can only gain
  nutrition through the branded-item chain or manual entry, never from
  minting. Check coverage expectations accordingly.
- Brand detection inherits the map pass's heuristics: manufacturer names
  without ALL-CAPS tokens or possessives ("Pepperidge Farm" in mixed case)
  slip through as ingredients rather than being rejected. Cosmetic — the
  fix is a merge in the ingredient admin tooling.
