-- Large-catalog search infrastructure (LEN-198 / megaplan P2).
-- pg_trgm accelerates the leading-wildcard ILIKE substring predicates the
-- catalog search has always used — unindexed at ~110k rows this was a full
-- scan per query; post-activation scale (~540k rows) makes it untenable.
-- The same index serves similarity() ranking and bounded OCR candidate
-- preselection.

CREATE EXTENSION IF NOT EXISTS pg_trgm;

-- Expression index matching the search predicate exactly:
--   lower(name) LIKE '%' || lower($term) || '%'
-- GIN rather than GiST: better query performance at this row count, and
-- the write amplification is irrelevant on a catalog that changes rarely.
CREATE INDEX idx_item_name_trgm ON inventory.item USING gin (lower(name) gin_trgm_ops);

-- Brand search has the same substring-matching shape at smaller scale.
CREATE INDEX idx_brand_name_trgm ON inventory.brand USING gin (lower(name) gin_trgm_ops);

-- Exact normalized-item lookup for OCR candidate matching: equality tests
-- can't use a trigram index, so the exact-match fast path gets a plain
-- btree on the same expression.
CREATE INDEX idx_item_name_lower ON inventory.item (lower(name));

-- Production rollout note: these are plain (non-concurrent) index builds.
-- Deploy topology runs db-migrate to completion before the api service
-- starts, so no live traffic is blocked; at current catalog size the build
-- is seconds. If a future migration must index a live table, that migration
-- needs CREATE INDEX CONCURRENTLY outside a transaction instead.
