package fdcmap

import (
	"archive/zip"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/JRAdams472/LENA2/internal/app/fdcimport"
	"github.com/JRAdams472/LENA2/internal/testutil"
)

func writeZip(t *testing.T, payload string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "archive.zip")
	f, err := os.Create(path) //nolint:gosec // test-controlled temp path
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("food.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(payload)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func srRows(rows ...string) string {
	return `{"SRFoods":[` + strings.Join(rows, ",") + `]}`
}

// srRow builds one SR Legacy record. ndbNumber is a bare JSON number,
// matching the real archives.
func srRow(fdcID int, desc string, nutrients string, portions string) string {
	return fmt.Sprintf(`{"fdcId":%d,"dataType":"SR Legacy","description":%q,"ndbNumber":%d,
		"foodCategory":{"id":1,"code":"0100","description":"Dairy and Egg Products"},
		"publicationDate":"2019-04-01",
		"foodNutrients":[%s],
		"foodPortions":[%s]}`, fdcID, desc, fdcID, nutrients, portions)
}

func nutrient(number string, id int, amount float64, unit string) string {
	return fmt.Sprintf(`{"amount":%v,"nutrient":{"id":%d,"number":%q,"name":"X","unitName":%q}}`,
		amount, id, number, unit)
}

func portion(_ int, amount, grams float64, desc, unit string) string {
	return fmt.Sprintf(`{"amount":%v,"gramWeight":%v,"portionDescription":%q,"measureUnit":{"name":%q}}`,
		amount, grams, desc, unit)
}

func importSR(t *testing.T, ctx context.Context, pool *pgxpool.Pool, payload string) int64 {
	t.Helper()
	report, err := fdcimport.New(pool).Import(ctx, fdcimport.Options{
		SourceType: "srlegacy", ArchivePath: writeZip(t, payload), Operator: "test",
	})
	require.NoError(t, err)
	require.Equal(t, "completed", report.Status)
	return report.BatchID
}

// findIngredient locates a seeded catalog ingredient by exact name.
func findIngredient(t *testing.T, ctx context.Context, pool *pgxpool.Pool, name string) int64 {
	t.Helper()
	var id int64
	err := pool.QueryRow(ctx,
		`SELECT ingredient_id FROM inventory.ingredient WHERE name = $1`, name).Scan(&id)
	require.NoError(t, err, "ingredient %q must exist in the seed catalog", name)
	return id
}

func TestMapIngredientsEndToEnd(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}

	eggID := findIngredient(t, ctx, pool, "eggs")
	butterID := findIngredient(t, ctx, pool, "butter")

	importSR(t, ctx, pool, srRows(
		srRow(9101, "Egg, whole, raw, fresh",
			nutrient("208", 1008, 143, "kcal")+","+nutrient("203", 1003, 12.6, "g"),
			portion(1, 1, 50, "large", "large")),
		srRow(9102, "Egg, whole, cooked, hard-boiled",
			nutrient("208", 1008, 155, "kcal"), ""),
		srRow(9103, "Butter, salted",
			nutrient("208", 1008, 717, "kcal"),
			portion(1, 1, 14.2, "tbsp", "tbsp")),
		srRow(9104, "Rice, brown, parboiled, dry, UNCLE BEN'S",
			nutrient("208", 1008, 370, "kcal"), ""),
		srRow(9105, "Bacon, meatless",
			nutrient("208", 1008, 310, "kcal"), ""),
	))

	eng := NewEngine(pool, "test-fdcmap")
	report, err := eng.MapIngredients(ctx)
	require.NoError(t, err)
	assert.Greater(t, report.AutoMapped, int64(0))

	// Egg rows map to eggs; the raw row is the representative (lower penalty).
	var repFdc int64
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT fdc_id FROM inventory.ingredient_source
		WHERE ingredient_id = $1 AND is_representative`, eggID).Scan(&repFdc))
	assert.Equal(t, int64(9101), repFdc, "raw fresh egg should be the representative")

	// Cooked variant maps too but loses representative selection.
	var cookedState string
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT review_state FROM inventory.ingredient_source WHERE fdc_id = 9102`).Scan(&cookedState))
	assert.Equal(t, "auto_mapped", cookedState)

	// Brand rows are rejected, never mapped.
	var brandState string
	var brandIng *int64
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT review_state, ingredient_id FROM inventory.ingredient_source WHERE fdc_id = 9104`).Scan(&brandState, &brandIng))
	assert.Equal(t, "rejected", brandState)
	assert.Nil(t, brandIng)

	// Non-food analogues are rejected.
	var disqState string
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT review_state FROM inventory.ingredient_source WHERE fdc_id = 9105`).Scan(&disqState))
	assert.Equal(t, "rejected", disqState)

	// Nutrient panel copied per-100g with the energy canonicalization.
	var calories, protein float64
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT amount FROM inventory.ingredient_nutrient n
		JOIN inventory.nutrient_type t ON t.nutrient_id = n.nutrient_id
		WHERE n.ingredient_id = $1 AND t.name = 'Calories'`, eggID).Scan(&calories))
	assert.InDelta(t, 143, calories, 0.01)
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT amount FROM inventory.ingredient_nutrient n
		JOIN inventory.nutrient_type t ON t.nutrient_id = n.nutrient_id
		WHERE n.ingredient_id = $1 AND t.name = 'Protein'`, eggID).Scan(&protein))
	assert.InDelta(t, 12.6, protein, 0.01)

	// Portions copied verbatim — the count-to-gram bridge.
	var largeGrams float64
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT gram_weight FROM inventory.ingredient_portion
		WHERE ingredient_id = $1 AND portion_description = 'large'`, eggID).Scan(&largeGrams))
	assert.InDelta(t, 50, largeGrams, 0.01)

	// Aliases: "whole egg" from the canonical inversion, "egg" singular variant.
	var aliases []string
	rows, err := pool.Query(ctx,
		`SELECT alias FROM inventory.ingredient_alias WHERE ingredient_id = $1`, eggID)
	require.NoError(t, err)
	for rows.Next() {
		var a string
		require.NoError(t, rows.Scan(&a))
		aliases = append(aliases, a)
	}
	rows.Close()
	assert.Contains(t, aliases, "egg")

	// Butter's representative is the salted row (only candidate).
	var butterRep int64
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT fdc_id FROM inventory.ingredient_source
		WHERE ingredient_id = $1 AND is_representative`, butterID).Scan(&butterRep))
	assert.Equal(t, int64(9103), butterRep)

	// Idempotency: second run leaves identical end state.
	before := countRows(t, ctx, pool)
	report2, err := eng.MapIngredients(ctx)
	require.NoError(t, err)
	after := countRows(t, ctx, pool)
	assert.Equal(t, before, after, "second run must not duplicate rows: %+v", report2)
}

func countRows(t *testing.T, ctx context.Context, pool *pgxpool.Pool) [3]int {
	t.Helper()
	var out [3]int
	for i, q := range []string{
		`SELECT count(*) FROM inventory.ingredient_nutrient`,
		`SELECT count(*) FROM inventory.ingredient_portion`,
		`SELECT count(*) FROM inventory.ingredient_alias`,
	} {
		require.NoError(t, pool.QueryRow(ctx, q).Scan(&out[i]))
	}
	return out
}

func TestInvertedCommoditySegmentIdentity(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}

	// "Milk, buttermilk, fluid, cultured" carries its true identity in the
	// modifier position — USDA inverts commodities. The segment-exact rule
	// must map it deterministically to buttermilk, never to plain milk.
	milkID := findIngredient(t, ctx, pool, "milk")
	buttermilkID := findIngredient(t, ctx, pool, "buttermilk")
	importSR(t, ctx, pool, srRows(
		srRow(9201, "Milk, buttermilk, fluid, cultured, reduced fat", nutrient("208", 1008, 40, "kcal"), ""),
	))

	eng := NewEngine(pool, "test-fdcmap")
	_, err = eng.MapIngredients(ctx)
	require.NoError(t, err)

	var state string
	var ingID *int64
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT review_state, ingredient_id FROM inventory.ingredient_source WHERE fdc_id = 9201`).Scan(&state, &ingID))
	assert.Equal(t, "auto_mapped", state)
	require.NotNil(t, ingID)
	assert.Equal(t, buttermilkID, *ingID, "inverted commodity must resolve to its segment identity")
	assert.NotEqual(t, milkID, *ingID)
}

func TestStarterCatalogUntouched(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}

	var before int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM inventory.ingredient`).Scan(&before))

	importSR(t, ctx, pool, srRows(
		srRow(9301, "Quail, raw", nutrient("208", 1008, 192, "kcal"), ""),
	))
	eng := NewEngine(pool, "test-fdcmap")
	_, err = eng.MapIngredients(ctx)
	require.NoError(t, err)

	// Quail matches nothing — and critically no ingredient is created,
	// merged, or renamed for it. The 413-row starter catalog is stable.
	var after int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM inventory.ingredient`).Scan(&after))
	assert.Equal(t, before, after)
}
