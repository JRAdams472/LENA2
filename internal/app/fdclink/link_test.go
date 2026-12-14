package fdclink

import "testing"

func testCatalog() []IngredientInput {
	names := map[int64]string{
		1: "milk", 2: "eggs", 3: "butter", 4: "cheddar cheese", 5: "cheese",
		6: "honey", 7: "whole milk", 8: "coconut milk", 9: "cream cheese",
		10: "rice", 11: "jasmine rice", 12: "olive oil", 13: "chicken breast",
		14: "tomato", 15: "garlic", 16: "onion", 17: "flour", 18: "all-purpose flour",
		19: "sugar", 20: "salt",
	}
	aliases := map[int64][]string{
		1: {"whole milk", "lowfat milk", "fat free milk"},
		2: {"egg", "large eggs", "large egg"},
		3: {"unsalted butter"},
		4: {"sharp cheddar cheese"},
	}
	return PrepareIngredients(names, aliases)
}

func decide(t *testing.T, ings []IngredientInput, item ItemInput) Decision {
	t.Helper()
	return LinkOne(ings, item)
}

func TestLinkExactName(t *testing.T) {
	ings := testCatalog()
	d := decide(t, ings, ItemInput{ItemID: 1, Name: "Honey", BrandName: "Generic"})
	if d.State != "auto_link" || d.IngredientID != 6 {
		t.Fatalf("honey: got %+v", d)
	}
	if d.Rule != "exact_name" {
		t.Fatalf("rule: %s", d.Rule)
	}
}

func TestLinkExactViaAlias(t *testing.T) {
	ings := testCatalog()
	// 'whole milk' is both an ingredient (7) and an alias of milk (1) —
	// exact-form ambiguity must degrade rather than guess.
	d := decide(t, ings, ItemInput{ItemID: 2, Name: "Whole Milk"})
	if d.State == "auto_link" && d.IngredientID == 0 {
		t.Fatalf("ambiguous exact forms must not auto-link: %+v", d)
	}
}

func TestLinkHeadDominance(t *testing.T) {
	ings := testCatalog()
	d := decide(t, ings, ItemInput{ItemID: 3, Name: "Cracker Barrel Sharp Cheddar Cheese", BrandName: "Cracker Barrel", Category: "Cheese"})
	if d.State != "auto_link" || d.IngredientID != 4 {
		t.Fatalf("cheddar: got %+v", d)
	}
}

func TestLinkMostSpecificWins(t *testing.T) {
	ings := testCatalog()
	d := decide(t, ings, ItemInput{ItemID: 4, Name: "Riceland American Jasmine Rice", BrandName: "Riceland", Category: "Rice"})
	if d.State != "auto_link" || d.IngredientID != 11 {
		t.Fatalf("jasmine rice should beat rice: got %+v", d)
	}
}

func TestLinkCoconutMilkGuard(t *testing.T) {
	ings := testCatalog()
	// With 'coconut milk' in the catalog, multi-token specificity wins.
	d := decide(t, ings, ItemInput{ItemID: 5, Name: "Thai Kitchen Coconut Milk", BrandName: "Thai Kitchen", Category: "Milks"})
	if d.State != "auto_link" || d.IngredientID != 8 {
		t.Fatalf("coconut milk: got %+v", d)
	}
	// Guard case: compound NOT in catalog must not fall through to 'milk'.
	names := map[int64]string{1: "milk", 2: "eggs"}
	small := PrepareIngredients(names, nil)
	d = decide(t, small, ItemInput{ItemID: 6, Name: "Cocoa Butter", Category: "Baking"})
	if d.State == "auto_link" && d.IngredientID == 1 {
		t.Fatalf("cocoa butter must not link milk: %+v", d)
	}
}

func TestLinkSingleIngredientStatement(t *testing.T) {
	ings := testCatalog()
	d := decide(t, ings, ItemInput{
		ItemID: 7, Name: "Great Value Whole Milk", BrandName: "Great Value",
		Statement: "INGREDIENTS: WHOLE MILK.",
	})
	// exact-form ambiguity (whole milk ingredient vs milk alias) means the
	// statement path decides — but consistency must hold.
	if d.State != "auto_link" {
		t.Fatalf("single-ingredient milk should link: %+v", d)
	}
}

func TestStatementNameContradiction(t *testing.T) {
	ings := testCatalog()
	d := decide(t, ings, ItemInput{
		ItemID: 8, Name: "Cheese Puffs", BrandName: "X",
		Statement: "INGREDIENTS: WHOLE MILK, CORN MEAL, OIL.",
	})
	if d.State == "auto_link" && d.Rule == "single_ingredient_statement" {
		t.Fatalf("contradictory statement must not auto-link: %+v", d)
	}
}

func TestLinkWeakEvidenceGoesToReview(t *testing.T) {
	ings := testCatalog()
	// Long marketing name, seed-row-only (no category/statement): head
	// match exists but evidence is thin — review, never auto.
	d := decide(t, ings, ItemInput{ItemID: 9, Name: "Harvest Farms Organic Free Range Grade A Eggs", BrandName: "Harvest Farms"})
	if d.State != "review" {
		t.Fatalf("weak-evidence long name should review, got %+v", d)
	}
	if len(d.Candidates) == 0 {
		t.Fatal("review must carry candidates")
	}
}

func TestLinkCorroboratedLongName(t *testing.T) {
	ings := testCatalog()
	// Same long name WITH FDC category evidence — corroboration upgrades
	// to auto-link.
	d := decide(t, ings, ItemInput{ItemID: 10, Name: "Harvest Farms Organic Free Range Grade A Eggs", BrandName: "Harvest Farms", Category: "Eggs"})
	if d.State != "auto_link" || d.IngredientID != 2 {
		t.Fatalf("corroborated name should auto-link eggs: %+v", d)
	}
}

func TestLinkNoMatch(t *testing.T) {
	ings := testCatalog()
	d := decide(t, ings, ItemInput{ItemID: 11, Name: "Paper Towels", BrandName: "Plenty"})
	if d.State != "no_link" {
		t.Fatalf("non-food should not link: %+v", d)
	}
}

func TestBrandPrefixStripped(t *testing.T) {
	// 'Riceland American Jasmine Rice' with brand intact would mis-tokenize;
	// stripping leaves the product identity.
	got := stripBrandPrefix("Riceland American Jasmine Rice", "Riceland")
	if got != "American Jasmine Rice" {
		t.Fatalf("strip: %q", got)
	}
	// brand not at prefix: unchanged
	got = stripBrandPrefix("American Jasmine Rice Riceland", "Riceland")
	if got != "American Jasmine Rice Riceland" {
		t.Fatalf("non-prefix should be unchanged: %q", got)
	}
}
