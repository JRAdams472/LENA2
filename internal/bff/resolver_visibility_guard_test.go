package bff

import (
	"testing"

	"github.com/JRAdams472/LENA2/internal/bff/mock"
	"github.com/JRAdams472/LENA2/internal/recipe"
	"github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// LEN-253 mutation-side guards: a client-supplied recipe id pointing at
// another household's private recipe must fail exactly like a nonexistent
// id — before any write — in both the meal-plan and event entry points.
func TestResolver_MutationGuards_CrossHouseholdRecipe(t *testing.T) {
	foreign := int64(99)
	privateRec := recipe.Recipe{RecipeID: 11, Name: "Secret Soup", HouseholdID: &foreign, Status: "private"}

	t.Run("addMealSlot rejects invisible recipe", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		rec := mock.NewMockRecipeService(ctrl)
		// Only the validation fetch happens — nothing downstream.
		rec.EXPECT().GetRecipeByID(gomock.Any(), int64(11)).Return(privateRec, nil)
		r := &Resolver{RecipeService: rec}

		rid := graphql.ID("11")
		_, err := r.AddMealSlot(mealPlanCtx(), struct{ Input addMealSlotInput }{
			Input: addMealSlotInput{
				MealPlanID: "5", DayOfWeek: 2, MealType: "dinner", RecipeID: &rid,
			},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "recipe not found")
	})

	t.Run("addEventRecipe rejects invisible recipe", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		rec := mock.NewMockRecipeService(ctrl)
		rec.EXPECT().GetRecipeByID(gomock.Any(), int64(11)).Return(privateRec, nil)
		r := &Resolver{RecipeService: rec}

		rid := graphql.ID("11")
		_, err := r.AddEventRecipe(evCtx(), struct{ Input addEventRecipeInput }{
			Input: addEventRecipeInput{
				FoodEventID: "3", RecipeID: &rid, MealType: "dinner",
				TargetTime: graphql.Time{Time: evTarget},
			},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "recipe not found")
	})
}
