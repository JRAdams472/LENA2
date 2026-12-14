package fdcmap

import (
	"testing"
)

func TestSingularize(t *testing.T) {
	cases := map[string]string{
		"potatoes":    "potato",
		"tomatoes":    "tomato",
		"blueberries": "blueberry",
		"waffles":     "waffle",
		"eggs":        "egg",
		"hummus":      "hummus",
		"asparagus":   "asparagus",
		"couscous":    "couscous",
		"milk":        "milk",
		"rice":        "rice",
	}
	for in, want := range cases {
		if got := singularize(in); got != want {
			t.Errorf("singularize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeTokens(t *testing.T) {
	got := NormalizeTokens("Milk, whole, 3.25% milkfat (Includes foods for USDA's Program)")
	// parenthetical stripped, digit tokens dropped
	for _, tok := range got {
		if tok == "usda" || tok == "3.25%" {
			t.Errorf("noise token %q survived normalization: %v", tok, got)
		}
	}
	if got[0] != "milk" {
		t.Errorf("first token = %q, want milk", got[0])
	}
}

func TestParseBrandDetection(t *testing.T) {
	brand := ParseDescription("Rice, brown, parboiled, dry, UNCLE BEN'S")
	if !brand.HasBrand {
		t.Error("UNCLE BEN'S not detected as brand")
	}
	// USDA distribution notes are not brands even though they carry apostrophes
	notBrand := ParseDescription("Apples, raw, fuji, with skin (Includes foods for USDA's Food Distribution Program)")
	if notBrand.HasBrand {
		t.Error("USDA distribution note misdetected as brand")
	}
}

func TestParseIdentityVsPreparation(t *testing.T) {
	p := ParseDescription("Rice, white, long-grain, regular, raw, enriched")
	if len(p.Base) != 1 || p.Base[0] != "rice" {
		t.Errorf("base = %v, want [rice]", p.Base)
	}
	// identity: rice + white + long + grain; prep segments add penalty but no tokens
	if !InSet([]string{"white", "long", "grain"}, p.IdentityTokens) {
		t.Errorf("variety tokens missing from identity: %v", p.IdentityTokens)
	}
	if VocabCount(p.IdentityTokens, map[string]bool{"enriched": true, "raw": true}) != 0 {
		t.Errorf("preparation tokens leaked into identity: %v", p.IdentityTokens)
	}
}

func TestParseDisqualification(t *testing.T) {
	if !ParseDescription("Bacon, meatless").Disqualified {
		t.Error("meatless bacon not disqualified")
	}
	if ParseDescription("Bacon, turkey, microwaved").Disqualified {
		t.Error("turkey bacon wrongly disqualified")
	}
}

func TestAnchoringCases(t *testing.T) {
	// These encode the prototype-validated outcomes on real archive rows.
	// milk anchored in "Milk, whole" but not in "Candies, milk chocolate".
	milkRow := ParseDescription("Milk, whole, 3.25% milkfat")
	if milkRow.BaseHead != "milk" {
		t.Errorf("base head = %q", milkRow.BaseHead)
	}
	candy := ParseDescription("Candies, milk chocolate")
	if candy.BaseHead == "milk" {
		t.Error("candy row base head should not be milk")
	}
	// commodity inversion: salmon appears as a segment under Fish
	fish := ParseDescription("Fish, salmon, Atlantic, farmed, raw")
	if fish.BaseHead != "fish" || !IsHypernym(fish.BaseHead) {
		t.Errorf("fish row base head = %q", fish.BaseHead)
	}
	if len(fish.Segments) == 0 {
		t.Error("modifier segments not captured")
	}
}
