package tools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/JRAdams472/LENA2/internal/inventory"
	"github.com/JRAdams472/LENA2/internal/recipe"
)

func recipesFixture() *Registry {
	prep := int32(10)
	rc := &stubRecipes{
		recipes: map[int64]recipe.Recipe{
			1: {RecipeID: 1, Name: "Pancakes", PrepTimeMinutes: &prep},
			2: {RecipeID: 2, Name: "Pasta"},
			3: {RecipeID: 3, Name: "Family Soup", HouseholdID: ptrInt64(9)},
			4: {RecipeID: 4, Name: "Stranger Stew", HouseholdID: ptrInt64(99)},
		},
		cats: map[int64][]recipe.Category{
			1: {{CategoryID: 5, Name: "Breakfast"}},
		},
		items: []recipe.RecipeItem{
			{RecipeID: 1, ItemID: ptrInt64(10), Quantity: 2, UnitID: 1},
			{RecipeID: 1, ItemID: ptrInt64(11), Quantity: 1, UnitID: 2, IsOptional: true},
		},
	}
	items := &stubNamer{
		items: map[int64]inventory.Item{
			10: {ItemID: 10, Name: "Flour"},
			11: {ItemID: 11, Name: "Vanilla"},
		},
		units: map[int64]inventory.Unit{
			1: {UnitID: 1, Abbreviation: "c"},
			2: {UnitID: 2, Abbreviation: "tsp"},
		},
	}
	reg := New()
	RegisterRecipeTools(reg, rc, items)
	return reg
}

func TestListRecipes(t *testing.T) {
	reg := recipesFixture()
	out, err := reg.Call(context.Background(), Scope{UserID: 7, HouseholdID: 9}, "list_recipes", nil)
	require.NoError(t, err)
	rows, ok := out.([]RecipeRow)
	require.True(t, ok)
	// Two public rows plus the caller's own household-private recipe — the
	// stranger's private row (id 4) never reaches the model.
	assert.Len(t, rows, 3)
	ids := map[int64]bool{}
	for _, r := range rows {
		ids[r.ID] = true
		if r.ID == 1 {
			assert.Equal(t, "Pancakes", r.Name)
			assert.Equal(t, []string{"Breakfast"}, r.Categories)
		}
	}
	assert.True(t, ids[3], "own private recipe listed")
	assert.False(t, ids[4], "stranger's private recipe hidden")
}

func TestGetRecipeDetails(t *testing.T) {
	reg := recipesFixture()
	out, err := reg.Call(context.Background(), Scope{UserID: 7},
		"get_recipe_details", json.RawMessage(`{"recipeIds":[1]}`))
	require.NoError(t, err)
	rows, ok := out.([]RecipeDetailRow)
	require.True(t, ok)
	require.Len(t, rows, 1)
	require.Len(t, rows[0].Ingredients, 2)
	assert.Equal(t, "Flour", rows[0].Ingredients[0].Name)
	assert.Equal(t, "c", rows[0].Ingredients[0].Unit)
	assert.True(t, rows[0].Ingredients[1].Optional)
}

func TestGetRecipeDetails_VisibilityScopesPrivateRecipes(t *testing.T) {
	reg := recipesFixture()
	// Household 9 sees public rows plus its own private recipe — but the
	// stranger's private recipe (id 4) is invisible even though the model
	// asked for it by id directly.
	out, err := reg.Call(context.Background(), Scope{UserID: 7, HouseholdID: 9},
		"get_recipe_details", json.RawMessage(`{"recipeIds":[1,3,4]}`))
	require.NoError(t, err)
	rows, ok := out.([]RecipeDetailRow)
	require.True(t, ok)
	got := map[int64]bool{}
	for _, r := range rows {
		got[r.ID] = true
	}
	assert.True(t, got[1], "public recipe visible")
	assert.True(t, got[3], "own-household private recipe visible")
	assert.False(t, got[4], "other household's private recipe must be invisible")
}

func TestGetRecipeDetails_VisibilityForStrangerHousehold(t *testing.T) {
	reg := recipesFixture()
	// A different household inverts the private visibility: their own
	// recipe (4) shows, household 9's (3) does not.
	out, err := reg.Call(context.Background(), Scope{UserID: 8, HouseholdID: 99},
		"get_recipe_details", json.RawMessage(`{"recipeIds":[3,4]}`))
	require.NoError(t, err)
	rows, ok := out.([]RecipeDetailRow)
	require.True(t, ok)
	require.Len(t, rows, 1)
	assert.Equal(t, int64(4), rows[0].ID)
}

func TestGetRecipeDetails_RequiresIDs(t *testing.T) {
	reg := recipesFixture()
	_, err := reg.Call(context.Background(), Scope{UserID: 7},
		"get_recipe_details", json.RawMessage(`{}`))
	require.Error(t, err)
}
