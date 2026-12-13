// Package fdcactivate implements megaplan Phase 3: normalization rules and
// canonical upsert logic that merge staged FDC rows into the user-facing
// catalog. Normalization functions here are pure and unit-tested; the
// activation engine (activate.go) applies them inside chunked transactions.
package fdcactivate

import (
	"strings"
)

// DisplayName composes the user-facing item name from a raw FDC description
// (policy D5): duplicate comma segments collapsed, manufacturer-caps
// normalized to title case, whitespace tidied, and the result capped at the
// catalog's 200-character name limit. The raw description remains in
// provenance — this composition is reversible by re-running activation.
func DisplayName(raw string) string {
	parts := strings.Split(raw, ",")
	seen := map[string]bool{}
	keep := make([]string, 0, len(parts))
	baseWords := map[string]bool{}
	for i, p := range parts {
		p = strings.TrimSpace(p)
		key := strings.ToLower(p)
		if p == "" || seen[key] {
			continue
		}
		if i > 0 && wordSubset(key, baseWords) {
			// A trailing qualifier segment whose words are all already in the
			// base name adds nothing ("MORTON COARSE KOSHER SALT, SALT") — FDC
			// detail segments repeat the food noun constantly.
			continue
		}
		seen[key] = true
		keep = append(keep, p)
		if i == 0 {
			for _, w := range strings.Fields(key) {
				baseWords[w] = true
			}
		}
	}
	name := titleCase(strings.Join(keep, ", "))
	name = strings.Join(strings.Fields(name), " ")
	if len(name) > 200 {
		name = strings.TrimSpace(name[:200])
	}
	return name
}

// wordSubset reports whether every word of segment is already present in
// the base word set.
func wordSubset(segment string, baseWords map[string]bool) bool {
	words := strings.Fields(segment)
	if len(words) == 0 {
		return true
	}
	for _, w := range words {
		if !baseWords[w] {
			return false
		}
	}
	return true
}

// smallWords stay lowercase mid-name in title casing, matching shelf-label
// conventions.
var smallWords = map[string]bool{
	"a": true, "an": true, "and": true, "as": true, "at": true, "but": true,
	"by": true, "for": true, "in": true, "of": true, "on": true, "or": true,
	"the": true, "to": true, "with": true,
}

// acronymWords keep their uppercase form — they are units, grades, or
// established abbreviations, not shouting.
var acronymWords = map[string]bool{
	"bbq": true, "blt": true, "bpa": true, "gmo": true, "hrm": true,
	"ipa": true, "ktv": true, "pb": true, "pvc": true, "spf": true,
	"tv": true, "usa": true, "usda": true, "uv": true, "vip": true,
}

// titleCase lowercases manufacturer-caps then re-capitalizes. Words that are
// all-caps in the source lose their emphasis unless they are known acronyms;
// mixed-case words (iPhone-style, hyphenated parts) keep their interior
// casing after the first letter.
func titleCase(s string) string {
	words := strings.Split(strings.ToLower(s), " ")
	for i, w := range words {
		w = titleWord(w, i == 0)
		words[i] = w
	}
	return strings.Join(words, " ")
}

func titleWord(w string, first bool) string {
	if w == "" {
		return w
	}
	if acronymWords[strings.ToLower(w)] {
		return strings.ToUpper(w)
	}
	// Hyphenated and slashed compounds title-case each part.
	for _, sep := range []string{"-", "/"} {
		if strings.Contains(w, sep) {
			parts := strings.Split(w, sep)
			for i, p := range parts {
				parts[i] = titleWord(p, first || i > 0)
			}
			return strings.Join(parts, sep)
		}
	}
	if smallWords[w] && !first {
		return w
	}
	// Leading punctuation (parentheses, quotes) passes through.
	i := 0
	for i < len(w) && !isAlpha(w[i]) {
		i++
	}
	if i >= len(w) {
		return w
	}
	return w[:i] + strings.ToUpper(w[i:i+1]) + w[i+1:]
}

func isAlpha(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// BrandDisplay resolves the shelf brand from the best available source
// (policy D5): subbrand wins over brandName wins over brandOwner, because
// specificity decreases in that order — brandOwner is usually the
// corporation, not what the package says. Returns "" when all are empty.
func BrandDisplay(subbrand, brandName, brandOwner string) string {
	for _, cand := range []string{subbrand, brandName, brandOwner} {
		cand = strings.TrimSpace(cand)
		if cand != "" {
			return titleCase(cand)
		}
	}
	return ""
}

// ServingUnit maps the archive's inconsistent serving units onto
// the catalog's canonical unit names (seed conventions from migration
// 0012). Returns the canonical unit name and whether the mapping is known;
// unknown units fall back to the raw lowercased value with ok=false so the
// caller can quarantine rather than coerce.
func ServingUnit(raw string) (name string, ok bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "g", "gm", "grm":
		return "gram", true
	case "ml", "mlt":
		return "milliliter", true
	case "mg":
		return "", false // milligram servings are a data error at food scale
	case "oz":
		return "ounce", true
	case "l":
		return "liter", true
	case "kg":
		return "kilogram", true
	case "iu", "mc":
		return "", false
	}
	return "", false
}

// nonFoodPatterns drive the classification pass (policy D6): rows matching
// these keyword families in name or catalog category are classified
// non-food. Patterns are deliberately conservative — a false 'food' costs
// search noise, a false non-food classification hides a product people eat.
var nonFoodPatterns = map[string][]string{
	"beauty": {
		"shampoo", "conditioner", "lotion", "moisturizer", "mascara",
		"lipstick", "lip balm", "deodorant", "antiperspirant", "perfume",
		"cologne", "cosmetic", "sunscreen", "spf ", "toothpaste",
		"toothbrush", "mouthwash", "shaving", "razor", "body wash",
		"hand soap", "face wash", "pantyhose", "l'eggs", "leggs",
		"hair dye", "hair color", "nail polish", "foundation makeup",
	},
	"pet": {
		"dog food", "cat food", "dog treat", "cat treat", "puppy",
		"kitten", "pet food", "birdseed", "bird seed", "kibble",
		"cat litter", "flea", "tick collar",
	},
	"cleaning": {
		"detergent", "bleach", "cleaner", "cleaning", "disinfect",
		"dish soap", "dishwasher", "laundry", "fabric softener",
		"all-purpose cleaner", "window cleaner", "floor cleaner",
		"scouring", "sponge", "paper towel", "toilet paper", "tissue",
		"trash bag", "air freshener", "drain", "lysol", "clorox",
	},
	"household": {
		"battery", "batteries", "light bulb", "lightbulb", "candle",
		"aluminum foil", "plastic wrap", "ziploc", "storage bag",
		"trash can", "broom", "mop", "dustpan", "tape", "glue",
		"adhesive", "pen ", "pencil", "marker", "notebook",
		"vitamin supplement", "supplement", "medicine", "ibuprofen",
		"acetaminophen", "aspirin", "band-aid", "bandage", "first aid",
	},
}

// containsAtWordBoundary reports whether p occurs in s bounded on both
// sides by non-letters — 'tape' must not match inside 'tapestry' or 'crepe
// paper', while 'cat food' matches wherever the phrase appears.
func containsAtWordBoundary(s, p string) bool {
	i := strings.Index(s, p)
	for i >= 0 {
		prevOK := i == 0 || s[i-1] < 'a' || s[i-1] > 'z'
		end := i + len(p)
		nextOK := end >= len(s) || s[end] < 'a' || s[end] > 'z'
		if prevOK && nextOK {
			return true
		}
		next := strings.Index(s[i+1:], p)
		if next < 0 {
			return false
		}
		i += 1 + next
	}
	return false
}

// ClassifyNonFood returns the non-food classification for a seed-catalog
// row by keyword evidence, or "" when no non-food evidence matches. Caller
// treats "" as food — the catalog is food-dominated and false food costs
// less than false non-food. When several classes match, the longest
// pattern wins: it is the most specific evidence.
func ClassifyNonFood(nameAndCategory string) string {
	s := " " + strings.ToLower(nameAndCategory) + " "
	best := ""
	bestLen := 0
	for class, patterns := range nonFoodPatterns {
		for _, p := range patterns {
			if !containsAtWordBoundary(s, p) {
				continue
			}
			if len(p) > bestLen {
				bestLen = len(p)
				best = class
			}
		}
	}
	return best
}

// nutrientTypeByFDCNumber maps USDA nutrient numbers to the catalog's
// nutrient_type names — the label panel per policy D4, adapted from the
// proven MealPlan prototype mapping. Energy is handled separately by the
// fallback chain below.
var nutrientTypeByFDCNumber = map[string]string{
	"203":   "Protein",
	"204":   "Fat",
	"205":   "Carbohydrates",
	"291":   "Fiber",
	"269":   "Sugar",
	"269.3": "Sugar",
	"307":   "Sodium",
	"601":   "Cholesterol",
	"606":   "Saturated Fat",
	"605":   "Trans Fat",
	"301":   "Calcium",
	"303":   "Iron",
	"306":   "Potassium",
	"328":   "Vitamin D",
	"539":   "Added Sugars",
}

// energyFallback is the preference order for calorie values: direct kcal,
// then Atwater general/specific factors, then kJ conversion.
var energyFallback = []string{"208", "957", "958"}

// NutrientEntry is one raw source nutrient value.
type NutrientEntry struct {
	Number string
	Unit   string
	Amount float64
}

// CanonicalNutrients maps raw FDC nutrient entries onto catalog
// nutrient_type names with per-100g amounts (the table's declared basis),
// applying the energy fallback chain. Unknown or duplicate entries drop;
// kJ energy converts to kcal when no kcal variant exists.
func CanonicalNutrients(entries []NutrientEntry) map[string]float64 {
	out := map[string]float64{}
	energyByNumber := map[string]float64{}
	var kJ float64
	for _, e := range entries {
		num := e.Number
		if num == "268" { // energy in kJ — conversion candidate only
			kJ = e.Amount
			continue
		}
		if num == "208" || num == "957" || num == "958" {
			energyByNumber[num] = e.Amount
			continue
		}
		name, ok := nutrientTypeByFDCNumber[num]
		if !ok {
			continue
		}
		if _, dup := out[name]; !dup {
			out[name] = e.Amount
		}
	}
	for _, num := range energyFallback {
		if v, ok := energyByNumber[num]; ok {
			out["Calories"] = v
			break
		}
	}
	if _, ok := out["Calories"]; !ok && kJ > 0 {
		out["Calories"] = kJ / 4.184
	}
	return out
}
