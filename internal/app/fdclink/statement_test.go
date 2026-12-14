package fdclink

import (
	"testing"
)

func termsOf(p ParsedStatement) []string {
	var out []string
	for _, t := range p.Terms {
		out = append(out, t.Text)
	}
	return out
}

func hasTerm(p ParsedStatement, want string) bool {
	for _, t := range p.Terms {
		if t.Text == want {
			return true
		}
	}
	return false
}

func hasHit(hits []AllergenHit, allergen, kind string) bool {
	for _, h := range hits {
		if h.Allergen == allergen && h.Kind == kind {
			return true
		}
	}
	return false
}

func TestParseStatementBasicList(t *testing.T) {
	p := ParseStatement("INGREDIENTS: ENRICHED WHEAT FLOUR (WHEAT FLOUR, NIACIN, IRON), WATER, SUGAR, YEAST, SALT.")
	if !p.HasStatement {
		t.Fatal("expected statement")
	}
	if !hasTerm(p, "enriched wheat flour wheat flour niacin iron") && !hasTerm(p, "water") {
		t.Fatalf("expected water term, got %v", termsOf(p))
	}
	if !hasTerm(p, "sugar") || !hasTerm(p, "yeast") || !hasTerm(p, "salt") {
		t.Fatalf("missing simple terms: %v", termsOf(p))
	}
}

func TestParseStatementContainsClause(t *testing.T) {
	p := ParseStatement("INGREDIENTS: PEANUTS, SUGAR, PALM OIL, SALT. CONTAINS: PEANUTS.")
	if len(p.Contains) == 0 {
		t.Fatalf("expected contains clause, got none: %+v", p)
	}
	hits := MatchAllergens(p)
	if !hasHit(hits, "peanuts", "contains") {
		t.Fatalf("expected peanuts contains hit, got %v", hits)
	}
}

func TestParseStatementMayContainFacility(t *testing.T) {
	p := ParseStatement("Sugar, cocoa butter, milk solids, cocoa mass. May contain nuts, soy.")
	if len(p.MayContain) == 0 {
		t.Fatalf("expected may-contain clause, got %+v", p)
	}
	hits := MatchAllergens(p)
	if !hasHit(hits, "milk", "contains") {
		t.Fatalf("milk solids should hit milk contains, got %v", hits)
	}
	if !hasHit(hits, "tree nuts", "may_contain") {
		t.Fatalf("nuts clause should hit tree nuts may_contain, got %v", hits)
	}
	if !hasHit(hits, "soy", "may_contain") {
		t.Fatalf("soy clause should hit soy may_contain, got %v", hits)
	}
}

func TestParseStatementFacilityWording(t *testing.T) {
	p := ParseStatement("Flour, water. Produced in a facility that also processes tree nuts and sesame.")
	hits := MatchAllergens(p)
	if !hasHit(hits, "tree nuts", "may_contain") {
		t.Fatalf("facility clause should hit tree nuts may_contain, got %v", hits)
	}
	if !hasHit(hits, "sesame", "may_contain") {
		t.Fatalf("facility clause should hit sesame may_contain, got %v", hits)
	}
}

// --- Negative cases (megaplan acceptance: required) ---
// Every case here must produce ZERO hits for the named allergen — false
// positives in allergen detection are user-facing noise on a safety
// surface, so the vocabulary errs toward missing rather than guessing.

func TestAllergenNegativeCases(t *testing.T) {
	cases := []struct {
		name      string
		statement string
		allergen  string
	}{
		{"eggplant is not eggs", "Eggplant, olive oil, salt.", "eggs"},
		{"coconut milk beverage has no dairy", "Coconut milk, water, guar gum.", "milk"},
		{"maltitol is not barley malt", "Maltitol syrup, cocoa butter, vanilla.", "gluten"},
		{"corn is not wheat", "Corn flour, water, salt.", "wheat"},
		{"nutmeg is not tree nuts", "Nutmeg, cinnamon, cloves.", "tree nuts"},
		{"butternut squash is not tree nuts", "Butternut squash, olive oil.", "tree nuts"},
		{"rice is allergen-clean", "Rice, water.", "gluten"},
		{"plain seltzer", "Carbonated water.", "milk"},
		{"peanut oil hits peanuts as positive control", "Peanut oil.", "peanuts"},
		{"lemon juice clean", "Lemon juice, water, preservative.", "sulfites"},
	}
	for _, tc := range cases {
		p := ParseStatement(tc.statement)
		hits := MatchAllergens(p)
		if tc.name == "peanut oil hits peanuts as positive control" {
			if !hasHit(hits, tc.allergen, "contains") {
				t.Errorf("%s: expected positive control hit for %s", tc.name, tc.allergen)
			}
			continue
		}
		for _, h := range hits {
			if h.Allergen == tc.allergen {
				t.Errorf("%s: false positive %s/%s from term %q", tc.name, h.Allergen, h.Kind, h.Term)
			}
		}
	}
}

func TestAllergenPositiveCoverage(t *testing.T) {
	// The core EU-14/FDA-9 set must all fire on direct evidence.
	cases := []struct {
		statement string
		allergen  string
	}{
		{"Whey protein concentrate, cocoa.", "milk"},
		{"Egg whites, sugar.", "eggs"},
		{"Semolina wheat, water.", "wheat"},
		{"Soy protein isolate, water.", "soy"},
		{"Tahini, chickpeas.", "sesame"},
		{"Shrimp, salt.", "crustacean shellfish"},
		{"Anchovies, olive oil.", "fish"},
		{"Malted barley, water, hops.", "gluten"},
		{"Almonds, sugar.", "tree nuts"},
		{"Squid, salt.", "molluscs"},
		{"Celery salt, spices.", "celery"},
		{"Mustard seed, vinegar.", "mustard"},
		{"Sodium metabisulfite, dried fruit.", "sulfites"},
		{"Gelatin, sugar, flavoring.", "gelatin"},
		{"Bacon, salt.", "pork"},
	}
	for _, tc := range cases {
		hits := MatchAllergens(ParseStatement(tc.statement))
		if !hasHit(hits, tc.allergen, "contains") {
			t.Errorf("%q: expected contains hit for %s, got %v", tc.statement, tc.allergen, hits)
		}
	}
}

func TestMayonnaiseHitsEggs(t *testing.T) {
	// Composite evidence: mayonnaise implies eggs even though the word
	// 'egg' never appears — the classic statement-intelligence case.
	hits := MatchAllergens(ParseStatement("Soybean oil, mayonnaise, vinegar, spices."))
	if !hasHit(hits, "eggs", "contains") {
		t.Fatalf("mayonnaise should evidence eggs, got %v", hits)
	}
}

func TestEmptyStatement(t *testing.T) {
	p := ParseStatement("")
	if !p.Unparseable || p.HasStatement {
		t.Fatal("empty statement should be unparseable")
	}
	if hits := MatchAllergens(p); len(hits) != 0 {
		t.Fatalf("empty statement should produce no hits, got %v", hits)
	}
}
