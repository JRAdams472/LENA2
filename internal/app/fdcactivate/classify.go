package fdcactivate

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ClassifyCurrentOnly applies the non-food classification pass and the
// deprecation policy to catalog rows NOT covered by the batch's staged FDC
// rows (policies D6/D6b). Classification applies to every uncovered row;
// deprecation applies only to rows also unreferenced by any user data.
// Everything is idempotent: re-runs skip rows already carrying the batch's
// outcomes, and deprecation is fully reversible per batch.
func (e *Engine) ClassifyCurrentOnly(ctx context.Context, batchID int64, r *Report) error {
	const chunk = 1000
	var lastID int64
	for {
		rows, err := e.scanUncoveredChunk(ctx, batchID, lastID, chunk)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		ids := make([]int64, 0, len(rows))
		for _, row := range rows {
			lastID = row.itemID
			ids = append(ids, row.itemID)
		}

		// Reference existence for the whole chunk in one query per table
		// family — referenced rows are never deprecated however poor their
		// data, so this is the policy-critical input.
		referenced, err := e.referencedItemIDs(ctx, ids)
		if err != nil {
			return err
		}

		tx, err := e.pool.Begin(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			class := ClassifyNonFood(row.name + " " + row.categoryName)
			if class == "" {
				class = "food"
				r.FoodRows++
			} else {
				r.ClassifiedCounts[class]++
			}
			deprecated := false
			_, isReferenced := referenced[row.itemID]
			switch {
			case isReferenced:
				r.ReferencedPreserved++
			case row.deprecatedAt != nil:
				// already deprecated — nothing to do
			case class != "food":
				deprecated = true
				r.Deprecated++
			case row.hasBarcode:
				deprecated = true
				r.Deprecated++
			default:
				r.DeprecationExempt++
			}
			if err := e.applyClassificationTx(ctx, tx, batchID, row.itemID, class, deprecated); err != nil {
				_ = tx.Rollback(ctx)
				return fmt.Errorf("classify item %d: %w", row.itemID, err)
			}
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit classification chunk: %w", err)
		}
	}
}

type uncoveredRow struct {
	itemID       int64
	name         string
	categoryName string
	hasBarcode   bool
	deprecatedAt *time.Time
}

func (e *Engine) scanUncoveredChunk(ctx context.Context, batchID, afterID int64, limit int) ([]uncoveredRow, error) {
	// Two separate NOT EXISTS anti-joins rather than one OR-ed condition:
	// an OR inside the anti-join defeats parameterized index usage and
	// postgres materializes the whole staged gtin set, linear-scanning it
	// per canonical row (observed in the P6 production-shape rehearsal at
	// the 512MiB/0.5CPU cap — 7+ minutes per 1000-row chunk). Written as
	// two equality probes, the lpad side is a direct index scan and the
	// upc14 side hashes once per chunk. The bpchar casts match gtin14's
	// column type so the comparisons are index-eligible.
	rows, err := e.pool.Query(ctx, `
		SELECT i.item_id, i.name, coalesce(c.name, ''),
		       (i.upc12 IS NOT NULL OR i.upc14 IS NOT NULL) AS has_barcode,
		       i.deprecated_at
		FROM inventory.item i
		LEFT JOIN inventory.category c ON c.category_id = i.category_id
		WHERE i.item_id > $2
		  AND i.classification IS NULL
		  AND NOT EXISTS (
		    SELECT 1 FROM inventory.item_source s
		    WHERE s.batch_id = $1 AND s.gtin14 IS NOT NULL
		      AND s.gtin14 = i.upc14::bpchar
		  )
		  AND NOT EXISTS (
		    SELECT 1 FROM inventory.item_source s
		    WHERE s.batch_id = $1 AND s.gtin14 IS NOT NULL
		      AND s.gtin14 = lpad(i.upc12, 14, '0')::bpchar
		  )
		ORDER BY i.item_id
		LIMIT $3`, batchID, afterID, limit)
	if err != nil {
		return nil, fmt.Errorf("scan uncovered: %w", err)
	}
	defer rows.Close()
	var out []uncoveredRow
	for rows.Next() {
		var row uncoveredRow
		var depAt *time.Time
		if err := rows.Scan(&row.itemID, &row.name, &row.categoryName, &row.hasBarcode, &depAt); err != nil {
			return nil, fmt.Errorf("scan uncovered row: %w", err)
		}
		row.deprecatedAt = depAt
		out = append(out, row)
	}
	return out, rows.Err()
}

// referencedItemIDs reports which of the given items are referenced by any
// user data — pantry rows, grocery lists, recipes, meal plans, favorites,
// or event recipes. The union deliberately overcounts rather than misses:
// a false reference only keeps a row visible.
func (e *Engine) referencedItemIDs(ctx context.Context, ids []int64) (map[int64]struct{}, error) {
	out := map[int64]struct{}{}
	queries := []string{
		`SELECT DISTINCT item_id FROM userprefs.household_item WHERE item_id = ANY($1)`,
		`SELECT DISTINCT item_id FROM grocery.grocery_list_item WHERE item_id = ANY($1)`,
		`SELECT DISTINCT item_id FROM recipe.recipe_item WHERE item_id = ANY($1)`,
		`SELECT DISTINCT item_id FROM mealplan.meal_slot_item WHERE item_id = ANY($1)`,
		`SELECT DISTINCT item_id FROM userprefs.user_item_favorite WHERE item_id = ANY($1)`,
		`SELECT DISTINCT item_id FROM event.event_recipe_item WHERE item_id = ANY($1)`,
	}
	for _, q := range queries {
		rows, err := e.pool.Query(ctx, q, ids)
		if err != nil {
			return nil, fmt.Errorf("reference check: %w", err)
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			out[id] = struct{}{}
		}
		rows.Close()
	}
	return out, nil
}

func (e *Engine) applyClassificationTx(ctx context.Context, tx pgx.Tx, batchID, itemID int64, class string, deprecate bool) error {
	if deprecate {
		_, err := tx.Exec(ctx, `
			UPDATE inventory.item
			SET classification = $2, classified_at = now(), deprecated_at = now(), deprecated_by_batch = $3,
			    updated_by = $4, updated_at = now()
			WHERE item_id = $1`, itemID, class, batchID, e.by)
		return err
	}
	_, err := tx.Exec(ctx, `
		UPDATE inventory.item
		SET classification = $2, classified_at = now(), updated_by = $3, updated_at = now()
		WHERE item_id = $1`, itemID, class, e.by)
	return err
}
