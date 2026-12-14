package recipeimport

import (
	"context"
	"fmt"

	"github.com/JRAdams472/LENA2/internal/inventory"
	"github.com/JRAdams472/LENA2/internal/ocrimport"
)

// InventoryReader is the subset of inventory.Service needed by the importer.
type InventoryReader interface {
	ListUnits(ctx context.Context) ([]inventory.Unit, error)
	ListItems(ctx context.Context, userID int64, limit, offset int32) ([]inventory.Item, error)
	CountItems(ctx context.Context, userID int64) (int64, error)
	ListIngredients(ctx context.Context, limit, offset int32) ([]inventory.Ingredient, error)
	CountIngredients(ctx context.Context) (int64, error)
	GetItemByID(ctx context.Context, itemID int64) (inventory.Item, error)
	GetIngredientByID(ctx context.Context, ingredientID int64) (inventory.Ingredient, error)
	ListIngredientAliases(ctx context.Context) (map[int64][]string, error)
	GetUnitByID(ctx context.Context, unitID int64) (inventory.Unit, error)
	GetUnitByName(ctx context.Context, name string) (inventory.Unit, error)
	// Bounded item-matching paths (LEN-198): exact normalized lookup and
	// trigram-indexed candidate preselection replace the full-catalog sweep.
	ExactItemsByName(ctx context.Context, name string) ([]inventory.ItemCandidate, error)
	SelectItemCandidates(ctx context.Context, word, phrase string, maxCandidates int32) ([]inventory.ItemCandidate, error)
}

type catalogUnit struct{ inv inventory.Unit }

func (u catalogUnit) ID() string           { return fmt.Sprintf("%d", u.inv.UnitID) }
func (u catalogUnit) Name() string         { return u.inv.Name }
func (u catalogUnit) Abbreviation() string { return u.inv.Abbreviation }

type catalogIngredient struct {
	inv     inventory.Ingredient
	aliases []string
}

func (i catalogIngredient) ID() string   { return fmt.Sprintf("%d", i.inv.IngredientID) }
func (i catalogIngredient) Name() string { return i.inv.Name }

// Aliases implements ocrimport.AliasedIngredient (LEN-200): USDA canonical
// forms and number variants resolve on the exact-match path.
func (i catalogIngredient) Aliases() []string { return i.aliases }

// newCatalogSnapshot builds an ocrimport.CatalogSnapshot from the inventory
// catalog. It pages through approved items and all ingredients.
func newCatalogSnapshot(ctx context.Context, inv InventoryReader) (*ocrimport.CatalogSnapshot, error) {
	units, err := inv.ListUnits(ctx)
	if err != nil {
		return nil, fmt.Errorf("list units: %w", err)
	}

	// The catalog is tens of thousands of rows; large pages keep the
	// snapshot build inside the mapping stage timeout.
	const pageSize int32 = 1000

	// Items are deliberately NOT loaded into the snapshot (LEN-198): at
	// post-activation catalog scale the in-memory sweep is unbounded in both
	// heap and per-line latency. Item candidates are preselected database-
	// side per line instead; only the small units/ingredients catalogs are
	// cached here.
	var items []ocrimport.CatalogItem

	totalIngs, err := inv.CountIngredients(ctx)
	if err != nil {
		return nil, fmt.Errorf("count ingredients: %w", err)
	}
	if totalIngs > maxInt32 {
		totalIngs = maxInt32
	}
	// Aliases load once for the whole catalog — a few thousand rows at most.
	aliasMap, err := inv.ListIngredientAliases(ctx)
	if err != nil {
		return nil, fmt.Errorf("list ingredient aliases: %w", err)
	}
	ingredients := make([]ocrimport.CatalogIngredient, 0, totalIngs)
	for offset := int64(0); offset < totalIngs; offset += int64(pageSize) {
		page, err := inv.ListIngredients(ctx, pageSize, int32(offset))
		if err != nil {
			return nil, fmt.Errorf("list ingredients page offset %d: %w", offset, err)
		}
		for _, in := range page {
			ingredients = append(ingredients, catalogIngredient{inv: in, aliases: aliasMap[in.IngredientID]})
		}
	}

	cat := &ocrimport.StaticCatalog{
		ItemsField:       items,
		IngredientsField: ingredients,
		UnitsField:       make([]ocrimport.CatalogUnit, 0, len(units)),
		CategoriesField:  nil,
	}
	for _, u := range units {
		cat.UnitsField = append(cat.UnitsField, catalogUnit{inv: u})
	}
	return ocrimport.NewCatalogSnapshot(cat), nil
}

const maxInt32 = 2147483647
