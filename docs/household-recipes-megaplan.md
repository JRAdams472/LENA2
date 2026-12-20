# Household Recipes Megaplan — Public/Private Recipe System

> **Status: PROPOSED** — planning artifact. No implementation has started.
>
> **Linear:** [LEN-252](https://linear.app/jradams472-lenna/issue/LEN-252/household-recipes-publicprivate-recipe-system-with-approval-pipeline) parent →
> [LEN-253](https://linear.app/jradams472-lenna/issue/LEN-253) P1 data model ·
> [LEN-254](https://linear.app/jradams472-lenna/issue/LEN-254) P2 member editing ·
> [LEN-255](https://linear.app/jradams472-lenna/issue/LEN-255) P3 consumption ·
> [LEN-256](https://linear.app/jradams472-lenna/issue/LEN-256) P4 submission/review ·
> [LEN-257](https://linear.app/jradams472-lenna/issue/LEN-257) P5 mobile

## Objective

Today the recipe catalog is monolithic: one shared canonical table, all writes
`@admin`-gated, no visibility scoping anywhere. Members of a household cannot
add recipes at all — their only creative outlet is the per-household tweak
delta on an existing public recipe.

This plan introduces a **public/private visibility system** for recipes:

1. **Household members add recipes manually** (no scan access — scans stay
   admin-only). New recipes are born **private**, visible only to the
   creator's household.
2. **Private recipes are first-class**: they plan meals, drive grocery
   lists, copy into events, price nutrition, and accept tweaks exactly like
   public ones.
3. **Submission for public approval**: any member can submit their
   household's private recipe. It lands in the admin pending-review surface
   alongside items/brands/bottles. Approval converts the recipe **in place**
   to public canonical — identity preserved, so meal plans, events, and
   grocery references survive the transition untouched. Rejection returns
   it to private with a reason.

## Current state (verified against schema + migrations)

- `recipe.recipe` — no household column, `name` globally `UNIQUE`. All of
  `createRecipe`/`updateRecipe`/`deleteRecipe` are `@admin`.
- `recipe.recipe_delta` (LEN-25) — one tweak set per (recipe, household);
  targets canonical recipes only. Deltas are the customization path for
  recipes a household does **not** own; private recipes are edited directly
  and never need deltas.
- The moderation template exists on `inventory.item` (migration 0020):
  `status pending/approved/rejected` defaulting to `approved`,
  `submitted_by_user_id`, `approved_by_user_id`, `approved_at`. Items stay
  visible to their submitter while pending; rejected rows hide from
  everyone. This plan mirrors that shape, with one twist: recipe visibility
  is **household-scoped**, not submitter-scoped.
- The scan-import pipeline (`recipe.recipe_import`, migration 0023/0062) is
  admin-only end to end and **stays that way** — members get manual entry
  only. The per-household scan quota (LEN-147) is unaffected.
- Consumers reference `recipe_id` with no visibility awareness: meal slots
  (0007), events (copies via `syncEventRecipe`), grocery lines, ratings,
  favorites, recommendations, analytics.

## Key design decisions

1. **One table, nullable household.** `recipe.recipe` gains
   `household_id` (NULL = public canonical) and a moderation `status`.
   Private recipes are not a separate species — same rows, same foreign
   keys, same consumption paths. This is what makes "usable in meal plans
   whether public or private" nearly free.
2. **Approval converts in place.** `household_id → NULL`,
   `status → approved`. The recipe keeps its ID; every meal slot, event
   copy source, grocery line, rating, and favorite survives. Post-approval,
   the owning household customizes via deltas like everyone else.
3. **No deltas on private recipes.** A household edits its own recipes
   directly. The delta system stays scoped to public canonical recipes —
   no dual write paths.
4. **Name uniqueness relaxes per scope.** The global `UNIQUE` on name
   becomes two partial unique indexes: names unique among public recipes,
   and unique within a household for private ones. Two households may both
   have a private "Grandma's Soup"; neither collides with a public recipe
   of the same name until submission — at which point an admin rename is
   part of approval.
5. **Pending recipes lock for editing.** A submission under review is a
   stable target — the household sees it read-only with a "pending" badge
   and may **rescind** to resume editing. Rejection unlocks it back to
   private with the admin's reason attached.
6. **Visibility rule, one sentence:** a recipe row is visible iff
   `household_id IS NULL` (public) **or** `household_id = caller's
   household`. Rejected rows remain visible to their household (unlike
   items — the household owns the content; rejection only blocks
   publication). No row is ever visible across households.
7. **Analytics stay public-only.** Cross-household aggregates
   (recommendations, trending, selection counts) count public rows only —
   private recipes must not leak into other households' discovery surfaces,
   not even as statistics.

## Execution phases

### Phase 1 — Data model + visibility scoping (backend)

Branch `LEN-253-household-recipes-p1`.

- Migration: `household_id`, `status` (`private`/`pending`/`approved`/
  `rejected`; existing rows backfill `approved` + NULL household),
  `submitted_by_user_id`, `approved_by_user_id`, `approved_at`,
  `rejection_reason`; drop global unique, add partial unique indexes.
- sqlc regeneration; a single visibility query filter applied to **every**
  recipe read path: list, search, autocomplete, get, recommendations,
  ratings aggregation, category browse, nutrition.
- Schema: `Recipe.household` + `Recipe.status` + `submittedByMe` fields.
- Regression tests: cross-household invisibility, same-household
  visibility, public unchanged.

**Acceptance:** seed data behaves identically (all existing rows public);
a hand-inserted private row is invisible to other households in every read
path enumerated above.

### Phase 2 — Member manual create/edit/delete (web + backend)

Branch `LEN-254-household-recipes-p2`.

- Relax `createRecipe`/`updateRecipe`/`deleteRecipe` from `@admin` to
  member-authenticated, with resolver-level scoping: non-admins create only
  into their own household (always private) and edit/delete only recipes
  their household owns, and only while not pending. Admins unchanged.
- Web: create button for members, "Private" badge on household recipes,
  edit affordances scoped by ownership, recipe list gains a household/
  public grouping or filter.
- Profanity screen on create/update (same screening the scan path uses).

**Acceptance:** a non-admin member creates a recipe end-to-end in the web
UI; it appears only for their household; jest coverage for the permission
matrix (owner-household member, other-household member, admin).

### Phase 3 — Consumption paths end-to-end

Branch `LEN-255-household-recipes-p3`.

- Meal plans: private recipes slot into plans; grocery aggregation carries
  their lines (incl. nutrition line-estimates from LEN-251).
- Events: `syncEventRecipe` copies inherit the source recipe's household
  scope — a private recipe's event copy stays private.
- AI assistant (household Dot): recipe read tools respect the visibility
  filter; a household's Dot may reference its private recipes, never
  another household's.
- Integration tests: plan → grocery → event flow on a private recipe;
  cross-household leak probes in each path.

**Acceptance:** full lifecycle of a private recipe through plan, shop, and
event with zero schema workarounds; leak tests green.

### Phase 4 — Submission + admin review

Branch `LEN-256-household-recipes-p4`.

- Mutations: `submitRecipeForApproval`, `rescindRecipeSubmission`,
  `approveRecipe` (in-place conversion), `rejectRecipe(reason)`.
  Query: `pendingRecipes` for the admin surface.
- Admin UI: recipes join the pending-review surface — review screen shows
  full recipe content, approve/reject with reason.
- Member UI: submit button on owned private recipes, pending/rejected
  badges, rejection reason display, rescind action.
- Notifications: submitter notified on approve/reject (household
  notification system, migration 0030).
- Name-collision handling at approval: admin renames during review when a
  public recipe already holds the name.

**Acceptance:** submit → review → approve round-trip converts a private
recipe to public with references intact (proven by a meal-slot integration
test spanning the transition); reject → edit → resubmit cycle works.

### Phase 5 — Mobile parity

Branch `LEN-257-household-recipes-p5`.

- Mobile create/edit for household recipes, private badges, submit action.
- Verification that mobile recipe lists/detail respect visibility (they
  inherit it from the backend, but the UI must not offer edit affordances
  on foreign recipes).

**Acceptance:** flutter tests for the permission matrix; manual on-device
or emulator walkthrough of create → plan → submit. If no emulator is
available, noted as follow-up per close-out rules.

## Dependency notes

- Phases are strictly ordered: P1's scoping is the foundation; P4 depends
  on P2's edit surface; P5 is parallelizable in principle but lands last
  to keep PRs reviewable.
- LEN-57/LEN-210 (personal deltas) is orthogonal — deltas remain the
  customization path for **public** recipes, unchanged.
- No interaction with the scan-import pipeline; the two intake paths
  (member-manual, admin-scan) converge only inside the admin review
  surface visually, not in data model.

## Out of scope

- Member recipe scanning/OCR (stays admin-only per requirements).
- Cross-household private sharing or recipe "forks" (possible future work;
  the data model does not preclude it).
- Public-recipe edit proposals from members (the delta system already
  covers personal customization; canonical edits remain admin-only).
