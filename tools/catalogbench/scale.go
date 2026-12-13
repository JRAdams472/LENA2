package main

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/JRAdams472/LENA2/internal/app/fdcimport"
)

// scaleLoadReport describes the scale-catalog projection for the benchmark
// report — it is evidence about dataset shape, not activation logic.
type scaleLoadReport struct {
	StagedSourceRows  int64  `json:"stagedSourceRows"`
	ProjectedItems    int64  `json:"projectedItems"`
	SkippedDupUPC     int64  `json:"skippedDuplicateUPC"`
	TotalCatalogItems int64  `json:"totalCatalogItems"`
	ProjectionMs      int64  `json:"projectionMs"`
	Note              string `json:"note"`
}

// loadScaleCatalog imports the branded archive into staging (idempotent —
// a repeated run on the same harness instance is a no-op) and projects the
// staged rows into inventory.item so search/OCR benchmarks run at realistic
// post-activation scale.
//
// This is a benchmark approximation, NOT activation logic: names are the
// raw FDC description truncated to fit, brand_id is NULL (keeps the
// (name, brand) uniqueness constraint out of the way since NULLs never
// conflict), category/unit fall back to seeded defaults. Phase 3 owns the
// real normalization. What this faithfully reproduces is the row count,
// the name distribution, and the barcode distribution — the properties
// search and matching scale against.
func loadScaleCatalog(ctx context.Context, pool *pgxpool.Pool, archivePath string, maxRows int64) (*scaleLoadReport, error) {
	rep := &scaleLoadReport{
		Note: "benchmark approximation: raw descriptions, NULL brand, fallback category/unit; not activation logic",
	}

	impReport, err := fdcimport.New(pool).Import(ctx, fdcimport.Options{
		SourceType:  "branded",
		ArchivePath: archivePath,
		Operator:    "catalogbench",
		ProgressFn: func(rows int64) {
			fmt.Printf("  staging import: %d rows\n", rows)
		},
	})
	if err != nil {
		return nil, fmt.Errorf("staging import: %w", err)
	}
	rep.StagedSourceRows = impReport.RowsStaged

	start := time.Now()
	limitClause := ""
	args := []any{}
	if maxRows > 0 {
		limitClause = "LIMIT $1"
		args = append(args, maxRows)
	}
	// Pre-scale catalog rows with the same barcode win the conflict — the
	// existing catalog is never overwritten, mirroring activation policy.
	// ON CONFLICT on upc14 silently skips duplicate barcodes both within
	// FDC (the dup clusters) and against the seeded catalog (the overlap).
	tag, err := pool.Exec(ctx, fmt.Sprintf(`
		INSERT INTO inventory.item (name, brand_id, upc14, category_id, unit_id, created_by, status)
		SELECT left(s.description_raw, 200), NULL,
		       CASE WHEN s.gtin14 IS NOT NULL THEN s.gtin14 ELSE NULL END,
		       (SELECT category_id FROM inventory.category ORDER BY category_id LIMIT 1),
		       (SELECT unit_id FROM inventory.unit WHERE name = 'each'),
		       'scalebench', 'approved'
		FROM inventory.item_source s
		WHERE s.description_raw IS NOT NULL
		ORDER BY s.item_source_id
		%s
		ON CONFLICT (upc14) DO NOTHING`, limitClause), args...)
	if err != nil {
		return nil, fmt.Errorf("projection insert: %w", err)
	}
	rep.ProjectedItems = tag.RowsAffected()
	rep.ProjectionMs = time.Since(start).Milliseconds()

	var total int64
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM inventory.item").Scan(&total); err != nil {
		return nil, err
	}
	rep.TotalCatalogItems = total
	rep.SkippedDupUPC = rep.StagedSourceRows - rep.ProjectedItems
	if rep.SkippedDupUPC < 0 {
		rep.SkippedDupUPC = 0
	}
	return rep, nil
}
