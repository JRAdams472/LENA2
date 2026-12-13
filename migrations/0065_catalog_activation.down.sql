DELETE FROM inventory.nutrient_type
WHERE name IN ('Saturated Fat', 'Trans Fat', 'Cholesterol', 'Added Sugars',
               'Calcium', 'Iron', 'Potassium', 'Vitamin D')
  AND nutrient_id NOT IN (SELECT nutrient_id FROM inventory.food_nutrient);

-- Activation-time conflict rows are forensics of the activation being
-- rolled back — they cannot survive the restored import-time taxonomy.
DELETE FROM inventory.import_conflict
WHERE conflict_type IN ('user_sovereign', 'activation_error', 'nutrient_outlier');

ALTER TABLE inventory.import_conflict
    DROP CONSTRAINT IF EXISTS import_conflict_conflict_type_check;
ALTER TABLE inventory.import_conflict
    ADD CONSTRAINT import_conflict_conflict_type_check CHECK (conflict_type IN (
        'malformed_row', 'gtin_duplicate', 'gtin_nonnumeric', 'upc_collision',
        'name_brand_conflict', 'overlong_field', 'rejected'
    ));

DROP INDEX IF EXISTS inventory.idx_item_source_desc_trgm;
DROP INDEX IF EXISTS inventory.idx_item_upc12_padded;

ALTER TABLE inventory.item_source
    DROP COLUMN IF EXISTS activation,
    DROP COLUMN IF EXISTS activated_at;

ALTER TABLE inventory.item
    DROP COLUMN IF EXISTS ingredients_statement,
    DROP COLUMN IF EXISTS household_serving_text,
    DROP COLUMN IF EXISTS serving_unit_id,
    DROP COLUMN IF EXISTS serving_size,
    DROP COLUMN IF EXISTS deprecated_by_batch,
    DROP COLUMN IF EXISTS deprecated_at,
    DROP COLUMN IF EXISTS classification,
    DROP COLUMN IF EXISTS classified_at;
