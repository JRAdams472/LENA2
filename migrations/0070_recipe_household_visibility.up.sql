-- LEN-252 P1 (LEN-253): public/private recipe visibility. Recipes gain a
-- nullable owning household (NULL = public canonical) plus a moderation
-- status mirroring the item-approval template (0020): private rows are
-- visible only to their household, pending rows are submissions locked
-- for admin review, approved+NULL household is the public catalog, and
-- rejected rows return to household-only with a reason. Existing rows
-- backfill approved/NULL so behavior is unchanged until members start
-- creating private recipes.
--
-- Name uniqueness relaxes per scope: unique among public recipes, and
-- unique within a household for household rows — two households may both
-- keep a private "Grandma's Soup".

ALTER TABLE recipe.recipe
    ADD COLUMN household_id BIGINT REFERENCES household.households(household_id) ON DELETE CASCADE,
    ADD COLUMN status VARCHAR(20) NOT NULL DEFAULT 'approved'
        CONSTRAINT recipe_status CHECK (status IN ('private', 'pending', 'approved', 'rejected')),
    ADD COLUMN submitted_by_user_id BIGINT REFERENCES identity.users(user_id) ON DELETE SET NULL,
    ADD COLUMN approved_by_user_id BIGINT REFERENCES identity.users(user_id) ON DELETE SET NULL,
    ADD COLUMN approved_at TIMESTAMPTZ,
    ADD COLUMN rejection_reason TEXT;

-- Visibility is indexed for the common read path: public rows plus one
-- household's rows.
CREATE INDEX idx_recipe_household ON recipe.recipe (household_id);
CREATE INDEX idx_recipe_status ON recipe.recipe (status) WHERE status = 'pending';

-- The legacy global unique constraint gives way to per-scope uniqueness.
ALTER TABLE recipe.recipe DROP CONSTRAINT recipe_name_key;

CREATE UNIQUE INDEX uq_recipe_public_name
    ON recipe.recipe (name)
    WHERE household_id IS NULL;

CREATE UNIQUE INDEX uq_recipe_household_name
    ON recipe.recipe (household_id, name)
    WHERE household_id IS NOT NULL;
