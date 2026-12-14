DROP TABLE IF EXISTS inventory.ingredient_portion;
DROP TABLE IF EXISTS inventory.ingredient_nutrient;
DROP TABLE IF EXISTS inventory.ingredient_alias;

-- Restore the narrower pre-P4 review-state taxonomy. Any no_match rows
-- collapse back to unreviewed first so the constraint validates.
UPDATE inventory.ingredient_source SET review_state = 'unreviewed' WHERE review_state = 'no_match';
ALTER TABLE inventory.ingredient_source DROP CONSTRAINT ingredient_source_review_state_check;
ALTER TABLE inventory.ingredient_source ADD CONSTRAINT ingredient_source_review_state_check
    CHECK (review_state IN ('unreviewed', 'auto_mapped', 'reviewed', 'rejected'));
