package fdclink

import (
	"context"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/JRAdams472/LENA2/internal/testutil"
)

func insertItem(t *testing.T, ctx context.Context, pool *pgxpool.Pool, name, brand, stmt string, ingredientID *int64) int64 {
	t.Helper()
	var brandID *int64
	if brand != "" {
		err := pool.QueryRow(ctx,
			`INSERT INTO inventory.brand (name, created_by) VALUES ($1, 'test')
			 ON CONFLICT (name) DO UPDATE SET name = EXCLUDED.name RETURNING brand_id`, brand).Scan(&brandID)
		require.NoError(t, err)
	}
	var id int64
	err := pool.QueryRow(ctx, `
		INSERT INTO inventory.item (name, brand_id, category_id, unit_id, ingredient_id, ingredients_statement, created_by)
		VALUES ($1, $2,
		        (SELECT category_id FROM inventory.category ORDER BY category_id LIMIT 1),
		        (SELECT unit_id FROM inventory.unit WHERE name = 'each'), $3, $4, 'test')
		RETURNING item_id`, name, brandID, ingredientID, stmt).Scan(&id)
	require.NoError(t, err)
	return id
}

func linkedIngredient(t *testing.T, ctx context.Context, pool *pgxpool.Pool, itemID int64) (int64, string) {
	t.Helper()
	var ingID *int64
	var src *string
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT ingredient_id, ingredient_link_source FROM inventory.item WHERE item_id = $1`, itemID).Scan(&ingID, &src))
	if ingID == nil {
		return 0, ""
	}
	s := ""
	if src != nil {
		s = *src
	}
	return *ingID, s
}

func setupLinkTest(t *testing.T, ctx context.Context) *pgxpool.Pool {
	t.Helper()
	pool, err := testutil.SharedTestDB(t, ctx)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}
	return pool
}

func TestLinkItemsEndToEnd(t *testing.T) {
	ctx := context.Background()
	pool := setupLinkTest(t, ctx)

	// Unique namespace for this test's rows — the shared database carries
	// seed catalog items, and other tests' rows must not interfere.
	honeyItem := insertItem(t, ctx, pool, "LnkTest Honey", "", "", nil)

	eng := NewEngine(pool, "test")
	report, err := eng.LinkItems(ctx)
	require.NoError(t, err)
	require.NotNil(t, report)

	ingID, src := linkedIngredient(t, ctx, pool, honeyItem)
	// 'LnkTest Honey' — brandless, tail 'honey', short name: head
	// dominance applies. The seeded catalog must carry honey.
	var honeyID int64
	err = pool.QueryRow(ctx, `SELECT ingredient_id FROM inventory.ingredient WHERE name = 'honey'`).Scan(&honeyID)
	require.NoError(t, err)
	assert.Equal(t, honeyID, ingID, "honey item should auto-link")
	assert.Equal(t, "auto_p5", src)
}

func TestNeverOverwritesExistingLink(t *testing.T) {
	ctx := context.Background()
	pool := setupLinkTest(t, ctx)

	// An item named like honey but ALREADY linked to salt — the engine
	// must leave the human's link alone even when it looks wrong.
	var saltID int64
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT ingredient_id FROM inventory.ingredient WHERE name = 'salt'`).Scan(&saltID))
	item := insertItem(t, ctx, pool, "LnkTest Honey Neveroverwrite", "", "", &saltID)
	tag, err := pool.Exec(ctx, `UPDATE inventory.item SET ingredient_link_source = 'curated' WHERE item_id = $1`, item)
	require.NoError(t, err)
	require.Equal(t, int64(1), tag.RowsAffected())

	eng := NewEngine(pool, "test")
	_, err = eng.LinkItems(ctx)
	require.NoError(t, err)

	ingID, src := linkedIngredient(t, ctx, pool, item)
	assert.Equal(t, saltID, ingID, "existing link must survive untouched")
	assert.Equal(t, "curated", src)
}

func TestReviewQueueAndIdempotency(t *testing.T) {
	ctx := context.Background()
	pool := setupLinkTest(t, ctx)

	// Long marketing name, no corroborating evidence — review, not link.
	item := insertItem(t, ctx, pool,
		"Lnktst Harvest Farms Organic Free Range Grade A Eggs", "Lnktst Farms", "", nil)

	eng := NewEngine(pool, "test")
	r1, err := eng.LinkItems(ctx)
	require.NoError(t, err)

	var reason string
	var candCount int
	err = pool.QueryRow(ctx,
		`SELECT reason, jsonb_array_length(candidates) FROM inventory.item_link_review WHERE item_id = $1`,
		item).Scan(&reason, &candCount)
	require.NoError(t, err, "weak-evidence item must land in review queue")
	assert.Equal(t, "weak_evidence", reason)
	assert.GreaterOrEqual(t, candCount, 1)

	ingID, _ := linkedIngredient(t, ctx, pool, item)
	assert.Zero(t, ingID, "review rows must not be linked")

	// Second run: no new writes — the link count must not grow for rows
	// already decided, and the review row is refreshed not duplicated.
	r2, err := eng.LinkItems(ctx)
	require.NoError(t, err)
	var reviewRows int
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT count(*) FROM inventory.item_link_review WHERE item_id = $1`, item).Scan(&reviewRows))
	assert.Equal(t, 1, reviewRows, "review queue must not duplicate across runs")
	assert.GreaterOrEqual(t, r1.AutoLinked, r2.AutoLinked,
		fmt.Sprintf("second run cannot link more rows: %d vs %d", r1.AutoLinked, r2.AutoLinked))
}

func TestAllergenSuggestions(t *testing.T) {
	ctx := context.Background()
	pool := setupLinkTest(t, ctx)

	item := insertItem(t, ctx, pool, "Lnktst Statement Cookies", "",
		"ENRICHED FLOUR, SUGAR, PALM OIL. CONTAINS: WHEAT, MILK, SOY. MAY CONTAIN PEANUTS.", nil)

	eng := NewEngine(pool, "test")
	_, err := eng.LinkItems(ctx)
	require.NoError(t, err)

	rows, err := pool.Query(ctx, `
		SELECT a.name, s.kind, s.source, s.status FROM inventory.allergen_suggestion s
		JOIN inventory.allergen a ON a.allergen_id = s.allergen_id
		WHERE s.item_id = $1 ORDER BY a.name`, item)
	require.NoError(t, err)
	defer rows.Close()
	type hit struct{ name, kind, source, status string }
	var hits []hit
	for rows.Next() {
		var h hit
		require.NoError(t, rows.Scan(&h.name, &h.kind, &h.source, &h.status))
		hits = append(hits, h)
	}
	require.NoError(t, rows.Err())

	byName := map[string]hit{}
	for _, h := range hits {
		byName[h.name] = h
	}
	for _, want := range []string{"wheat", "milk", "soy"} {
		h, ok := byName[want]
		require.True(t, ok, "expected %s suggestion, got %+v", want, hits)
		assert.Equal(t, "contains", h.kind)
		assert.Equal(t, "statement_p5", h.source)
		assert.Equal(t, "pending", h.status)
	}
	p, ok := byName["peanuts"]
	require.True(t, ok, "expected peanuts suggestion")
	assert.Equal(t, "may_contain", p.kind)

	// Idempotency: second run must not duplicate the open proposals.
	_, err = eng.LinkItems(ctx)
	require.NoError(t, err)
	var count int
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT count(*) FROM inventory.allergen_suggestion WHERE item_id = $1 AND status = 'pending'`, item).Scan(&count))
	assert.Equal(t, len(hits), count, "re-run must not stack duplicate proposals")
}

func TestAllergenSuggestionDeduplicatesExistingFlag(t *testing.T) {
	ctx := context.Background()
	pool := setupLinkTest(t, ctx)

	item := insertItem(t, ctx, pool, "Lnktst Dedup Milk Bar", "",
		"MILK CHOCOLATE, SUGAR. CONTAINS: MILK.", nil)
	// A human already flagged milk on this item — the engine must not
	// propose what is already recorded.
	var milkID int64
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT allergen_id FROM inventory.allergen WHERE name = 'milk'`).Scan(&milkID))
	_, err := pool.Exec(ctx,
		`INSERT INTO inventory.item_allergen (item_id, allergen_id, kind, created_by) VALUES ($1, $2, 'contains', 'test')`,
		item, milkID)
	require.NoError(t, err)

	eng := NewEngine(pool, "test")
	_, err = eng.LinkItems(ctx)
	require.NoError(t, err)

	var count int
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT count(*) FROM inventory.allergen_suggestion
		WHERE item_id = $1 AND allergen_id = $2`, item, milkID).Scan(&count))
	assert.Zero(t, count, "already-flagged allergen must not be re-proposed")
}
