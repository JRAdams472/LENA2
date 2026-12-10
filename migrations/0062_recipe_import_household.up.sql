-- Per-household recipe-scan quota (LEN-147): tracking the submitting
-- household on each import makes the active-count query cheap and correct
-- even when a user later switches households.
ALTER TABLE recipe.recipe_import
    ADD COLUMN household_id BIGINT REFERENCES household.households(household_id) ON DELETE SET NULL;

CREATE INDEX idx_recipe_import_household ON recipe.recipe_import (household_id, status);

-- Backfill from the submitter's active household pointer — the household
-- they would have been uploading into. Rows whose submitter has no active
-- household stay NULL and never count against a quota; they predate
-- enforcement, which is the correct treatment either way.
UPDATE recipe.recipe_import ri
SET household_id = u.household_id
FROM identity.users u
WHERE ri.submitted_by_user_id = u.user_id
  AND u.household_id IS NOT NULL;
