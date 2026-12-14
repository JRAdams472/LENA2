package inventory

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/JRAdams472/LENA2/internal/inventory/nutritionparse"
)

// nutrientLabelMaxLen matches the implicit catalog limit for nutrient type
// names; anything longer is not a real nutrient and is ignored.
const nutrientLabelMaxLen = 100

// ApplyNutritionLabel matches parsed nutrition-label nutrients to catalog
// nutrient types and replaces the item's nutrient rows in one transaction.
// Unknown labels are not auto-created; only existing catalog types are
// applied so non-admin members cannot add global reference data.
func (s *Service) ApplyNutritionLabel(ctx context.Context, itemID int64, parsed []nutritionparse.Nutrient, by string) error {
	entries := make([]NutrientEntry, 0, len(parsed))
	matched := 0
	skipped := 0
	unknown := 0
	for _, n := range parsed {
		label := strings.TrimSpace(n.Label)
		if label == "" || len(label) > nutrientLabelMaxLen {
			skipped++
			continue
		}
		nt, err := s.GetNutrientTypeByName(ctx, label)
		if err != nil {
			// Unknown labels are not created here; admins use createNutrientType.
			unknown++
			continue
		}
		matched++
		entries = append(entries, NutrientEntry{
			NutrientID: nt.NutrientID,
			Amount:     n.Amount,
		})
	}

	if err := s.SetItemNutrients(ctx, itemID, entries, by); err != nil {
		return fmt.Errorf("set item nutrients: %w", err)
	}

	slog.Default().Info("nutrition ocr completed",
		"item_id", itemID,
		"parsed", len(parsed),
		"matched", matched,
		"unknown", unknown,
		"skipped", skipped,
		"by", by,
	)
	return nil
}

// IngredientNutrient is one nutrient row of an ingredient's direct panel
// (LEN-200): amount per BasisQuantity of BasisUnitID, mirroring the item
// nutrient shape so aggregation math is shared.
type IngredientNutrient struct {
	IngredientID  int64
	NutrientID    int64
	Name          string
	Unit          string
	Amount        float64
	BasisQuantity float64
	BasisUnitID   int64
}

// IngredientPortion is one portion-weight bridge row for an ingredient.
type IngredientPortion struct {
	IngredientID int64
	Seq          int32
	Amount       *float64
	GramWeight   *float64
	Description  string
	MeasureUnit  string
}

// ListIngredientAliases maps every ingredient to its alias strings — the
// OCR snapshot index input (LEN-200).
func (s *Service) ListIngredientAliases(ctx context.Context) (map[int64][]string, error) {
	rows, err := s.q.ListIngredientAliases(ctx)
	if err != nil {
		return nil, fmt.Errorf("list ingredient aliases: %w", err)
	}
	out := map[int64][]string{}
	for _, r := range rows {
		out[r.IngredientID] = append(out[r.IngredientID], r.Alias)
	}
	return out, nil
}

// IngredientNutrientsBatch batch-loads direct nutrient panels for plan
// nutrition resolution (LEN-200).
func (s *Service) IngredientNutrientsBatch(ctx context.Context, ingredientIDs []int64) (map[int64][]IngredientNutrient, error) {
	out := map[int64][]IngredientNutrient{}
	if len(ingredientIDs) == 0 {
		return out, nil
	}
	rows, err := s.q.GetIngredientNutrientsBatch(ctx, ingredientIDs)
	if err != nil {
		return nil, fmt.Errorf("ingredient nutrients batch: %w", err)
	}
	for _, r := range rows {
		amount, err := numericToFloat64(r.Amount)
		if err != nil {
			return nil, fmt.Errorf("ingredient nutrient amount: %w", err)
		}
		basis, err := numericToFloat64(r.BasisQuantity)
		if err != nil {
			return nil, fmt.Errorf("ingredient nutrient basis: %w", err)
		}
		out[r.IngredientID] = append(out[r.IngredientID], IngredientNutrient{
			IngredientID:  r.IngredientID,
			NutrientID:    r.NutrientID,
			Name:          r.Name,
			Unit:          r.Unit.String,
			Amount:        amount,
			BasisQuantity: basis,
			BasisUnitID:   r.BasisUnitID,
		})
	}
	return out, nil
}

// IngredientPortionsBatch batch-loads portion rows for plan nutrition
// resolution (LEN-200).
func (s *Service) IngredientPortionsBatch(ctx context.Context, ingredientIDs []int64) (map[int64][]IngredientPortion, error) {
	out := map[int64][]IngredientPortion{}
	if len(ingredientIDs) == 0 {
		return out, nil
	}
	rows, err := s.q.GetIngredientPortionsBatch(ctx, ingredientIDs)
	if err != nil {
		return nil, fmt.Errorf("ingredient portions batch: %w", err)
	}
	for _, r := range rows {
		amount, err := numericToOptionalFloat64(r.Amount)
		if err != nil {
			return nil, fmt.Errorf("ingredient portion amount: %w", err)
		}
		grams, err := numericToOptionalFloat64(r.GramWeight)
		if err != nil {
			return nil, fmt.Errorf("ingredient portion grams: %w", err)
		}
		out[r.IngredientID] = append(out[r.IngredientID], IngredientPortion{
			IngredientID: r.IngredientID,
			Seq:          r.Seq,
			Amount:       amount,
			GramWeight:   grams,
			Description:  r.PortionDescription.String,
			MeasureUnit:  r.MeasureUnit.String,
		})
	}
	return out, nil
}
