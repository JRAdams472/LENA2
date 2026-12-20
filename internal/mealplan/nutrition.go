package mealplan

import (
	"fmt"
	"sort"
	"strings"
)

// Nutrition aggregation types are deliberately neutral (no imports of
// sibling domains): the caller adapts inventory/recipe data into these
// shapes, and the dimensional math lives here in the mealplan domain.

// NutritionLine is one consumed quantity of a catalog item.
type NutritionLine struct {
	ItemID   int64
	Quantity float64
	UnitID   int64
}

// NutrientBasis is one nutrient value for an item: Amount units of the
// nutrient per BasisQuantity of BasisUnitID of the food.
type NutrientBasis struct {
	NutrientID    int64
	Name          string
	Unit          string
	Amount        float64
	BasisQuantity float64
	BasisUnitID   int64
}

// NutritionUnit is the unit metadata needed to convert quantities.
type NutritionUnit struct {
	Name string
	// Abbreviation is the short form ("tbsp") — USDA portion rows key
	// measures by abbreviation while consumed lines reference the full
	// name, so both spellings must resolve to the same unit.
	Abbreviation string
	Kind         string // "volume" | "weight" | "count"
	ToBaseFactor *float64
}

// NutritionItem is the item metadata needed to bridge count units to
// mass: NetWeight is the weight of one count unit expressed in UnitID.
type NutritionItem struct {
	UnitID    int64
	NetWeight *float64
	// PortionGrams bridges count/volume lines to mass for ingredient-direct
	// nutrition (LEN-200): gram weight of one portion keyed by lowercase
	// portion or measure-unit name ("large", "tbsp", "cup"). Unlike
	// NetWeight these values are already grams — no unit conversion needed
	// beyond the final hop into the nutrient basis.
	PortionGrams map[string]float64
	// DefaultPortionGrams is the fallback per-count-unit mass when no
	// portion name matches — the ingredient's first portion row.
	DefaultPortionGrams *float64
}

// NutrientTotal is one aggregated nutrient row.
type NutrientTotal struct {
	NutrientID int64
	Name       string
	Unit       string
	Amount     float64
}

// NutritionCoverage describes how much of the consumed mass is represented
// by usable nutrient rows. UnknownMassLineCount counts lines whose mass could
// not be determined at all (for example a volume line with no portion-gram
// bridge); they are excluded from the mass denominator rather than silently
// treated as either covered or uncovered.
type NutritionCoverage struct {
	CoveredMassGrams     float64
	TotalMassGrams       float64
	UnknownMassLineCount int
	// Unmeasurable identifies each line whose mass could not be determined,
	// by index into the input slice, with a machine-readable reason category.
	// UnknownMassLineCount is len(Unmeasurable); the count field predates the
	// detail and stays for schema compatibility.
	Unmeasurable []UnmeasurableLine
}

// Unmeasurable reason categories — stable strings clients use to pick the
// corrective action they present.
const (
	// UnmeasurableCountNoWeight marks count-unit lines whose item carries
	// neither a portion gram weight nor a net weight to bridge through.
	UnmeasurableCountNoWeight = "count_unit_without_weight"
	// UnmeasurableVolumeNoConversion marks volume lines with no portion
	// bridge into mass.
	UnmeasurableVolumeNoConversion = "volume_unit_without_conversion"
	// UnmeasurableIncompatible covers everything else — incompatible unit
	// kinds or missing metadata.
	UnmeasurableIncompatible = "incompatible_units"
)

// UnmeasurableLine identifies one input line whose mass could not be
// determined, by position in the caller's line slice.
type UnmeasurableLine struct {
	LineIndex int
	Reason    string
}

// Fraction returns the covered share of measurable mass. Empty inputs and
// inputs whose mass is entirely unknown report 0 rather than a misleadingly
// complete 1.
func (c NutritionCoverage) Fraction() float64 {
	if c.TotalMassGrams <= 0 {
		return 0
	}
	return c.CoveredMassGrams / c.TotalMassGrams
}

// MassCoverage calculates ingredient-mass coverage for a set of nutrition
// lines. A line is covered when at least one of its nutrient rows can be
// dimensionally converted for aggregation — data that exists but cannot be
// used does not count as coverage.
func MassCoverage(
	lines []NutritionLine,
	nutrientsByItem map[int64][]NutrientBasis,
	items map[int64]NutritionItem,
	units map[int64]NutritionUnit,
) NutritionCoverage {
	var out NutritionCoverage
	for i, line := range lines {
		grams, ok := lineMassGrams(line, items, units)
		if !ok {
			out.UnknownMassLineCount++
			out.Unmeasurable = append(out.Unmeasurable, UnmeasurableLine{
				LineIndex: i,
				Reason:    unmeasurableReason(line, items, units),
			})
			continue
		}
		out.TotalMassGrams += grams
		for _, n := range nutrientsByItem[line.ItemID] {
			if n.BasisQuantity <= 0 {
				continue
			}
			if _, warn := convertToBasis(line, n.BasisUnitID, items, units); warn == "" {
				out.CoveredMassGrams += grams
				break
			}
		}
	}
	return out
}

// unmeasurableReason classifies why a line resisted gram conversion. The
// classification mirrors convertToBasis's terminal branches without
// duplicating its math: count and volume lines fail for want of a weight
// bridge (portion row or net weight), everything else is a genuinely
// incompatible or unknown unit pairing.
func unmeasurableReason(line NutritionLine, items map[int64]NutritionItem, units map[int64]NutritionUnit) string {
	src, ok := units[line.UnitID]
	if !ok {
		return UnmeasurableIncompatible
	}
	item, itemOK := items[line.ItemID]
	portionForUnit := itemOK && item.PortionGrams[strings.ToLower(src.Name)] > 0
	switch src.Kind {
	case "count":
		// Count lines bridge through a unit-matched portion, the default
		// portion, or net weight — none present means no weight at all.
		if !portionForUnit &&
			!(itemOK && item.DefaultPortionGrams != nil && *item.DefaultPortionGrams > 0) &&
			!(itemOK && item.NetWeight != nil && *item.NetWeight > 0) {
			return UnmeasurableCountNoWeight
		}
	case "volume":
		// Volume lines only bridge through a unit-matched portion row.
		if !portionForUnit {
			return UnmeasurableVolumeNoConversion
		}
	}
	return UnmeasurableIncompatible
}

// lineMassGrams expresses a consumed line in grams by reusing the nutrient
// conversion rules with gram as the target basis.
func lineMassGrams(line NutritionLine, items map[int64]NutritionItem, units map[int64]NutritionUnit) (float64, bool) {
	var gramUnitID int64
	found := false
	for id, u := range units {
		if u.Name == "gram" {
			gramUnitID = id
			found = true
			break
		}
	}
	if !found {
		return 0, false
	}
	grams, warn := convertToBasis(line, gramUnitID, items, units)
	if warn != "" {
		return 0, false
	}
	return grams, true
}

// AggregateNutrition totals nutrient amounts across consumed lines,
// converting each line's quantity into the nutrient's declared basis
// unit. Lines that cannot be converted (incompatible unit kinds, missing
// conversion factors, or count units without an item net weight) are
// skipped and reported in the returned warnings instead of producing a
// dimensionally unsound number.
func AggregateNutrition(
	lines []NutritionLine,
	nutrientsByItem map[int64][]NutrientBasis,
	items map[int64]NutritionItem,
	units map[int64]NutritionUnit,
) ([]NutrientTotal, []string) {
	totals := make(map[int64]*NutrientTotal)
	warningSet := make(map[string]bool)

	for _, line := range lines {
		for _, n := range nutrientsByItem[line.ItemID] {
			basisQty, warn := convertToBasis(line, n.BasisUnitID, items, units)
			if warn != "" {
				warningSet[warn] = true
				continue
			}
			if n.BasisQuantity <= 0 {
				warningSet[fmt.Sprintf("nutrient %s has a non-positive basis quantity", n.Name)] = true
				continue
			}
			t, ok := totals[n.NutrientID]
			if !ok {
				t = &NutrientTotal{NutrientID: n.NutrientID, Name: n.Name, Unit: n.Unit}
				totals[n.NutrientID] = t
			}
			t.Amount += n.Amount * (basisQty / n.BasisQuantity)
		}
	}

	out := make([]NutrientTotal, 0, len(totals))
	for _, t := range totals {
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	warnings := make([]string, 0, len(warningSet))
	for w := range warningSet {
		warnings = append(warnings, w)
	}
	sort.Strings(warnings)
	return out, warnings
}

// LineNutrientAmount computes one line's contribution to a single nutrient
// row — the same conversion AggregateNutrition applies, exposed so callers
// can break totals down per line. The second return is false when the
// line cannot be converted into the nutrient's basis or the basis row is
// degenerate.
func LineNutrientAmount(line NutritionLine, n NutrientBasis, items map[int64]NutritionItem, units map[int64]NutritionUnit) (float64, bool) {
	if n.BasisQuantity <= 0 {
		return 0, false
	}
	basisQty, warn := convertToBasis(line, n.BasisUnitID, items, units)
	if warn != "" {
		return 0, false
	}
	return n.Amount * (basisQty / n.BasisQuantity), true
}

// convertToBasis expresses line.Quantity in units of basisUnitID. It
// handles same-unit, same-kind factor conversion, and count units via
// the item's net weight.
func convertToBasis(line NutritionLine, basisUnitID int64, items map[int64]NutritionItem, units map[int64]NutritionUnit) (float64, string) {
	if line.UnitID == basisUnitID {
		return line.Quantity, ""
	}
	src, srcOK := units[line.UnitID]
	dst, dstOK := units[basisUnitID]
	if !srcOK || !dstOK {
		return 0, fmt.Sprintf("unit metadata missing for unit %d or %d; item %d skipped", line.UnitID, basisUnitID, line.ItemID)
	}
	if q, ok := convertByFactor(line.Quantity, src, dst); ok {
		return q, ""
	}
	// Portion bridges (LEN-200): a portion row matching the line's unit
	// name converts count AND volume lines directly to grams — "1 cup"
	// of rice is 185 g regardless of density math. The gram weight then
	// converts into the basis unit like any mass.
	if item, ok := items[line.ItemID]; ok && len(item.PortionGrams) > 0 {
		if grams, hit := item.PortionGrams[strings.ToLower(src.Name)]; hit && grams > 0 {
			if q, ok := gramsToBasis(line.Quantity*grams, dst, units); ok {
				return q, ""
			}
		}
	}
	// Count units bridge through the item's net weight: N each × netWeight
	// (in the item's canonical unit) → convert that weight to the basis.
	if src.Kind == "count" {
		item, ok := items[line.ItemID]
		if ok && item.DefaultPortionGrams != nil && *item.DefaultPortionGrams > 0 {
			if q, ok := gramsToBasis(line.Quantity**item.DefaultPortionGrams, dst, units); ok {
				return q, ""
			}
		}
		if !ok || item.NetWeight == nil || *item.NetWeight <= 0 {
			return 0, fmt.Sprintf("item %d uses count unit %q but has no net weight; nutrient contribution skipped", line.ItemID, src.Name)
		}
		itemUnit, ok := units[item.UnitID]
		if !ok {
			return 0, fmt.Sprintf("item %d canonical unit %d has no metadata; nutrient contribution skipped", line.ItemID, item.UnitID)
		}
		if q, ok := convertByFactor(line.Quantity**item.NetWeight, itemUnit, dst); ok {
			return q, ""
		}
	}
	return 0, fmt.Sprintf("cannot convert %q (%s) to %q (%s) for item %d; nutrient contribution skipped", src.Name, src.Kind, dst.Name, dst.Kind, line.ItemID)
}

func convertByFactor(qty float64, src, dst NutritionUnit) (float64, bool) {
	if src.Kind != dst.Kind || src.ToBaseFactor == nil || dst.ToBaseFactor == nil || *dst.ToBaseFactor == 0 {
		return 0, false
	}
	return qty * *src.ToBaseFactor / *dst.ToBaseFactor, true
}

// gramsToBasis converts a mass already expressed in grams into the
// nutrient's basis unit. The gram unit is located by name because unit
// ids are database-allocated, not fixed.
func gramsToBasis(grams float64, dst NutritionUnit, units map[int64]NutritionUnit) (float64, bool) {
	if dst.Name == "gram" {
		return grams, true
	}
	for _, u := range units {
		if u.Name == "gram" && u.ToBaseFactor != nil {
			if q, ok := convertByFactor(grams, u, dst); ok {
				return q, true
			}
		}
	}
	return 0, false
}
