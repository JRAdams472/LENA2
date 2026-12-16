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

type nutritionCompletenessResult struct {
	CoveredMassGrams     float64 `json:"coveredMassGrams"`
	TotalMassGrams       float64 `json:"totalMassGrams"`
	Fraction             float64 `json:"fraction"`
	UnknownMassLineCount int     `json:"unknownMassLineCount"`
}

type nutritionTotalsResult struct {
	Entries []struct {
		Name   string  `json:"name"`
		Unit   string  `json:"unit"`
		Amount float64 `json:"amount"`
	} `json:"entries"`
	Completeness nutritionCompletenessResult `json:"completeness"`
	Warnings     []string                    `json:"warnings"`
}

const nutritionTotalsFields = `entries { name unit amount } completeness { coveredMassGrams totalMassGrams fraction unknownMassLineCount } warnings`

func totalsAmount(res nutritionTotalsResult, name string) float64 {
	for _, e := range res.Entries {
		if e.Name == name {
			return e.Amount
		}
	}
	return 0
}

func (h *nutritionHarness) recipeNutrition(t *testing.T, recipeID int64) nutritionTotalsResult {
	t.Helper()
	status, gr := doGraphQL(t, h.srv, h.tok,
		`query RecipeNutrition($id: ID!) { recipeNutrition(recipeId: $id) { `+nutritionTotalsFields+` } }`,
		map[string]any{"id": strconv.FormatInt(recipeID, 10)})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors, "recipe nutrition query errors")
	var out struct {
		RecipeNutrition nutritionTotalsResult `json:"recipeNutrition"`
	}
	decodeData(t, gr.Data, &out)
	return out.RecipeNutrition
}

func (h *nutritionHarness) mealSlotNutrition(t *testing.T) nutritionTotalsResult {
	t.Helper()
	status, gr := doGraphQL(t, h.srv, h.tok,
		`query MealSlotNutrition($id: ID!) { mealSlotNutrition(slotId: $id) { `+nutritionTotalsFields+` } }`,
		map[string]any{"id": h.slotID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors, "meal slot nutrition query errors")
	var out struct {
		MealSlotNutrition nutritionTotalsResult `json:"mealSlotNutrition"`
	}
	decodeData(t, gr.Data, &out)
	return out.MealSlotNutrition
}

func (h *nutritionHarness) mealPlanDayNutrition(t *testing.T, day int) nutritionTotalsResult {
	t.Helper()
	status, gr := doGraphQL(t, h.srv, h.tok,
		`query MealPlanDayNutrition($id: ID!, $day: Int!) { mealPlanDayNutrition(mealPlanId: $id, dayOfWeek: $day) { `+nutritionTotalsFields+` } }`,
		map[string]any{"id": h.mealID, "day": day})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors, "day nutrition query errors")
	var out struct {
		MealPlanDayNutrition nutritionTotalsResult `json:"mealPlanDayNutrition"`
	}
	decodeData(t, gr.Data, &out)
	return out.MealPlanDayNutrition
}

type itemNutritionPanelResult struct {
	Entries []struct {
		Name   string  `json:"name"`
		Unit   string  `json:"unit"`
		Amount float64 `json:"amount"`
	} `json:"entries"`
	SourceIngredient *string `json:"sourceIngredient"`
}

func (h *nutritionHarness) itemNutrition(t *testing.T, itemID int64) itemNutritionPanelResult {
	t.Helper()
	status, gr := doGraphQL(t, h.srv, h.tok,
		`query ItemNutrition($id: ID!) { itemNutrition(itemId: $id) { entries { name unit amount } sourceIngredient } }`,
		map[string]any{"id": strconv.FormatInt(itemID, 10)})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors, "item nutrition query errors")
	var out struct {
		ItemNutrition itemNutritionPanelResult `json:"itemNutrition"`
	}
	decodeData(t, gr.Data, &out)
	return out.ItemNutrition
}

// panelAmount reads one nutrient amount out of an item panel — same
// lookup shape as the nutritionTotals helper.
func panelAmount(panel itemNutritionPanelResult, name string) float64 {
	for _, e := range panel.Entries {
		if e.Name == name {
			return e.Amount
		}
	}
	return 0
}

func (h *nutritionHarness) addSlot(t *testing.T, day int, mealType string) string {
	t.Helper()
	status, gr := doGraphQL(t, h.srv, h.tok,
		`mutation AddMealSlot($input: AddMealSlotInput!) { addMealSlot(input: $input) { id } }`,
		map[string]any{"input": map[string]any{"mealPlanId": h.mealID, "dayOfWeek": day, "mealType": mealType}})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors, "add slot errors")
	var out struct {
		AddMealSlot struct {
			ID string `json:"id"`
		} `json:"addMealSlot"`
	}
	decodeData(t, gr.Data, &out)
	return out.AddMealSlot.ID
}

type seedRecipeLine struct {
	itemID       int64
	ingredientID *int64
	quantity     float64
	unit         string
}

func seedRecipe(t *testing.T, ctx context.Context, pool *pgxpool.Pool, name string, servings int, lines []seedRecipeLine) int64 {
	t.Helper()
	var recipeID int64
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO recipe.recipe (name, servings, is_active, created_by)
		VALUES ($1, $2, true, 'nutrition-test')
		RETURNING recipe_id`, name, servings).Scan(&recipeID))
	for i, line := range lines {
		_, err := pool.Exec(ctx, `
			INSERT INTO recipe.recipe_item (recipe_id, item_id, ingredient_id, quantity, unit_id, display_order)
			VALUES ($1, $2, $3, $4, $5, $6)`,
			recipeID, line.itemID, line.ingredientID, line.quantity, unitID(t, ctx, pool, line.unit), i)
		require.NoError(t, err)
	}
	return recipeID
}

func setItemCaloriesPer100g(t *testing.T, ctx context.Context, pool *pgxpool.Pool, itemID int64, calories float64) {
	t.Helper()
	_, err := pool.Exec(ctx, `
		INSERT INTO inventory.food_nutrient (food_id, nutrient_id, amount, basis_quantity, basis_unit_id, created_by)
		VALUES ($1, $2, $3, 100, $4, 'nutrition-test')`,
		itemID, nutrientTypeID(t, ctx, pool, "Calories"), calories, unitID(t, ctx, pool, "gram"))
	require.NoError(t, err)
}

func seedNutritionItemWithNetWeight(t *testing.T, ctx context.Context, pool *pgxpool.Pool, name string, ingredientID int64, netWeight *float64) int64 {
	t.Helper()
	var itemID int64
	err := pool.QueryRow(ctx, `
		INSERT INTO inventory.item (name, category_id, unit_id, status, created_by, ingredient_id, net_weight)
		VALUES ($1,
		        (SELECT category_id FROM inventory.category LIMIT 1),
		        (SELECT unit_id FROM inventory.unit WHERE name = 'gram' LIMIT 1),
		        'approved', 'test', $2, $3)
		RETURNING item_id`, name, ingredientID, netWeight).Scan(&itemID)
	require.NoError(t, err)
	return itemID
}

func TestRecipeNutritionPerServingHandComputed(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	h := setupNutritionHarness(t)

	var spinachID, eggsID int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT ingredient_id FROM inventory.ingredient WHERE name = 'spinach'`).Scan(&spinachID))
	require.NoError(t, pool.QueryRow(ctx, `SELECT ingredient_id FROM inventory.ingredient WHERE name = 'eggs'`).Scan(&eggsID))
	spinach := seedNutritionItem(t, ctx, pool, "LEN223 Spinach Enriched", spinachID)
	egg := seedNutritionItem(t, ctx, pool, "LEN223 Egg Enriched", eggsID)
	setItemCaloriesPer100g(t, ctx, pool, spinach, 200)
	setItemCaloriesPer100g(t, ctx, pool, egg, 300)

	// Whole recipe: 400 g spinach × 2 kcal/g + 200 g egg × 3 kcal/g = 1400 kcal.
	// Four servings make the honest per-serving total 350 kcal.
	recipeID := seedRecipe(t, ctx, pool, "LEN223 Hand Computed Recipe", 4, []seedRecipeLine{
		{itemID: spinach, quantity: 400, unit: "gram"},
		{itemID: egg, quantity: 200, unit: "gram"},
	})

	res := h.recipeNutrition(t, recipeID)
	require.Empty(t, res.Warnings)
	assert.InDelta(t, 350, totalsAmount(res, "Calories"), 0.001)
	assert.InDelta(t, 150, res.Completeness.CoveredMassGrams, 0.001)
	assert.InDelta(t, 150, res.Completeness.TotalMassGrams, 0.001)
	assert.InDelta(t, 1, res.Completeness.Fraction, 0.0001)
	assert.Zero(t, res.Completeness.UnknownMassLineCount)
}

func TestRecipeNutritionPartialDataCoverage(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	h := setupNutritionHarness(t)

	var spinachID int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT ingredient_id FROM inventory.ingredient WHERE name = 'spinach'`).Scan(&spinachID))
	enriched := seedNutritionItem(t, ctx, pool, "LEN223 Partial Enriched Spinach", spinachID)
	unenriched := seedNutritionItem(t, ctx, pool, "LEN223 User Spinach No Panel", spinachID)
	setItemCaloriesPer100g(t, ctx, pool, enriched, 200)

	// Per serving: 100 g covered spinach (200 kcal) + 100 g user-created spinach
	// with no nutrient rows. Calories are real but exactly half the mass is covered.
	recipeID := seedRecipe(t, ctx, pool, "LEN223 Partial Coverage Recipe", 2, []seedRecipeLine{
		{itemID: enriched, quantity: 200, unit: "gram"},
		{itemID: unenriched, quantity: 200, unit: "gram"},
	})

	res := h.recipeNutrition(t, recipeID)
	assert.InDelta(t, 200, totalsAmount(res, "Calories"), 0.001)
	assert.InDelta(t, 100, res.Completeness.CoveredMassGrams, 0.001)
	assert.InDelta(t, 200, res.Completeness.TotalMassGrams, 0.001)
	assert.InDelta(t, 0.5, res.Completeness.Fraction, 0.0001)
}

func TestRecipeNutritionUnresolvedIngredientCountsUncovered(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	h := setupNutritionHarness(t)

	var spinachID, arugulaID int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT ingredient_id FROM inventory.ingredient WHERE name = 'spinach'`).Scan(&spinachID))
	require.NoError(t, pool.QueryRow(ctx, `SELECT ingredient_id FROM inventory.ingredient WHERE name = 'arugula'`).Scan(&arugulaID))
	enriched := seedNutritionItem(t, ctx, pool, "LEN223 Covered Spinach", spinachID)
	setItemCaloriesPer100g(t, ctx, pool, enriched, 200)
	recipeID := seedRecipe(t, ctx, pool, "LEN223 Unresolved Ingredient Recipe", 1, []seedRecipeLine{
		{itemID: enriched, quantity: 100, unit: "gram"},
	})
	_, err = pool.Exec(ctx, `
		INSERT INTO recipe.recipe_item (recipe_id, ingredient_id, quantity, unit_id, display_order)
		VALUES ($1, $2, 100, $3, 1)`, recipeID, arugulaID, unitID(t, ctx, pool, "gram"))
	require.NoError(t, err)

	res := h.recipeNutrition(t, recipeID)
	assert.InDelta(t, 200, totalsAmount(res, "Calories"), 0.001)
	assert.InDelta(t, 100, res.Completeness.CoveredMassGrams, 0.001)
	assert.InDelta(t, 200, res.Completeness.TotalMassGrams, 0.001)
	assert.InDelta(t, 0.5, res.Completeness.Fraction, 0.0001)
	assert.NotEmpty(t, res.Warnings)
}

func TestRecipeNutritionEmptyRecipe(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	h := setupNutritionHarness(t)

	recipeID := seedRecipe(t, ctx, pool, "LEN223 Empty Recipe", 2, nil)
	res := h.recipeNutrition(t, recipeID)
	assert.Empty(t, res.Entries)
	assert.Zero(t, res.Completeness.CoveredMassGrams)
	assert.Zero(t, res.Completeness.TotalMassGrams)
	assert.Zero(t, res.Completeness.Fraction)
	assert.Zero(t, res.Completeness.UnknownMassLineCount)
}

func TestRecipeNutritionMissingServingsWarns(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	h := setupNutritionHarness(t)

	var eggsID int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT ingredient_id FROM inventory.ingredient WHERE name = 'eggs'`).Scan(&eggsID))
	egg := seedNutritionItem(t, ctx, pool, "LEN223 Unscaled Egg", eggsID)
	setItemCaloriesPer100g(t, ctx, pool, egg, 150)
	recipeID := seedRecipe(t, ctx, pool, "LEN223 Missing Servings Recipe", 2, []seedRecipeLine{
		{itemID: egg, quantity: 100, unit: "gram"},
	})
	_, err = pool.Exec(ctx, `UPDATE recipe.recipe SET servings = NULL WHERE recipe_id = $1`, recipeID)
	require.NoError(t, err)

	res := h.recipeNutrition(t, recipeID)
	assert.Empty(t, res.Entries)
	assert.Zero(t, res.Completeness.Fraction)
	require.Len(t, res.Warnings, 1)
	assert.Contains(t, res.Warnings[0], "no serving count")
}

func TestRecipeNutritionCountUnitBridging(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	h := setupNutritionHarness(t)

	var eggsID int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT ingredient_id FROM inventory.ingredient WHERE name = 'eggs'`).Scan(&eggsID))
	fifty := 50.0
	eggItem := seedNutritionItemWithNetWeight(t, ctx, pool, "LEN223 Count Bridged Eggs", eggsID, &fifty)
	setItemCaloriesPer100g(t, ctx, pool, eggItem, 150)

	// Four count units per recipe ÷ two servings = two per serving; each bridges
	// through net weight to 50 g, so one serving is exactly the 100 g panel basis.
	recipeID := seedRecipe(t, ctx, pool, "LEN223 Count Bridge Recipe", 2, []seedRecipeLine{
		{itemID: eggItem, quantity: 4, unit: "each"},
	})

	res := h.recipeNutrition(t, recipeID)
	require.Empty(t, res.Warnings)
	assert.InDelta(t, 150, totalsAmount(res, "Calories"), 0.001)
	assert.InDelta(t, 100, res.Completeness.CoveredMassGrams, 0.001)
	assert.InDelta(t, 1, res.Completeness.Fraction, 0.0001)
}

func TestRecipeNutritionIngredientPanelWinsOverPreferredItem(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	h := setupNutritionHarness(t)

	var eggsID int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT ingredient_id FROM inventory.ingredient WHERE name = 'eggs'`).Scan(&eggsID))
	gramID := unitID(t, ctx, pool, "gram")
	calID := nutrientTypeID(t, ctx, pool, "Calories")
	_, err = pool.Exec(ctx, `
		INSERT INTO inventory.ingredient_nutrient (ingredient_id, nutrient_id, amount, basis_quantity, basis_unit_id, fdc_id, created_by)
		VALUES ($1, $2, 143, 100, $3, 900001, 'nutrition-test')
		ON CONFLICT (ingredient_id, nutrient_id) DO NOTHING`, eggsID, calID, gramID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO inventory.ingredient_portion (ingredient_id, seq, amount, gram_weight, portion_description, measure_unit, fdc_id, created_by)
		VALUES ($1, 1, 1, 50, 'large', 'large', 900001, 'nutrition-test')
		ON CONFLICT (ingredient_id, seq) DO NOTHING`, eggsID)
	require.NoError(t, err)

	fifty := 50.0
	preferred := seedNutritionItemWithNetWeight(t, ctx, pool, "LEN223 Preferred Egg Brand", eggsID, &fifty)
	setItemCaloriesPer100g(t, ctx, pool, preferred, 999)
	recipeID := seedRecipe(t, ctx, pool, "LEN223 Ingredient Direct Preferred Recipe", 1, []seedRecipeLine{
		{itemID: preferred, ingredientID: &eggsID, quantity: 2, unit: "each"},
	})

	// Two 50 g eggs are exactly 100 g. Even though the preferred branded row
	// carries a deliberately different panel, the ingredient-direct USDA panel wins.
	res := h.recipeNutrition(t, recipeID)
	require.Empty(t, res.Warnings)
	assert.InDelta(t, 143, totalsAmount(res, "Calories"), 0.001)
	assert.InDelta(t, 1, res.Completeness.Fraction, 0.0001)
}

func TestMealSlotNutritionScalesRecipeServings(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	h := setupNutritionHarness(t)

	var eggsID int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT ingredient_id FROM inventory.ingredient WHERE name = 'eggs'`).Scan(&eggsID))
	egg := seedNutritionItem(t, ctx, pool, "LEN223 Meal Egg Enriched", eggsID)
	setItemCaloriesPer100g(t, ctx, pool, egg, 250)
	recipeID := seedRecipe(t, ctx, pool, "LEN223 Meal Slot Recipe", 2, []seedRecipeLine{
		{itemID: egg, quantity: 400, unit: "gram"},
	})

	slotID, err := strconv.ParseInt(h.slotID, 10, 64)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `UPDATE mealplan.meal_slot SET recipe_id = $1, servings = 4 WHERE slot_id = $2`, recipeID, slotID)
	require.NoError(t, err)

	// 400 g at 250 kcal/100 g is 1000 kcal for the base two servings.
	// The slot serves four, doubling the meal to 2000 kcal.
	res := h.mealSlotNutrition(t)
	require.Empty(t, res.Warnings)
	assert.InDelta(t, 2000, totalsAmount(res, "Calories"), 0.001)
	assert.InDelta(t, 800, res.Completeness.CoveredMassGrams, 0.001)
	assert.InDelta(t, 800, res.Completeness.TotalMassGrams, 0.001)
	assert.InDelta(t, 1, res.Completeness.Fraction, 0.0001)
}

func TestMealSlotNutritionHonorsRecipeOverrides(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	h := setupNutritionHarness(t)

	var spinachID int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT ingredient_id FROM inventory.ingredient WHERE name = 'spinach'`).Scan(&spinachID))
	recipeSpinach := seedNutritionItem(t, ctx, pool, "LEN223 Recipe Spinach", spinachID)
	overrideSpinach := seedNutritionItem(t, ctx, pool, "LEN223 Override Spinach", spinachID)
	setItemCaloriesPer100g(t, ctx, pool, recipeSpinach, 250)
	setItemCaloriesPer100g(t, ctx, pool, overrideSpinach, 100)
	recipeID := seedRecipe(t, ctx, pool, "LEN223 Override Meal Recipe", 2, []seedRecipeLine{
		{itemID: recipeSpinach, ingredientID: &spinachID, quantity: 400, unit: "gram"},
	})

	slotID, err := strconv.ParseInt(h.slotID, 10, 64)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `UPDATE mealplan.meal_slot SET recipe_id = $1, servings = 2 WHERE slot_id = $2`, recipeID, slotID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO mealplan.meal_slot_item (slot_id, item_id, ingredient_id, quantity, unit_id, is_from_recipe, created_by)
		VALUES ($1, $2, $3, 100, $4, true, 'nutrition-test')`,
		slotID, overrideSpinach, spinachID, unitID(t, ctx, pool, "gram"))
	require.NoError(t, err)

	// The override replaces the recipe's 1000 kcal line outright; it is not
	// additive. 100 g at 100 kcal/100 g leaves exactly 100 kcal for the meal.
	res := h.mealSlotNutrition(t)
	require.Empty(t, res.Warnings)
	assert.InDelta(t, 100, totalsAmount(res, "Calories"), 0.001)
	assert.InDelta(t, 100, res.Completeness.CoveredMassGrams, 0.001)
	assert.InDelta(t, 100, res.Completeness.TotalMassGrams, 0.001)
	assert.InDelta(t, 1, res.Completeness.Fraction, 0.0001)
}

// TestMealPlanDayNutritionAggregatesOnlyThatDay seeds two different recipes
// on two different days, then proves the day query totals exactly one day —
// neither the whole plan nor the wrong day leaks into the result.
func TestMealPlanDayNutritionAggregatesOnlyThatDay(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	h := setupNutritionHarness(t)

	var eggsID, spinachID int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT ingredient_id FROM inventory.ingredient WHERE name = 'eggs'`).Scan(&eggsID))
	require.NoError(t, pool.QueryRow(ctx, `SELECT ingredient_id FROM inventory.ingredient WHERE name = 'spinach'`).Scan(&spinachID))
	egg := seedNutritionItem(t, ctx, pool, "LEN225 Day Egg", eggsID)
	spinach := seedNutritionItem(t, ctx, pool, "LEN225 Day Spinach", spinachID)
	setItemCaloriesPer100g(t, ctx, pool, egg, 250)
	setItemCaloriesPer100g(t, ctx, pool, spinach, 100)

	// The harness slot sits on day 1: 400 g at 250 kcal/100 g is 1000 kcal.
	dayOneRecipe := seedRecipe(t, ctx, pool, "LEN225 Day One Recipe", 2, []seedRecipeLine{
		{itemID: egg, quantity: 400, unit: "gram"},
	})
	slotID, err := strconv.ParseInt(h.slotID, 10, 64)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `UPDATE mealplan.meal_slot SET recipe_id = $1, servings = 2 WHERE slot_id = $2`, dayOneRecipe, slotID)
	require.NoError(t, err)

	// A second slot on day 2: 200 g at 100 kcal/100 g is 200 kcal.
	dayTwoRecipe := seedRecipe(t, ctx, pool, "LEN225 Day Two Recipe", 1, []seedRecipeLine{
		{itemID: spinach, quantity: 200, unit: "gram"},
	})
	dayTwoSlot := h.addSlot(t, 2, "Lunch")
	dayTwoSlotID, err := strconv.ParseInt(dayTwoSlot, 10, 64)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `UPDATE mealplan.meal_slot SET recipe_id = $1, servings = 1 WHERE slot_id = $2`, dayTwoRecipe, dayTwoSlotID)
	require.NoError(t, err)

	dayOne := h.mealPlanDayNutrition(t, 1)
	require.Empty(t, dayOne.Warnings)
	assert.InDelta(t, 1000, totalsAmount(dayOne, "Calories"), 0.001)

	dayTwo := h.mealPlanDayNutrition(t, 2)
	require.Empty(t, dayTwo.Warnings)
	assert.InDelta(t, 200, totalsAmount(dayTwo, "Calories"), 0.001)

	// A day with no slots at all reports nothing rather than the plan total.
	dayThree := h.mealPlanDayNutrition(t, 3)
	assert.Empty(t, dayThree.Entries)
	assert.InDelta(t, 0, dayThree.Completeness.TotalMassGrams, 0.0001)
}

func TestMealPlanDayNutritionRejectsInvalidDay(t *testing.T) {
	h := setupNutritionHarness(t)
	status, gr := doGraphQLExpectErrors(t, h.srv, h.tok,
		`query MealPlanDayNutrition($id: ID!, $day: Int!) { mealPlanDayNutrition(mealPlanId: $id, dayOfWeek: $day) { entries { name unit amount } } }`,
		map[string]any{"id": h.mealID, "day": 7})
	require.Equal(t, http.StatusOK, status)
	require.NotEmpty(t, gr.Errors, "expected a validation error for day 7")
}

// TestItemNutritionDirectRows proves the item surface returns the item's
// own nutrient rows when no ingredient-direct panel exists, normalized to
// the per-100-g display basis.
func TestItemNutritionDirectRows(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	h := setupNutritionHarness(t)

	var spinachID int64
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT ingredient_id FROM inventory.ingredient WHERE name = 'spinach'`).Scan(&spinachID))
	itemID := seedNutritionItem(t, ctx, pool, "LEN221 Direct Spinach", spinachID)
	gramID := unitID(t, ctx, pool, "gram")
	calID := nutrientTypeID(t, ctx, pool, "Calories")
	proteinID := nutrientTypeID(t, ctx, pool, "Protein")
	// Calories on the standard per-100-g basis; protein declared on a
	// per-50-g basis to prove the normalization math (2.9 per 50 g is
	// 5.8 per 100 g).
	_, err = pool.Exec(ctx, `
		INSERT INTO inventory.food_nutrient (food_id, nutrient_id, amount, basis_quantity, basis_unit_id, created_by)
		VALUES ($1, $2, 23, 100, $3, 'test'), ($1, $4, 2.9, 50, $3, 'test')`, itemID, calID, gramID, proteinID)
	require.NoError(t, err)

	panel := h.itemNutrition(t, itemID)
	require.Nil(t, panel.SourceIngredient, "item rows carry no ingredient provenance")
	assert.InDelta(t, 23, panelAmount(panel, "Calories"), 0.001)
	assert.InDelta(t, 5.8, panelAmount(panel, "Protein"), 0.001)
}

// TestItemNutritionIngredientPanelWins proves the ingredient-direct panel
// beats the item's own rows — the same precedence the planner counts with.
func TestItemNutritionIngredientPanelWins(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	h := setupNutritionHarness(t)

	var eggsID int64
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT ingredient_id FROM inventory.ingredient WHERE name = 'eggs'`).Scan(&eggsID))
	itemID := seedNutritionItem(t, ctx, pool, "LEN221 Branded Eggs", eggsID)
	gramID := unitID(t, ctx, pool, "gram")
	calID := nutrientTypeID(t, ctx, pool, "Calories")

	// The item's own row says one thing…
	_, err = pool.Exec(ctx, `
		INSERT INTO inventory.food_nutrient (food_id, nutrient_id, amount, basis_quantity, basis_unit_id, created_by)
		VALUES ($1, $2, 999, 100, $3, 'test')`, itemID, calID, gramID)
	require.NoError(t, err)
	// …but the ingredient's direct panel is what the planner counts.
	_, err = pool.Exec(ctx, `
		INSERT INTO inventory.ingredient_nutrient (ingredient_id, nutrient_id, amount, basis_quantity, basis_unit_id, fdc_id, created_by)
		VALUES ($1, $2, 143, 100, $3, 900002, 'test')
		ON CONFLICT (ingredient_id, nutrient_id) DO NOTHING`, eggsID, calID, gramID)
	require.NoError(t, err)

	panel := h.itemNutrition(t, itemID)
	require.NotNil(t, panel.SourceIngredient, "ingredient provenance must be reported")
	assert.Equal(t, "eggs", *panel.SourceIngredient)
	assert.InDelta(t, 143, panelAmount(panel, "Calories"), 0.001)
}

// TestItemNutritionEmpty proves items with no rows anywhere return an
// honest empty panel rather than an error.
func TestItemNutritionEmpty(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	h := setupNutritionHarness(t)

	var spinachID int64
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT ingredient_id FROM inventory.ingredient WHERE name = 'spinach'`).Scan(&spinachID))
	itemID := seedNutritionItem(t, ctx, pool, "LEN221 Bare Item", spinachID)

	panel := h.itemNutrition(t, itemID)
	assert.Empty(t, panel.Entries)
	assert.Nil(t, panel.SourceIngredient)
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
