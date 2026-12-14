-- 0067_item_link_provenance.down.sql
-- Drops the review queue and provenance column. Auto-applied links
-- themselves (rows with source 'auto_p5') are cleared first so rollback
-- restores the exact pre-P5 linkage state; curated/admin links survive.
-- Statement-sourced allergen suggestions are removed rather than left
-- orphaned against a widened CHECK that no longer admits their source.
DELETE FROM inventory.allergen_suggestion WHERE source = 'statement_p5';
ALTER TABLE inventory.allergen_suggestion
    DROP CONSTRAINT allergen_suggestion_source_check,
    ADD CONSTRAINT allergen_suggestion_source_check CHECK (source IN ('llm'));
UPDATE inventory.item SET ingredient_id = NULL WHERE ingredient_link_source = 'auto_p5';
DROP TABLE IF EXISTS inventory.item_link_review;
ALTER TABLE inventory.item DROP COLUMN IF EXISTS ingredient_link_source;
