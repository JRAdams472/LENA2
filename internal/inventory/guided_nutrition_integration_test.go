package inventory

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Guided nutrient sourcing (LEN-230 P3): a member's explicit pick in the
// popup copies the item's gram-denominated nutrient rows onto the
// ingredient per-100g with item provenance, never overwrites existing
// rows, and writes the catalog link with 'member_guided' provenance.

func TestGuidedNutritionIntegration(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	ctx := context.Background()
	svc, pool := newIntegrationServiceWithPool(t, ctx)

	cat, err := svc.CreateCategory(ctx, "IT Guided Category", "", false, itBy)
	require.NoError(t, err)
	mkItem := func(name string) Item {
		w := 100.0
		it, err := svc.CreateItem(ctx, Item{
			Name:       name,
			CategoryID: cat.CategoryID,
			UnitID:     unitID(t, ctx, svc, "g"),
			NetWeight:  &w,
			IsMetric:   true,
		}, itBy)
		require.NoError(t, err)
		return it
	}
	type nutRow struct {
		amount  float64
		basis   float64
		srcItem *int64
		fdc     *int64
	}
	readNutrients := func(ingID int64) []nutRow {
		rows, err := pool.Query(ctx,
			`SELECT amount, basis_quantity, source_item_id, fdc_id FROM inventory.ingredient_nutrient WHERE ingredient_id = $1 ORDER BY nutrient_id`, ingID)
		require.NoError(t, err)
		defer rows.Close()
		var out []nutRow
		for rows.Next() {
			var r nutRow
			require.NoError(t, rows.Scan(&r.amount, &r.basis, &r.srcItem, &r.fdc))
			out = append(out, r)
		}
		return out
	}

	mkIngredient := func(name string) int64 {
		ing, _, err := svc.GetOrCreateIngredient(ctx, name, nil, nil, itBy)
		require.NoError(t, err)
		return ing.IngredientID
	}
	gramID := unitID(t, ctx, svc, "g")

	t.Run("panel copies per-100g with item provenance and link writes member_guided", func(t *testing.T) {
		item := mkItem("IT Guided Matzo Meal")
		ingID := mkIngredient("it guided matzo meal")
		nt, err := svc.CreateNutrientType(ctx, "IT Guided Calories", "kcal")
		require.NoError(t, err)

		// Per-100g row — the common case — copies verbatim.
		_, err = svc.CreateFoodNutrient(ctx, item.ItemID, nt.NutrientID, 395.0, itBy)
		require.NoError(t, err)

		copied, err := svc.AttachIngredientNutritionFromItem(ctx, ingID, item.ItemID, itBy)
		require.NoError(t, err)
		assert.Equal(t, int64(1), copied)

		rows := readNutrients(ingID)
		require.Len(t, rows, 1)
		assert.InDelta(t, 395.0, rows[0].amount, 0.0001)
		assert.InDelta(t, 100.0, rows[0].basis, 0.0001)
		require.NotNil(t, rows[0].srcItem, "item provenance is stamped")
		assert.Equal(t, item.ItemID, *rows[0].srcItem)
		assert.Nil(t, rows[0].fdc, "item-sourced rows carry no fdc provenance")

		// The link lands with member_guided provenance.
		var linkSrc string
		var linked int64
		require.NoError(t, pool.QueryRow(ctx,
			`SELECT ingredient_id, ingredient_link_source FROM inventory.item WHERE item_id = $1`, item.ItemID).
			Scan(&linked, &linkSrc))
		assert.Equal(t, ingID, linked)
		assert.Equal(t, "member_guided", linkSrc)
	})

	t.Run("serving-sized gram basis converts to per-100g", func(t *testing.T) {
		item := mkItem("IT Guided Serving Item")
		ingID := mkIngredient("it guided serving food")
		nt, err := svc.CreateNutrientType(ctx, "IT Guided Serving Nutrient", "mg")
		require.NoError(t, err)

		// 11.2 mg per 28 g serving — must land as 40 mg per 100 g.
		_, err = pool.Exec(ctx, `
			INSERT INTO inventory.food_nutrient (food_id, nutrient_id, amount, basis_quantity, basis_unit_id, created_by)
			VALUES ($1, $2, 11.2, 28, $3, $4)`, item.ItemID, nt.NutrientID, gramID, itBy)
		require.NoError(t, err)

		copied, err := svc.AttachIngredientNutritionFromItem(ctx, ingID, item.ItemID, itBy)
		require.NoError(t, err)
		assert.Equal(t, int64(1), copied)
		rows := readNutrients(ingID)
		require.Len(t, rows, 1)
		assert.InDelta(t, 40.0, rows[0].amount, 0.001)
	})

	t.Run("non-gram rows are honestly skipped", func(t *testing.T) {
		item := mkItem("IT Guided Volume Item")
		ingID := mkIngredient("it guided volume food")
		nt, err := svc.CreateNutrientType(ctx, "IT Guided Volume Nutrient", "mg")
		require.NoError(t, err)
		cupID := unitID(t, ctx, svc, "cup")

		_, err = pool.Exec(ctx, `
			INSERT INTO inventory.food_nutrient (food_id, nutrient_id, amount, basis_quantity, basis_unit_id, created_by)
			VALUES ($1, $2, 5.0, 1, $3, $4)`, item.ItemID, nt.NutrientID, cupID, itBy)
		require.NoError(t, err)

		copied, err := svc.AttachIngredientNutritionFromItem(ctx, ingID, item.ItemID, itBy)
		require.NoError(t, err)
		assert.Equal(t, int64(0), copied, "cup-denominated rows cannot convert without portion data")
		assert.Empty(t, readNutrients(ingID))
	})

	t.Run("existing rows are never overwritten", func(t *testing.T) {
		item := mkItem("IT Guided Protect Item")
		ingID := mkIngredient("it guided protect food")
		nt, err := svc.CreateNutrientType(ctx, "IT Guided Protect Nutrient", "kcal")
		require.NoError(t, err)

		// Pre-existing FDC-provenance panel row.
		_, err = pool.Exec(ctx, `
			INSERT INTO inventory.ingredient_nutrient (ingredient_id, nutrient_id, amount, basis_quantity, basis_unit_id, fdc_id, created_by)
			VALUES ($1, $2, 111.0, 100, $3, 999001, $4)`, ingID, nt.NutrientID, gramID, itBy)
		require.NoError(t, err)
		_, err = svc.CreateFoodNutrient(ctx, item.ItemID, nt.NutrientID, 395.0, itBy)
		require.NoError(t, err)

		copied, err := svc.AttachIngredientNutritionFromItem(ctx, ingID, item.ItemID, itBy)
		require.NoError(t, err)
		assert.Equal(t, int64(0), copied, "conflicting rows skip rather than overwrite")
		rows := readNutrients(ingID)
		require.Len(t, rows, 1)
		assert.InDelta(t, 111.0, rows[0].amount, 0.0001, "FDC value survives")

		// The link still writes — panel protection must not block linking.
		var linked int64
		require.NoError(t, pool.QueryRow(ctx,
			`SELECT ingredient_id FROM inventory.item WHERE item_id = $1`, item.ItemID).Scan(&linked))
		assert.Equal(t, ingID, linked)
	})

	t.Run("missing item returns not found", func(t *testing.T) {
		ingID := mkIngredient("it guided orphan food")
		_, err := svc.AttachIngredientNutritionFromItem(ctx, ingID, 999999999, itBy)
		require.Error(t, err)
	})
}
