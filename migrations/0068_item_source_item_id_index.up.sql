-- 0068_item_source_item_id_index.up.sql
-- P6 production rehearsal catch (LEN-202 / megaplan P6).
--
-- item_source.item_id is a foreign key to inventory.item but carried no
-- index: postgres never indexes the referencing side of an FK
-- automatically. At production scale (434k staged branded rows), the P5
-- linking scan's per-item probe for branded_category degraded to a full
-- sequential scan of item_source — plus a sort — for every canonical item
-- (EXPLAIN cost ~1.6 billion; the scan did not finish). The dev-scale P5
-- rehearsal never saw this because its database held no staged rows.
--
-- The index is partial because equality probes never look for NULL: rows
-- not yet activated are found through idx_item_source_unlinked instead.
CREATE INDEX idx_item_source_item ON inventory.item_source (item_id) WHERE item_id IS NOT NULL;

-- Fresh statistics matter after bulk staging: the activation and linking
-- planners choose nested-loop-vs-hash shapes from row-count estimates, and
-- autovacuum's analyze cadence is too slow for a same-session pipeline.
-- Operators run ANALYZE as an explicit runbook step; the index alone is
-- what the schema must guarantee.
