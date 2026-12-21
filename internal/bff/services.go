package bff

import (
	"context"
	"encoding/json"
	"time"

	"github.com/JRAdams472/LENA2/internal/ai"
	"github.com/JRAdams472/LENA2/internal/analytics"
	"github.com/JRAdams472/LENA2/internal/app/recipeimport"
	"github.com/JRAdams472/LENA2/internal/event"
	"github.com/JRAdams472/LENA2/internal/grocery"
	"github.com/JRAdams472/LENA2/internal/household"
	"github.com/JRAdams472/LENA2/internal/identity"
	"github.com/JRAdams472/LENA2/internal/inventory"
	"github.com/JRAdams472/LENA2/internal/inventory/nutritionparse"
	"github.com/JRAdams472/LENA2/internal/mealplan"
	"github.com/JRAdams472/LENA2/internal/notifier"
	"github.com/JRAdams472/LENA2/internal/ocrimport"
	"github.com/JRAdams472/LENA2/internal/platform/currentuser"
	"github.com/JRAdams472/LENA2/internal/platform/instacartclient"
	"github.com/JRAdams472/LENA2/internal/platform/llm"
	"github.com/JRAdams472/LENA2/internal/recipe"
	"github.com/JRAdams472/LENA2/internal/userprefs"
	"github.com/JRAdams472/LENA2/internal/wine"
)

// The BFF service surfaces are decomposed into role interfaces: readers for
// child resolvers and queries, writers for member mutations, and admin
// roles for moderation paths. The domain services satisfy the composed
// interfaces; child resolvers hold only the narrow role they need so a
// nested type can never reach back into a write or admin surface.

// GroceryReader is the read side of the grocery domain. Grocery lists are
// household-scoped; householdID always comes from the authenticated
// currentuser, never from client input.
type GroceryReader interface {
	GetGroceryListByID(ctx context.Context, groceryListID, householdID int64) (grocery.GroceryList, error)
	GetLatestGroceryListByPlan(ctx context.Context, mealPlanID, householdID int64) (grocery.GroceryList, error)
	ListGroceryLists(ctx context.Context, householdID int64, sort string, desc bool, limit, offset int32) ([]grocery.GroceryList, error)
	CountGroceryLists(ctx context.Context, householdID int64) (int64, error)
	GetGroceryListItemByID(ctx context.Context, groceryListItemID, householdID int64) (grocery.GroceryListItem, error)
	ListGroceryListItems(ctx context.Context, groceryListID, householdID int64) ([]grocery.GroceryListItem, error)
	ListGroceryListItemsByLists(ctx context.Context, groceryListIDs []int64, householdID int64) ([]grocery.GroceryListItem, error)
}

// GroceryWriter is the write side of the grocery domain.
type GroceryWriter interface {
	CreateGroceryList(ctx context.Context, householdID int64, mealPlanID *int64, by string) (grocery.GroceryList, error)
	AddGroceryListItems(ctx context.Context, items []grocery.GroceryListItem, householdID int64, by string) ([]grocery.GroceryListItem, error)
	BindItemToGroceryListItem(ctx context.Context, groceryListItemID, householdID, itemID int64, by string) error
	CheckGroceryListItemOn(ctx context.Context, groceryListItemID, householdID int64, by string) (grocery.GroceryListItem, bool, error)
	ToggleGroceryListItemChecked(ctx context.Context, groceryListItemID, householdID int64, by string) (grocery.GroceryListItem, error)
	DeleteGroceryListItem(ctx context.Context, groceryListItemID, householdID int64) error
	AddGroceryListItem(ctx context.Context, arg grocery.GroceryListItem, householdID int64, by string) (grocery.GroceryListItem, error)
	ReplaceGeneratedItems(ctx context.Context, groceryListID, householdID int64, items []grocery.GroceryListItem, by string) ([]grocery.GroceryListItem, error)
}

// GroceryRouter is the store-routing surface: household store/aisle
// management, item->aisle assignment, the authoritative list ordering
// (RouteGroups), and user arrangement (ReorderListItems).
type GroceryRouter interface {
	CreateStore(ctx context.Context, householdID int64, name, by string) (grocery.Store, error)
	GetStoreByID(ctx context.Context, storeID, householdID int64) (grocery.Store, error)
	ListStores(ctx context.Context, householdID int64) ([]grocery.Store, error)
	RenameStore(ctx context.Context, storeID, householdID int64, name, by string) (grocery.Store, error)
	DeleteStore(ctx context.Context, storeID, householdID int64) error
	SetGroceryListStore(ctx context.Context, groceryListID, householdID int64, storeID *int64, by string) error
	RenameGroceryList(ctx context.Context, groceryListID, householdID int64, name, by string) (grocery.GroceryList, error)
	DeleteGroceryList(ctx context.Context, groceryListID, householdID int64) error
	CreateAisle(ctx context.Context, storeID, householdID int64, name string, position int32, by string) (grocery.StoreAisle, error)
	ListAisles(ctx context.Context, storeID, householdID int64) ([]grocery.StoreAisle, error)
	RenameAisle(ctx context.Context, aisleID, householdID int64, name, by string) (grocery.StoreAisle, error)
	DeleteAisle(ctx context.Context, aisleID, householdID int64) error
	ReorderAisles(ctx context.Context, storeID, householdID int64, aisleIDs []int64, by string) error
	AssignToAisle(ctx context.Context, storeID, householdID int64, id grocery.RouteIdentity, aisleID *int64, by string) error
	RouteGroups(ctx context.Context, groceryListID, householdID int64) ([]grocery.RouteGroup, error)
	ReorderListItems(ctx context.Context, groceryListID, householdID int64, entries []grocery.ReorderEntry, by string) error
}

// GroceryService is the subset of *grocery.Service used by the resolver.
type GroceryService interface {
	GroceryReader
	GroceryWriter
	GroceryRouter
	HouseholdMigration
	// DeleteHouseholdLists drops every grocery list a dissolving household
	// owns (LEN-146 account deletion).
	DeleteHouseholdLists(ctx context.Context, householdID int64) error
}

var _ GroceryService = (*grocery.Service)(nil)

// ProfanityChecker screens user-authored free text. Implementations
// return the matched terms so the caller can decide how much to reveal.
type ProfanityChecker interface {
	Check(text string) (bool, []string)
}

// RecipeEmbedder refreshes a recipe's semantic-search embedding after
// recipe writes. Refresh runs on the resolver's bounded background worker
// so embed latency never blocks a save.
type RecipeEmbedder interface {
	Refresh(ctx context.Context, recipeID int64) error
	// EmbedQuery embeds one free-text search query into a pgvector text
	// literal — the query half of semantic recipe search.
	EmbedQuery(ctx context.Context, query string) (string, error)
}

// ItemReader is the read-only catalog surface used by nested item,
// ingredient, and unit resolvers as well as the batch preload helpers.
type ItemReader interface {
	GetBrandByID(ctx context.Context, brandID int64) (inventory.Brand, error)
	ListBrands(ctx context.Context) ([]inventory.Brand, error)
	GetCategoryByID(ctx context.Context, categoryID int64) (inventory.Category, error)
	ListCategories(ctx context.Context) ([]inventory.Category, error)
	ListFlavorProfiles(ctx context.Context) ([]inventory.FlavorProfile, error)
	ListNutrientTypes(ctx context.Context) ([]inventory.NutrientType, error)
	GetItemByID(ctx context.Context, itemID int64) (inventory.Item, error)
	GetItemByUpc(ctx context.Context, code string, userID int64) (inventory.Item, error)
	SearchImportableItems(ctx context.Context, term string, limit int32) ([]inventory.ImportableItem, error)
	MaterializeImportableItem(ctx context.Context, batchID, fdcID int64, by string) (int64, error)
	SearchItems(ctx context.Context, userID int64, term string, brandID *int64, rank inventory.RankParams, sort string, desc bool, includeDeprecated bool, limit, offset int32) ([]inventory.Item, error)
	ItemsByIngredient(ctx context.Context, userID, ingredientID int64, limit int32) ([]inventory.Item, error)
	CountSearchItems(ctx context.Context, userID int64, term string, brandID *int64, includeDeprecated bool) (int64, error)
	MatchItemIDs(ctx context.Context, term string, userID int64) ([]int64, error)
	MatchItemIDsByBrand(ctx context.Context, brandID int64, userID int64) ([]int64, error)
	SearchBrands(ctx context.Context, term string, userID int64, rank inventory.RankParams, limit int32) ([]inventory.Brand, error)
	ListBrandsVisible(ctx context.Context, userID int64, limit, offset int32) ([]inventory.Brand, error)
	CountBrandsVisible(ctx context.Context, userID int64) (int64, error)
	GetItemsByIDs(ctx context.Context, itemIDs []int64) ([]inventory.Item, error)
	GetBrandsByIDs(ctx context.Context, brandIDs []int64) ([]inventory.Brand, error)
	GetCategoriesByIDs(ctx context.Context, categoryIDs []int64) ([]inventory.Category, error)
	ListFoodNutrientsByItem(ctx context.Context, itemID int64) ([]inventory.FoodNutrient, error)
	ListFoodNutrientsByItems(ctx context.Context, itemIDs []int64) ([]inventory.FoodNutrient, error)
	// Ingredient-direct nutrition (LEN-200): batch loads feeding the
	// ingredient-first resolution path in meal-plan nutrition aggregation.
	IngredientNutrientsBatch(ctx context.Context, ingredientIDs []int64) (map[int64][]inventory.IngredientNutrient, error)
	IngredientPortionsBatch(ctx context.Context, ingredientIDs []int64) (map[int64][]inventory.IngredientPortion, error)
	ListFoodFlavorsByItem(ctx context.Context, itemID int64) ([]inventory.FoodFlavor, error)
	ListFoodFlavorsByItems(ctx context.Context, itemIDs []int64) ([]inventory.FoodFlavor, error)
	GetIngredientByID(ctx context.Context, ingredientID int64) (inventory.Ingredient, error)
	GetIngredientsByIDs(ctx context.Context, ingredientIDs []int64) ([]inventory.Ingredient, error)
	SearchIngredients(ctx context.Context, term string, rank inventory.RankParams, sort string, desc bool, limit, offset int32) ([]inventory.Ingredient, error)
	CountSearchIngredients(ctx context.Context, term string) (int64, error)
	GetUnitByID(ctx context.Context, unitID int64) (inventory.Unit, error)
	GetUnitByName(ctx context.Context, name string) (inventory.Unit, error)
	GetUnitsByIDs(ctx context.Context, unitIDs []int64) ([]inventory.Unit, error)
	ListUnits(ctx context.Context) ([]inventory.Unit, error)
	GetFlavorProfileByID(ctx context.Context, flavorProfileID int64) (inventory.FlavorProfile, error)
	GetNutrientTypeByID(ctx context.Context, nutrientID int64) (inventory.NutrientType, error)
	GetNutrientTypeByName(ctx context.Context, name string) (inventory.NutrientType, error)
	// Item↔ingredient resolution — override-aware. Batch variants feed the
	// preload helpers; singles serve lazy fallbacks and mutation paths.
	ResolveItemIngredient(ctx context.Context, householdID, itemID int64) (*int64, error)
	ResolveItemIngredients(ctx context.Context, householdID int64, itemIDs []int64) (map[int64]*int64, error)
	ResolveIngredientItems(ctx context.Context, householdID, ingredientID, userID int64) ([]inventory.Item, error)
	// Allergen registry + entity flags — batch variants feed the preload
	// helpers; singles serve lazy fallbacks.
	ListAllergens(ctx context.Context) ([]inventory.Allergen, error)
	GetAllergenByID(ctx context.Context, allergenID int64) (inventory.Allergen, error)
	GetAllergensByIDs(ctx context.Context, allergenIDs []int64) (map[int64]inventory.Allergen, error)
	ListIngredientAllergens(ctx context.Context, ingredientID int64) ([]inventory.EntityAllergen, error)
	ListIngredientAllergensByIngredients(ctx context.Context, ingredientIDs []int64) (map[int64][]inventory.EntityAllergen, error)
	ListItemAllergens(ctx context.Context, itemID int64) ([]inventory.EntityAllergen, error)
	ListItemAllergensByItems(ctx context.Context, itemIDs []int64) (map[int64][]inventory.EntityAllergen, error)
}

// IngredientLinker is the write side of the item↔ingredient link: the
// dedupe-safe free-create, the admin merge/link tools. Household-level
// overrides and usual-brand records live on UserPrefsService (they are
// pure userprefs.* tables).
type IngredientLinker interface {
	GetOrCreateIngredient(ctx context.Context, name string, categoryID, defaultUnitID *int64, by string) (inventory.Ingredient, inventory.IngredientCreateMeta, error)
	MergeIngredients(ctx context.Context, sourceID, targetID int64) error
	SetItemIngredient(ctx context.Context, itemID int64, ingredientID *int64, by string) error
	AttachIngredientNutritionFromItem(ctx context.Context, ingredientID, itemID int64, by string) (int64, error)
	SetIngredientNutrients(ctx context.Context, ingredientID int64, entries []inventory.NutrientEntry, by string) error
	ListItemLinkReviews(ctx context.Context) ([]inventory.ItemLinkReview, error)
	ResolveItemLinkReview(ctx context.Context, itemID int64, ingredientID *int64, by string) error
}

// ItemWriter is the member-facing catalog write surface (submissions and
// user-editable fields).
type ItemWriter interface {
	SubmitItem(ctx context.Context, arg inventory.Item, userID int64, by string) (inventory.Item, error)
	SubmitBrand(ctx context.Context, name string, userID int64, by string) (inventory.Brand, error)
	UpdateItem(ctx context.Context, itemID int64, arg inventory.Item, by string) error
	ApplyNutritionLabel(ctx context.Context, itemID int64, parsed []nutritionparse.Nutrient, by string) error
}

// CatalogAdmin is the admin moderation surface for the catalog.
type CatalogAdmin interface {
	ListPendingItems(ctx context.Context, limit, offset int32) ([]inventory.Item, error)
	CountPendingItems(ctx context.Context) (int64, error)
	SetItemStatus(ctx context.Context, itemID int64, status string, approverUserID int64, by string) error
	ListPendingBrands(ctx context.Context, limit, offset int32) ([]inventory.Brand, error)
	CountPendingBrands(ctx context.Context) (int64, error)
	SetBrandStatus(ctx context.Context, brandID int64, status string, approverUserID int64, by string) error
	CreateItem(ctx context.Context, arg inventory.Item, by string) (inventory.Item, error)
	DeleteItem(ctx context.Context, itemID int64) error
	CreateBrand(ctx context.Context, name, by string) (inventory.Brand, error)
	UpdateBrand(ctx context.Context, brandID int64, name, by string) (inventory.Brand, error)
	DeleteBrand(ctx context.Context, brandID int64) error
	CreateCategory(ctx context.Context, name, description string, isProtein bool, by string) (inventory.Category, error)
	UpdateCategory(ctx context.Context, categoryID int64, name, description string, isActive, isProtein bool, by string) (inventory.Category, error)
	DeleteCategory(ctx context.Context, categoryID int64) error
	CreateFlavorProfile(ctx context.Context, name, by string) (inventory.FlavorProfile, error)
	UpdateFlavorProfile(ctx context.Context, flavorProfileID int64, name string, isActive bool, by string) (inventory.FlavorProfile, error)
	DeleteFlavorProfile(ctx context.Context, flavorProfileID int64) error
	CreateNutrientType(ctx context.Context, name, unit string) (inventory.NutrientType, error)
	UpdateNutrientType(ctx context.Context, nutrientID int64, name, unit string) (inventory.NutrientType, error)
	DeleteNutrientType(ctx context.Context, nutrientID int64) error
	CreateIngredient(ctx context.Context, arg inventory.Ingredient, by string) (inventory.Ingredient, error)
	UpdateIngredient(ctx context.Context, ingredientID int64, arg inventory.Ingredient, by string) (inventory.Ingredient, error)
	DeleteIngredient(ctx context.Context, ingredientID int64) error
	SetItemNutrients(ctx context.Context, itemID int64, entries []inventory.NutrientEntry, by string) error
	CreateFoodNutrient(ctx context.Context, itemID, nutrientID int64, amount float64, by string) (inventory.FoodNutrient, error)
	DeleteFoodNutrient(ctx context.Context, itemID, nutrientID int64) error
	CreateFoodFlavor(ctx context.Context, itemID, flavorID int64, intensity int16, by string) (inventory.FoodFlavor, error)
	DeleteFoodFlavor(ctx context.Context, itemID, flavorID int64) error
	CreateAllergen(ctx context.Context, name, description, by string) (inventory.Allergen, error)
	UpdateAllergen(ctx context.Context, allergenID int64, name, description string, isActive bool, by string) (inventory.Allergen, error)
	SetIngredientAllergen(ctx context.Context, ingredientID, allergenID int64, kind, by string) error
	ClearIngredientAllergen(ctx context.Context, ingredientID, allergenID int64) error
	SetItemAllergen(ctx context.Context, itemID, allergenID int64, kind, by string) error
	ClearItemAllergen(ctx context.Context, itemID, allergenID int64) error
	// Allergen suggestion review queue (LEN-23): proposals are written by
	// the suggester, and accept applies the flag under the reviewer's name.
	CreateAllergenSuggestions(ctx context.Context, proposals []inventory.NewAllergenSuggestion, by string) ([]inventory.AllergenSuggestion, error)
	ListAllergenSuggestions(ctx context.Context, status string) ([]inventory.AllergenSuggestion, error)
	GetAllergenSuggestion(ctx context.Context, id int64) (inventory.AllergenSuggestion, error)
	AcceptAllergenSuggestion(ctx context.Context, id, reviewerUserID int64, by string) error
	DismissAllergenSuggestion(ctx context.Context, id, reviewerUserID int64, by string) error
}

// InventoryService is the subset of *inventory.Service used by the resolver.
type InventoryService interface {
	ItemReader
	ItemWriter
	CatalogAdmin
	IngredientLinker
}

var _ InventoryService = (*inventory.Service)(nil)

// MealPlanReader is the read side of the meal-plan domain. Meal plans are
// household-scoped; householdID always comes from the authenticated
// currentuser, never from client input.
type MealPlanReader interface {
	GetMealPlanByID(ctx context.Context, mealPlanID, householdID int64) (mealplan.MealPlan, error)
	// GetCurrentMealPlan returns the plan whose week contains the given
	// day; ErrNotFound when no plan covers it.
	GetCurrentMealPlan(ctx context.Context, householdID int64, day time.Time) (mealplan.MealPlan, error)
	GetMealPlansByIDs(ctx context.Context, householdID int64, mealPlanIDs []int64) ([]mealplan.MealPlan, error)
	ListMealPlans(ctx context.Context, householdID int64, sort string, desc bool, limit, offset int32) ([]mealplan.MealPlan, error)
	CountMealPlans(ctx context.Context, householdID int64) (int64, error)
	ListMealSlotsForPlan(ctx context.Context, mealPlanID, householdID int64) ([]mealplan.MealSlot, error)
	GetMealSlotByID(ctx context.Context, slotID, householdID int64) (mealplan.MealSlot, error)
	ListMealSlotsByPlans(ctx context.Context, mealPlanIDs []int64, householdID int64) ([]mealplan.MealSlot, error)
	ListMealSlotItems(ctx context.Context, slotID, householdID int64) ([]mealplan.MealSlotItem, error)
	ListMealSlotItemsByPlan(ctx context.Context, mealPlanID, householdID int64) ([]mealplan.MealSlotItem, error)
	ListMealSlotItemsByPlans(ctx context.Context, mealPlanIDs []int64, householdID int64) ([]mealplan.MealSlotItem, error)
	LastPlannedDates(ctx context.Context, householdID int64, recipeIDs []int64) (map[int64]time.Time, error)
}

// MealPlanWriter is the write side of the meal-plan domain.
type MealPlanWriter interface {
	CreateMealPlan(ctx context.Context, arg mealplan.MealPlan, by string) (mealplan.MealPlan, error)
	UpdateMealPlan(ctx context.Context, mealPlanID, householdID int64, arg mealplan.MealPlan, by string) error
	DeleteMealPlan(ctx context.Context, mealPlanID, householdID int64) error
	AddMealSlot(ctx context.Context, arg mealplan.MealSlot, householdID int64, by string) (mealplan.MealSlot, error)
	UpdateMealSlot(ctx context.Context, slotID, householdID int64, arg mealplan.MealSlot, by string) error
	DeleteMealSlot(ctx context.Context, slotID, householdID int64) error
	AddMealSlotItem(ctx context.Context, arg mealplan.MealSlotItem, householdID int64, by string) (mealplan.MealSlotItem, error)
	DeleteMealSlotItem(ctx context.Context, slotItemID, householdID int64) error
}

// MealPlanService is the subset of *mealplan.Service used by the resolver.
type MealPlanService interface {
	MealPlanReader
	MealPlanWriter
	HouseholdMigration
	// DeleteHouseholdPlans drops every meal plan a dissolving household
	// owns (LEN-146 account deletion).
	DeleteHouseholdPlans(ctx context.Context, householdID int64) error
}

var _ MealPlanService = (*mealplan.Service)(nil)

// EventReader is the read side of the food-event domain. Events are
// household-scoped; householdID always comes from the authenticated
// currentuser, never from client input.
type EventReader interface {
	GetFoodEventByID(ctx context.Context, foodEventID, householdID int64) (event.FoodEvent, error)
	ListFoodEvents(ctx context.Context, householdID int64, sort string, desc bool, limit, offset int32) ([]event.FoodEvent, error)
	CountFoodEvents(ctx context.Context, householdID int64) (int64, error)
	ListEventRecipesForEvent(ctx context.Context, foodEventID, householdID int64) ([]event.EventRecipe, error)
	ListEventRecipesByEvents(ctx context.Context, foodEventIDs []int64, householdID int64) ([]event.EventRecipe, error)
	GetEventRecipeByID(ctx context.Context, eventRecipeID, householdID int64) (event.EventRecipe, error)
	ListEventRecipeStepsForEvents(ctx context.Context, foodEventIDs []int64, householdID int64) ([]event.EventRecipeStep, error)
	ListEventRecipeSteps(ctx context.Context, eventRecipeID, householdID int64) ([]event.EventRecipeStep, error)
	GetEventRecipeStepByID(ctx context.Context, eventRecipeStepID, householdID int64) (event.EventRecipeStep, error)
	ListEventRecipeItemsForEvents(ctx context.Context, foodEventIDs []int64, householdID int64) ([]event.EventRecipeItem, error)
	ListEventRecipeItems(ctx context.Context, eventRecipeID, householdID int64) ([]event.EventRecipeItem, error)
	GetEventRecipeItemByID(ctx context.Context, eventRecipeItemID, householdID int64) (event.EventRecipeItem, error)
}

// EventWriter is the write side of the food-event domain.
type EventWriter interface {
	CreateFoodEvent(ctx context.Context, arg event.FoodEvent, by string) (event.FoodEvent, error)
	UpdateFoodEvent(ctx context.Context, foodEventID, householdID int64, arg event.FoodEvent, by string) error
	DeleteFoodEvent(ctx context.Context, foodEventID, householdID int64) error
	AddEventRecipe(ctx context.Context, arg event.EventRecipe, householdID int64, by string) (event.EventRecipe, error)
	UpdateEventRecipe(ctx context.Context, eventRecipeID, householdID int64, arg event.EventRecipe, by string) error
	DeleteEventRecipe(ctx context.Context, eventRecipeID, householdID int64) error
	ReplaceEventRecipeSteps(ctx context.Context, eventRecipeID, householdID int64, steps []event.EventRecipeStep, by string) error
	AddEventRecipeStep(ctx context.Context, arg event.EventRecipeStep, householdID int64, by string) (event.EventRecipeStep, error)
	UpdateEventRecipeStep(ctx context.Context, eventRecipeStepID, householdID int64, arg event.EventRecipeStep, by string) error
	DeleteEventRecipeStep(ctx context.Context, eventRecipeStepID, householdID int64) error
	ReplaceEventRecipeItems(ctx context.Context, eventRecipeID, householdID int64, items []event.EventRecipeItem, baseServings *int32, by string) error
	AddEventRecipeItem(ctx context.Context, arg event.EventRecipeItem, householdID int64, by string) (event.EventRecipeItem, error)
	UpdateEventRecipeItem(ctx context.Context, eventRecipeItemID, householdID int64, arg event.EventRecipeItem, by string) error
	DeleteEventRecipeItem(ctx context.Context, eventRecipeItemID, householdID int64) error
}

// EventService is the subset of *event.Service used by the resolver.
type EventService interface {
	EventReader
	EventWriter
	HouseholdMigration
}

var _ EventService = (*event.Service)(nil)

// RecipeReader is the read side of the recipe domain.
type RecipeReader interface {
	GetRecipeByID(ctx context.Context, recipeID int64) (recipe.Recipe, error)
	ScaleRecipe(ctx context.Context, recipeID int64, servings int32) (recipe.ScaledRecipe, error)
	ScaleRecipeEffective(ctx context.Context, recipeID, householdID int64, servings int32) (recipe.ScaledRecipe, error)
	ListRecipes(ctx context.Context, householdID int64, active bool, limit, offset int32, householdOnly bool) ([]recipe.Recipe, error)
	CountRecipes(ctx context.Context, householdID int64, active bool, householdOnly bool) (int64, error)
	GetRecipesByIDs(ctx context.Context, recipeIDs []int64) ([]recipe.Recipe, error)
	ListRecipeItemsByRecipes(ctx context.Context, recipeIDs []int64) ([]recipe.RecipeItem, error)
	ListRecipeItems(ctx context.Context, recipeID int64) ([]recipe.RecipeItem, error)
	ListRecipeSteps(ctx context.Context, recipeID int64) ([]recipe.RecipeStep, error)
	ListRecipeStepsByRecipes(ctx context.Context, recipeIDs []int64) ([]recipe.RecipeStep, error)
	SearchRecipes(ctx context.Context, arg recipe.RecipeSearch) ([]recipe.Recipe, error)
	CountSearchRecipes(ctx context.Context, arg recipe.RecipeSearch) (int64, error)
	SearchRecipesSemantic(ctx context.Context, arg recipe.SemanticSearch) ([]recipe.SemanticResult, error)
	CountSearchRecipesSemantic(ctx context.Context, arg recipe.SemanticSearch) (int64, error)
	ListCategoryGroups(ctx context.Context) ([]recipe.CategoryGroup, error)
	ListCategoriesByGroup(ctx context.Context, groupID int64) ([]recipe.Category, error)
	ListCategoriesForRecipes(ctx context.Context, recipeIDs []int64) (map[int64][]recipe.Category, error)
}

// RecipeWriter is the write side of the recipe domain. The BFF composes
// whole-recipe writes only — the service's per-row item/step mutations
// (used by tests and snapshot materialization) are intentionally not
// part of this surface.
type RecipeWriter interface {
	CreateRecipeWithChildren(ctx context.Context, arg recipe.Recipe, items []recipe.RecipeItem, steps []recipe.RecipeStep, by string) (recipe.Recipe, error)
	UpdateRecipeWithChildren(ctx context.Context, recipeID int64, arg recipe.Recipe, items []recipe.RecipeItem, steps []recipe.RecipeStep, by string) error
	DeleteRecipe(ctx context.Context, recipeID int64) error
	// The moderation pipeline (LEN-256): submit/rescind are household-
	// scoped writes; approve converts in place to public canonical.
	SubmitRecipeForApproval(ctx context.Context, recipeID, householdID, submitterUserID int64, by string) error
	RescindRecipeSubmission(ctx context.Context, recipeID, householdID int64, by string) error
	ApproveRecipe(ctx context.Context, recipeID, adminUserID int64, by string) error
	RejectRecipe(ctx context.Context, recipeID, adminUserID int64, reason, by string) error
	ListPendingRecipes(ctx context.Context, limit, offset int32) ([]recipe.Recipe, error)
	CountPendingRecipes(ctx context.Context) (int64, error)
	// Edit proposals (LEN-258): members propose upstream fixes to public
	// recipes; approval applies the payload to the canonical recipe.
	CreateEditProposal(ctx context.Context, recipeID, householdID, userID int64, note string, payload recipe.EditProposalPayload) (recipe.EditProposal, error)
	GetEditProposalByID(ctx context.Context, proposalID int64) (recipe.EditProposal, error)
	ListPendingEditProposals(ctx context.Context) ([]recipe.EditProposal, error)
	ListEditProposalsByUser(ctx context.Context, userID int64) ([]recipe.EditProposal, error)
	ListPendingEditProposalsForRecipe(ctx context.Context, recipeID int64) ([]recipe.EditProposal, error)
	RescindEditProposal(ctx context.Context, proposalID, userID int64) error
	ApproveEditProposal(ctx context.Context, proposalID, adminUserID int64) error
	RejectEditProposal(ctx context.Context, proposalID, adminUserID int64, reason string) error
	SetRecipeCategories(ctx context.Context, recipeID int64, categoryIDs []int64, by string) error
	CreateCategoryGroup(ctx context.Context, arg recipe.CategoryGroup, by string) (recipe.CategoryGroup, error)
	UpdateCategoryGroup(ctx context.Context, groupID int64, arg recipe.CategoryGroup, by string) (recipe.CategoryGroup, error)
	DeleteCategoryGroup(ctx context.Context, groupID int64) error
	CreateCategory(ctx context.Context, arg recipe.Category, by string) (recipe.Category, error)
	UpdateCategory(ctx context.Context, categoryID int64, arg recipe.Category, by string) (recipe.Category, error)
	DeleteCategory(ctx context.Context, categoryID int64) error
}

// RecipeRater is the rating surface of the recipe domain.
type RecipeRater interface {
	SetRating(ctx context.Context, userID, recipeID int64, rating int16, by string) (recipe.RecipeRating, error)
	ClearRating(ctx context.Context, userID, recipeID int64) error
	GetUserRating(ctx context.Context, userID, recipeID int64) (recipe.RecipeRating, error)
	ListRecipeRatings(ctx context.Context, userID int64, recipeIDs []int64) ([]recipe.RecipeRating, error)
	ListRatingSummaries(ctx context.Context, recipeIDs []int64) ([]recipe.RatingSummary, error)
	ListRatedAtLeast(ctx context.Context, userID int64, minRating int16) ([]recipe.RecipeRating, error)
}

// RecipeDeltaStore is the household-delta surface of the recipe domain —
// tweak sets layered on canonical recipes (LEN-25).
type RecipeDeltaStore interface {
	GetRecipeDelta(ctx context.Context, recipeID, householdID int64) (*recipe.RecipeDelta, error)
	ListRecipeDeltas(ctx context.Context, householdID int64, recipeIDs []int64) (map[int64]*recipe.RecipeDelta, error)
	SetRecipeDelta(ctx context.Context, recipeID, householdID int64, items []recipe.DeltaItem, steps []recipe.DeltaStep, by string) (recipe.RecipeDelta, error)
	ClearRecipeDelta(ctx context.Context, recipeID, householdID int64, by string) error
	AcknowledgeRecipeDelta(ctx context.Context, recipeID, householdID int64, by string) error
	ListRecipeDeltaEvents(ctx context.Context, recipeID, householdID int64, limit int32) ([]recipe.RecipeDeltaEvent, error)
}

// RecipeService is the subset of *recipe.Service used by the resolver.
type RecipeService interface {
	RecipeReader
	RecipeWriter
	RecipeRater
	RecipeDeltaStore
}

var _ RecipeService = (*recipe.Service)(nil)

// ImportSubmitter is the member-facing recipe import surface.
type ImportSubmitter interface {
	Submit(ctx context.Context, mediaType string, data []byte, submittedByUserID, householdID *int64, by string) (*recipeimport.RecipeImport, error)
	Get(ctx context.Context, id int64) (*recipeimport.RecipeImport, error)
	// CountActiveByHousehold counts non-terminal imports — the rows still
	// occupying the household's active-upload quota slots.
	CountActiveByHousehold(ctx context.Context, householdID int64) (int64, error)
}

// ImportReviewer is the admin review surface of recipe imports.
type ImportReviewer interface {
	List(ctx context.Context, status string, page, pageSize int32) ([]recipeimport.RecipeImport, error)
	Count(ctx context.Context, status string) (int64, error)
	ListPending(ctx context.Context, page, pageSize int32) ([]recipeimport.RecipeImport, error)
	CountPending(ctx context.Context) (int64, error)
	UpdateReview(ctx context.Context, id int64, review *ocrimport.ReviewRecipe, updatedBy string) (*recipeimport.RecipeImport, error)
	Approve(ctx context.Context, id int64, approvedBy currentuser.User) (*recipe.Recipe, *recipeimport.RecipeImport, error)
	Reject(ctx context.Context, id int64) error
	Retry(ctx context.Context, id int64) error
}

// RecipeImportService is the subset of *recipeimport.Service used by the
// resolver, plus lifecycle draining for graceful shutdown.
type RecipeImportService interface {
	ImportSubmitter
	ImportReviewer
	Shutdown(ctx context.Context) error
}

var _ RecipeImportService = (*recipeimport.Service)(nil)

// PantryStore is the household pantry surface of userprefs. Item favorites
// are per-user and exposed through FavoriteStore instead.
type PantryStore interface {
	ListHouseholdItems(ctx context.Context, householdID int64, limit, offset int32) ([]userprefs.HouseholdItem, error)
	SearchHouseholdItems(ctx context.Context, arg userprefs.PantrySearch) ([]userprefs.HouseholdItem, error)
	CountSearchHouseholdItems(ctx context.Context, arg userprefs.PantrySearch) (int64, error)
	GetHouseholdItemByItem(ctx context.Context, householdID, itemID int64) (*userprefs.HouseholdItem, error)
	CountHouseholdItems(ctx context.Context, householdID int64) (int64, error)
	UpsertHouseholdItem(ctx context.Context, arg userprefs.HouseholdItem, by string) (userprefs.HouseholdItem, error)
	AdjustHouseholdItemQuantity(ctx context.Context, householdID, itemID int64, delta float64, by string) (userprefs.HouseholdItem, error)
	DeleteHouseholdItem(ctx context.Context, householdItemID, householdID int64) error
}

// CellarStore is the household cellar surface of userprefs. Bottle
// favorites are per-user and exposed through FavoriteStore instead.
type CellarStore interface {
	ListHouseholdBottles(ctx context.Context, householdID int64, limit, offset int32) ([]userprefs.HouseholdBottle, error)
	SearchHouseholdBottles(ctx context.Context, arg userprefs.CellarSearch) ([]userprefs.HouseholdBottle, error)
	CountSearchHouseholdBottles(ctx context.Context, householdID int64, includeIDs []int64) (int64, error)
	GetHouseholdBottleByBottle(ctx context.Context, householdID, bottleID int64) (*userprefs.HouseholdBottle, error)
	CountHouseholdBottles(ctx context.Context, householdID int64) (int64, error)
	UpsertHouseholdBottle(ctx context.Context, arg userprefs.HouseholdBottle, by string) (userprefs.HouseholdBottle, error)
}

// FavoriteStore is the per-user favorites surface of userprefs. Recipe,
// item, and bottle favorites stay personal under household sharing; the
// household-scoped holding tables no longer carry favorite flags.
type FavoriteStore interface {
	SetRecipeFavorite(ctx context.Context, userID, recipeID int64, isFavorite bool, by string) (userprefs.RecipeFavorite, error)
	GetRecipeFavorite(ctx context.Context, userID, recipeID int64) (userprefs.RecipeFavorite, error)
	ListRecipeFavorites(ctx context.Context, userID int64, recipeIDs []int64) ([]userprefs.RecipeFavorite, error)
	ListFavoriteRecipeIDs(ctx context.Context, userID int64) ([]int64, error)
	SetItemFavorite(ctx context.Context, userID, itemID int64, isFavorite bool, by string) (userprefs.ItemFavorite, error)
	GetItemFavorite(ctx context.Context, userID, itemID int64) (bool, error)
	ListItemFavorites(ctx context.Context, userID int64, itemIDs []int64) (map[int64]bool, error)
	ListFavoriteItemIDs(ctx context.Context, userID int64) ([]int64, error)
	SetBottleFavorite(ctx context.Context, userID, bottleID int64, isFavorite bool, by string) (userprefs.BottleFavorite, error)
	GetBottleFavorite(ctx context.Context, userID, bottleID int64) (bool, error)
	ListBottleFavorites(ctx context.Context, userID int64, bottleIDs []int64) (map[int64]bool, error)
	ListFavoriteBottleIDs(ctx context.Context, userID int64) ([]int64, error)
}

// AllergyStore is the per-member allergy/dietary record surface of
// userprefs. Warning computation batch-loads records for every member of
// the caller's household; member mutations touch only the caller's rows.
type AllergyStore interface {
	ListUserAllergens(ctx context.Context, userID int64) ([]userprefs.UserAllergen, error)
	ListUserAllergensByUsers(ctx context.Context, userIDs []int64) ([]userprefs.UserAllergen, error)
	SetUserAllergen(ctx context.Context, userID, allergenID int64, kind, by string) error
	ClearUserAllergen(ctx context.Context, userID, allergenID int64) error
}

// UserPrefsService is the subset of *userprefs.Service used by the resolver.
// The override/usual-brand methods are pure userprefs.* reads and writes —
// the catalog-over-override JOINs stay on the inventory service.
type UserPrefsService interface {
	PantryStore
	CellarStore
	FavoriteStore
	AllergyStore
	SetItemIngredientOverride(ctx context.Context, householdID, itemID, ingredientID int64, by string) error
	ClearItemIngredientOverride(ctx context.Context, householdID, itemID int64) error
	GetUsualItemForIngredient(ctx context.Context, householdID, ingredientID int64) (*userprefs.UsualItem, error)
	GetUsualItemsForIngredients(ctx context.Context, householdID int64, ingredientIDs []int64) (map[int64]userprefs.UsualItem, error)
	SetUsualItemForIngredient(ctx context.Context, householdID, ingredientID, itemID int64, by string) error
	MergeHouseholdStock(ctx context.Context, fromHouseholdID, toHouseholdID int64, by string) error
	// DeleteHouseholdStock drops every pantry/cellar row a dissolving
	// household owns (LEN-146 account deletion).
	DeleteHouseholdStock(ctx context.Context, householdID int64) error
}

var _ UserPrefsService = (*userprefs.Service)(nil)

// UserReader is the profile-read surface of identity.
type UserReader interface {
	GetByID(ctx context.Context, userID int64) (identity.User, error)
	IsProtected(provider, email string) bool
}

// HouseholdDirectory is the household-membership surface of identity:
// member lookup for hydration and guarded reassignment for the
// invite-accept and leave orchestrations.
type HouseholdDirectory interface {
	SetUserHousehold(ctx context.Context, userID, householdID int64, role string, expected *int64) error
	SetUserHouseholdRole(ctx context.Context, userID, householdID int64, role, by string) error
	SetActiveHousehold(ctx context.Context, userID, householdID int64, by string) error
	SetUserSearchable(ctx context.Context, userID int64, searchable bool, by string) error
	ListUsersByHousehold(ctx context.Context, householdID int64) ([]identity.User, error)
	ListUsersByIDs(ctx context.Context, ids []int64) ([]identity.User, error)
	CountUsersByHousehold(ctx context.Context, householdID int64) (int64, error)
	SearchUsers(ctx context.Context, term string, excludeUserID, excludeHouseholdID int64, limit int32) ([]identity.User, error)
}

// UserAdmin is the admin user-management surface of identity.
type UserAdmin interface {
	ListUsers(ctx context.Context, limit, offset int32) ([]identity.User, error)
	CountUsers(ctx context.Context) (int64, error)
	AdminSetRole(ctx context.Context, actorID, targetID int64, role string) error
	AdminSetActive(ctx context.Context, actorID, targetID int64, active bool, by string) error
	ListPendingUsers(ctx context.Context, limit, offset int32) ([]identity.User, error)
	CountPendingUsers(ctx context.Context) (int64, error)
	AdminSetApproval(ctx context.Context, actorID, targetID int64, status, by string) error
}

// IdentityService is the subset of *identity.Service used by the resolver
// for profile reads and admin user-management operations.
type IdentityService interface {
	UserReader
	UserAdmin
	HouseholdDirectory
	UpdateProfile(ctx context.Context, userID int64, displayName, firstName, lastName, backupEmail string, birthdate *time.Time, by string) error
	// AcceptDisclaimer stamps medical/allergen disclaimer acceptance
	// (LEN-31); setMyAllergy writes are gated on it.
	AcceptDisclaimer(ctx context.Context, userID int64, by string) error
	// DeleteUser permanently removes the identity row (LEN-146). All
	// user-scoped rows cascade; catalog attribution SET NULLs.
	DeleteUser(ctx context.Context, userID int64) error
}

var _ IdentityService = (*identity.Service)(nil)

// HouseholdService is the subset of *household.Service used by the
// resolver for household and invite lifecycle operations.
type HouseholdService interface {
	CreateHousehold(ctx context.Context, by string) (household.Household, error)
	GetHouseholdByID(ctx context.Context, householdID int64) (household.Household, error)
	CreateInvite(ctx context.Context, fromUserID, toUserID, householdID int64, by string) (household.Invite, error)
	GetInviteByID(ctx context.Context, inviteID int64) (household.Invite, error)
	ListPendingInvitesForUser(ctx context.Context, userID int64) ([]household.Invite, error)
	ListSentInvitesForUser(ctx context.Context, userID, householdID int64) ([]household.Invite, error)
	TransitionInvite(ctx context.Context, inviteID int64, to household.Status, by string) (household.Invite, error)
	RenameHousehold(ctx context.Context, householdID int64, name, by string) (household.Household, error)
	LockHousehold(ctx context.Context, householdID int64) (household.Household, error)
	CancelPendingInvitesFrom(ctx context.Context, fromUserID, householdID int64, by string) ([]household.Invite, error)
	// CancelPendingInvitesTo cancels pending invites addressed to a
	// departing member so a second admin's stale invite can't let them
	// rejoin.
	CancelPendingInvitesTo(ctx context.Context, toUserID, householdID int64, by string) ([]household.Invite, error)
	CreateNotification(ctx context.Context, userID int64, kind household.NotificationKind, householdID, actorUserID, inviteID, foodEventID *int64) error
	CreateRecipeNotification(ctx context.Context, userID int64, kind household.NotificationKind, householdID, actorUserID, recipeID *int64, title, body string) error
	ListNotificationsForUser(ctx context.Context, userID, householdID int64, limit int32) ([]household.Notification, error)
	CountUnreadNotifications(ctx context.Context, userID, householdID int64) (int64, error)
	MarkAllNotificationsRead(ctx context.Context, userID, householdID int64) error
	// MarkNotificationRead clears one notification scoped to the caller's
	// user + active household; ErrNotFound when it's missing or foreign.
	MarkNotificationRead(ctx context.Context, userID, householdID, notificationID int64) error
	GetMembership(ctx context.Context, householdID, userID int64) (household.Membership, error)
	ListMembersByHousehold(ctx context.Context, householdID int64) ([]household.Membership, error)
	ListMembershipsByUser(ctx context.Context, userID int64) ([]household.Membership, error)
	ListMyHouseholds(ctx context.Context, userID int64) ([]household.MyHousehold, error)
	CountMembers(ctx context.Context, householdID int64) (int64, error)
	JoinHousehold(ctx context.Context, householdID, userID int64, role, by string) (household.Membership, error)
	RemoveMembership(ctx context.Context, householdID, userID int64) error
	// DeleteHousehold dissolves a sole-owned household after its data was
	// merged into another (LEN-26); callers move member pointers first.
	DeleteHousehold(ctx context.Context, householdID int64) error
}

var _ HouseholdService = (*household.Service)(nil)

// NotifierService is the Notification Manager surface: per-user opt-out
// preferences plus the reminder sweep (run by the scheduler and by the
// admin test trigger) and its Stop hook for Resolver.Shutdown.
type NotifierService interface {
	ListCategoryPreferences(ctx context.Context, userID int64) ([]notifier.CategoryPreference, error)
	SetCategoryEnabled(ctx context.Context, userID int64, category string, enabled bool) error
	MuteCategory(ctx context.Context, userID int64, category string, until time.Time) error
	ClearMute(ctx context.Context, userID int64, category string) error
	SetCategoryPushEnabled(ctx context.Context, userID int64, category string, enabled bool) error
	RegisterDeviceToken(ctx context.Context, userID int64, platform, token string) error
	UnregisterDeviceToken(ctx context.Context, userID int64, token string) error
	Sweep(ctx context.Context, now time.Time) (int, error)
	Stop()
}

var _ NotifierService = (*notifier.Service)(nil)

// AuthInvalidator evicts cached identity resolutions after household
// membership or searchability changes so the next request re-reads them.
type AuthInvalidator interface {
	InvalidateUser(provider, subject string)
	InvalidateUserID(ctx context.Context, userID int64)
}

// HouseholdMigration is the cross-domain merge surface used by the
// invite-accept orchestration. Each domain repoints its own tables;
// schema-per-module forbids any one service from writing them all.
type HouseholdMigration interface {
	ReassignHousehold(ctx context.Context, fromHouseholdID, toHouseholdID int64, by string) error
}

// EventRecorder is the event-ingest surface of analytics.
type EventRecorder interface {
	RecordEvent(ctx context.Context, e analytics.Event, by string) error
	RecordView(ctx context.Context, e analytics.Event, by string) error
	RecipeEngagementSets(ctx context.Context, userID, householdID int64) (analytics.RecipeEngagement, error)
	EntityEngagementSets(ctx context.Context, userID, householdID int64, entityType string) (analytics.EntityEngagement, error)
	ComputeIngredientOverlapSuggestions(ctx context.Context, newRecipeID int64) (int, error)
}

// RecommendationReader is the read-model surface of analytics.
type RecommendationReader interface {
	GetUserSelectionCounts(ctx context.Context, userID int64, entityType string, entityIDs []int64) ([]analytics.SelectionCount, error)
	GetGlobalSelectionCounts(ctx context.Context, entityType string, entityIDs []int64) ([]analytics.SelectionCount, error)
	TopUserSelections(ctx context.Context, userID int64, entityType string, limit int32) ([]analytics.SelectionCount, error)
	TopGlobalSelections(ctx context.Context, entityType string, limit int32) ([]analytics.SelectionCount, error)
	ListRecipeRecommendations(ctx context.Context, userID int64, reason string, limit int32) ([]analytics.Recommendation, error)
	HouseholdSelectionCounts(ctx context.Context, householdID int64, entityType string, entityIDs []int64) (map[int64]int64, error)
	HouseholdRecipeVelocities(ctx context.Context, householdID int64, recentDays int32) ([]analytics.RecipeVelocity, error)
	HouseholdRecipeUsage(ctx context.Context, householdID int64) (map[int64]int64, error)
}

// AnalyticsService is the subset of *analytics.Service used by the
// resolver, including the Stop hook for the decay scheduler.
type AnalyticsService interface {
	EventRecorder
	RecommendationReader
	Stop()
}

var _ AnalyticsService = (*analytics.Service)(nil)

// BottleReader is the read-only wine surface used by nested bottle
// resolvers and the bottle preload helper.
type BottleReader interface {
	GetBottleByID(ctx context.Context, bottleID int64) (wine.Bottle, error)
	ListBottles(ctx context.Context, userID int64, limit, offset int32) ([]wine.Bottle, error)
	CountBottles(ctx context.Context, userID int64) (int64, error)
	SearchBottles(ctx context.Context, userID int64, term string, filters wine.BottleFilters, rank wine.RankParams, limit, offset int32) ([]wine.Bottle, error)
	CountSearchBottles(ctx context.Context, userID int64, term string, filters wine.BottleFilters, favoriteIDs []int64) (int64, error)
	MatchBottleIDs(ctx context.Context, term string, userID int64) ([]int64, error)
	ListTypes(ctx context.Context) ([]wine.Type, error)
	ListCountries(ctx context.Context) ([]wine.Country, error)
	ListRegions(ctx context.Context, countryID int64) ([]wine.Region, error)
	ListVintages(ctx context.Context) ([]wine.Vintage, error)
	ListGrapeVarieties(ctx context.Context) ([]wine.GrapeVariety, error)
	ListWineFlavorProfiles(ctx context.Context) ([]wine.WineFlavorProfile, error)
	GetWineFlavorProfileByID(ctx context.Context, flavorProfileID int64) (wine.WineFlavorProfile, error)
	GetBottlesByIDs(ctx context.Context, bottleIDs []int64) ([]wine.Bottle, error)
	ListBottleGrapeVarieties(ctx context.Context, bottleID int64) ([]wine.BottleGrapeVariety, error)
	ListBottleGrapeVarietiesByBottles(ctx context.Context, bottleIDs []int64) ([]wine.BottleGrapeVariety, error)
	ListBottleFlavorProfiles(ctx context.Context, bottleID int64) ([]wine.BottleFlavorProfile, error)
	ListBottleFlavorProfilesByBottles(ctx context.Context, bottleIDs []int64) ([]wine.BottleFlavorProfile, error)
	GetCountryByID(ctx context.Context, countryID int64) (wine.Country, error)
	GetRegionByID(ctx context.Context, regionID int64) (wine.Region, error)
	GetTypeByID(ctx context.Context, typeID int64) (wine.Type, error)
	GetVintageByID(ctx context.Context, vintageID int64) (wine.Vintage, error)
	GetGrapeVarietyByID(ctx context.Context, grapeVarietyID int64) (wine.GrapeVariety, error)
}

// BottleWriter is the member-facing bottle write surface.
type BottleWriter interface {
	CreateBottle(ctx context.Context, arg wine.Bottle, by string) (wine.Bottle, error)
	SubmitBottle(ctx context.Context, arg wine.Bottle, userID int64, by string) (wine.Bottle, error)
	UpdateBottle(ctx context.Context, bottleID int64, arg wine.Bottle, by string) error
	DeleteBottle(ctx context.Context, bottleID int64) error
	AddBottleGrapeVariety(ctx context.Context, bottleID, grapeVarietyID int64, percentage *int16, by string) (wine.BottleGrapeVariety, error)
	RemoveBottleGrapeVariety(ctx context.Context, bottleID, grapeVarietyID int64) error
	AddBottleFlavorProfile(ctx context.Context, bottleID, flavorProfileID int64, intensity int16, by string) (wine.BottleFlavorProfile, error)
	RemoveBottleFlavorProfile(ctx context.Context, bottleID, flavorProfileID int64) error
}

// WineCatalogAdmin is the admin surface for wine taxonomy and reference data.
type WineCatalogAdmin interface {
	// Bottle moderation: member submissions awaiting review and the
	// approve/reject transition.
	ListPendingBottles(ctx context.Context, limit, offset int32) ([]wine.Bottle, error)
	CountPendingBottles(ctx context.Context) (int64, error)
	SetBottleStatus(ctx context.Context, bottleID int64, status string, approverUserID int64, by string) error
	CreateWineFlavorProfile(ctx context.Context, name, description, by string) (wine.WineFlavorProfile, error)
	UpdateWineFlavorProfile(ctx context.Context, flavorProfileID int64, name, description string, isActive bool, by string) (wine.WineFlavorProfile, error)
	DeleteWineFlavorProfile(ctx context.Context, flavorProfileID int64) error
	CreateVintage(ctx context.Context, year int32, description, by string) (wine.Vintage, error)
	CreateGrapeVariety(ctx context.Context, name, description, by string) (wine.GrapeVariety, error)
	CreateCountry(ctx context.Context, name, isoCode, description, by string) (wine.Country, error)
	UpdateCountry(ctx context.Context, countryID int64, name, isoCode, description string, isActive bool, by string) (wine.Country, error)
	DeleteCountry(ctx context.Context, countryID int64) error
	CreateRegion(ctx context.Context, arg wine.Region, by string) (wine.Region, error)
	UpdateRegion(ctx context.Context, regionID, countryID int64, name, description string, isActive bool, by string) (wine.Region, error)
	DeleteRegion(ctx context.Context, regionID int64) error
	CreateType(ctx context.Context, name, description, by string) (wine.Type, error)
	UpdateType(ctx context.Context, typeID int64, name, description string, isActive bool, by string) (wine.Type, error)
	DeleteType(ctx context.Context, typeID int64) error
	UpdateVintage(ctx context.Context, vintageID int64, year int32, description string, isActive bool, by string) (wine.Vintage, error)
	DeleteVintage(ctx context.Context, vintageID int64) error
	UpdateGrapeVariety(ctx context.Context, grapeVarietyID int64, name, description string, isActive bool, by string) (wine.GrapeVariety, error)
	DeleteGrapeVariety(ctx context.Context, grapeVarietyID int64) error
}

// WineService is the subset of *wine.Service used by the resolver.
type WineService interface {
	BottleReader
	BottleWriter
	WineCatalogAdmin
}

var _ WineService = (*wine.Service)(nil)

// AIService is the subset of *ai.Service used by the resolver. Ask and
// the suggesters are scoped by the caller's identity — tools see only
// that user's household.
type AIService interface {
	Available() bool
	Ask(ctx context.Context, userID, householdID int64, question string) (ai.Answer, error)
	SuggestMeals(ctx context.Context, userID, householdID, mealPlanID int64, maxSuggestions int) ([]ai.MealSuggestion, error)
	SuggestEventFixes(ctx context.Context, userID, householdID, foodEventID int64, maxSuggestions int) ([]ai.EventFix, error)
	// Sommelier/bartender suggestions — the resolver age-gates these; the
	// service itself stays household-scoped and read-only.
	SuggestPairings(ctx context.Context, userID, householdID, recipeID int64, maxSuggestions int) ([]ai.PairingSuggestion, error)
	SuggestCocktails(ctx context.Context, userID, householdID int64, maxSuggestions int, inStockOnly bool) ([]ai.CocktailSuggestion, error)
	// Allergen flag proposals — validated against the recipe context and
	// registry; the resolver persists them to the review queue.
	SuggestAllergens(ctx context.Context, userID, householdID, recipeID int64, maxSuggestions int) ([]ai.AllergenFlagProposal, error)
	// Client-side inference surface: the same read-only tool catalog and
	// prompts the server provider sees, for on-device agents. CallTool and
	// PrepareRequest stay household-scoped and read-only.
	ToolSpecs() []llm.ToolSpec
	CallTool(ctx context.Context, userID, householdID int64, name string, args json.RawMessage) (string, error)
	Prompt(name string) (string, bool)
	PrepareRequest(ctx context.Context, userID, householdID int64, name string, params json.RawMessage) (*ai.PreparedRequest, error)
}

var _ AIService = (*ai.Service)(nil)

// ShoppingLinkClient creates a shareable shopping-list link with an
// external shopper provider (the Instacart Developer Platform
// products_link endpoint). A nil client means the deployment has no
// shopper integration configured; shopperProviders reports an empty
// list and createShoppingLink fails with UNAVAILABLE.
type ShoppingLinkClient interface {
	CreateShoppingList(ctx context.Context, req instacartclient.ShoppingListRequest) (string, error)
}

var _ ShoppingLinkClient = (*instacartclient.Client)(nil)
