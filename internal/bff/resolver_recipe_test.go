package bff

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/JRAdams472/LENA2/internal/analytics"
	"github.com/JRAdams472/LENA2/internal/bff/mock"
	"github.com/JRAdams472/LENA2/internal/inventory"
	"github.com/JRAdams472/LENA2/internal/platform/currentuser"
	"github.com/JRAdams472/LENA2/internal/recipe"
	"github.com/JRAdams472/LENA2/internal/testutil"
	"github.com/JRAdams472/LENA2/internal/userprefs"
)

var errRecBoom = errors.New("boom")

const recTestEmail = "rec@example.com"

func recCtx() context.Context {
	return testutil.WithAdmin(context.Background(), 11, recTestEmail)
}

func recUserCtx() context.Context {
	return testutil.WithUser(context.Background(), 11, recTestEmail)
}

func recStrPtr(s string) *string { return &s }
func recInt32Ptr(v int32) *int32 { return &v }

func newRecMocks(t *testing.T) (*mock.MockRecipeService, *mock.MockInventoryService, *mock.MockUserPrefsService) {
	t.Helper()
	ctrl := gomock.NewController(t)
	rec := mock.NewMockRecipeService(ctrl)
	// Most recipe reads flow through loadRecipeChildren, which always asks
	// for household deltas; tests that don't exercise deltas get none.
	rec.EXPECT().ListRecipeDeltas(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	return rec, mock.NewMockInventoryService(ctrl), mock.NewMockUserPrefsService(ctrl)
}

func TestResolver_Recipe_Recipe(t *testing.T) {
	t.Run("happy path", func(t *testing.T) {
		rec, inv, up := newRecMocks(t)
		rec.EXPECT().GetRecipeByID(gomock.Any(), int64(9)).Return(recipe.Recipe{
			RecipeID: 9, Name: "Soup", Description: "Tasty",
			Servings: recInt32Ptr(4), PrepTimeMinutes: recInt32Ptr(10), CookTimeMinutes: recInt32Ptr(20), IsActive: true,
		}, nil)
		// Single-recipe reads go through the shared batch loader now.
		rec.EXPECT().GetRecipesByIDs(gomock.Any(), []int64{9}).Return([]recipe.Recipe{
			{RecipeID: 9, Name: "Soup"},
		}, nil)
		rec.EXPECT().ListRecipeItemsByRecipes(gomock.Any(), []int64{9}).Return([]recipe.RecipeItem{
			{RecipeItemID: 40, RecipeID: 9, ItemID: ptrInt64(3), Quantity: 2, UnitID: 3, Notes: "diced"},
		}, nil)
		rec.EXPECT().ListRecipeStepsByRecipes(gomock.Any(), []int64{9}).Return([]recipe.RecipeStep{
			{StepID: 7, RecipeID: 9, StepNumber: 1, Instruction: "Boil"},
		}, nil)
		rec.EXPECT().ListCategoriesForRecipes(gomock.Any(), []int64{9}).Return(nil, nil)
		up.EXPECT().ListRecipeFavorites(gomock.Any(), int64(11), []int64{9}).
			Return([]userprefs.RecipeFavorite{{UserID: 11, RecipeID: 9, IsFavorite: true}}, nil)
		rec.EXPECT().ListRecipeRatings(gomock.Any(), int64(11), []int64{9}).Return(nil, nil)
		rec.EXPECT().ListRatingSummaries(gomock.Any(), []int64{9}).Return(nil, nil)
		inv.EXPECT().GetItemsByIDs(gomock.Any(), []int64{3}).Return([]inventory.Item{{ItemID: 3, Name: "Broth", CategoryID: 1, UnitID: 3}}, nil)
		inv.EXPECT().GetCategoriesByIDs(gomock.Any(), []int64{1}).Return([]inventory.Category{{CategoryID: 1, Name: "Pantry"}}, nil)
		inv.EXPECT().ListFoodNutrientsByItems(gomock.Any(), []int64{3}).Return(nil, nil)
		inv.EXPECT().ListFoodFlavorsByItems(gomock.Any(), []int64{3}).Return(nil, nil)
		inv.EXPECT().GetUnitsByIDs(gomock.Any(), []int64{3}).Return([]inventory.Unit{{UnitID: 3, Name: "cup"}}, nil).Times(2)
		inv.EXPECT().ResolveItemIngredients(gomock.Any(), int64(11), []int64{3}).Return(map[int64]*int64{3: nil}, nil)
		inv.EXPECT().ListItemAllergensByItems(gomock.Any(), []int64{3}).Return(nil, nil)

		r := &Resolver{RecipeService: rec, InventoryService: inv, UserPrefsService: up}
		res, err := r.Recipe(recCtx(), struct{ ID graphql.ID }{ID: "9"})
		require.NoError(t, err)
		ctx := recCtx()
		assert.Equal(t, graphql.ID("9"), res.ID())
		assert.Equal(t, "Soup", res.Name())
		require.NotNil(t, res.Description())
		assert.Equal(t, "Tasty", *res.Description())
		require.NotNil(t, res.Servings())
		assert.Equal(t, int32(4), *res.Servings())
		require.NotNil(t, res.PrepTimeMinutes())
		assert.Equal(t, int32(10), *res.PrepTimeMinutes())
		require.NotNil(t, res.CookTimeMinutes())
		assert.Equal(t, int32(20), *res.CookTimeMinutes())

		items, err := res.Items(ctx, struct{ View string }{View: ""})
		require.NoError(t, err)
		require.Len(t, items, 1)
		assert.Equal(t, graphql.ID("40"), items[0].ID())
		assert.Equal(t, 2.0, items[0].Quantity())
		unit, err := items[0].Unit(ctx)
		require.NoError(t, err)
		assert.Equal(t, "cup", unit)
		require.NotNil(t, items[0].Notes())
		assert.Equal(t, "diced", *items[0].Notes())
		assert.False(t, items[0].IsOptional())
		it, err := items[0].Item(ctx)
		require.NoError(t, err)
		assert.Equal(t, "Broth", it.Name())

		steps, err := res.Steps(ctx, struct{ View string }{View: ""})
		require.NoError(t, err)
		require.Len(t, steps, 1)
		assert.Equal(t, int32(1), steps[0].StepNumber())
		assert.Equal(t, "Boil", steps[0].Instruction())

		fav, err := res.IsFavorite(ctx)
		require.NoError(t, err)
		assert.True(t, fav)
	})

	t.Run("nullable fields", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		rec.EXPECT().GetRecipeByID(gomock.Any(), int64(9)).
			Return(recipe.Recipe{RecipeID: 9, Name: "Bare"}, nil)
		rec.EXPECT().GetRecipesByIDs(gomock.Any(), []int64{9}).Return([]recipe.Recipe{{RecipeID: 9}}, nil)
		rec.EXPECT().ListRecipeItemsByRecipes(gomock.Any(), []int64{9}).Return(nil, nil)
		rec.EXPECT().ListRecipeStepsByRecipes(gomock.Any(), []int64{9}).Return(nil, nil)
		rec.EXPECT().ListCategoriesForRecipes(gomock.Any(), []int64{9}).Return(nil, nil)
		rec.EXPECT().ListRecipeRatings(gomock.Any(), int64(11), []int64{9}).Return(nil, nil)
		rec.EXPECT().ListRatingSummaries(gomock.Any(), []int64{9}).Return(nil, nil)
		r := &Resolver{RecipeService: rec}
		res, err := r.Recipe(recCtx(), struct{ ID graphql.ID }{ID: "9"})
		require.NoError(t, err)
		assert.Nil(t, res.Description())
		assert.Nil(t, res.Servings())
		assert.Nil(t, res.PrepTimeMinutes())
		assert.Nil(t, res.CookTimeMinutes())
	})

	t.Run("unauthorized", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		r := &Resolver{RecipeService: rec}
		_, err := r.Recipe(context.Background(), struct{ ID graphql.ID }{ID: "9"})
		require.ErrorContains(t, err, "unauthorized")
	})

	t.Run("invalid id", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		r := &Resolver{RecipeService: rec}
		_, err := r.Recipe(recCtx(), struct{ ID graphql.ID }{ID: "abc"})
		require.Error(t, err)
	})

	t.Run("service error", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		rec.EXPECT().GetRecipeByID(gomock.Any(), int64(9)).Return(recipe.Recipe{}, errRecBoom)
		r := &Resolver{RecipeService: rec}
		_, err := r.Recipe(recCtx(), struct{ ID graphql.ID }{ID: "9"})
		require.ErrorIs(t, err, errRecBoom)
	})
}

func TestResolver_Recipe_ScaledRecipe(t *testing.T) {
	t.Run("happy path", func(t *testing.T) {
		rec, inv, up := newRecMocks(t)
		rec.EXPECT().ScaleRecipeEffective(gomock.Any(), int64(9), gomock.Any(), int32(2)).Return(recipe.ScaledRecipe{
			Recipe: recipe.Recipe{RecipeID: 9, Name: "Soup", Servings: recInt32Ptr(2)},
			Items: []recipe.RecipeItem{
				{RecipeItemID: 40, RecipeID: 9, ItemID: ptrInt64(3), Quantity: 1, UnitID: 3, Notes: "diced"},
			},
			Steps: []recipe.RecipeStep{
				{StepID: 7, RecipeID: 9, StepNumber: 1, Instruction: "Boil"},
			},
		}, nil)
		rec.EXPECT().GetRecipeDelta(gomock.Any(), int64(9), int64(11)).Return(nil, nil)
		up.EXPECT().GetRecipeFavorite(gomock.Any(), int64(11), int64(9)).Return(userprefs.RecipeFavorite{UserID: 11, RecipeID: 9, IsFavorite: true}, nil)
		inv.EXPECT().GetItemsByIDs(gomock.Any(), []int64{3}).Return([]inventory.Item{{ItemID: 3, Name: "Broth", CategoryID: 1, UnitID: 3}}, nil)
		inv.EXPECT().GetCategoriesByIDs(gomock.Any(), []int64{1}).Return([]inventory.Category{{CategoryID: 1, Name: "Pantry"}}, nil)
		inv.EXPECT().ListFoodNutrientsByItems(gomock.Any(), []int64{3}).Return(nil, nil)
		inv.EXPECT().ListFoodFlavorsByItems(gomock.Any(), []int64{3}).Return(nil, nil)
		inv.EXPECT().GetUnitsByIDs(gomock.Any(), []int64{3}).Return([]inventory.Unit{{UnitID: 3, Name: "cup"}}, nil).Times(2)
		inv.EXPECT().ResolveItemIngredients(gomock.Any(), int64(11), []int64{3}).Return(map[int64]*int64{3: nil}, nil)
		inv.EXPECT().ListItemAllergensByItems(gomock.Any(), []int64{3}).Return(nil, nil)
		rec.EXPECT().ListRecipeRatings(gomock.Any(), int64(11), []int64{9}).Return(nil, nil)
		rec.EXPECT().ListRatingSummaries(gomock.Any(), []int64{9}).Return(nil, nil)

		r := &Resolver{RecipeService: rec, InventoryService: inv, UserPrefsService: up}
		res, err := r.ScaledRecipe(recCtx(), struct {
			ID       graphql.ID
			Servings int32
		}{ID: "9", Servings: 2})
		require.NoError(t, err)
		assert.Equal(t, graphql.ID("9"), res.ID())
		require.NotNil(t, res.Servings())
		assert.Equal(t, int32(2), *res.Servings())

		ctx := recCtx()
		items, err := res.Items(ctx, struct{ View string }{View: ""})
		require.NoError(t, err)
		require.Len(t, items, 1)
		assert.Equal(t, 1.0, items[0].Quantity())
		unit, err := items[0].Unit(ctx)
		require.NoError(t, err)
		assert.Equal(t, "cup", unit)
		it, err := items[0].Item(ctx)
		require.NoError(t, err)
		assert.Equal(t, "Broth", it.Name())

		fav, err := res.IsFavorite(ctx)
		require.NoError(t, err)
		assert.True(t, fav)
	})

	t.Run("unauthorized", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		r := &Resolver{RecipeService: rec}
		_, err := r.ScaledRecipe(context.Background(), struct {
			ID       graphql.ID
			Servings int32
		}{ID: "9", Servings: 2})
		require.ErrorContains(t, err, "unauthorized")
	})

	t.Run("invalid id", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		r := &Resolver{RecipeService: rec}
		_, err := r.ScaledRecipe(recCtx(), struct {
			ID       graphql.ID
			Servings int32
		}{ID: "abc", Servings: 2})
		require.Error(t, err)
	})

	t.Run("invalid servings", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		r := &Resolver{RecipeService: rec}
		_, err := r.ScaledRecipe(recCtx(), struct {
			ID       graphql.ID
			Servings int32
		}{ID: "9", Servings: 0})
		require.Error(t, err)
	})

	t.Run("service error", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		rec.EXPECT().ScaleRecipeEffective(gomock.Any(), int64(9), gomock.Any(), int32(2)).Return(recipe.ScaledRecipe{}, errRecBoom)
		r := &Resolver{RecipeService: rec}
		_, err := r.ScaledRecipe(recCtx(), struct {
			ID       graphql.ID
			Servings int32
		}{ID: "9", Servings: 2})
		require.ErrorIs(t, err, errRecBoom)
	})
}

func TestResolver_Recipe_Recipes(t *testing.T) {
	t.Run("happy path", func(t *testing.T) {
		rec, inv, up := newRecMocks(t)
		rec.EXPECT().SearchRecipes(gomock.Any(), gomock.Any()).Return([]recipe.Recipe{
			{RecipeID: 1, Name: "Soup"},
			{RecipeID: 2, Name: "Salad"},
		}, nil)
		rec.EXPECT().CountSearchRecipes(gomock.Any(), gomock.Any()).Return(int64(5), nil)
		rec.EXPECT().GetRecipesByIDs(gomock.Any(), []int64{1, 2}).Return([]recipe.Recipe{
			{RecipeID: 1, Name: "Soup"},
			{RecipeID: 2, Name: "Salad"},
		}, nil)
		rec.EXPECT().ListRecipeItemsByRecipes(gomock.Any(), []int64{1, 2}).Return(nil, nil)
		rec.EXPECT().ListRecipeStepsByRecipes(gomock.Any(), []int64{1, 2}).Return(nil, nil)
		rec.EXPECT().ListCategoriesForRecipes(gomock.Any(), []int64{1, 2}).Return(nil, nil)
		up.EXPECT().ListFavoriteRecipeIDs(gomock.Any(), int64(11)).Return(nil, nil)
		up.EXPECT().ListRecipeFavorites(gomock.Any(), int64(11), []int64{1, 2}).Return(nil, nil)
		rec.EXPECT().ListRecipeRatings(gomock.Any(), int64(11), []int64{1, 2}).Return(nil, nil)
		rec.EXPECT().ListRatingSummaries(gomock.Any(), []int64{1, 2}).Return(nil, nil)
		r := &Resolver{RecipeService: rec, InventoryService: inv, UserPrefsService: up}
		res, err := r.Recipes(recCtx(), struct {
			Page          int32
			PageSize      int32
			Search        *string
			CategoryIDs   *[]graphql.ID
			IsFavorite    *bool
			MealType      *string
			SearchMode    string
			Sort          *string
			SortDesc      *bool
			HouseholdOnly *bool
		}{Page: 2, PageSize: 10})
		require.NoError(t, err)
		require.Len(t, res.Items(), 2)
		assert.Equal(t, "Soup", res.Items()[0].Name())
		pi := res.PageInfo()
		assert.Equal(t, int32(2), pi.PageNumber())
		assert.Equal(t, int32(10), pi.PageSize())
		assert.Equal(t, int32(5), pi.TotalCount())
	})

	t.Run("clamps page and page size", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		rec.EXPECT().SearchRecipes(gomock.Any(), gomock.Any()).Return([]recipe.Recipe{}, nil)
		rec.EXPECT().CountSearchRecipes(gomock.Any(), gomock.Any()).Return(int64(0), nil)
		r := &Resolver{RecipeService: rec}
		res, err := r.Recipes(recCtx(), struct {
			Page          int32
			PageSize      int32
			Search        *string
			CategoryIDs   *[]graphql.ID
			IsFavorite    *bool
			MealType      *string
			SearchMode    string
			Sort          *string
			SortDesc      *bool
			HouseholdOnly *bool
		}{Page: -3, PageSize: 500})
		require.NoError(t, err)
		pi := res.PageInfo()
		assert.Equal(t, int32(1), pi.PageNumber())
		assert.Equal(t, int32(100), pi.PageSize())
		assert.Equal(t, int32(0), pi.TotalCount())
	})

	t.Run("meal type boosts the matching Course category", func(t *testing.T) {
		rec, inv, up := newRecMocks(t)
		rec.EXPECT().ListCategoryGroups(gomock.Any()).Return([]recipe.CategoryGroup{
			{CategoryGroupID: 5, Name: "Course"},
			{CategoryGroupID: 6, Name: "Cuisine"},
		}, nil)
		rec.EXPECT().ListCategoriesByGroup(gomock.Any(), int64(5)).Return([]recipe.Category{
			{CategoryID: 42, CategoryGroupID: 5, Name: "Dinner"},
			{CategoryID: 43, CategoryGroupID: 5, Name: "Lunch"},
		}, nil)
		rec.EXPECT().SearchRecipes(gomock.Any(), gomock.Cond(func(s recipe.RecipeSearch) bool {
			return s.CourseBoostID != nil && *s.CourseBoostID == 42
		})).Return([]recipe.Recipe{{RecipeID: 1, Name: "Soup"}}, nil)
		rec.EXPECT().CountSearchRecipes(gomock.Any(), gomock.Any()).Return(int64(1), nil)
		rec.EXPECT().GetRecipesByIDs(gomock.Any(), []int64{1}).Return([]recipe.Recipe{{RecipeID: 1, Name: "Soup"}}, nil)
		rec.EXPECT().ListRecipeItemsByRecipes(gomock.Any(), []int64{1}).Return(nil, nil)
		rec.EXPECT().ListRecipeStepsByRecipes(gomock.Any(), []int64{1}).Return(nil, nil)
		rec.EXPECT().ListCategoriesForRecipes(gomock.Any(), []int64{1}).Return(nil, nil)
		up.EXPECT().ListFavoriteRecipeIDs(gomock.Any(), int64(11)).Return(nil, nil)
		up.EXPECT().ListRecipeFavorites(gomock.Any(), int64(11), []int64{1}).Return(nil, nil)
		rec.EXPECT().ListRecipeRatings(gomock.Any(), int64(11), []int64{1}).Return(nil, nil)
		rec.EXPECT().ListRatingSummaries(gomock.Any(), []int64{1}).Return(nil, nil)
		mt := "dinner"
		r := &Resolver{RecipeService: rec, InventoryService: inv, UserPrefsService: up}
		res, err := r.Recipes(recCtx(), struct {
			Page          int32
			PageSize      int32
			Search        *string
			CategoryIDs   *[]graphql.ID
			IsFavorite    *bool
			MealType      *string
			SearchMode    string
			Sort          *string
			SortDesc      *bool
			HouseholdOnly *bool
		}{Page: 1, PageSize: 10, MealType: &mt})
		require.NoError(t, err)
		require.Len(t, res.Items(), 1)
	})

	t.Run("unknown meal type skips the boost", func(t *testing.T) {
		rec, _, up := newRecMocks(t)
		rec.EXPECT().ListCategoryGroups(gomock.Any()).Return([]recipe.CategoryGroup{
			{CategoryGroupID: 5, Name: "Course"},
		}, nil)
		rec.EXPECT().ListCategoriesByGroup(gomock.Any(), int64(5)).Return([]recipe.Category{
			{CategoryID: 42, CategoryGroupID: 5, Name: "Dinner"},
		}, nil)
		rec.EXPECT().SearchRecipes(gomock.Any(), gomock.Cond(func(s recipe.RecipeSearch) bool {
			return s.CourseBoostID == nil
		})).Return([]recipe.Recipe{}, nil)
		rec.EXPECT().CountSearchRecipes(gomock.Any(), gomock.Any()).Return(int64(0), nil)
		up.EXPECT().ListFavoriteRecipeIDs(gomock.Any(), int64(11)).Return(nil, nil)
		mt := "brunch"
		r := &Resolver{RecipeService: rec, UserPrefsService: up}
		res, err := r.Recipes(recCtx(), struct {
			Page          int32
			PageSize      int32
			Search        *string
			CategoryIDs   *[]graphql.ID
			IsFavorite    *bool
			MealType      *string
			SearchMode    string
			Sort          *string
			SortDesc      *bool
			HouseholdOnly *bool
		}{Page: 1, PageSize: 10, MealType: &mt})
		require.NoError(t, err)
		assert.Equal(t, int32(0), res.PageInfo().TotalCount())
	})

	t.Run("unauthorized", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		r := &Resolver{RecipeService: rec}
		_, err := r.Recipes(context.Background(), struct {
			Page          int32
			PageSize      int32
			Search        *string
			CategoryIDs   *[]graphql.ID
			IsFavorite    *bool
			MealType      *string
			SearchMode    string
			Sort          *string
			SortDesc      *bool
			HouseholdOnly *bool
		}{Page: 1, PageSize: 10})
		require.ErrorContains(t, err, "unauthorized")
	})

	t.Run("service error", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		rec.EXPECT().SearchRecipes(gomock.Any(), gomock.Any()).Return(nil, errRecBoom)
		r := &Resolver{RecipeService: rec}
		_, err := r.Recipes(recCtx(), struct {
			Page          int32
			PageSize      int32
			Search        *string
			CategoryIDs   *[]graphql.ID
			IsFavorite    *bool
			MealType      *string
			SearchMode    string
			Sort          *string
			SortDesc      *bool
			HouseholdOnly *bool
		}{Page: 1, PageSize: 10})
		require.ErrorIs(t, err, errRecBoom)
	})

	t.Run("semantic mode embeds the query and ranks by distance", func(t *testing.T) {
		rec, inv, up := newRecMocks(t)
		ctrl := gomock.NewController(t)
		emb := mock.NewMockRecipeEmbedder(ctrl)
		emb.EXPECT().EmbedQuery(gomock.Any(), "cozy stew").Return("[0.1,0.2]", nil)
		rec.EXPECT().SearchRecipesSemantic(gomock.Any(), gomock.Cond(func(s recipe.SemanticSearch) bool {
			return s.QueryVector == "[0.1,0.2]" && s.Active && s.Limit == 10
		})).Return([]recipe.SemanticResult{
			{Recipe: recipe.Recipe{RecipeID: 7, Name: "Stew"}, Distance: 0.2},
		}, nil)
		rec.EXPECT().CountSearchRecipesSemantic(gomock.Any(), gomock.Any()).Return(int64(1), nil)
		rec.EXPECT().GetRecipesByIDs(gomock.Any(), []int64{7}).Return([]recipe.Recipe{{RecipeID: 7, Name: "Stew"}}, nil)
		rec.EXPECT().ListRecipeItemsByRecipes(gomock.Any(), []int64{7}).Return(nil, nil)
		rec.EXPECT().ListRecipeStepsByRecipes(gomock.Any(), []int64{7}).Return(nil, nil)
		rec.EXPECT().ListCategoriesForRecipes(gomock.Any(), []int64{7}).Return(nil, nil)
		up.EXPECT().ListFavoriteRecipeIDs(gomock.Any(), int64(11)).Return(nil, nil)
		up.EXPECT().ListRecipeFavorites(gomock.Any(), int64(11), []int64{7}).Return(nil, nil)
		rec.EXPECT().ListRecipeRatings(gomock.Any(), int64(11), []int64{7}).Return(nil, nil)
		rec.EXPECT().ListRatingSummaries(gomock.Any(), []int64{7}).Return(nil, nil)

		mode := "semantic"
		q := "cozy stew"
		r := &Resolver{RecipeService: rec, InventoryService: inv, UserPrefsService: up, RecipeEmbedder: emb}
		res, err := r.Recipes(recCtx(), struct {
			Page          int32
			PageSize      int32
			Search        *string
			CategoryIDs   *[]graphql.ID
			IsFavorite    *bool
			MealType      *string
			SearchMode    string
			Sort          *string
			SortDesc      *bool
			HouseholdOnly *bool
		}{Page: 1, PageSize: 10, Search: &q, SearchMode: mode})
		require.NoError(t, err)
		require.Len(t, res.Items(), 1)
		assert.Equal(t, "Stew", res.Items()[0].Name())
		assert.Equal(t, int32(1), res.PageInfo().TotalCount())
	})

	t.Run("semantic mode without an embedder is unavailable", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		mode := "semantic"
		q := "cozy stew"
		r := &Resolver{RecipeService: rec}
		_, err := r.Recipes(recCtx(), struct {
			Page          int32
			PageSize      int32
			Search        *string
			CategoryIDs   *[]graphql.ID
			IsFavorite    *bool
			MealType      *string
			SearchMode    string
			Sort          *string
			SortDesc      *bool
			HouseholdOnly *bool
		}{Page: 1, PageSize: 10, Search: &q, SearchMode: mode})
		require.ErrorContains(t, err, "semantic search isn't available")
	})

	t.Run("semantic embed failure degrades to unavailable", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		ctrl := gomock.NewController(t)
		emb := mock.NewMockRecipeEmbedder(ctrl)
		emb.EXPECT().EmbedQuery(gomock.Any(), "soup").Return("", errRecBoom)
		mode := "semantic"
		q := "soup"
		r := &Resolver{RecipeService: rec, RecipeEmbedder: emb}
		_, err := r.Recipes(recCtx(), struct {
			Page          int32
			PageSize      int32
			Search        *string
			CategoryIDs   *[]graphql.ID
			IsFavorite    *bool
			MealType      *string
			SearchMode    string
			Sort          *string
			SortDesc      *bool
			HouseholdOnly *bool
		}{Page: 1, PageSize: 10, Search: &q, SearchMode: mode})
		require.ErrorContains(t, err, "semantic search isn't available")
	})

	t.Run("semantic mode with empty search falls back to keyword", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		ctrl := gomock.NewController(t)
		emb := mock.NewMockRecipeEmbedder(ctrl)
		// EmbedQuery must not be called — an empty query keyword-searches.
		rec.EXPECT().SearchRecipes(gomock.Any(), gomock.Any()).Return([]recipe.Recipe{}, nil)
		rec.EXPECT().CountSearchRecipes(gomock.Any(), gomock.Any()).Return(int64(0), nil)
		mode := "semantic"
		r := &Resolver{RecipeService: rec, RecipeEmbedder: emb}
		res, err := r.Recipes(recCtx(), struct {
			Page          int32
			PageSize      int32
			Search        *string
			CategoryIDs   *[]graphql.ID
			IsFavorite    *bool
			MealType      *string
			SearchMode    string
			Sort          *string
			SortDesc      *bool
			HouseholdOnly *bool
		}{Page: 1, PageSize: 10, SearchMode: mode})
		require.NoError(t, err)
		assert.Equal(t, int32(0), res.PageInfo().TotalCount())
	})
}

func TestResolver_SemanticSearchAvailable(t *testing.T) {
	ctrl := gomock.NewController(t)
	r := &Resolver{RecipeEmbedder: mock.NewMockRecipeEmbedder(ctrl)}
	ok, err := r.SemanticSearchAvailable(recCtx())
	require.NoError(t, err)
	assert.True(t, ok)

	r = &Resolver{}
	ok, err = r.SemanticSearchAvailable(recCtx())
	require.NoError(t, err)
	assert.False(t, ok)

	_, err = r.SemanticSearchAvailable(context.Background())
	require.Error(t, err)
}

func TestResolver_Recipe_CreateRecipe(t *testing.T) {
	t.Run("happy path with items and steps", func(t *testing.T) {
		rec, inv, _ := newRecMocks(t)
		expectedRecipe := recipe.Recipe{
			Name: "Soup", Description: "Tasty",
			Servings: recInt32Ptr(4), PrepTimeMinutes: recInt32Ptr(10), CookTimeMinutes: recInt32Ptr(20),
			IsActive: true,
		}
		expectedItems := []recipe.RecipeItem{
			{ItemID: ptrInt64(3), Quantity: 2, UnitID: 3, Notes: "diced", IsOptional: true},
		}
		expectedSteps := []recipe.RecipeStep{
			{StepNumber: 1, Instruction: "Boil"},
		}
		inv.EXPECT().GetUnitByName(gomock.Any(), "cups").Return(inventory.Unit{UnitID: 3, Name: "cup"}, nil)
		inv.EXPECT().ResolveItemIngredients(gomock.Any(), int64(11), []int64{3}).Return(map[int64]*int64{3: nil}, nil)
		rec.EXPECT().CreateRecipeWithChildren(gomock.Any(), gomock.Eq(expectedRecipe), gomock.Eq(expectedItems), gomock.Eq(expectedSteps), recTestEmail).
			Return(recipe.Recipe{RecipeID: 9, Name: "Soup", Servings: recInt32Ptr(4), IsActive: true}, nil)

		r := &Resolver{RecipeService: rec, InventoryService: inv}
		res, err := r.CreateRecipe(recCtx(), struct{ Input createRecipeInput }{
			Input: createRecipeInput{
				Name:            "Soup",
				Description:     recStrPtr("Tasty"),
				Servings:        recInt32Ptr(4),
				PrepTimeMinutes: recInt32Ptr(10),
				CookTimeMinutes: recInt32Ptr(20),
				Items: []recipeItemInput{
					{ItemID: gqlIDPtr("3"), Quantity: 2, Unit: "cups", Notes: recStrPtr("diced"), IsOptional: recBoolPtr(true)},
				},
				Steps: []recipeStepInput{
					{StepNumber: 1, Instruction: "Boil"},
				},
			},
		})
		require.NoError(t, err)
		assert.Equal(t, graphql.ID("9"), res.ID())
		assert.Equal(t, "Soup", res.Name())
	})

	t.Run("unauthorized", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		r := &Resolver{RecipeService: rec}
		_, err := r.CreateRecipe(context.Background(), struct{ Input createRecipeInput }{})
		require.ErrorContains(t, err, "unauthorized")
	})

	t.Run("member create is household-owned", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		// Members create only into their own household — the resolver
		// stamps HouseholdID from the caller, never from input. The
		// service defaults the row to private.
		rec.EXPECT().CreateRecipeWithChildren(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), recTestEmail).
			DoAndReturn(func(_ context.Context, arg recipe.Recipe, _ []recipe.RecipeItem, _ []recipe.RecipeStep, _ string) (recipe.Recipe, error) {
				require.NotNil(t, arg.HouseholdID)
				assert.Equal(t, int64(11), *arg.HouseholdID)
				arg.RecipeID = 9
				arg.Status = recipe.RecipeStatusPrivate
				return arg, nil
			})

		r := &Resolver{RecipeService: rec}
		res, err := r.CreateRecipe(recUserCtx(), struct{ Input createRecipeInput }{
			Input: createRecipeInput{Name: "Soup"},
		})
		require.NoError(t, err)
		assert.Equal(t, "private", res.Status())
		require.NotNil(t, res.HouseholdID())
	})

	t.Run("admin create stays public", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		rec.EXPECT().CreateRecipeWithChildren(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), recTestEmail).
			DoAndReturn(func(_ context.Context, arg recipe.Recipe, _ []recipe.RecipeItem, _ []recipe.RecipeStep, _ string) (recipe.Recipe, error) {
				assert.Nil(t, arg.HouseholdID)
				arg.RecipeID = 9
				return arg, nil
			})

		r := &Resolver{RecipeService: rec}
		_, err := r.CreateRecipe(recCtx(), struct{ Input createRecipeInput }{
			Input: createRecipeInput{Name: "Soup"},
		})
		require.NoError(t, err)
	})

	t.Run("invalid item id", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		r := &Resolver{RecipeService: rec}
		_, err := r.CreateRecipe(recCtx(), struct{ Input createRecipeInput }{
			Input: createRecipeInput{
				Name:  "Soup",
				Items: []recipeItemInput{{ItemID: gqlIDPtr("abc")}},
			},
		})
		require.Error(t, err)
	})

	t.Run("service error", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		rec.EXPECT().CreateRecipeWithChildren(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), recTestEmail).Return(recipe.Recipe{}, errRecBoom)
		r := &Resolver{RecipeService: rec}
		_, err := r.CreateRecipe(recCtx(), struct{ Input createRecipeInput }{
			Input: createRecipeInput{Name: "Soup"},
		})
		require.ErrorIs(t, err, errRecBoom)
	})
}

func recBoolPtr(b bool) *bool { return &b }

func gqlIDPtr(s string) *graphql.ID { id := graphql.ID(s); return &id }

func TestResolver_Recipe_RecommendedRecipes(t *testing.T) {
	t.Run("merges, dedupes, and sorts by score", func(t *testing.T) {
		rec, _, up := newRecMocks(t)
		mp := mock.NewMockMealPlanService(gomock.NewController(t))
		an := mock.NewMockAnalyticsService(gomock.NewController(t))
		an.EXPECT().ListRecipeRecommendations(gomock.Any(), int64(11), analytics.ReasonIngredientOverlap, int32(10)).
			Return([]analytics.Recommendation{
				{RecipeID: 7, Reason: analytics.ReasonIngredientOverlap, Score: 0.9},
			}, nil)
		rec.EXPECT().ListRatedAtLeast(gomock.Any(), int64(11), int16(ratingRecencyMinRating)).
			Return([]recipe.RecipeRating{
				{UserID: 11, RecipeID: 8, Rating: 5},
				{UserID: 11, RecipeID: 7, Rating: 4},
			}, nil)
		// 8 was never planned (score 1); 7 was last planned ~90 days ago
		// (score ~0.5, below its overlap 0.9).
		mp.EXPECT().LastPlannedDates(gomock.Any(), int64(11), gomock.Any()).
			Return(map[int64]time.Time{7: time.Now().AddDate(0, 0, -90)}, nil)
		an.EXPECT().HouseholdRecipeUsage(gomock.Any(), gomock.Any()).Return(map[int64]int64{}, nil)
		an.EXPECT().HouseholdRecipeVelocities(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)
		// Score order: 8 (1.0) before 7 (0.9); 7 keeps its overlap reason.
		rec.EXPECT().GetRecipesByIDs(gomock.Any(), []int64{8, 7}).Return([]recipe.Recipe{
			{RecipeID: 7, Name: "A"},
			{RecipeID: 8, Name: "B"},
		}, nil)
		rec.EXPECT().ListRecipeItemsByRecipes(gomock.Any(), []int64{8, 7}).Return(nil, nil)
		rec.EXPECT().ListRecipeStepsByRecipes(gomock.Any(), []int64{8, 7}).Return(nil, nil)
		rec.EXPECT().ListCategoriesForRecipes(gomock.Any(), []int64{8, 7}).Return(nil, nil)
		up.EXPECT().ListRecipeFavorites(gomock.Any(), int64(11), []int64{8, 7}).Return(nil, nil)
		rec.EXPECT().ListRecipeRatings(gomock.Any(), int64(11), []int64{8, 7}).Return(nil, nil)
		rec.EXPECT().ListRatingSummaries(gomock.Any(), []int64{8, 7}).Return(nil, nil)
		an.EXPECT().GetUserSelectionCounts(gomock.Any(), int64(11), analytics.EntityRecipe, []int64{8, 7}).Return(nil, nil)
		an.EXPECT().GetGlobalSelectionCounts(gomock.Any(), analytics.EntityRecipe, []int64{8, 7}).Return(nil, nil)

		r := &Resolver{RecipeService: rec, MealPlanService: mp, UserPrefsService: up, AnalyticsService: an}
		res, err := r.RecommendedRecipes(recCtx(), struct{ Limit int32 }{Limit: 10})
		require.NoError(t, err)
		require.Len(t, res, 2)
		assert.Equal(t, graphql.ID("8"), res[0].Recipe().ID())
		assert.Equal(t, analytics.ReasonRatingRecency, res[0].Reason())
		assert.InDelta(t, 1.0, res[0].Score(), 1e-9)
		assert.Equal(t, graphql.ID("7"), res[1].Recipe().ID())
		assert.Equal(t, analytics.ReasonIngredientOverlap, res[1].Reason())
		assert.InDelta(t, 0.9, res[1].Score(), 1e-9)
	})

	t.Run("recency wins when its score is higher", func(t *testing.T) {
		rec, _, up := newRecMocks(t)
		mp := mock.NewMockMealPlanService(gomock.NewController(t))
		an := mock.NewMockAnalyticsService(gomock.NewController(t))
		an.EXPECT().ListRecipeRecommendations(gomock.Any(), int64(11), gomock.Any(), int32(10)).
			Return([]analytics.Recommendation{
				{RecipeID: 7, Reason: analytics.ReasonIngredientOverlap, Score: 0.4},
			}, nil)
		rec.EXPECT().ListRatedAtLeast(gomock.Any(), int64(11), int16(ratingRecencyMinRating)).
			Return([]recipe.RecipeRating{{UserID: 11, RecipeID: 7, Rating: 5}}, nil)
		// Last planned ~90 days ago: recency score ~0.5 beats overlap 0.4.
		mp.EXPECT().LastPlannedDates(gomock.Any(), int64(11), gomock.Any()).
			Return(map[int64]time.Time{7: time.Now().AddDate(0, 0, -90)}, nil)
		an.EXPECT().HouseholdRecipeUsage(gomock.Any(), gomock.Any()).Return(map[int64]int64{}, nil)
		an.EXPECT().HouseholdRecipeVelocities(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)
		rec.EXPECT().GetRecipesByIDs(gomock.Any(), []int64{7}).Return([]recipe.Recipe{{RecipeID: 7, Name: "A"}}, nil)
		rec.EXPECT().ListRecipeItemsByRecipes(gomock.Any(), []int64{7}).Return(nil, nil)
		rec.EXPECT().ListRecipeStepsByRecipes(gomock.Any(), []int64{7}).Return(nil, nil)
		rec.EXPECT().ListCategoriesForRecipes(gomock.Any(), []int64{7}).Return(nil, nil)
		up.EXPECT().ListRecipeFavorites(gomock.Any(), int64(11), []int64{7}).Return(nil, nil)
		rec.EXPECT().ListRecipeRatings(gomock.Any(), int64(11), []int64{7}).Return(nil, nil)
		rec.EXPECT().ListRatingSummaries(gomock.Any(), []int64{7}).Return(nil, nil)
		an.EXPECT().GetUserSelectionCounts(gomock.Any(), int64(11), analytics.EntityRecipe, []int64{7}).Return(nil, nil)
		an.EXPECT().GetGlobalSelectionCounts(gomock.Any(), analytics.EntityRecipe, []int64{7}).Return(nil, nil)

		r := &Resolver{RecipeService: rec, MealPlanService: mp, UserPrefsService: up, AnalyticsService: an}
		res, err := r.RecommendedRecipes(recCtx(), struct{ Limit int32 }{Limit: 10})
		require.NoError(t, err)
		require.Len(t, res, 1)
		assert.Equal(t, analytics.ReasonRatingRecency, res[0].Reason())
		assert.InDelta(t, 0.5, res[0].Score(), 0.01)
	})

	t.Run("empty when nothing suggests", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		mp := mock.NewMockMealPlanService(gomock.NewController(t))
		an := mock.NewMockAnalyticsService(gomock.NewController(t))
		an.EXPECT().ListRecipeRecommendations(gomock.Any(), int64(11), gomock.Any(), int32(10)).Return(nil, nil)
		rec.EXPECT().ListRatedAtLeast(gomock.Any(), int64(11), int16(ratingRecencyMinRating)).Return(nil, nil)
		mp.EXPECT().LastPlannedDates(gomock.Any(), int64(11), gomock.Any()).Return(map[int64]time.Time{}, nil)
		an.EXPECT().HouseholdRecipeUsage(gomock.Any(), gomock.Any()).Return(map[int64]int64{}, nil)
		an.EXPECT().HouseholdRecipeVelocities(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)

		r := &Resolver{RecipeService: rec, MealPlanService: mp, AnalyticsService: an}
		res, err := r.RecommendedRecipes(recCtx(), struct{ Limit int32 }{Limit: 10})
		require.NoError(t, err)
		assert.Empty(t, res)
	})

	t.Run("unauthorized", func(t *testing.T) {
		r := &Resolver{}
		_, err := r.RecommendedRecipes(context.Background(), struct{ Limit int32 }{Limit: 10})
		require.ErrorContains(t, err, "unauthorized")
	})

	// Analytics is optional: with no AnalyticsService configured the
	// analytics-backed sources drop out and rating recency alone still
	// produces recommendations — no panic, no error.
	t.Run("nil analytics falls back to recency", func(t *testing.T) {
		rec, _, up := newRecMocks(t)
		mp := mock.NewMockMealPlanService(gomock.NewController(t))
		rec.EXPECT().ListRatedAtLeast(gomock.Any(), int64(11), int16(ratingRecencyMinRating)).
			Return([]recipe.RecipeRating{{UserID: 11, RecipeID: 7, Rating: 5}}, nil)
		mp.EXPECT().LastPlannedDates(gomock.Any(), int64(11), gomock.Any()).
			Return(map[int64]time.Time{}, nil)
		rec.EXPECT().GetRecipesByIDs(gomock.Any(), []int64{7}).Return([]recipe.Recipe{{RecipeID: 7, Name: "A"}}, nil)
		rec.EXPECT().ListRecipeItemsByRecipes(gomock.Any(), []int64{7}).Return(nil, nil)
		rec.EXPECT().ListRecipeStepsByRecipes(gomock.Any(), []int64{7}).Return(nil, nil)
		rec.EXPECT().ListCategoriesForRecipes(gomock.Any(), []int64{7}).Return(nil, nil)
		up.EXPECT().ListRecipeFavorites(gomock.Any(), int64(11), []int64{7}).Return(nil, nil)
		rec.EXPECT().ListRecipeRatings(gomock.Any(), int64(11), []int64{7}).Return(nil, nil)
		rec.EXPECT().ListRatingSummaries(gomock.Any(), []int64{7}).Return(nil, nil)

		r := &Resolver{RecipeService: rec, MealPlanService: mp, UserPrefsService: up} // no AnalyticsService
		res, err := r.RecommendedRecipes(recCtx(), struct{ Limit int32 }{Limit: 10})
		require.NoError(t, err)
		require.Len(t, res, 1)
		assert.Equal(t, graphql.ID("7"), res[0].Recipe().ID())
		assert.Equal(t, analytics.ReasonRatingRecency, res[0].Reason())
	})

	t.Run("overlap error propagates", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		an := mock.NewMockAnalyticsService(gomock.NewController(t))
		an.EXPECT().ListRecipeRecommendations(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errRecBoom)

		r := &Resolver{RecipeService: rec, AnalyticsService: an}
		_, err := r.RecommendedRecipes(recCtx(), struct{ Limit int32 }{Limit: 10})
		require.ErrorIs(t, err, errRecBoom)
	})

	t.Run("recency error propagates", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		an := mock.NewMockAnalyticsService(gomock.NewController(t))
		an.EXPECT().ListRecipeRecommendations(gomock.Any(), int64(11), gomock.Any(), int32(10)).Return(nil, nil)
		rec.EXPECT().ListRatedAtLeast(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errRecBoom)

		r := &Resolver{RecipeService: rec, AnalyticsService: an}
		_, err := r.RecommendedRecipes(recCtx(), struct{ Limit int32 }{Limit: 10})
		require.ErrorIs(t, err, errRecBoom)
	})
}

func TestResolver_Recipe_RateRecipe(t *testing.T) {
	t.Run("happy path returns recipe with rating fields", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		rec.EXPECT().SetRating(gomock.Any(), int64(11), int64(9), int16(5), recTestEmail).
			Return(recipe.RecipeRating{UserID: 11, RecipeID: 9, Rating: 5}, nil)
		rec.EXPECT().GetRecipeByID(gomock.Any(), int64(9)).
			Return(recipe.Recipe{RecipeID: 9, Name: "Soup", IsActive: true}, nil)
		// loadRecipeChildren now populates the response's children (LEN-71):
		// recipe rows, deltas, and ratings all batch-load.
		rec.EXPECT().GetRecipesByIDs(gomock.Any(), []int64{9}).
			Return([]recipe.Recipe{{RecipeID: 9, Name: "Soup", IsActive: true}}, nil)
		rec.EXPECT().ListRecipeItemsByRecipes(gomock.Any(), []int64{9}).Return(nil, nil)
		rec.EXPECT().ListRecipeStepsByRecipes(gomock.Any(), []int64{9}).Return(nil, nil)
		rec.EXPECT().ListCategoriesForRecipes(gomock.Any(), []int64{9}).Return(nil, nil)
		rec.EXPECT().ListRecipeRatings(gomock.Any(), int64(11), []int64{9}).
			Return([]recipe.RecipeRating{{UserID: 11, RecipeID: 9, Rating: 5}}, nil)
		rec.EXPECT().ListRatingSummaries(gomock.Any(), []int64{9}).
			Return([]recipe.RatingSummary{{RecipeID: 9, AverageRating: 4.5, RatingCount: 2}}, nil)

		r := &Resolver{RecipeService: rec}
		res, err := r.RateRecipe(recCtx(), struct {
			RecipeID graphql.ID
			Rating   int32
		}{RecipeID: "9", Rating: 5})
		require.NoError(t, err)
		assert.Equal(t, graphql.ID("9"), res.ID())

		ctx := recCtx()
		mine, err := res.MyRating(ctx)
		require.NoError(t, err)
		require.NotNil(t, mine)
		assert.Equal(t, int32(5), *mine)

		avg, err := res.AverageRating(ctx)
		require.NoError(t, err)
		require.NotNil(t, avg)
		assert.InDelta(t, 4.5, *avg, 1e-9)

		count, err := res.RatingCount(ctx)
		require.NoError(t, err)
		assert.Equal(t, int32(2), count)
	})

	t.Run("unauthorized", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		r := &Resolver{RecipeService: rec}
		_, err := r.RateRecipe(context.Background(), struct {
			RecipeID graphql.ID
			Rating   int32
		}{RecipeID: "9", Rating: 5})
		require.ErrorContains(t, err, "unauthorized")
	})

	t.Run("invalid id", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		r := &Resolver{RecipeService: rec}
		_, err := r.RateRecipe(recCtx(), struct {
			RecipeID graphql.ID
			Rating   int32
		}{RecipeID: "abc", Rating: 5})
		require.Error(t, err)
	})

	t.Run("out-of-range rating rejected before service call", func(t *testing.T) {
		for _, rating := range []int32{0, 6, -1, 65537} {
			rec, _, _ := newRecMocks(t)
			r := &Resolver{RecipeService: rec}
			_, err := r.RateRecipe(recCtx(), struct {
				RecipeID graphql.ID
				Rating   int32
			}{RecipeID: "9", Rating: rating})
			require.ErrorContains(t, err, "rating must be between 1 and 5")
		}
	})
}

func TestResolver_Recipe_ClearRecipeRating(t *testing.T) {
	t.Run("clears the caller's rating", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		rec.EXPECT().ClearRating(gomock.Any(), int64(11), int64(9)).Return(nil)

		r := &Resolver{RecipeService: rec}
		ok, err := r.ClearRecipeRating(recCtx(), struct {
			RecipeID graphql.ID
		}{RecipeID: "9"})
		require.NoError(t, err)
		assert.True(t, ok)
	})

	t.Run("unauthorized", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		r := &Resolver{RecipeService: rec}
		_, err := r.ClearRecipeRating(context.Background(), struct {
			RecipeID graphql.ID
		}{RecipeID: "9"})
		require.ErrorContains(t, err, "unauthorized")
	})

	t.Run("invalid id", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		r := &Resolver{RecipeService: rec}
		_, err := r.ClearRecipeRating(recCtx(), struct {
			RecipeID graphql.ID
		}{RecipeID: "abc"})
		require.Error(t, err)
	})

	t.Run("service error propagates", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		rec.EXPECT().ClearRating(gomock.Any(), int64(11), int64(9)).Return(errRecBoom)

		r := &Resolver{RecipeService: rec}
		_, err := r.ClearRecipeRating(recCtx(), struct {
			RecipeID graphql.ID
		}{RecipeID: "9"})
		require.ErrorIs(t, err, errRecBoom)
	})
}

func TestResolver_Recipe_RatingFields(t *testing.T) {
	t.Run("batch-loaded via recipeChildren", func(t *testing.T) {
		rec, _, up := newRecMocks(t)
		rec.EXPECT().SearchRecipes(gomock.Any(), gomock.Any()).
			Return([]recipe.Recipe{{RecipeID: 1, Name: "A", IsActive: true}}, nil)
		rec.EXPECT().CountSearchRecipes(gomock.Any(), gomock.Any()).Return(int64(1), nil)
		rec.EXPECT().GetRecipesByIDs(gomock.Any(), []int64{1}).
			Return([]recipe.Recipe{{RecipeID: 1, Name: "A", IsActive: true}}, nil)
		rec.EXPECT().ListRecipeItemsByRecipes(gomock.Any(), []int64{1}).Return(nil, nil)
		rec.EXPECT().ListRecipeStepsByRecipes(gomock.Any(), []int64{1}).Return(nil, nil)
		rec.EXPECT().ListCategoriesForRecipes(gomock.Any(), []int64{1}).Return(nil, nil)
		up.EXPECT().ListFavoriteRecipeIDs(gomock.Any(), int64(11)).Return(nil, nil)
		up.EXPECT().ListRecipeFavorites(gomock.Any(), int64(11), []int64{1}).Return(nil, nil)
		rec.EXPECT().ListRecipeRatings(gomock.Any(), int64(11), []int64{1}).
			Return([]recipe.RecipeRating{{UserID: 11, RecipeID: 1, Rating: 3}}, nil)
		rec.EXPECT().ListRatingSummaries(gomock.Any(), []int64{1}).
			Return([]recipe.RatingSummary{{RecipeID: 1, AverageRating: 3, RatingCount: 1}}, nil)

		r := &Resolver{RecipeService: rec, UserPrefsService: up}
		res, err := r.Recipes(recCtx(), struct {
			Page          int32
			PageSize      int32
			Search        *string
			CategoryIDs   *[]graphql.ID
			IsFavorite    *bool
			MealType      *string
			SearchMode    string
			Sort          *string
			SortDesc      *bool
			HouseholdOnly *bool
		}{Page: 1, PageSize: 25})
		require.NoError(t, err)
		items := res.Items()
		require.Len(t, items, 1)

		ctx := recCtx()
		mine, err := items[0].MyRating(ctx)
		require.NoError(t, err)
		require.NotNil(t, mine)
		assert.Equal(t, int32(3), *mine)
		count, err := items[0].RatingCount(ctx)
		require.NoError(t, err)
		assert.Equal(t, int32(1), count)
	})

	t.Run("lazy fallback when rc is nil", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		res := &recipeResolver{rec: rec, user: currentuser.User{UserID: 11}, recipe: recipe.Recipe{RecipeID: 9}}
		rec.EXPECT().GetUserRating(gomock.Any(), int64(11), int64(9)).
			Return(recipe.RecipeRating{UserID: 11, RecipeID: 9, Rating: 2}, nil)
		rec.EXPECT().ListRatingSummaries(gomock.Any(), []int64{9}).
			Return([]recipe.RatingSummary{{RecipeID: 9, AverageRating: 2, RatingCount: 1}}, nil)

		ctx := recCtx()
		mine, err := res.MyRating(ctx)
		require.NoError(t, err)
		require.NotNil(t, mine)
		assert.Equal(t, int32(2), *mine)
		count, err := res.RatingCount(ctx)
		require.NoError(t, err)
		assert.Equal(t, int32(1), count)
	})

	t.Run("no ratings returns nulls and zero count", func(t *testing.T) {
		res := &recipeResolver{
			recipe: recipe.Recipe{RecipeID: 9},
			rc: &recipeChildren{
				myRatings: make(map[int64]int16),
				summaries: make(map[int64]recipe.RatingSummary),
			},
		}
		ctx := recCtx()
		mine, err := res.MyRating(ctx)
		require.NoError(t, err)
		assert.Nil(t, mine)
		avg, err := res.AverageRating(ctx)
		require.NoError(t, err)
		assert.Nil(t, avg)
		count, err := res.RatingCount(ctx)
		require.NoError(t, err)
		assert.Equal(t, int32(0), count)
	})
}

func TestResolver_Recipe_UpdateRecipe(t *testing.T) {
	type args = struct {
		ID    graphql.ID
		Input createRecipeInput
	}

	t.Run("happy path replaces items and steps", func(t *testing.T) {
		rec, inv, _ := newRecMocks(t)
		rec.EXPECT().GetRecipeByID(gomock.Any(), int64(9)).
			Return(recipe.Recipe{RecipeID: 9, Name: "Old", Description: "D", Servings: recInt32Ptr(2), IsActive: true}, nil)

		expectedRecipe := recipe.Recipe{
			Name: "New", Description: "D", Servings: recInt32Ptr(6), IsActive: true,
		}
		expectedItems := []recipe.RecipeItem{
			{ItemID: ptrInt64(3), Quantity: 1, UnitID: 3},
		}
		expectedSteps := []recipe.RecipeStep{
			{StepNumber: 1, Instruction: "Stir"},
		}
		inv.EXPECT().GetUnitByName(gomock.Any(), "cup").Return(inventory.Unit{UnitID: 3, Name: "cup"}, nil)
		inv.EXPECT().ResolveItemIngredients(gomock.Any(), int64(11), []int64{3}).Return(map[int64]*int64{3: nil}, nil)
		rec.EXPECT().UpdateRecipeWithChildren(gomock.Any(), int64(9), gomock.Eq(expectedRecipe), gomock.Eq(expectedItems), gomock.Eq(expectedSteps), recTestEmail).Return(nil)
		rec.EXPECT().GetRecipeByID(gomock.Any(), int64(9)).
			Return(recipe.Recipe{RecipeID: 9, Name: "New", Servings: recInt32Ptr(6), IsActive: true}, nil)

		r := &Resolver{RecipeService: rec, InventoryService: inv}
		res, err := r.UpdateRecipe(recCtx(), args{
			ID: "9",
			Input: createRecipeInput{
				Name:     "New",
				Servings: recInt32Ptr(6),
				Items:    []recipeItemInput{{ItemID: gqlIDPtr("3"), Quantity: 1, Unit: "cup"}},
				Steps:    []recipeStepInput{{StepNumber: 1, Instruction: "Stir"}},
			},
		})
		require.NoError(t, err)
		assert.Equal(t, "New", res.Name())
		require.NotNil(t, res.Servings())
		assert.Equal(t, int32(6), *res.Servings())
	})

	t.Run("unauthorized", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		r := &Resolver{RecipeService: rec}
		_, err := r.UpdateRecipe(context.Background(), args{ID: "9"})
		require.ErrorContains(t, err, "unauthorized")
	})

	t.Run("invalid id", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		r := &Resolver{RecipeService: rec}
		_, err := r.UpdateRecipe(recCtx(), args{ID: "abc"})
		require.Error(t, err)
	})

	t.Run("service error", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		rec.EXPECT().GetRecipeByID(gomock.Any(), int64(9)).Return(recipe.Recipe{}, errRecBoom)
		r := &Resolver{RecipeService: rec}
		_, err := r.UpdateRecipe(recCtx(), args{ID: "9"})
		require.ErrorIs(t, err, errRecBoom)
	})
}

func TestResolver_Recipe_DeleteRecipe(t *testing.T) {
	t.Run("happy path", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		rec.EXPECT().DeleteRecipe(gomock.Any(), int64(9)).Return(nil)
		r := &Resolver{RecipeService: rec}
		ok, err := r.DeleteRecipe(recCtx(), struct{ ID graphql.ID }{ID: "9"})
		require.NoError(t, err)
		assert.True(t, ok)
	})

	t.Run("unauthorized", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		r := &Resolver{RecipeService: rec}
		_, err := r.DeleteRecipe(context.Background(), struct{ ID graphql.ID }{ID: "9"})
		require.ErrorContains(t, err, "unauthorized")
	})

	t.Run("invalid id", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		r := &Resolver{RecipeService: rec}
		_, err := r.DeleteRecipe(recCtx(), struct{ ID graphql.ID }{ID: "abc"})
		require.Error(t, err)
	})

	t.Run("service error", func(t *testing.T) {
		rec, _, _ := newRecMocks(t)
		rec.EXPECT().DeleteRecipe(gomock.Any(), int64(9)).Return(errRecBoom)
		r := &Resolver{RecipeService: rec}
		ok, err := r.DeleteRecipe(recCtx(), struct{ ID graphql.ID }{ID: "9"})
		require.ErrorIs(t, err, errRecBoom)
		assert.False(t, ok)
	})
}

// TestResolver_Recipe_HouseholdVisibility is the LEN-253 resolver-level
// regression test: a household-private recipe is invisible to members of
// any other household — indistinguishable from a nonexistent id — while
// the owning household reads it normally.
func TestResolver_Recipe_HouseholdVisibility(t *testing.T) {
	owned := int64(77)
	privateRecipe := recipe.Recipe{
		RecipeID: 9, Name: "Family Soup", IsActive: true,
		HouseholdID: &owned, Status: "private",
	}

	t.Run("foreign household gets not-found", func(t *testing.T) {
		rec, inv, up := newRecMocks(t)
		rec.EXPECT().GetRecipeByID(gomock.Any(), int64(9)).Return(privateRecipe, nil)

		r := &Resolver{RecipeService: rec, InventoryService: inv, UserPrefsService: up}
		// Caller is in household 42 — not 77.
		_, err := r.Recipe(testutil.WithHousehold(context.Background(), 11, 42, recTestEmail), struct{ ID graphql.ID }{ID: "9"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "recipe not found")
	})

	t.Run("owning household reads normally", func(t *testing.T) {
		rec, inv, up := newRecMocks(t)
		rec.EXPECT().GetRecipeByID(gomock.Any(), int64(9)).Return(privateRecipe, nil)
		rec.EXPECT().GetRecipesByIDs(gomock.Any(), []int64{9}).Return([]recipe.Recipe{
			{RecipeID: 9, Name: "Family Soup", HouseholdID: &owned, Status: "private"},
		}, nil)
		rec.EXPECT().ListRecipeItemsByRecipes(gomock.Any(), []int64{9}).Return(nil, nil)
		rec.EXPECT().ListRecipeStepsByRecipes(gomock.Any(), []int64{9}).Return(nil, nil)
		rec.EXPECT().ListCategoriesForRecipes(gomock.Any(), []int64{9}).Return(nil, nil)
		up.EXPECT().ListRecipeFavorites(gomock.Any(), int64(11), []int64{9}).Return(nil, nil)
		rec.EXPECT().ListRecipeRatings(gomock.Any(), int64(11), []int64{9}).Return(nil, nil)
		rec.EXPECT().ListRatingSummaries(gomock.Any(), []int64{9}).Return(nil, nil)

		r := &Resolver{RecipeService: rec, InventoryService: inv, UserPrefsService: up}
		// Caller belongs to household 77 — the owner.
		res, err := r.Recipe(testutil.WithHousehold(context.Background(), 11, 77, recTestEmail), struct{ ID graphql.ID }{ID: "9"})
		require.NoError(t, err)
		require.NotNil(t, res)
		assert.Equal(t, "private", res.Status())
		require.NotNil(t, res.HouseholdID())
		assert.Equal(t, graphql.ID("77"), *res.HouseholdID())
		assert.False(t, res.SubmittedByMe())
	})

	t.Run("public recipe visible regardless of household", func(t *testing.T) {
		rec, inv, up := newRecMocks(t)
		rec.EXPECT().GetRecipeByID(gomock.Any(), int64(9)).Return(recipe.Recipe{
			RecipeID: 9, Name: "Soup", IsActive: true, Status: "approved",
		}, nil)
		rec.EXPECT().GetRecipesByIDs(gomock.Any(), []int64{9}).Return([]recipe.Recipe{
			{RecipeID: 9, Name: "Soup"},
		}, nil)
		rec.EXPECT().ListRecipeItemsByRecipes(gomock.Any(), []int64{9}).Return(nil, nil)
		rec.EXPECT().ListRecipeStepsByRecipes(gomock.Any(), []int64{9}).Return(nil, nil)
		rec.EXPECT().ListCategoriesForRecipes(gomock.Any(), []int64{9}).Return(nil, nil)
		up.EXPECT().ListRecipeFavorites(gomock.Any(), int64(11), []int64{9}).Return(nil, nil)
		rec.EXPECT().ListRecipeRatings(gomock.Any(), int64(11), []int64{9}).Return(nil, nil)
		rec.EXPECT().ListRatingSummaries(gomock.Any(), []int64{9}).Return(nil, nil)

		r := &Resolver{RecipeService: rec, InventoryService: inv, UserPrefsService: up}
		res, err := r.Recipe(testutil.WithHousehold(context.Background(), 11, 42, recTestEmail), struct{ ID graphql.ID }{ID: "9"})
		require.NoError(t, err)
		assert.Nil(t, res.HouseholdID())
		assert.Equal(t, "approved", res.Status())
	})
}
