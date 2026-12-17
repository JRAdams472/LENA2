ALTER TABLE inventory.item DROP CONSTRAINT IF EXISTS item_ingredient_link_source_check;
ALTER TABLE inventory.item ADD CONSTRAINT item_ingredient_link_source_check
    CHECK (ingredient_link_source IN ('curated', 'admin', 'auto_p5'));

DROP INDEX IF EXISTS inventory.idx_ingredient_nutrient_source_item;
ALTER TABLE inventory.ingredient_nutrient DROP COLUMN IF EXISTS source_item_id;
