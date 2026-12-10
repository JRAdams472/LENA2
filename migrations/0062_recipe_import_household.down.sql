DROP INDEX IF EXISTS recipe.idx_recipe_import_household;

ALTER TABLE recipe.recipe_import
    DROP COLUMN IF EXISTS household_id;
