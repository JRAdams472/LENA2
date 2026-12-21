-- LEN-258: member edit-proposals on public recipes. Members can tweak
-- public recipes for their own household via deltas, but until now had no
-- path to propose an upstream fix back to the canonical recipe. A proposal
-- snapshots the full proposed content (CreateRecipeInput shape, with item
-- display names denormalized in for review rendering) and lands in the
-- admin review queue alongside submissions; approval applies the payload
-- to the canonical recipe in place, so the recipe's identity — and every
-- meal slot, event copy, and grocery reference — survives untouched.

CREATE TABLE recipe.edit_proposal (
    proposal_id         BIGSERIAL PRIMARY KEY,
    recipe_id           BIGINT NOT NULL REFERENCES recipe.recipe(recipe_id) ON DELETE CASCADE,
    household_id        BIGINT NOT NULL REFERENCES household.households(household_id) ON DELETE CASCADE,
    proposed_by_user_id BIGINT NOT NULL REFERENCES identity.users(user_id) ON DELETE CASCADE,
    status              VARCHAR(20) NOT NULL DEFAULT 'pending'
        CONSTRAINT edit_proposal_status CHECK (status IN ('pending', 'approved', 'rejected', 'rescinded')),
    note                TEXT NOT NULL DEFAULT '',
    payload             JSONB NOT NULL,
    rejection_reason    TEXT,
    reviewed_by_user_id BIGINT REFERENCES identity.users(user_id) ON DELETE SET NULL,
    reviewed_at         TIMESTAMPTZ,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- The admin queue scans pending rows; members scan their own history.
CREATE INDEX idx_edit_proposal_pending ON recipe.edit_proposal (created_at) WHERE status = 'pending';
CREATE INDEX idx_edit_proposal_proposer ON recipe.edit_proposal (proposed_by_user_id, created_at DESC);
CREATE INDEX idx_edit_proposal_recipe ON recipe.edit_proposal (recipe_id) WHERE status = 'pending';

-- One open proposal per recipe per household: a household's upstream fix
-- is a single conversation, not a pile of duplicates. The proposer can
-- rescind and re-propose to revise. Partial unique indexes can't be
-- expressed as table constraints, hence a separate statement.
CREATE UNIQUE INDEX idx_edit_proposal_one_open
    ON recipe.edit_proposal (recipe_id, household_id) WHERE status = 'pending';

-- Decision notices mirror the submission pipeline's: user-directed kinds
-- so active-household feed scoping can never hide them.
INSERT INTO household.notification_type (kind, category, label, description) VALUES
    ('recipe_proposal_approved', 'recipes', 'Recipe edit proposal approved', 'Your proposed changes were applied to the public recipe'),
    ('recipe_proposal_rejected', 'recipes', 'Recipe edit proposal rejected', 'Your proposed changes were returned with feedback');
