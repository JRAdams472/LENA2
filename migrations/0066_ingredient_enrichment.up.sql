-- P4 ingredient enrichment schema (LEN-200 / megaplan P4).
-- Three tables strengthen the curated ingredient layer with USDA
-- Foundation/SR Legacy data without replacing it:
--   ingredient_alias    — alternate names (USDA canonical forms, common
--                         phrasing) resolving to the same ingredient;
--   ingredient_nutrient — per-100g nutrient panel copied from the
--                         ingredient's representative source row;
--   ingredient_portion  — portion weights bridging count/volume units
--                         to grams for nutrition resolution.
-- Everything is additive: the starter ingredient catalog is never mutated
-- by these tables, and dropping them restores pre-P4 behavior exactly.

CREATE TABLE inventory.ingredient_alias (
    alias_id      BIGSERIAL PRIMARY KEY,
    ingredient_id BIGINT NOT NULL REFERENCES inventory.ingredient(ingredient_id) ON DELETE CASCADE,
    alias         VARCHAR(200) NOT NULL,
    -- 'fdc' for USDA-derived canonical forms, 'curated' for hand-added
    -- phrasing, 'user' if a household-facing rename ever lands.
    source        TEXT NOT NULL DEFAULT 'fdc'
                  CHECK (source IN ('fdc', 'curated', 'user')),
    fdc_id        BIGINT,           -- provenance: the source row this alias was derived from
    created_by    VARCHAR(100) NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Same normalized-uniqueness policy as the ingredient catalog itself:
-- one owner per normalized alias, first write wins, later duplicates skip.
CREATE UNIQUE INDEX idx_ingredient_alias_norm ON inventory.ingredient_alias
    (lower(btrim(regexp_replace(alias, '\s+', ' ', 'g'))));
CREATE INDEX idx_ingredient_alias_ingredient ON inventory.ingredient_alias (ingredient_id);

CREATE TABLE inventory.ingredient_nutrient (
    ingredient_id BIGINT NOT NULL REFERENCES inventory.ingredient(ingredient_id) ON DELETE CASCADE,
    nutrient_id   BIGINT NOT NULL REFERENCES inventory.nutrient_type(nutrient_id),
    amount        NUMERIC(10,4) NOT NULL,
    basis_quantity NUMERIC(10,4) NOT NULL,
    basis_unit_id BIGINT NOT NULL REFERENCES inventory.unit(unit_id),
    -- provenance: which USDA row the value came from, for audit and
    -- reversibility. NULL only for hand-curated rows.
    fdc_id        BIGINT,
    created_by    VARCHAR(100) NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (ingredient_id, nutrient_id)
);

CREATE TABLE inventory.ingredient_portion (
    ingredient_id BIGINT NOT NULL REFERENCES inventory.ingredient(ingredient_id) ON DELETE CASCADE,
    seq           INTEGER NOT NULL,
    amount        NUMERIC(12,4),
    gram_weight   NUMERIC(12,4),
    portion_description TEXT,
    measure_unit  TEXT,
    fdc_id        BIGINT,
    created_by    VARCHAR(100) NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (ingredient_id, seq)
);

-- P4 mapping widens the review-state taxonomy from migration 0063: rows
-- with no plausible ingredient match are 'no_match' — scanned, decided,
-- and out of the review queue. 'unreviewed' is reserved for genuinely
-- ambiguous rows a human should look at; before this phase every staged
-- row defaulted to it, which would have buried the real queue under
-- thousands of non-matches.
ALTER TABLE inventory.ingredient_source DROP CONSTRAINT ingredient_source_review_state_check;
ALTER TABLE inventory.ingredient_source ADD CONSTRAINT ingredient_source_review_state_check
    CHECK (review_state IN ('unreviewed', 'auto_mapped', 'reviewed', 'rejected', 'no_match'));
