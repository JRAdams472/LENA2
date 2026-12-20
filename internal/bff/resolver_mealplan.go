package bff

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/JRAdams472/LENA2/internal/analytics"
	"github.com/JRAdams472/LENA2/internal/inventory"
	"github.com/JRAdams472/LENA2/internal/mealplan"
	"github.com/JRAdams472/LENA2/internal/platform/currentuser"
	"github.com/JRAdams472/LENA2/internal/platform/domainerr"
	"github.com/JRAdams472/LENA2/internal/recipe"
	"github.com/graph-gophers/graphql-go"
)

// MealPlan resolves a single meal plan by ID.
func (r *Resolver) MealPlan(ctx context.Context, args struct{ ID graphql.ID }) (*mealPlanResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	mp, err := r.MealPlanService.GetMealPlanByID(ctx, id, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	return &mealPlanResolver{mp: r.MealPlanService, inv: r.InventoryService, rec: r.RecipeService, up: r.UserPrefsService, user: u, plan: mp, as: r.allergySrc(u)}, nil
}

// CurrentMealPlan resolves the plan whose week contains today — the
// bounded dashboard lookup; null when no plan covers this week.
func (r *Resolver) CurrentMealPlan(ctx context.Context) (*mealPlanResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	mp, err := r.MealPlanService.GetCurrentMealPlan(ctx, u.HouseholdID, time.Now())
	if err != nil {
		if errors.Is(err, domainerr.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &mealPlanResolver{mp: r.MealPlanService, inv: r.InventoryService, rec: r.RecipeService, up: r.UserPrefsService, user: u, plan: mp, as: r.allergySrc(u)}, nil
}

// MealPlans resolves the current household's meal plans.
func (r *Resolver) MealPlans(ctx context.Context, args struct {
	Page     int32
	PageSize int32
	Sort     *string
	SortDesc *bool
}) (*mealPlanPageResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, pageSize := pageArgs(args.Page, args.PageSize)
	sortKey, sortDesc, err := sortArgs(args.Sort, args.SortDesc, "planName", "weekStartDate")
	if err != nil {
		return nil, err
	}
	plans, err := r.MealPlanService.ListMealPlans(ctx, u.HouseholdID, sortKey, sortDesc, pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, err
	}
	total, err := r.MealPlanService.CountMealPlans(ctx, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	planIDs := distinctIDs(plans, func(p mealplan.MealPlan) *int64 { return &p.MealPlanID })
	slotsByPlan, slotItemsBySlot, rc, err := r.loadMealPlanChildren(ctx, u, planIDs)
	if err != nil {
		return nil, err
	}
	return &mealPlanPageResolver{mp: r.MealPlanService, inv: r.InventoryService, rec: r.RecipeService, up: r.UserPrefsService, user: u, plans: plans, slotsByPlan: slotsByPlan, slotItemsBySlot: slotItemsBySlot, rc: rc, as: r.allergySrc(u), page: page, pageSize: pageSize, total: int64ToInt32(total)}, nil
}

// loadMealPlanChildren batch-loads the slots, slot items, and shared
// recipe children for a page of meal plans so nested resolvers never
// issue a query per row.
func (r *Resolver) loadMealPlanChildren(ctx context.Context, u currentuser.User, planIDs []int64) (map[int64][]mealplan.MealSlot, map[int64][]mealplan.MealSlotItem, *recipeChildren, error) {
	slotsByPlan := make(map[int64][]mealplan.MealSlot)
	slotItemsBySlot := make(map[int64][]mealplan.MealSlotItem)
	if len(planIDs) == 0 {
		return slotsByPlan, slotItemsBySlot, nil, nil
	}
	slots, err := r.MealPlanService.ListMealSlotsByPlans(ctx, planIDs, u.HouseholdID)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, s := range slots {
		slotsByPlan[s.MealPlanID] = append(slotsByPlan[s.MealPlanID], s)
	}
	slotItems, err := r.MealPlanService.ListMealSlotItemsByPlans(ctx, planIDs, u.HouseholdID)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, si := range slotItems {
		slotItemsBySlot[si.SlotID] = append(slotItemsBySlot[si.SlotID], si)
	}
	// Recipe children (favorites) stay per-user; only the plan rows
	// themselves are household-scoped.
	rc, err := loadRecipeChildren(ctx, r.childLoaders(), u.UserID, u.HouseholdID,
		distinctIDs(slots, func(s mealplan.MealSlot) *int64 { return s.RecipeID }),
		distinctIDs(slotItems, func(si mealplan.MealSlotItem) *int64 { return si.ItemID }),
		distinctIDs(slotItems, func(si mealplan.MealSlotItem) *int64 { return si.IngredientID }))
	if err != nil {
		return nil, nil, nil, err
	}
	// Slot items carry their own unit_id; merge them into the shared
	// unit map so Unit resolution never issues a query per row.
	slotUnitIDs := distinctIDs(slotItems, func(si mealplan.MealSlotItem) *int64 {
		if si.UnitID == 0 {
			return nil
		}
		return &si.UnitID
	})
	slotUnits, err := loadUnits(ctx, r.InventoryService, slotUnitIDs)
	if err != nil {
		return nil, nil, nil, err
	}
	for id, un := range slotUnits {
		rc.units[id] = un
	}
	return slotsByPlan, slotItemsBySlot, rc, nil
}

// Nutrition returns a nutrition summary for a meal plan. Lines whose
// units cannot be converted into a nutrient's declared basis are skipped
// and reported as warnings rather than summed into a meaningless number.
func (r *Resolver) Nutrition(ctx context.Context, args struct{ MealPlanID graphql.ID }) (*nutritionTotalsResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	mealPlanID, err := parseID(string(args.MealPlanID))
	if err != nil {
		return nil, err
	}
	if _, err := r.MealPlanService.GetMealPlanByID(ctx, mealPlanID, u.HouseholdID); err != nil {
		return nil, err
	}
	slots, err := r.MealPlanService.ListMealSlotsForPlan(ctx, mealPlanID, u.HouseholdID)
	if err != nil {
		return nil, err
	}

	// Batch-load instead of per-slot/per-recipe fan-out: one query for all
	// slot items, one for all referenced recipes, one for all their items,
	// and one for the nutrients of every distinct item involved.
	slotItems, err := r.MealPlanService.ListMealSlotItemsByPlan(ctx, mealPlanID, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	recipes, recipeItems, err := r.planRecipes(ctx, u.HouseholdID, slots)
	if err != nil {
		return nil, err
	}

	return r.nutritionForLines(ctx, u, expandPlanLines(slots, slotItems, recipes, recipeItems))
}

// RecipeNutrition returns nutrient totals for one serving of a recipe,
// using the household's effective (delta-applied) ingredient list. A recipe
// without a usable serving count cannot be honestly scaled, so the result is
// empty with an explanatory warning rather than whole-recipe totals wearing
// a per-serving label.
func (r *Resolver) RecipeNutrition(ctx context.Context, args struct{ RecipeID graphql.ID }) (*nutritionTotalsResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	recipeID, err := parseID(string(args.RecipeID))
	if err != nil {
		return nil, err
	}
	rec, err := r.RecipeService.GetRecipeByID(ctx, recipeID)
	if err != nil {
		return nil, err
	}
	if !recipeVisibleTo(rec, u.HouseholdID) {
		return nil, errRecipeInvisible()
	}
	items, err := r.RecipeService.ListRecipeItemsByRecipes(ctx, []int64{recipeID})
	if err != nil {
		return nil, err
	}
	deltas, err := r.RecipeService.ListRecipeDeltas(ctx, u.HouseholdID, []int64{recipeID})
	if err != nil {
		return nil, err
	}
	items = recipe.ApplyDelta(items, nil, deltas[recipeID]).Items

	if rec.Servings == nil || *rec.Servings <= 0 {
		return newNutritionTotalsResolver(nil, []string{"recipe has no serving count; per-serving nutrition unavailable"}, mealplan.NutritionCoverage{}, nil, nil), nil
	}
	scale := float64(*rec.Servings)
	lines := make([]planLine, 0, len(items))
	for _, ri := range items {
		if ri.ItemID == nil && ri.IngredientID == nil {
			continue
		}
		riID := ri.RecipeItemID
		lines = append(lines, planLine{itemID: ri.ItemID, ingredientID: ri.IngredientID, unitID: ri.UnitID, qty: ri.Quantity / scale, recipeItemID: &riID})
	}
	res, err := r.nutritionForLines(ctx, u, lines)
	if err != nil {
		return nil, err
	}
	// Line estimates aggregate at the per-serving-scaled quantities like
	// everything else; rescale them to the whole-recipe line so the column
	// a client builds sits next to the quantity the recipe is written in.
	for _, e := range res.lineEstimates {
		e.quantity *= scale
		if e.calories != nil {
			v := *e.calories * scale
			e.calories = &v
		}
	}
	return res, nil
}

// MealSlotNutrition returns nutrient totals for one meal-plan slot, after
// recipe serving scaling and slot-item overrides. It is the per-meal read
// model feeding the meal planner's meal popup cards.
func (r *Resolver) MealSlotNutrition(ctx context.Context, args struct{ SlotID graphql.ID }) (*nutritionTotalsResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	slotID, err := parseID(string(args.SlotID))
	if err != nil {
		return nil, err
	}
	slot, err := r.MealPlanService.GetMealSlotByID(ctx, slotID, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	slotItems, err := r.MealPlanService.ListMealSlotItems(ctx, slotID, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	recipes, recipeItems, err := r.planRecipes(ctx, u.HouseholdID, []mealplan.MealSlot{slot})
	if err != nil {
		return nil, err
	}
	return r.nutritionForLines(ctx, u, expandPlanLines([]mealplan.MealSlot{slot}, slotItems, recipes, recipeItems))
}

// MealPlanDayNutrition returns nutrient totals for one day of a meal plan —
// every slot that day, expanded and aggregated through the same read-model
// path as the whole-plan totals. It feeds the planner's per-day popup cards.
func (r *Resolver) MealPlanDayNutrition(ctx context.Context, args struct {
	MealPlanID graphql.ID
	DayOfWeek  int32
}) (*nutritionTotalsResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	mealPlanID, err := parseID(string(args.MealPlanID))
	if err != nil {
		return nil, err
	}
	if args.DayOfWeek < 0 || args.DayOfWeek > 6 {
		return nil, fmt.Errorf("dayOfWeek must be between 0 and 6")
	}
	if _, err := r.MealPlanService.GetMealPlanByID(ctx, mealPlanID, u.HouseholdID); err != nil {
		return nil, err
	}
	slots, err := r.MealPlanService.ListMealSlotsForPlan(ctx, mealPlanID, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	daySlots := make([]mealplan.MealSlot, 0, len(slots))
	for _, slot := range slots {
		if slot.DayOfWeek == int16(args.DayOfWeek) {
			daySlots = append(daySlots, slot)
		}
	}

	// Slot items load once for the whole plan; expansion keys them by slot,
	// so lines outside the day never leak into the day's totals.
	slotItems, err := r.MealPlanService.ListMealSlotItemsByPlan(ctx, mealPlanID, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	recipes, recipeItems, err := r.planRecipes(ctx, u.HouseholdID, daySlots)
	if err != nil {
		return nil, err
	}
	return r.nutritionForLines(ctx, u, expandPlanLines(daySlots, slotItems, recipes, recipeItems))
}

// nutritionForLines resolves ingredient-keyed lines to nutrient-bearing
// catalog rows, aggregates the result, and reports how much measurable mass
// is actually backed by usable nutrient data.
func (r *Resolver) nutritionForLines(ctx context.Context, u currentuser.User, lines []planLine) (*nutritionTotalsResolver, error) {
	// Resolution order (LEN-200): the ingredient's own direct nutrient
	// panel — populated from USDA Foundation/SR Legacy representatives —
	// wins over any branded stand-in. A line's explicit preferred item is
	// the branded fallback, then the historical representative-item chain
	// (household usual → first linked item). Virtual negative item IDs
	// carry ingredient lines through the shared aggregation math without
	// colliding with real catalog rows.
	itemLines := make([]planLine, 0, len(lines))
	var resolveWarnings []string
	ingredientIDs := distinctIDs(lines, func(l planLine) *int64 { return l.ingredientID })
	ingredients, err := loadIngredients(ctx, r.InventoryService, ingredientIDs)
	if err != nil {
		return nil, err
	}
	// Skip the batch lookups entirely when no ingredient-keyed lines exist —
	// branded-only plans must not pay for the ingredient panel queries.
	var directNutrients map[int64][]inventory.IngredientNutrient
	var directPortions map[int64][]inventory.IngredientPortion
	if len(ingredientIDs) > 0 {
		directNutrients, err = r.InventoryService.IngredientNutrientsBatch(ctx, ingredientIDs)
		if err != nil {
			return nil, err
		}
		directPortions, err = r.InventoryService.IngredientPortionsBatch(ctx, ingredientIDs)
		if err != nil {
			return nil, err
		}
	}
	virtualIngredients := map[int64]int64{} // virtual item id -> ingredient id
	for _, l := range lines {
		if l.ingredientID == nil {
			if l.itemID != nil {
				itemLines = append(itemLines, l)
			}
			continue
		}
		virtualID := -*l.ingredientID
		if panel := directNutrients[*l.ingredientID]; len(panel) > 0 {
			virtualIngredients[virtualID] = *l.ingredientID
			itemLines = append(itemLines, planLine{itemID: &virtualID, unitID: l.unitID, qty: l.qty, recipeItemID: l.recipeItemID})
			continue
		}
		if l.itemID != nil {
			itemLines = append(itemLines, l)
			continue
		}
		rep, err := r.representativeItemForIngredient(ctx, u.HouseholdID, *l.ingredientID, u.UserID)
		if err != nil {
			return nil, err
		}
		if rep == nil {
			name := strconv.FormatInt(*l.ingredientID, 10)
			if in, ok := ingredients[*l.ingredientID]; ok {
				name = in.Name
			}
			resolveWarnings = append(resolveWarnings, fmt.Sprintf("no linked item or direct nutrition for ingredient %q; nutrient contribution skipped", name))
			// Keep the line in the coverage input as an unresolved virtual
			// row with no nutrients. Dropping it here would make a partly
			// covered recipe look more complete than it is.
			virtualIngredients[virtualID] = *l.ingredientID
			itemLines = append(itemLines, planLine{itemID: &virtualID, unitID: l.unitID, qty: l.qty, recipeItemID: l.recipeItemID})
			continue
		}
		itemID := rep.ItemID
		itemLines = append(itemLines, planLine{itemID: &itemID, unitID: l.unitID, qty: l.qty})
	}

	nutrientsByItem, itemMeta, unitMeta, itemNames, err := r.nutritionInputs(ctx, itemLines)
	if err != nil {
		return nil, err
	}

	// Merge the virtual ingredient entries: direct panels as nutrients,
	// portions as the count/volume-to-gram bridge. The canonical unit is
	// gram because the panel's declared basis is per 100 g.
	if len(virtualIngredients) > 0 {
		var gramUnitID int64
		for id, un := range unitMeta {
			if un.Name == "gram" {
				gramUnitID = id
			}
		}
		measureIndex := buildMeasureIndex(unitMeta)
		for virtualID, ingredientID := range virtualIngredients {
			for _, n := range directNutrients[ingredientID] {
				nutrientsByItem[virtualID] = append(nutrientsByItem[virtualID], mealplan.NutrientBasis{
					NutrientID:    n.NutrientID,
					Name:          n.Name,
					Unit:          n.Unit,
					Amount:        n.Amount,
					BasisQuantity: n.BasisQuantity,
					BasisUnitID:   n.BasisUnitID,
				})
			}
			meta := mealplan.NutritionItem{UnitID: gramUnitID, PortionGrams: map[string]float64{}}
			var countWeights []float64
			for _, portion := range directPortions[ingredientID] {
				if portion.GramWeight == nil || *portion.GramWeight <= 0 {
					continue
				}
				// The per-count fallback must be a count-like portion.
				// Volume/weight rows — a mass-per-volume conversion —
				// say nothing about the weight of one piece: eggs priced
				// at the cup row count 243 g per egg (LEN-250). The
				// measure hides in either the measure-unit field or the
				// description text depending on the import generation,
				// so classify both.
				resolved, isUnit := matchMeasureUnit(measureIndex, portion.MeasureUnit)
				if !isUnit {
					resolved, isUnit = matchMeasureUnit(measureIndex, portion.Description)
				}
				if !isUnit || resolved.kind == "count" {
					countWeights = append(countWeights, *portion.GramWeight)
				}
				if portion.MeasureUnit != "" {
					key := strings.ToLower(portion.MeasureUnit)
					if mu, ok := matchMeasureUnit(measureIndex, portion.MeasureUnit); ok {
						key = mu.canonical
					}
					meta.PortionGrams[key] = *portion.GramWeight
				}
				if portion.Description != "" {
					meta.PortionGrams[strings.ToLower(portion.Description)] = *portion.GramWeight
					// Descriptions like "cup, chopped" carry the measure
					// in free text — key the canonical unit as well or
					// volume lines never match these rows.
					if mu, ok := matchMeasureUnit(measureIndex, portion.Description); ok {
						if _, exists := meta.PortionGrams[mu.canonical]; !exists {
							meta.PortionGrams[mu.canonical] = *portion.GramWeight
						}
					}
				}
			}
			// The per-each fallback is the median count-portion weight,
			// robust against garnish-size outliers (slices, skins) and
			// bulk containers (jars, cans) alike — first-row ordering is
			// arbitrary and prices eggs at a cup or onions at a slice.
			if len(countWeights) > 0 {
				slices.Sort(countWeights)
				v := countWeights[len(countWeights)/2]
				meta.DefaultPortionGrams = &v
			}
			itemMeta[virtualID] = meta
		}
	}

	nutritionLines := make([]mealplan.NutritionLine, len(itemLines))
	for i, l := range itemLines {
		nutritionLines[i] = mealplan.NutritionLine{ItemID: *l.itemID, Quantity: l.qty, UnitID: l.unitID}
	}
	totals, warnings := mealplan.AggregateNutrition(nutritionLines, nutrientsByItem, itemMeta, unitMeta)
	warnings = append(resolveWarnings, warnings...)
	coverage := mealplan.MassCoverage(nutritionLines, nutrientsByItem, itemMeta, unitMeta)

	// Resolve each unmeasurable line back to its display identity: the
	// ingredient name when the line is ingredient-keyed (virtual negative
	// IDs map back through virtualIngredients), else the catalog item name.
	lineName := func(l planLine) string {
		name := ""
		if l.ingredientID != nil {
			if in, ok := ingredients[*l.ingredientID]; ok {
				name = in.Name
			}
		}
		if name == "" && l.itemID != nil {
			if *l.itemID < 0 {
				if ingredientID, ok := virtualIngredients[*l.itemID]; ok {
					if in, ok := ingredients[ingredientID]; ok {
						name = in.Name
					}
				}
			} else {
				name = itemNames[*l.itemID]
			}
		}
		if name == "" {
			name = "ingredient line"
		}
		return name
	}
	unmeasurable := make([]*unmeasurableLineResolver, 0, len(coverage.Unmeasurable))
	for _, um := range coverage.Unmeasurable {
		if um.LineIndex < 0 || um.LineIndex >= len(itemLines) {
			continue
		}
		l := itemLines[um.LineIndex]
		unmeasurable = append(unmeasurable, &unmeasurableLineResolver{
			name:     lineName(l),
			quantity: l.qty,
			unit:     unitMeta[l.unitID].Name,
			reason:   um.Reason,
		})
	}

	// Per-line calorie estimates (LEN-251): the same conversion machinery
	// as the totals, broken down so clients can show which line carries
	// the calories. Nil calories mean the line resisted conversion or has
	// no calorie row — the unmeasurable entries explain the former.
	estimates := make([]*nutritionLineEstimateResolver, 0, len(itemLines))
	for i, l := range itemLines {
		nl := nutritionLines[i]
		var calories *float64
		sum := 0.0
		measured := false
		for _, n := range nutrientsByItem[nl.ItemID] {
			if !strings.EqualFold(n.Unit, "kcal") {
				continue
			}
			if v, ok := mealplan.LineNutrientAmount(nl, n, itemMeta, unitMeta); ok {
				sum += v
				measured = true
			}
		}
		if measured {
			calories = &sum
		}
		estimates = append(estimates, &nutritionLineEstimateResolver{
			recipeItemID: l.recipeItemID,
			name:         lineName(l),
			quantity:     l.qty,
			unit:         unitMeta[l.unitID].Name,
			calories:     calories,
		})
	}
	return newNutritionTotalsResolver(totals, warnings, coverage, unmeasurable, estimates), nil
}

// planRecipes batch-loads the recipes and recipe items referenced by a
// plan's slots. Recipe items come back delta-applied for the household so
// nutrition aggregation and grocery generation both see the household's
// version.
func (r *Resolver) planRecipes(ctx context.Context, householdID int64, slots []mealplan.MealSlot) ([]recipe.Recipe, []recipe.RecipeItem, error) {
	recipeIDs := distinctIDs(slots, func(s mealplan.MealSlot) *int64 { return s.RecipeID })
	if len(recipeIDs) == 0 {
		return nil, nil, nil
	}
	recipes, err := r.RecipeService.GetRecipesByIDs(ctx, recipeIDs)
	if err != nil {
		return nil, nil, err
	}
	recipeItems, err := r.RecipeService.ListRecipeItemsByRecipes(ctx, recipeIDs)
	if err != nil {
		return nil, nil, err
	}
	deltas, err := r.RecipeService.ListRecipeDeltas(ctx, householdID, recipeIDs)
	if err != nil {
		return nil, nil, err
	}
	if len(deltas) == 0 {
		return recipes, recipeItems, nil
	}
	byRecipe := make(map[int64][]recipe.RecipeItem, len(recipeIDs))
	for _, it := range recipeItems {
		byRecipe[it.RecipeID] = append(byRecipe[it.RecipeID], it)
	}
	effective := make([]recipe.RecipeItem, 0, len(recipeItems))
	for rid, items := range byRecipe {
		effective = append(effective, recipe.ApplyDelta(items, nil, deltas[rid]).Items...)
	}
	return recipes, effective, nil
}

// representativeItemForIngredient picks a branded item to stand in for an
// ingredient where nutrition needs one. Order: household usual brand →
// first linked item for the household → nil. The usual-brand lookup is a
// userprefs read; the catalog fallbacks are inventory — this composition
// is cross-domain, so it lives on the resolver, not a domain service.
func (r *Resolver) representativeItemForIngredient(ctx context.Context, householdID, ingredientID, userID int64) (*inventory.Item, error) {
	if usual, err := r.UserPrefsService.GetUsualItemForIngredient(ctx, householdID, ingredientID); err != nil {
		return nil, err
	} else if usual != nil {
		it, err := r.InventoryService.GetItemByID(ctx, usual.ItemID)
		if err == nil {
			return &it, nil
		}
		if !errors.Is(err, domainerr.ErrNotFound) {
			return nil, err
		}
	}
	items, err := r.InventoryService.ResolveIngredientItems(ctx, householdID, ingredientID, userID)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, nil
	}
	return &items[0], nil
}

// measureResolution is a catalog unit resolved from free text: its
// canonical lowercase name and its kind.
type measureResolution struct {
	canonical string
	kind      string
}

// buildMeasureIndex indexes units by lowercase name AND abbreviation —
// USDA portion rows key measures either way ("tbsp" vs "tablespoon").
func buildMeasureIndex(unitMeta map[int64]mealplan.NutritionUnit) map[string]measureResolution {
	idx := map[string]measureResolution{}
	for _, un := range unitMeta {
		res := measureResolution{canonical: strings.ToLower(un.Name), kind: un.Kind}
		idx[strings.ToLower(un.Name)] = res
		if un.Abbreviation != "" {
			idx[strings.ToLower(un.Abbreviation)] = res
		}
	}
	return idx
}

// matchMeasureUnit resolves a USDA measure string against the unit index:
// exact match first, then the longest alias the string starts with at a
// word boundary — descriptions key measures in free text ("cup, chopped",
// "tbsp chopped", "fl oz").
func matchMeasureUnit(idx map[string]measureResolution, s string) (measureResolution, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return measureResolution{}, false
	}
	if res, ok := idx[s]; ok {
		return res, true
	}
	bestLen := 0
	var bestRes measureResolution
	for alias, res := range idx {
		if len(alias) <= bestLen || len(s) <= len(alias) {
			continue
		}
		if strings.HasPrefix(s, alias) {
			next := s[len(alias)]
			if next == ' ' || next == ',' || next == '(' {
				bestLen = len(alias)
				bestRes = res
			}
		}
	}
	if bestLen == 0 {
		return measureResolution{}, false
	}
	return bestRes, true
}

// nutritionInputs batch-loads the nutrient rows, item metadata, and unit
// factors the aggregation needs for the given expansion lines.
func (r *Resolver) nutritionInputs(ctx context.Context, lines []planLine) (map[int64][]mealplan.NutrientBasis, map[int64]mealplan.NutritionItem, map[int64]mealplan.NutritionUnit, map[int64]string, error) {
	itemIDSet := make(map[int64]bool)
	for _, l := range lines {
		if l.itemID != nil {
			itemIDSet[*l.itemID] = true
		}
	}
	itemIDs := make([]int64, 0, len(itemIDSet))
	for id := range itemIDSet {
		itemIDs = append(itemIDs, id)
	}
	slices.Sort(itemIDs)

	nutrientsByItem := make(map[int64][]mealplan.NutrientBasis)
	itemMeta := make(map[int64]mealplan.NutritionItem)
	itemNames := make(map[int64]string)
	if len(itemIDs) > 0 {
		nutrients, err := r.InventoryService.ListFoodNutrientsByItems(ctx, itemIDs)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		for _, n := range nutrients {
			nutrientsByItem[n.ItemID] = append(nutrientsByItem[n.ItemID], mealplan.NutrientBasis{
				NutrientID:    n.NutrientID,
				Name:          n.Name,
				Unit:          n.Unit,
				Amount:        n.Amount,
				BasisQuantity: n.BasisQuantity,
				BasisUnitID:   n.BasisUnitID,
			})
		}
		invItems, err := r.InventoryService.GetItemsByIDs(ctx, itemIDs)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		for _, it := range invItems {
			itemMeta[it.ItemID] = mealplan.NutritionItem{UnitID: it.UnitID, NetWeight: it.NetWeight}
			itemNames[it.ItemID] = it.Name
		}
	}
	unitList, err := r.InventoryService.ListUnits(ctx)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	unitMeta := make(map[int64]mealplan.NutritionUnit, len(unitList))
	for _, un := range unitList {
		unitMeta[un.UnitID] = mealplan.NutritionUnit{Name: un.Name, Abbreviation: un.Abbreviation, Kind: un.Kind, ToBaseFactor: un.ToBaseFactor}
	}
	return nutrientsByItem, itemMeta, unitMeta, itemNames, nil
}

// CreateMealPlan creates a new meal plan for the current household.
func (r *Resolver) CreateMealPlan(ctx context.Context, args struct{ Input createMealPlanInput }) (*mealPlanResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	d, err := time.Parse(time.DateOnly, args.Input.WeekStartDate)
	if err != nil {
		return nil, badInputf("invalid weekStartDate %q, want YYYY-MM-DD", args.Input.WeekStartDate)
	}
	dayOfWeek, err := checkedInt16(int32Value(args.Input.WeekStartDayOfWeek), "weekStartDayOfWeek", 0, 6)
	if err != nil {
		return nil, err
	}
	if args.Input.WeekStartDayOfWeek == nil {
		dayOfWeek = 1
	}
	isActive := true
	if args.Input.IsActive != nil {
		isActive = *args.Input.IsActive
	}
	// The insert and the deactivate-siblings step must commit together.
	var mp mealplan.MealPlan
	err = r.unitOfWork().InTx(ctx, func(ctx context.Context) error {
		var cerr error
		mp, cerr = r.MealPlanService.CreateMealPlan(ctx, mealplan.MealPlan{
			HouseholdID:        u.HouseholdID,
			Name:               args.Input.Name,
			WeekStartDate:      d,
			WeekStartDayOfWeek: dayOfWeek,
			IsActive:           isActive,
		}, u.Email)
		return cerr
	})
	if err != nil {
		return nil, err
	}
	return &mealPlanResolver{mp: r.MealPlanService, inv: r.InventoryService, rec: r.RecipeService, up: r.UserPrefsService, user: u, plan: mp, as: r.allergySrc(u)}, nil
}

// UpdateMealPlan modifies an existing meal plan.
func (r *Resolver) UpdateMealPlan(ctx context.Context, args struct {
	ID    graphql.ID
	Input createMealPlanInput
}) (*mealPlanResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	existing, err := r.MealPlanService.GetMealPlanByID(ctx, id, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	name := existing.Name
	if args.Input.Name != "" {
		name = args.Input.Name
	}
	weekStart := existing.WeekStartDate
	if args.Input.WeekStartDate != "" {
		if d, err := time.Parse(time.DateOnly, args.Input.WeekStartDate); err == nil {
			weekStart = d
		} else {
			return nil, badInputf("invalid weekStartDate %q, want YYYY-MM-DD", args.Input.WeekStartDate)
		}
	}
	dayOfWeek := existing.WeekStartDayOfWeek
	if args.Input.WeekStartDayOfWeek != nil {
		dayOfWeek, err = checkedInt16(*args.Input.WeekStartDayOfWeek, "weekStartDayOfWeek", 0, 6)
		if err != nil {
			return nil, err
		}
	}
	isActive := existing.IsActive
	if args.Input.IsActive != nil {
		isActive = *args.Input.IsActive
	}
	// The update and the deactivate-siblings step must commit together.
	var updated mealplan.MealPlan
	err = r.unitOfWork().InTx(ctx, func(ctx context.Context) error {
		if uerr := r.MealPlanService.UpdateMealPlan(ctx, id, u.HouseholdID, mealplan.MealPlan{
			Name:               name,
			WeekStartDate:      weekStart,
			WeekStartDayOfWeek: dayOfWeek,
			IsActive:           isActive,
		}, u.Email); uerr != nil {
			return uerr
		}
		var gerr error
		updated, gerr = r.MealPlanService.GetMealPlanByID(ctx, id, u.HouseholdID)
		return gerr
	})
	if err != nil {
		return nil, err
	}
	return &mealPlanResolver{mp: r.MealPlanService, inv: r.InventoryService, rec: r.RecipeService, up: r.UserPrefsService, user: u, plan: updated, as: r.allergySrc(u)}, nil
}

// DeleteMealPlan removes a meal plan owned by the current household.
func (r *Resolver) DeleteMealPlan(ctx context.Context, args struct{ ID graphql.ID }) (bool, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return false, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return false, err
	}
	if err := r.MealPlanService.DeleteMealPlan(ctx, id, u.HouseholdID); err != nil {
		return false, err
	}
	return true, nil
}

// AddMealSlot adds a slot to a meal plan.
// mealSlotWriteError maps a service-layer write failure to a client-safe
// error: the unique (plan, day, meal type) constraint becomes CONFLICT.
func mealSlotWriteError(err error) error {
	if errors.Is(err, domainerr.ErrConflict) {
		return &clientError{msg: "that day and meal type already has a slot on this plan", code: codeConflict}
	}
	return err
}

// AddMealSlot places a recipe (or free-form entry) on a day/meal-type
// cell of a meal plan owned by the caller's household.
func (r *Resolver) AddMealSlot(ctx context.Context, args struct{ Input addMealSlotInput }) (*mealSlotResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	mealPlanID, err := parseID(string(args.Input.MealPlanID))
	if err != nil {
		return nil, err
	}
	var recipeID *int64
	if args.Input.RecipeID != nil {
		rid, err := parseID(string(*args.Input.RecipeID))
		if err != nil {
			return nil, err
		}
		if _, err := r.requireVisibleRecipe(ctx, rid, u.HouseholdID); err != nil {
			return nil, err
		}
		recipeID = &rid
	}
	dayOfWeek, err := checkedInt16(args.Input.DayOfWeek, "dayOfWeek", 0, 6)
	if err != nil {
		return nil, err
	}
	if s := args.Input.Servings; s != nil && *s <= 0 {
		return nil, badInputf(msgServingsPositive)
	}
	slot, err := r.MealPlanService.AddMealSlot(ctx, mealplan.MealSlot{
		MealPlanID:      mealPlanID,
		DayOfWeek:       dayOfWeek,
		MealType:        args.Input.MealType,
		RecipeID:        recipeID,
		Servings:        args.Input.Servings,
		ReplacementNote: derefString(args.Input.ReplacementNote),
	}, u.HouseholdID, u.Email)
	if err != nil {
		return nil, mealSlotWriteError(err)
	}
	if slot.RecipeID != nil {
		r.recordEventAsync(u.UserID, u.Email, analytics.Event{
			EventType:  analytics.EventMenuAdd,
			EntityType: analytics.EntityRecipe,
			EntityID:   *slot.RecipeID,
		})
	}
	return &mealSlotResolver{mp: r.MealPlanService, inv: r.InventoryService, rec: r.RecipeService, up: r.UserPrefsService, user: u, slot: slot, as: r.allergySrc(u)}, nil
}

// updateMealSlotItemInput is one slot line in an UpdateMealSlot items
// replacement — same fields as AddMealSlotItemInput minus the slotId the
// mutation already carries.
type updateMealSlotItemInput struct {
	ItemID       *graphql.ID
	IngredientID *graphql.ID
	Quantity     float64
	Unit         string
	IsFromRecipe *bool
}

type updateMealSlotInput struct {
	DayOfWeek *int32
	MealType  *string
	// RecipeID, Servings and ReplacementNote decode three states through
	// the Null wrappers: omitted preserves, explicit null clears.
	RecipeID        graphql.NullID
	Servings        graphql.NullInt
	ReplacementNote graphql.NullString
	// Items absent or null leaves the slot's items alone; a provided list
	// replaces the item set atomically with the slot update.
	Items *[]updateMealSlotItemInput
}

// slotItemKey identifies a slot line for diffing: the item/ingredient pair
// the row points at.
type slotItemKey struct {
	itemID       int64
	ingredientID int64
}

func slotItemKeyOf(itemID, ingredientID *int64) slotItemKey {
	var k slotItemKey
	if itemID != nil {
		k.itemID = *itemID
	}
	if ingredientID != nil {
		k.ingredientID = *ingredientID
	}
	return k
}

// UpdateMealSlot edits a slot in place — the row keeps its ID and audit
// fields (unlike a delete-then-recreate), and when the caller supplies
// items the set is diffed atomically in the same transaction: missing
// rows are deleted, new rows inserted, quantity/unit changes replaced;
// unchanged is_from_recipe rows are untouched.
func (r *Resolver) UpdateMealSlot(ctx context.Context, args struct {
	SlotID graphql.ID
	Input  updateMealSlotInput
}) (*mealSlotResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	slotID, err := parseID(string(args.SlotID))
	if err != nil {
		return nil, err
	}
	existing, err := r.MealPlanService.GetMealSlotByID(ctx, slotID, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	slot := mealplan.MealSlot{
		DayOfWeek:       existing.DayOfWeek,
		MealType:        existing.MealType,
		RecipeID:        existing.RecipeID,
		Servings:        existing.Servings,
		ReplacementNote: existing.ReplacementNote,
	}
	if args.Input.DayOfWeek != nil {
		dayOfWeek, err := checkedInt16(*args.Input.DayOfWeek, "dayOfWeek", 0, 6)
		if err != nil {
			return nil, err
		}
		slot.DayOfWeek = dayOfWeek
	}
	if args.Input.MealType != nil {
		slot.MealType = *args.Input.MealType
	}
	if args.Input.RecipeID.Set {
		slot.RecipeID = nil
		if args.Input.RecipeID.Value != nil {
			rid, err := parseID(string(*args.Input.RecipeID.Value))
			if err != nil {
				return nil, err
			}
			if _, err := r.requireVisibleRecipe(ctx, rid, u.HouseholdID); err != nil {
				return nil, err
			}
			slot.RecipeID = &rid
		}
	}
	if args.Input.Servings.Set {
		slot.Servings = nil
		if args.Input.Servings.Value != nil {
			if *args.Input.Servings.Value <= 0 {
				return nil, badInputf(msgServingsPositive)
			}
			s := *args.Input.Servings.Value
			slot.Servings = &s
		}
	}
	if args.Input.ReplacementNote.Set {
		slot.ReplacementNote = derefString(args.Input.ReplacementNote.Value)
	}

	// Resolve the replacement item set before opening the transaction so
	// validation errors never abort a half-applied write.
	var desired map[slotItemKey]mealplan.MealSlotItem
	if args.Input.Items != nil {
		desired = make(map[slotItemKey]mealplan.MealSlotItem, len(*args.Input.Items))
		for _, it := range *args.Input.Items {
			itemID, err := optionalID(it.ItemID)
			if err != nil {
				return nil, err
			}
			ingredientID, err := optionalID(it.IngredientID)
			if err != nil {
				return nil, err
			}
			if itemID == nil && ingredientID == nil {
				return nil, badInputf("slot item requires itemId or ingredientId")
			}
			// Brand-only input: fill in the ingredient when the link
			// resolves one, matching AddMealSlotItem.
			if ingredientID == nil {
				resolved, err := r.InventoryService.ResolveItemIngredient(ctx, u.HouseholdID, *itemID)
				if err != nil {
					return nil, err
				}
				ingredientID = resolved
			}
			unitID, err := resolveUnitID(ctx, r.InventoryService, it.Unit)
			if err != nil {
				return nil, err
			}
			if it.Quantity <= 0 {
				return nil, badInputf("quantity must be positive")
			}
			isFromRecipe := false
			if it.IsFromRecipe != nil {
				isFromRecipe = *it.IsFromRecipe
			}
			desired[slotItemKeyOf(itemID, ingredientID)] = mealplan.MealSlotItem{
				SlotID:       slotID,
				ItemID:       itemID,
				IngredientID: ingredientID,
				Quantity:     it.Quantity,
				UnitID:       unitID,
				IsFromRecipe: isFromRecipe,
			}
		}
	}

	var updated mealplan.MealSlot
	if err := r.unitOfWork().InTx(ctx, func(ctx context.Context) error {
		if err := r.MealPlanService.UpdateMealSlot(ctx, slotID, u.HouseholdID, slot, u.Email); err != nil {
			return err
		}
		if desired != nil {
			current, err := r.MealPlanService.ListMealSlotItems(ctx, slotID, u.HouseholdID)
			if err != nil {
				return err
			}
			for _, cur := range current {
				want, ok := desired[slotItemKeyOf(cur.ItemID, cur.IngredientID)]
				if ok && want.Quantity == cur.Quantity && want.UnitID == cur.UnitID && want.IsFromRecipe == cur.IsFromRecipe {
					// Unchanged — keep the row and its ID.
					delete(desired, slotItemKeyOf(cur.ItemID, cur.IngredientID))
					continue
				}
				if err := r.MealPlanService.DeleteMealSlotItem(ctx, cur.SlotItemID, u.HouseholdID); err != nil {
					return err
				}
			}
			for _, want := range desired {
				if _, err := r.MealPlanService.AddMealSlotItem(ctx, want, u.HouseholdID, u.Email); err != nil {
					return err
				}
			}
		}
		var gerr error
		updated, gerr = r.MealPlanService.GetMealSlotByID(ctx, slotID, u.HouseholdID)
		return gerr
	}); err != nil {
		return nil, mealSlotWriteError(err)
	}
	if slot.RecipeID != nil && (existing.RecipeID == nil || *existing.RecipeID != *slot.RecipeID) {
		r.recordEventAsync(u.UserID, u.Email, analytics.Event{
			EventType:  analytics.EventMenuAdd,
			EntityType: analytics.EntityRecipe,
			EntityID:   *slot.RecipeID,
		})
	}
	return &mealSlotResolver{mp: r.MealPlanService, inv: r.InventoryService, rec: r.RecipeService, up: r.UserPrefsService, user: u, slot: updated, as: r.allergySrc(u)}, nil
}

// RemoveMealSlot removes a slot from a meal plan.
func (r *Resolver) RemoveMealSlot(ctx context.Context, args struct{ SlotID graphql.ID }) (bool, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return false, err
	}
	slotID, err := parseID(string(args.SlotID))
	if err != nil {
		return false, err
	}
	if err := r.MealPlanService.DeleteMealSlot(ctx, slotID, u.HouseholdID); err != nil {
		return false, err
	}
	return true, nil
}

// AddMealSlotItem adds an ad-hoc item to a slot. Lines may key on either
// an ingredient or a branded item; an item-only line is resolved to its
// linked ingredient when one exists.
func (r *Resolver) AddMealSlotItem(ctx context.Context, args struct{ Input addMealSlotItemInput }) (*mealSlotItemResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	slotID, err := parseID(string(args.Input.SlotID))
	if err != nil {
		return nil, err
	}
	itemID, err := optionalID(args.Input.ItemID)
	if err != nil {
		return nil, err
	}
	ingredientID, err := optionalID(args.Input.IngredientID)
	if err != nil {
		return nil, err
	}
	if itemID == nil && ingredientID == nil {
		return nil, badInputf("slot item requires itemId or ingredientId")
	}
	// Brand-only input: fill in the ingredient when the catalog/household
	// link resolves one, so generated grocery lines aggregate correctly.
	if ingredientID == nil {
		resolved, err := r.InventoryService.ResolveItemIngredient(ctx, u.HouseholdID, *itemID)
		if err != nil {
			return nil, err
		}
		ingredientID = resolved
	}
	unitID, err := resolveUnitID(ctx, r.InventoryService, args.Input.Unit)
	if err != nil {
		return nil, err
	}
	if args.Input.Quantity <= 0 {
		return nil, badInputf("quantity must be positive")
	}
	isFromRecipe := false
	if args.Input.IsFromRecipe != nil {
		isFromRecipe = *args.Input.IsFromRecipe
	}
	item, err := r.MealPlanService.AddMealSlotItem(ctx, mealplan.MealSlotItem{
		SlotID:       slotID,
		ItemID:       itemID,
		IngredientID: ingredientID,
		Quantity:     args.Input.Quantity,
		UnitID:       unitID,
		IsFromRecipe: isFromRecipe,
	}, u.HouseholdID, u.Email)
	if err != nil {
		return nil, err
	}
	return &mealSlotItemResolver{inv: r.InventoryService, item: item, as: r.allergySrc(u)}, nil
}

// RemoveMealSlotItem removes an item from a slot.
func (r *Resolver) RemoveMealSlotItem(ctx context.Context, args struct{ SlotItemID graphql.ID }) (bool, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return false, err
	}
	slotItemID, err := parseID(string(args.SlotItemID))
	if err != nil {
		return false, err
	}
	if err := r.MealPlanService.DeleteMealSlotItem(ctx, slotItemID, u.HouseholdID); err != nil {
		return false, err
	}
	return true, nil
}

// mealPlanResolver resolves MealPlan fields. When rc is non-nil the
// batch-loaded slots, slot items and recipe data are used instead of
// per-plan service calls.
type mealPlanResolver struct {
	mp        MealPlanService
	inv       ItemReader
	rec       RecipeService
	up        UserPrefsService
	user      currentuser.User
	plan      mealplan.MealPlan
	slots     []mealplan.MealSlot
	slotItems map[int64][]mealplan.MealSlotItem
	rc        *recipeChildren
	as        *allergySource
}

func (r *mealPlanResolver) ID() graphql.ID {
	return graphql.ID(strconv.FormatInt(r.plan.MealPlanID, 10))
}

func (r *mealPlanResolver) Name() string { return r.plan.Name }

func (r *mealPlanResolver) WeekStartDate() string { return r.plan.WeekStartDate.Format(time.DateOnly) }

func (r *mealPlanResolver) WeekStartDayOfWeek() int32 { return int32(r.plan.WeekStartDayOfWeek) }

func (r *mealPlanResolver) IsActive() bool { return r.plan.IsActive }

func (r *mealPlanResolver) Slots(ctx context.Context) ([]*mealSlotResolver, error) {
	var slots []mealplan.MealSlot
	if r.rc != nil {
		slots = r.slots
	} else {
		var err error
		slots, err = r.mp.ListMealSlotsForPlan(ctx, r.plan.MealPlanID, r.user.HouseholdID)
		if err != nil {
			return nil, err
		}
	}
	out := make([]*mealSlotResolver, len(slots))
	for i := range slots {
		out[i] = &mealSlotResolver{mp: r.mp, inv: r.inv, rec: r.rec, up: r.up, user: r.user, slot: slots[i], items: r.slotItems[slots[i].SlotID], rc: r.rc, as: firstSource(asOfRecipeChildren(r.rc), r.as)}
	}
	return out, nil
}

// mealSlotResolver resolves MealSlot fields. When rc is non-nil the
// batch-loaded slot items, recipes and catalog rows are used instead of
// per-slot service calls.
type mealSlotResolver struct {
	mp    MealPlanService
	inv   ItemReader
	rec   RecipeService
	up    UserPrefsService
	user  currentuser.User
	slot  mealplan.MealSlot
	items []mealplan.MealSlotItem
	rc    *recipeChildren
	as    *allergySource
}

func (r *mealSlotResolver) ID() graphql.ID { return graphql.ID(strconv.FormatInt(r.slot.SlotID, 10)) }

func (r *mealSlotResolver) DayOfWeek() int32 { return int32(r.slot.DayOfWeek) }

func (r *mealSlotResolver) MealType() string { return r.slot.MealType }

func (r *mealSlotResolver) Servings() *int32 { return r.slot.Servings }

func (r *mealSlotResolver) ReplacementNote() *string { return nilIfEmpty(r.slot.ReplacementNote) }

func (r *mealSlotResolver) Recipe(ctx context.Context) (*recipeResolver, error) {
	if r.slot.RecipeID == nil {
		return nil, nil
	}
	if r.rc != nil {
		rec, ok := r.rc.recipes[*r.slot.RecipeID]
		if !ok {
			return nil, nil
		}
		return &recipeResolver{inv: r.inv, rec: r.rec, up: r.up, user: r.user, recipe: rec, rc: r.rc, as: firstSource(asOfRecipeChildren(r.rc), r.as)}, nil
	}
	rec, err := r.rec.GetRecipeByID(ctx, *r.slot.RecipeID)
	if err != nil {
		return nil, err
	}
	if !recipeVisibleTo(rec, r.user.HouseholdID) {
		return nil, errRecipeInvisible()
	}
	return &recipeResolver{inv: r.inv, rec: r.rec, up: r.up, user: r.user, recipe: rec, as: r.as}, nil
}

func (r *mealSlotResolver) Items(ctx context.Context) ([]*mealSlotItemResolver, error) {
	var items []mealplan.MealSlotItem
	var itemsByID map[int64]inventory.Item
	var ch *itemChildren
	if r.rc != nil {
		items = r.items
		itemsByID = r.rc.items
		ch = r.rc.itemChildren
	} else {
		var err error
		items, err = r.mp.ListMealSlotItems(ctx, r.slot.SlotID, r.user.HouseholdID)
		if err != nil {
			return nil, err
		}
	}
	out := make([]*mealSlotItemResolver, len(items))
	for i := range items {
		out[i] = &mealSlotItemResolver{inv: r.inv, item: items[i], items: itemsByID, ch: ch, rc: r.rc, as: r.as}
	}
	return out, nil
}

// allergenInputs returns the slot's own items plus — when a recipe is
// linked — the recipe's lines, together with an allergen context covering
// them. It prefers the batch-loaded recipe children and lazy-loads only
// when the plan page was not preloaded.
func (r *mealSlotResolver) allergenInputs(ctx context.Context) (*allergyContext, []mealplan.MealSlotItem, []recipe.RecipeItem, error) {
	if r.rc != nil && r.rc.itemChildren != nil && r.rc.itemChildren.ac != nil {
		var recipeItems []recipe.RecipeItem
		if r.slot.RecipeID != nil {
			recipeItems = r.rc.itemsBy[*r.slot.RecipeID]
		}
		return r.rc.itemChildren.ac, r.items, recipeItems, nil
	}
	slotItems, err := r.mp.ListMealSlotItems(ctx, r.slot.SlotID, r.user.HouseholdID)
	if err != nil {
		return nil, nil, nil, err
	}
	var recipeItems []recipe.RecipeItem
	if r.slot.RecipeID != nil {
		recipeItems, err = r.rec.ListRecipeItems(ctx, *r.slot.RecipeID)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	var ingredientIDs, itemIDs []int64
	for _, si := range slotItems {
		if si.IngredientID != nil {
			ingredientIDs = append(ingredientIDs, *si.IngredientID)
		}
		if si.ItemID != nil {
			itemIDs = append(itemIDs, *si.ItemID)
		}
	}
	for _, ri := range recipeItems {
		if ri.IngredientID != nil {
			ingredientIDs = append(ingredientIDs, *ri.IngredientID)
		}
		if ri.ItemID != nil {
			itemIDs = append(itemIDs, *ri.ItemID)
		}
	}
	ac, err := lazyAllergenCtx(ctx, r.as, ingredientIDs, itemIDs)
	if err != nil {
		return nil, nil, nil, err
	}
	return ac, slotItems, recipeItems, nil
}

// allergenSet unions the slot's own item overrides and — when a recipe is
// linked — the recipe's lines, so a planned meal warns on everything it
// actually contains.
func (r *mealSlotResolver) allergenSet(ctx context.Context) (*allergyContext, map[int64]string, error) {
	ac, slotItems, recipeItems, err := r.allergenInputs(ctx)
	if err != nil {
		return nil, nil, err
	}
	set := make(map[int64]string)
	for _, si := range slotItems {
		ac.addInto(set, si.IngredientID, si.ItemID)
	}
	for _, ri := range recipeItems {
		ac.addInto(set, ri.IngredientID, ri.ItemID)
	}
	return ac, set, nil
}

// Allergens resolves the union of the slot's resolved allergen flags.
func (r *mealSlotResolver) Allergens(ctx context.Context) ([]*allergenFlagResolver, error) {
	ac, set, err := r.allergenSet(ctx)
	if err != nil {
		return nil, err
	}
	return ac.flagResolvers(set), nil
}

// AllergyWarnings resolves which household members conflict with this
// slot's contents.
func (r *mealSlotResolver) AllergyWarnings(ctx context.Context) ([]*allergyWarningResolver, error) {
	ac, set, err := r.allergenSet(ctx)
	if err != nil {
		return nil, err
	}
	return ac.warningResolvers(set), nil
}

// mealSlotItemResolver resolves MealSlotItem fields.
type mealSlotItemResolver struct {
	inv   ItemReader
	item  mealplan.MealSlotItem
	items map[int64]inventory.Item
	ch    *itemChildren
	rc    *recipeChildren
	as    *allergySource
}

func (r *mealSlotItemResolver) ID() graphql.ID {
	return graphql.ID(strconv.FormatInt(r.item.SlotItemID, 10))
}

func (r *mealSlotItemResolver) Quantity() float64 { return r.item.Quantity }

func (r *mealSlotItemResolver) Unit(ctx context.Context) (string, error) {
	var units map[int64]inventory.Unit
	if r.rc != nil {
		units = r.rc.units
	}
	return unitName(ctx, r.inv, units, r.item.UnitID)
}

func (r *mealSlotItemResolver) IsFromRecipe() bool { return r.item.IsFromRecipe }

// Ingredient resolves the brand-agnostic ingredient linked to this slot
// item, when set.
func (r *mealSlotItemResolver) Ingredient(ctx context.Context) (*ingredientResolver, error) {
	if r.item.IngredientID == nil {
		return nil, nil
	}
	in, err := r.inv.GetIngredientByID(ctx, *r.item.IngredientID)
	if err != nil {
		return nil, err
	}
	return &ingredientResolver{inv: r.inv, in: in, as: firstSource(asOfItemChildren(r.ch), asOfRecipeChildren(r.rc), r.as)}, nil
}

func (r *mealSlotItemResolver) Item(ctx context.Context) (*itemResolver, error) {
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
	it, err := r.inv.GetItemByID(ctx, *r.item.ItemID)
	if err != nil {
		return nil, err
	}
	return &itemResolver{inv: r.inv, it: it, as: firstSource(asOfItemChildren(r.ch), r.as)}, nil
}

type mealPlanPageResolver struct {
	mp              MealPlanService
	inv             ItemReader
	rec             RecipeService
	up              UserPrefsService
	user            currentuser.User
	plans           []mealplan.MealPlan
	slotsByPlan     map[int64][]mealplan.MealSlot
	slotItemsBySlot map[int64][]mealplan.MealSlotItem
	rc              *recipeChildren
	as              *allergySource
	page            int32
	pageSize        int32
	total           int32
}

func (r *mealPlanPageResolver) Items() []*mealPlanResolver {
	out := make([]*mealPlanResolver, len(r.plans))
	for i := range r.plans {
		out[i] = &mealPlanResolver{mp: r.mp, inv: r.inv, rec: r.rec, up: r.up, user: r.user, plan: r.plans[i], slots: r.slotsByPlan[r.plans[i].MealPlanID], slotItems: r.slotItemsBySlot, rc: r.rc, as: r.as}
	}
	return out
}

func (r *mealPlanPageResolver) PageInfo() *pageInfoResolver {
	return &pageInfoResolver{page: r.page, pageSize: r.pageSize, total: r.total}
}

type nutrition struct {
	Name   string
	Unit   string
	Amount float64
}

// nutritionResolver resolves a nutrition summary row.
type nutritionResolver struct{ nutrition nutrition }

func (r *nutritionResolver) Name() string { return r.nutrition.Name }

func (r *nutritionResolver) Unit() string { return r.nutrition.Unit }

func (r *nutritionResolver) Amount() float64 { return r.nutrition.Amount }

// nutritionCompletenessResolver resolves ingredient-mass coverage metadata.
type nutritionCompletenessResolver struct {
	coverage     mealplan.NutritionCoverage
	unmeasurable []*unmeasurableLineResolver
}

func (r *nutritionCompletenessResolver) UnmeasurableLines() []*unmeasurableLineResolver {
	return r.unmeasurable
}

func (r *nutritionCompletenessResolver) CoveredMassGrams() float64 {
	return r.coverage.CoveredMassGrams
}

func (r *nutritionCompletenessResolver) TotalMassGrams() float64 {
	return r.coverage.TotalMassGrams
}

func (r *nutritionCompletenessResolver) Fraction() float64 { return r.coverage.Fraction() }

func (r *nutritionCompletenessResolver) UnknownMassLineCount() int32 {
	return int64ToInt32(int64(r.coverage.UnknownMassLineCount))
}

// nutritionTotalsResolver resolves nutrient totals, conversion warnings,
// and the coverage metadata that keeps partial data honest.
type nutritionTotalsResolver struct {
	entries       []*nutritionResolver
	warnings      []string
	completeness  *nutritionCompletenessResolver
	lineEstimates []*nutritionLineEstimateResolver
}

func newNutritionTotalsResolver(totals []mealplan.NutrientTotal, warnings []string, coverage mealplan.NutritionCoverage, unmeasurable []*unmeasurableLineResolver, estimates []*nutritionLineEstimateResolver) *nutritionTotalsResolver {
	out := make([]*nutritionResolver, 0, len(totals))
	for _, t := range totals {
		out = append(out, &nutritionResolver{nutrition: nutrition{Name: t.Name, Unit: t.Unit, Amount: t.Amount}})
	}
	return &nutritionTotalsResolver{entries: out, warnings: warnings, completeness: &nutritionCompletenessResolver{coverage: coverage, unmeasurable: unmeasurable}, lineEstimates: estimates}
}

// nutritionLineEstimateResolver resolves one consumed line's estimated
// caloric contribution — nil calories when the line resisted conversion
// or carries no calorie row.
type nutritionLineEstimateResolver struct {
	recipeItemID *int64
	name         string
	quantity     float64
	unit         string
	calories     *float64
}

func (r *nutritionLineEstimateResolver) RecipeItemID() *graphql.ID {
	if r.recipeItemID == nil {
		return nil
	}
	id := graphql.ID(strconv.FormatInt(*r.recipeItemID, 10))
	return &id
}

func (r *nutritionLineEstimateResolver) Name() string       { return r.name }
func (r *nutritionLineEstimateResolver) Quantity() float64  { return r.quantity }
func (r *nutritionLineEstimateResolver) Unit() string       { return r.unit }
func (r *nutritionLineEstimateResolver) Calories() *float64 { return r.calories }

func (r *nutritionTotalsResolver) LineEstimates() []*nutritionLineEstimateResolver {
	if r.lineEstimates == nil {
		return []*nutritionLineEstimateResolver{}
	}
	return r.lineEstimates
}

// unmeasurableLineResolver resolves one ingredient line whose mass could
// not be determined — enough identity for the client to show exactly which
// line needs portion data and why.
type unmeasurableLineResolver struct {
	name     string
	quantity float64
	unit     string
	reason   string
}

func (r *unmeasurableLineResolver) Name() string      { return r.name }
func (r *unmeasurableLineResolver) Quantity() float64 { return r.quantity }
func (r *unmeasurableLineResolver) Unit() string      { return r.unit }
func (r *unmeasurableLineResolver) Reason() string    { return r.reason }

func (r *nutritionTotalsResolver) Entries() []*nutritionResolver { return r.entries }

func (r *nutritionTotalsResolver) Warnings() []string { return r.warnings }

func (r *nutritionTotalsResolver) Completeness() *nutritionCompletenessResolver {
	return r.completeness
}

type createMealPlanInput struct {
	Name               string
	WeekStartDate      string
	WeekStartDayOfWeek *int32
	IsActive           *bool
}

type addMealSlotInput struct {
	MealPlanID      graphql.ID
	DayOfWeek       int32
	MealType        string
	RecipeID        *graphql.ID
	Servings        *int32
	ReplacementNote *string
}

type addMealSlotItemInput struct {
	SlotID       graphql.ID
	ItemID       *graphql.ID
	IngredientID *graphql.ID
	Quantity     float64
	Unit         string
	IsFromRecipe *bool
}
