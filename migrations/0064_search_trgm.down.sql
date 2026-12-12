DROP INDEX IF EXISTS inventory.idx_item_name_lower;
DROP INDEX IF EXISTS inventory.idx_brand_name_trgm;
DROP INDEX IF EXISTS inventory.idx_item_name_trgm;
DROP EXTENSION IF EXISTS pg_trgm;
