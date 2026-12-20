-- Drops the visibility columns and restores the global unique constraint.
-- Fails loudly if any household rows exist, since restoring the global
-- unique could collide — clean up private recipes before rolling back.

ALTER TABLE recipe.recipe
    DROP COLUMN household_id,
    DROP COLUMN status,
    DROP COLUMN submitted_by_user_id,
    DROP COLUMN approved_by_user_id,
    DROP COLUMN approved_at,
    DROP COLUMN rejection_reason;

DROP INDEX IF EXISTS recipe.idx_recipe_household;
DROP INDEX IF EXISTS recipe.idx_recipe_status;
DROP INDEX IF EXISTS recipe.uq_recipe_public_name;
DROP INDEX IF EXISTS recipe.uq_recipe_household_name;

ALTER TABLE recipe.recipe ADD CONSTRAINT recipe_name_key UNIQUE (name);
