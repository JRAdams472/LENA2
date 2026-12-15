# Nutrition & recipe card UX — plan

Parent ticket: LEN-222. Web-only (Flutter mobile parity is a follow-up).

## Product direction (owner decisions, 2026-12-14)

- Recipe tables stay as-is. The recipe card is a **modal popup** opened by
  clicking a recipe — in the recipe list, in the meal planner, anywhere a
  recipe is referenced.
- Recipe card content: title, total time, calories per serving, cuisine,
  dietary flags (vegetarian etc. — from the existing category taxonomy).
- Meal planner produces nutrient totals **per meal and per day**, displayed
  on popup cards — replacing the current primitive bare-text day grid.
- The admin **Food Nutrients** flat grid page is removed entirely —
  nutrients belong to items, they are not a standalone browsable category.
- The **Nutrient Types** page stays (it is reference data the OCR
  label-import pipeline depends on) and is already admin-only in nav;
  verify the page itself rejects direct non-admin access.

## What already exists (no rebuild)

- `recipe.category_group` / `recipe.category` / `recipe.recipe_category` —
  Cuisine, Dietary, Course taxonomy with per-recipe assignments (migration 0035).
- `internal/mealplan/nutrition.go` — dimensional-analysis aggregation
  engine: unit conversion, count-to-mass bridging, portion-gram fallbacks.
- `inventory.food_nutrient` — ~370k materialized FDC panels in production.
- Meal-plan nutrition query + primitive per-day `Paper` card rendering.

## Honesty constraint

Recipe calories are computed from recipe items. Recipes built on enriched
catalog items produce real numbers; recipes with user-created items lacking
nutrient data produce **partial** totals. Every surface must distinguish
complete vs partial — a partial total shown as exact is worse than none.

## Phases

### P1 — nutrition read-model backend (LEN-223)

- GraphQL: per-recipe nutrient totals **per serving**, computed through the
  existing mealplan nutrition engine, with a completeness indicator
  (fraction of ingredient mass covered by nutrient data).
- GraphQL: per-meal nutrient totals for meal-plan slots (same engine,
  same completeness metadata).
- Integration tests: dimensional math already covered; add recipe-serving
  scaling, partial-data cases, empty recipes.

### P2 — recipe card modal (LEN-224)

- Shared `RecipeCardDialog` component: title, total time (prep+cook),
  calories/serving, cuisine, dietary flags, allergy warnings, partial-data
  indicator when nutrition is incomplete.
- Wired into: recipe list (click row/name → modal), meal planner recipe
  references, anywhere recipes are linked.
- Jest tests per coverage floor; playwright screenshot proof.

### P3 — meal-planner nutrition popups (LEN-225)

- Per-meal popup card on each meal slot in the planner.
- Per-day popup card replacing the primitive `Paper` text grid.
- Shared nutrition panel rendering inside popups (label-style summary:
  calories + macros foremost, extended nutrients secondary).
- Empty/partial states designed, not improvised.

### P4 — per-item nutrition panel (LEN-221, re-parented)

- Existing ticket: item-detail nutrition display. Scope narrows to the
  item surface only — per-meal/per-day moved into P3 with the popup design.

### P5 — Food Nutrients page removal (LEN-226)

- Delete `app/member/inventory/food-nutrients/page.tsx` + nav entry +
  docs references.
- Verify Nutrient Types page rejects direct non-admin access (not just
  nav hiding); add guard if missing.
- Keep the underlying GraphQL mutations/queries — `setItemNutrients` and
  item-scoped nutrient reads are how nutrients are edited on items, which
  is the correct surface.

## Out of scope

- Flutter mobile parity (follow-up ticket at close-out).
- Editing nutrition from the cards (read-only display; editing stays in
  the item editor).
