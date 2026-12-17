-- 0069_ingredient_nutrient_item_provenance.up.sql
-- P3 guided nutrient sourcing (LEN-233 / LEN-230).
--
-- Two additive provenance extensions for the member-guided nutrition flow:
--
--   ingredient_nutrient.source_item_id — rows copied from a branded item
--     carry the item as provenance. fdc_id stays NULL for these rows (the
--     value did not come from a USDA canonical row); the pair is mutually
--     exclusive by construction, at most one set per row.
--
--   item.ingredient_link_source gains 'member_guided' — a member's
--     explicit pick in the guided popup is human curation but not admin
--     curation, and the audit trail should tell them apart.

ALTER TABLE inventory.ingredient_nutrient
    ADD COLUMN source_item_id BIGINT REFERENCES inventory.item(item_id) ON DELETE SET NULL;

CREATE INDEX idx_ingredient_nutrient_source_item ON inventory.ingredient_nutrient (source_item_id);

ALTER TABLE inventory.item DROP CONSTRAINT IF EXISTS item_ingredient_link_source_check;
ALTER TABLE inventory.item ADD CONSTRAINT item_ingredient_link_source_check
    CHECK (ingredient_link_source IN ('curated', 'admin', 'auto_p5', 'member_guided'));
