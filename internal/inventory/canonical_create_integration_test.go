package inventory

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Creation-time canonical matching (LEN-230 P2): an ingredient minted by a
// member must never stay nutritionally empty when the USDA archives know
// the food, and a variant spelling must fold onto the canonical ingredient
// instead of duplicating it.

// seedSourceRow inserts one staged Foundation/SR Legacy row plus optional
// nutrient rows — the minimum the canonical machinery reads.
func seedSourceRow(t *testing.T, ctx context.Context, pool *pgxpool.Pool, batchID, fdcID int64, desc, state string, calories float64) {
	t.Helper()
	_, err := pool.Exec(ctx, `
		INSERT INTO inventory.ingredient_source
			(batch_id, row_index, fdc_id, data_type, description_raw, review_state)
		VALUES ($1, $2, $3, 'SR Legacy', $4, $5)`,
		batchID, fdcID, fdcID, desc, state)
	require.NoError(t, err)
	if calories > 0 {
		_, err = pool.Exec(ctx, `
			INSERT INTO inventory.source_nutrient
				(batch_id, fdc_id, nutrient_fdc_id, nutrient_number, nutrient_name, nutrient_unit, amount)
			VALUES ($1, $2, 1008, '208', 'Energy', 'kcal', $3)`,
			batchID, fdcID, calories)
		require.NoError(t, err)
	}
}

func seedBatch(t *testing.T, ctx context.Context, pool *pgxpool.Pool) int64 {
	t.Helper()
	var id int64
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO inventory.import_batch (source_type, archive_filename, archive_sha256, archive_bytes, operator, status)
		VALUES ('srlegacy', 'canonical-test.zip', 'deadbeef', 1, 'canonical-test', 'completed') RETURNING batch_id`).Scan(&id))
	return id
}

func TestCanonicalCreateIntegration(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	ctx := context.Background()
	svc, pool := newIntegrationServiceWithPool(t, ctx)
	batch := seedBatch(t, ctx, pool)

	t.Run("variant spelling folds onto the canonical ingredient", func(t *testing.T) {
		// The minted catalog row — the canonical home of the food.
		var canonical int64
		require.NoError(t, pool.QueryRow(ctx, `
			INSERT INTO inventory.ingredient (name, is_active, created_by, updated_by)
			VALUES ('it canonical amaranth grain', TRUE, $1, $1) RETURNING ingredient_id`, itBy).Scan(&canonical))

		// "grains" singularizes to the same canonical key — the creation
		// must fold rather than mint a duplicate row.
		ing, meta, err := svc.GetOrCreateIngredient(ctx, "it canonical amaranth grains", nil, nil, itBy)
		require.NoError(t, err)
		assert.Equal(t, canonical, ing.IngredientID, "must return the canonical ingredient")
		assert.False(t, meta.Created)
		assert.False(t, meta.NutritionAttached)

		var count int
		require.NoError(t, pool.QueryRow(ctx,
			`SELECT count(*) FROM inventory.ingredient WHERE name LIKE 'it canonical amaranth%'`).Scan(&count))
		assert.Equal(t, 1, count, "no duplicate may be minted")
	})

	t.Run("lossy parent never folds creation", func(t *testing.T) {
		// "crackers" style catch-all: canonical key of the parent differs
		// from the specific food, so creation must proceed.
		require.NoError(t, pool.QueryRow(ctx, `
			INSERT INTO inventory.ingredient (name, is_active, created_by, updated_by)
			VALUES ('it parent crackers', TRUE, $1, $1) RETURNING ingredient_id`, itBy).Scan(new(int64)))
		ing, meta, err := svc.GetOrCreateIngredient(ctx, "it parent matzo crackers", nil, nil, itBy)
		require.NoError(t, err)
		assert.True(t, meta.Created, "specific food must mint its own row")
		assert.NotEqual(t, "it parent crackers", ing.Name)
	})

	t.Run("new creation attaches canonical nutrition", func(t *testing.T) {
		// USDA rows for a food with no ingredient yet — the pre-mint
		// production shape. Raw and cooked forms collapse; the raw row is
		// the representative.
		seedSourceRow(t, ctx, pool, batch, 9601, "Itattach grain, uncooked", "no_match", 368)
		seedSourceRow(t, ctx, pool, batch, 9602, "Itattach grain, cooked", "no_match", 120)

		ing, meta, err := svc.GetOrCreateIngredient(ctx, "itattach grain", nil, nil, itBy)
		require.NoError(t, err)
		assert.True(t, meta.Created)
		assert.True(t, meta.NutritionAttached, "USDA rows canonicalize to the same food")

		// The panel landed with FDC provenance — raw form wins (368 kcal).
		var amount float64
		require.NoError(t, pool.QueryRow(ctx, `
			SELECT n.amount FROM inventory.ingredient_nutrient n
			JOIN inventory.nutrient_type nt ON nt.nutrient_id = n.nutrient_id
			WHERE n.ingredient_id = $1 AND nt.name = 'Calories'`, ing.IngredientID).Scan(&amount))
		assert.InDelta(t, 368, amount, 0.01)

		// Homeless rows attached to the new ingredient.
		var attached int
		require.NoError(t, pool.QueryRow(ctx, `
			SELECT count(*) FROM inventory.ingredient_source
			WHERE ingredient_id = $1 AND review_state = 'auto_mapped'`, ing.IngredientID).Scan(&attached))
		assert.Equal(t, 2, attached)

		// Representative bookkeeping is consistent — exactly one rep row.
		var reps int
		require.NoError(t, pool.QueryRow(ctx, `
			SELECT count(*) FROM inventory.ingredient_source
			WHERE ingredient_id = $1 AND is_representative`, ing.IngredientID).Scan(&reps))
		assert.Equal(t, 1, reps)
	})

	t.Run("foreign-mapped rows donate panel without losing attachment", func(t *testing.T) {
		// Rows already mapped to a lossy parent: the food is the same, so
		// the panel copies — but the rows must stay with their original
		// ingredient and keep its representative bookkeeping untouched.
		var parent int64
		require.NoError(t, pool.QueryRow(ctx, `
			INSERT INTO inventory.ingredient (name, is_active, created_by, updated_by)
			VALUES ('it foreign parent', TRUE, $1, $1) RETURNING ingredient_id`, itBy).Scan(&parent))
		seedSourceRow(t, ctx, pool, batch, 9611, "Itforeign seed, raw", "no_match", 500)
		_, err := pool.Exec(ctx, `
			UPDATE inventory.ingredient_source SET ingredient_id = $1, review_state = 'auto_mapped'
			WHERE fdc_id = 9611`, parent)
		require.NoError(t, err)

		ing, meta, err := svc.GetOrCreateIngredient(ctx, "itforeign seed", nil, nil, itBy)
		require.NoError(t, err)
		require.True(t, meta.Created)
		assert.True(t, meta.NutritionAttached, "same canonical food — panel copies")

		// Panel present on the new ingredient.
		var amount float64
		require.NoError(t, pool.QueryRow(ctx, `
			SELECT n.amount FROM inventory.ingredient_nutrient n
			JOIN inventory.nutrient_type nt ON nt.nutrient_id = n.nutrient_id
			WHERE n.ingredient_id = $1 AND nt.name = 'Calories'`, ing.IngredientID).Scan(&amount))
		assert.InDelta(t, 500, amount, 0.01)

		// The row still belongs to the parent — never re-decided at runtime.
		var owner int64
		require.NoError(t, pool.QueryRow(ctx,
			`SELECT ingredient_id FROM inventory.ingredient_source WHERE fdc_id = 9611`).Scan(&owner))
		assert.Equal(t, parent, owner)
	})

	t.Run("unknown food mints bare and honest", func(t *testing.T) {
		_, meta, err := svc.GetOrCreateIngredient(ctx, "itdefinitelynotafood xyzzy", nil, nil, itBy)
		require.NoError(t, err)
		assert.True(t, meta.Created)
		assert.False(t, meta.NutritionAttached)
	})

	t.Run("exact-name dedupe short-circuits before canonical logic", func(t *testing.T) {
		_, first, err := svc.GetOrCreateIngredient(ctx, "it dedupe exact", nil, nil, itBy)
		require.NoError(t, err)
		require.True(t, first.Created)
		ing, second, err := svc.GetOrCreateIngredient(ctx, "  IT DEDUPE EXACT  ", nil, nil, itBy)
		require.NoError(t, err)
		assert.False(t, second.Created)
		assert.NotZero(t, ing.IngredientID)
	})
}
