package fdcmap

import "testing"

// Pure matching-rule tests over synthetic inputs — no database. These
// encode the prototype-validated outcomes on real archive descriptions.

func ingSet(names ...string) []Ingredient {
	out := make([]Ingredient, len(names))
	for i, n := range names {
		out[i] = Ingredient{ID: int64(i + 1), Name: n}
	}
	return out
}

func rows(descs ...string) []SourceRow {
	out := make([]SourceRow, len(descs))
	for i, d := range descs {
		out[i] = SourceRow{SourceID: int64(i + 1), FdcID: int64(i + 1), DataType: "SR Legacy", Raw: d}
	}
	return out
}

func decisionFor(t *testing.T, ings []Ingredient, desc string) Decision {
	t.Helper()
	ds := MatchAll(ings, rows(desc))
	if len(ds) != 1 {
		t.Fatalf("expected 1 decision, got %d", len(ds))
	}
	return ds[0]
}

func TestMatchRules(t *testing.T) {
	ings := ingSet("milk", "eggs", "butter", "cheddar cheese", "cheese", "chicken breast",
		"all-purpose flour", "brown rice", "white rice", "rice vinegar", "salmon", "shrimp",
		"buttermilk", "greek yogurt", "yogurt", "ham", "apple", "corn", "ground cinnamon")

	cases := []struct {
		desc      string
		wantIng   string // "" means no auto-map
		wantState string
	}{
		{"Milk, whole, 3.25% milkfat", "milk", "auto_mapped"},
		{"Candies, milk chocolate", "", "no_match"},               // commodity is candy
		{"Fish, whitefish, eggs (Alaska Native)", "", "no_match"}, // commodity is fish
		{"Egg, whole, raw, fresh", "eggs", "auto_mapped"},
		{"Eggplant, raw", "", "no_match"},                    // eggplant is not eggs
		{"Cheese, cheddar", "cheddar cheese", "auto_mapped"}, // specificity wins over cheese
		{"Chicken, breast, boneless, skinless, raw", "chicken breast", "auto_mapped"},
		{"Wheat flour, white, all-purpose, enriched, bleached", "all-purpose flour", "auto_mapped"},
		{"Rice flour, brown", "", "no_match"},                            // rice flour is not brown rice
		{"Oil, corn", "", "no_match"},                                    // corn oil is not corn
		{"Fish, salmon, Atlantic, farmed, raw", "salmon", "auto_mapped"}, // hypernym inversion
		{"Crustaceans, shrimp, mixed species, raw", "shrimp", "auto_mapped"},
		{"Pork, cured, ham, patties, unheated", "ham", "auto_mapped"},
		{"Milk, buttermilk, fluid, cultured, reduced fat", "buttermilk", "auto_mapped"}, // segment identity
		{"Waffles, buttermilk, frozen, ready-to-heat", "", "no_match"},                  // flavoring is not identity
		{"Yogurt, Greek, plain, nonfat", "greek yogurt", "auto_mapped"},
		{"Rice, brown, parboiled, dry, UNCLE BEN'S", "", "rejected"}, // brand row
		{"Bacon, meatless", "", "rejected"},                          // non-food analogue
		{"Strudel, apple", "", "no_match"},                           // apple strudel is not apple
		{"Spices, cinnamon, ground", "ground cinnamon", "auto_mapped"},
		{"Apples, raw, fuji, with skin", "apple", "auto_mapped"},
	}
	for _, tc := range cases {
		d := decisionFor(t, ings, tc.desc)
		if d.State != tc.wantState {
			t.Errorf("%q: state = %q (reason %q), want %q", tc.desc, d.State, d.Reason, tc.wantState)
			continue
		}
		if tc.wantIng != "" {
			var wantID int64
			for _, ing := range ings {
				ing2 := ing
				ing2.tokens = NormalizeTokens(ing2.Name)
				if ing2.Name == tc.wantIng {
					wantID = ing2.ID
				}
			}
			if d.IngredientID != wantID {
				names := map[int64]string{}
				for i, ing := range ings {
					names[int64(i+1)] = ing.Name
				}
				t.Errorf("%q: mapped to %q, want %q", tc.desc, names[d.IngredientID], tc.wantIng)
			}
		}
	}
}

func TestAmbiguityGoesToReview(t *testing.T) {
	// Two ingredients with identical token multisets produce a genuine tie —
	// the engine must refuse to choose.
	ings := ingSet("wheat flour", "flour wheat")
	d := decisionFor(t, ings, "Flour, wheat, all-purpose")
	if d.State != "unreviewed" {
		t.Errorf("state = %q, want unreviewed", d.State)
	}
	if d.Reason == "" || len(d.Reason) < 10 {
		t.Errorf("ambiguity reason missing: %q", d.Reason)
	}
}
