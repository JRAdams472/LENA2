DELETE FROM household.notification_type WHERE kind IN ('recipe_proposal_approved', 'recipe_proposal_rejected');
DROP TABLE recipe.edit_proposal;
