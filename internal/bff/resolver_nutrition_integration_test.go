package bff

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/JRAdams472/LENA2/internal/analytics"
	"github.com/JRAdams472/LENA2/internal/event"
	"github.com/JRAdams472/LENA2/internal/grocery"
	"github.com/JRAdams472/LENA2/internal/household"
	"github.com/JRAdams472/LENA2/internal/identity"
	"github.com/JRAdams472/LENA2/internal/inventory"
	"github.com/JRAdams472/LENA2/internal/mealplan"
	"github.com/JRAdams472/LENA2/internal/recipe"
	"github.com/JRAdams472/LENA2/internal/testutil"
	"github.com/JRAdams472/LENA2/internal/userprefs"
	"github.com/JRAdams472/LENA2/internal/wine"
)

// nutritionHarness boots the real service stack for nutrition resolution
// regression tests (LEN-200): ingredient-direct panels, branded fallback,
// and mixed lines through the actual GraphQL surface.
type nutritionHarness struct {
	srv    *httptest.Server
	tok    string
	mealID string
	slotID string
}

func setupNutritionHarness(t *testing.T) *nutritionHarness {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test")
	}
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)

	issuer := testutil.NewTestIssuer(t)
	identitySvc := identity.NewService(pool)
	authenticator := mustNewAuthenticatorWithHouseholds(t, AuthConfig{
		Issuers:     []string{issuer.URL},
		Audiences:   []string{issuer.Audience},
		AdminEmails: []string{"nutrition-admin@example.com"},
	}, identitySvc, household.NewService(pool))

	resolver := NewResolver(pool, Services{
		Analytics: analytics.NewService(pool, analytics.Config{}),
		Event:     event.NewService(pool),
		Grocery:   grocery.NewService(pool),
		Inventory: inventory.NewService(pool),
		MealPlan:  mealplan.NewService(pool),
		Recipe:    recipe.NewService(pool),
		UserPrefs: userprefs.NewService(pool),
		Wine:      wine.NewService(pool),
		Identity:  identitySvc,
		Household: household.NewService(pool),
		Auth:      authenticator,
	}, Options{})

	e := echo.New()
	handler, err := NewGraphQLHandler(resolver, 10*time.Second, 0, 0)
	require.NoError(t, err)
	e.POST("/graphql", handler, authenticator.Middleware())
	srv := httptest.NewServer(e)
	t.Cleanup(srv.Close)

	tok := issuer.Token(t, "nutrition-user", "nutrition-user@example.com", "Nutrition User")
	// Provision the user + household.
	status, _ := doGraphQL(t, srv, tok, `{ me { id } }`, nil)
	require.Equal(t, http.StatusOK, status)

	h := &nutritionHarness{srv: srv, tok: tok}

	// One plan, one slot — the fixture every scenario shares.
	status, gr := doGraphQL(t, srv, tok,
		`mutation CreateMealPlan($input: CreateMealPlanInput!) { createMealPlan(input: $input) { id } }`,
		map[string]any{"input": map[string]any{"name": "Nutrition Week", "weekStartDate": "2026-01-05"}})
	require.Equal(t, http.StatusOK, status)
	var mp struct {
		CreateMealPlan struct {
			ID string `json:"id"`
		} `json:"createMealPlan"`
	}
	decodeData(t, gr.Data, &mp)
	h.mealID = mp.CreateMealPlan.ID

	status, gr = doGraphQL(t, srv, tok,
		`mutation AddMealSlot($input: AddMealSlotInput!) { addMealSlot(input: $input) { id } }`,
		map[string]any{"input": map[string]any{"mealPlanId": h.mealID, "dayOfWeek": 1, "mealType": "Dinner"}})
	require.Equal(t, http.StatusOK, status)
	var slot struct {
		AddMealSlot struct {
			ID string `json:"id"`
		} `json:"addMealSlot"`
	}
	decodeData(t, gr.Data, &slot)
	h.slotID = slot.AddMealSlot.ID
	return h
}

func (h *nutritionHarness) addSlotItem(t *testing.T, ingredientID string, quantity float64, unit string) {
	t.Helper()
	status, gr := doGraphQL(t, h.srv, h.tok,
		`mutation AddMealSlotItem($input: AddMealSlotItemInput!) { addMealSlotItem(input: $input) { id } }`,
		map[string]any{"input": map[string]any{
			"slotId": h.slotID, "ingredientId": ingredientID, "quantity": quantity, "unit": unit,
		}})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors, "add slot item errors")
}

type nutritionResult struct {
	Nutrition struct {
		Entries []struct {
			Name   string  `json:"name"`
			Unit   string  `json:"unit"`
			Amount float64 `json:"amount"`
		} `json:"entries"`
		Warnings []string `json:"warnings"`
	} `json:"nutrition"`
}

func (h *nutritionHarness) nutrition(t *testing.T) nutritionResult {
	t.Helper()
	status, gr := doGraphQL(t, h.srv, h.tok,
		`query Nutrition($id: ID!) { nutrition(mealPlanId: $id) { entries { name unit amount } warnings } }`,
		map[string]any{"id": h.mealID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors, "nutrition query errors")
	var out nutritionResult
	decodeData(t, gr.Data, &out)
	return out
}

func amountOf(res nutritionResult, name string) float64 {
	for _, e := range res.Nutrition.Entries {
		if e.Name == name {
			return e.Amount
		}
	}
	return 0
}

// TestNutritionIngredientDirectPanel proves the LEN-200 ingredient-first
// path: a line keyed by ingredient with a direct nutrient panel aggregates
// from that panel — portions bridge the count unit to grams — with no
// branded item involved at all.
func TestNutritionIngredientDirectPanel(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	h := setupNutritionHarness(t)

	// Seed what fdcmap would write for eggs: 143 kcal + 12.6 g protein per
	// 100 g, portion "large" = 50 g.
	var eggsID int64
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT ingredient_id FROM inventory.ingredient WHERE name = 'eggs'`).Scan(&eggsID))
	gramID := unitID(t, ctx, pool, "gram")
	calID := nutrientTypeID(t, ctx, pool, "Calories")
	proteinID := nutrientTypeID(t, ctx, pool, "Protein")
	for _, row := range []struct {
		nutrientID int64
		amount     float64
	}{{calID, 143}, {proteinID, 12.6}} {
		_, err := pool.Exec(ctx, `
			INSERT INTO inventory.ingredient_nutrient (ingredient_id, nutrient_id, amount, basis_quantity, basis_unit_id, fdc_id, created_by)
			VALUES ($1, $2, $3, 100, $4, 900001, 'test')
			ON CONFLICT (ingredient_id, nutrient_id) DO NOTHING`, eggsID, row.nutrientID, row.amount, gramID)
		require.NoError(t, err)
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO inventory.ingredient_portion (ingredient_id, seq, amount, gram_weight, portion_description, measure_unit, fdc_id, created_by)
		VALUES ($1, 1, 1, 50, 'large', 'large', 900001, 'test')
		ON CONFLICT (ingredient_id, seq) DO NOTHING`, eggsID)
	require.NoError(t, err)

	// 2 each eggs → default portion bridge: 2 × 50 g = 100 g → exactly the
	// panel basis, so totals should equal the panel values.
	h.addSlotItem(t, strconv.FormatInt(eggsID, 10), 2, "each")
	res := h.nutrition(t)
	assert.InDelta(t, 143, amountOf(res, "Calories"), 0.5)
	assert.InDelta(t, 12.6, amountOf(res, "Protein"), 0.1)
}

// TestNutritionBrandedFallback proves the fallback chain: an ingredient
// with NO direct panel resolves to a linked item's nutrients.
func TestNutritionBrandedFallback(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	h := setupNutritionHarness(t)

	var spinachID int64
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT ingredient_id FROM inventory.ingredient WHERE name = 'spinach'`).Scan(&spinachID))

	// Branded spinach item with item-level nutrition, linked to the
	// ingredient — the pre-LEN-200 resolution path.
	itemID := seedNutritionItem(t, ctx, pool, "Test Spinach Brand", spinachID)
	gramID := unitID(t, ctx, pool, "gram")
	calID := nutrientTypeID(t, ctx, pool, "Calories")
	_, err = pool.Exec(ctx, `
		INSERT INTO inventory.food_nutrient (food_id, nutrient_id, amount, basis_quantity, basis_unit_id, created_by)
		VALUES ($1, $2, 23, 100, $3, 'test')`, itemID, calID, gramID)
	require.NoError(t, err)

	// 100 g of spinach in gram units: no count bridging needed.
	h.addSlotItem(t, strconv.FormatInt(spinachID, 10), 100, "gram")
	res := h.nutrition(t)
	assert.InDelta(t, 23, amountOf(res, "Calories"), 0.5)
}

// TestNutritionMixedLines proves ingredient-direct and item lines
// aggregate together in one plan.
func TestNutritionMixedLines(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	h := setupNutritionHarness(t)

	var eggsID, spinachID int64
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT ingredient_id FROM inventory.ingredient WHERE name = 'eggs'`).Scan(&eggsID))
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT ingredient_id FROM inventory.ingredient WHERE name = 'spinach'`).Scan(&spinachID))

	gramID := unitID(t, ctx, pool, "gram")
	calID := nutrientTypeID(t, ctx, pool, "Calories")

	// Eggs: direct panel.
	_, err = pool.Exec(ctx, `
		INSERT INTO inventory.ingredient_nutrient (ingredient_id, nutrient_id, amount, basis_quantity, basis_unit_id, fdc_id, created_by)
		VALUES ($1, $2, 143, 100, $3, 900001, 'test')
		ON CONFLICT (ingredient_id, nutrient_id) DO NOTHING`, eggsID, calID, gramID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO inventory.ingredient_portion (ingredient_id, seq, amount, gram_weight, portion_description, measure_unit, fdc_id, created_by)
		VALUES ($1, 1, 1, 50, 'large', 'large', 900001, 'test')
		ON CONFLICT (ingredient_id, seq) DO NOTHING`, eggsID)
	require.NoError(t, err)

	// Spinach: branded fallback.
	itemID := seedNutritionItem(t, ctx, pool, "Test Spinach Brand Mixed", spinachID)
	_, err = pool.Exec(ctx, `
		INSERT INTO inventory.food_nutrient (food_id, nutrient_id, amount, basis_quantity, basis_unit_id, created_by)
		VALUES ($1, $2, 23, 100, $3, 'test')`, itemID, calID, gramID)
	require.NoError(t, err)

	h.addSlotItem(t, strconv.FormatInt(eggsID, 10), 2, "each")      // 100 g eggs → 143 kcal
	h.addSlotItem(t, strconv.FormatInt(spinachID, 10), 100, "gram") // 100 g spinach → 23 kcal
	res := h.nutrition(t)
	assert.InDelta(t, 166, amountOf(res, "Calories"), 1.0, "mixed lines must sum")
}

// TestNutritionUnresolvableWarns proves lines with neither direct nutrition
// nor any linked item produce the honest skip warning.
func TestNutritionUnresolvableWarns(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	h := setupNutritionHarness(t)

	// arugula: no direct panel, no linked items in this test's scope.
	var arugulaID int64
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT ingredient_id FROM inventory.ingredient WHERE name = 'arugula'`).Scan(&arugulaID))

	h.addSlotItem(t, strconv.FormatInt(arugulaID, 10), 1, "bunch")
	res := h.nutrition(t)
	found := false
	for _, w := range res.Nutrition.Warnings {
		if strings.Contains(w, "arugula") {
			found = true
		}
	}
	assert.True(t, found, "expected skip warning naming arugula, got %v", res.Nutrition.Warnings)
}

func unitID(t *testing.T, ctx context.Context, pool *pgxpool.Pool, name string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT unit_id FROM inventory.unit WHERE name = $1`, name).Scan(&id))
	return id
}

func nutrientTypeID(t *testing.T, ctx context.Context, pool *pgxpool.Pool, name string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT nutrient_id FROM inventory.nutrient_type WHERE name = $1`, name).Scan(&id))
	return id
}

// seedNutritionItem inserts a test item and links it to the ingredient at
// the catalog level — the branded-fallback chain's input.
func seedNutritionItem(t *testing.T, ctx context.Context, pool *pgxpool.Pool, name string, ingredientID int64) int64 {
	t.Helper()
	var itemID int64
	err := pool.QueryRow(ctx, `
		INSERT INTO inventory.item (name, category_id, unit_id, status, created_by, ingredient_id)
		VALUES ($1,
		        (SELECT category_id FROM inventory.category LIMIT 1),
		        (SELECT unit_id FROM inventory.unit WHERE name = 'gram' LIMIT 1),
		        'approved', 'test', $2)
		RETURNING item_id`, name, ingredientID).Scan(&itemID)
	require.NoError(t, err)
	return itemID
}
