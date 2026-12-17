package fdcmap

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/JRAdams472/LENA2/internal/testutil"
)

func countIngredients(t *testing.T, ctx context.Context, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM inventory.ingredient`).Scan(&n))
	return n
}

func TestMintMissingEndToEnd(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}

	importSR(t, ctx, pool, srRows(
		// The matzo meal incident — a canonical USDA food with no starter
		// ingredient. Raw and cooked quinoa forms must collapse into ONE
		// minted ingredient; the plainest form wins representative.
		srRow(9401, "Matzo meal",
			nutrient("208", 1008, 389, "kcal")+","+nutrient("203", 1003, 10.1, "g"),
			portion(1, 0.5, 56, "cup", "cup")),
		srRow(9402, "Amaranth grain, uncooked",
			nutrient("208", 1008, 368, "kcal")+","+nutrient("203", 1003, 14.1, "g"),
			portion(1, 1, 170, "cup", "cup")),
		srRow(9403, "Amaranth grain, cooked",
			nutrient("208", 1008, 120, "kcal"), ""),
		// Control: eggs exist in the starter catalog, so this row
		// auto-maps in the map pass and the mint pass never sees it.
		srRow(9404, "Egg, whole, raw, fresh",
			nutrient("208", 1008, 143, "kcal"), ""),
	))

	eng := NewEngine(pool, "test-fdcmint")
	mapReport, err := eng.MapIngredients(ctx)
	require.NoError(t, err)
	assert.Greater(t, mapReport.NoMatch, int64(0), "matzo/quinoa rows must be unmatched before minting")

	// The shared db accumulates no_match rows from sibling tests in this
	// package, so exact report counts are order-dependent — assert on the
	// rows this test owns. My three no-match rows are two distinct foods,
	// and the two amaranth forms must collapse into one ingredient.
	var myNoMatch int
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT count(*) FROM inventory.ingredient_source
		WHERE fdc_id IN (9401, 9402, 9403) AND review_state = 'no_match'`).Scan(&myNoMatch))
	assert.Equal(t, 3, myNoMatch, "matzo/amaranth rows must be unmatched before minting")

	report, err := eng.MintMissing(ctx)
	require.NoError(t, err)
	assert.Contains(t, report.MintedIngredients, "matzo meal")
	assert.Contains(t, report.MintedIngredients, "amaranth grain")
	afterFirst := countIngredients(t, ctx, pool)

	// Matzo meal carries the USDA panel and portions.
	var matzoID int64
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT ingredient_id FROM inventory.ingredient WHERE name = 'matzo meal'`).Scan(&matzoID))
	var calories float64
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT amount FROM inventory.ingredient_nutrient n
		JOIN inventory.nutrient_type t ON t.nutrient_id = n.nutrient_id
		WHERE n.ingredient_id = $1 AND t.name = 'Calories'`, matzoID).Scan(&calories))
	assert.InDelta(t, 389, calories, 0.01)
	var cupGrams float64
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT gram_weight FROM inventory.ingredient_portion
		WHERE ingredient_id = $1 AND portion_description = 'cup'`, matzoID).Scan(&cupGrams))
	assert.InDelta(t, 56, cupGrams, 0.01)
	// Provenance is FDC-derived, never hand-curated.
	var fdcProvenance int64
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT fdc_id FROM inventory.ingredient_nutrient
		WHERE ingredient_id = $1 LIMIT 1`, matzoID).Scan(&fdcProvenance))
	assert.Equal(t, int64(9401), fdcProvenance)

	// Quinoa: ONE ingredient, and the uncooked row (368 kcal — the dry
	// form) is the representative, not the cooked one.
	var quinoaID, quinoaRep int64
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT ingredient_id FROM inventory.ingredient WHERE name = 'amaranth grain'`).Scan(&quinoaID))
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT fdc_id FROM inventory.ingredient_source
		WHERE ingredient_id = $1 AND is_representative`, quinoaID).Scan(&quinoaRep))
	assert.Equal(t, int64(9402), quinoaRep, "the uncooked row should be amaranth's representative")

	// Every no-match row attached to its minted ingredient.
	var state string
	var ingID *int64
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT review_state, ingredient_id FROM inventory.ingredient_source WHERE fdc_id = 9403`).Scan(&state, &ingID))
	assert.Equal(t, "auto_mapped", state)
	require.NotNil(t, ingID)
	assert.Equal(t, quinoaID, *ingID)

	// The control egg row never entered the mint pass.
	assert.NotContains(t, report.MintedIngredients, "eggs")

	// Aliases landed for the minted ingredients.
	var aliasCount int
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT count(*) FROM inventory.ingredient_alias WHERE ingredient_id = $1`, quinoaID).Scan(&aliasCount))
	assert.Greater(t, aliasCount, 0)

	// Idempotency: the second run mints nothing new — every no_match row
	// was consumed by the first pass.
	report2, err := eng.MintMissing(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(0), report2.NoMatchRowsScanned)
	assert.Equal(t, int64(0), report2.IngredientsMinted)
	assert.Equal(t, afterFirst, countIngredients(t, ctx, pool), "second run must not mint again")
}

func TestMintOrFoldCollision(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}

	// Pre-seed the exact display name the mint pass would generate — the
	// group must fold into the existing row, never violate uniqueness.
	var existing int64
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO inventory.ingredient (name, is_active, created_by, updated_by)
		VALUES ('spelt flour', TRUE, 'test', 'test') RETURNING ingredient_id`).Scan(&existing))

	eng := NewEngine(pool, "test-fdcmint")
	id, minted, err := eng.mintOrFold(ctx, "spelt flour", map[string]int64{"spelt flour": existing})
	require.NoError(t, err)
	assert.False(t, minted)
	assert.Equal(t, existing, id)

	// And the insert-conflict path: name taken but absent from the caller's
	// index (the realistic race the fold exists for).
	id2, minted2, err := eng.mintOrFold(ctx, "spelt flour", map[string]int64{})
	require.NoError(t, err)
	assert.False(t, minted2)
	assert.Equal(t, existing, id2)
}
