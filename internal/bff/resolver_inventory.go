package bff

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/JRAdams472/LENA2/internal/analytics"
	"github.com/JRAdams472/LENA2/internal/inventory"
	"github.com/JRAdams472/LENA2/internal/platform/currentuser"
	"github.com/JRAdams472/LENA2/internal/platform/domainerr"
	"github.com/graph-gophers/graphql-go"
)

// Brand resolves a single brand by ID.
func (r *Resolver) Brand(ctx context.Context, args struct{ ID graphql.ID }) (*brandResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	b, err := r.InventoryService.GetBrandByID(ctx, id)
	if err != nil {
		return nil, err
	}
	ch := &itemChildren{brandCounts: make(map[int64]countPair)}
	if err := loadBrandSelectionCounts(ctx, r.AnalyticsService, u.UserID, []int64{id}, ch); err != nil {
		return nil, err
	}
	return brandResolverWithCounts(b, ch.brandCounts[id]), nil
}

func brandResolverWithCounts(b inventory.Brand, p countPair) *brandResolver {
	return &brandResolver{b: b, globalCount: p.global, personalCount: p.personal}
}

// Brands resolves catalog brands visible to the caller: approved brands plus
// any pending brands the caller submitted.
func (r *Resolver) Brands(ctx context.Context, args struct {
	Page     int32
	PageSize int32
}) (*brandPageResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, pageSize := pageArgs(args.Page, args.PageSize)
	brands, err := r.InventoryService.ListBrandsVisible(ctx, u.UserID, pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, err
	}
	total, err := r.InventoryService.CountBrandsVisible(ctx, u.UserID)
	if err != nil {
		return nil, err
	}
	brandIDs := make([]int64, len(brands))
	for i, b := range brands {
		brandIDs[i] = b.BrandID
	}
	ch := &itemChildren{brandCounts: make(map[int64]countPair)}
	if err := loadBrandSelectionCounts(ctx, r.AnalyticsService, u.UserID, brandIDs, ch); err != nil {
		return nil, err
	}
	return &brandPageResolver{brands: brands, counts: ch.brandCounts, page: page, pageSize: pageSize, total: int64ToInt32(total)}, nil
}

// SearchBrands returns brands visible to the caller whose normalized name
// contains the search term.
func (r *Resolver) SearchBrands(ctx context.Context, args struct {
	Term  string
	Limit int32
}) ([]*brandResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	limit := clamp(args.Limit, 1, 50)
	if limit == 0 {
		limit = 20
	}
	term := strings.TrimSpace(args.Term)
	if term == "" {
		return nil, nil
	}
	eng, err := r.entityEngagement(ctx, u.UserID, u.HouseholdID, analytics.EntityBrand)
	if err != nil {
		return nil, err
	}
	brands, err := r.InventoryService.SearchBrands(ctx, term, u.UserID, inventory.RankParams{
		PersonalIDs:  eng.PersonalIDs,
		HouseholdIDs: eng.HouseholdIDs,
		GlobalIDs:    eng.GlobalIDs,
		SearchTerms:  eng.SearchTerms,
	}, limit)
	if err != nil {
		return nil, err
	}
	brandIDs := make([]int64, len(brands))
	for i, b := range brands {
		brandIDs[i] = b.BrandID
	}
	ch := &itemChildren{brandCounts: make(map[int64]countPair)}
	if err := loadBrandSelectionCounts(ctx, r.AnalyticsService, u.UserID, brandIDs, ch); err != nil {
		return nil, err
	}
	out := make([]*brandResolver, len(brands))
	for i, b := range brands {
		out[i] = brandResolverWithCounts(b, ch.brandCounts[b.BrandID])
	}
	return out, nil
}

// SubmitBrand creates a new pending brand on behalf of the current user, or
// returns an existing brand whose normalized name matches.
func (r *Resolver) SubmitBrand(ctx context.Context, args struct{ Input createBrandInput }) (*brandResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	b, err := r.InventoryService.SubmitBrand(ctx, strings.TrimSpace(args.Input.Name), u.UserID, u.Email)
	if err != nil {
		return nil, brandWriteError(err)
	}
	return &brandResolver{b: b}, nil
}

// PendingBrands resolves the admin queue of user-submitted brands awaiting
// approval, oldest first.
func (r *Resolver) PendingBrands(ctx context.Context, args struct {
	Page     int32
	PageSize int32
}) (*brandPageResolver, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return nil, err
	}
	page, pageSize := pageArgs(args.Page, args.PageSize)
	brands, err := r.InventoryService.ListPendingBrands(ctx, pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, err
	}
	total, err := r.InventoryService.CountPendingBrands(ctx)
	if err != nil {
		return nil, err
	}
	return &brandPageResolver{brands: brands, page: page, pageSize: pageSize, total: int64ToInt32(total)}, nil
}

// ApproveBrand marks a pending brand approved.
func (r *Resolver) ApproveBrand(ctx context.Context, args struct{ ID graphql.ID }) (*brandResolver, error) {
	return r.setBrandStatus(ctx, args.ID, inventory.BrandStatusApproved)
}

// RejectBrand marks a pending brand rejected.
func (r *Resolver) RejectBrand(ctx context.Context, args struct{ ID graphql.ID }) (*brandResolver, error) {
	return r.setBrandStatus(ctx, args.ID, inventory.BrandStatusRejected)
}

func (r *Resolver) setBrandStatus(ctx context.Context, id graphql.ID, status string) (*brandResolver, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return nil, err
	}
	brandID, err := parseID(string(id))
	if err != nil {
		return nil, err
	}
	if err := r.InventoryService.SetBrandStatus(ctx, brandID, status, u.UserID, u.Email); err != nil {
		return nil, err
	}
	b, err := r.InventoryService.GetBrandByID(ctx, brandID)
	if err != nil {
		return nil, err
	}
	return &brandResolver{b: b}, nil
}

// FrequentBrands returns the top brands for the current user, blended with
// global popularity to fill the requested limit.
func (r *Resolver) FrequentBrands(ctx context.Context, args struct{ Limit int32 }) ([]*brandResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	limit := clamp(args.Limit, 1, 100)
	personal, err := r.AnalyticsService.TopUserSelections(ctx, u.UserID, analytics.EntityBrand, limit)
	if err != nil {
		return nil, fmt.Errorf("frequent brands: %w", err)
	}
	global, err := r.AnalyticsService.TopGlobalSelections(ctx, analytics.EntityBrand, limit)
	if err != nil {
		return nil, fmt.Errorf("frequent brands: %w", err)
	}

	seen := make(map[int64]bool)
	ordered := make([]int64, 0, limit)
	counts := make(map[int64]countPair)
	for _, c := range personal {
		if seen[c.EntityID] {
			continue
		}
		seen[c.EntityID] = true
		ordered = append(ordered, c.EntityID)
		p := counts[c.EntityID]
		p.personal = c.SelectCount
		counts[c.EntityID] = p
	}
	for _, c := range global {
		if seen[c.EntityID] {
			continue
		}
		seen[c.EntityID] = true
		ordered = append(ordered, c.EntityID)
		p := counts[c.EntityID]
		p.global = c.SelectCount
		counts[c.EntityID] = p
	}
	if len(ordered) > int(limit) {
		ordered = ordered[:limit]
	}
	if len(ordered) == 0 {
		return nil, nil
	}
	brands, err := r.InventoryService.GetBrandsByIDs(ctx, ordered)
	if err != nil {
		return nil, fmt.Errorf("frequent brands: %w", err)
	}
	brandByID := make(map[int64]inventory.Brand, len(brands))
	for _, b := range brands {
		brandByID[b.BrandID] = b
	}
	out := make([]*brandResolver, 0, len(ordered))
	for _, id := range ordered {
		if b, ok := brandByID[id]; ok {
			out = append(out, brandResolverWithCounts(b, counts[id]))
		}
	}
	return out, nil
}

// FrequentItems returns the top items for the current user, blended with
// global popularity to fill the requested limit.
func (r *Resolver) FrequentItems(ctx context.Context, args struct{ Limit int32 }) ([]*itemResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	limit := clamp(args.Limit, 1, 100)
	personal, err := r.AnalyticsService.TopUserSelections(ctx, u.UserID, analytics.EntityItem, limit)
	if err != nil {
		return nil, fmt.Errorf("frequent items: %w", err)
	}
	global, err := r.AnalyticsService.TopGlobalSelections(ctx, analytics.EntityItem, limit)
	if err != nil {
		return nil, fmt.Errorf("frequent items: %w", err)
	}

	ordered, counts := mergeSelectionCounts(personal, global, limit)
	if len(ordered) == 0 {
		return nil, nil
	}
	items, err := r.InventoryService.GetItemsByIDs(ctx, ordered)
	if err != nil {
		return nil, fmt.Errorf("frequent items: %w", err)
	}
	ch, err := loadItemChildren(ctx, r.InventoryService, r.IdentityService, r.UserPrefsService, items, u.HouseholdID, nil)
	if err != nil {
		return nil, err
	}
	brandIDs := distinctIDs(items, func(it inventory.Item) *int64 { return it.BrandID })
	if err := loadItemSelectionCounts(ctx, r.AnalyticsService, u.UserID, ordered, ch); err != nil {
		return nil, err
	}
	if err := loadBrandSelectionCounts(ctx, r.AnalyticsService, u.UserID, brandIDs, ch); err != nil {
		return nil, err
	}
	itemByID := make(map[int64]inventory.Item, len(items))
	for _, it := range items {
		itemByID[it.ItemID] = it
	}
	out := make([]*itemResolver, 0, len(ordered))
	for _, id := range ordered {
		if it, ok := itemByID[id]; ok {
			out = append(out, &itemResolver{inv: r.InventoryService, it: it, ch: ch, as: asOfItemChildren(ch), globalCount: counts[id].global, personalCount: counts[id].personal})
		}
	}
	return out, nil
}

// mergeSelectionCounts merges personal and global selection counts,
// deduplicating by entity in ranked order (personal first) and capping at
// limit. Returns the ordered entity IDs and their count pairs.
func mergeSelectionCounts(personal, global []analytics.SelectionCount, limit int32) ([]int64, map[int64]countPair) {
	seen := make(map[int64]bool)
	ordered := make([]int64, 0, limit)
	counts := make(map[int64]countPair)
	add := func(c analytics.SelectionCount, personal bool) {
		if seen[c.EntityID] {
			return
		}
		seen[c.EntityID] = true
		ordered = append(ordered, c.EntityID)
		p := counts[c.EntityID]
		if personal {
			p.personal = c.SelectCount
		} else {
			p.global = c.SelectCount
		}
		counts[c.EntityID] = p
	}
	for _, c := range personal {
		add(c, true)
	}
	for _, c := range global {
		add(c, false)
	}
	if len(ordered) > int(limit) {
		ordered = ordered[:limit]
	}
	return ordered, counts
}

// Category resolves a single category by ID.
func (r *Resolver) Category(ctx context.Context, args struct{ ID graphql.ID }) (*categoryResolver, error) {
	if _, err := userFromContext(ctx); err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	c, err := r.InventoryService.GetCategoryByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return &categoryResolver{c: c}, nil
}

// Categories resolves all catalog categories.
func (r *Resolver) Categories(ctx context.Context) ([]*categoryResolver, error) {
	if _, err := userFromContext(ctx); err != nil {
		return nil, err
	}
	cats, err := r.InventoryService.ListCategories(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*categoryResolver, len(cats))
	for i := range cats {
		out[i] = &categoryResolver{c: cats[i]}
	}
	return out, nil
}

// FlavorProfiles resolves all flavor profiles.
func (r *Resolver) FlavorProfiles(ctx context.Context) ([]*flavorProfileResolver, error) {
	if _, err := userFromContext(ctx); err != nil {
		return nil, err
	}
	profiles, err := r.InventoryService.ListFlavorProfiles(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*flavorProfileResolver, len(profiles))
	for i := range profiles {
		out[i] = &flavorProfileResolver{f: profiles[i]}
	}
	return out, nil
}

// NutrientTypes resolves all nutrient types.
func (r *Resolver) NutrientTypes(ctx context.Context) ([]*nutrientTypeResolver, error) {
	if _, err := userFromContext(ctx); err != nil {
		return nil, err
	}
	types, err := r.InventoryService.ListNutrientTypes(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*nutrientTypeResolver, len(types))
	for i := range types {
		out[i] = &nutrientTypeResolver{n: types[i]}
	}
	return out, nil
}

// Item resolves a single catalog item by ID.
func (r *Resolver) Item(ctx context.Context, args struct{ ID graphql.ID }) (*itemResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	it, err := r.InventoryService.GetItemByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if !itemVisibleTo(it, u) {
		return nil, nil
	}
	ch := &itemChildren{itemCounts: make(map[int64]countPair), brandCounts: make(map[int64]countPair)}
	if err := loadItemSelectionCounts(ctx, r.AnalyticsService, u.UserID, []int64{id}, ch); err != nil {
		return nil, err
	}
	if it.BrandID != nil {
		if err := loadBrandSelectionCounts(ctx, r.AnalyticsService, u.UserID, []int64{*it.BrandID}, ch); err != nil {
			return nil, err
		}
	}
	return &itemResolver{inv: r.InventoryService, it: it, ch: ch, as: firstSource(asOfItemChildren(ch), r.allergySrc(u))}, nil
}

// ItemsByIngredient resolves the reverse lookup behind ingredient-aware
// item pickers (LEN-240): catalog rows linked to one ingredient.
func (r *Resolver) ItemsByIngredient(ctx context.Context, args struct {
	IngredientID graphql.ID
}) ([]*itemResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	ingredientID, err := parseID(string(args.IngredientID))
	if err != nil {
		return nil, err
	}
	items, err := r.InventoryService.ItemsByIngredient(ctx, u.UserID, ingredientID, 100)
	if err != nil {
		return nil, err
	}
	ch, err := loadItemChildren(ctx, r.InventoryService, r.IdentityService, r.UserPrefsService, items, u.HouseholdID, nil)
	if err != nil {
		return nil, err
	}
	out := make([]*itemResolver, len(items))
	for i := range items {
		out[i] = &itemResolver{inv: r.InventoryService, it: items[i], ch: ch, as: asOfItemChildren(ch)}
	}
	return out, nil
}

// Items resolves a paginated list of catalog items.
func (r *Resolver) Items(ctx context.Context, args struct {
	Page          int32
	PageSize      int32
	Search        *string
	BrandID       *graphql.ID
	Sort          *string
	SortDesc      *bool
	IncludeLegacy *bool
}) (*itemPageResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, pageSize := pageArgs(args.Page, args.PageSize)
	sortKey, sortDesc, err := sortArgs(args.Sort, args.SortDesc, "name")
	if err != nil {
		return nil, err
	}
	term := strings.TrimSpace(derefString(args.Search))
	includeLegacy := args.IncludeLegacy != nil && *args.IncludeLegacy
	var brandID *int64
	if args.BrandID != nil {
		b, err := parseID(string(*args.BrandID))
		if err != nil {
			return nil, err
		}
		brandID = &b
	}
	eng, err := r.entityEngagement(ctx, u.UserID, u.HouseholdID, analytics.EntityItem)
	if err != nil {
		return nil, err
	}
	favIDs, err := r.UserPrefsService.ListFavoriteItemIDs(ctx, u.UserID)
	if err != nil {
		return nil, err
	}
	rank := inventory.RankParams{
		FavoriteIDs:  favIDs,
		PersonalIDs:  eng.PersonalIDs,
		HouseholdIDs: eng.HouseholdIDs,
		GlobalIDs:    eng.GlobalIDs,
		SearchTerms:  eng.SearchTerms,
	}
	items, err := r.InventoryService.SearchItems(ctx, u.UserID, term, brandID, rank, sortKey, sortDesc, includeLegacy, pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, err
	}
	total, err := r.InventoryService.CountSearchItems(ctx, u.UserID, term, brandID, includeLegacy)
	if err != nil {
		return nil, err
	}
	ch, err := loadItemChildren(ctx, r.InventoryService, r.IdentityService, r.UserPrefsService, items, u.HouseholdID, nil)
	if err != nil {
		return nil, err
	}
	itemIDs := make([]int64, len(items))
	brandIDSet := make(map[int64]bool)
	for i, it := range items {
		itemIDs[i] = it.ItemID
		if it.BrandID != nil {
			brandIDSet[*it.BrandID] = true
		}
	}
	brandIDs := make([]int64, 0, len(brandIDSet))
	for id := range brandIDSet {
		brandIDs = append(brandIDs, id)
	}
	slices.Sort(brandIDs)
	if err := loadItemSelectionCounts(ctx, r.AnalyticsService, u.UserID, itemIDs, ch); err != nil {
		return nil, err
	}
	if err := loadBrandSelectionCounts(ctx, r.AnalyticsService, u.UserID, brandIDs, ch); err != nil {
		return nil, err
	}
	return &itemPageResolver{inv: r.InventoryService, items: items, ch: ch, page: page, pageSize: pageSize, total: int64ToInt32(total)}, nil
}

// CreateBrand adds a new approved brand (admin fast path).
func (r *Resolver) CreateBrand(ctx context.Context, args struct{ Input createBrandInput }) (*brandResolver, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return nil, err
	}
	b, err := r.InventoryService.CreateBrand(ctx, args.Input.Name, u.Email)
	if err != nil {
		return nil, err
	}
	return &brandResolver{b: b}, nil
}

// CreateCategory adds a new category.
func (r *Resolver) CreateCategory(ctx context.Context, args struct{ Input createCategoryInput }) (*categoryResolver, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return nil, err
	}
	c, err := r.InventoryService.CreateCategory(ctx, args.Input.Name, derefString(args.Input.Description), derefBool(args.Input.IsProtein), u.Email)
	if err != nil {
		return nil, err
	}
	return &categoryResolver{c: c}, nil
}

// CreateFlavorProfile adds a new flavor profile.
func (r *Resolver) CreateFlavorProfile(ctx context.Context, args struct{ Input createFlavorProfileInput }) (*flavorProfileResolver, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return nil, err
	}
	f, err := r.InventoryService.CreateFlavorProfile(ctx, args.Input.Name, u.Email)
	if err != nil {
		return nil, err
	}
	return &flavorProfileResolver{f: f}, nil
}

// CreateNutrientType adds a new nutrient type.
func (r *Resolver) CreateNutrientType(ctx context.Context, args struct{ Input createNutrientTypeInput }) (*nutrientTypeResolver, error) {
	_, err := requireAdmin(ctx)
	if err != nil {
		return nil, err
	}
	n, err := r.InventoryService.CreateNutrientType(ctx, args.Input.Name, args.Input.Unit)
	if err != nil {
		return nil, err
	}
	return &nutrientTypeResolver{n: n}, nil
}

// Ingredient resolves a single generic ingredient by ID.
func (r *Resolver) Ingredient(ctx context.Context, args struct{ ID graphql.ID }) (*ingredientResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	in, err := r.InventoryService.GetIngredientByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return &ingredientResolver{inv: r.InventoryService, in: in, as: r.allergySrc(u)}, nil
}

// Ingredients resolves a paginated list of generic ingredients, ordered by
// engagement tier and optionally filtered by a name term.
func (r *Resolver) Ingredients(ctx context.Context, args struct {
	Page     int32
	PageSize int32
	Search   *string
	Sort     *string
	SortDesc *bool
}) (*ingredientPageResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, pageSize := pageArgs(args.Page, args.PageSize)
	sortKey, sortDesc, err := sortArgs(args.Sort, args.SortDesc, "name")
	if err != nil {
		return nil, err
	}
	term := strings.TrimSpace(derefString(args.Search))
	eng, err := r.entityEngagement(ctx, u.UserID, u.HouseholdID, analytics.EntityIngredient)
	if err != nil {
		return nil, err
	}
	ingredients, err := r.InventoryService.SearchIngredients(ctx, term, inventory.RankParams{
		PersonalIDs:  eng.PersonalIDs,
		HouseholdIDs: eng.HouseholdIDs,
		GlobalIDs:    eng.GlobalIDs,
		SearchTerms:  eng.SearchTerms,
	}, sortKey, sortDesc, pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, err
	}
	total, err := r.InventoryService.CountSearchIngredients(ctx, term)
	if err != nil {
		return nil, err
	}
	// One context for the page — flags + member records batch-load once so
	// per-ingredient warnings never issue a query per row.
	as := r.allergySrc(u)
	ingredientIDs := make([]int64, len(ingredients))
	for i, in := range ingredients {
		ingredientIDs[i] = in.IngredientID
	}
	ac, err := as.loadAllergyContext(ctx, ingredientIDs, nil, nil)
	if err != nil {
		return nil, err
	}
	return &ingredientPageResolver{inv: r.InventoryService, ingredients: ingredients, as: as, ac: ac, page: page, pageSize: pageSize, total: int64ToInt32(total)}, nil
}

// CreateIngredient adds a new generic ingredient.
func (r *Resolver) CreateIngredient(ctx context.Context, args struct{ Input createIngredientInput }) (*ingredientResolver, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return nil, err
	}
	categoryID, err := optionalID(args.Input.CategoryID)
	if err != nil {
		return nil, err
	}
	var defaultUnitID *int64
	if u := strings.TrimSpace(derefString(args.Input.DefaultUnit)); u != "" {
		id, err := resolveUnitID(ctx, r.InventoryService, u)
		if err != nil {
			return nil, err
		}
		defaultUnitID = &id
	}
	in, err := r.InventoryService.CreateIngredient(ctx, inventory.Ingredient{
		Name:          args.Input.Name,
		CategoryID:    categoryID,
		DefaultUnitID: defaultUnitID,
		IsActive:      true,
	}, u.Email)
	if err != nil {
		return nil, err
	}
	return &ingredientResolver{inv: r.InventoryService, in: in, as: r.allergySrc(u)}, nil
}

// UpdateIngredient modifies an existing ingredient.
func (r *Resolver) UpdateIngredient(ctx context.Context, args struct {
	ID    graphql.ID
	Input updateIngredientInput
}) (*ingredientResolver, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	existing, err := r.InventoryService.GetIngredientByID(ctx, id)
	if err != nil {
		return nil, err
	}
	name := existing.Name
	if args.Input.Name != nil {
		name = *args.Input.Name
	}
	categoryID := existing.CategoryID
	if args.Input.CategoryID != nil {
		c, err := optionalID(args.Input.CategoryID)
		if err != nil {
			return nil, err
		}
		categoryID = c
	}
	defaultUnitID := existing.DefaultUnitID
	if args.Input.DefaultUnit != nil {
		defaultUnitID = nil
		if u := strings.TrimSpace(*args.Input.DefaultUnit); u != "" {
			id, err := resolveUnitID(ctx, r.InventoryService, u)
			if err != nil {
				return nil, err
			}
			defaultUnitID = &id
		}
	}
	isActive := existing.IsActive
	if args.Input.IsActive != nil {
		isActive = *args.Input.IsActive
	}
	in, err := r.InventoryService.UpdateIngredient(ctx, id, inventory.Ingredient{
		Name:          name,
		CategoryID:    categoryID,
		DefaultUnitID: defaultUnitID,
		IsActive:      isActive,
	}, u.Email)
	if err != nil {
		return nil, err
	}
	return &ingredientResolver{inv: r.InventoryService, in: in, as: r.allergySrc(u)}, nil
}

// DeleteIngredient removes an ingredient from the catalog.
func (r *Resolver) DeleteIngredient(ctx context.Context, args struct{ ID graphql.ID }) (bool, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return false, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return false, err
	}
	if err := r.InventoryService.DeleteIngredient(ctx, id); err != nil {
		return false, err
	}
	return true, nil
}

// GetOrCreateIngredient is the member-facing free-create: normalized-name
// dedupe means a name that already exists returns the existing row instead
// of minting a duplicate.
func (r *Resolver) GetOrCreateIngredient(ctx context.Context, args struct{ Input createIngredientInput }) (*ingredientResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	categoryID, err := optionalID(args.Input.CategoryID)
	if err != nil {
		return nil, err
	}
	var defaultUnitID *int64
	if u := strings.TrimSpace(derefString(args.Input.DefaultUnit)); u != "" {
		id, err := resolveUnitID(ctx, r.InventoryService, u)
		if err != nil {
			return nil, err
		}
		defaultUnitID = &id
	}
	in, meta, err := r.InventoryService.GetOrCreateIngredient(ctx, args.Input.Name, categoryID, defaultUnitID, u.Email)
	if err != nil {
		return nil, err
	}
	// Mutation-result metadata for the guided nutrition flow (LEN-230):
	// the client opens the branded-source popup only when this call truly
	// minted the ingredient and no canonical nutrition came with it.
	return &ingredientResolver{
		inv:               r.InventoryService,
		in:                in,
		as:                r.allergySrc(u),
		justCreated:       &meta.Created,
		nutritionAttached: &meta.NutritionAttached,
	}, nil
}

// MergeIngredient folds one ingredient into another — the admin dedupe
// tool behind the "47 carrots" safety valve.
func (r *Resolver) MergeIngredient(ctx context.Context, args struct {
	FromID graphql.ID
	IntoID graphql.ID
}) (bool, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return false, err
	}
	fromID, err := parseID(string(args.FromID))
	if err != nil {
		return false, err
	}
	intoID, err := parseID(string(args.IntoID))
	if err != nil {
		return false, err
	}
	if err := r.InventoryService.MergeIngredients(ctx, fromID, intoID); err != nil {
		return false, err
	}
	return true, nil
}

// SetItemIngredient writes the catalog-level item -> ingredient link.
// Admin-only: the link is global, so it must not be member-editable.
func (r *Resolver) SetItemIngredient(ctx context.Context, args struct {
	ItemID       graphql.ID
	IngredientID *graphql.ID
}) (bool, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return false, err
	}
	itemID, err := parseID(string(args.ItemID))
	if err != nil {
		return false, err
	}
	ingredientID, err := optionalID(args.IngredientID)
	if err != nil {
		return false, err
	}
	if err := r.InventoryService.SetItemIngredient(ctx, itemID, ingredientID, u.Email); err != nil {
		return false, err
	}
	return true, nil
}

// SetIngredientNutrients is the manual entry window's write path (LEN-234):
// replace the ingredient's panel atomically with hand-entered per-100g rows.
// Member-facing per the same provenance-stamped precedent as the guided
// attach — ingredients are global rows members already mint freely.
func (r *Resolver) SetIngredientNutrients(ctx context.Context, args struct {
	IngredientID graphql.ID
	Entries      []itemNutrientEntryInput
}) (*ingredientResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	ingredientID, err := parseID(string(args.IngredientID))
	if err != nil {
		return nil, err
	}
	entries, err := parseNutrientEntries(args.Entries)
	if err != nil {
		return nil, err
	}
	if err := r.InventoryService.SetIngredientNutrients(ctx, ingredientID, entries, u.Email); err != nil {
		return nil, err
	}
	in, err := r.InventoryService.GetIngredientByID(ctx, ingredientID)
	if err != nil {
		return nil, err
	}
	return &ingredientResolver{inv: r.InventoryService, in: in, as: r.allergySrc(u)}, nil
}

// AttachIngredientNutrition copies a branded item's nutrient panel onto an
// ingredient and writes the member-guided catalog link — the guided popup's
// pick (LEN-233). Member-facing per the getOrCreateIngredient precedent;
// writes are provenance-stamped and auditable. Returns rows copied.
func (r *Resolver) AttachIngredientNutrition(ctx context.Context, args struct {
	ItemID       graphql.ID
	IngredientID graphql.ID
}) (int32, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return 0, err
	}
	itemID, err := parseID(string(args.ItemID))
	if err != nil {
		return 0, err
	}
	ingredientID, err := parseID(string(args.IngredientID))
	if err != nil {
		return 0, err
	}
	copied, err := r.InventoryService.AttachIngredientNutritionFromItem(ctx, ingredientID, itemID, u.Email)
	if err != nil {
		return 0, err
	}
	return int64ToInt32(copied), nil
}

// SetHouseholdItemIngredient records the household-level remap — "this
// product is a different ingredient for us". Null clears the override.
func (r *Resolver) SetHouseholdItemIngredient(ctx context.Context, args struct {
	ItemID       graphql.ID
	IngredientID *graphql.ID
}) (bool, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return false, err
	}
	itemID, err := parseID(string(args.ItemID))
	if err != nil {
		return false, err
	}
	ingredientID, err := optionalID(args.IngredientID)
	if err != nil {
		return false, err
	}
	if ingredientID == nil {
		if err := r.UserPrefsService.ClearItemIngredientOverride(ctx, u.HouseholdID, itemID); err != nil {
			if errors.Is(err, domainerr.ErrNotFound) {
				return true, nil
			}
			return false, err
		}
		return true, nil
	}
	if err := r.UserPrefsService.SetItemIngredientOverride(ctx, u.HouseholdID, itemID, *ingredientID, u.Email); err != nil {
		return false, err
	}
	return true, nil
}

// ingredientResolver resolves Ingredient fields. ac carries the page's
// batch-loaded allergen context; as backs lazy loads when it is absent.
type ingredientResolver struct {
	inv ItemReader
	in  inventory.Ingredient
	as  *allergySource
	ac  *allergyContext
	// justCreated and nutritionAttached are mutation-result metadata —
	// populated only by the getOrCreateIngredient mutation, null
	// everywhere else the type surfaces.
	justCreated       *bool
	nutritionAttached *bool
}

// JustCreated reports whether the getOrCreateIngredient call minted this
// row rather than returning an existing one (exact-name dedupe or
// canonical fold). Null outside that mutation.
func (r *ingredientResolver) JustCreated() *bool { return r.justCreated }

// NutritionAttached reports whether USDA canonical rows donated their
// nutrient panel to this ingredient during creation. Null outside the
// getOrCreateIngredient mutation.
func (r *ingredientResolver) NutritionAttached() *bool { return r.nutritionAttached }

func (r *ingredientResolver) ID() graphql.ID {
	return graphql.ID(strconv.FormatInt(r.in.IngredientID, 10))
}

func (r *ingredientResolver) Name() string { return r.in.Name }

// DefaultUnit renders the ingredient's default unit name, when set.
func (r *ingredientResolver) DefaultUnit(ctx context.Context) (*string, error) {
	return unitNamePtr(ctx, r.inv, nil, r.in.DefaultUnitID)
}

func (r *ingredientResolver) IsActive() bool { return r.in.IsActive }

func (r *ingredientResolver) Category(ctx context.Context) (*categoryResolver, error) {
	if r.in.CategoryID == nil {
		return nil, nil
	}
	c, err := r.inv.GetCategoryByID(ctx, *r.in.CategoryID)
	if err != nil {
		return nil, err
	}
	return &categoryResolver{c: c}, nil
}

func (r *ingredientResolver) allergenCtx(ctx context.Context) (*allergyContext, error) {
	if r.ac != nil {
		return r.ac, nil
	}
	return lazyAllergenCtx(ctx, r.as, []int64{r.in.IngredientID}, nil)
}

// Allergens resolves the ingredient's canonical allergen flags.
func (r *ingredientResolver) Allergens(ctx context.Context) ([]*allergenFlagResolver, error) {
	ac, err := r.allergenCtx(ctx)
	if err != nil {
		return nil, err
	}
	return ac.flagResolvers(ac.ingredientSet(r.in.IngredientID)), nil
}

// AllergyWarnings resolves which household members conflict with this
// ingredient's flags.
func (r *ingredientResolver) AllergyWarnings(ctx context.Context) ([]*allergyWarningResolver, error) {
	ac, err := r.allergenCtx(ctx)
	if err != nil {
		return nil, err
	}
	return ac.warningResolvers(ac.ingredientSet(r.in.IngredientID)), nil
}

type ingredientPageResolver struct {
	inv         ItemReader
	ingredients []inventory.Ingredient
	as          *allergySource
	ac          *allergyContext
	page        int32
	pageSize    int32
	total       int32
}

func (r *ingredientPageResolver) Items() []*ingredientResolver {
	out := make([]*ingredientResolver, len(r.ingredients))
	for i := range r.ingredients {
		out[i] = &ingredientResolver{inv: r.inv, in: r.ingredients[i], as: r.as, ac: r.ac}
	}
	return out
}

func (r *ingredientPageResolver) PageInfo() *pageInfoResolver {
	return &pageInfoResolver{page: r.page, pageSize: r.pageSize, total: r.total}
}

type createIngredientInput struct {
	Name        string
	CategoryID  *graphql.ID
	DefaultUnit *string
}

type updateIngredientInput struct {
	Name        *string
	CategoryID  *graphql.ID
	DefaultUnit *string
	IsActive    *bool
}

// Units resolves all canonical units of measure.
func (r *Resolver) Units(ctx context.Context) ([]*unitResolver, error) {
	if _, err := userFromContext(ctx); err != nil {
		return nil, err
	}
	units, err := r.InventoryService.ListUnits(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*unitResolver, len(units))
	for i := range units {
		out[i] = &unitResolver{u: units[i]}
	}
	return out, nil
}

// unitResolver resolves Unit fields.
type unitResolver struct{ u inventory.Unit }

func (r *unitResolver) ID() graphql.ID { return graphql.ID(strconv.FormatInt(r.u.UnitID, 10)) }

func (r *unitResolver) Name() string { return r.u.Name }

func (r *unitResolver) Abbreviation() *string { return nilIfEmpty(r.u.Abbreviation) }

func (r *unitResolver) Kind() string { return r.u.Kind }

func (r *unitResolver) IsActive() bool { return r.u.IsActive }

func (r *unitResolver) ToBaseFactor() *float64 { return r.u.ToBaseFactor }

// CreateItem creates a new catalog item.
func (r *Resolver) CreateItem(ctx context.Context, args struct{ Input createItemInput }) (*itemResolver, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return nil, err
	}
	brandID, err := optionalID(args.Input.BrandID)
	if err != nil {
		return nil, err
	}
	catID, err := parseID(string(args.Input.CategoryID))
	if err != nil {
		return nil, err
	}
	unitID, err := resolveUnitID(ctx, r.InventoryService, args.Input.Unit)
	if err != nil {
		return nil, err
	}
	netWeight, isMetric, err := parseNetWeightInput(args.Input.NetWeight, args.Input.IsMetric)
	if err != nil {
		return nil, err
	}
	it, err := r.InventoryService.CreateItem(ctx, inventory.Item{
		Name:       args.Input.Name,
		BrandID:    brandID,
		Upc12:      derefString(args.Input.Upc12),
		Upc14:      derefString(args.Input.Upc14),
		CategoryID: catID,
		UnitID:     unitID,
		NetWeight:  netWeight,
		IsMetric:   isMetric,
	}, u.Email)
	if err != nil {
		return nil, itemWriteError(err)
	}
	return &itemResolver{inv: r.InventoryService, it: it, as: r.allergySrc(u)}, nil
}

// ItemByUpc resolves a catalog item by barcode. Digit length selects the
// column: 12 → upc12, 13 → left-padded to GTIN-14 → upc14, 14 → upc14.
// Other lengths and non-numeric input return null (scan "not found"),
// except empty/non-digit input which is a client error.
func (r *Resolver) ItemByUpc(ctx context.Context, args struct{ Code string }) (*itemResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	code := strings.TrimSpace(args.Code)
	if code == "" {
		return nil, badInputf("code must not be empty")
	}
	for _, ch := range code {
		if !unicode.IsDigit(ch) {
			return nil, badInputf("code must contain only digits")
		}
	}
	switch len(code) {
	case 12:
	case 13:
		code = "0" + code
	case 14:
	default:
		return nil, nil
	}
	it, err := r.InventoryService.GetItemByUpc(ctx, code, u.UserID)
	if errors.Is(err, domainerr.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &itemResolver{inv: r.InventoryService, it: it, as: r.allergySrc(u)}, nil
}

// ImportableItems resolves the import-on-pick staging offers (LEN-199):
// unactivated FDC rows matching the search term, display-composed so the
// picker shows the canonical names the materialized rows will carry.
func (r *Resolver) ImportableItems(ctx context.Context, args struct {
	Search string
	Cap    int32
}) ([]*importableItemResolver, error) {
	if _, err := userFromContext(ctx); err != nil {
		return nil, err
	}
	term := strings.TrimSpace(args.Search)
	if term == "" {
		return nil, nil
	}
	limit := args.Cap
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	rows, err := r.InventoryService.SearchImportableItems(ctx, term, limit)
	if err != nil {
		return nil, err
	}
	out := make([]*importableItemResolver, len(rows))
	for i := range rows {
		out[i] = &importableItemResolver{ii: rows[i]}
	}
	return out, nil
}

type importableItemResolver struct {
	ii inventory.ImportableItem
}

func (r *importableItemResolver) BatchID() graphql.ID {
	return graphql.ID(strconv.FormatInt(r.ii.BatchID, 10))
}
func (r *importableItemResolver) FdcID() graphql.ID {
	return graphql.ID(strconv.FormatInt(r.ii.FdcID, 10))
}
func (r *importableItemResolver) DisplayName() string      { return r.ii.DisplayName }
func (r *importableItemResolver) BrandDisplay() string     { return r.ii.BrandDisplay }
func (r *importableItemResolver) Category() string         { return r.ii.Category }
func (r *importableItemResolver) ServingSize() *float64    { return r.ii.ServingSize }
func (r *importableItemResolver) ServingSizeUnit() string  { return r.ii.ServingSizeUnit }
func (r *importableItemResolver) HouseholdServing() string { return r.ii.HouseholdServing }
func (r *importableItemResolver) Gtin14() string           { return r.ii.Gtin14 }

// MaterializeImportableItem is the pick itself (LEN-199): insert the
// canonical catalog row for a staged FDC row — or link the barcode twin
// when one exists — and return it ready for use. Idempotent, so a re-pick
// or double-submit returns the same row.
func (r *Resolver) MaterializeImportableItem(ctx context.Context, args struct {
	BatchID graphql.ID
	FdcID   graphql.ID
}) (*itemResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	batchID, err := parseID(string(args.BatchID))
	if err != nil {
		return nil, err
	}
	fdcID, err := parseID(string(args.FdcID))
	if err != nil {
		return nil, err
	}
	itemID, err := r.InventoryService.MaterializeImportableItem(ctx, batchID, fdcID, fmt.Sprintf("user:%d", u.UserID))
	if err != nil {
		return nil, err
	}
	it, err := r.InventoryService.GetItemByID(ctx, itemID)
	if err != nil {
		return nil, err
	}
	return &itemResolver{inv: r.InventoryService, it: it, as: r.allergySrc(u)}, nil
}

// PendingItems resolves the admin queue of user-submitted items awaiting
// approval, oldest first.
func (r *Resolver) PendingItems(ctx context.Context, args struct {
	Page     int32
	PageSize int32
}) (*itemPageResolver, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return nil, err
	}
	page, pageSize := pageArgs(args.Page, args.PageSize)
	items, err := r.InventoryService.ListPendingItems(ctx, pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, err
	}
	total, err := r.InventoryService.CountPendingItems(ctx)
	if err != nil {
		return nil, err
	}
	// Admin browse is catalog-scoped — pass 0 so resolution ignores
	// household overrides.
	ch, err := loadItemChildren(ctx, r.InventoryService, nil, nil, items, 0, nil)
	if err != nil {
		return nil, err
	}
	return &itemPageResolver{inv: r.InventoryService, items: items, ch: ch, page: page, pageSize: pageSize, total: int64ToInt32(total)}, nil
}

// SubmitItem creates a catalog item in 'pending' status on behalf of the
// current user. Pending items are visible to (and editable by) their
// submitter until an admin approves or rejects them.
func (r *Resolver) SubmitItem(ctx context.Context, args struct{ Input createItemInput }) (*itemResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	brandID, err := optionalID(args.Input.BrandID)
	if err != nil {
		return nil, err
	}
	catID, err := parseID(string(args.Input.CategoryID))
	if err != nil {
		return nil, err
	}
	unitID, err := resolveUnitID(ctx, r.InventoryService, args.Input.Unit)
	if err != nil {
		return nil, err
	}
	netWeight, isMetric, err := parseNetWeightInput(args.Input.NetWeight, args.Input.IsMetric)
	if err != nil {
		return nil, err
	}
	it, err := r.InventoryService.SubmitItem(ctx, inventory.Item{
		Name:       args.Input.Name,
		BrandID:    brandID,
		Upc12:      derefString(args.Input.Upc12),
		Upc14:      derefString(args.Input.Upc14),
		CategoryID: catID,
		UnitID:     unitID,
		NetWeight:  netWeight,
		IsMetric:   isMetric,
	}, u.UserID, u.Email)
	if err != nil {
		return nil, itemWriteError(err)
	}
	return &itemResolver{inv: r.InventoryService, it: it, as: r.allergySrc(u)}, nil
}

// ApproveItem marks a pending item approved so it becomes visible to all
// users. Admin only.
func (r *Resolver) ApproveItem(ctx context.Context, args struct{ ID graphql.ID }) (*itemResolver, error) {
	return r.setItemStatus(ctx, args.ID, inventory.ItemStatusApproved)
}

// RejectItem marks a pending item rejected so it is hidden from everyone.
// Admin only.
func (r *Resolver) RejectItem(ctx context.Context, args struct{ ID graphql.ID }) (*itemResolver, error) {
	return r.setItemStatus(ctx, args.ID, inventory.ItemStatusRejected)
}

func (r *Resolver) setItemStatus(ctx context.Context, id graphql.ID, status string) (*itemResolver, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return nil, err
	}
	itemID, err := parseID(string(id))
	if err != nil {
		return nil, err
	}
	if err := r.InventoryService.SetItemStatus(ctx, itemID, status, u.UserID, u.Email); err != nil {
		return nil, err
	}
	it, err := r.InventoryService.GetItemByID(ctx, itemID)
	if err != nil {
		return nil, err
	}
	return &itemResolver{inv: r.InventoryService, it: it, as: r.allergySrc(u)}, nil
}

// SetItemNutrients replaces all nutrient values on an item in one
// transaction. Admins may edit any item; other users may edit only their
// own pending submissions.
func (r *Resolver) SetItemNutrients(ctx context.Context, args struct {
	ItemID  graphql.ID
	Entries []itemNutrientEntryInput
}) (*itemResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	itemID, err := parseID(string(args.ItemID))
	if err != nil {
		return nil, err
	}
	it, err := r.InventoryService.GetItemByID(ctx, itemID)
	if err != nil {
		return nil, err
	}
	if !canModifyItem(it, u) {
		return nil, forbiddenf("you can only modify items you submitted while they are pending")
	}
	entries, err := parseNutrientEntries(args.Entries)
	if err != nil {
		return nil, err
	}
	if err := r.InventoryService.SetItemNutrients(ctx, itemID, entries, u.Email); err != nil {
		return nil, itemWriteError(err)
	}
	updated, err := r.InventoryService.GetItemByID(ctx, itemID)
	if err != nil {
		return nil, err
	}
	return &itemResolver{inv: r.InventoryService, it: updated, as: r.allergySrc(u)}, nil
}

// itemNutritionPanelResolver resolves the display-ready per-item nutrient
// panel. Unlike NutritionTotals there is no aggregation completeness — a
// panel either exists or it does not.
type itemNutritionPanelResolver struct {
	entries          []*nutritionResolver
	sourceIngredient *string
}

func (r *itemNutritionPanelResolver) Entries() []*nutritionResolver { return r.entries }

func (r *itemNutritionPanelResolver) SourceIngredient() *string { return r.sourceIngredient }

// ItemNutrition returns the nutrient panel the item surface displays —
// the same rows the planner's read model counts when this item is used.
// The override-aware linked ingredient's direct panel wins over the
// item's own rows, mirroring the aggregation chain; amounts are
// normalized to per 100 g of panel basis.
func (r *Resolver) ItemNutrition(ctx context.Context, args struct {
	ItemID graphql.ID
}) (*itemNutritionPanelResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	itemID, err := parseID(string(args.ItemID))
	if err != nil {
		return nil, err
	}
	if _, err := r.InventoryService.GetItemByID(ctx, itemID); err != nil {
		return nil, err
	}

	// Ingredient-direct panels win before the item's own rows — the same
	// precedence the planner counts with (LEN-200).
	ingredientID, err := r.InventoryService.ResolveItemIngredient(ctx, u.HouseholdID, itemID)
	if err != nil {
		return nil, err
	}
	if ingredientID != nil {
		panels, err := r.InventoryService.IngredientNutrientsBatch(ctx, []int64{*ingredientID})
		if err != nil {
			return nil, err
		}
		if panel := panels[*ingredientID]; len(panel) > 0 {
			ingredient, err := r.InventoryService.GetIngredientByID(ctx, *ingredientID)
			if err != nil {
				return nil, err
			}
			entries := make([]*nutritionResolver, 0, len(panel))
			for _, n := range panel {
				entries = append(entries, &nutritionResolver{nutrition: nutrition{
					Name:   n.Name,
					Unit:   n.Unit,
					Amount: nutrientPer100g(n.Amount, n.BasisQuantity),
				}})
			}
			return &itemNutritionPanelResolver{entries: entries, sourceIngredient: &ingredient.Name}, nil
		}
	}

	rows, err := r.InventoryService.ListFoodNutrientsByItem(ctx, itemID)
	if err != nil {
		return nil, err
	}
	entries := make([]*nutritionResolver, 0, len(rows))
	for _, n := range rows {
		entries = append(entries, &nutritionResolver{nutrition: nutrition{
			Name:   n.Name,
			Unit:   n.Unit,
			Amount: nutrientPer100g(n.Amount, n.BasisQuantity),
		}})
	}
	return &itemNutritionPanelResolver{entries: entries}, nil
}

// nutrientPer100g normalizes a panel amount to the per-100-gram display
// basis. Panels declare their own basis quantity (grams); the FDC import
// writes per-100-g rows, so this is a no-op for catalog data and corrects
// any nonstandard basis rather than misreporting it.
func nutrientPer100g(amount, basisQuantity float64) float64 {
	if basisQuantity > 0 && basisQuantity != 100 {
		return amount * 100 / basisQuantity
	}
	return amount
}

// parseNutrientEntries validates and converts GraphQL nutrient inputs,
// rejecting duplicate nutrient IDs and negative amounts.
func parseNutrientEntries(in []itemNutrientEntryInput) ([]inventory.NutrientEntry, error) {
	entries := make([]inventory.NutrientEntry, len(in))
	seen := make(map[int64]bool)
	for i, e := range in {
		nutrientID, err := parseID(string(e.NutrientID))
		if err != nil {
			return nil, err
		}
		if seen[nutrientID] {
			return nil, badInputf("duplicate nutrientId %d", nutrientID)
		}
		seen[nutrientID] = true
		if e.Amount < 0 {
			return nil, badInputf("amount must not be negative")
		}
		entries[i] = inventory.NutrientEntry{NutrientID: nutrientID, Amount: e.Amount}
	}
	return entries, nil
}

// itemVisibleTo reports whether a catalog item may be shown to the user:
// approved items are public, pending items are visible to their submitter
// and to admins, rejected items are hidden from everyone but admins.
func itemVisibleTo(it inventory.Item, u currentuser.User) bool {
	switch it.Status {
	case "", inventory.ItemStatusApproved:
		return true
	case inventory.ItemStatusPending:
		return u.IsAdmin || (it.SubmittedByUserID != nil && *it.SubmittedByUserID == u.UserID)
	default:
		return u.IsAdmin
	}
}

// canModifyItem reports whether the user may edit catalog item it: admins
// always may; the submitter may while the item is still pending.
func canModifyItem(it inventory.Item, u currentuser.User) bool {
	if u.IsAdmin {
		return true
	}
	return it.Status == inventory.ItemStatusPending &&
		it.SubmittedByUserID != nil && *it.SubmittedByUserID == u.UserID
}

// parseNetWeightInput validates and normalizes the net weight fields from a
// create/update item input. Both fields are optional; a missing or zero weight
// is stored as NULL.
func parseNetWeightInput(netWeight *float64, isMetric *bool) (*float64, bool, error) {
	metric := false
	if isMetric != nil {
		metric = *isMetric
	}
	if netWeight == nil || *netWeight == 0 {
		return nil, metric, nil
	}
	if *netWeight < 0 {
		return nil, false, badInputf("netWeight must be non-negative")
	}
	return netWeight, metric, nil
}

// itemWriteError maps a service-layer write failure to a client-safe error:
// unique violations (duplicate name+brand or UPC) become CONFLICT.
func itemWriteError(err error) error {
	if errors.Is(err, domainerr.ErrConflict) {
		return &clientError{msg: "an item with that name, brand or barcode already exists", code: codeConflict}
	}
	return err
}

// brandWriteError maps a service-layer brand write failure to a client-safe
// error: unique name violations become CONFLICT.
func brandWriteError(err error) error {
	if errors.Is(err, domainerr.ErrConflict) {
		return &clientError{msg: "a brand with that name already exists", code: codeConflict}
	}
	return err
}

// AddFoodNutrient adds a nutrient value to a catalog item.
func (r *Resolver) AddFoodNutrient(ctx context.Context, args struct{ Input addFoodNutrientInput }) (*foodNutrientResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	itemID, err := parseID(string(args.Input.ItemID))
	if err != nil {
		return nil, err
	}
	nutrientID, err := parseID(string(args.Input.NutrientID))
	if err != nil {
		return nil, err
	}
	if err := r.requireItemModifiable(ctx, itemID, u); err != nil {
		return nil, err
	}
	n, err := r.InventoryService.CreateFoodNutrient(ctx, itemID, nutrientID, args.Input.Amount, u.Email)
	if err != nil {
		return nil, err
	}
	return &foodNutrientResolver{nutrient: n}, nil
}

// RemoveFoodNutrient removes a nutrient value from an item.
func (r *Resolver) RemoveFoodNutrient(ctx context.Context, args struct {
	ItemID     graphql.ID
	NutrientID graphql.ID
}) (bool, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return false, err
	}
	itemID, err := parseID(string(args.ItemID))
	if err != nil {
		return false, err
	}
	nutrientID, err := parseID(string(args.NutrientID))
	if err != nil {
		return false, err
	}
	if err := r.requireItemModifiable(ctx, itemID, u); err != nil {
		return false, err
	}
	if err := r.InventoryService.DeleteFoodNutrient(ctx, itemID, nutrientID); err != nil {
		return false, err
	}
	return true, nil
}

// AddFoodFlavor adds a flavor profile to a catalog item.
func (r *Resolver) AddFoodFlavor(ctx context.Context, args struct{ Input addFoodFlavorInput }) (*foodFlavorResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	itemID, err := parseID(string(args.Input.ItemID))
	if err != nil {
		return nil, err
	}
	flavorID, err := parseID(string(args.Input.FlavorID))
	if err != nil {
		return nil, err
	}
	intensity, err := checkedInt16(args.Input.Intensity, "intensity", 1, 5)
	if err != nil {
		return nil, err
	}
	if err := r.requireItemModifiable(ctx, itemID, u); err != nil {
		return nil, err
	}
	f, err := r.InventoryService.CreateFoodFlavor(ctx, itemID, flavorID, intensity, u.Email)
	if err != nil {
		return nil, err
	}
	return &foodFlavorResolver{flavor: f}, nil
}

// RemoveFoodFlavor removes a flavor profile from an item.
func (r *Resolver) RemoveFoodFlavor(ctx context.Context, args struct {
	ItemID   graphql.ID
	FlavorID graphql.ID
}) (bool, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return false, err
	}
	itemID, err := parseID(string(args.ItemID))
	if err != nil {
		return false, err
	}
	flavorID, err := parseID(string(args.FlavorID))
	if err != nil {
		return false, err
	}
	if err := r.requireItemModifiable(ctx, itemID, u); err != nil {
		return false, err
	}
	if err := r.InventoryService.DeleteFoodFlavor(ctx, itemID, flavorID); err != nil {
		return false, err
	}
	return true, nil
}

// UpdateItem modifies an existing catalog item. Admins may edit any item;
// other users may edit only their own pending submissions.
func (r *Resolver) UpdateItem(ctx context.Context, args struct {
	ID    graphql.ID
	Input updateItemInput
}) (*itemResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	existing, err := r.InventoryService.GetItemByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if !canModifyItem(existing, u) {
		return nil, forbiddenf("you can only modify items you submitted while they are pending")
	}
	patch, err := r.mergeItemPatch(ctx, existing, args.Input)
	if err != nil {
		return nil, err
	}
	if err := r.InventoryService.UpdateItem(ctx, id, patch, u.Email); err != nil {
		return nil, err
	}
	updated, err := r.InventoryService.GetItemByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return &itemResolver{inv: r.InventoryService, it: updated, as: r.allergySrc(u)}, nil
}

// mergeItemPatch applies a PATCH-style input over the existing item: nil
// input fields keep their current values.
func (r *Resolver) mergeItemPatch(ctx context.Context, existing inventory.Item, in updateItemInput) (inventory.Item, error) {
	patch := existing
	patch.ItemID = 0 // identity is passed separately to UpdateItem
	var err error
	if patch.BrandID, err = coalesceOptionalID(existing.BrandID, in.BrandID); err != nil {
		return patch, err
	}
	if patch.CategoryID, err = coalesceID(existing.CategoryID, in.CategoryID); err != nil {
		return patch, err
	}
	if in.Unit != nil {
		patch.UnitID, err = resolveUnitID(ctx, r.InventoryService, *in.Unit)
		if err != nil {
			return patch, err
		}
	}
	if in.NetWeight != nil {
		if *in.NetWeight <= 0 {
			return patch, badInputf("netWeight must be greater than zero")
		}
		patch.NetWeight = in.NetWeight
	}
	patch.Name = coalesce(existing.Name, in.Name)
	patch.Upc12 = coalesce(existing.Upc12, in.Upc12)
	patch.Upc14 = coalesce(existing.Upc14, in.Upc14)
	patch.IsMetric = coalesce(existing.IsMetric, in.IsMetric)
	return patch, nil
}

// DeleteItem removes a catalog item.
func (r *Resolver) DeleteItem(ctx context.Context, args struct{ ID graphql.ID }) (bool, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return false, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return false, err
	}
	if err := r.InventoryService.DeleteItem(ctx, id); err != nil {
		return false, err
	}
	return true, nil
}

// itemResolver resolves Item fields. When ch is non-nil its batch-loaded
// maps are used instead of per-item service calls.
type itemResolver struct {
	inv           ItemReader
	it            inventory.Item
	ch            *itemChildren
	as            *allergySource
	globalCount   int64
	personalCount int64
}

func (r *itemResolver) ID() graphql.ID { return graphql.ID(strconv.FormatInt(r.it.ItemID, 10)) }

func (r *itemResolver) Name() string { return r.it.Name }

func (r *itemResolver) Upc12() *string { return nilIfEmpty(r.it.Upc12) }

func (r *itemResolver) Upc14() *string { return nilIfEmpty(r.it.Upc14) }

func (r *itemResolver) Unit(ctx context.Context) (string, error) {
	var units map[int64]inventory.Unit
	if r.ch != nil {
		units = r.ch.units
	}
	return unitName(ctx, r.inv, units, r.it.UnitID)
}

func (r *itemResolver) Brand(ctx context.Context) (*brandResolver, error) {
	if r.it.BrandID == nil {
		return nil, nil
	}
	if r.ch != nil && r.ch.brands != nil {
		b, ok := r.ch.brands[*r.it.BrandID]
		if ok {
			out := &brandResolver{b: b}
			if p, ok := r.ch.brandCounts[*r.it.BrandID]; ok {
				out.globalCount = p.global
				out.personalCount = p.personal
			}
			return out, nil
		}
	}
	b, err := r.inv.GetBrandByID(ctx, *r.it.BrandID)
	if err != nil {
		return nil, err
	}
	return &brandResolver{b: b}, nil
}

func (r *itemResolver) Category(ctx context.Context) (*categoryResolver, error) {
	if r.ch != nil && r.ch.categories != nil {
		c, ok := r.ch.categories[r.it.CategoryID]
		if ok {
			return &categoryResolver{c: c}, nil
		}
	}
	c, err := r.inv.GetCategoryByID(ctx, r.it.CategoryID)
	if err != nil {
		return nil, err
	}
	return &categoryResolver{c: c}, nil
}

func (r *itemResolver) Nutrients(ctx context.Context) ([]*foodNutrientResolver, error) {
	var nutrients []inventory.FoodNutrient
	if r.ch != nil && r.ch.nutrients != nil {
		nutrients = r.ch.nutrients[r.it.ItemID]
	} else {
		var err error
		nutrients, err = r.inv.ListFoodNutrientsByItem(ctx, r.it.ItemID)
		if err != nil {
			return nil, err
		}
	}
	out := make([]*foodNutrientResolver, len(nutrients))
	for i := range nutrients {
		out[i] = &foodNutrientResolver{nutrient: nutrients[i]}
	}
	return out, nil
}

func (r *itemResolver) Flavors(ctx context.Context) ([]*foodFlavorResolver, error) {
	var flavors []inventory.FoodFlavor
	if r.ch != nil && r.ch.flavors != nil {
		flavors = r.ch.flavors[r.it.ItemID]
	} else {
		var err error
		flavors, err = r.inv.ListFoodFlavorsByItem(ctx, r.it.ItemID)
		if err != nil {
			return nil, err
		}
	}
	out := make([]*foodFlavorResolver, len(flavors))
	for i := range flavors {
		out[i] = &foodFlavorResolver{flavor: flavors[i]}
	}
	return out, nil
}

func (r *itemResolver) SelectionCount() int32 {
	if r.ch != nil {
		if p, ok := r.ch.itemCounts[r.it.ItemID]; ok {
			return int64ToInt32(p.global)
		}
	}
	return int64ToInt32(r.globalCount)
}

func (r *itemResolver) PersonalSelectionCount() int32 {
	if r.ch != nil {
		if p, ok := r.ch.itemCounts[r.it.ItemID]; ok {
			return int64ToInt32(p.personal)
		}
	}
	return int64ToInt32(r.personalCount)
}

// Status is the moderation state of the catalog row: "approved" for normal
// items, "pending" for user submissions awaiting review, "rejected" for
// declined submissions.
func (r *itemResolver) Status() string {
	if r.it.Status == "" {
		return inventory.ItemStatusApproved
	}
	return r.it.Status
}

// SubmittedByMe reports whether the current user submitted this item.
func (r *itemResolver) SubmittedByMe(ctx context.Context) bool {
	if r.it.SubmittedByUserID == nil {
		return false
	}
	u, ok := currentuser.FromContext(ctx)
	return ok && *r.it.SubmittedByUserID == u.UserID
}

func (r *itemResolver) NetWeight() *float64 { return r.it.NetWeight }

func (r *itemResolver) IsMetric() bool { return r.it.IsMetric }

// Ingredient resolves the catalog-level generic ingredient this branded
// item is linked to, or null when unlinked.
func (r *itemResolver) Ingredient(ctx context.Context) (*ingredientResolver, error) {
	if r.it.IngredientID == nil {
		return nil, nil
	}
	return r.ingredientByID(ctx, *r.it.IngredientID)
}

// HouseholdIngredient resolves the override-aware ingredient: the
// household's remap when one exists, else the catalog link. This is the
// resolution stock rollups and recipe matching actually use.
func (r *itemResolver) HouseholdIngredient(ctx context.Context) (*ingredientResolver, error) {
	var id *int64
	found := false
	if r.ch != nil {
		if resolved, ok := r.ch.resolved[r.it.ItemID]; ok {
			id, found = resolved, true
		}
	}
	if !found {
		slog.Default().Warn("item.householdIngredient missed preload; lazy-loading", "item_id", r.it.ItemID)
		u, ok := currentuser.FromContext(ctx)
		if !ok {
			return nil, errUnauthenticated()
		}
		resolved, err := r.inv.ResolveItemIngredient(ctx, u.HouseholdID, r.it.ItemID)
		if err != nil {
			return nil, err
		}
		id = resolved
	}
	if id == nil {
		return nil, nil
	}
	return r.ingredientByID(ctx, *id)
}

// allergenCtx returns the preloaded context or builds one lazily — the
// warnings fields never report an empty set when data could be loaded.
func (r *itemResolver) allergenCtx(ctx context.Context) (*allergyContext, error) {
	if r.ch != nil && r.ch.ac != nil {
		return r.ch.ac, nil
	}
	return lazyAllergenCtx(ctx, r.as, nil, []int64{r.it.ItemID})
}

// Allergens resolves the item's merged allergen flags: the override-aware
// ingredient's flags unioned with this product's own flags.
func (r *itemResolver) Allergens(ctx context.Context) ([]*allergenFlagResolver, error) {
	ac, err := r.allergenCtx(ctx)
	if err != nil {
		return nil, err
	}
	return ac.flagResolvers(ac.itemSet(r.it)), nil
}

// AllergyWarnings resolves which household members conflict with this
// item's allergen set.
func (r *itemResolver) AllergyWarnings(ctx context.Context) ([]*allergyWarningResolver, error) {
	ac, err := r.allergenCtx(ctx)
	if err != nil {
		return nil, err
	}
	return ac.warningResolvers(ac.itemSet(r.it)), nil
}

// ingredientByID renders an ingredient from the preloaded map, falling
// back to a lazy fetch when the preload missed it.
func (r *itemResolver) ingredientByID(ctx context.Context, ingredientID int64) (*ingredientResolver, error) {
	if r.ch != nil {
		if in, ok := r.ch.ingredients[ingredientID]; ok {
			return &ingredientResolver{inv: r.inv, in: in, as: firstSource(asOfItemChildren(r.ch), r.as)}, nil
		}
	}
	in, err := r.inv.GetIngredientByID(ctx, ingredientID)
	if err != nil {
		if errors.Is(err, domainerr.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &ingredientResolver{inv: r.inv, in: in, as: firstSource(asOfItemChildren(r.ch), r.as)}, nil
}

// requireItemModifiable loads the item and returns FORBIDDEN unless the
// user may edit it (admin, or submitter of a still-pending item).
func (r *Resolver) requireItemModifiable(ctx context.Context, itemID int64, u currentuser.User) error {
	it, err := r.InventoryService.GetItemByID(ctx, itemID)
	if err != nil {
		return err
	}
	if !canModifyItem(it, u) {
		return forbiddenf("you can only modify items you submitted while they are pending")
	}
	return nil
}

type brandResolver struct {
	b             inventory.Brand
	globalCount   int64
	personalCount int64
}

func (r *brandResolver) ID() graphql.ID { return graphql.ID(strconv.FormatInt(r.b.BrandID, 10)) }

func (r *brandResolver) Name() string { return r.b.Name }

func (r *brandResolver) SelectionCount() int32         { return int64ToInt32(r.globalCount) }
func (r *brandResolver) PersonalSelectionCount() int32 { return int64ToInt32(r.personalCount) }

func (r *brandResolver) Status() string { return r.b.Status }

func (r *brandResolver) SubmittedByMe(ctx context.Context) bool {
	if r.b.SubmittedByUserID == nil {
		return false
	}
	u, ok := currentuser.FromContext(ctx)
	return ok && *r.b.SubmittedByUserID == u.UserID
}

type categoryResolver struct{ c inventory.Category }

func (r *categoryResolver) ID() graphql.ID { return graphql.ID(strconv.FormatInt(r.c.CategoryID, 10)) }

func (r *categoryResolver) Name() string { return r.c.Name }

func (r *categoryResolver) Description() *string { return nilIfEmpty(r.c.Description) }

func (r *categoryResolver) IsActive() bool { return r.c.IsActive }

// IsProtein reports whether items in this category count as protein for
// the defrost-reminder sweep.
func (r *categoryResolver) IsProtein() bool { return r.c.IsProtein }

// flavorProfileResolver resolves an inventory flavor profile.
type flavorProfileResolver struct{ f inventory.FlavorProfile }

func (r *flavorProfileResolver) ID() graphql.ID {
	return graphql.ID(strconv.FormatInt(r.f.FlavorID, 10))
}

func (r *flavorProfileResolver) Name() string { return r.f.Name }

func (r *flavorProfileResolver) IsActive() bool { return r.f.IsActive }

// nutrientTypeResolver resolves an inventory nutrient type.
type nutrientTypeResolver struct{ n inventory.NutrientType }

func (r *nutrientTypeResolver) ID() graphql.ID {
	return graphql.ID(strconv.FormatInt(r.n.NutrientID, 10))
}

func (r *nutrientTypeResolver) Name() string { return r.n.Name }

func (r *nutrientTypeResolver) Unit() string { return r.n.Unit }

// foodNutrientResolver resolves an item's nutrient value.
type foodNutrientResolver struct{ nutrient inventory.FoodNutrient }

func (r *foodNutrientResolver) Nutrient(context.Context) (*nutrientTypeResolver, error) {
	return &nutrientTypeResolver{n: inventory.NutrientType{
		NutrientID: r.nutrient.NutrientID,
		Name:       r.nutrient.Name,
		Unit:       r.nutrient.Unit,
	}}, nil
}

func (r *foodNutrientResolver) Amount() float64 { return r.nutrient.Amount }

// foodFlavorResolver resolves an item's flavor profile.
type foodFlavorResolver struct{ flavor inventory.FoodFlavor }

func (r *foodFlavorResolver) Flavor(context.Context) (*flavorProfileResolver, error) {
	return &flavorProfileResolver{f: inventory.FlavorProfile{
		FlavorID: r.flavor.FlavorID,
		Name:     r.flavor.Name,
	}}, nil
}

func (r *foodFlavorResolver) Intensity() int32 { return int32(r.flavor.Intensity) }

type itemPageResolver struct {
	inv      ItemReader
	items    []inventory.Item
	ch       *itemChildren
	page     int32
	pageSize int32
	total    int32
}

func (r *itemPageResolver) Items() []*itemResolver {
	out := make([]*itemResolver, len(r.items))
	for i := range r.items {
		out[i] = &itemResolver{inv: r.inv, it: r.items[i], ch: r.ch, as: asOfItemChildren(r.ch)}
	}
	return out
}

func (r *itemPageResolver) PageInfo() *pageInfoResolver {
	return &pageInfoResolver{page: r.page, pageSize: r.pageSize, total: r.total}
}

type brandPageResolver struct {
	brands   []inventory.Brand
	counts   map[int64]countPair
	page     int32
	pageSize int32
	total    int32
}

func (r *brandPageResolver) Items() []*brandResolver {
	out := make([]*brandResolver, len(r.brands))
	for i := range r.brands {
		if r.counts != nil {
			out[i] = brandResolverWithCounts(r.brands[i], r.counts[r.brands[i].BrandID])
		} else {
			out[i] = &brandResolver{b: r.brands[i]}
		}
	}
	return out
}

func (r *brandPageResolver) PageInfo() *pageInfoResolver {
	return &pageInfoResolver{page: r.page, pageSize: r.pageSize, total: r.total}
}

// Inputs map directly to the GraphQL input types.
type createBrandInput struct {
	Name string
}

type createCategoryInput struct {
	Name        string
	Description *string
	IsProtein   *bool
}

type createFlavorProfileInput struct {
	Name string
}

type createNutrientTypeInput struct {
	Name string
	Unit string
}

type createItemInput struct {
	Name       string
	BrandID    *graphql.ID
	Upc12      *string
	Upc14      *string
	CategoryID graphql.ID
	Unit       string
	NetWeight  *float64
	IsMetric   *bool
}

type updateItemInput struct {
	Name       *string
	BrandID    *graphql.ID
	Upc12      *string
	Upc14      *string
	CategoryID *graphql.ID
	Unit       *string
	NetWeight  *float64
	IsMetric   *bool
}

type addFoodNutrientInput struct {
	ItemID     graphql.ID
	NutrientID graphql.ID
	Amount     float64
}

type itemNutrientEntryInput struct {
	NutrientID graphql.ID
	Amount     float64
}

type addFoodFlavorInput struct {
	ItemID    graphql.ID
	FlavorID  graphql.ID
	Intensity int32
}

// UpdateBrand renames an existing brand.
func (r *Resolver) UpdateBrand(ctx context.Context, args struct {
	ID    graphql.ID
	Input updateBrandInput
}) (*brandResolver, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	b, err := r.InventoryService.UpdateBrand(ctx, id, args.Input.Name, u.Email)
	if err != nil {
		return nil, err
	}
	return &brandResolver{b: b}, nil
}

// DeleteBrand removes a brand.
func (r *Resolver) DeleteBrand(ctx context.Context, args struct{ ID graphql.ID }) (bool, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return false, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return false, err
	}
	if err := r.InventoryService.DeleteBrand(ctx, id); err != nil {
		return false, err
	}
	return true, nil
}

// UpdateCategory modifies an existing category.
func (r *Resolver) UpdateCategory(ctx context.Context, args struct {
	ID    graphql.ID
	Input updateCategoryInput
}) (*categoryResolver, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	existing, err := r.InventoryService.GetCategoryByID(ctx, id)
	if err != nil {
		return nil, err
	}
	name := existing.Name
	if args.Input.Name != nil {
		name = *args.Input.Name
	}
	description := existing.Description
	if args.Input.Description != nil {
		description = *args.Input.Description
	}
	isActive := existing.IsActive
	if args.Input.IsActive != nil {
		isActive = *args.Input.IsActive
	}
	isProtein := existing.IsProtein
	if args.Input.IsProtein != nil {
		isProtein = *args.Input.IsProtein
	}
	c, err := r.InventoryService.UpdateCategory(ctx, id, name, description, isActive, isProtein, u.Email)
	if err != nil {
		return nil, err
	}
	return &categoryResolver{c: c}, nil
}

// DeleteCategory removes a category.
func (r *Resolver) DeleteCategory(ctx context.Context, args struct{ ID graphql.ID }) (bool, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return false, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return false, err
	}
	if err := r.InventoryService.DeleteCategory(ctx, id); err != nil {
		return false, err
	}
	return true, nil
}

// UpdateFlavorProfile modifies an existing flavor profile.
func (r *Resolver) UpdateFlavorProfile(ctx context.Context, args struct {
	ID    graphql.ID
	Input updateFlavorProfileInput
}) (*flavorProfileResolver, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	existing, err := r.InventoryService.GetFlavorProfileByID(ctx, id)
	if err != nil {
		return nil, err
	}
	name := existing.Name
	if args.Input.Name != nil {
		name = *args.Input.Name
	}
	isActive := existing.IsActive
	if args.Input.IsActive != nil {
		isActive = *args.Input.IsActive
	}
	f, err := r.InventoryService.UpdateFlavorProfile(ctx, id, name, isActive, u.Email)
	if err != nil {
		return nil, err
	}
	return &flavorProfileResolver{f: f}, nil
}

// DeleteFlavorProfile removes a flavor profile.
func (r *Resolver) DeleteFlavorProfile(ctx context.Context, args struct{ ID graphql.ID }) (bool, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return false, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return false, err
	}
	if err := r.InventoryService.DeleteFlavorProfile(ctx, id); err != nil {
		return false, err
	}
	return true, nil
}

// UpdateNutrientType modifies an existing nutrient type.
func (r *Resolver) UpdateNutrientType(ctx context.Context, args struct {
	ID    graphql.ID
	Input updateNutrientTypeInput
}) (*nutrientTypeResolver, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	existing, err := r.InventoryService.GetNutrientTypeByID(ctx, id)
	if err != nil {
		return nil, err
	}
	name := existing.Name
	if args.Input.Name != nil {
		name = *args.Input.Name
	}
	unit := existing.Unit
	if args.Input.Unit != nil {
		unit = *args.Input.Unit
	}
	n, err := r.InventoryService.UpdateNutrientType(ctx, id, name, unit)
	if err != nil {
		return nil, err
	}
	return &nutrientTypeResolver{n: n}, nil
}

// DeleteNutrientType removes a nutrient type.
func (r *Resolver) DeleteNutrientType(ctx context.Context, args struct{ ID graphql.ID }) (bool, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return false, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return false, err
	}
	if err := r.InventoryService.DeleteNutrientType(ctx, id); err != nil {
		return false, err
	}
	return true, nil
}

type updateBrandInput struct {
	Name string
}

type updateCategoryInput struct {
	Name        *string
	Description *string
	IsActive    *bool
	IsProtein   *bool
}

type updateFlavorProfileInput struct {
	Name     *string
	IsActive *bool
}

type updateNutrientTypeInput struct {
	Name *string
	Unit *string
}
