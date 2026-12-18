package mealplan

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func f64(v float64) *float64 { return &v }

func TestAggregateNutrition(t *testing.T) {
	units := map[int64]NutritionUnit{
		1: {Name: "gram", Kind: "weight", ToBaseFactor: f64(1)},
		2: {Name: "kilogram", Kind: "weight", ToBaseFactor: f64(1000)},
		3: {Name: "cup", Kind: "volume", ToBaseFactor: f64(236.588)},
		4: {Name: "each", Kind: "count"},
	}
	protein := NutrientBasis{NutrientID: 1, Name: "Protein", Unit: "g", Amount: 10, BasisQuantity: 100, BasisUnitID: 1}

	t.Run("same unit", func(t *testing.T) {
		totals, warnings := AggregateNutrition(
			[]NutritionLine{{ItemID: 1, Quantity: 250, UnitID: 1}},
			map[int64][]NutrientBasis{1: {protein}},
			nil, units,
		)
		require.Empty(t, warnings)
		require.Len(t, totals, 1)
		assert.InDelta(t, 25.0, totals[0].Amount, 0.0001) // 10 per 100 g × 250 g
	})

	t.Run("same-kind conversion", func(t *testing.T) {
		totals, warnings := AggregateNutrition(
			[]NutritionLine{{ItemID: 1, Quantity: 0.5, UnitID: 2}}, // 0.5 kg = 500 g
			map[int64][]NutrientBasis{1: {protein}},
			nil, units,
		)
		require.Empty(t, warnings)
		require.Len(t, totals, 1)
		assert.InDelta(t, 50.0, totals[0].Amount, 0.0001)
	})

	t.Run("count via net weight", func(t *testing.T) {
		totals, warnings := AggregateNutrition(
			[]NutritionLine{{ItemID: 2, Quantity: 2, UnitID: 4}}, // 2 each × 120 g
			map[int64][]NutrientBasis{2: {protein}},
			map[int64]NutritionItem{2: {UnitID: 1, NetWeight: f64(120)}},
			units,
		)
		require.Empty(t, warnings)
		require.Len(t, totals, 1)
		assert.InDelta(t, 24.0, totals[0].Amount, 0.0001)
	})

	t.Run("count without net weight warns", func(t *testing.T) {
		totals, warnings := AggregateNutrition(
			[]NutritionLine{{ItemID: 2, Quantity: 2, UnitID: 4}},
			map[int64][]NutrientBasis{2: {protein}},
			map[int64]NutritionItem{2: {UnitID: 1}},
			units,
		)
		assert.Empty(t, totals)
		require.Len(t, warnings, 1)
		assert.Contains(t, warnings[0], "net weight")
	})

	t.Run("incompatible kinds warn", func(t *testing.T) {
		totals, warnings := AggregateNutrition(
			[]NutritionLine{{ItemID: 3, Quantity: 1, UnitID: 3}}, // volume vs weight basis
			map[int64][]NutrientBasis{3: {protein}},
			nil, units,
		)
		assert.Empty(t, totals)
		require.Len(t, warnings, 1)
		assert.Contains(t, warnings[0], "cannot convert")
	})

	t.Run("aggregates across lines and sorts", func(t *testing.T) {
		nutrients := map[int64][]NutrientBasis{
			1: {
				protein,
				{NutrientID: 2, Name: "Carbs", Unit: "g", Amount: 20, BasisQuantity: 100, BasisUnitID: 1},
			},
		}
		totals, warnings := AggregateNutrition(
			[]NutritionLine{
				{ItemID: 1, Quantity: 100, UnitID: 1},
				{ItemID: 1, Quantity: 1, UnitID: 2}, // 1 kg
			},
			nutrients, nil, units,
		)
		require.Empty(t, warnings)
		require.Len(t, totals, 2)
		assert.Equal(t, "Carbs", totals[0].Name)
		assert.InDelta(t, 220.0, totals[0].Amount, 0.0001)
		assert.Equal(t, "Protein", totals[1].Name)
		assert.InDelta(t, 110.0, totals[1].Amount, 0.0001)
	})
}

func TestMassCoverage(t *testing.T) {
	units := map[int64]NutritionUnit{
		1: {Name: "gram", Kind: "weight", ToBaseFactor: f64(1)},
		2: {Name: "kilogram", Kind: "weight", ToBaseFactor: f64(1000)},
		3: {Name: "cup", Kind: "volume", ToBaseFactor: f64(236.588)},
		4: {Name: "each", Kind: "count"},
	}
	calories := NutrientBasis{NutrientID: 1, Name: "Calories", Unit: "kcal", Amount: 100, BasisQuantity: 100, BasisUnitID: 1}

	t.Run("partial mass coverage", func(t *testing.T) {
		coverage := MassCoverage(
			[]NutritionLine{
				{ItemID: 1, Quantity: 100, UnitID: 1}, // nutrient rows: covered
				{ItemID: 2, Quantity: 300, UnitID: 1}, // no nutrient rows: measurable but uncovered
			},
			map[int64][]NutrientBasis{1: {calories}},
			nil, units,
		)
		assert.InDelta(t, 100, coverage.CoveredMassGrams, 0.0001)
		assert.InDelta(t, 400, coverage.TotalMassGrams, 0.0001)
		assert.InDelta(t, 0.25, coverage.Fraction(), 0.0001)
		assert.Equal(t, 0, coverage.UnknownMassLineCount)
	})

	t.Run("same kind mass conversion", func(t *testing.T) {
		coverage := MassCoverage(
			[]NutritionLine{{ItemID: 1, Quantity: 0.25, UnitID: 2}}, // 250 g
			map[int64][]NutrientBasis{1: {calories}},
			nil, units,
		)
		assert.InDelta(t, 250, coverage.CoveredMassGrams, 0.0001)
		assert.InDelta(t, 250, coverage.TotalMassGrams, 0.0001)
		assert.InDelta(t, 1, coverage.Fraction(), 0.0001)
	})

	t.Run("count bridge contributes measurable mass", func(t *testing.T) {
		coverage := MassCoverage(
			[]NutritionLine{{ItemID: 2, Quantity: 2, UnitID: 4}}, // 2 × 120 g
			map[int64][]NutrientBasis{2: {calories}},
			map[int64]NutritionItem{2: {UnitID: 1, NetWeight: f64(120)}},
			units,
		)
		assert.InDelta(t, 240, coverage.CoveredMassGrams, 0.0001)
		assert.InDelta(t, 240, coverage.TotalMassGrams, 0.0001)
		assert.InDelta(t, 1, coverage.Fraction(), 0.0001)
	})

	t.Run("unknown mass is not silently covered or uncovered", func(t *testing.T) {
		coverage := MassCoverage(
			[]NutritionLine{
				{ItemID: 1, Quantity: 100, UnitID: 1},
				{ItemID: 3, Quantity: 1, UnitID: 3}, // volume without a portion-gram bridge
			},
			map[int64][]NutrientBasis{1: {calories}},
			nil, units,
		)
		assert.InDelta(t, 100, coverage.TotalMassGrams, 0.0001)
		assert.InDelta(t, 1, coverage.Fraction(), 0.0001)
		assert.Equal(t, 1, coverage.UnknownMassLineCount)
	})

	t.Run("unusable nutrient rows do not count as coverage", func(t *testing.T) {
		volumeBasis := NutrientBasis{NutrientID: 1, Name: "Calories", Unit: "kcal", Amount: 100, BasisQuantity: 100, BasisUnitID: 3}
		coverage := MassCoverage(
			[]NutritionLine{{ItemID: 1, Quantity: 100, UnitID: 1}}, // mass line, volume nutrient basis
			map[int64][]NutrientBasis{1: {volumeBasis}},
			nil, units,
		)
		assert.Zero(t, coverage.CoveredMassGrams)
		assert.InDelta(t, 100, coverage.TotalMassGrams, 0.0001)
		assert.Zero(t, coverage.Fraction())
	})

	t.Run("non-positive nutrient basis does not count as coverage", func(t *testing.T) {
		invalidBasis := NutrientBasis{NutrientID: 1, Name: "Calories", Unit: "kcal", Amount: 100, BasisQuantity: 0, BasisUnitID: 1}
		coverage := MassCoverage(
			[]NutritionLine{{ItemID: 1, Quantity: 100, UnitID: 1}},
			map[int64][]NutrientBasis{1: {invalidBasis}},
			nil, units,
		)
		assert.Zero(t, coverage.CoveredMassGrams)
		assert.InDelta(t, 100, coverage.TotalMassGrams, 0.0001)
		assert.Zero(t, coverage.Fraction())
	})

	t.Run("empty input reports zero rather than complete", func(t *testing.T) {
		coverage := MassCoverage(nil, nil, nil, units)
		assert.Zero(t, coverage.CoveredMassGrams)
		assert.Zero(t, coverage.TotalMassGrams)
		assert.Zero(t, coverage.Fraction())
		assert.Zero(t, coverage.UnknownMassLineCount)
	})
}

func TestMassCoverage_UnmeasurableLines(t *testing.T) {
	units := map[int64]NutritionUnit{
		1: {Name: "gram", Kind: "weight", ToBaseFactor: f64(1)},
		3: {Name: "cup", Kind: "volume", ToBaseFactor: f64(236.588)},
		4: {Name: "each", Kind: "count"},
	}

	t.Run("count line without any weight bridge names the index and reason", func(t *testing.T) {
		coverage := MassCoverage(
			[]NutritionLine{
				{ItemID: 1, Quantity: 100, UnitID: 1}, // measurable
				{ItemID: 2, Quantity: 3, UnitID: 4},   // count, no net weight, no portions
			},
			nil,
			map[int64]NutritionItem{2: {UnitID: 1}},
			units,
		)
		assert.Equal(t, 1, coverage.UnknownMassLineCount)
		require.Len(t, coverage.Unmeasurable, 1)
		assert.Equal(t, 1, coverage.Unmeasurable[0].LineIndex)
		assert.Equal(t, UnmeasurableCountNoWeight, coverage.Unmeasurable[0].Reason)
	})

	t.Run("volume line without a portion bridge reports volume reason", func(t *testing.T) {
		coverage := MassCoverage(
			[]NutritionLine{{ItemID: 2, Quantity: 1, UnitID: 3}},
			nil,
			map[int64]NutritionItem{2: {UnitID: 1}},
			units,
		)
		require.Len(t, coverage.Unmeasurable, 1)
		assert.Equal(t, UnmeasurableVolumeNoConversion, coverage.Unmeasurable[0].Reason)
	})

	t.Run("count line with a mismatched portion row is still unmeasurable", func(t *testing.T) {
		coverage := MassCoverage(
			[]NutritionLine{{ItemID: 2, Quantity: 2, UnitID: 4}},
			nil,
			map[int64]NutritionItem{2: {UnitID: 1, PortionGrams: map[string]float64{"slice": 30}}},
			units,
		)
		require.Len(t, coverage.Unmeasurable, 1)
		// A portion row exists but not for this unit — no weight bridge applies.
		assert.Equal(t, UnmeasurableCountNoWeight, coverage.Unmeasurable[0].Reason)
	})

	t.Run("measurable count line reports nothing", func(t *testing.T) {
		coverage := MassCoverage(
			[]NutritionLine{{ItemID: 2, Quantity: 2, UnitID: 4}},
			nil,
			map[int64]NutritionItem{2: {UnitID: 1, NetWeight: f64(120)}},
			units,
		)
		assert.Empty(t, coverage.Unmeasurable)
	})
}
