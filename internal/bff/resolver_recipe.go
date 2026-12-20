package bff

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/JRAdams472/LENA2/internal/analytics"
	"github.com/JRAdams472/LENA2/internal/household"
	"github.com/JRAdams472/LENA2/internal/inventory"
	"github.com/JRAdams472/LENA2/internal/platform/currentuser"
	"github.com/JRAdams472/LENA2/internal/platform/domainerr"
	"github.com/JRAdams472/LENA2/internal/recipe"
	"github.com/graph-gophers/graphql-go"
)

// Recipe resolves a single recipe by ID.
// recipeVisibleTo is the visibility rule of LEN-252 in one place: public
// rows (no owning household) are visible to everyone; household rows only
// to members of that household. Zero household matches nothing private.
func recipeVisibleTo(rec recipe.Recipe, householdID int64) bool {
	return rec.HouseholdID == nil || *rec.HouseholdID == householdID
}

// errRecipeInvisible mirrors the not-found behavior of a nonexistent id —
// cross-household rows must be indistinguishable from missing ones.
func errRecipeInvisible() error {
	return badInputf("recipe not found")
}

// requireVisibleRecipe fetches a recipe by id and enforces household
// visibility — mutations that accept a client-supplied recipe id must go
// through here so a private recipe of another household is
// indistinguishable from a nonexistent one (ids are sequential, so an
// unchecked reference is both an existence oracle and a content oracle).
func (r *Resolver) requireVisibleRecipe(ctx context.Context, id, householdID int64) (recipe.Recipe, error) {
	rec, err := r.RecipeService.GetRecipeByID(ctx, id)
	if err != nil {
		return recipe.Recipe{}, err
	}
	if !recipeVisibleTo(rec, householdID) {
		return recipe.Recipe{}, errRecipeInvisible()
	}
	return rec, nil
}

// Recipe resolves a single recipe by ID.
func (r *Resolver) Recipe(ctx context.Context, args struct{ ID graphql.ID }) (*recipeResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	rec, err := r.RecipeService.GetRecipeByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if !recipeVisibleTo(rec, u.HouseholdID) {
		return nil, errRecipeInvisible()
	}
	// Single-recipe reads preload the same child graph as list pages so
	// nested field resolvers never fall back to a query per row.
	rc, err := loadRecipeChildren(ctx, r.childLoaders(), u.UserID, u.HouseholdID, []int64{id}, nil, nil)
	if err != nil {
		return nil, err
	}
	if err := loadRecipeSelectionCounts(ctx, r.AnalyticsService, u.UserID, []int64{id}, rc); err != nil {
		return nil, err
	}
	return &recipeResolver{inv: r.InventoryService, rec: r.RecipeService, up: r.UserPrefsService, user: u, recipe: rec, rc: rc, as: asOfRecipeChildren(rc)}, nil
}

// ScaledRecipe resolves a recipe with its ingredient quantities scaled to the
// requested number of servings. The recipe itself is not modified.
func (r *Resolver) ScaledRecipe(ctx context.Context, args struct {
	ID       graphql.ID
	Servings int32
}) (*recipeResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	if args.Servings <= 0 {
		return nil, badInputf(msgServingsPositive)
	}

	scaled, err := r.RecipeService.ScaleRecipeEffective(ctx, id, u.HouseholdID, args.Servings)
	if err != nil {
		return nil, err
	}
	if !recipeVisibleTo(scaled.Recipe, u.HouseholdID) {
		return nil, errRecipeInvisible()
	}

	rc := &recipeChildren{
		itemsBy:      make(map[int64][]recipe.RecipeItem),
		stepsBy:      make(map[int64][]recipe.RecipeStep),
		favorites:    make(map[int64]bool),
		items:        make(map[int64]inventory.Item),
		ingredients:  make(map[int64]inventory.Ingredient),
		units:        make(map[int64]inventory.Unit),
		recipeCounts: make(map[int64]countPair),
		myRatings:    make(map[int64]int16),
		summaries:    make(map[int64]recipe.RatingSummary),
	}
	if err := loadRecipeSelectionCounts(ctx, r.AnalyticsService, u.UserID, []int64{scaled.Recipe.RecipeID}, rc); err != nil {
		return nil, err
	}
	if err := loadRecipeRatings(ctx, r.RecipeService, u.UserID, []int64{scaled.Recipe.RecipeID}, rc); err != nil {
		return nil, err
	}
	rc.itemsBy[scaled.Recipe.RecipeID] = scaled.Items
	rc.stepsBy[scaled.Recipe.RecipeID] = scaled.Steps
	// Surface the delta so scaledRecipe.householdDelta still resolves;
	// view: canonical on a scaled recipe returns the same scaled lines.
	if d, err := r.RecipeService.GetRecipeDelta(ctx, scaled.Recipe.RecipeID, u.HouseholdID); err != nil {
		return nil, err
	} else if d != nil {
		rc.deltas = map[int64]*recipe.RecipeDelta{scaled.Recipe.RecipeID: d}
	}
	fav, err := r.UserPrefsService.GetRecipeFavorite(ctx, u.UserID, scaled.Recipe.RecipeID)
	if err != nil && !errors.Is(err, domainerr.ErrNotFound) {
		return nil, err
	}
	rc.favorites[scaled.Recipe.RecipeID] = fav.IsFavorite

	// Reuse the shared inventory-child loader so scaledRecipe.items.item
	// and friends never degrade to per-row queries.
	if err := loadRecipeInventoryChildren(ctx, r.childLoaders(), rc, u.HouseholdID, nil, nil); err != nil {
		return nil, err
	}

	return &recipeResolver{
		inv:    r.InventoryService,
		rec:    r.RecipeService,
		up:     r.UserPrefsService,
		user:   u,
		recipe: scaled.Recipe,
		rc:     rc,
		as:     asOfRecipeChildren(rc),
	}, nil
}

// Recipes resolves a paginated list of active recipes. Optional filters
// (search text, faceted category IDs, favorites) narrow the set; results are
// engagement-ranked — favorites, then household-used, then personally
// viewed, then searched — with in-tier order following signal strength.
// searchMode=semantic instead embeds the search text and ranks embedded
// recipes by cosine distance blended with a small engagement bump.
func (r *Resolver) Recipes(ctx context.Context, args struct {
	Page        int32
	PageSize    int32
	Search      *string
	CategoryIDs *[]graphql.ID
	IsFavorite  *bool
	MealType    *string
	SearchMode  string
	Sort        *string
	SortDesc    *bool
	// HouseholdOnly narrows the listing to the caller's own household
	// recipes — the web "Household" filter switch (LEN-252).
	HouseholdOnly *bool
}) (*recipePageResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, pageSize := pageArgs(args.Page, args.PageSize)
	sortKey, sortDesc, err := sortArgs(args.Sort, args.SortDesc, "name", "totalTime")
	if err != nil {
		return nil, err
	}

	search := recipe.RecipeSearch{
		Active:        true,
		HouseholdID:   u.HouseholdID,
		HouseholdOnly: args.HouseholdOnly != nil && *args.HouseholdOnly,
		Sort:          sortKey,
		SortDesc:      sortDesc,
		Limit:         pageSize,
		Offset:        (page - 1) * pageSize,
	}
	if args.Search != nil {
		search.Search = strings.TrimSpace(*args.Search)
	}
	if args.CategoryIDs != nil {
		ids, err := parseIDs(*args.CategoryIDs)
		if err != nil {
			return nil, err
		}
		search.CategoryIDs = ids
	}

	r.applyEngagementFilters(ctx, u, &search, args.MealType, args.IsFavorite)

	recipes, total, err := r.runRecipeSearch(ctx, search, recipeSearchMode(args.SearchMode))
	if err != nil {
		return nil, err
	}
	recipeIDs := distinctIDs(recipes, func(rp recipe.Recipe) *int64 { return &rp.RecipeID })
	rc, err := loadRecipeChildren(ctx, r.childLoaders(), u.UserID, u.HouseholdID, recipeIDs, nil, nil)
	if err != nil {
		return nil, err
	}
	if err := loadRecipeSelectionCounts(ctx, r.AnalyticsService, u.UserID, recipeIDs, rc); err != nil {
		return nil, err
	}
	return &recipePageResolver{inv: r.InventoryService, rec: r.RecipeService, up: r.UserPrefsService, user: u, recipes: recipes, rc: rc, page: page, pageSize: pageSize, total: int64ToInt32(total)}, nil
}

// applyEngagementFilters folds the caller's analytics, favorites and
// meal-type signals into the search. Engagement ranking inputs arrive
// pre-sorted by signal strength so array_position doubles as the in-tier
// tiebreaker; service failures degrade to name order rather than failing
// the listing.
func (r *Resolver) applyEngagementFilters(ctx context.Context, u currentuser.User, search *recipe.RecipeSearch, mealType *string, isFavorite *bool) {
	if r.AnalyticsService != nil {
		if eng, err := r.AnalyticsService.RecipeEngagementSets(ctx, u.UserID, u.HouseholdID); err == nil {
			search.UsedIDs = eng.UsedIDs
			search.ViewedIDs = eng.ViewedIDs
			search.SearchTerms = eng.SearchTerms
		}
	}
	var favoriteIDs []int64
	if r.UserPrefsService != nil {
		if ids, err := r.UserPrefsService.ListFavoriteRecipeIDs(ctx, u.UserID); err == nil {
			favoriteIDs = ids
		}
	}
	search.FavoriteIDs = favoriteIDs
	if mealType != nil {
		if id, err := r.courseCategoryID(ctx, *mealType); err == nil && id != nil {
			search.CourseBoostID = id
		}
	}
	if isFavorite != nil {
		if *isFavorite {
			search.IncludeIDs = favoriteIDs
		} else {
			search.ExcludeIDs = favoriteIDs
		}
	}
}

// runRecipeSearch dispatches to embedding-ranked semantic search or the
// keyword path, returning page rows plus the total hit count.
func (r *Resolver) runRecipeSearch(ctx context.Context, search recipe.RecipeSearch, mode string) ([]recipe.Recipe, int64, error) {
	if mode != recipeSearchModeSemantic || search.Search == "" {
		recipes, err := r.RecipeService.SearchRecipes(ctx, search)
		if err != nil {
			return nil, 0, err
		}
		total, err := r.RecipeService.CountSearchRecipes(ctx, search)
		return recipes, total, err
	}
	return r.runSemanticSearch(ctx, search)
}

// runSemanticSearch embeds the search text and ranks by cosine distance
// blended with the engagement bump.
func (r *Resolver) runSemanticSearch(ctx context.Context, search recipe.RecipeSearch) ([]recipe.Recipe, int64, error) {
	if r.RecipeEmbedder == nil {
		return nil, 0, errUnavailablef("semantic search isn't available on this deployment")
	}
	vec, err := r.RecipeEmbedder.EmbedQuery(ctx, search.Search)
	if err != nil {
		return nil, 0, errUnavailablef("semantic search isn't available on this deployment")
	}
	semantic := recipe.SemanticSearch{
		Active:        search.Active,
		HouseholdID:   search.HouseholdID,
		HouseholdOnly: search.HouseholdOnly,
		CategoryIDs:   search.CategoryIDs,
		IncludeIDs:    search.IncludeIDs,
		ExcludeIDs:    search.ExcludeIDs,
		FavoriteIDs:   search.FavoriteIDs,
		UsedIDs:       search.UsedIDs,
		ViewedIDs:     search.ViewedIDs,
		Limit:         search.Limit,
		Offset:        search.Offset,
		QueryVector:   vec,
	}
	results, err := r.RecipeService.SearchRecipesSemantic(ctx, semantic)
	if err != nil {
		return nil, 0, err
	}
	recipes := make([]recipe.Recipe, len(results))
	for i, res := range results {
		recipes[i] = res.Recipe
	}
	total, err := r.RecipeService.CountSearchRecipesSemantic(ctx, semantic)
	if err != nil {
		return nil, 0, err
	}
	return recipes, total, nil
}

// recipeSearchModeSemantic is the schema enum value that switches the
// recipes query from name-LIKE to embedding-distance ranking.
const recipeSearchModeSemantic = "semantic"

// recipeSearchMode normalizes the enum arg; unknown/empty values fall back
// to keyword behavior.
func recipeSearchMode(mode string) string {
	return strings.ToLower(strings.TrimSpace(mode))
}

// SemanticSearchAvailable reports whether recipe embeddings are configured.
// Clients gate the semantic search toggle on this instead of erroring on
// first use.
func (r *Resolver) SemanticSearchAvailable(ctx context.Context) (bool, error) {
	if _, err := userFromContext(ctx); err != nil {
		return false, err
	}
	return r.RecipeEmbedder != nil, nil
}

// parseRecipeChildren converts GraphQL recipe items/steps into service
// types so the service can persist them inside one transaction. Unit names
// are resolved to unit IDs via the shared unit catalog; unknown units are
// rejected.
// parseRecipeItemIDs extracts the optional item/ingredient IDs from each
// input line — at least one is required per line — and lists the
// brand-only item IDs for ingredient resolution.
func parseRecipeItemIDs(items []recipeItemInput) (itemIDs, ingredientIDs []*int64, brandOnly []int64, err error) {
	itemIDs = make([]*int64, len(items))
	ingredientIDs = make([]*int64, len(items))
	for i, ri := range items {
		itemIDs[i], err = optionalID(ri.ItemID)
		if err != nil {
			return nil, nil, nil, err
		}
		ingredientIDs[i], err = optionalID(ri.IngredientID)
		if err != nil {
			return nil, nil, nil, err
		}
		if itemIDs[i] == nil && ingredientIDs[i] == nil {
			return nil, nil, nil, badInputf("recipe item requires itemId or ingredientId")
		}
		if ingredientIDs[i] == nil {
			brandOnly = append(brandOnly, *itemIDs[i])
		}
	}
	return itemIDs, ingredientIDs, brandOnly, nil
}

// resolveBrandOnlyIngredients batch-resolves brand-only inputs to their
// linked ingredient so grocery aggregation keys them correctly. Unlinked
// items stay brand-only — the link may not exist yet.
func resolveBrandOnlyIngredients(ctx context.Context, inv ItemReader, brandOnly []int64) (map[int64]*int64, error) {
	if len(brandOnly) == 0 || inv == nil {
		return nil, nil
	}
	householdID := int64(0)
	if u, ok := currentuser.FromContext(ctx); ok {
		householdID = u.HouseholdID
	}
	return inv.ResolveItemIngredients(ctx, householdID, brandOnly)
}

// buildRecipeItems materializes the service rows, filling brand-only
// ingredient links from the resolved map.
func buildRecipeItems(ctx context.Context, inv ItemReader, items []recipeItemInput, itemIDs, ingredientIDs []*int64, resolved map[int64]*int64) ([]recipe.RecipeItem, error) {
	out := make([]recipe.RecipeItem, 0, len(items))
	for i, ri := range items {
		ingredientID := ingredientIDs[i]
		if ingredientID == nil {
			ingredientID = resolved[*itemIDs[i]]
		}
		unitID, err := resolveUnitID(ctx, inv, ri.Unit)
		if err != nil {
			return nil, err
		}
		if ri.Quantity <= 0 {
			return nil, badInputf("item quantity must be positive")
		}
		out = append(out, recipe.RecipeItem{
			ItemID:       itemIDs[i],
			IngredientID: ingredientID,
			Quantity:     ri.Quantity,
			UnitID:       unitID,
			SectionName:  derefString(ri.Section),
			DisplayOrder: int32Value(ri.DisplayOrder),
			Notes:        derefString(ri.Notes),
			IsOptional:   boolValue(ri.IsOptional),
		})
	}
	return out, nil
}

// buildRecipeSteps materializes the service rows, rejecting negative
// durations.
func buildRecipeSteps(steps []recipeStepInput) ([]recipe.RecipeStep, error) {
	out := make([]recipe.RecipeStep, 0, len(steps))
	for _, rs := range steps {
		if rs.DurationMinutes != nil && *rs.DurationMinutes < 0 {
			return nil, badInputf("step %d durationMinutes must not be negative", rs.StepNumber)
		}
		out = append(out, recipe.RecipeStep{
			StepNumber:          rs.StepNumber,
			Instruction:         rs.Instruction,
			DurationMinutes:     rs.DurationMinutes,
			StepType:            derefString(rs.StepType),
			IsPassive:           boolValue(rs.IsPassive),
			DependsOnStepNumber: rs.DependsOnStepNumber,
			Appliance:           derefString(rs.Appliance),
		})
	}
	return out, nil
}

func parseRecipeChildren(ctx context.Context, inv ItemReader, items []recipeItemInput, steps []recipeStepInput) ([]recipe.RecipeItem, []recipe.RecipeStep, error) {
	itemIDs, ingredientIDs, brandOnly, err := parseRecipeItemIDs(items)
	if err != nil {
		return nil, nil, err
	}
	resolved, err := resolveBrandOnlyIngredients(ctx, inv, brandOnly)
	if err != nil {
		return nil, nil, err
	}
	outItems, err := buildRecipeItems(ctx, inv, items, itemIDs, ingredientIDs, resolved)
	if err != nil {
		return nil, nil, err
	}
	outSteps, err := buildRecipeSteps(steps)
	if err != nil {
		return nil, nil, err
	}
	return outItems, outSteps, nil
}

// parseCategoryIDs converts the optional input ID list; nil in → nil out.
func parseCategoryIDs(ids *[]graphql.ID) ([]int64, error) {
	if ids == nil {
		return nil, nil
	}
	return parseIDs(*ids)
}

// CreateRecipe creates a new recipe and its items/steps atomically.
func (r *Resolver) CreateRecipe(ctx context.Context, args struct{ Input createRecipeInput }) (*recipeResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	if s := args.Input.Servings; s != nil && *s <= 0 {
		return nil, badInputf(msgServingsPositive)
	}
	items, steps, err := parseRecipeChildren(ctx, r.InventoryService, args.Input.Items, args.Input.Steps)
	if err != nil {
		return nil, err
	}
	if err := r.screenRecipeText(args.Input); err != nil {
		return nil, err
	}
	categoryIDs, err := parseCategoryIDs(args.Input.CategoryIDs)
	if err != nil {
		return nil, err
	}
	newRecipe := recipe.Recipe{
		Name:            args.Input.Name,
		Description:     derefString(args.Input.Description),
		Servings:        args.Input.Servings,
		PrepTimeMinutes: args.Input.PrepTimeMinutes,
		CookTimeMinutes: args.Input.CookTimeMinutes,
		IsActive:        true,
	}
	if !u.IsAdmin {
		// Members create only into their own household, always private —
		// the public path is the approval pipeline (LEN-256), never a
		// create-time flag.
		newRecipe.HouseholdID = &u.HouseholdID
	}
	var rec recipe.Recipe
	err = r.unitOfWork().InTx(ctx, func(ctx context.Context) error {
		var err error
		rec, err = r.RecipeService.CreateRecipeWithChildren(ctx, newRecipe, items, steps, u.Email)
		if err != nil {
			return err
		}
		if len(categoryIDs) > 0 {
			return r.RecipeService.SetRecipeCategories(ctx, rec.RecipeID, categoryIDs, u.Email)
		}
		return nil
	})
	if err != nil {
		return nil, recipeWriteError(err)
	}
	r.recordEventAsync(u.UserID, u.Email, analytics.Event{
		EventType:  analytics.EventRecipeCreated,
		EntityType: analytics.EntityRecipe,
		EntityID:   rec.RecipeID,
	})
	r.computeOverlapAsync(rec.RecipeID)
	r.refreshEmbeddingAsync(rec.RecipeID)
	return &recipeResolver{inv: r.InventoryService, rec: r.RecipeService, up: r.UserPrefsService, user: u, recipe: rec, as: r.allergySrc(u)}, nil
}

// UpdateRecipe modifies an existing recipe and replaces its items/steps
// atomically. Omitted scalar fields keep their current values.
func (r *Resolver) UpdateRecipe(ctx context.Context, args struct {
	ID    graphql.ID
	Input createRecipeInput
}) (*recipeResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	existing, err := r.RecipeService.GetRecipeByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := checkRecipeWriteAccess(u, existing); err != nil {
		return nil, err
	}
	patch, err := mergeRecipePatch(existing, args.Input)
	if err != nil {
		return nil, err
	}
	items, steps, err := parseRecipeChildren(ctx, r.InventoryService, args.Input.Items, args.Input.Steps)
	if err != nil {
		return nil, err
	}
	if err := r.screenRecipeText(args.Input); err != nil {
		return nil, err
	}
	categoryIDs, err := parseCategoryIDs(args.Input.CategoryIDs)
	if err != nil {
		return nil, err
	}
	err = r.unitOfWork().InTx(ctx, func(ctx context.Context) error {
		if err := r.RecipeService.UpdateRecipeWithChildren(ctx, id, patch, items, steps, u.Email); err != nil {
			return err
		}
		if categoryIDs != nil {
			return r.RecipeService.SetRecipeCategories(ctx, id, categoryIDs, u.Email)
		}
		return nil
	})
	if err != nil {
		return nil, recipeWriteError(err)
	}
	updated, err := r.RecipeService.GetRecipeByID(ctx, id)
	if err != nil {
		return nil, err
	}
	r.refreshEmbeddingAsync(id)
	return &recipeResolver{inv: r.InventoryService, rec: r.RecipeService, up: r.UserPrefsService, user: u, recipe: updated, as: r.allergySrc(u)}, nil
}

// recipeWriteError maps a service-layer write failure to a client-safe
// error: unique name violations become CONFLICT.
func recipeWriteError(err error) error {
	if errors.Is(err, domainerr.ErrConflict) {
		return &clientError{msg: "a recipe with that name already exists", code: codeConflict}
	}
	return err
}

// mergeRecipePatch applies a PATCH-style input over the existing recipe:
// empty/unset input fields keep their current values.
func mergeRecipePatch(existing recipe.Recipe, in createRecipeInput) (recipe.Recipe, error) {
	patch := existing
	patch.RecipeID = 0 // identity is passed separately to UpdateRecipeWithChildren
	if in.Name != "" {
		patch.Name = in.Name
	}
	patch.Description = coalesce(existing.Description, in.Description)
	patch.PrepTimeMinutes = coalescePtr(existing.PrepTimeMinutes, in.PrepTimeMinutes)
	patch.CookTimeMinutes = coalescePtr(existing.CookTimeMinutes, in.CookTimeMinutes)
	if in.Servings != nil {
		if *in.Servings <= 0 {
			return patch, badInputf(msgServingsPositive)
		}
		patch.Servings = in.Servings
	}
	return patch, nil
}

// DeleteRecipe removes a recipe. Members may delete only recipes their
// household owns and only while the recipe is not pending review; admins
// are unrestricted.
func (r *Resolver) DeleteRecipe(ctx context.Context, args struct{ ID graphql.ID }) (bool, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return false, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return false, err
	}
	if !u.IsAdmin {
		existing, err := r.RecipeService.GetRecipeByID(ctx, id)
		if err != nil {
			return false, err
		}
		if err := checkRecipeWriteAccess(u, existing); err != nil {
			return false, err
		}
	}
	if err := r.RecipeService.DeleteRecipe(ctx, id); err != nil {
		return false, err
	}
	return true, nil
}

// SubmitRecipeForApproval sends the household's private (or previously
// rejected) recipe into the admin review queue (LEN-256). Members may
// submit only their own household's recipes; a public recipe has nothing
// to submit. While pending the recipe is edit-locked (checkRecipeWriteAccess)
// until the admin decides or the household rescinds.
func (r *Resolver) SubmitRecipeForApproval(ctx context.Context, args struct{ ID graphql.ID }) (*recipeResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	existing, err := r.RecipeService.GetRecipeByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if existing.HouseholdID == nil {
		return nil, badInputf("recipe %d is already public", id)
	}
	if !u.IsAdmin && *existing.HouseholdID != u.HouseholdID {
		return nil, errRecipeInvisible()
	}
	householdID := *existing.HouseholdID
	if err := r.RecipeService.SubmitRecipeForApproval(ctx, id, householdID, u.UserID, u.Email); err != nil {
		if errors.Is(err, domainerr.ErrNotFound) {
			return nil, badInputf("recipe %d is not in a submittable state", id)
		}
		return nil, err
	}
	updated, err := r.RecipeService.GetRecipeByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return &recipeResolver{inv: r.InventoryService, rec: r.RecipeService, up: r.UserPrefsService, user: u, recipe: updated, as: r.allergySrc(u)}, nil
}

// RescindRecipeSubmission pulls the household's pending submission back to
// private — the edit-lock escape hatch.
func (r *Resolver) RescindRecipeSubmission(ctx context.Context, args struct{ ID graphql.ID }) (*recipeResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	existing, err := r.RecipeService.GetRecipeByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if existing.HouseholdID == nil {
		return nil, badInputf("recipe %d is public", id)
	}
	if !u.IsAdmin && *existing.HouseholdID != u.HouseholdID {
		return nil, errRecipeInvisible()
	}
	if err := r.RecipeService.RescindRecipeSubmission(ctx, id, *existing.HouseholdID, u.Email); err != nil {
		if errors.Is(err, domainerr.ErrNotFound) {
			return nil, badInputf("recipe %d is not pending review", id)
		}
		return nil, err
	}
	updated, err := r.RecipeService.GetRecipeByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return &recipeResolver{inv: r.InventoryService, rec: r.RecipeService, up: r.UserPrefsService, user: u, recipe: updated, as: r.allergySrc(u)}, nil
}

// ApproveRecipe converts a pending household recipe to public canonical in
// place: the row keeps its identity, so meal slots, event copies, and
// grocery references survive the transition untouched. The submitter is
// notified inside the same transaction.
func (r *Resolver) ApproveRecipe(ctx context.Context, args struct{ ID graphql.ID }) (*recipeResolver, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	existing, err := r.RecipeService.GetRecipeByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if existing.Status != recipe.RecipeStatusPending {
		return nil, badInputf("recipe %d is not pending review", id)
	}
	err = r.unitOfWork().InTx(ctx, func(ctx context.Context) error {
		if err := r.RecipeService.ApproveRecipe(ctx, id, u.UserID, u.Email); err != nil {
			return err
		}
		return r.notifyRecipeDecision(ctx, existing, u, household.KindRecipeApproved, "")
	})
	if err != nil {
		if errors.Is(err, domainerr.ErrConflict) {
			return nil, &clientError{
				msg:  "a public recipe with that name already exists — rename this recipe before approving",
				code: codeConflict,
			}
		}
		return nil, err
	}
	updated, err := r.RecipeService.GetRecipeByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return &recipeResolver{inv: r.InventoryService, rec: r.RecipeService, up: r.UserPrefsService, user: u, recipe: updated, as: r.allergySrc(u)}, nil
}

// RejectRecipe returns a pending recipe to its household with the admin's
// feedback; the row stays household-visible and editable so the member can
// fix and resubmit.
func (r *Resolver) RejectRecipe(ctx context.Context, args struct {
	ID     graphql.ID
	Reason string
}) (*recipeResolver, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	reason := strings.TrimSpace(args.Reason)
	if reason == "" {
		return nil, badInputf("rejection reason is required")
	}
	existing, err := r.RecipeService.GetRecipeByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if existing.Status != recipe.RecipeStatusPending {
		return nil, badInputf("recipe %d is not pending review", id)
	}
	err = r.unitOfWork().InTx(ctx, func(ctx context.Context) error {
		if err := r.RecipeService.RejectRecipe(ctx, id, u.UserID, reason, u.Email); err != nil {
			return err
		}
		return r.notifyRecipeDecision(ctx, existing, u, household.KindRecipeRejected, reason)
	})
	if err != nil {
		return nil, err
	}
	updated, err := r.RecipeService.GetRecipeByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return &recipeResolver{inv: r.InventoryService, rec: r.RecipeService, up: r.UserPrefsService, user: u, recipe: updated, as: r.allergySrc(u)}, nil
}

// notifyRecipeDecision tells the submission's author how the review ended.
// The notice is user-directed — it concerns the submitter personally, not
// the household — so it writes user-global (nil household) and active-
// household feed scoping can never hide it.
func (r *Resolver) notifyRecipeDecision(ctx context.Context, rec recipe.Recipe, admin currentuser.User, kind household.NotificationKind, reason string) error {
	if rec.SubmittedByUserID == nil {
		return nil
	}
	title := "Recipe approved: " + rec.Name
	body := "Your recipe is now part of the public catalog — every household can cook it."
	if kind == household.KindRecipeRejected {
		title = "Recipe rejected: " + rec.Name
		body = reason
	}
	return r.HouseholdService.CreateRecipeNotification(ctx, *rec.SubmittedByUserID, kind, nil, &admin.UserID, &rec.RecipeID, title, body)
}

// PendingRecipes is the admin review queue for member submissions
// (LEN-256), oldest first — it converges visually with the scan-import
// queue on the web pending-review surface but stays a separate data flow.
func (r *Resolver) PendingRecipes(ctx context.Context, args struct {
	Page     int32
	PageSize int32
}) (*recipePageResolver, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return nil, err
	}
	page, pageSize := pageArgs(args.Page, args.PageSize)
	recipes, err := r.RecipeService.ListPendingRecipes(ctx, pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, err
	}
	total, err := r.RecipeService.CountPendingRecipes(ctx)
	if err != nil {
		return nil, err
	}
	recipeIDs := distinctIDs(recipes, func(rp recipe.Recipe) *int64 { return &rp.RecipeID })
	rc, err := loadRecipeChildren(ctx, r.childLoaders(), u.UserID, u.HouseholdID, recipeIDs, nil, nil)
	if err != nil {
		return nil, err
	}
	return &recipePageResolver{inv: r.InventoryService, rec: r.RecipeService, up: r.UserPrefsService, user: u, recipes: recipes, rc: rc, page: page, pageSize: pageSize, total: int64ToInt32(total)}, nil
}

// checkRecipeWriteAccess enforces the member write rules for household
// recipes (LEN-252): admins pass; everyone else may write only recipes
// their own household owns — cross-household and public rows fail exactly
// like a nonexistent id — and never while the recipe is pending review,
// where edits are locked until the admin decides or the submitter rescinds.
func checkRecipeWriteAccess(u currentuser.User, rec recipe.Recipe) error {
	if u.IsAdmin {
		return nil
	}
	if rec.HouseholdID == nil || *rec.HouseholdID != u.HouseholdID {
		return errRecipeInvisible()
	}
	if rec.Status == recipe.RecipeStatusPending {
		return badInputf("recipe is pending review and cannot be edited")
	}
	return nil
}

// screenRecipeText runs the profanity detector over every user-authored
// free-text field of a recipe write — name, description, step
// instructions, item notes and sections. A nil checker (tests wiring
// partial resolvers) screens nothing.
func (r *Resolver) screenRecipeText(in createRecipeInput) error {
	if r.ProfanityChecker == nil {
		return nil
	}
	var texts []string
	texts = append(texts, in.Name, derefString(in.Description))
	for _, st := range in.Steps {
		texts = append(texts, st.Instruction)
	}
	for _, it := range in.Items {
		texts = append(texts, derefString(it.Notes), derefString(it.Section))
	}
	for _, text := range texts {
		if text == "" {
			continue
		}
		if matched, _ := r.ProfanityChecker.Check(text); matched {
			return badInputf("recipe text failed content screening")
		}
	}
	return nil
}

// SetRecipeFavorite toggles the current user's favorite flag for a recipe.
func (r *Resolver) SetRecipeFavorite(ctx context.Context, args struct {
	RecipeID   graphql.ID
	IsFavorite bool
}) (bool, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return false, err
	}
	id, err := parseID(string(args.RecipeID))
	if err != nil {
		return false, err
	}
	if _, err := r.UserPrefsService.SetRecipeFavorite(ctx, u.UserID, id, args.IsFavorite, u.Email); err != nil {
		return false, err
	}
	return args.IsFavorite, nil
}

// RateRecipe upserts the current user's 1-5 star rating for a recipe and
// returns the recipe with fresh rating fields.
func (r *Resolver) RateRecipe(ctx context.Context, args struct {
	RecipeID graphql.ID
	Rating   int32
}) (*recipeResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.RecipeID))
	if err != nil {
		return nil, err
	}
	rating, err := checkedInt16(args.Rating, "rating", 1, 5)
	if err != nil {
		return nil, err
	}
	if _, err := r.RecipeService.SetRating(ctx, u.UserID, id, rating, u.Email); err != nil {
		return nil, err
	}
	r.recordEventAsync(u.UserID, u.Email, analytics.Event{
		EventType:  analytics.EventRatingGiven,
		EntityType: analytics.EntityRecipe,
		EntityID:   id,
	})
	rec, err := r.RecipeService.GetRecipeByID(ctx, id)
	if err != nil {
		return nil, err
	}
	rc, err := loadRecipeChildren(ctx, r.childLoaders(), u.UserID, u.HouseholdID, []int64{id}, nil, nil)
	if err != nil {
		return nil, err
	}
	if err := loadRecipeSelectionCounts(ctx, r.AnalyticsService, u.UserID, []int64{id}, rc); err != nil {
		return nil, err
	}
	return &recipeResolver{inv: r.InventoryService, rec: r.RecipeService, up: r.UserPrefsService, user: u, recipe: rec, rc: rc, as: firstSource(asOfRecipeChildren(rc), r.allergySrc(u))}, nil
}

// ClearRecipeRating removes the current user's rating for a recipe
// (un-rate). Idempotent — clearing an absent rating still succeeds.
func (r *Resolver) ClearRecipeRating(ctx context.Context, args struct {
	RecipeID graphql.ID
}) (bool, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return false, err
	}
	id, err := parseID(string(args.RecipeID))
	if err != nil {
		return false, err
	}
	if err := r.RecipeService.ClearRating(ctx, u.UserID, id); err != nil {
		return false, err
	}
	return true, nil
}

// courseCategoryName is the category group whose members double as meal
// types (Breakfast, Lunch, Dinner, ...).
const courseCategoryName = "Course"

// courseCategoryID resolves a meal_type string to its Course category id
// (case-insensitive name match). Unknown meal types yield nil, nil — the
// caller then simply skips the boost.
func (r *Resolver) courseCategoryID(ctx context.Context, mealType string) (*int64, error) {
	want := strings.ToLower(strings.TrimSpace(mealType))
	if want == "" {
		return nil, nil
	}
	groups, err := r.RecipeService.ListCategoryGroups(ctx)
	if err != nil {
		return nil, err
	}
	for _, g := range groups {
		if !strings.EqualFold(g.Name, courseCategoryName) {
			continue
		}
		cats, err := r.RecipeService.ListCategoriesByGroup(ctx, g.CategoryGroupID)
		if err != nil {
			return nil, err
		}
		for _, c := range cats {
			if strings.EqualFold(c.Name, want) {
				id := c.CategoryID
				return &id, nil
			}
		}
	}
	return nil, nil
}

// ratingRecencyMinRating is the minimum star rating for a recipe to be
// suggested under the rating_recency reason.
const ratingRecencyMinRating = 4

// RecommendedRecipes merges cached ingredient-overlap recommendations with
// live rating-recency, category-affinity, and household-trending
// suggestions. Each source is normalized to its own max so scores compare
// across reasons; dedupe keeps the best score per recipe and the result is
// sorted by score capped at limit.
func (r *Resolver) RecommendedRecipes(ctx context.Context, args struct{ Limit int32 }) ([]*recipeRecommendationResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	limit := clamp(args.Limit, 1, 50)

	var sources []recommendationSource
	// Analytics is optional — when it isn't configured the overlap,
	// affinity, and trending sources drop out and recommendations fall
	// back to rating recency alone (recipe + mealplan reads only).
	if r.AnalyticsService != nil {
		overlap, err := r.AnalyticsService.ListRecipeRecommendations(ctx, u.UserID, analytics.ReasonIngredientOverlap, limit)
		if err != nil {
			return nil, err
		}
		overlapScores := make(map[int64]float64, len(overlap))
		for _, o := range overlap {
			overlapScores[o.RecipeID] = o.Score
		}
		sources = append(sources, recommendationSource{reason: analytics.ReasonIngredientOverlap, scores: overlapScores})
	}
	recency, err := r.ratingRecencyScores(ctx, u.UserID, u.HouseholdID, limit)
	if err != nil {
		return nil, err
	}
	sources = append(sources, recommendationSource{reason: analytics.ReasonRatingRecency, scores: recency})
	if r.AnalyticsService != nil {
		affinity, err := r.categoryAffinityScores(ctx, u.HouseholdID, limit)
		if err != nil {
			return nil, err
		}
		sources = append(sources, recommendationSource{reason: analytics.ReasonCategoryAffinity, scores: affinity})
		trending, err := r.householdTrendingScores(ctx, u.HouseholdID, limit)
		if err != nil {
			return nil, err
		}
		sources = append(sources, recommendationSource{reason: analytics.ReasonHouseholdTrending, scores: trending})
	}
	recipeIDs, best := mergeRecommendations(sources, limit)

	rc, err := loadRecipeChildren(ctx, r.childLoaders(), u.UserID, u.HouseholdID, recipeIDs, nil, nil)
	if err != nil {
		return nil, err
	}
	if err := loadRecipeSelectionCounts(ctx, r.AnalyticsService, u.UserID, recipeIDs, rc); err != nil {
		return nil, err
	}
	out := make([]*recipeRecommendationResolver, 0, len(recipeIDs))
	for _, id := range recipeIDs {
		rec, ok := rc.recipes[id]
		if !ok || !recipeVisibleTo(rec, u.HouseholdID) {
			continue
		}
		out = append(out, &recipeRecommendationResolver{
			inv:    r.InventoryService,
			rec:    r.RecipeService,
			up:     r.UserPrefsService,
			user:   u,
			recipe: rec,
			reason: best[id].reason,
			score:  best[id].score,
			rc:     rc,
		})
	}
	return out, nil
}

// ratingRecencyScores computes rating-recency candidates: recipe ratings
// and meal-plan last-used dates are read from their own domains and
// combined here (A1-01 — SQL never crosses schemas). Recipes never
// planned score 1; the score decays linearly to 0 over 180 days since the
// last plan week. Returns the best `limit` scores keyed by recipe.
func (r *Resolver) ratingRecencyScores(ctx context.Context, userID, householdID int64, limit int32) (map[int64]float64, error) {
	rated, err := r.RecipeService.ListRatedAtLeast(ctx, userID, ratingRecencyMinRating)
	if err != nil {
		return nil, err
	}
	ratedIDs := distinctIDs(rated, func(rr recipe.RecipeRating) *int64 { return &rr.RecipeID })
	lastPlanned, err := r.MealPlanService.LastPlannedDates(ctx, householdID, ratedIDs)
	if err != nil {
		return nil, err
	}
	const recencyWindowDays = 180.0
	today := time.Now()
	recency := make(map[int64]float64, len(rated))
	for _, rr := range rated {
		days := recencyWindowDays
		if last, ok := lastPlanned[rr.RecipeID]; ok {
			days = today.Sub(last).Hours() / 24
		}
		recency[rr.RecipeID] = clampFloat(days/recencyWindowDays, 0, 1)
	}
	// Keep the best `limit` recency candidates — the SQL no longer limits.
	recencyIDs := make([]int64, 0, len(recency))
	for id := range recency {
		recencyIDs = append(recencyIDs, id)
	}
	slices.SortFunc(recencyIDs, func(a, b int64) int {
		if recency[a] != recency[b] {
			return cmp.Compare(recency[b], recency[a])
		}
		return cmp.Compare(a, b)
	})
	if len(recencyIDs) > int(limit) {
		recencyIDs = recencyIDs[:int(limit)]
	}
	kept := make(map[int64]float64, len(recencyIDs))
	for _, id := range recencyIDs {
		kept[id] = recency[id]
	}
	return kept, nil
}

// householdTrendingDays is the recent window for velocity comparisons, and
// householdTrendingMinRecent is the minimum events inside that window
// before a recipe counts as trending — one recent hit isn't a trend.
const (
	householdTrendingDays      = 30
	householdTrendingMinRecent = 2
)

// categoryAffinityScores converts the household's recipe usage into
// per-category affinity, then scores each active recipe by the affinity of
// its categories. Recipes share categories with what the household already
// cooks, so the reason reads as "matches your household's tastes".
func (r *Resolver) categoryAffinityScores(ctx context.Context, householdID int64, limit int32) (map[int64]float64, error) {
	usage, err := r.AnalyticsService.HouseholdRecipeUsage(ctx, householdID)
	if err != nil {
		return nil, err
	}
	if len(usage) == 0 {
		return map[int64]float64{}, nil
	}
	recipes, err := r.RecipeService.ListRecipes(ctx, householdID, true, 5000, 0, false)
	if err != nil {
		return nil, err
	}
	idSet := make(map[int64]bool, len(recipes)+len(usage))
	for _, rp := range recipes {
		idSet[rp.RecipeID] = true
	}
	for id := range usage {
		idSet[id] = true
	}
	ids := make([]int64, 0, len(idSet))
	for id := range idSet {
		ids = append(ids, id)
	}
	cats, err := r.RecipeService.ListCategoriesForRecipes(ctx, ids)
	if err != nil {
		return nil, err
	}
	catHits := make(map[int64]int64)
	for recipeID, hits := range usage {
		for _, c := range cats[recipeID] {
			catHits[c.CategoryID] += hits
		}
	}
	scores := make(map[int64]float64)
	for _, rp := range recipes {
		var s float64
		for _, c := range cats[rp.RecipeID] {
			s += float64(catHits[c.CategoryID])
		}
		if s > 0 {
			scores[rp.RecipeID] = s
		}
	}
	return normalizeScores(topScoredIDs(scores, limit)), nil
}

// householdTrendingScores finds recipes whose recent event velocity
// outpaces their own lifetime rate for the household — a rising signal,
// not just a popular one.
func (r *Resolver) householdTrendingScores(ctx context.Context, householdID int64, limit int32) (map[int64]float64, error) {
	velocities, err := r.AnalyticsService.HouseholdRecipeVelocities(ctx, householdID, householdTrendingDays)
	if err != nil {
		return nil, err
	}
	scores := make(map[int64]float64)
	for _, v := range velocities {
		if v.RecentCount < householdTrendingMinRecent || v.AgeDays <= householdTrendingDays {
			continue
		}
		recentRate := float64(v.RecentCount) / householdTrendingDays
		lifeRate := float64(v.TotalCount) / v.AgeDays
		if recentRate > lifeRate {
			scores[v.RecipeID] = recentRate / lifeRate
		}
	}
	return normalizeScores(topScoredIDs(scores, limit)), nil
}

// normalizeScores rescales a score map to [0,1] by its max so unbounded
// signals merge comparably against the [0,1] overlap/recency sources.
func normalizeScores(scores map[int64]float64) map[int64]float64 {
	var peak float64
	for _, s := range scores {
		if s > peak {
			peak = s
		}
	}
	if peak <= 0 {
		return scores
	}
	for id, s := range scores {
		scores[id] = s / peak
	}
	return scores
}

// topScoredIDs trims a score map to its top `limit` entries (score desc,
// id asc) so downstream merge work stays bounded.
func topScoredIDs(scores map[int64]float64, limit int32) map[int64]float64 {
	if len(scores) <= int(limit) {
		return scores
	}
	ids := make([]int64, 0, len(scores))
	for id := range scores {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b int64) int {
		if scores[a] != scores[b] {
			return cmp.Compare(scores[b], scores[a])
		}
		return cmp.Compare(a, b)
	})
	out := make(map[int64]float64, int(limit))
	for _, id := range ids[:int(limit)] {
		out[id] = scores[id]
	}
	return out
}

// scoredRec pairs a recommendation reason with its score.
type scoredRec struct {
	reason string
	score  float64
}

// recommendationSource is one scored candidate set: a reason plus scores
// keyed by recipe. Every source reports on a [0,1] scale — unbounded
// signals (hit sums, velocity ratios) are max-normalized by their scorer
// before they reach this merge.
type recommendationSource struct {
	reason string
	scores map[int64]float64
}

// mergeRecommendations keeps the best score (and its reason) per recipe —
// earlier sources win ties — and returns recipe IDs sorted by score
// (ties by id) capped at limit.
func mergeRecommendations(sources []recommendationSource, limit int32) ([]int64, map[int64]scoredRec) {
	best := make(map[int64]scoredRec)
	for _, src := range sources {
		for recipeID, score := range src.scores {
			if cur, ok := best[recipeID]; !ok || score > cur.score {
				best[recipeID] = scoredRec{reason: src.reason, score: score}
			}
		}
	}
	recipeIDs := make([]int64, 0, len(best))
	for id := range best {
		recipeIDs = append(recipeIDs, id)
	}
	slices.SortFunc(recipeIDs, func(a, b int64) int {
		if best[a].score != best[b].score {
			return cmp.Compare(best[b].score, best[a].score)
		}
		return cmp.Compare(a, b)
	})
	if limit >= 0 && len(recipeIDs) > int(limit) {
		recipeIDs = recipeIDs[:int(limit)]
	}
	return recipeIDs, best
}

type recipeRecommendationResolver struct {
	inv    ItemReader
	rec    RecipeService
	up     UserPrefsService
	user   currentuser.User
	recipe recipe.Recipe
	reason string
	score  float64
	rc     *recipeChildren
}

func (r *recipeRecommendationResolver) Recipe() *recipeResolver {
	return &recipeResolver{inv: r.inv, rec: r.rec, up: r.up, user: r.user, recipe: r.recipe, rc: r.rc, as: asOfRecipeChildren(r.rc)}
}

func (r *recipeRecommendationResolver) Reason() string { return r.reason }

func (r *recipeRecommendationResolver) Score() float64 { return r.score }

// recipeResolver resolves Recipe fields. When rc is non-nil its
// batch-loaded maps are used instead of per-recipe service calls.
type recipeResolver struct {
	inv           ItemReader
	rec           RecipeService
	up            UserPrefsService
	user          currentuser.User
	recipe        recipe.Recipe
	rc            *recipeChildren
	as            *allergySource
	globalCount   int64
	personalCount int64
}

func (r *recipeResolver) ID() graphql.ID { return graphql.ID(strconv.FormatInt(r.recipe.RecipeID, 10)) }

func (r *recipeResolver) Name() string { return r.recipe.Name }

func (r *recipeResolver) Description() *string { return nilIfEmpty(r.recipe.Description) }

func (r *recipeResolver) Servings() *int32 { return r.recipe.Servings }

func (r *recipeResolver) PrepTimeMinutes() *int32 { return r.recipe.PrepTimeMinutes }

func (r *recipeResolver) CookTimeMinutes() *int32 { return r.recipe.CookTimeMinutes }

// HouseholdID exposes the owning household for visibility badges — nil on
// public canonical rows. Visible private rows always belong to the caller's
// own household (the visibility rule admits nothing else).
func (r *recipeResolver) HouseholdID() *graphql.ID {
	if r.recipe.HouseholdID == nil {
		return nil
	}
	id := graphql.ID(strconv.FormatInt(*r.recipe.HouseholdID, 10))
	return &id
}

func (r *recipeResolver) Status() string {
	if r.recipe.Status == "" {
		return "approved"
	}
	return r.recipe.Status
}

func (r *recipeResolver) SubmittedByMe() bool {
	return r.recipe.SubmittedByUserID != nil && *r.recipe.SubmittedByUserID == r.user.UserID
}

// RejectionReason exposes the admin's feedback on the latest rejected
// submission; nil when the recipe has never been rejected or has since
// been resubmitted.
func (r *recipeResolver) RejectionReason() *string {
	return nilIfEmpty(r.recipe.RejectionReason)
}

// SubmittedAt marks the most recent submission time, RFC3339.
func (r *recipeResolver) SubmittedAt() *string {
	if r.recipe.SubmittedAt == nil {
		return nil
	}
	s := r.recipe.SubmittedAt.UTC().Format(time.RFC3339)
	return &s
}

// Items resolves recipe lines — the household delta-applied view by
// default, or the untouched canonical rows for view: canonical.
func (r *recipeResolver) Items(ctx context.Context, args struct{ View string }) ([]*recipeItemResolver, error) {
	canonical, err := canonicalView(args.View)
	if err != nil {
		return nil, err
	}
	var items []recipe.RecipeItem
	var itemsByID map[int64]inventory.Item
	var ingredients map[int64]inventory.Ingredient
	var ch *itemChildren
	if r.rc != nil {
		items = r.rc.itemsBy[r.recipe.RecipeID]
		if canonical {
			if canon, ok := r.rc.canonItemsBy[r.recipe.RecipeID]; ok {
				items = canon
			}
		}
		itemsByID = r.rc.items
		ingredients = r.rc.ingredients
		ch = r.rc.itemChildren
	} else {
		slog.Default().Warn("recipe.items missed preload; lazy-loading", "recipe_id", r.recipe.RecipeID)
		items, err = r.lazyItems(ctx, canonical)
		if err != nil {
			return nil, err
		}
	}
	var units map[int64]inventory.Unit
	if r.rc != nil {
		units = r.rc.units
	}
	out := make([]*recipeItemResolver, len(items))
	for i := range items {
		out[i] = &recipeItemResolver{inv: r.inv, item: items[i], items: itemsByID, ingredients: ingredients, ch: ch, units: units, as: r.as}
	}
	return out, nil
}

// allergenSet unions every recipe line's resolved flags.
func (r *recipeResolver) allergenSet(ctx context.Context) (*allergyContext, map[int64]string, error) {
	var ac *allergyContext
	items := []recipe.RecipeItem(nil)
	if r.rc != nil && r.rc.itemChildren != nil && r.rc.itemChildren.ac != nil {
		ac = r.rc.itemChildren.ac
		items = r.rc.itemsBy[r.recipe.RecipeID]
	} else {
		var err error
		items, err = r.lazyItems(ctx, false)
		if err != nil {
			return nil, nil, err
		}
		var ingredientIDs, itemIDs []int64
		for _, ri := range items {
			if ri.IngredientID != nil {
				ingredientIDs = append(ingredientIDs, *ri.IngredientID)
			}
			if ri.ItemID != nil {
				itemIDs = append(itemIDs, *ri.ItemID)
			}
		}
		ac, err = lazyAllergenCtx(ctx, r.as, ingredientIDs, itemIDs)
		if err != nil {
			return nil, nil, err
		}
	}
	set := make(map[int64]string)
	for _, ri := range items {
		ac.addInto(set, ri.IngredientID, ri.ItemID)
	}
	return ac, set, nil
}

// Allergens resolves the union of every recipe line's allergen flags.
func (r *recipeResolver) Allergens(ctx context.Context) ([]*allergenFlagResolver, error) {
	ac, set, err := r.allergenSet(ctx)
	if err != nil {
		return nil, err
	}
	return ac.flagResolvers(set), nil
}

// AllergyWarnings resolves which household members conflict with this
// recipe.
func (r *recipeResolver) AllergyWarnings(ctx context.Context) ([]*allergyWarningResolver, error) {
	ac, set, err := r.allergenSet(ctx)
	if err != nil {
		return nil, err
	}
	return ac.warningResolvers(set), nil
}

// ItemSections groups the recipe's items by section name in display order.
// Items without a section land in a group with a null name.
func (r *recipeResolver) ItemSections(ctx context.Context, args struct{ View string }) ([]*recipeItemSectionResolver, error) {
	canonical, err := canonicalView(args.View)
	if err != nil {
		return nil, err
	}
	var items []recipe.RecipeItem
	var itemsByID map[int64]inventory.Item
	var ingredients map[int64]inventory.Ingredient
	var ch *itemChildren
	var units map[int64]inventory.Unit
	if r.rc != nil {
		items = r.rc.itemsBy[r.recipe.RecipeID]
		if canonical {
			if canon, ok := r.rc.canonItemsBy[r.recipe.RecipeID]; ok {
				items = canon
			}
		}
		itemsByID = r.rc.items
		ingredients = r.rc.ingredients
		ch = r.rc.itemChildren
		units = r.rc.units
	} else {
		slog.Default().Warn("recipe.itemSections missed preload; lazy-loading", "recipe_id", r.recipe.RecipeID)
		items, err = r.lazyItems(ctx, canonical)
		if err != nil {
			return nil, err
		}
	}
	// Items arrive ordered by display_order; group by first-seen section.
	var sections []*recipeItemSectionResolver
	byName := make(map[string]*recipeItemSectionResolver)
	for _, ri := range items {
		sec, ok := byName[ri.SectionName]
		if !ok {
			sec = &recipeItemSectionResolver{name: ri.SectionName}
			byName[ri.SectionName] = sec
			sections = append(sections, sec)
		}
		sec.items = append(sec.items, &recipeItemResolver{inv: r.inv, item: ri, items: itemsByID, ingredients: ingredients, ch: ch, units: units, as: r.as})
	}
	return sections, nil
}

func (r *recipeResolver) Steps(ctx context.Context, args struct{ View string }) ([]*recipeStepResolver, error) {
	canonical, err := canonicalView(args.View)
	if err != nil {
		return nil, err
	}
	var steps []recipe.RecipeStep
	if r.rc != nil {
		steps = r.rc.stepsBy[r.recipe.RecipeID]
		if canonical {
			if canon, ok := r.rc.canonStepsBy[r.recipe.RecipeID]; ok {
				steps = canon
			}
		}
	} else {
		steps, err = r.lazySteps(ctx, canonical)
		if err != nil {
			return nil, err
		}
	}
	out := make([]*recipeStepResolver, len(steps))
	for i := range steps {
		out[i] = &recipeStepResolver{step: steps[i]}
	}
	return out, nil
}

func (r *recipeResolver) IsFavorite(ctx context.Context) (bool, error) {
	if r.rc != nil {
		return r.rc.favorites[r.recipe.RecipeID], nil
	}
	fav, err := r.up.GetRecipeFavorite(ctx, r.user.UserID, r.recipe.RecipeID)
	if err != nil {
		if errors.Is(err, domainerr.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	return fav.IsFavorite, nil
}

func (r *recipeResolver) SelectionCount() int32 {
	if r.rc != nil {
		if p, ok := r.rc.recipeCounts[r.recipe.RecipeID]; ok {
			return int64ToInt32(p.global)
		}
	}
	return int64ToInt32(r.globalCount)
}

func (r *recipeResolver) PersonalSelectionCount() int32 {
	if r.rc != nil {
		if p, ok := r.rc.recipeCounts[r.recipe.RecipeID]; ok {
			return int64ToInt32(p.personal)
		}
	}
	return int64ToInt32(r.personalCount)
}

// MyRating resolves the current user's rating, or null when unrated.
func (r *recipeResolver) MyRating(ctx context.Context) (*int32, error) {
	if r.rc != nil {
		if v, ok := r.rc.myRatings[r.recipe.RecipeID]; ok {
			rating := int32(v)
			return &rating, nil
		}
		return nil, nil
	}
	rating, err := r.rec.GetUserRating(ctx, r.user.UserID, r.recipe.RecipeID)
	if err != nil {
		if errors.Is(err, domainerr.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	v := int32(rating.Rating)
	return &v, nil
}

// AverageRating resolves the mean rating across all users, or null when the
// recipe has no ratings.
func (r *recipeResolver) AverageRating(ctx context.Context) (*float64, error) {
	s, ok, err := r.ratingSummary(ctx)
	if err != nil || !ok {
		return nil, err
	}
	return &s.AverageRating, nil
}

func (r *recipeResolver) RatingCount(ctx context.Context) (int32, error) {
	s, ok, err := r.ratingSummary(ctx)
	if err != nil || !ok {
		return 0, err
	}
	return int64ToInt32(s.RatingCount), nil
}

func (r *recipeResolver) ratingSummary(ctx context.Context) (recipe.RatingSummary, bool, error) {
	if r.rc != nil {
		s, ok := r.rc.summaries[r.recipe.RecipeID]
		return s, ok, nil
	}
	summaries, err := r.rec.ListRatingSummaries(ctx, []int64{r.recipe.RecipeID})
	if err != nil {
		return recipe.RatingSummary{}, false, err
	}
	if len(summaries) == 0 {
		return recipe.RatingSummary{}, false, nil
	}
	return summaries[0], true, nil
}

type recipeItemResolver struct {
	inv         ItemReader
	item        recipe.RecipeItem
	items       map[int64]inventory.Item
	ingredients map[int64]inventory.Ingredient
	ch          *itemChildren
	units       map[int64]inventory.Unit
	as          *allergySource
}

func (r *recipeItemResolver) ID() graphql.ID {
	return graphql.ID(strconv.FormatInt(r.item.RecipeItemID, 10))
}

func (r *recipeItemResolver) Item(ctx context.Context) (*itemResolver, error) {
	if r.item.ItemID == nil {
		return nil, nil
	}
	if r.items != nil {
		it, ok := r.items[*r.item.ItemID]
		if !ok {
			return nil, nil
		}
		return &itemResolver{inv: r.inv, it: it, ch: r.ch, as: firstSource(asOfItemChildren(r.ch), r.as)}, nil
	}
	slog.Default().Warn("recipeItem.item missed preload; lazy-loading", "item_id", *r.item.ItemID)
	it, err := r.inv.GetItemByID(ctx, *r.item.ItemID)
	if err != nil {
		return nil, err
	}
	return &itemResolver{inv: r.inv, it: it, as: firstSource(asOfItemChildren(r.ch), r.as)}, nil
}

// Ingredient resolves the brand-agnostic ingredient linked to this recipe
// item, when set.
func (r *recipeItemResolver) Ingredient(ctx context.Context) (*ingredientResolver, error) {
	if r.item.IngredientID == nil {
		return nil, nil
	}
	if r.ingredients != nil {
		in, ok := r.ingredients[*r.item.IngredientID]
		if !ok {
			return nil, nil
		}
		return &ingredientResolver{inv: r.inv, in: in, as: firstSource(asOfItemChildren(r.ch), r.as)}, nil
	}
	slog.Default().Warn("recipeItem.ingredient missed preload; lazy-loading", "ingredient_id", *r.item.IngredientID)
	in, err := r.inv.GetIngredientByID(ctx, *r.item.IngredientID)
	if err != nil {
		return nil, err
	}
	return &ingredientResolver{inv: r.inv, in: in, as: firstSource(asOfItemChildren(r.ch), r.as)}, nil
}

func (r *recipeItemResolver) Quantity() float64 { return r.item.Quantity }

func (r *recipeItemResolver) Unit(ctx context.Context) (string, error) {
	return unitName(ctx, r.inv, r.units, r.item.UnitID)
}

func (r *recipeItemResolver) Section() *string { return nilIfEmpty(r.item.SectionName) }

func (r *recipeItemResolver) DisplayOrder() int32 { return r.item.DisplayOrder }

func (r *recipeItemResolver) Notes() *string { return nilIfEmpty(r.item.Notes) }

func (r *recipeItemResolver) IsOptional() bool { return r.item.IsOptional }

// DeltaKind is null on untouched canonical lines; "substitute"/"adjust"/
// "add" mark the delta kind that produced this effective line.
func (r *recipeItemResolver) DeltaKind() *string { return nilIfEmpty(r.item.DeltaKind) }

// recipeItemSectionResolver resolves a named group of recipe items.
type recipeItemSectionResolver struct {
	name  string
	items []*recipeItemResolver
}

func (r *recipeItemSectionResolver) Name() *string { return nilIfEmpty(r.name) }

func (r *recipeItemSectionResolver) Items() []*recipeItemResolver { return r.items }

type recipeStepResolver struct{ step recipe.RecipeStep }

func (r *recipeStepResolver) ID() graphql.ID {
	return graphql.ID(strconv.FormatInt(r.step.StepID, 10))
}

func (r *recipeStepResolver) StepNumber() int32 { return r.step.StepNumber }

func (r *recipeStepResolver) Instruction() string { return r.step.Instruction }

func (r *recipeStepResolver) DurationMinutes() *int32 { return r.step.DurationMinutes }

func (r *recipeStepResolver) StepType() *string { return nilIfEmpty(r.step.StepType) }

func (r *recipeStepResolver) IsPassive() bool { return r.step.IsPassive }

func (r *recipeStepResolver) DependsOnStepNumber() *int32 { return r.step.DependsOnStepNumber }

func (r *recipeStepResolver) Appliance() *string { return nilIfEmpty(r.step.Appliance) }

// DeltaKind is null on untouched canonical steps; "replace"/"add" mark
// the delta kind that produced this effective step.
func (r *recipeStepResolver) DeltaKind() *string { return nilIfEmpty(r.step.DeltaKind) }

type recipePageResolver struct {
	inv      ItemReader
	rec      RecipeService
	up       UserPrefsService
	user     currentuser.User
	recipes  []recipe.Recipe
	rc       *recipeChildren
	page     int32
	pageSize int32
	total    int32
}

func (r *recipePageResolver) Items() []*recipeResolver {
	out := make([]*recipeResolver, len(r.recipes))
	for i := range r.recipes {
		out[i] = &recipeResolver{inv: r.inv, rec: r.rec, up: r.up, user: r.user, recipe: r.recipes[i], rc: r.rc, as: asOfRecipeChildren(r.rc)}
	}
	return out
}

func (r *recipePageResolver) PageInfo() *pageInfoResolver {
	return &pageInfoResolver{page: r.page, pageSize: r.pageSize, total: r.total}
}

type createRecipeInput struct {
	Name            string
	Description     *string
	Servings        *int32
	PrepTimeMinutes *int32
	CookTimeMinutes *int32
	CategoryIDs     *[]graphql.ID
	Items           []recipeItemInput
	Steps           []recipeStepInput
}

type recipeItemInput struct {
	ItemID       *graphql.ID
	IngredientID *graphql.ID
	Quantity     float64
	Unit         string
	Section      *string
	DisplayOrder *int32
	Notes        *string
	IsOptional   *bool
}

type recipeStepInput struct {
	StepNumber          int32
	Instruction         string
	DurationMinutes     *int32
	StepType            *string
	IsPassive           *bool
	DependsOnStepNumber *int32
	Appliance           *string
}

// ---------- recipe categories ----------

type recipeCategoryGroupResolver struct {
	g          recipe.CategoryGroup
	categories []recipe.Category
	rec        RecipeService
}

func (r *recipeCategoryGroupResolver) ID() graphql.ID {
	return graphql.ID(strconv.FormatInt(r.g.CategoryGroupID, 10))
}
func (r *recipeCategoryGroupResolver) Name() string        { return r.g.Name }
func (r *recipeCategoryGroupResolver) Exclusive() bool     { return r.g.Exclusive }
func (r *recipeCategoryGroupResolver) DisplayOrder() int32 { return r.g.DisplayOrder }
func (r *recipeCategoryGroupResolver) Categories() []*recipeCategoryResolver {
	out := make([]*recipeCategoryResolver, len(r.categories))
	for i, c := range r.categories {
		out[i] = &recipeCategoryResolver{c: c}
	}
	return out
}

type recipeCategoryResolver struct {
	c recipe.Category
}

func (r *recipeCategoryResolver) ID() graphql.ID {
	return graphql.ID(strconv.FormatInt(r.c.CategoryID, 10))
}
func (r *recipeCategoryResolver) Name() string { return r.c.Name }
func (r *recipeCategoryResolver) Group() *recipeCategoryGroupResolver {
	return &recipeCategoryGroupResolver{g: recipe.CategoryGroup{
		CategoryGroupID: r.c.CategoryGroupID,
		Name:            r.c.GroupName,
		Exclusive:       r.c.GroupExclusive,
		DisplayOrder:    r.c.GroupDisplayOrder,
	}}
}

// RecipeCategoryGroups returns the full taxonomy — groups in display order,
// each with its categories preloaded.
func (r *Resolver) RecipeCategoryGroups(ctx context.Context) ([]*recipeCategoryGroupResolver, error) {
	if _, err := userFromContext(ctx); err != nil {
		return nil, err
	}
	groups, err := r.RecipeService.ListCategoryGroups(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*recipeCategoryGroupResolver, len(groups))
	for i, g := range groups {
		cats, err := r.RecipeService.ListCategoriesByGroup(ctx, g.CategoryGroupID)
		if err != nil {
			return nil, err
		}
		out[i] = &recipeCategoryGroupResolver{g: g, categories: cats, rec: r.RecipeService}
	}
	return out, nil
}

// Categories resolves a recipe's assigned categories via the preload map.
func (r *recipeResolver) Categories() []*recipeCategoryResolver {
	if r.rc == nil {
		return nil
	}
	cats := r.rc.categoriesBy[r.recipe.RecipeID]
	out := make([]*recipeCategoryResolver, len(cats))
	for i, c := range cats {
		out[i] = &recipeCategoryResolver{c: c}
	}
	return out
}

// SetRecipeCategories replaces a recipe's category set. Admin-only:
// recipes are a shared global catalog, so member edits would change what
// every other household sees (LEN-29 finding 2).
func (r *Resolver) SetRecipeCategories(ctx context.Context, args struct {
	RecipeID    graphql.ID
	CategoryIDs []graphql.ID
}) (*recipeResolver, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return nil, err
	}
	recipeID, err := parseID(string(args.RecipeID))
	if err != nil {
		return nil, err
	}
	ids, err := parseIDs(args.CategoryIDs)
	if err != nil {
		return nil, err
	}
	if err := r.RecipeService.SetRecipeCategories(ctx, recipeID, ids, u.Email); err != nil {
		return nil, err
	}
	rcp, err := r.RecipeService.GetRecipeByID(ctx, recipeID)
	if err != nil {
		return nil, err
	}
	rc, err := loadRecipeChildren(ctx, r.childLoaders(), u.UserID, u.HouseholdID, []int64{recipeID}, nil, nil)
	if err != nil {
		return nil, err
	}
	return &recipeResolver{inv: r.InventoryService, rec: r.RecipeService, up: r.UserPrefsService, user: u, recipe: rcp, rc: rc, as: asOfRecipeChildren(rc)}, nil
}

// CreateRecipeCategoryGroup adds a taxonomy group; admins only.
func (r *Resolver) CreateRecipeCategoryGroup(ctx context.Context, args struct {
	Input struct {
		Name         string
		Exclusive    *bool
		DisplayOrder *int32
	}
}) (*recipeCategoryGroupResolver, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return nil, err
	}
	exclusive := true
	if args.Input.Exclusive != nil {
		exclusive = *args.Input.Exclusive
	}
	g, err := r.RecipeService.CreateCategoryGroup(ctx, recipe.CategoryGroup{
		Name: args.Input.Name, Exclusive: exclusive, DisplayOrder: int32Value(args.Input.DisplayOrder),
	}, u.Email)
	if err != nil {
		return nil, err
	}
	return &recipeCategoryGroupResolver{g: g, rec: r.RecipeService}, nil
}

// UpdateRecipeCategoryGroup renames a group or flips its exclusivity;
// omitted fields keep their current values.
func (r *Resolver) UpdateRecipeCategoryGroup(ctx context.Context, args struct {
	ID    graphql.ID
	Input struct {
		Name         *string
		Exclusive    *bool
		DisplayOrder *int32
	}
}) (*recipeCategoryGroupResolver, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	groups, err := r.RecipeService.ListCategoryGroups(ctx)
	if err != nil {
		return nil, err
	}
	var existing *recipe.CategoryGroup
	for i := range groups {
		if groups[i].CategoryGroupID == id {
			existing = &groups[i]
			break
		}
	}
	if existing == nil {
		return nil, domainerr.ErrNotFound
	}
	patch := *existing
	if args.Input.Name != nil {
		patch.Name = *args.Input.Name
	}
	if args.Input.Exclusive != nil {
		patch.Exclusive = *args.Input.Exclusive
	}
	if args.Input.DisplayOrder != nil {
		patch.DisplayOrder = *args.Input.DisplayOrder
	}
	g, err := r.RecipeService.UpdateCategoryGroup(ctx, id, patch, u.Email)
	if err != nil {
		return nil, err
	}
	return &recipeCategoryGroupResolver{g: g, rec: r.RecipeService}, nil
}

// DeleteRecipeCategoryGroup removes an empty group; the service rejects
// deletion while the group still holds categories.
func (r *Resolver) DeleteRecipeCategoryGroup(ctx context.Context, args struct{ ID graphql.ID }) (bool, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return false, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return false, err
	}
	if err := r.RecipeService.DeleteCategoryGroup(ctx, id); err != nil {
		return false, err
	}
	return true, nil
}

// CreateRecipeCategory adds a category inside a group; admins only.
func (r *Resolver) CreateRecipeCategory(ctx context.Context, args struct {
	Input struct {
		GroupID graphql.ID
		Name    string
	}
}) (*recipeCategoryResolver, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return nil, err
	}
	groupID, err := parseID(string(args.Input.GroupID))
	if err != nil {
		return nil, err
	}
	c, err := r.RecipeService.CreateCategory(ctx, recipe.Category{
		CategoryGroupID: groupID, Name: args.Input.Name,
	}, u.Email)
	if err != nil {
		return nil, err
	}
	return &recipeCategoryResolver{c: c}, nil
}

// UpdateRecipeCategory renames a category.
func (r *Resolver) UpdateRecipeCategory(ctx context.Context, args struct {
	ID    graphql.ID
	Input struct {
		Name *string
	}
}) (*recipeCategoryResolver, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return nil, err
	}
	if args.Input.Name == nil {
		return nil, badInputf("nothing to update")
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	c, err := r.RecipeService.UpdateCategory(ctx, id, recipe.Category{Name: *args.Input.Name}, u.Email)
	if err != nil {
		return nil, err
	}
	return &recipeCategoryResolver{c: c}, nil
}

// DeleteRecipeCategory removes a category; assignments cascade away.
func (r *Resolver) DeleteRecipeCategory(ctx context.Context, args struct{ ID graphql.ID }) (bool, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return false, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return false, err
	}
	if err := r.RecipeService.DeleteCategory(ctx, id); err != nil {
		return false, err
	}
	return true, nil
}

// RecordView logs a "looked at this entity" interaction — fire-and-forget,
// and it deliberately does not bump selection counts (a view is weaker
// than a pick).
func (r *Resolver) RecordView(ctx context.Context, args struct {
	EntityType string
	EntityID   graphql.ID
}) (bool, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return false, err
	}
	entityID, err := parseID(string(args.EntityID))
	if err != nil {
		return false, err
	}
	if r.AnalyticsService == nil {
		return true, nil // analytics is optional — nothing to record into
	}
	r.runAsync("record view", 5*time.Second, func(ctx context.Context) error {
		return r.AnalyticsService.RecordView(ctx, analytics.Event{
			UserID:     u.UserID,
			EventType:  viewEventType(args.EntityType),
			EntityType: strings.TrimSpace(args.EntityType),
			EntityID:   entityID,
		}, u.Email)
	})
	return true, nil
}

// viewEventType derives the '<entity>_viewed' event name; the
// UserViewedEntityIDs ranking query derives it the same way, so any entity
// type works without a lookup table.
func viewEventType(entityType string) string {
	t := strings.ToLower(strings.TrimSpace(entityType))
	if t == "" {
		return "viewed"
	}
	return t + "_viewed"
}
