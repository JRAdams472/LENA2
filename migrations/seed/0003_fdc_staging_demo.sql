-- Demo FDC staging rows so import-on-pick (LEN-199) is exercisable in dev
-- and e2e without running a real multi-GB archive import. Two unactivated
-- branded rows with distinctive names; the batch is marked completed so the
-- picker search offers them. Production never seeds (no --profile seed), so
-- these rows exist only in development and test environments.
INSERT INTO inventory.import_batch (
    source_type, archive_filename, archive_sha256, archive_bytes, archive_version,
    status, operator, rows_scanned, rows_staged, resume_after_row, completed_at
) VALUES (
    'branded', 'demo-seed.zip', 'demo-seed-sha256-not-a-real-archive', 0, 'demo',
    'completed', 'seed', 2, 2, 2, now()
)
ON CONFLICT (source_type, archive_sha256) DO NOTHING;

INSERT INTO inventory.item_source (
    batch_id, row_index, fdc_id, gtin_raw, gtin14, description_raw,
    brand_owner, brand_name, branded_category, serving_size, serving_size_unit,
    household_serving_text, ingredients_statement, market_country, publication_date
)
SELECT b.batch_id, v.row_index, v.fdc_id, v.gtin_raw, v.gtin14, v.description_raw,
       v.brand_owner, v.brand_name, v.branded_category, v.serving_size, v.serving_size_unit,
       v.household_serving_text, v.ingredients_statement, 'United States', date '2026-01-01'
FROM inventory.import_batch b
JOIN (VALUES
    (1::bigint, 900000001::bigint, '012345000111', '00012345000111',
     'E2E DEMO CRUNCHY GRANOLA CLUSTERS, OATS AND HONEY', 'DEMO FOODS CO', 'E2E Demo',
     'Snacks', 40.0, 'g', '1 bar (40 g)', 'OATS, HONEY, BROWN SUGAR.'),
    (2::bigint, 900000002::bigint, '012345000222', '00012345000222',
     'E2E DEMO ORGANIC WHITE CHEDDAR PUFFS', 'DEMO FOODS CO', 'E2E Demo',
     'Snacks', 28.0, 'g', '1 oz (28 g)', 'CORNMEAL, WHITE CHEDDAR CHEESE, SALT.')
) AS v(row_index, fdc_id, gtin_raw, gtin14, description_raw, brand_owner, brand_name,
       branded_category, serving_size, serving_size_unit, household_serving_text, ingredients_statement)
  ON b.source_type = 'branded' AND b.archive_sha256 = 'demo-seed-sha256-not-a-real-archive'
ON CONFLICT (batch_id, fdc_id) DO NOTHING;

-- A staged nutrient panel for the granola row so materialized rows carry
-- real nutrition — calories, protein, sugars per 100g as canonical types map.
INSERT INTO inventory.source_nutrient (batch_id, fdc_id, nutrient_fdc_id, nutrient_number, nutrient_name, nutrient_unit, amount)
SELECT b.batch_id, 900000001, v.nid, v.num, v.name, v.unit, v.amount
FROM inventory.import_batch b
JOIN (VALUES
    (1008::bigint, '208'::text, 'Energy'::text, 'kcal'::text, 450.0::numeric),
    (1003, '203', 'Protein', 'g', 6.5),
    (1269, '269.3', 'Sugars, total including NLEA', 'g', 18.0)
) AS v(nid, num, name, unit, amount)
  ON b.source_type = 'branded' AND b.archive_sha256 = 'demo-seed-sha256-not-a-real-archive'
ON CONFLICT DO NOTHING;
