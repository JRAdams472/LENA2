-- Branded-catalog activation schema (LEN-199 / megaplan P3).
-- Adds the columns activation writes: item classification and deprecation
-- state (policy D6/D6b), serving and ingredients-statement enrichment fields
-- (policy D2/D5), activation bookkeeping on the staging rows, and the
-- trigram index that makes staging rows searchable for import-on-pick.

-- Classification: NULL means unclassified (treated as food — the catalog is
-- food-dominated and user-created rows are food-typical). The classification
-- pass applies the taxonomy as data; rows are never deleted.
ALTER TABLE inventory.item
    ADD COLUMN classification TEXT
        CHECK (classification IN ('food', 'household', 'beauty', 'pet', 'cleaning')),
    ADD COLUMN classified_at TIMESTAMPTZ,
    -- Deprecation is a reversible state with batch provenance (D6b): every
    -- deprecated row names the batch whose coverage analysis deprecated it,
    -- so the policy can be revisited or reversed wholesale.
    ADD COLUMN deprecated_at TIMESTAMPTZ,
    ADD COLUMN deprecated_by_batch BIGINT REFERENCES inventory.import_batch(batch_id),
    -- FDC-sourced serving enrichment. serving_unit_id is the normalized
    -- unit; household_serving_text is the label's human measure verbatim
    -- ('1 bar (40 g)') because it is display copy, not arithmetic.
    ADD COLUMN serving_size NUMERIC(12,4),
    ADD COLUMN serving_unit_id BIGINT REFERENCES inventory.unit(unit_id),
    ADD COLUMN household_serving_text VARCHAR(200),
    ADD COLUMN ingredients_statement TEXT;

-- Activation bookkeeping on staging rows: which rows enriched an existing
-- catalog row vs materialized as a new one, and when. NULL means the row is
-- staged but not yet activated — the import-on-pick population.
ALTER TABLE inventory.item_source
    ADD COLUMN activation TEXT CHECK (activation IN ('enriched', 'materialized')),
    ADD COLUMN activated_at TIMESTAMPTZ;

-- Import-on-pick search: trigram index over staged descriptions so
-- database-side preselection works at staging scale without a catalog
-- sweep. Brand text is matched in SQL alongside; the description carries
-- the product identity in FDC data.
CREATE INDEX idx_item_source_desc_trgm
    ON inventory.item_source USING gin (lower(description_raw) gin_trgm_ops);

-- Overlap enrichment joins staged GTINs against zero-padded item barcodes
-- (policy D1). Without an expression index the lpad() side of the join
-- forces a catalog scan per probe — the rehearsal measured this as
-- minutes-per-chunk at scale.
CREATE INDEX idx_item_upc12_padded ON inventory.item (lpad(upc12, 14, '0'))
    WHERE upc12 IS NOT NULL;

-- Activation-time conflict kinds join the import-time taxonomy: user-
-- sovereign rows flagged rather than overwritten (policy D2) and composed-
-- identity collisions quarantined per the conflict model.
ALTER TABLE inventory.import_conflict
    DROP CONSTRAINT import_conflict_conflict_type_check;
ALTER TABLE inventory.import_conflict
    ADD CONSTRAINT import_conflict_conflict_type_check CHECK (conflict_type IN (
        'malformed_row', 'gtin_duplicate', 'gtin_nonnumeric', 'upc_collision',
        'name_brand_conflict', 'overlong_field', 'rejected',
        'user_sovereign', 'activation_error', 'nutrient_outlier'
    ));

-- Extended nutrient-type registry for the full label panel (policy D4).
-- Names follow the existing seed convention (title case, distinct rows per
-- nutrient); the FDC number mapping lives in the activation code.
INSERT INTO inventory.nutrient_type (name, unit) VALUES
    ('Saturated Fat', 'g'),
    ('Trans Fat', 'g'),
    ('Cholesterol', 'mg'),
    ('Added Sugars', 'g'),
    ('Calcium', 'mg'),
    ('Iron', 'mg'),
    ('Potassium', 'mg'),
    ('Vitamin D', 'µg')
ON CONFLICT (name) DO NOTHING;
