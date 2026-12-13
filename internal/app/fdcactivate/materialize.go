package fdcactivate

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// MaterializeResult is the outcome of an import-on-pick materialization.
type MaterializeResult struct {
	ItemID         int64  `json:"itemId"`
	Name           string `json:"name"`
	AlreadyExisted bool   `json:"alreadyExisted"` // idempotent re-pick of a previously materialized row
	LinkedExisting bool   `json:"linkedExisting"` // barcode already lived in the catalog — linked, not duplicated
	NutrientRows   int    `json:"nutrientRows"`
}

// Materialize turns one staged FDC row into a canonical catalog row — the
// import-on-pick write path (megaplan P3). Idempotent: a row already
// materialized returns its existing item, and a barcode already present in
// the catalog links rather than duplicates. The full nutrient panel comes
// with the row, so a materialized item is nutritionally complete from its
// first pick.
func (e *Engine) Materialize(ctx context.Context, batchID, fdcID int64, categoryFallback string) (*MaterializeResult, error) {
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var sr sourceRow
	var servingSize *float64
	var activatedItemID int64
	var activation string
	err = tx.QueryRow(ctx, `
		SELECT s.item_source_id, s.fdc_id, coalesce(s.gtin14, ''),
		       coalesce(s.description_raw, ''), coalesce(s.brand_owner, ''),
		       coalesce(s.brand_name, ''), coalesce(s.subbrand_name, ''),
		       coalesce(s.branded_category, ''),
		       s.serving_size, coalesce(s.serving_size_unit, ''),
		       coalesce(s.household_serving_text, ''), coalesce(s.ingredients_statement, ''),
		       coalesce(s.item_id, 0), coalesce(s.activation, '')
		FROM inventory.item_source s
		WHERE s.batch_id = $1 AND s.fdc_id = $2`, batchID, fdcID).Scan(
		&sr.ItemSourceID, &sr.FdcID, &sr.Gtin14,
		&sr.DescriptionRaw, &sr.BrandOwner, &sr.BrandName, &sr.SubbrandName,
		&sr.BrandedCategory, &servingSize, &sr.ServingSizeUnit,
		&sr.HouseholdServing, &sr.Ingredients, &activatedItemID, &activation)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("staged row not found for batch %d fdc %d", batchID, fdcID)
		}
		return nil, fmt.Errorf("read staged row: %w", err)
	}
	sr.ServingSize = servingSize
	if activation != "" && activatedItemID > 0 {
		res := &MaterializeResult{ItemID: activatedItemID, AlreadyExisted: activation == "materialized", LinkedExisting: activation == "enriched"}
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
		return res, nil
	}

	// Barcode already canonical? Link rather than duplicate — the same
	// defensive identity rule enrichment relies on.
	if sr.Gtin14 != "" {
		var existingID int64
		err := tx.QueryRow(ctx, `
			SELECT item_id FROM inventory.item
			WHERE upc14 = $1 OR lpad(upc12, 14, '0') = $1
			ORDER BY item_id LIMIT 1`, sr.Gtin14).Scan(&existingID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("barcode collision check: %w", err)
		}
		if err == nil {
			if _, err := tx.Exec(ctx, `
				UPDATE inventory.item_source
				SET item_id = $2, activation = 'materialized', activated_at = now()
				WHERE item_source_id = $1`, sr.ItemSourceID, existingID); err != nil {
				return nil, err
			}
			n, err := e.replaceNutrientsTx(ctx, tx, batchID, fdcID, existingID)
			if err != nil {
				return nil, err
			}
			if err := tx.Commit(ctx); err != nil {
				return nil, err
			}
			return &MaterializeResult{ItemID: existingID, LinkedExisting: true, NutrientRows: n}, nil
		}
	}

	name := DisplayName(sr.DescriptionRaw)
	if name == "" {
		return nil, fmt.Errorf("composed display name is empty for fdc %d", fdcID)
	}
	brandID, err := e.resolveBrandTx(ctx, tx, sr)
	if err != nil {
		return nil, err
	}
	catName := sr.BrandedCategory
	if catName == "" {
		catName = categoryFallback
	}
	categoryID, err := e.resolveCategoryTx(ctx, tx, catName)
	if err != nil {
		return nil, err
	}
	servingUnitID, err := e.resolveServingUnitTx(ctx, tx, sr.ServingSizeUnit)
	if err != nil {
		return nil, err
	}

	upc12, upc14 := upcPair(sr.Gtin14)
	var itemID int64
	err = tx.QueryRow(ctx, `
		INSERT INTO inventory.item (name, brand_id, upc12, upc14, category_id, unit_id, status,
		                            serving_size, serving_unit_id, household_serving_text,
		                            ingredients_statement, classification, created_by)
		VALUES ($1, $2, $3, $4, $5,
		        (SELECT unit_id FROM inventory.unit WHERE name = 'gram' LIMIT 1),
		        'approved', $6, $7, nullif($8, ''), nullif($9, ''), 'food', $10)
		RETURNING item_id`,
		name, brandID, upc12, upc14, categoryID,
		sr.ServingSize, servingUnitID, sr.HouseholdServing, sr.Ingredients, e.by).Scan(&itemID)
	if err != nil && isUniqueViolation(err) {
		// (name, brand) collision: a legitimately different package variant
		// shares the composed identity. Disambiguate with the household
		// serving text — the label's own size descriptor — before giving up.
		if sr.HouseholdServing != "" {
			name = fmt.Sprintf("%s — %s", name, sr.HouseholdServing)
			if len(name) > 200 {
				name = name[:200]
			}
			err = tx.QueryRow(ctx, `
				INSERT INTO inventory.item (name, brand_id, upc12, upc14, category_id, unit_id, status,
				                            serving_size, serving_unit_id, household_serving_text,
				                            ingredients_statement, classification, created_by)
				VALUES ($1, $2, $3, $4, $5,
				        (SELECT unit_id FROM inventory.unit WHERE name = 'gram' LIMIT 1),
				        'approved', $6, $7, nullif($8, ''), nullif($9, ''), 'food', $10)
				RETURNING item_id`,
				name, brandID, upc12, upc14, categoryID,
				sr.ServingSize, servingUnitID, sr.HouseholdServing, sr.Ingredients, e.by).Scan(&itemID)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("insert item: %w", err)
	}

	n, err := e.replaceNutrientsTx(ctx, tx, batchID, fdcID, itemID)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE inventory.item_source
		SET item_id = $2, activation = 'materialized', activated_at = now()
		WHERE item_source_id = $1`, sr.ItemSourceID, itemID); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &MaterializeResult{ItemID: itemID, Name: name, NutrientRows: n}, nil
}

// upcPair derives the catalog's upc12/upc14 pair from the canonical GTIN-14.
// upc12 is only set when the value truly fits the UPC-A form (leading 00);
// otherwise the barcode lives only in upc14 rather than being mangled.
func upcPair(gtin14 string) (*string, *string) {
	if gtin14 == "" {
		return nil, nil
	}
	u14 := gtin14
	var u12 *string
	if len(gtin14) == 14 && gtin14[:2] == "00" {
		v := gtin14[2:]
		u12 = &v
	} else if len(gtin14) == 12 {
		v := gtin14
		u12 = &v
	}
	return u12, &u14
}
