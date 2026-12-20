package bff

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/JRAdams472/LENA2/internal/testutil"
)

// runHouseholdRecipeLifecycleTests proves the P3 acceptance criterion: a
// member-created private recipe flows through meal plan, grocery
// generation, and food events with zero workarounds — and every path
// rejects a stranger household's access.
func runHouseholdRecipeLifecycleTests(t *testing.T, srv *httptest.Server, issuer *testutil.TestIssuer) {
	tokH := issuer.Token(t, "lc-h", "lc-h@example.com", "LC H")
	tokX := issuer.Token(t, "lc-x", "lc-x@example.com", "LC X")

	// Provision both members' identity rows and auto-created households.
	for _, tok := range []string{tokH, tokX} {
		status, _ := doGraphQL(t, srv, tok, `{ me { id } }`, nil)
		require.Equal(t, http.StatusOK, status)
	}

	// Any seed-catalog item works as the recipe's line.
	status, gr := doGraphQL(t, srv, tokH, `{ items(page: 1, pageSize: 1) { items { id } } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var anyItem struct {
		Items struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		} `json:"items"`
	}
	decodeData(t, gr.Data, &anyItem)
	require.NotEmpty(t, anyItem.Items.Items)
	itemID := anyItem.Items.Items[0].ID

	// --- the member authors a private recipe ---
	status, gr = doGraphQL(t, srv, tokH, `mutation CreateRecipe($input: CreateRecipeInput!) {
		createRecipe(input: $input) { id householdId status }
	}`, map[string]any{"input": map[string]any{
		"name":     "LC Private Stew",
		"servings": 4,
		"items": []map[string]any{
			{"itemId": itemID, "quantity": 2.0, "unit": "cup"},
		},
		"steps": []map[string]any{
			{"stepNumber": 1, "instruction": "Simmer slowly"},
		},
	}})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors, "member create should succeed: %v", gr.Errors)
	var recipeRes struct {
		Recipe struct {
			ID          string  `json:"id"`
			HouseholdID *string `json:"householdId"`
			Status      string  `json:"status"`
		} `json:"createRecipe"`
	}
	decodeData(t, gr.Data, &recipeRes)
	require.NotNil(t, recipeRes.Recipe.HouseholdID)
	require.Equal(t, "private", recipeRes.Recipe.Status)
	recipeID := recipeRes.Recipe.ID

	// --- leak probe: the stranger can't read it by id — the read errors
	// exactly like a nonexistent id, never confirming existence ---
	status, grXread := doGraphQLExpectErrors(t, srv, tokX, `query R($id: ID!) { recipe(id: $id) { id } }`, map[string]any{"id": recipeID})
	require.Equal(t, http.StatusOK, status)
	require.NotEmpty(t, grXread.Errors, "stranger reading the private recipe must error like a nonexistent id")

	// --- meal plan: the owner slots it ---
	status, gr = doGraphQL(t, srv, tokH, `mutation CreateMealPlan($input: CreateMealPlanInput!) {
		createMealPlan(input: $input) { id }
	}`, map[string]any{"input": map[string]any{
		"name": "LC Plan", "weekStartDate": "2025-02-03", "weekStartDayOfWeek": 1,
	}})
	require.Equal(t, http.StatusOK, status)
	var planRes struct {
		Plan struct {
			ID string `json:"id"`
		} `json:"createMealPlan"`
	}
	decodeData(t, gr.Data, &planRes)

	status, gr = doGraphQL(t, srv, tokH, `mutation AddMealSlot($input: AddMealSlotInput!) {
		addMealSlot(input: $input) { id recipe { id name } }
	}`, map[string]any{"input": map[string]any{
		"mealPlanId": planRes.Plan.ID, "dayOfWeek": 2, "mealType": "Dinner",
		"recipeId": recipeID, "servings": 4,
	}})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors, "owner slotting a private recipe should succeed: %v", gr.Errors)
	var slotRes struct {
		Slot struct {
			ID     string `json:"id"`
			Recipe *struct {
				ID string `json:"id"`
			} `json:"recipe"`
		} `json:"addMealSlot"`
	}
	decodeData(t, gr.Data, &slotRes)
	require.NotNil(t, slotRes.Slot.Recipe)
	assert.Equal(t, recipeID, slotRes.Slot.Recipe.ID)

	// --- leak probe: the stranger can't slot it ---
	status, gr = doGraphQL(t, srv, tokX, `mutation CreateMealPlan($input: CreateMealPlanInput!) {
		createMealPlan(input: $input) { id }
	}`, map[string]any{"input": map[string]any{
		"name": "X Plan", "weekStartDate": "2025-02-03", "weekStartDayOfWeek": 1,
	}})
	require.Equal(t, http.StatusOK, status)
	var xPlanRes struct {
		Plan struct {
			ID string `json:"id"`
		} `json:"createMealPlan"`
	}
	decodeData(t, gr.Data, &xPlanRes)

	status, grX := doGraphQLExpectErrors(t, srv, tokX, `mutation AddMealSlot($input: AddMealSlotInput!) {
		addMealSlot(input: $input) { id }
	}`, map[string]any{"input": map[string]any{
		"mealPlanId": xPlanRes.Plan.ID, "dayOfWeek": 2, "mealType": "Dinner",
		"recipeId": recipeID, "servings": 4,
	}})
	require.Equal(t, http.StatusOK, status)
	require.NotEmpty(t, grX.Errors, "stranger slotting the private recipe must fail")

	// --- grocery: the plan's private recipe drives generated lines ---
	status, gr = doGraphQL(t, srv, tokH, `mutation GenerateGroceryList($mealPlanId: ID!) {
		generateGroceryList(mealPlanId: $mealPlanId) { id items { id source quantityNeeded item { id } } }
	}`, map[string]any{"mealPlanId": planRes.Plan.ID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors, "grocery generation should succeed: %v", gr.Errors)
	var listRes struct {
		List struct {
			ID    string `json:"id"`
			Items []struct {
				ID       string  `json:"id"`
				Source   string  `json:"source"`
				Quantity float64 `json:"quantityNeeded"`
				Item     *struct {
					ID string `json:"id"`
				} `json:"item"`
			} `json:"items"`
		} `json:"generateGroceryList"`
	}
	decodeData(t, gr.Data, &listRes)
	foundLine := false
	for _, it := range listRes.List.Items {
		if it.Item != nil && it.Item.ID == itemID {
			foundLine = true
			assert.Equal(t, "mealplan", it.Source)
			assert.Greater(t, it.Quantity, 0.0)
		}
	}
	assert.True(t, foundLine, "grocery list should carry the private recipe's ingredient line")

	// --- events: the private recipe copies into a slot, scaled ---
	status, gr = doGraphQL(t, srv, tokH, `mutation {
		createFoodEvent(input: { name: "LC Dinner", eventDate: "2026-12-01", slotGranularityMinutes: 30 }) { id }
	}`, nil)
	require.Equal(t, http.StatusOK, status)
	var evRes struct {
		Event struct {
			ID string `json:"id"`
		} `json:"createFoodEvent"`
	}
	decodeData(t, gr.Data, &evRes)

	status, gr = doGraphQL(t, srv, tokH, `mutation AddLinkedSlot($eventId: ID!, $recipeId: ID!) {
		addEventRecipe(input: { foodEventId: $eventId, recipeId: $recipeId, mealType: "dinner", targetTime: "2026-12-01T18:00:00Z", servings: 8 }) {
			id baseServings scalingFactor
			items { quantity baseQuantity }
			steps { stepNumber instruction }
		}
	}`, map[string]any{"eventId": evRes.Event.ID, "recipeId": recipeID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors, "owner linking a private recipe to an event should succeed: %v", gr.Errors)
	var linkRes struct {
		Slot struct {
			ID            string  `json:"id"`
			BaseServings  *int    `json:"baseServings"`
			ScalingFactor float64 `json:"scalingFactor"`
			Items         []struct {
				Quantity     float64 `json:"quantity"`
				BaseQuantity float64 `json:"baseQuantity"`
			} `json:"items"`
			Steps []struct {
				StepNumber  int    `json:"stepNumber"`
				Instruction string `json:"instruction"`
			} `json:"steps"`
		} `json:"addEventRecipe"`
	}
	decodeData(t, gr.Data, &linkRes)
	require.NotNil(t, linkRes.Slot.BaseServings)
	assert.Equal(t, 4, *linkRes.Slot.BaseServings)
	require.Len(t, linkRes.Slot.Items, 1, "event slot should snapshot the private recipe's items")
	assert.Equal(t, 4.0, linkRes.Slot.Items[0].Quantity, "8 servings on a 4-serving recipe doubles the copy")
	require.Len(t, linkRes.Slot.Steps, 1)
	assert.Equal(t, "Simmer slowly", linkRes.Slot.Steps[0].Instruction)

	// Re-syncing the slot re-copies content — the visibility guard on the
	// re-read path must not interfere with legitimate ownership.
	status, gr = doGraphQL(t, srv, tokH, `mutation SyncSlot($id: ID!) {
		syncEventRecipe(eventRecipeId: $id) { items { baseQuantity } }
	}`, map[string]any{"id": linkRes.Slot.ID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors, "syncing a private recipe the household owns should succeed: %v", gr.Errors)

	// --- leak probe: the stranger can't link it to their event ---
	status, gr = doGraphQL(t, srv, tokX, `mutation {
		createFoodEvent(input: { name: "X Dinner", eventDate: "2026-12-01", slotGranularityMinutes: 30 }) { id }
	}`, nil)
	require.Equal(t, http.StatusOK, status)
	var xEvRes struct {
		Event struct {
			ID string `json:"id"`
		} `json:"createFoodEvent"`
	}
	decodeData(t, gr.Data, &xEvRes)

	status, grX = doGraphQLExpectErrors(t, srv, tokX, `mutation AddLinkedSlot($eventId: ID!, $recipeId: ID!) {
		addEventRecipe(input: { foodEventId: $eventId, recipeId: $recipeId, mealType: "dinner", targetTime: "2026-12-01T18:00:00Z", servings: 8 }) { id }
	}`, map[string]any{"eventId": xEvRes.Event.ID, "recipeId": recipeID})
	require.Equal(t, http.StatusOK, status)
	require.NotEmpty(t, grX.Errors, "stranger linking the private recipe must fail")
}
