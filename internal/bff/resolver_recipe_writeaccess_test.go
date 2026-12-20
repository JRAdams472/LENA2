package bff

import (
	"context"
	"testing"

	"github.com/JRAdams472/LENA2/internal/bff/mock"
	"github.com/JRAdams472/LENA2/internal/recipe"
	"github.com/JRAdams472/LENA2/internal/testutil"
	"github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// LEN-254 permission matrix for member recipe writes: the owning
// household edits and deletes freely while not pending; every other
// household — and public recipes — fail exactly like a nonexistent id;
// admins are unrestricted.
func TestResolver_RecipeWriteAccess_Matrix(t *testing.T) {
	owner := int64(42)
	privateRec := recipe.Recipe{RecipeID: 9, Name: "Family Soup", HouseholdID: &owner, Status: recipe.RecipeStatusPrivate}
	pendingRec := recipe.Recipe{RecipeID: 9, Name: "Family Soup", HouseholdID: &owner, Status: recipe.RecipeStatusPending}
	publicRec := recipe.Recipe{RecipeID: 9, Name: "Soup", Status: recipe.RecipeStatusApproved}

	ownerCtx := func() context.Context {
		return testutil.WithHousehold(context.Background(), 5, 42, "member@example.com")
	}
	foreignCtx := func() context.Context {
		return testutil.WithHousehold(context.Background(), 6, 77, "other@example.com")
	}
	adminCtx := func() context.Context { return testutil.WithAdmin(context.Background(), 1, "admin@example.com") }

	t.Run("owning member updates", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		rec := mock.NewMockRecipeService(ctrl)
		rec.EXPECT().GetRecipeByID(gomock.Any(), int64(9)).Return(privateRec, nil).Times(2)
		rec.EXPECT().UpdateRecipeWithChildren(gomock.Any(), int64(9), gomock.Any(), gomock.Any(), gomock.Any(), "member@example.com").Return(nil)

		r := &Resolver{RecipeService: rec}
		_, err := r.UpdateRecipe(ownerCtx(), struct {
			ID    graphql.ID
			Input createRecipeInput
		}{ID: "9", Input: createRecipeInput{Name: "Family Soup v2"}})
		require.NoError(t, err)
	})

	t.Run("foreign member update is not-found", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		rec := mock.NewMockRecipeService(ctrl)
		rec.EXPECT().GetRecipeByID(gomock.Any(), int64(9)).Return(privateRec, nil)

		r := &Resolver{RecipeService: rec}
		_, err := r.UpdateRecipe(foreignCtx(), struct {
			ID    graphql.ID
			Input createRecipeInput
		}{ID: "9", Input: createRecipeInput{Name: "Hijacked"}})
		require.ErrorContains(t, err, "recipe not found")
	})

	t.Run("member cannot update public recipes", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		rec := mock.NewMockRecipeService(ctrl)
		rec.EXPECT().GetRecipeByID(gomock.Any(), int64(9)).Return(publicRec, nil)

		r := &Resolver{RecipeService: rec}
		_, err := r.UpdateRecipe(ownerCtx(), struct {
			ID    graphql.ID
			Input createRecipeInput
		}{ID: "9", Input: createRecipeInput{Name: "Hijacked"}})
		require.ErrorContains(t, err, "recipe not found")
	})

	t.Run("pending recipe is edit-locked for members", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		rec := mock.NewMockRecipeService(ctrl)
		rec.EXPECT().GetRecipeByID(gomock.Any(), int64(9)).Return(pendingRec, nil)

		r := &Resolver{RecipeService: rec}
		_, err := r.UpdateRecipe(ownerCtx(), struct {
			ID    graphql.ID
			Input createRecipeInput
		}{ID: "9", Input: createRecipeInput{Name: "Sneaky edit"}})
		require.ErrorContains(t, err, "pending review")
	})

	t.Run("owning member deletes", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		rec := mock.NewMockRecipeService(ctrl)
		rec.EXPECT().GetRecipeByID(gomock.Any(), int64(9)).Return(privateRec, nil)
		rec.EXPECT().DeleteRecipe(gomock.Any(), int64(9)).Return(nil)

		r := &Resolver{RecipeService: rec}
		ok, err := r.DeleteRecipe(ownerCtx(), struct{ ID graphql.ID }{ID: "9"})
		require.NoError(t, err)
		assert.True(t, ok)
	})

	t.Run("foreign member delete is not-found", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		rec := mock.NewMockRecipeService(ctrl)
		rec.EXPECT().GetRecipeByID(gomock.Any(), int64(9)).Return(privateRec, nil)

		r := &Resolver{RecipeService: rec}
		ok, err := r.DeleteRecipe(foreignCtx(), struct{ ID graphql.ID }{ID: "9"})
		require.ErrorContains(t, err, "recipe not found")
		assert.False(t, ok)
	})

	t.Run("pending recipe is delete-locked for members", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		rec := mock.NewMockRecipeService(ctrl)
		rec.EXPECT().GetRecipeByID(gomock.Any(), int64(9)).Return(pendingRec, nil)

		r := &Resolver{RecipeService: rec}
		ok, err := r.DeleteRecipe(ownerCtx(), struct{ ID graphql.ID }{ID: "9"})
		require.ErrorContains(t, err, "pending review")
		assert.False(t, ok)
	})

	t.Run("admin deletes public without ownership fetch", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		rec := mock.NewMockRecipeService(ctrl)
		rec.EXPECT().DeleteRecipe(gomock.Any(), int64(9)).Return(nil)

		r := &Resolver{RecipeService: rec}
		ok, err := r.DeleteRecipe(adminCtx(), struct{ ID graphql.ID }{ID: "9"})
		require.NoError(t, err)
		assert.True(t, ok)
	})

	t.Run("admin updates public recipe", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		rec := mock.NewMockRecipeService(ctrl)
		rec.EXPECT().GetRecipeByID(gomock.Any(), int64(9)).Return(publicRec, nil).Times(2)
		rec.EXPECT().UpdateRecipeWithChildren(gomock.Any(), int64(9), gomock.Any(), gomock.Any(), gomock.Any(), "admin@example.com").Return(nil)

		r := &Resolver{RecipeService: rec}
		_, err := r.UpdateRecipe(adminCtx(), struct {
			ID    graphql.ID
			Input createRecipeInput
		}{ID: "9", Input: createRecipeInput{Name: "Soup v2"}})
		require.NoError(t, err)
	})
}

// Profanity screening rejects member-authored free text on create and
// update alike; a nil checker screens nothing so partial test fixtures
// stay valid.
type stubProfanity struct{ hit bool }

func (s stubProfanity) Check(text string) (bool, []string) {
	if s.hit && text != "" {
		return true, []string{"badword"}
	}
	return false, nil
}

func TestResolver_Recipe_ProfanityScreen(t *testing.T) {
	t.Run("create rejected on match", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		rec := mock.NewMockRecipeService(ctrl)
		r := &Resolver{RecipeService: rec, ProfanityChecker: stubProfanity{hit: true}}
		_, err := r.CreateRecipe(testutil.WithHousehold(context.Background(), 5, 42, "m@example.com"), struct{ Input createRecipeInput }{
			Input: createRecipeInput{Name: "badword soup"},
		})
		require.ErrorContains(t, err, "content screening")
	})

	t.Run("update rejected on match in step text", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		rec := mock.NewMockRecipeService(ctrl)
		owner := int64(42)
		rec.EXPECT().GetRecipeByID(gomock.Any(), int64(9)).Return(recipe.Recipe{
			RecipeID: 9, Name: "Soup", HouseholdID: &owner, Status: recipe.RecipeStatusPrivate,
		}, nil)
		r := &Resolver{RecipeService: rec, ProfanityChecker: stubProfanity{hit: true}}
		_, err := r.UpdateRecipe(testutil.WithHousehold(context.Background(), 5, 42, "m@example.com"), struct {
			ID    graphql.ID
			Input createRecipeInput
		}{ID: "9", Input: createRecipeInput{
			Name:  "Soup",
			Steps: []recipeStepInput{{StepNumber: 1, Instruction: "badword the thing"}},
		}})
		require.ErrorContains(t, err, "content screening")
	})

	t.Run("clean text passes", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		rec := mock.NewMockRecipeService(ctrl)
		rec.EXPECT().CreateRecipeWithChildren(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			Return(recipe.Recipe{RecipeID: 9, Name: "Soup"}, nil)
		r := &Resolver{RecipeService: rec, ProfanityChecker: stubProfanity{hit: false}}
		_, err := r.CreateRecipe(testutil.WithHousehold(context.Background(), 5, 42, "m@example.com"), struct{ Input createRecipeInput }{
			Input: createRecipeInput{Name: "Soup"},
		})
		require.NoError(t, err)
	})
}
