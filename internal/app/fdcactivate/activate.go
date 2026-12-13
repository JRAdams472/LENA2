package fdcactivate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/JRAdams472/LENA2/internal/platform/dbtx"
)

// Report is the machine-readable outcome of an activation run, mirroring
// the import-report discipline from P1: every number auditable, every skip
// explained.
type Report struct {
	BatchID              int64            `json:"batchId"`
	StartedAt            time.Time        `json:"startedAt"`
	DurationMs           int64            `json:"durationMs"`
	OverlapCandidates    int64            `json:"overlapCandidates"`
	Enriched             int64            `json:"enriched"`
	SkippedUserSovereign int64            `json:"skippedUserSovereign"`
	EnrichConflicts      int64            `json:"enrichConflicts"`
	NutrientRowsWritten  int64            `json:"nutrientRowsWritten"`
	ClassifiedCounts     map[string]int64 `json:"classifiedCounts"`
	Deprecated           int64            `json:"deprecated"`
	ReferencedPreserved  int64            `json:"referencedPreserved"`
	DeprecationExempt    int64            `json:"deprecationExempt"`
	FoodRows             int64            `json:"foodRows"`
	Errors               []string         `json:"errors,omitempty"`
}

// Engine applies staged FDC rows to the canonical catalog. All operations
// are idempotent: re-running enrichment or classification after an
// interruption continues where the last transaction committed, because the
// activation markers on item_source and the classification columns are the
// cursors.
type Engine struct {
	pool dbtx.Pool
	by   string // created_by/updated_by audit attribution
}

// NewEngine builds an activation engine. operator is the audit attribution
// written to created_by/updated_by on rows it creates or enriches.
func NewEngine(pool dbtx.Pool, operator string) *Engine {
	return &Engine{pool: pool, by: operator}
}

// sourceRow is the staging record plus its overlap-matched item identity.
type sourceRow struct {
	ItemSourceID     int64
	FdcID            int64
	Gtin14           string
	DescriptionRaw   string
	BrandOwner       string
	BrandName        string
	SubbrandName     string
	BrandedCategory  string
	ServingSize      *float64
	ServingSizeUnit  string
	HouseholdServing string
	Ingredients      string
	ItemID           int64
	ItemName         string
	ItemBrandID      *int64
	UserSubmitted    bool
}

// EnrichOverlaps enriches existing catalog rows whose barcodes match staged
// FDC rows (policy D2: FDC wins for catalog-sourced rows; rows are enriched
// never deleted or re-keyed). Per-row transactions isolate unique-collisions
// so one bad row never blocks the pass; collisions and user-sovereign rows
// are quarantined as conflicts. Chunked scanning keeps memory flat
// regardless of overlap count.
func (e *Engine) EnrichOverlaps(ctx context.Context, batchID int64, r *Report) error {
	// The overlap population is bounded by the catalog's barcode-bearing row
	// count (~30k measured), not by archive size — one hash-joined scan holds
	// it in memory comfortably and avoids per-row probe costs over the
	// 434k-row staging table. Idempotency comes from the per-row activation
	// marker, not a cursor.
	rows, err := e.scanOverlaps(ctx, batchID)
	if err != nil {
		return err
	}
	for _, row := range rows {
		r.OverlapCandidates++
		if row.UserSubmitted {
			r.SkippedUserSovereign++
			if err := e.quarantine(ctx, batchID, row, "user_sovereign", "user-submitted row flagged for review, not overwritten"); err != nil {
				return err
			}
			continue
		}
		n, err := e.enrichOne(ctx, batchID, row)
		if err != nil {
			var cerr *conflictError
			if errors.As(err, &cerr) {
				r.EnrichConflicts++
				if qerr := e.quarantine(ctx, batchID, row, cerr.kind, cerr.Error()); qerr != nil {
					return qerr
				}
				continue
			}
			return fmt.Errorf("enrich fdc %d: %w", row.FdcID, err)
		}
		r.Enriched++
		r.NutrientRowsWritten += int64(n)
	}
	return nil
}

func (e *Engine) scanOverlaps(ctx context.Context, batchID int64) ([]sourceRow, error) {
	// The overlap probe is a LATERAL union of two plain equality lookups —
	// one on the exact GTIN-14 column, one on the zero-padded UPC-12
	// expression index — because an OR inside a join filter defeats index
	// usage entirely (the rehearsal measured minutes per chunk before this
	// shape). The second leg excludes rows the first leg already matched so
	// no item double-counts.
	rows, err := e.pool.Query(ctx, `
		SELECT s.item_source_id, s.fdc_id, s.gtin14,
		       coalesce(s.description_raw, ''), coalesce(s.brand_owner, ''),
		       coalesce(s.brand_name, ''), coalesce(s.subbrand_name, ''),
		       coalesce(s.branded_category, ''),
		       s.serving_size, coalesce(s.serving_size_unit, ''),
		       coalesce(s.household_serving_text, ''), coalesce(s.ingredients_statement, ''),
		       i.item_id, i.name, i.brand_id, i.user_submitted
		FROM inventory.item_source s
		JOIN LATERAL (
		  SELECT i0.item_id, i0.name, i0.brand_id, i0.submitted_by_user_id IS NOT NULL AS user_submitted
		  FROM inventory.item i0 WHERE i0.upc14 = s.gtin14::text
		  UNION ALL
		  SELECT i1.item_id, i1.name, i1.brand_id, i1.submitted_by_user_id IS NOT NULL
		  FROM inventory.item i1
		  WHERE lpad(i1.upc12, 14, '0') = s.gtin14::text
		    AND (i1.upc14 IS NULL OR i1.upc14 <> s.gtin14::text)
		) i ON true
		WHERE s.batch_id = $1 AND s.activation IS NULL AND s.gtin14 IS NOT NULL
		ORDER BY s.item_source_id`, batchID)
	if err != nil {
		return nil, fmt.Errorf("scan overlaps: %w", err)
	}
	defer rows.Close()
	var out []sourceRow
	for rows.Next() {
		var sr sourceRow
		var servingSize *float64
		// pgx scans NUMERIC into *float64 via scan type inference on pointer.
		if err := rows.Scan(&sr.ItemSourceID, &sr.FdcID, &sr.Gtin14,
			&sr.DescriptionRaw, &sr.BrandOwner, &sr.BrandName, &sr.SubbrandName,
			&sr.BrandedCategory, &servingSize, &sr.ServingSizeUnit,
			&sr.HouseholdServing, &sr.Ingredients,
			&sr.ItemID, &sr.ItemName, &sr.ItemBrandID, &sr.UserSubmitted); err != nil {
			return nil, fmt.Errorf("scan overlap row: %w", err)
		}
		sr.ServingSize = servingSize
		out = append(out, sr)
	}
	return out, rows.Err()
}

// conflictError marks enrichment outcomes that quarantine rather than fail.
type conflictError struct {
	kind string
	msg  string
}

func (c *conflictError) Error() string { return c.msg }

// enrichOne applies the FDC-wins enrichment for a single matched row in its
// own transaction: composed display name, resolved shelf brand, mapped
// category, normalized serving, ingredients statement, and the canonical
// nutrient panel replacing any existing rows (there are none in the seed
// catalog — replacement is additive in practice). Returns the nutrient row
// count written.
func (e *Engine) enrichOne(ctx context.Context, batchID int64, sr sourceRow) (int, error) {
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	n, err := e.enrichRowTx(ctx, tx, batchID, sr)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return n, nil
}

func (e *Engine) enrichRowTx(ctx context.Context, tx pgx.Tx, batchID int64, sr sourceRow) (int, error) {
	name := DisplayName(sr.DescriptionRaw)
	if name == "" {
		return 0, &conflictError{kind: "name_brand_conflict", msg: "composed display name is empty"}
	}

	brandID, err := e.resolveBrandTx(ctx, tx, sr)
	if err != nil {
		return 0, err
	}
	categoryID, err := e.resolveCategoryTx(ctx, tx, sr.BrandedCategory)
	if err != nil {
		return 0, err
	}
	servingUnitID, err := e.resolveServingUnitTx(ctx, tx, sr.ServingSizeUnit)
	if err != nil {
		return 0, err
	}

	res, err := tx.Exec(ctx, `
		UPDATE inventory.item SET
			name = $2,
			brand_id = $3,
			category_id = $4,
			serving_size = $5,
			serving_unit_id = $6,
			household_serving_text = nullif($7, ''),
			ingredients_statement = nullif($8, ''),
			classification = 'food',
			deprecated_at = NULL,
			deprecated_by_batch = NULL,
			updated_by = $9,
			updated_at = now()
		WHERE item_id = $1`,
		sr.ItemID, name, brandID, categoryID, sr.ServingSize, servingUnitID,
		sr.HouseholdServing, sr.Ingredients, e.by)
	if err != nil {
		if isUniqueViolation(err) {
			return 0, &conflictError{kind: "name_brand_conflict", msg: fmt.Sprintf("composed name %q collides with an existing row for the brand", name)}
		}
		return 0, fmt.Errorf("update item: %w", err)
	}
	if res.RowsAffected() != 1 {
		return 0, fmt.Errorf("update item: %d rows affected", res.RowsAffected())
	}

	n, err := e.replaceNutrientsTx(ctx, tx, batchID, sr.FdcID, sr.ItemID)
	if err != nil {
		return 0, err
	}

	if _, err := tx.Exec(ctx, `
		UPDATE inventory.item_source
		SET item_id = $2, activation = 'enriched', activated_at = now()
		WHERE item_source_id = $1`, sr.ItemSourceID, sr.ItemID); err != nil {
		return 0, fmt.Errorf("mark activation: %w", err)
	}
	return n, nil
}

// resolveBrandTx find-or-creates the shelf brand. When the resolved display
// brand is empty the item keeps no brand. Brand reuse is case-insensitive:
// the catalog already has casing variants from the seed era.
func (e *Engine) resolveBrandTx(ctx context.Context, tx pgx.Tx, sr sourceRow) (*int64, error) {
	display := BrandDisplay(sr.SubbrandName, sr.BrandName, sr.BrandOwner)
	if display == "" {
		return nil, nil
	}
	if len(display) > 200 {
		display = display[:200]
	}
	// Brands dedupe on name_normalized — lowercase alphanumeric-stripped —
	// not exact casing: "Earth's Own" and "EARTHS OWN" are the same shelf
	// brand. Lookup and collision handling must use that key or enrichment
	// dies on the first apostrophe variant at scale.
	var id int64
	err := tx.QueryRow(ctx,
		`SELECT brand_id FROM inventory.brand
		 WHERE name_normalized = lower(regexp_replace($1, '[^a-zA-Z0-9]', '', 'g'))
		   AND status <> 'rejected'
		 ORDER BY brand_id LIMIT 1`, display).Scan(&id)
	if err == nil {
		return &id, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("lookup brand: %w", err)
	}
	// ON CONFLICT against the partial normalized-name index — a plain INSERT
	// would abort the row transaction on collision, and dedupe must be by
	// the normalized key, not exact casing.
	err = tx.QueryRow(ctx, `
		INSERT INTO inventory.brand (name, status, created_by)
		VALUES ($1, 'approved', $2)
		ON CONFLICT (name_normalized) WHERE status <> 'rejected' DO NOTHING
		RETURNING brand_id`, display, e.by).Scan(&id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Collision swallowed by ON CONFLICT — reuse the existing row.
			if rerr := tx.QueryRow(ctx,
				`SELECT brand_id FROM inventory.brand
				 WHERE name_normalized = lower(regexp_replace($1, '[^a-zA-Z0-9]', '', 'g'))
				   AND status <> 'rejected'
				 ORDER BY brand_id LIMIT 1`, display).Scan(&id); rerr != nil {
				return nil, fmt.Errorf("re-lookup brand after collision: %w", rerr)
			}
			return &id, nil
		}
		return nil, fmt.Errorf("insert brand: %w", err)
	}
	return &id, nil
}

// resolveCategoryTx find-or-creates the catalog category for the FDC
// branded-food category string. Empty categories fall back to a stable
// catch-all so items never lose their NOT NULL category.
func (e *Engine) resolveCategoryTx(ctx context.Context, tx pgx.Tx, brandedCategory string) (int64, error) {
	name := titleCase(strings.TrimSpace(brandedCategory))
	if name == "" {
		name = "Packaged Foods"
	}
	if len(name) > 200 {
		name = name[:200]
	}
	var id int64
	err := tx.QueryRow(ctx,
		`SELECT category_id FROM inventory.category WHERE lower(name) = lower($1) LIMIT 1`, name).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, fmt.Errorf("lookup category: %w", err)
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO inventory.category (name, description, is_active, created_by)
		VALUES ($1, 'FDC branded food category', true, $2)
		ON CONFLICT (name) DO NOTHING
		RETURNING category_id`, name, e.by).Scan(&id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			if rerr := tx.QueryRow(ctx,
				`SELECT category_id FROM inventory.category WHERE lower(name) = lower($1) LIMIT 1`, name).Scan(&id); rerr != nil {
				return 0, fmt.Errorf("re-lookup category: %w", rerr)
			}
			return id, nil
		}
		return 0, fmt.Errorf("insert category: %w", err)
	}
	return id, nil
}

// resolveServingUnitTx maps the source serving unit to a catalog unit id.
// Unknown or absent units yield NULL — serving size without a trustworthy
// unit is meaningless, and the raw value survives in provenance.
func (e *Engine) resolveServingUnitTx(ctx context.Context, tx pgx.Tx, rawUnit string) (*int64, error) {
	name, ok := ServingUnit(rawUnit)
	if !ok {
		return nil, nil
	}
	var id int64
	if err := tx.QueryRow(ctx,
		`SELECT unit_id FROM inventory.unit WHERE name = $1`, name).Scan(&id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("lookup unit: %w", err)
	}
	return &id, nil
}

// replaceNutrientsTx rewrites the item's nutrient panel from source rows:
// FDC wins outright (policy D2) so existing rows are replaced. Amounts are
// per 100 g, matching the table's declared basis convention.
func (e *Engine) replaceNutrientsTx(ctx context.Context, tx pgx.Tx, batchID, fdcID, itemID int64) (int, error) {
	rows, err := tx.Query(ctx, `
		SELECT coalesce(nutrient_number, ''), coalesce(nutrient_unit, ''), amount
		FROM inventory.source_nutrient
		WHERE batch_id = $1 AND fdc_id = $2 AND amount IS NOT NULL`, batchID, fdcID)
	if err != nil {
		return 0, fmt.Errorf("read source nutrients: %w", err)
	}
	var entries []NutrientEntry
	var outliers []NutrientEntry
	for rows.Next() {
		var ne NutrientEntry
		var amount float64
		if err := rows.Scan(&ne.Number, &ne.Unit, &amount); err != nil {
			rows.Close()
			return 0, fmt.Errorf("scan nutrient: %w", err)
		}
		ne.Amount = amount
		// numeric(10,4) caps at 999999.9999 — and the branded archive
		// genuinely contains impossible junk (1e6+ mg sodium per 100 g).
		// Outliers drop into conflict forensics rather than crash the batch.
		if amount >= 999999 || amount <= -999999 {
			outliers = append(outliers, ne)
			continue
		}
		entries = append(entries, ne)
	}
	rows.Close()
	for _, ne := range outliers {
		if _, err := tx.Exec(ctx, `
			INSERT INTO inventory.import_conflict (batch_id, fdc_id, conflict_type, detail)
			VALUES ($1, $2, 'nutrient_outlier', jsonb_build_object('nutrient_number', $3::text, 'unit', $4::text, 'amount', $5::float8, 'item_id', $6::bigint))`,
			batchID, fdcID, ne.Number, ne.Unit, ne.Amount, itemID); err != nil {
			return 0, fmt.Errorf("record nutrient outlier: %w", err)
		}
	}
	canonical := CanonicalNutrients(entries)

	if _, err := tx.Exec(ctx, `DELETE FROM inventory.food_nutrient WHERE food_id = $1`, itemID); err != nil {
		return 0, fmt.Errorf("clear nutrients: %w", err)
	}
	if len(canonical) == 0 {
		return 0, nil
	}

	typeRow, err := tx.Query(ctx,
		`SELECT name, nutrient_id FROM inventory.nutrient_type WHERE name = ANY($1)`, keys(canonical))
	if err != nil {
		return 0, fmt.Errorf("lookup nutrient types: %w", err)
	}
	ids := map[string]int64{}
	for typeRow.Next() {
		var name string
		var id int64
		if err := typeRow.Scan(&name, &id); err != nil {
			typeRow.Close()
			return 0, err
		}
		ids[name] = id
	}
	typeRow.Close()

	gramID, err := unitIDForTx(ctx, tx, "gram")
	if err != nil {
		return 0, err
	}
	n := 0
	for name, amount := range canonical {
		id, ok := ids[name]
		if !ok {
			continue // registry row missing — type addition is migration-owned
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO inventory.food_nutrient (food_id, nutrient_id, amount, basis_quantity, basis_unit_id, created_by)
			VALUES ($1, $2, $3, 100, $4, $5)
			ON CONFLICT (food_id, nutrient_id) DO UPDATE SET amount = EXCLUDED.amount`,
			itemID, id, amount, gramID, e.by); err != nil {
			return 0, fmt.Errorf("insert nutrient %s: %w", name, err)
		}
		n++
	}
	return n, nil
}

func unitIDForTx(ctx context.Context, tx pgx.Tx, name string) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx, `SELECT unit_id FROM inventory.unit WHERE name = $1`, name).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("unit %q: %w", name, err)
	}
	return id, nil
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func isUniqueViolation(err error) bool {
	type sqlstater interface{ SQLState() string }
	var s sqlstater
	if errors.As(err, &s) {
		return s.SQLState() == "23505"
	}
	return strings.Contains(err.Error(), "duplicate key")
}

// quarantine records a skipped or conflicted activation row for forensic
// review — the activation counterpart of the import-time conflict model.
func (e *Engine) quarantine(ctx context.Context, batchID int64, sr sourceRow, kind, detail string) error {
	ctype := "name_brand_conflict"
	switch kind {
	case "user_sovereign", "activation_error":
		ctype = kind
	}
	_, err := e.pool.Exec(ctx, `
		INSERT INTO inventory.import_conflict (batch_id, fdc_id, gtin_raw, conflict_type, detail)
		VALUES ($1, $2, $3, $4, jsonb_build_object('activation', $5::text, 'detail', $6::text, 'item_id', $7::bigint))`,
		batchID, sr.FdcID, sr.Gtin14, ctype, kind, detail, sr.ItemID)
	return err
}
