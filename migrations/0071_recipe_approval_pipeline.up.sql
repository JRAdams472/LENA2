-- LEN-252 P4 (LEN-256): submission + admin review pipeline. The moderation
-- columns landed in 0070; this adds the submission timestamp the review
-- queue orders by and registers the two notification kinds the pipeline
-- writes when an admin decides.

ALTER TABLE recipe.recipe
    ADD COLUMN submitted_at TIMESTAMPTZ;

-- The registry (0036) makes new kinds a seed row rather than a constraint
-- rewrite. Category 'recipes' groups them in notification preferences.
INSERT INTO household.notification_type (kind, category, label, description) VALUES
    ('recipe_approved', 'recipes', 'Recipe approved', 'Your recipe submission was approved and is now public'),
    ('recipe_rejected', 'recipes', 'Recipe rejected', 'Your recipe submission was returned with feedback');
