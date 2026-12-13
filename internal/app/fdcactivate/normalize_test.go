package fdcactivate

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDisplayName(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"KOSHER SALT", "Kosher Salt"},
		{"GRANOLA, CINNAMON, RAISIN, CINNAMON, RAISIN", "Granola, Cinnamon, Raisin"},
		{"MACARONI & CHEESE DINNER, ORIGINAL", "Macaroni & Cheese Dinner, Original"},
		{"  SLOPPY   SPACING  ", "Sloppy Spacing"},
		{"CREAM CHEESE BAR", "Cream Cheese Bar"},
		{"CHICKEN OF THE SEA CHUNK LIGHT TUNA IN WATER", "Chicken of the Sea Chunk Light Tuna in Water"},
		{"100% WHOLE WHEAT BREAD", "100% Whole Wheat Bread"},
		{"COCA-COLA CLASSIC", "Coca-Cola Classic"},
		{"M&M'S MILK CHOCOLATE", "M&m's Milk Chocolate"}, // acceptable known artifact
		{"", ""},
		{"SALT, SEA, COARSE", "Salt, Sea, Coarse"},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, DisplayName(c.in), "input %q", c.in)
	}
}

func TestDisplayNameCapsAt200(t *testing.T) {
	long := ""
	for len(long) < 300 {
		long += "ABCD "
	}
	assert.LessOrEqual(t, len(DisplayName(long)), 200)
}

func TestBrandDisplay(t *testing.T) {
	assert.Equal(t, "Oreo", BrandDisplay("OREO", "NABISCO", "MONDELEZ"))
	assert.Equal(t, "Nabisco", BrandDisplay("", "NABISCO", "MONDELEZ"))
	assert.Equal(t, "Mondelez", BrandDisplay("", "", "MONDELEZ"))
	assert.Equal(t, "", BrandDisplay("", "", ""))
	assert.Equal(t, "Kraft", BrandDisplay("  ", "  ", "KRAFT"))
}

func TestServingUnit(t *testing.T) {
	for raw, want := range map[string]string{
		"g": "gram", "GRM": "gram", "GM": "gram", "ml": "milliliter", "MLT": "milliliter",
		"oz": "ounce", "l": "liter", "kg": "kilogram",
	} {
		name, ok := ServingUnit(raw)
		assert.True(t, ok, raw)
		assert.Equal(t, want, name, raw)
	}
	for _, bad := range []string{"mg", "iu", "mc", "units", ""} {
		_, ok := ServingUnit(bad)
		assert.False(t, ok, bad)
	}
}

func TestClassifyNonFood(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"L'eggs Everyday Pantyhose", "beauty"},
		{"Colgate Total Toothpaste", "beauty"},
		{"Purina Dog Food Chicken", "pet"},
		{"Tidy Cat Litter", "pet"},
		{"Clorox Bleach", "cleaning"},
		{"Tide Laundry Detergent", "cleaning"},
		{"Bounty Paper Towel", "cleaning"},
		{"Duracell Batteries AA", "household"},
		{"Reynolds Aluminum Foil", "household"},
		{"Morton Kosher Salt", ""},
		{"Philadelphia Cream Cheese", ""},
		{"Cheerios Cereal", ""},
		{"Crepe Suzette Mix", ""},
		{"Tapestry Wall Hanging Kit", ""}, // 'tape' inside 'tapestry' never classifies
		{"Scotch Tape Dispenser", "household"},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, ClassifyNonFood(c.in), "input %q", c.in)
	}
}

func TestCanonicalNutrients(t *testing.T) {
	out := CanonicalNutrients([]NutrientEntry{
		{Number: "203", Amount: 8.5},  // protein
		{Number: "208", Amount: 250},  // kcal direct
		{Number: "268", Amount: 1046}, // kJ — ignored, direct kcal wins
		{Number: "307", Amount: 590},  // sodium
		{Number: "999", Amount: 42},   // unknown — dropped
		{Number: "203", Amount: 99},   // duplicate — first wins
	})
	assert.Equal(t, 8.5, out["Protein"])
	assert.Equal(t, 250.0, out["Calories"])
	assert.Equal(t, 590.0, out["Sodium"])
	_, ok := out["999"]
	assert.False(t, ok)
	assert.Equal(t, 8.5, out["Protein"], "first value wins on duplicate")

	// Energy fallback: kJ conversion when no kcal variant.
	out = CanonicalNutrients([]NutrientEntry{{Number: "268", Amount: 418.4}})
	assert.InDelta(t, 100.0, out["Calories"], 0.01)

	// Atwater general beats kJ conversion, loses to direct.
	out = CanonicalNutrients([]NutrientEntry{{Number: "957", Amount: 200}, {Number: "268", Amount: 9999}})
	assert.Equal(t, 200.0, out["Calories"])
}
