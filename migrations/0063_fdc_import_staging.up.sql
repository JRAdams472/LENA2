-- FDC catalog-enrichment provenance and staging model (LEN-197 / megaplan P1).
-- Everything here is operator-facing import infrastructure: no row in these
-- tables is ever joined into user-facing search in this phase. Activation
-- (linking item_source rows to inventory.item) is Phase 3; ingredient
-- mapping is Phase 4.

-- One row per import execution. Resumability cursor and machine-readable
-- report live here so an interrupted import can be continued by any operator
-- with the same archive.
CREATE TABLE inventory.import_batch (
    batch_id          BIGSERIAL PRIMARY KEY,
    source_type       TEXT NOT NULL CHECK (source_type IN ('branded', 'foundation', 'srlegacy')),
    archive_filename  TEXT NOT NULL,
    archive_sha256    TEXT NOT NULL,
    archive_bytes     BIGINT NOT NULL,
    archive_version   TEXT,             -- e.g. '2026-10-29' or '2018-04'
    status            TEXT NOT NULL DEFAULT 'running'
                      CHECK (status IN ('running', 'completed', 'failed', 'deactivated')),
    operator          TEXT NOT NULL,
    chunk_size        INTEGER NOT NULL DEFAULT 1000,
    rows_scanned      BIGINT NOT NULL DEFAULT 0,
    rows_staged       BIGINT NOT NULL DEFAULT 0,
    rows_conflicted   BIGINT NOT NULL DEFAULT 0,
    rows_rejected     BIGINT NOT NULL DEFAULT 0,
    -- Resume cursor: count of archive rows fully committed in chunks. Rows
    -- beyond this point are pending; rows before it are never reprocessed.
    resume_after_row  BIGINT NOT NULL DEFAULT 0,
    report            JSONB,            -- final machine-readable import report
    notes             TEXT,
    started_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at      TIMESTAMPTZ,
    -- One active batch per exact archive: re-running the same file reuses or
    -- resumes the existing batch rather than duplicating it.
    UNIQUE (source_type, archive_sha256)
);

-- Branded-food source rows, verbatim from the archive plus normalization
-- metadata. item_id stays NULL until Phase 3 activation links the row into
-- the canonical catalog; nothing user-facing reads this table.
CREATE TABLE inventory.item_source (
    item_source_id   BIGSERIAL PRIMARY KEY,
    batch_id         BIGINT NOT NULL REFERENCES inventory.import_batch(batch_id) ON DELETE CASCADE,
    row_index        BIGINT NOT NULL,   -- position in the archive array, for resume/conflict forensics
    fdc_id           BIGINT NOT NULL,
    gtin_raw         TEXT,              -- verbatim source value, never coerced
    gtin14           CHAR(14),          -- zero-padded canonical key (policy D1); NULL when unusable
    description_raw  TEXT,
    brand_owner      TEXT,
    brand_name       TEXT,
    subbrand_name    TEXT,
    branded_category TEXT,
    serving_size     NUMERIC(12,4),
    serving_size_unit TEXT,
    household_serving_text TEXT,
    ingredients_statement TEXT,
    market_country   TEXT,
    publication_date DATE,
    modified_date    DATE,
    available_date   DATE,
    data_source      TEXT,
    item_id          BIGINT REFERENCES inventory.item(item_id),  -- NULL until Phase 3 activation
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (batch_id, fdc_id),
    UNIQUE (batch_id, row_index)
);

CREATE INDEX idx_item_source_gtin14 ON inventory.item_source (gtin14) WHERE gtin14 IS NOT NULL;
CREATE INDEX idx_item_source_batch ON inventory.item_source (batch_id);
-- Activation-time lookup: all staged rows not yet linked.
CREATE INDEX idx_item_source_unlinked ON inventory.item_source (batch_id) WHERE item_id IS NULL;

-- Foundation / SR Legacy source rows. The canonical-ingredient mapping
-- columns exist from the start so Phase 4 does not need a schema rewrite;
-- they stay NULL until then.
CREATE TABLE inventory.ingredient_source (
    ingredient_source_id BIGSERIAL PRIMARY KEY,
    batch_id         BIGINT NOT NULL REFERENCES inventory.import_batch(batch_id) ON DELETE CASCADE,
    row_index        BIGINT NOT NULL,
    fdc_id           BIGINT NOT NULL,
    data_type        TEXT NOT NULL CHECK (data_type IN ('Foundation', 'SR Legacy')),
    description_raw  TEXT,
    food_category    TEXT,
    ndb_number       TEXT,
    publication_date DATE,
    ingredient_id    BIGINT REFERENCES inventory.ingredient(ingredient_id),  -- NULL until Phase 4
    is_representative BOOLEAN NOT NULL DEFAULT FALSE,  -- chosen nutrient/portion exemplar for its ingredient
    review_state     TEXT NOT NULL DEFAULT 'unreviewed'
                     CHECK (review_state IN ('unreviewed', 'auto_mapped', 'reviewed', 'rejected')),
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (batch_id, fdc_id)
);

CREATE INDEX idx_ingredient_source_batch ON inventory.ingredient_source (batch_id);

-- Nutrient values for any source row, keyed by (batch_id, fdc_id) rather
-- than a row FK so CopyFrom bulk writes stay simple and fast. Branded rows
-- average ~14 nutrients, SR Legacy ~83 — this table carries the import's
-- volume.
CREATE TABLE inventory.source_nutrient (
    batch_id         BIGINT NOT NULL REFERENCES inventory.import_batch(batch_id) ON DELETE CASCADE,
    fdc_id           BIGINT NOT NULL,
    nutrient_fdc_id  INTEGER,           -- USDA nutrient id
    nutrient_number  TEXT,
    nutrient_name    TEXT,
    nutrient_unit    TEXT,
    amount           NUMERIC(14,5),
    PRIMARY KEY (batch_id, fdc_id, nutrient_fdc_id)
);

CREATE INDEX idx_source_nutrient_fdc ON inventory.source_nutrient (fdc_id, nutrient_fdc_id);

-- Portion rows for Foundation/SR Legacy source records.
CREATE TABLE inventory.source_portion (
    batch_id         BIGINT NOT NULL REFERENCES inventory.import_batch(batch_id) ON DELETE CASCADE,
    fdc_id           BIGINT NOT NULL,
    seq              INTEGER NOT NULL,  -- position within the row's portions array
    amount           NUMERIC(12,4),
    gram_weight      NUMERIC(12,4),
    portion_description TEXT,
    measure_unit     TEXT,              -- measureUnit.name where present
    PRIMARY KEY (batch_id, fdc_id, seq)
);

-- Conflicts and rejects, one row each, for the import report and later
-- forensic review. Rejected rows are never staged; conflicted rows are
-- staged but flagged.
CREATE TABLE inventory.import_conflict (
    conflict_id    BIGSERIAL PRIMARY KEY,
    batch_id       BIGINT NOT NULL REFERENCES inventory.import_batch(batch_id) ON DELETE CASCADE,
    row_index      BIGINT,
    fdc_id         BIGINT,
    gtin_raw       TEXT,
    conflict_type  TEXT NOT NULL CHECK (conflict_type IN (
        'malformed_row',        -- JSON shape unusable or required field missing
        'gtin_duplicate',       -- same normalized GTIN twice within the batch
        'gtin_nonnumeric',      -- GTIN contains non-digits or is implausible length
        'upc_collision',        -- normalized GTIN matches a DIFFERENT existing catalog product
        'name_brand_conflict',  -- canonical (name, brand) uniqueness would be violated
        'overlong_field',       -- exceeds canonical column length
        'rejected'              -- generic reject bucket with detail
    )),
    detail         JSONB NOT NULL DEFAULT '{}',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_import_conflict_batch ON inventory.import_conflict (batch_id, conflict_type);
