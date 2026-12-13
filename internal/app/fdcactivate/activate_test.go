package fdcactivate

import (
	"archive/zip"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JRAdams472/LENA2/internal/app/fdcimport"
	"github.com/JRAdams472/LENA2/internal/testutil"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writeZip builds a single-member zip archive with the given JSON payload.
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

func brandedRows(rows ...string) string {
	return `{"BrandedFoods":[` + strings.Join(rows, ",") + `]}`
}

func brandedRow(fdcID int, gtin, desc, owner string) string {
	return fmt.Sprintf(`{"fdcId":%d,"gtinUpc":%q,"description":%q,"brandOwner":%q,"brandName":"X",
		"brandedFoodCategory":"Snacks","servingSize":28,"servingSizeUnit":"g","marketCountry":"United States",
		"publicationDate":"2021-10-28","ingredients":"SALT.","householdServingFullText":"1 oz",
		"foodNutrients":[{"amount":100,"nutrient":{"id":1008,"number":"208","name":"Energy","unitName":"kcal"}},
		{"amount":8.5,"nutrient":{"id":1003,"number":"203","name":"Protein","unitName":"g"}}]}`, fdcID, gtin, desc, owner)
}

// importRows stages synthetic rows through the real P1 importer and returns
// the batch id — activation tests exercise the real chain end to end.
func importRows(t *testing.T, ctx context.Context, pool *pgxpool.Pool, payload string) int64 {
	t.Helper()
	report, err := fdcimport.New(pool).Import(ctx, fdcimport.Options{
		SourceType: "branded", ArchivePath: writeZip(t, payload), Operator: "test",
	})
	require.NoError(t, err)
	require.Equal(t, "completed", report.Status)
	return report.BatchID
}

func seedItem(t *testing.T, ctx context.Context, pool *pgxpool.Pool, name, upc12, upc14 string) int64 {
	t.Helper()
	var itemID int64
	err := pool.QueryRow(ctx, `
		INSERT INTO inventory.item (name, category_id, unit_id, upc12, upc14, status, created_by)
		VALUES ($1,
		        (SELECT category_id FROM inventory.category LIMIT 1),
		        (SELECT unit_id FROM inventory.unit WHERE name = 'gram' LIMIT 1),
		        nullif($2::text, ''), nullif($3::text, ''), 'approved', 'test')
		RETURNING item_id`, name, upc12, upc14).Scan(&itemID)
	require.NoError(t, err)
	return itemID
}

func TestEnrichOverlapEndToEnd(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}

	// Existing catalog row with the same product barcode: upc12 012345678905
	// zero-pads to the FDC GTIN-14 form.
	itemID := seedItem(t, ctx, pool, "Old Noisy Name", "012345678905", "00012345678905")

	batchID := importRows(t, ctx, pool, brandedRows(
		brandedRow(1001, "012345678905", "MORTON COARSE KOSHER SALT, SALT", "MORTON SALT INC")))

	eng := NewEngine(pool, "test-activation")
	r := &Report{ClassifiedCounts: map[string]int64{}}
	require.NoError(t, eng.EnrichOverlaps(ctx, batchID, r))

	assert.Equal(t, int64(1), r.OverlapCandidates)
	assert.Equal(t, int64(1), r.Enriched)
	assert.Equal(t, int64(0), r.EnrichConflicts)

	var name, class, household, ingredients string
	var servingSize *float64
	var brandName *string
	err = pool.QueryRow(ctx, `
		SELECT i.name, coalesce(i.classification, ''), coalesce(i.household_serving_text, ''),
		       coalesce(i.ingredients_statement, ''), i.serving_size,
		       (SELECT b.name FROM inventory.brand b WHERE b.brand_id = i.brand_id)
		FROM inventory.item i WHERE item_id = $1`, itemID).
		Scan(&name, &class, &household, &ingredients, &servingSize, &brandName)
	require.NoError(t, err)
	assert.Equal(t, "Morton Coarse Kosher Salt", name, "composed display name — duplicate trailing segment collapsed")
	assert.Equal(t, "food", class)
	assert.Equal(t, "1 oz", household)
	assert.Equal(t, "SALT.", ingredients)
	require.NotNil(t, servingSize)
	assert.InDelta(t, 28, *servingSize, 0.001)
	require.NotNil(t, brandName)
	assert.Equal(t, "X", *brandName, "brandName beats brandOwner in resolution order")

	// Nutrients: canonical panel written per-100g.
	var nutrientCount int
	var calories float64
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT count(*), coalesce(max(case when nt.name = 'Calories' then amount end), 0)
		FROM inventory.food_nutrient fn JOIN inventory.nutrient_type nt ON nt.nutrient_id = fn.nutrient_id
		WHERE fn.food_id = $1`, itemID).Scan(&nutrientCount, &calories))
	assert.Equal(t, 2, nutrientCount, "energy + protein mapped")
	assert.InDelta(t, 100, calories, 0.001)

	// Staging linkage and activation marker.
	var activation string
	var linkedID int64
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT coalesce(activation, ''), coalesce(item_id, 0) FROM inventory.item_source WHERE batch_id = $1 AND fdc_id = 1001`,
		batchID).Scan(&activation, &linkedID))
	assert.Equal(t, "enriched", activation)
	assert.Equal(t, itemID, linkedID)

	// Idempotency: a second pass finds nothing to do.
	r2 := &Report{ClassifiedCounts: map[string]int64{}}
	require.NoError(t, eng.EnrichOverlaps(ctx, batchID, r2))
	assert.Equal(t, int64(0), r2.OverlapCandidates)
}

// The branded archive genuinely contains impossible nutrient junk (1e6+ mg
// per 100 g — scientific-notation amounts in the raw JSON). Outliers must
// drop into conflict forensics without crashing the enrichment batch.
func TestEnrichNutrientOutlierQuarantined(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}

	itemID := seedItem(t, ctx, pool, "Outlier Product", "012345678910", "00012345678910")

	row := `{"fdcId":2002,"gtinUpc":"012345678910","description":"OUTLIER PRODUCT","brandOwner":"X",
		"brandedFoodCategory":"Snacks","servingSize":28,"servingSizeUnit":"g","marketCountry":"United States",
		"publicationDate":"2021-10-28",
		"foodNutrients":[{"amount":100,"nutrient":{"id":1008,"number":"208","name":"Energy","unitName":"kcal"}},
		{"amount":1.05E+6,"nutrient":{"id":1092,"number":"306","name":"Potassium, K","unitName":"mg"}}]}`
	batchID := importRows(t, ctx, pool, brandedRows(row))

	eng := NewEngine(pool, "test-activation")
	r := &Report{ClassifiedCounts: map[string]int64{}}
	require.NoError(t, eng.EnrichOverlaps(ctx, batchID, r), "junk nutrients must not crash enrichment")
	assert.Equal(t, int64(1), r.Enriched)

	var nutrientCount int
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT count(*) FROM inventory.food_nutrient WHERE food_id = $1`, itemID).Scan(&nutrientCount))
	assert.Equal(t, 1, nutrientCount, "only the valid calorie row lands — outlier potassium dropped")

	var conflicts int
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT count(*) FROM inventory.import_conflict WHERE batch_id = $1 AND conflict_type = 'nutrient_outlier'`, batchID).Scan(&conflicts))
	assert.Equal(t, 1, conflicts, "outlier quarantined in conflict forensics")
}

func TestEnrichSkipsUserSovereign(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}
	uid := testutil.MustUser(ctx, t, pool, "sovereign@example.com")

	var itemID int64
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO inventory.item (name, category_id, unit_id, upc12, status, submitted_by_user_id, created_by)
		VALUES ('My Handwritten Row',
		        (SELECT category_id FROM inventory.category LIMIT 1),
		        (SELECT unit_id FROM inventory.unit WHERE name = 'gram' LIMIT 1),
		        '012345678906', 'pending', $1, 'test')
		RETURNING item_id`, uid).Scan(&itemID))

	batchID := importRows(t, ctx, pool, brandedRows(
		brandedRow(1002, "012345678906", "FDC VERSION OF THE PRODUCT", "SOME OWNER")))

	eng := NewEngine(pool, "test-activation")
	r := &Report{ClassifiedCounts: map[string]int64{}}
	require.NoError(t, eng.EnrichOverlaps(ctx, batchID, r))
	assert.Equal(t, int64(1), r.SkippedUserSovereign)
	assert.Equal(t, int64(0), r.Enriched)

	var name string
	require.NoError(t, pool.QueryRow(ctx, `SELECT name FROM inventory.item WHERE item_id = $1`, itemID).Scan(&name))
	assert.Equal(t, "My Handwritten Row", name, "user row untouched")

	var conflicts int
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT count(*) FROM inventory.import_conflict WHERE batch_id = $1 AND conflict_type = 'user_sovereign'`, batchID).Scan(&conflicts))
	assert.Equal(t, 1, conflicts, "flagged for review, not overwritten")
}

func TestClassifyAndDeprecate(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}

	// Non-food uncovered rows should classify + deprecate; covered or
	// referenced rows must not deprecate.
	pantr := seedItem(t, ctx, pool, "Test Nonfood Pantyhose Queen", "", "")
	bleach := seedItem(t, ctx, pool, "Test Nonfood Bleach Cleaner", "", "")
	salt := seedItem(t, ctx, pool, "Test Food Plain Salt", "111222333444", "")
	staple := seedItem(t, ctx, pool, "Test Food Staple Flour", "", "")
	// Referenced: pantry row exists for bleach.
	uid := testutil.MustUser(ctx, t, pool, "pantry-owner@example.com")
	var hhid int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT household_id FROM identity.users WHERE user_id = $1`, uid).Scan(&hhid))
	_, err = pool.Exec(ctx, `INSERT INTO userprefs.household_item (household_id, item_id, current_qty, created_by)
		VALUES ($1, $2, 1, 'test')`, hhid, bleach)
	require.NoError(t, err)

	// FDC batch covers nothing here.
	batchID := importRows(t, ctx, pool, brandedRows(
		brandedRow(1003, "012345678907", "UNRELATED FDC PRODUCT", "OWNER")))

	eng := NewEngine(pool, "test-activation")
	r := &Report{ClassifiedCounts: map[string]int64{}}
	require.NoError(t, eng.ClassifyCurrentOnly(ctx, batchID, r))

	var class string
	var deprecated bool
	lookup := func(id int64) (string, bool) {
		require.NoError(t, pool.QueryRow(ctx,
			`SELECT coalesce(classification, ''), deprecated_at IS NOT NULL FROM inventory.item WHERE item_id = $1`, id).
			Scan(&class, &deprecated))
		return class, deprecated
	}

	c, d := lookup(pantr)
	assert.Equal(t, "beauty", c)
	assert.True(t, d, "unreferenced non-food deprecated")

	c, d = lookup(bleach)
	assert.Equal(t, "cleaning", c)
	assert.False(t, d, "referenced rows never deprecated")

	c, d = lookup(salt)
	assert.Equal(t, "food", c)
	assert.True(t, d, "food rows WITH barcodes that FDC doesn't cover deprecate — the junk-product population")

	c, d = lookup(staple)
	assert.Equal(t, "food", c)
	assert.False(t, d, "barcode-less food rows are deprecation-exempt: they are the generic-ingredient substrate whose FDC coverage cannot be established by barcode")
}

func TestMaterializeEndToEnd(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}

	batchID := importRows(t, ctx, pool, brandedRows(
		brandedRow(1004, "012345678908", "CHOCOLATE CHIP GRANOLA BAR, CHOCOLATE CHIP", "QUAKER")))

	eng := NewEngine(pool, "test-activation")
	res, err := eng.Materialize(ctx, batchID, 1004, "")
	require.NoError(t, err)
	assert.False(t, res.AlreadyExisted)
	assert.False(t, res.LinkedExisting)
	assert.Equal(t, 2, res.NutrientRows)

	var name, upc14 string
	var depExists bool
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT name, coalesce(upc14, ''), deprecated_at IS NOT NULL FROM inventory.item WHERE item_id = $1`, res.ItemID).
		Scan(&name, &upc14, &depExists))
	assert.Equal(t, "Chocolate Chip Granola Bar", name)
	assert.False(t, depExists)
	assert.NotEmpty(t, upc14)

	// Idempotent re-pick.
	res2, err := eng.Materialize(ctx, batchID, 1004, "")
	require.NoError(t, err)
	assert.Equal(t, res.ItemID, res2.ItemID)
	assert.True(t, res2.AlreadyExisted)

	// Barcode pre-existing in catalog links rather than duplicates.
	existing := seedItem(t, ctx, pool, "Pre Existing Same Barcode", "012345678909", "00012345678909")
	batchID2 := importRows(t, ctx, pool, brandedRows(
		brandedRow(1005, "012345678909", "FDC RENAME CANDIDATE", "OWNER")))
	res3, err := eng.Materialize(ctx, batchID2, 1005, "")
	require.NoError(t, err)
	assert.Equal(t, existing, res3.ItemID)
	assert.True(t, res3.LinkedExisting)
}
