-- 0067_item_link_provenance.up.sql
-- P5 product-to-ingredient linking (LEN-201 / megaplan P5).
--
-- Two additions make deterministic auto-linking safe and auditable:
--
--   item.ingredient_link_source — provenance for item.ingredient_id.
--     'curated' covers every pre-existing link (seed, admin, or scan/edit
--     flow — indistinguishable retroactively, all human-driven); 'admin'
--     for future admin mutations; 'auto_p5' for engine-written links.
--     The auto-linker writes ONLY NULL ingredient_id rows, so curated and
--     admin links are structurally untouchable, and household overrides
--     live in userprefs tables the engine never writes.
--
--   inventory.item_link_review — the visible queue for rows the engine
--     refused to decide: multiple plausible ingredients or evidence too
--     weak to auto-apply. One row per item, replaced on each linker run.
--
-- Allergen evidence design: statement-derived allergen hits do NOT write
-- item_allergen directly. They enter the existing allergen_suggestion
-- review queue (migration 0048) as pending proposals — machine evidence
-- reaches user-facing flags only through human acceptance, exactly like
-- the LLM suggester. The source CHECK is widened for the deterministic
-- statement parser, and the partial unique index (one open proposal per
-- target+allergen) already prevents re-run stacking.

ALTER TABLE inventory.item
    ADD COLUMN ingredient_link_source TEXT
    CHECK (ingredient_link_source IN ('curated', 'admin', 'auto_p5'));

-- Every pre-existing link is human provenance as far as we can prove.
UPDATE inventory.item SET ingredient_link_source = 'curated' WHERE ingredient_id IS NOT NULL;

CREATE TABLE inventory.item_link_review (
    item_id         BIGINT NOT NULL REFERENCES inventory.item(item_id) ON DELETE CASCADE,
    candidates      JSONB NOT NULL,        -- [{"ingredient_id":N,"name":"x"}, ...]
    reason          TEXT NOT NULL,         -- ambiguous_candidates | weak_evidence | statement_first_needs_review
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (item_id)
);

ALTER TABLE inventory.allergen_suggestion
    DROP CONSTRAINT allergen_suggestion_source_check,
    ADD CONSTRAINT allergen_suggestion_source_check CHECK (source IN ('llm', 'statement_p5'));

GRANT SELECT, INSERT, UPDATE, DELETE ON inventory.item_link_review TO lena_app;
