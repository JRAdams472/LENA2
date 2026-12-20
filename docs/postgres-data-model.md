# LENA — PostgreSQL Data Model

## 1. Schema Layout

Each domain lives in its own PostgreSQL schema to keep boundaries explicit:

```sql
CREATE SCHEMA IF NOT EXISTS identity;
CREATE SCHEMA IF NOT EXISTS inventory;
CREATE SCHEMA IF NOT EXISTS wine;
CREATE SCHEMA IF NOT EXISTS recipe;
CREATE SCHEMA IF NOT EXISTS mealplan;
CREATE SCHEMA IF NOT EXISTS grocery;
```

## 2. SQL Server → PostgreSQL Type Mapping

| SQL Server | PostgreSQL |
|---|---|
| `INT IDENTITY(1,1)` | `BIGSERIAL` |
| `DATETIME2` | `TIMESTAMPTZ` |
| `DECIMAL(10,2)` | `NUMERIC(10,2)` |
| `DECIMAL(5,2)` | `NUMERIC(5,2)` |
| `TINYINT` | `SMALLINT` (with `CHECK 0..255` where needed) |
| `BIT` | `BOOLEAN` |
| `NVARCHAR(n)` | `VARCHAR(n)` or `TEXT` |

## 3. Identity

```sql
CREATE TABLE identity.users (
    user_id             BIGSERIAL PRIMARY KEY,
    provider            VARCHAR(50) NOT NULL DEFAULT 'google',
    external_subject    VARCHAR(255) NOT NULL,
    email               VARCHAR(320) NOT NULL,
    display_name        VARCHAR(200),
    is_active           BOOLEAN NOT NULL DEFAULT TRUE,
    last_login_at       TIMESTAMPTZ,
    role                TEXT NOT NULL DEFAULT 'member',
    first_name          VARCHAR(100),
    last_name           VARCHAR(100),
    backup_email        VARCHAR(320),
    household_id        BIGINT REFERENCES household.households(household_id),
    is_searchable       BOOLEAN NOT NULL DEFAULT TRUE,
    household_role      VARCHAR(20) NOT NULL DEFAULT 'member'
        CHECK (household_role IN ('owner','admin','member')),
    birthdate           DATE,
    created_by          VARCHAR(100) NOT NULL,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by          VARCHAR(100),
    updated_at          TIMESTAMPTZ,
    UNIQUE (provider, external_subject)
);
CREATE INDEX idx_users_email ON identity.users (email);
CREATE INDEX idx_users_household ON identity.users (household_id);
```

`users.household_id` is the **active-household pointer**, not the
membership record — it selects which of the user's households currently
scopes their pantry, plans, lists, events, and notification feed, and
`users.household_role` mirrors their role in that household. Membership
itself lives in `household.household_member` (migration `0053`), which a
user can appear in many times:

```sql
CREATE TABLE household.household_member (
    household_id BIGINT NOT NULL REFERENCES household.households(household_id) ON DELETE CASCADE,
    user_id      BIGINT NOT NULL REFERENCES identity.users(user_id) ON DELETE CASCADE,
    role         VARCHAR(20) NOT NULL CHECK (role IN ('owner','admin','member')),
    created_by   VARCHAR(100) NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by   VARCHAR(100),
    updated_at   TIMESTAMPTZ,
    PRIMARY KEY (household_id, user_id)
);
CREATE INDEX idx_household_member_user ON household.household_member (user_id);
```

Member lists, per-household roles, and every household guard read
`household_member`; the service layer keeps the `users` pointer and role
in sync on every membership change (`accept`, `leave`, `remove`,
`setActiveHousehold`, role promotions), so existing household-scoped
queries keep working unchanged. `identity` is allowed to read
`household_member` under ADR-005 — the sole documented exception to the
schema-isolation guard.

`users.provider`/`external_subject` hold the *primary* login (the first
sign-in that created the account). Additional provider logins live in
`identity.user_login`, and refresh-token sessions in `identity.session`:

```sql
CREATE TABLE identity.user_login (
    user_login_id    BIGSERIAL PRIMARY KEY,
    user_id          BIGINT NOT NULL REFERENCES identity.users(user_id) ON DELETE CASCADE,
    provider         VARCHAR(50)  NOT NULL,
    external_subject VARCHAR(255) NOT NULL,
    email            VARCHAR(320) NOT NULL DEFAULT '',
    display_name     VARCHAR(200),
    last_login_at    TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (provider, external_subject)
);
CREATE INDEX idx_user_login_user ON identity.user_login (user_id);

CREATE TABLE identity.session (
    session_id    BIGSERIAL PRIMARY KEY,
    user_id       BIGINT NOT NULL REFERENCES identity.users(user_id) ON DELETE CASCADE,
    family_id     BIGINT NOT NULL,
    refresh_hash  BYTEA NOT NULL,           -- SHA-256; raw tokens never stored
    device        VARCHAR(200),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at    TIMESTAMPTZ NOT NULL,
    revoked_at    TIMESTAMPTZ,
    replaced_by   BIGINT,
    UNIQUE (refresh_hash)
);
CREATE INDEX idx_session_user ON identity.session (user_id);
CREATE INDEX idx_session_family ON identity.session (family_id);
```

`provider` is the OIDC issuer URL for OIDC logins (Google, Microsoft,
Facebook) or a short key like `discord` for pure-OAuth2 providers.

## 4. Inventory (catalog + per-user)

```sql
CREATE TABLE inventory.category (
    category_id   BIGSERIAL PRIMARY KEY,
    name          VARCHAR(200) NOT NULL UNIQUE,
    description   VARCHAR(500),
    is_active     BOOLEAN NOT NULL DEFAULT TRUE,
    created_by    VARCHAR(100) NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by    VARCHAR(100),
    updated_at    TIMESTAMPTZ
);

CREATE TABLE inventory.brand (
    brand_id   BIGSERIAL PRIMARY KEY,
    name       VARCHAR(200) NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE inventory.item (
    item_id     BIGSERIAL PRIMARY KEY,
    name        VARCHAR(200) NOT NULL,
    brand_id    BIGINT REFERENCES inventory.brand(brand_id),
    upc12       VARCHAR(12),
    upc14       VARCHAR(14),
    category_id BIGINT NOT NULL REFERENCES inventory.category(category_id),
    unit_id     BIGINT NOT NULL REFERENCES inventory.unit(unit_id),
    -- Catalog-level link to the generic ingredient this item satisfies
    -- (e.g. Green Giant corn → corn). Households can override per item
    -- via userprefs.household_item_ingredient; resolution order is
    -- override → this column → unlinked.
    ingredient_id BIGINT REFERENCES inventory.ingredient(ingredient_id),
    created_by  VARCHAR(100) NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by  VARCHAR(100),
    updated_at  TIMESTAMPTZ,
    UNIQUE (name, brand_id),
    UNIQUE (upc12),
    UNIQUE (upc14)
);

-- Household pantry holding (renamed from inventory.user_item in the
-- household switchover). Favorite is per-user, so it lives in
-- userprefs.user_item_favorite, not on this row.
CREATE TABLE userprefs.household_item (
    household_item_id BIGSERIAL PRIMARY KEY,
    household_id BIGINT NOT NULL REFERENCES household.households(household_id),
    item_id      BIGINT NOT NULL REFERENCES inventory.item(item_id) ON DELETE CASCADE,
    current_qty  NUMERIC(10,2) NOT NULL DEFAULT 0 CHECK (current_qty >= 0),
    min_qty      NUMERIC(10,2) CHECK (min_qty >= 0),
    purchase_at  TIMESTAMPTZ,
    expires_at   TIMESTAMPTZ,
    notes        VARCHAR(500),
    created_by   VARCHAR(100) NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by   VARCHAR(100),
    updated_at   TIMESTAMPTZ,
    UNIQUE (household_id, item_id)
);
CREATE INDEX idx_household_item_item_id ON userprefs.household_item (item_id);

CREATE TABLE userprefs.user_item_favorite (
    user_id    BIGINT NOT NULL REFERENCES identity.users(user_id) ON DELETE CASCADE,
    item_id    BIGINT NOT NULL REFERENCES inventory.item(item_id) ON DELETE CASCADE,
    is_favorite BOOLEAN NOT NULL DEFAULT FALSE,
    created_by VARCHAR(100) NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by VARCHAR(100),
    updated_at TIMESTAMPTZ,
    PRIMARY KEY (user_id, item_id)
);

-- Per-household override of an item's catalog ingredient link
-- ("this item is actually X for us"). Wins over item.ingredient_id.
CREATE TABLE userprefs.household_item_ingredient (
    household_id  BIGINT NOT NULL REFERENCES household.households(household_id) ON DELETE CASCADE,
    item_id       BIGINT NOT NULL REFERENCES inventory.item(item_id) ON DELETE CASCADE,
    ingredient_id BIGINT NOT NULL REFERENCES inventory.ingredient(ingredient_id) ON DELETE CASCADE,
    created_by    VARCHAR(100) NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by    VARCHAR(100),
    updated_at    TIMESTAMPTZ,
    PRIMARY KEY (household_id, item_id)
);

-- "Usual brand" — the item a household reaches for per ingredient,
-- written on brand-picked grocery check-offs.
CREATE TABLE userprefs.household_ingredient_item (
    household_id  BIGINT NOT NULL REFERENCES household.households(household_id) ON DELETE CASCADE,
    ingredient_id BIGINT NOT NULL REFERENCES inventory.ingredient(ingredient_id) ON DELETE CASCADE,
    item_id       BIGINT NOT NULL REFERENCES inventory.item(item_id) ON DELETE CASCADE,
    last_used_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_by    VARCHAR(100) NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by    VARCHAR(100),
    updated_at    TIMESTAMPTZ,
    PRIMARY KEY (household_id, ingredient_id)
);
```

### 4.1 Inventory reference tables

```sql
CREATE TABLE inventory.flavor_profile (
    flavor_id   BIGSERIAL PRIMARY KEY,
    name        VARCHAR(200) NOT NULL UNIQUE,
    is_active   BOOLEAN NOT NULL DEFAULT TRUE,
    created_by  VARCHAR(100) NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by  VARCHAR(100),
    updated_at  TIMESTAMPTZ
);

CREATE TABLE inventory.food_flavor (
    food_id       BIGINT NOT NULL REFERENCES inventory.item(item_id) ON DELETE CASCADE,
    flavor_id     BIGINT NOT NULL REFERENCES inventory.flavor_profile(flavor_id),
    intensity     SMALLINT NOT NULL CHECK (intensity BETWEEN 1 AND 5),
    created_by    VARCHAR(100) NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (food_id, flavor_id)
);

CREATE TABLE inventory.nutrient_type (
    nutrient_id   BIGSERIAL PRIMARY KEY,
    name          VARCHAR(200) NOT NULL UNIQUE,
    unit          VARCHAR(50),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE inventory.food_nutrient (
    food_id      BIGINT NOT NULL REFERENCES inventory.item(item_id) ON DELETE CASCADE,
    nutrient_id  BIGINT NOT NULL REFERENCES inventory.nutrient_type(nutrient_id),
    amount       NUMERIC(10,4) NOT NULL,
    created_by   VARCHAR(100) NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (food_id, nutrient_id)
);

-- Brand-agnostic generic ingredient (e.g. "all-purpose flour"). Branded
-- items exist for barcode scanning; recipes, meal slots and grocery lists
-- can reference an ingredient instead — ingredient_id is the primary ref
-- on those line tables, with item_id kept as an optional preferred brand.
CREATE TABLE inventory.ingredient (
    ingredient_id   BIGSERIAL PRIMARY KEY,
    name            VARCHAR(200) NOT NULL UNIQUE,
    category_id     BIGINT REFERENCES inventory.category(category_id),
    default_unit_id BIGINT REFERENCES inventory.unit(unit_id),
    is_active       BOOLEAN NOT NULL DEFAULT TRUE,
    created_by      VARCHAR(100) NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by      VARCHAR(100),
    updated_at      TIMESTAMPTZ
);

-- Canonical unit of measure shared by every domain. kind enables future
-- unit conversion (volume <-> volume, weight <-> weight); 'count' covers
-- discrete units. Seeds cover common cooking units; unknown inputs are
-- rejected at the BFF layer rather than stored.
CREATE TABLE inventory.unit (
    unit_id      BIGSERIAL PRIMARY KEY,
    name         VARCHAR(50) NOT NULL UNIQUE,
    abbreviation VARCHAR(20),
    kind         VARCHAR(20) NOT NULL DEFAULT 'count' CHECK (kind IN ('volume', 'weight', 'count')),
    is_active    BOOLEAN NOT NULL DEFAULT TRUE,
    created_by   VARCHAR(100) NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by   VARCHAR(100),
    updated_at   TIMESTAMPTZ
);
```

### 4.2 Allergen tracking (migrations `0047_allergen`, `0048_allergen_suggestion`)

```sql
-- The registry every record and flag keys on — seeded with the EU-14 /
-- FDA-9 core set plus dietary entries (corn, gelatin, pork, beef). No
-- hard delete — removal is is_active=false so references stay resolvable.
-- Names collide on whitespace-collapsed, case-folded normalization.
CREATE TABLE inventory.allergen (
    allergen_id BIGSERIAL PRIMARY KEY,
    name        VARCHAR(200) NOT NULL,
    description VARCHAR(500),
    is_active   BOOLEAN NOT NULL DEFAULT TRUE,
    created_by  VARCHAR(100) NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by  VARCHAR(100),
    updated_at  TIMESTAMPTZ
);
CREATE UNIQUE INDEX idx_allergen_name_norm
    ON inventory.allergen (lower(btrim(regexp_replace(name, '\s+', ' ', 'g'))));

-- One member's record in userprefs. kind: 'allergy' (hard warning) |
-- 'dietary' (advisory preference). Rows are personal — each member writes
-- only their own via setMyAllergy; warnings name the member so the rest
-- of the household sees the conflict label.
CREATE TABLE userprefs.user_allergen (
    user_id     BIGINT NOT NULL REFERENCES identity.users(user_id) ON DELETE CASCADE,
    allergen_id BIGINT NOT NULL REFERENCES inventory.allergen(allergen_id) ON DELETE CASCADE,
    kind        VARCHAR(20) NOT NULL CHECK (kind IN ('allergy', 'dietary')),
    created_by  VARCHAR(100) NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by  VARCHAR(100),
    updated_at  TIMESTAMPTZ,
    PRIMARY KEY (user_id, allergen_id)
);

-- Entity flags, kind 'contains' | 'may_contain'. inventory.item_allergen
-- is the same shape keyed on item_id — product-level flags union with
-- the resolved ingredient's rows, never replace them. An empty flag set
-- means "no allergen information" — never "known safe".
CREATE TABLE inventory.ingredient_allergen (
    ingredient_id BIGINT NOT NULL REFERENCES inventory.ingredient(ingredient_id) ON DELETE CASCADE,
    allergen_id   BIGINT NOT NULL REFERENCES inventory.allergen(allergen_id) ON DELETE CASCADE,
    kind          VARCHAR(20) NOT NULL CHECK (kind IN ('contains', 'may_contain')),
    created_by    VARCHAR(100) NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by    VARCHAR(100),
    updated_at    TIMESTAMPTZ,
    PRIMARY KEY (ingredient_id, allergen_id)
);

-- AI flag proposals held for admin review. A partial unique index keeps
-- one pending proposal per (target, allergen); accept writes the flag
-- under reviewed_by_user_id's attribution in the same transaction.
CREATE TABLE inventory.allergen_suggestion (
    allergen_suggestion_id BIGSERIAL PRIMARY KEY,
    recipe_id              BIGINT REFERENCES recipe.recipe(recipe_id) ON DELETE SET NULL,
    target_kind            VARCHAR(10) NOT NULL CHECK (target_kind IN ('ingredient', 'item')),
    ingredient_id          BIGINT REFERENCES inventory.ingredient(ingredient_id) ON DELETE CASCADE,
    item_id                BIGINT REFERENCES inventory.item(item_id) ON DELETE CASCADE,
    allergen_id            BIGINT NOT NULL REFERENCES inventory.allergen(allergen_id) ON DELETE CASCADE,
    kind                   VARCHAR(20) NOT NULL CHECK (kind IN ('contains', 'may_contain')),
    rationale              TEXT,
    status                 VARCHAR(20) NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'accepted', 'dismissed')),
    source                 VARCHAR(20) NOT NULL DEFAULT 'llm' CHECK (source IN ('llm')),
    suggested_by_user_id   BIGINT REFERENCES identity.users(user_id) ON DELETE SET NULL,
    reviewed_by_user_id    BIGINT REFERENCES identity.users(user_id) ON DELETE SET NULL,
    reviewed_at            TIMESTAMPTZ,
    created_by             VARCHAR(100) NOT NULL,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by             VARCHAR(100),
    updated_at             TIMESTAMPTZ,
    CHECK ((target_kind = 'ingredient' AND ingredient_id IS NOT NULL AND item_id IS NULL) OR
           (target_kind = 'item' AND item_id IS NOT NULL AND ingredient_id IS NULL))
);
CREATE UNIQUE INDEX uq_allergen_suggestion_pending
    ON inventory.allergen_suggestion (target_kind, COALESCE(ingredient_id, item_id), allergen_id)
    WHERE status = 'pending';
```

## 5. Wine (catalog + per-user)

```sql
CREATE TABLE wine.country (
    country_id  BIGSERIAL PRIMARY KEY,
    name        VARCHAR(200) NOT NULL,
    iso_code    VARCHAR(3) NOT NULL UNIQUE,
    description VARCHAR(500),
    is_active   BOOLEAN NOT NULL DEFAULT TRUE,
    created_by  VARCHAR(100) NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by  VARCHAR(100),
    updated_at  TIMESTAMPTZ
);

CREATE TABLE wine.region (
    region_id   BIGSERIAL PRIMARY KEY,
    country_id  BIGINT NOT NULL REFERENCES wine.country(country_id),
    name        VARCHAR(200) NOT NULL,
    description VARCHAR(500),
    is_active   BOOLEAN NOT NULL DEFAULT TRUE,
    created_by  VARCHAR(100) NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by  VARCHAR(100),
    updated_at  TIMESTAMPTZ
);

CREATE TABLE wine.type (
    type_id     BIGSERIAL PRIMARY KEY,
    name        VARCHAR(200) NOT NULL UNIQUE,
    description VARCHAR(500),
    is_active   BOOLEAN NOT NULL DEFAULT TRUE,
    created_by  VARCHAR(100) NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by  VARCHAR(100),
    updated_at  TIMESTAMPTZ
);

CREATE TABLE wine.vintage (
    vintage_id  BIGSERIAL PRIMARY KEY,
    year        INTEGER NOT NULL UNIQUE,
    description VARCHAR(500),
    is_active   BOOLEAN NOT NULL DEFAULT TRUE,
    created_by  VARCHAR(100) NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by  VARCHAR(100),
    updated_at  TIMESTAMPTZ
);

CREATE TABLE wine.grape_variety (
    grape_variety_id BIGSERIAL PRIMARY KEY,
    name             VARCHAR(200) NOT NULL UNIQUE,
    description      VARCHAR(500),
    is_active        BOOLEAN NOT NULL DEFAULT TRUE,
    created_by       VARCHAR(100) NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by       VARCHAR(100),
    updated_at       TIMESTAMPTZ
);

CREATE TABLE wine.flavor_profile (
    flavor_profile_id BIGSERIAL PRIMARY KEY,
    name              VARCHAR(200) NOT NULL UNIQUE,
    description       VARCHAR(500),
    is_active         BOOLEAN NOT NULL DEFAULT TRUE,
    created_by        VARCHAR(100) NOT NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by        VARCHAR(100),
    updated_at        TIMESTAMPTZ
);

CREATE TABLE wine.bottle (
    bottle_id       BIGSERIAL PRIMARY KEY,
    type_id         BIGINT NOT NULL REFERENCES wine.type(type_id),
    country_id      BIGINT NOT NULL REFERENCES wine.country(country_id),
    region_id       BIGINT NOT NULL REFERENCES wine.region(region_id),
    vintage_year    INTEGER NOT NULL,
    vineyard        VARCHAR(200),
    abv             NUMERIC(5,2),
    acidity         SMALLINT,
    tannin_level    SMALLINT,
    body            SMALLINT,
    sweetness       SMALLINT,
    oak_integration BOOLEAN,
    bottle_size     VARCHAR(20) NOT NULL DEFAULT '750ml',
    created_by      VARCHAR(100) NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by      VARCHAR(100),
    updated_at      TIMESTAMPTZ
);

-- Household cellar holding (renamed from userprefs.user_bottle in the
-- household switchover; favorite extracted to user_bottle_favorite).
CREATE TABLE userprefs.household_bottle (
    household_bottle_id BIGSERIAL PRIMARY KEY,
    household_id   BIGINT NOT NULL REFERENCES household.households(household_id),
    bottle_id      BIGINT NOT NULL REFERENCES wine.bottle(bottle_id) ON DELETE CASCADE,
    bottle_number  INTEGER,
    quantity       INTEGER NOT NULL DEFAULT 1 CHECK (quantity >= 0),
    purchase_at    TIMESTAMPTZ,
    purchase_price NUMERIC(10,2),
    storage_temp   NUMERIC(5,1),
    location       VARCHAR(100),
    notes          VARCHAR(500),
    created_by     VARCHAR(100) NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by     VARCHAR(100),
    updated_at     TIMESTAMPTZ,
    UNIQUE (household_id, bottle_id)
);

CREATE TABLE userprefs.user_bottle_favorite (
    user_id    BIGINT NOT NULL REFERENCES identity.users(user_id) ON DELETE CASCADE,
    bottle_id  BIGINT NOT NULL REFERENCES wine.bottle(bottle_id) ON DELETE CASCADE,
    is_favorite BOOLEAN NOT NULL DEFAULT FALSE,
    created_by VARCHAR(100) NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by VARCHAR(100),
    updated_at TIMESTAMPTZ,
    PRIMARY KEY (user_id, bottle_id)
);
```

## 6. Recipe

```sql
CREATE TABLE recipe.recipe (
    recipe_id         BIGSERIAL PRIMARY KEY,
    name              VARCHAR(200) NOT NULL,   -- unique per scope: partial indexes
                                             -- on public rows / per household
    household_id      BIGINT,                  -- NULL = public canonical; set =
                                             -- private to that household
    status            VARCHAR(20) NOT NULL,    -- private/pending/approved/rejected
    submitted_by_user_id  BIGINT,
    submitted_at          TIMESTAMPTZ,
    approved_by_user_id   BIGINT,
    approved_at           TIMESTAMPTZ,
    rejection_reason      VARCHAR(500),
    description       VARCHAR(500),
    servings          INTEGER,
    prep_time_minutes INTEGER,
    cook_time_minutes INTEGER,
    is_active         BOOLEAN NOT NULL DEFAULT TRUE,
    created_by        VARCHAR(100) NOT NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by        VARCHAR(100),
    updated_at        TIMESTAMPTZ,
    embedding         vector(768),            -- pgvector; NULL until embedded
    embedding_model   VARCHAR(100),           -- staleness marker vs current model
    embedding_at      TIMESTAMPTZ
);
-- Partial HNSW index for cosine search: ... ON recipe.recipe USING hnsw
-- (embedding vector_cosine_ops) WHERE embedding IS NOT NULL

CREATE TABLE recipe.recipe_item (
    recipe_item_id BIGSERIAL PRIMARY KEY,
    recipe_id      BIGINT NOT NULL REFERENCES recipe.recipe(recipe_id) ON DELETE CASCADE,
    -- ingredient_id is the primary ref going forward; item_id is the
    -- optional preferred-brand hint. Both nullable during the transition —
    -- writes require ≥1 (enforced in code); ingredient_id becomes NOT NULL
    -- once the curation backfill is applied (0048, deferred).
    item_id        BIGINT REFERENCES inventory.item(item_id),
    ingredient_id  BIGINT REFERENCES inventory.ingredient(ingredient_id),
    quantity       NUMERIC(10,4) NOT NULL,
    unit_id        BIGINT NOT NULL REFERENCES inventory.unit(unit_id),
    section_name   VARCHAR(200),
    display_order  INTEGER NOT NULL DEFAULT 0,
    notes          VARCHAR(500),
    is_optional    BOOLEAN NOT NULL DEFAULT FALSE
);
CREATE INDEX idx_recipe_item_recipe ON recipe.recipe_item (recipe_id, display_order);

CREATE TABLE recipe.recipe_step (
    step_id       BIGSERIAL PRIMARY KEY,
    recipe_id     BIGINT NOT NULL REFERENCES recipe.recipe(recipe_id) ON DELETE CASCADE,
    step_number   INTEGER NOT NULL,
    instruction   VARCHAR(2000) NOT NULL,
    -- Timing metadata for the event master-timeline scheduler (0031_event):
    duration_minutes       INTEGER,
    step_type              VARCHAR(30),
    is_passive             BOOLEAN NOT NULL DEFAULT FALSE,
    depends_on_step_number INTEGER,
    appliance              VARCHAR(60),
    created_by    VARCHAR(100) NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by    VARCHAR(100),
    updated_at    TIMESTAMPTZ,
    UNIQUE (recipe_id, step_number),
    FOREIGN KEY (recipe_id, depends_on_step_number)
        REFERENCES recipe.recipe_step (recipe_id, step_number)
        ON DELETE SET NULL
);

-- Per-user recipe favorite/rating prefs (moved to the userprefs schema
-- in migration 0026).
CREATE TABLE userprefs.user_recipe_preference (
    user_id      BIGINT NOT NULL REFERENCES identity.users(user_id) ON DELETE CASCADE,
    recipe_id    BIGINT NOT NULL REFERENCES recipe.recipe(recipe_id) ON DELETE CASCADE,
    is_favorite  BOOLEAN NOT NULL DEFAULT FALSE,
    created_by   VARCHAR(100) NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by   VARCHAR(100),
    updated_at   TIMESTAMPTZ,
    PRIMARY KEY (user_id, recipe_id)
);

-- Household recipe deltas (0044_recipe_deltas): one change set per
-- recipe+household, applied over the canonical rows at read time.
CREATE TABLE recipe.recipe_delta (
    delta_id         BIGSERIAL PRIMARY KEY,
    recipe_id        BIGINT NOT NULL REFERENCES recipe.recipe(recipe_id) ON DELETE CASCADE,
    household_id     BIGINT NOT NULL REFERENCES household.households(household_id) ON DELETE CASCADE,
    -- Canonical recipe.updated_at this delta was written against; stale
    -- until acknowledge_recipe_delta() realigns it.
    base_updated_at  TIMESTAMPTZ,
    acked_updated_at TIMESTAMPTZ,
    created_by       VARCHAR(100) NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by       VARCHAR(100),
    updated_at       TIMESTAMPTZ,
    UNIQUE (recipe_id, household_id)
);

-- kind: substitute | adjust | remove | add. Anchors SET NULL so
-- canonical edits orphan (never silently drop) member tweaks.
CREATE TABLE recipe.recipe_delta_item (
    delta_item_id  BIGSERIAL PRIMARY KEY,
    delta_id       BIGINT NOT NULL REFERENCES recipe.recipe_delta(delta_id) ON DELETE CASCADE,
    recipe_item_id BIGINT REFERENCES recipe.recipe_item(recipe_item_id) ON DELETE SET NULL,
    kind           VARCHAR(20) NOT NULL,
    -- Override + add payload (all optional):
    item_id        BIGINT REFERENCES inventory.item(item_id),
    ingredient_id  BIGINT REFERENCES inventory.ingredient(ingredient_id),
    quantity       DOUBLE PRECISION,
    unit_id        BIGINT REFERENCES inventory.unit(unit_id),
    section        VARCHAR(100),
    display_order  INTEGER,
    notes          VARCHAR(500),
    is_optional    BOOLEAN,
    created_by     VARCHAR(100) NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by     VARCHAR(100),
    updated_at     TIMESTAMPTZ
);
CREATE INDEX idx_recipe_delta_item_delta ON recipe.recipe_delta_item (delta_id, display_order);

CREATE TABLE recipe.recipe_delta_step (
    delta_step_id        BIGSERIAL PRIMARY KEY,
    delta_id             BIGINT NOT NULL REFERENCES recipe.recipe_delta(delta_id) ON DELETE CASCADE,
    step_id              BIGINT REFERENCES recipe.recipe_step(step_id) ON DELETE SET NULL,
    kind                 VARCHAR(20) NOT NULL,  -- replace | remove | add
    step_number          INTEGER,
    instruction          VARCHAR(2000),
    duration_minutes     INTEGER,
    step_type            VARCHAR(30),
    is_passive           BOOLEAN,
    depends_on_step_number INTEGER,
    appliance            VARCHAR(60),
    created_by           VARCHAR(100) NOT NULL,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by           VARCHAR(100),
    updated_at           TIMESTAMPTZ
);
CREATE INDEX idx_recipe_delta_step_delta ON recipe.recipe_delta_step (delta_id, step_number);
```

## 7. Meal Plan

```sql
CREATE TABLE mealplan.meal_plan (
    meal_plan_id        BIGSERIAL PRIMARY KEY,
    household_id        BIGINT NOT NULL REFERENCES household.households(household_id),
    name                VARCHAR(200) NOT NULL,
    week_start_date     DATE NOT NULL,
    week_start_day_of_week SMALLINT NOT NULL DEFAULT 0,
    is_active           BOOLEAN NOT NULL DEFAULT TRUE,
    created_by          VARCHAR(100) NOT NULL,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by          VARCHAR(100),
    updated_at          TIMESTAMPTZ
);
CREATE INDEX idx_meal_plan_household_week ON mealplan.meal_plan (household_id, week_start_date);
-- At most one active plan per household; two concurrent activations
-- race to a unique violation instead of silently producing two.
CREATE UNIQUE INDEX meal_plan_one_active_per_household
    ON mealplan.meal_plan (household_id) WHERE is_active;

CREATE TABLE mealplan.meal_slot (
    slot_id       BIGSERIAL PRIMARY KEY,
    meal_plan_id  BIGINT NOT NULL REFERENCES mealplan.meal_plan(meal_plan_id) ON DELETE CASCADE,
    day_of_week   SMALLINT NOT NULL,
    meal_type     VARCHAR(50) NOT NULL,
    recipe_id     BIGINT REFERENCES recipe.recipe(recipe_id),
    servings      INTEGER,
    replacement_note VARCHAR(500),
    created_by    VARCHAR(100) NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by    VARCHAR(100),
    updated_at    TIMESTAMPTZ,
    UNIQUE (meal_plan_id, day_of_week, meal_type)
);
CREATE INDEX idx_meal_slot_plan ON mealplan.meal_slot (meal_plan_id);
CREATE INDEX idx_meal_slot_recipe ON mealplan.meal_slot (recipe_id);

CREATE TABLE mealplan.meal_slot_item (
    slot_item_id  BIGSERIAL PRIMARY KEY,
    slot_id       BIGINT NOT NULL REFERENCES mealplan.meal_slot(slot_id) ON DELETE CASCADE,
    item_id       BIGINT REFERENCES inventory.item(item_id),
    ingredient_id BIGINT REFERENCES inventory.ingredient(ingredient_id),
    quantity      NUMERIC(10,4) NOT NULL,
    unit_id       BIGINT NOT NULL REFERENCES inventory.unit(unit_id),
    is_from_recipe BOOLEAN NOT NULL DEFAULT FALSE,
    created_by    VARCHAR(100) NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by    VARCHAR(100),
    updated_at    TIMESTAMPTZ
);
CREATE INDEX idx_meal_slot_item_slot ON mealplan.meal_slot_item (slot_id);
```

## 8. Grocery

```sql
CREATE TABLE grocery.grocery_list (
    grocery_list_id BIGSERIAL PRIMARY KEY,
    household_id    BIGINT NOT NULL REFERENCES household.households(household_id),
    meal_plan_id    BIGINT REFERENCES mealplan.meal_plan(meal_plan_id),
    store_id        BIGINT REFERENCES grocery.store(store_id) ON DELETE SET NULL,
    generated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_by      VARCHAR(100) NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by      VARCHAR(100),
    updated_at      TIMESTAMPTZ
);
CREATE INDEX idx_grocery_list_household ON grocery.grocery_list (household_id);

CREATE TABLE grocery.grocery_list_item (
    grocery_list_item_id BIGSERIAL PRIMARY KEY,
    grocery_list_id      BIGINT NOT NULL REFERENCES grocery.grocery_list(grocery_list_id) ON DELETE CASCADE,
    item_id              BIGINT REFERENCES inventory.item(item_id),
    ingredient_id        BIGINT REFERENCES inventory.ingredient(ingredient_id),
    manual_item_name     VARCHAR(200),
    quantity_needed      NUMERIC(10,4) NOT NULL,
    unit_id              BIGINT REFERENCES inventory.unit(unit_id),
    source               VARCHAR(50) NOT NULL,
    is_checked           BOOLEAN NOT NULL DEFAULT FALSE,
    checked_at           TIMESTAMPTZ,
    checked_seq          INTEGER,
    created_by           VARCHAR(100) NOT NULL,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by           VARCHAR(100),
    updated_at           TIMESTAMPTZ
);
CREATE INDEX idx_grocery_list_item_list ON grocery.grocery_list_item (grocery_list_id);
```

`checked_at`/`checked_seq` stamp each check-off with a monotonically increasing sequence — the signal the store-routing feature learns from.

### Store routing (migration `0041_store_routing`)

```sql
-- A household-defined shopping location. external_ref is reserved for a
-- future cross-household/shared-store linkage.
CREATE TABLE grocery.store (
    store_id      BIGSERIAL PRIMARY KEY,
    household_id  BIGINT NOT NULL REFERENCES household.households(household_id) ON DELETE CASCADE,
    name          VARCHAR(200) NOT NULL,
    external_ref  VARCHAR(200),
    ...,
    UNIQUE (household_id, name)
);

-- Ordered aisles per store — position is the walk order.
CREATE TABLE grocery.store_aisle (
    aisle_id  BIGSERIAL PRIMARY KEY,
    store_id  BIGINT NOT NULL REFERENCES grocery.store(store_id) ON DELETE CASCADE,
    name      VARCHAR(200) NOT NULL,
    position  INTEGER NOT NULL,
    ...,
    UNIQUE (store_id, name)
);

-- Maps an item, ingredient, or normalized manual name to an aisle within
-- a store. Exactly one identity column is non-null (CHECK + partial unique
-- indexes per (store_id, identity)).
CREATE TABLE grocery.aisle_assignment (
    aisle_assignment_id BIGSERIAL PRIMARY KEY,
    store_id            BIGINT NOT NULL REFERENCES grocery.store(store_id) ON DELETE CASCADE,
    aisle_id            BIGINT NOT NULL REFERENCES grocery.store_aisle(aisle_id) ON DELETE CASCADE,
    item_id             BIGINT REFERENCES inventory.item(item_id) ON DELETE CASCADE,
    ingredient_id       BIGINT REFERENCES inventory.ingredient(ingredient_id) ON DELETE CASCADE,
    manual_name         VARCHAR(200),  -- lower(trim(...)), normalized in Go
    ...
);

-- Per-(household, store, identity) route record. learned_sum/learned_count
-- form a running mean of the item's normalized check-off position
-- (checked_seq / list size); manual_rank is the user's explicit arrangement
-- and wins over the learned mean. store_id = 0 is the generic household
-- route used when a list has no store — deliberately no FK on store_id.
CREATE TABLE grocery.item_route (
    item_route_id  BIGSERIAL PRIMARY KEY,
    household_id   BIGINT NOT NULL REFERENCES household.households(household_id) ON DELETE CASCADE,
    store_id       BIGINT NOT NULL,
    item_id        BIGINT REFERENCES inventory.item(item_id) ON DELETE CASCADE,
    ingredient_id  BIGINT REFERENCES inventory.ingredient(ingredient_id) ON DELETE CASCADE,
    manual_name    VARCHAR(200),
    learned_sum    DOUBLE PRECISION NOT NULL DEFAULT 0,
    learned_count  INTEGER NOT NULL DEFAULT 0,
    manual_rank    DOUBLE PRECISION,
    manual_at      TIMESTAMPTZ,
    ...
);
```

Sort order is `manual_rank ?? learned_mean` within aisle groups; route data lives outside `grocery_list_item` rows so user arrangement survives `generateGroceryList`'s in-place regeneration.

## 9. Mobile redesign catalog approval columns

The `inventory.item` table gained approval/ownership columns during the mobile redesign (migration `0020_item_approval`):

- `status VARCHAR(20) NOT NULL DEFAULT 'approved'` — `approved` (visible to all), `pending` (visible to creator and admins only), or `rejected` (hidden).
- `submitted_by_user_id BIGINT REFERENCES identity.users(user_id)` — non-null for user-submitted items.
- `approved_by_user_id BIGINT REFERENCES identity.users(user_id)` — set when an admin approves a pending item.
- `approved_at TIMESTAMPTZ` — approval timestamp.

These support the mobile scan-and-submit flow: a user scans an unknown UPC, submits a new catalog item with optional nutrients, and an admin approves it via the web `/items/pending` page before it is visible to all users.

## 10. Event (household-scoped)

Added in migration `0031_event`. Events are shared household data, like meal plans — `household_id`, not `user_id`, scopes every row, and invite acceptance reassigns them on household merge.

```sql
CREATE TABLE event.food_event (
    food_event_id            BIGSERIAL PRIMARY KEY,
    household_id             BIGINT NOT NULL REFERENCES household.households(household_id) ON DELETE CASCADE,
    name                     VARCHAR(200) NOT NULL,
    event_date               DATE NOT NULL,
    slot_granularity_minutes SMALLINT NOT NULL DEFAULT 15
        CHECK (slot_granularity_minutes IN (15, 30)),
    is_active                BOOLEAN NOT NULL DEFAULT TRUE,
    created_by               VARCHAR(100) NOT NULL,
    created_at               TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by               VARCHAR(100),
    updated_at               TIMESTAMPTZ
);
CREATE INDEX idx_food_event_household_date ON event.food_event (household_id, event_date);

CREATE TABLE event.event_recipe (
    event_recipe_id BIGSERIAL PRIMARY KEY,
    food_event_id   BIGINT NOT NULL REFERENCES event.food_event(food_event_id) ON DELETE CASCADE,
    recipe_id       BIGINT REFERENCES recipe.recipe(recipe_id) ON DELETE SET NULL,
    meal_type       VARCHAR(50) NOT NULL,
    target_time     TIMESTAMPTZ NOT NULL,
    servings        INTEGER,
    notes           VARCHAR(500),
    created_by      VARCHAR(100) NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by      VARCHAR(100),
    updated_at      TIMESTAMPTZ
);
CREATE INDEX idx_event_recipe_event ON event.event_recipe (food_event_id);
```

`recipe_id` is nullable with `SET NULL` so a deleted recipe leaves the slot as free-form notes; the BFF resolves it cross-domain — no SQL join to `recipe` exists in module code. `household.notifications.food_event_id` (added in the same migration) deep-links `event_*` notification kinds.

`event.event_recipe_step` (migration 0032) is a **per-slot snapshot** of the recipe's steps: it copies `recipe_step` rows when a slot is linked to a recipe, and event-context step edits write only to it. The original `recipe.recipe_step` rows are never touched by event mutations, and a later recipe edit or delete does not move a laid-out plan (the timeline schedules the snapshot). It mirrors the timing columns (`duration_minutes`, `step_type`, `is_passive`, `appliance`) plus the `depends_on_step_number` composite FK pattern — against `(event_recipe_id, step_number)` rather than recipe.

`event.event_recipe_item` (migration 0033) is the same snapshot pattern for ingredients: `recipe_item` rows copy into the slot at link time, and `event.event_recipe.base_servings` freezes the recipe's `servings` as the scaling denominator — so `quantity × servings ÷ base_servings` stays correct even if the original recipe's serving count changes later. Event-context item edits write only to the snapshot. `syncEventRecipe` re-copies steps, items, and base servings over the snapshots; unlinking a slot keeps both as free-form content.

## 11. Notifications & push (migrations `0050`–`0051`)

The notification feed is a **two-channel** design: `household.notifications` is the durable in-app feed, and `household.push_delivery` is a transactional outbox that a background `DeliveryWorker` drains via a pluggable `Sender` (`log` default, `fcm` when credentials are configured).

- `household.notification_pref.push_enabled` — per-category push opt-in, **independent** of the feed `enabled` flag (a category can push without feeding). `category = '_all'` is the master opt-in; `muted_until` silences both channels.
- `identity.device_token` — one row per registered FCM token: `token` (unique — re-registration under a new user/device takes the row over), `platform` (`android|ios|web`), audit columns. Dead tokens are deleted when FCM reports `Unregistered`.
- `household.push_delivery` — denormalized outbox (`user_id`, `kind`, `title`, `body`, `data` JSONB, link columns `recipe_id`/`item_id`/`food_event_id`, `dedup_key`). Statuses `pending→sending→sent|failed` with `attempts` and `next_attempt_at` for exponential backoff; `dedup_key` (migration `0051`, e.g. a reminder sweep tick) collapses repeat writes via `ON CONFLICT DO NOTHING`.

Outbox rows are written in the same transaction as their source event (household notification fan-out or the reminder sweep), so a crashed worker can only duplicate a send, never lose one.

## 12. Data-Isolation Notes

- `identity.users` is the only table referenced by foreign keys from other schemas for scoping.
- All catalog tables are global and may be mutated by any authenticated user initially.
- Per-user tables `ON DELETE CASCADE` from `users` so deleting a user removes their data.
- No cross-schema joins are allowed in module code; the BFF assembles cross-domain data.