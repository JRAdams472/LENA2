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

type stubAllergens struct{}

func (stubAllergens) ListAllergens(context.Context) ([]inventory.Allergen, error) {
	return []inventory.Allergen{{AllergenID: 1, Name: "Peanut", IsActive: true}}, nil
}

func (stubAllergens) ListIngredientAllergensByIngredients(context.Context, []int64) (map[int64][]inventory.EntityAllergen, error) {
	return map[int64][]inventory.EntityAllergen{}, nil
}

func (stubAllergens) ListItemAllergensByItems(context.Context, []int64) (map[int64][]inventory.EntityAllergen, error) {
	return map[int64][]inventory.EntityAllergen{}, nil
}

func allergenFixture() *Registry {
	rc := &stubRecipes{
		recipes: map[int64]recipe.Recipe{
			1: {RecipeID: 1, Name: "Pancakes"},
			3: {RecipeID: 3, Name: "Family Soup", HouseholdID: ptrInt64(9)},
			4: {RecipeID: 4, Name: "Stranger Stew", HouseholdID: ptrInt64(99)},
		},
		items: []recipe.RecipeItem{
			{RecipeID: 1, ItemID: ptrInt64(10), Quantity: 2, UnitID: 1},
			{RecipeID: 4, ItemID: ptrInt64(11), Quantity: 1, UnitID: 1},
		},
	}
	items := &stubNamer{
		items: map[int64]inventory.Item{
			10: {ItemID: 10, Name: "Flour"},
			11: {ItemID: 11, Name: "Secret"},
		},
		units: map[int64]inventory.Unit{1: {UnitID: 1, Abbreviation: "c"}},
	}
	reg := New()
	RegisterAllergenTools(reg, rc, items, stubAllergens{})
	return reg
}

// The model picks recipe ids freely, so the candidate assembly must treat
// another household's private recipes as nonexistent — otherwise Dot
// leaks their names and ingredient lines across the trust boundary.
func TestAllergenCandidates_VisibilityScopesPrivateRecipes(t *testing.T) {
	reg := allergenFixture()
	out, err := reg.Call(context.Background(), Scope{UserID: 7, HouseholdID: 9},
		"get_recipe_allergen_candidates", json.RawMessage(`{"recipeIds":[1,3,4]}`))
	require.NoError(t, err)
	res, ok := out.(*AllergenCandidatesOut)
	require.True(t, ok)
	got := map[int64]bool{}
	for _, r := range res.Recipes {
		got[r.ID] = true
	}
	assert.True(t, got[1], "public recipe visible")
	assert.True(t, got[3], "own-household private recipe visible")
	assert.False(t, got[4], "other household's private recipe must be invisible")
	assert.Len(t, res.Allergens, 1)
}
