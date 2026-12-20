package recipe

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/JRAdams472/LENA2/internal/inventory"
	"github.com/JRAdams472/LENA2/internal/mealplan"
	"github.com/JRAdams472/LENA2/internal/platform/llm"
	"github.com/JRAdams472/LENA2/internal/recipe/sqlc"
	"github.com/JRAdams472/LENA2/internal/testutil"
)

const itBy = "integration-test"

// itUnitID returns the id of a seeded unit by name or abbreviation.
func itUnitID(t *testing.T, ctx context.Context, invSvc *inventory.Service, name string) int64 {
	t.Helper()
	u, err := invSvc.GetUnitByName(ctx, name)
	require.NoError(t, err, "unit %q should be seeded by migration 0012", name)
	return u.UnitID
}

func TestIntegrationRecipeCRUD(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	svc := NewService(pool)

	active, err := svc.CreateRecipe(ctx, Recipe{
		Name:            "IT Recipe Active",
		Description:     "test recipe",
		Servings:        i32(4),
		PrepTimeMinutes: i32(10),
		CookTimeMinutes: i32(20),
		IsActive:        true,
	}, itBy)
	require.NoError(t, err)
	require.NotZero(t, active.RecipeID)
	assert.Equal(t, "IT Recipe Active", active.Name)
	require.NotNil(t, active.Servings)
	assert.Equal(t, int32(4), *active.Servings)
	assert.True(t, active.IsActive)

	inactive, err := svc.CreateRecipe(ctx, Recipe{
		Name:     "IT Recipe Inactive",
		IsActive: false,
	}, itBy)
	require.NoError(t, err)

	got, err := svc.GetRecipeByID(ctx, active.RecipeID)
	require.NoError(t, err)
	assert.Equal(t, "IT Recipe Active", got.Name)
	assert.Equal(t, "test recipe", got.Description)
	require.NotNil(t, got.PrepTimeMinutes)
	assert.Equal(t, int32(10), *got.PrepTimeMinutes)
	require.NotNil(t, got.CookTimeMinutes)
	assert.Equal(t, int32(20), *got.CookTimeMinutes)

	// Active/inactive list filtering.
	actives, err := svc.ListRecipes(ctx, 0, true, 100, 0, false)
	require.NoError(t, err)
	var activeFound, inactiveInActive bool
	for _, r := range actives {
		if r.RecipeID == active.RecipeID {
			activeFound = true
		}
		if r.RecipeID == inactive.RecipeID {
			inactiveInActive = true
		}
	}
	assert.True(t, activeFound)
	assert.False(t, inactiveInActive, "inactive recipe should not appear in active list")

	inactives, err := svc.ListRecipes(ctx, 0, false, 100, 0, false)
	require.NoError(t, err)
	var inactiveFound bool
	for _, r := range inactives {
		if r.RecipeID == inactive.RecipeID {
			inactiveFound = true
		}
	}
	assert.True(t, inactiveFound)

	require.NoError(t, svc.UpdateRecipe(ctx, active.RecipeID, Recipe{
		Name:            "IT Recipe Updated",
		Description:     "updated",
		Servings:        i32(2),
		PrepTimeMinutes: i32(5),
		CookTimeMinutes: i32(15),
		IsActive:        false,
	}, itBy))
	got, err = svc.GetRecipeByID(ctx, active.RecipeID)
	require.NoError(t, err)
	assert.Equal(t, "IT Recipe Updated", got.Name)
	require.NotNil(t, got.Servings)
	assert.Equal(t, int32(2), *got.Servings)
	assert.False(t, got.IsActive)

	// Unique constraint on recipe name.
	_, err = svc.CreateRecipe(ctx, Recipe{Name: "IT Recipe Updated", IsActive: true}, itBy)
	assert.Error(t, err, "duplicate recipe name should violate unique constraint")

	require.NoError(t, svc.DeleteRecipe(ctx, inactive.RecipeID))
	_, err = svc.GetRecipeByID(ctx, inactive.RecipeID)
	assert.Error(t, err)
}

func TestIntegrationRecipeItemsAndSteps(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	svc := NewService(pool)

	// Create an inventory item for recipe_item FK.
	invSvc := inventory.NewService(pool)
	cat, err := invSvc.CreateCategory(ctx, "IT Recipe Category", "", false, itBy)
	require.NoError(t, err)
	item, err := invSvc.CreateItem(ctx, inventory.Item{
		Name:       "IT Recipe Item",
		CategoryID: cat.CategoryID,
		UnitID:     itUnitID(t, ctx, invSvc, "g"),
	}, itBy)
	require.NoError(t, err)

	rec, err := svc.CreateRecipe(ctx, Recipe{
		Name:     "IT Recipe Full",
		IsActive: true,
	}, itBy)
	require.NoError(t, err)

	// Recipe items.
	cupID := itUnitID(t, ctx, invSvc, "cup")
	require.NoError(t, svc.AddRecipeItem(ctx, RecipeItem{
		RecipeID:     rec.RecipeID,
		ItemID:       i64(item.ItemID),
		Quantity:     2.5,
		UnitID:       cupID,
		SectionName:  "filling",
		DisplayOrder: 1,
		Notes:        "chopped",
		IsOptional:   true,
	}))
	items, err := svc.ListRecipeItems(ctx, rec.RecipeID)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, item.ItemID, *items[0].ItemID)
	assert.NotZero(t, items[0].RecipeItemID)
	assert.InDelta(t, 2.5, items[0].Quantity, 0.0001)
	assert.Equal(t, cupID, items[0].UnitID)
	assert.Equal(t, "filling", items[0].SectionName)
	assert.Equal(t, int32(1), items[0].DisplayOrder)
	assert.Equal(t, "chopped", items[0].Notes)
	assert.True(t, items[0].IsOptional)

	// FK violation: recipe item referencing a non-existent inventory item.
	err = svc.AddRecipeItem(ctx, RecipeItem{
		RecipeID: rec.RecipeID,
		ItemID:   i64(99999999),
		Quantity: 1,
		UnitID:   itUnitID(t, ctx, invSvc, "g"),
	})
	assert.Error(t, err, "recipe item with non-existent item_id should fail")

	require.NoError(t, svc.RemoveRecipeItem(ctx, items[0].RecipeItemID))
	items, err = svc.ListRecipeItems(ctx, rec.RecipeID)
	require.NoError(t, err)
	assert.Empty(t, items)

	// Recipe steps: added out of order, listed in step_number order.
	step2, err := svc.AddRecipeStep(ctx, rec.RecipeID, 2, "second step", itBy)
	require.NoError(t, err)
	step1, err := svc.AddRecipeStep(ctx, rec.RecipeID, 1, "first step", itBy)
	require.NoError(t, err)
	assert.Equal(t, rec.RecipeID, step1.RecipeID)

	steps, err := svc.ListRecipeSteps(ctx, rec.RecipeID)
	require.NoError(t, err)
	require.Len(t, steps, 2)
	assert.Equal(t, int32(1), steps[0].StepNumber)
	assert.Equal(t, "first step", steps[0].Instruction)
	assert.Equal(t, int32(2), steps[1].StepNumber)

	// Unique constraint on (recipe_id, step_number).
	_, err = svc.AddRecipeStep(ctx, rec.RecipeID, 1, "dup step", itBy)
	assert.Error(t, err, "duplicate step number should violate unique constraint")

	require.NoError(t, svc.UpdateRecipeStep(ctx, step2.StepID, 3, "renumbered step", itBy))
	steps, err = svc.ListRecipeSteps(ctx, rec.RecipeID)
	require.NoError(t, err)
	require.Len(t, steps, 2)
	assert.Equal(t, int32(3), steps[1].StepNumber)
	assert.Equal(t, "renumbered step", steps[1].Instruction)

	require.NoError(t, svc.DeleteRecipeStep(ctx, step1.StepID))
	steps, err = svc.ListRecipeSteps(ctx, rec.RecipeID)
	require.NoError(t, err)
	require.Len(t, steps, 1)
	assert.Equal(t, step2.StepID, steps[0].StepID)

	// DeleteRecipe cascades to remaining steps.
	require.NoError(t, svc.DeleteRecipe(ctx, rec.RecipeID))
	_, err = svc.GetRecipeByID(ctx, rec.RecipeID)
	assert.Error(t, err)
}

func TestIntegrationCreateRecipeWithChildrenRollback(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	svc := NewService(pool)

	invSvc := inventory.NewService(pool)
	cat, err := invSvc.CreateCategory(ctx, "IT Children Category", "", false, itBy)
	require.NoError(t, err)
	item, err := invSvc.CreateItem(ctx, inventory.Item{
		Name:       "IT Children Item",
		CategoryID: cat.CategoryID,
		UnitID:     itUnitID(t, ctx, invSvc, "g"),
	}, itBy)
	require.NoError(t, err)
	cupID := itUnitID(t, ctx, invSvc, "cup")
	gID := itUnitID(t, ctx, invSvc, "g")

	t.Run("success creates recipe with item and step", func(t *testing.T) {
		rec, err := svc.CreateRecipeWithChildren(ctx, Recipe{
			Name:            "Children Recipe",
			Description:     "with children",
			Servings:        i32(4),
			PrepTimeMinutes: i32(10),
			CookTimeMinutes: i32(20),
			IsActive:        true,
		}, []RecipeItem{
			{ItemID: i64(item.ItemID), Quantity: 2.5, UnitID: cupID, Notes: "chopped", IsOptional: true},
		}, []RecipeStep{
			{StepNumber: 1, Instruction: "Mix"},
		}, itBy)
		require.NoError(t, err)
		require.NotZero(t, rec.RecipeID)

		items, err := svc.ListRecipeItems(ctx, rec.RecipeID)
		require.NoError(t, err)
		require.Len(t, items, 1)
		assert.Equal(t, item.ItemID, *items[0].ItemID)

		steps, err := svc.ListRecipeSteps(ctx, rec.RecipeID)
		require.NoError(t, err)
		require.Len(t, steps, 1)
		assert.Equal(t, "Mix", steps[0].Instruction)
	})

	t.Run("bad item id rolls back recipe creation", func(t *testing.T) {
		_, err := svc.CreateRecipeWithChildren(ctx, Recipe{
			Name:        "Bad Children Recipe",
			Description: "should not persist",
			IsActive:    true,
		}, []RecipeItem{
			{ItemID: i64(99999999), Quantity: 1, UnitID: gID},
		}, nil, itBy)
		require.Error(t, err)

		// Confirm no recipe was persisted: the unique name query should find none.
		lists, err := svc.ListRecipes(ctx, 0, true, 100, 0, false)
		require.NoError(t, err)
		for _, r := range lists {
			assert.NotEqual(t, "Bad Children Recipe", r.Name)
		}
	})
}

func TestIntegrationRecipeRatings(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	svc := NewService(pool)

	userA := testutil.MustUser(ctx, t, pool, "rating-a@example.com")
	userB := testutil.MustUser(ctx, t, pool, "rating-b@example.com")

	rec, err := svc.CreateRecipe(ctx, Recipe{Name: "IT Rated Recipe", IsActive: true}, itBy)
	require.NoError(t, err)

	// Unrated recipe: no user rating, no summary rows.
	_, err = svc.GetUserRating(ctx, userA, rec.RecipeID)
	assert.Error(t, err)
	summaries, err := svc.ListRatingSummaries(ctx, []int64{rec.RecipeID})
	require.NoError(t, err)
	assert.Empty(t, summaries)

	// Two users rate; aggregate reflects both.
	got, err := svc.SetRating(ctx, userA, rec.RecipeID, 5, itBy)
	require.NoError(t, err)
	assert.Equal(t, userA, got.UserID)
	assert.Equal(t, rec.RecipeID, got.RecipeID)
	assert.Equal(t, int16(5), got.Rating)

	_, err = svc.SetRating(ctx, userB, rec.RecipeID, 3, itBy)
	require.NoError(t, err)

	// Upsert: same user updates their rating instead of inserting a second row.
	_, err = svc.SetRating(ctx, userA, rec.RecipeID, 4, itBy)
	require.NoError(t, err)

	mine, err := svc.GetUserRating(ctx, userA, rec.RecipeID)
	require.NoError(t, err)
	assert.Equal(t, int16(4), mine.Rating)

	ratings, err := svc.ListRecipeRatings(ctx, userA, []int64{rec.RecipeID})
	require.NoError(t, err)
	require.Len(t, ratings, 1)
	assert.Equal(t, int16(4), ratings[0].Rating)

	summaries, err = svc.ListRatingSummaries(ctx, []int64{rec.RecipeID})
	require.NoError(t, err)
	require.Len(t, summaries, 1)
	assert.InDelta(t, 3.5, summaries[0].AverageRating, 1e-9)
	assert.Equal(t, int64(2), summaries[0].RatingCount)

	// Ratings are scoped per user.
	ratingsB, err := svc.ListRecipeRatings(ctx, userB, []int64{rec.RecipeID})
	require.NoError(t, err)
	require.Len(t, ratingsB, 1)
	assert.Equal(t, int16(3), ratingsB[0].Rating)

	// Out-of-range ratings are rejected before hitting the database.
	_, err = svc.SetRating(ctx, userA, rec.RecipeID, 0, itBy)
	assert.Error(t, err)
	_, err = svc.SetRating(ctx, userA, rec.RecipeID, 6, itBy)
	assert.Error(t, err)
}

func TestIntegrationRatingRecency(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	svc := NewService(pool)
	mpSvc := mealplan.NewService(pool)

	userA := testutil.MustUser(ctx, t, pool, "recency-a@example.com")
	userB := testutil.MustUser(ctx, t, pool, "recency-b@example.com")

	recent, err := svc.CreateRecipe(ctx, Recipe{Name: "IT Recency Recent", IsActive: true}, itBy)
	require.NoError(t, err)
	stale, err := svc.CreateRecipe(ctx, Recipe{Name: "IT Recency Stale", IsActive: true}, itBy)
	require.NoError(t, err)
	low, err := svc.CreateRecipe(ctx, Recipe{Name: "IT Recency Low", IsActive: true}, itBy)
	require.NoError(t, err)

	// Ratings above and below the suggestion threshold.
	_, err = svc.SetRating(ctx, userA, recent.RecipeID, 5, itBy)
	require.NoError(t, err)
	_, err = svc.SetRating(ctx, userA, stale.RecipeID, 4, itBy)
	require.NoError(t, err)
	_, err = svc.SetRating(ctx, userA, low.RecipeID, 2, itBy)
	require.NoError(t, err)
	_, err = svc.SetRating(ctx, userB, stale.RecipeID, 5, itBy)
	require.NoError(t, err)

	// userA planned `recent` this week; `stale` was never planned.
	plan, err := mpSvc.CreateMealPlan(ctx, mealplan.MealPlan{
		HouseholdID: userA, Name: "IT Recency Plan", WeekStartDate: time.Now(), IsActive: true,
	}, itBy)
	require.NoError(t, err)
	_, err = mpSvc.AddMealSlot(ctx, mealplan.MealSlot{
		MealPlanID: plan.MealPlanID, DayOfWeek: 1, MealType: "dinner", RecipeID: &recent.RecipeID,
	}, userA, itBy)
	require.NoError(t, err)

	// recipe owns the ratings read; mealplan owns last-planned dates. The
	// BFF combines them for the final recency score.
	rated, err := svc.ListRatedAtLeast(ctx, userA, 4)
	require.NoError(t, err)
	require.Len(t, rated, 2)
	ratedIDs := map[int64]bool{}
	for _, rr := range rated {
		ratedIDs[rr.RecipeID] = true
	}
	assert.True(t, ratedIDs[recent.RecipeID])
	assert.True(t, ratedIDs[stale.RecipeID])
	assert.False(t, ratedIDs[low.RecipeID], "ratings below the threshold are excluded")

	last, err := mpSvc.LastPlannedDates(ctx, userA, []int64{recent.RecipeID, stale.RecipeID, low.RecipeID})
	require.NoError(t, err)
	require.Contains(t, last, recent.RecipeID)
	assert.WithinDuration(t, time.Now(), last[recent.RecipeID], 7*24*time.Hour)
	assert.NotContains(t, last, stale.RecipeID, "never-planned recipes have no entry")

	// Ratings and last-planned dates are scoped per user: userB's plan
	// history is empty even though they rated `stale`.
	ratedB, err := svc.ListRatedAtLeast(ctx, userB, 4)
	require.NoError(t, err)
	require.Len(t, ratedB, 1)
	assert.Equal(t, stale.RecipeID, ratedB[0].RecipeID)
	lastB, err := mpSvc.LastPlannedDates(ctx, userB, []int64{stale.RecipeID})
	require.NoError(t, err)
	assert.Empty(t, lastB)
}

func TestIntegrationUpdateRecipeWithChildrenRollback(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	svc := NewService(pool)

	invSvc := inventory.NewService(pool)
	cat, err := invSvc.CreateCategory(ctx, "IT Update Children Category", "", false, itBy)
	require.NoError(t, err)
	item, err := invSvc.CreateItem(ctx, inventory.Item{
		Name:       "IT Update Children Item",
		CategoryID: cat.CategoryID,
		UnitID:     itUnitID(t, ctx, invSvc, "g"),
	}, itBy)
	require.NoError(t, err)
	cupID := itUnitID(t, ctx, invSvc, "cup")
	gID := itUnitID(t, ctx, invSvc, "g")

	rec, err := svc.CreateRecipe(ctx, Recipe{Name: "Update Children Recipe", IsActive: true}, itBy)
	require.NoError(t, err)
	require.NoError(t, svc.AddRecipeItem(ctx, RecipeItem{RecipeID: rec.RecipeID, ItemID: i64(item.ItemID), Quantity: 1, UnitID: cupID}))
	_, err = svc.AddRecipeStep(ctx, rec.RecipeID, 1, "First", itBy)
	require.NoError(t, err)

	// Updating with a non-existent item should fail and leave prior children intact.
	err = svc.UpdateRecipeWithChildren(ctx, rec.RecipeID, Recipe{Name: "Update Children Recipe", IsActive: true}, []RecipeItem{
		{ItemID: i64(99999999), Quantity: 1, UnitID: gID},
	}, []RecipeStep{{StepNumber: 2, Instruction: "Second"}}, itBy)
	require.Error(t, err)

	items, err := svc.ListRecipeItems(ctx, rec.RecipeID)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, item.ItemID, *items[0].ItemID)

	steps, err := svc.ListRecipeSteps(ctx, rec.RecipeID)
	require.NoError(t, err)
	require.Len(t, steps, 1)
	assert.Equal(t, "First", steps[0].Instruction)
}

// findCategory returns the seeded category ID by group and name.
func itCategoryID(t *testing.T, svc *Service, ctx context.Context, group, name string) int64 {
	t.Helper()
	groups, err := svc.ListCategoryGroups(ctx)
	require.NoError(t, err)
	for _, g := range groups {
		if g.Name != group {
			continue
		}
		cats, err := svc.ListCategoriesByGroup(ctx, g.CategoryGroupID)
		require.NoError(t, err)
		for _, c := range cats {
			if c.Name == name {
				return c.CategoryID
			}
		}
		t.Fatalf("category %q not seeded in group %q", name, group)
	}
	t.Fatalf("category group %q not seeded", group)
	return 0
}

func TestIntegrationRecipeCategories(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	svc := NewService(pool)

	// Seed taxonomy from migration 0035.
	groups, err := svc.ListCategoryGroups(ctx)
	require.NoError(t, err)
	require.Len(t, groups, 6)
	byName := make(map[string]CategoryGroup, len(groups))
	for _, g := range groups {
		byName[g.Name] = g
	}
	assert.True(t, byName["Cuisine"].Exclusive)
	assert.False(t, byName["Dish Type"].Exclusive)

	dinnerID := itCategoryID(t, svc, ctx, "Course", "Dinner")
	mexicanID := itCategoryID(t, svc, ctx, "Cuisine", "Mexican")
	italianID := itCategoryID(t, svc, ctx, "Cuisine", "Italian")
	beefID := itCategoryID(t, svc, ctx, "Main Ingredient", "Beef")
	soupID := itCategoryID(t, svc, ctx, "Dish Type", "Soup")
	casseroleID := itCategoryID(t, svc, ctx, "Dish Type", "Casserole")

	tacos, err := svc.CreateRecipe(ctx, Recipe{Name: "IT Tacos", IsActive: true}, itBy)
	require.NoError(t, err)
	spaghetti, err := svc.CreateRecipe(ctx, Recipe{Name: "IT Spaghetti", IsActive: true}, itBy)
	require.NoError(t, err)
	plain, err := svc.CreateRecipe(ctx, Recipe{Name: "IT Plain", IsActive: true}, itBy)
	require.NoError(t, err)

	// Assign across groups: Mexican + Beef + Dinner.
	require.NoError(t, svc.SetRecipeCategories(ctx, tacos.RecipeID,
		[]int64{mexicanID, beefID, dinnerID}, itBy))
	require.NoError(t, svc.SetRecipeCategories(ctx, spaghetti.RecipeID,
		[]int64{italianID, dinnerID}, itBy))

	// Round-trip via the batch preload.
	catsBy, err := svc.ListCategoriesForRecipes(ctx, []int64{tacos.RecipeID, spaghetti.RecipeID})
	require.NoError(t, err)
	require.Len(t, catsBy[tacos.RecipeID], 3)
	require.Len(t, catsBy[spaghetti.RecipeID], 2)
	assert.Equal(t, "Cuisine", catsBy[tacos.RecipeID][2].GroupName)

	// Exclusivity: two Cuisines on one recipe is rejected.
	err = svc.SetRecipeCategories(ctx, tacos.RecipeID, []int64{mexicanID, italianID}, itBy)
	require.Error(t, err)
	assert.ErrorContains(t, err, "Mexican")
	assert.ErrorContains(t, err, "Italian")

	// Non-exclusive groups allow multiples: Soup + Casserole is fine.
	require.NoError(t, svc.SetRecipeCategories(ctx, plain.RecipeID,
		[]int64{soupID, casseroleID}, itBy))

	// Faceted filter: Mexican AND Dinner -> tacos only.
	got, err := svc.SearchRecipes(ctx, RecipeSearch{
		Active: true, CategoryIDs: []int64{mexicanID, dinnerID}, Limit: 50,
	})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, tacos.RecipeID, got[0].RecipeID)

	// OR within a group: Mexican OR Italian + Dinner -> both.
	got, err = svc.SearchRecipes(ctx, RecipeSearch{
		Active: true, CategoryIDs: []int64{mexicanID, italianID, dinnerID}, Limit: 50,
	})
	require.NoError(t, err)
	require.Len(t, got, 2)

	// Count agrees with the list.
	n, err := svc.CountSearchRecipes(ctx, RecipeSearch{
		Active: true, CategoryIDs: []int64{dinnerID},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(2), n)

	// Name filter composes with category filter.
	got, err = svc.SearchRecipes(ctx, RecipeSearch{
		Active: true, Search: "tacos", CategoryIDs: []int64{dinnerID}, Limit: 50,
	})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, tacos.RecipeID, got[0].RecipeID)

	// Engagement ranking: used beats viewed beats searched beats rest.
	got, err = svc.SearchRecipes(ctx, RecipeSearch{
		Active: true, Limit: 50,
		UsedIDs: []int64{plain.RecipeID}, ViewedIDs: []int64{tacos.RecipeID},
		FavoriteIDs: []int64{spaghetti.RecipeID},
	})
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(got), 3)
	assert.Equal(t, spaghetti.RecipeID, got[0].RecipeID) // favorite first
	assert.Equal(t, plain.RecipeID, got[1].RecipeID)     // then used
	assert.Equal(t, tacos.RecipeID, got[2].RecipeID)     // then viewed

	// Clearing removes all assignments.
	require.NoError(t, svc.SetRecipeCategories(ctx, tacos.RecipeID, nil, itBy))
	catsBy, err = svc.ListCategoriesForRecipes(ctx, []int64{tacos.RecipeID})
	require.NoError(t, err)
	assert.Empty(t, catsBy[tacos.RecipeID])
}

func TestIntegrationRecipeSearchCourseBoost(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	svc := NewService(pool)

	dinnerID := itCategoryID(t, svc, ctx, "Course", "Dinner")
	breakfastID := itCategoryID(t, svc, ctx, "Course", "Breakfast")

	// Names chosen so alphabetical order differs from boost order.
	plain, err := svc.CreateRecipe(ctx, Recipe{Name: "IT Boost Aardvark", IsActive: true}, itBy)
	require.NoError(t, err)
	dinner, err := svc.CreateRecipe(ctx, Recipe{Name: "IT Boost Zucchini", IsActive: true}, itBy)
	require.NoError(t, err)
	breakfast, err := svc.CreateRecipe(ctx, Recipe{Name: "IT Boost Mango", IsActive: true}, itBy)
	require.NoError(t, err)
	require.NoError(t, svc.SetRecipeCategories(ctx, dinner.RecipeID, []int64{dinnerID}, itBy))
	require.NoError(t, svc.SetRecipeCategories(ctx, breakfast.RecipeID, []int64{breakfastID}, itBy))

	// No boost: plain alphabetical.
	got, err := svc.SearchRecipes(ctx, RecipeSearch{Active: true, Search: "IT Boost", Limit: 50})
	require.NoError(t, err)
	require.Len(t, got, 3)
	assert.Equal(t, plain.RecipeID, got[0].RecipeID)
	assert.Equal(t, breakfast.RecipeID, got[1].RecipeID)
	assert.Equal(t, dinner.RecipeID, got[2].RecipeID)

	// Dinner boost: dinner recipe jumps tier 1, rest stay alphabetical.
	got, err = svc.SearchRecipes(ctx, RecipeSearch{Active: true, Search: "IT Boost", Limit: 50, CourseBoostID: &dinnerID})
	require.NoError(t, err)
	require.Len(t, got, 3)
	assert.Equal(t, dinner.RecipeID, got[0].RecipeID)
	assert.Equal(t, plain.RecipeID, got[1].RecipeID)
	assert.Equal(t, breakfast.RecipeID, got[2].RecipeID)

	// Favorites still outrank the course boost (tier 0).
	got, err = svc.SearchRecipes(ctx, RecipeSearch{
		Active: true, Search: "IT Boost", Limit: 50,
		CourseBoostID: &dinnerID, FavoriteIDs: []int64{plain.RecipeID},
	})
	require.NoError(t, err)
	require.Len(t, got, 3)
	assert.Equal(t, plain.RecipeID, got[0].RecipeID)
	assert.Equal(t, dinner.RecipeID, got[1].RecipeID)
}

func TestIntegrationRecipeEmbedding(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	svc := NewService(pool)

	fresh, err := svc.CreateRecipe(ctx, Recipe{Name: "IT Embed Fresh", IsActive: true}, itBy)
	require.NoError(t, err)
	done, err := svc.CreateRecipe(ctx, Recipe{Name: "IT Embed Done", IsActive: true}, itBy)
	require.NoError(t, err)

	// A stored embedding marks the row done for this model.
	vec := make([]float32, llm.EmbedDims)
	vec[0] = 1
	require.NoError(t, svc.SetRecipeEmbedding(ctx, done.RecipeID, llm.VectorLiteral(vec), "test-model"))

	// r.* reads must round-trip a stored vector (pgx decodes to
	// pgvector.Vector before the Scanner fallback sees it).
	row, err := sqlc.New(pool).GetRecipeByID(ctx, done.RecipeID)
	require.NoError(t, err)
	require.True(t, row.Embedding.Valid)
	assert.Len(t, row.Embedding.V, llm.EmbedDims)
	assert.Equal(t, float32(1), row.Embedding.V[0])

	ids, err := svc.ListEmbeddingCandidates(ctx, "test-model", 100)
	require.NoError(t, err)
	assert.Contains(t, ids, fresh.RecipeID)
	assert.NotContains(t, ids, done.RecipeID)

	// A different model makes the row stale again.
	ids, err = svc.ListEmbeddingCandidates(ctx, "other-model", 100)
	require.NoError(t, err)
	assert.Contains(t, ids, done.RecipeID)

	// Clear returns the row to the candidate set.
	require.NoError(t, svc.ClearRecipeEmbedding(ctx, done.RecipeID))
	ids, err = svc.ListEmbeddingCandidates(ctx, "test-model", 100)
	require.NoError(t, err)
	assert.Contains(t, ids, done.RecipeID)
}

// unitVec returns a 768-dim vector with a 1 at dim i — cosine distance to
// another unit vector is 1 - dot, so dim choices make ordering exact.
func unitVec(i int) []float32 {
	v := make([]float32, llm.EmbedDims)
	v[i] = 1
	return v
}

func TestIntegrationSemanticSearch(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	svc := NewService(pool)

	near, err := svc.CreateRecipe(ctx, Recipe{Name: "IT Sem Near", IsActive: true}, itBy)
	require.NoError(t, err)
	mid, err := svc.CreateRecipe(ctx, Recipe{Name: "IT Sem Mid", IsActive: true}, itBy)
	require.NoError(t, err)
	far, err := svc.CreateRecipe(ctx, Recipe{Name: "IT Sem Far", IsActive: true}, itBy)
	require.NoError(t, err)
	unembedded, err := svc.CreateRecipe(ctx, Recipe{Name: "IT Sem None", IsActive: true}, itBy)
	require.NoError(t, err)

	// Orthogonal-ish vectors: near shares the query's dim, mid shares half
	// weight, far is fully orthogonal, unembedded never appears.
	require.NoError(t, svc.SetRecipeEmbedding(ctx, near.RecipeID, llm.VectorLiteral(unitVec(0)), "test-model"))
	midVec := unitVec(0)
	midVec[1] = 1 // cosine sim 0.5 → distance 0.5
	require.NoError(t, svc.SetRecipeEmbedding(ctx, mid.RecipeID, llm.VectorLiteral(midVec), "test-model"))
	require.NoError(t, svc.SetRecipeEmbedding(ctx, far.RecipeID, llm.VectorLiteral(unitVec(2)), "test-model"))

	arg := SemanticSearch{Active: true, QueryVector: llm.VectorLiteral(unitVec(0)), Limit: 100}
	hits, err := svc.SearchRecipesSemantic(ctx, arg)
	require.NoError(t, err)
	ids := make([]int64, 0, len(hits))
	for _, h := range hits {
		ids = append(ids, h.Recipe.RecipeID)
	}
	assert.Less(t, indexOf(ids, near.RecipeID), indexOf(ids, mid.RecipeID), "near before mid")
	assert.Less(t, indexOf(ids, mid.RecipeID), indexOf(ids, far.RecipeID), "mid before far")
	assert.NotContains(t, ids, unembedded.RecipeID, "unembedded rows are excluded")
	assert.InDelta(t, 0.0, hits[indexOf(ids, near.RecipeID)].Distance, 0.001)

	// The engagement bump can reorder equal-distance rows: far is a
	// favorite here, so it outranks mid despite the wider distance?
	// distance(far)=1.0 - 0.15 = 0.85 > distance(mid)=0.5 — mid still wins;
	// the boost is deliberately too small to swamp a strong match. But an
	// equal-distance favorite does win: give far the same vector as mid.
	require.NoError(t, svc.SetRecipeEmbedding(ctx, far.RecipeID, llm.VectorLiteral(midVec), "test-model"))
	arg.FavoriteIDs = []int64{far.RecipeID}
	hits, err = svc.SearchRecipesSemantic(ctx, arg)
	require.NoError(t, err)
	ids = ids[:0]
	for _, h := range hits {
		ids = append(ids, h.Recipe.RecipeID)
	}
	assert.Less(t, indexOf(ids, far.RecipeID), indexOf(ids, mid.RecipeID), "favorite wins on tie")

	// Filters still apply: excluding the favorite drops it entirely.
	arg.ExcludeIDs = []int64{far.RecipeID}
	hits, err = svc.SearchRecipesSemantic(ctx, arg)
	require.NoError(t, err)
	ids = ids[:0]
	for _, h := range hits {
		ids = append(ids, h.Recipe.RecipeID)
	}
	assert.NotContains(t, ids, far.RecipeID)
	assert.Contains(t, ids, near.RecipeID)

	// Count mirrors the filtered set without engagement args.
	total, err := svc.CountSearchRecipesSemantic(ctx, arg)
	require.NoError(t, err)
	require.Equal(t, int64(len(hits)), total)
}

func indexOf(ids []int64, id int64) int {
	for i, v := range ids {
		if v == id {
			return i
		}
	}
	return -1
}

func TestMain(m *testing.M) {
	os.Exit(testutil.SharedDBTestMain(m))
}

// TestIntegrationRecipeHouseholdVisibility is the LEN-253 regression test:
// private rows are visible to their owning household only — never to other
// households, never to household-less callers — in both the plain listing
// and the engagement-ranked search funnel. Public rows are unchanged.
func TestIntegrationRecipeHouseholdVisibility(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)
	svc := NewService(pool)

	householdA := testutil.MustHousehold(ctx, t, pool)
	householdB := testutil.MustHousehold(ctx, t, pool)

	// No service write-path creates private rows yet (P2) — insert directly.
	var privateID int64
	require.NoError(t, pool.QueryRow(ctx,
		`INSERT INTO recipe.recipe (name, description, is_active, created_by, household_id, status)
		 VALUES ('IT Private Soup', 'household A only', true, $1, $2, 'private')
		 RETURNING recipe_id`, itBy, householdA).Scan(&privateID))
	require.NotZero(t, privateID)

	public, err := svc.CreateRecipe(ctx, Recipe{
		Name: "IT Public Bread", IsActive: true,
	}, itBy)
	require.NoError(t, err)

	contains := func(recipes []Recipe, id int64) bool {
		for _, r := range recipes {
			if r.RecipeID == id {
				return true
			}
		}
		return false
	}

	t.Run("list visibility", func(t *testing.T) {
		// Owning household sees its private row alongside the public catalog.
		own, err := svc.ListRecipes(ctx, householdA, true, 500, 0, false)
		require.NoError(t, err)
		assert.True(t, contains(own, privateID), "owning household must see its private recipe")
		assert.True(t, contains(own, public.RecipeID))

		// Another household does not.
		foreign, err := svc.ListRecipes(ctx, householdB, true, 500, 0, false)
		require.NoError(t, err)
		assert.False(t, contains(foreign, privateID), "foreign household must not see the private recipe")
		assert.True(t, contains(foreign, public.RecipeID), "public rows unchanged for everyone")

		// Household-less callers see public only.
		anon, err := svc.ListRecipes(ctx, 0, true, 500, 0, false)
		require.NoError(t, err)
		assert.False(t, contains(anon, privateID))
		assert.True(t, contains(anon, public.RecipeID))
	})

	t.Run("search visibility", func(t *testing.T) {
		search := func(householdID int64) []Recipe {
			got, err := svc.SearchRecipes(ctx, RecipeSearch{
				Active:      true,
				HouseholdID: householdID,
				Search:      "IT ",
				Limit:       500,
			})
			require.NoError(t, err)
			return got
		}
		assert.True(t, contains(search(householdA), privateID), "owning household search must hit the private recipe")
		assert.False(t, contains(search(householdB), privateID), "foreign household search must not")
		assert.False(t, contains(search(0), privateID), "household-less search must not")

		// Counts agree with the pages.
		count := func(householdID int64) int64 {
			n, err := svc.CountSearchRecipes(ctx, RecipeSearch{
				Active:      true,
				HouseholdID: householdID,
				Search:      "IT ",
			})
			require.NoError(t, err)
			return n
		}
		assert.Equal(t, count(householdB)+1, count(householdA), "the owning household's count exceeds by exactly the one private row")
		assert.Equal(t, count(0), count(householdB))
	})

	t.Run("householdOnly narrows to own rows", func(t *testing.T) {
		// The filter excludes the public catalog — only the household's own
		// private rows remain (LEN-254 web "Household" switch).
		only, err := svc.ListRecipes(ctx, householdA, true, 500, 0, true)
		require.NoError(t, err)
		assert.True(t, contains(only, privateID))
		assert.False(t, contains(only, public.RecipeID), "householdOnly must exclude public rows")

		// The same flag threads the keyword search path.
		got, err := svc.SearchRecipes(ctx, RecipeSearch{
			Active:        true,
			HouseholdID:   householdA,
			HouseholdOnly: true,
			Search:        "IT ",
			Limit:         500,
		})
		require.NoError(t, err)
		assert.True(t, contains(got, privateID))
		assert.False(t, contains(got, public.RecipeID))

		// And the count agrees: exactly the one private row matches.
		n, err := svc.CountSearchRecipes(ctx, RecipeSearch{
			Active:        true,
			HouseholdID:   householdA,
			HouseholdOnly: true,
			Search:        "IT ",
		})
		require.NoError(t, err)
		assert.Equal(t, int64(1), n)

		// A foreign household's householdOnly listing is empty of A's rows.
		foreign, err := svc.ListRecipes(ctx, householdB, true, 500, 0, true)
		require.NoError(t, err)
		assert.False(t, contains(foreign, privateID))
	})

	t.Run("row shape", func(t *testing.T) {
		got, err := svc.GetRecipeByID(ctx, privateID)
		require.NoError(t, err)
		require.NotNil(t, got.HouseholdID)
		assert.Equal(t, householdA, *got.HouseholdID)
		assert.Equal(t, "private", got.Status)

		pub, err := svc.GetRecipeByID(ctx, public.RecipeID)
		require.NoError(t, err)
		assert.Nil(t, pub.HouseholdID)
		assert.Equal(t, "approved", pub.Status)
	})

	t.Run("name uniqueness is per scope", func(t *testing.T) {
		// A second household may hold a private recipe with the same name…
		var mirrorID int64
		require.NoError(t, pool.QueryRow(ctx,
			`INSERT INTO recipe.recipe (name, is_active, created_by, household_id, status)
			 VALUES ('IT Private Soup', true, $1, $2, 'private')
			 RETURNING recipe_id`, itBy, householdB).Scan(&mirrorID))
		require.NotZero(t, mirrorID)

		// …but the same household may not duplicate it.
		_, err := pool.Exec(ctx,
			`INSERT INTO recipe.recipe (name, is_active, created_by, household_id, status)
			 VALUES ('IT Private Soup', true, $1, $2, 'private')`, itBy, householdA)
		require.Error(t, err, "duplicate private name within one household must violate the partial unique index")

		// And a public recipe may not reuse the private name either way —
		// actually it MAY: public and private scopes are independent until
		// submission. Verify the public insert succeeds.
		pubDupe, err := svc.CreateRecipe(ctx, Recipe{
			Name: "IT Private Soup", IsActive: true,
		}, itBy)
		require.NoError(t, err, "public scope is independent of household scopes")
		require.NotZero(t, pubDupe.RecipeID)

		// But public names remain globally unique among public rows.
		_, err = svc.CreateRecipe(ctx, Recipe{
			Name: "IT Private Soup", IsActive: true,
		}, itBy)
		require.Error(t, err, "duplicate public name must violate the partial unique index")
	})
}
