DELETE FROM household.notification_type WHERE kind IN ('recipe_approved', 'recipe_rejected');
ALTER TABLE recipe.recipe DROP COLUMN submitted_at;
