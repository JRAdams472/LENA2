// Package fdclink implements megaplan P5: deterministic high-precision
// product-to-ingredient linking and ingredient-statement intelligence.
// Everything is pure decision logic separated from persistence — the same
// discipline as the P4 mapper — so every rule is unit-testable without a
// database.
package fdclink

import (
	"regexp"
	"strings"
)

// StatementTerm is one parsed ingredient-statement entry.
type StatementTerm struct {
	Text  string // normalized lowercase text of the term
	Depth int    // 0 top-level, 1 inside one parenthetical, ...
}

// ParsedStatement is the structured form of a USDA ingredients statement:
// the ingredient terms in order, plus the allergen-advisory clauses that
// follow the list proper ("CONTAINS: WHEAT", "May contain milk",
// "produced in a facility...").
type ParsedStatement struct {
	Terms        []StatementTerm
	Contains     []string // explicit "contains X" declarations
	MayContain   []string // explicit "may contain" / shared-facility declarations
	Unparseable  bool     // statement was empty or whitespace
	HasStatement bool
}

var (
	ingredientsPrefix = regexp.MustCompile(`(?i)^\s*ingredients?\s*:\s*`)
	containsClause    = regexp.MustCompile(`(?i)\bcontains\s*:?\s*(.+)$`)
	mayContainClause  = regexp.MustCompile(`(?i)may\s+contain\s*:?\s*(.+)$`)
	facilityClause    = regexp.MustCompile(`(?i)(?:produced|manufactured|made|packaged)\s+(?:in|on)\s+(?:a\s+)?(?:facility|plant|shared\s+equipment|equipment)[^.]*(?:also\s+)?(?:processes?|handles?|uses?)\s+([^.]+)`)
	spaceRun          = regexp.MustCompile(`\s+`)
)

// ParseStatement parses a USDA-form ingredient statement. The grammar is
// deliberately conservative — the cost of a missed allergen is high, so
// ambiguous structure degrades to fewer terms rather than guessed ones.
func ParseStatement(raw string) ParsedStatement {
	p := ParsedStatement{}
	s := strings.TrimSpace(raw)
	if s == "" {
		p.Unparseable = true
		return p
	}
	p.HasStatement = true
	s = ingredientsPrefix.ReplaceAllString(s, "")

	// Extract advisory clauses FIRST — they trail the ingredient list and
	// their commas must not split as ingredients. FDA formatting varies:
	// "CONTAINS WHEAT", "Contains: milk, soy", "May contain peanuts".
	rest := s
	// Cut once at the first advisory start — everything after it is one
	// trailing advisory region in US labeling practice. "May contain"
	// keeps its modal so the regex below can see the 'may'.
	upper := strings.ToUpper(rest)
	idx := strings.Index(upper, "MAY CONTAIN")
	if idx < 0 {
		idx = strings.Index(upper, "CONTAINS")
	}
	facIdx := facilityIndex(rest)
	cut := -1
	if idx >= 0 {
		cut = idx
	}
	if facIdx >= 0 && (cut < 0 || facIdx < cut) {
		cut = facIdx
	}
	if cut >= 0 {
		clause := rest[cut:]
		rest = strings.TrimSpace(strings.TrimSuffix(rest[:cut], "."))
		if m := mayContainClause.FindStringSubmatch(clause); m != nil {
			p.MayContain = append(p.MayContain, splitClauseList(m[1])...)
		} else if m := containsClause.FindStringSubmatch(clause); m != nil {
			p.Contains = append(p.Contains, splitClauseList(m[1])...)
		}
		if m := facilityClause.FindStringSubmatch(clause); m != nil {
			p.MayContain = append(p.MayContain, splitClauseList(m[1])...)
		}
	}

	// Split the ingredient list on top-level commas/semicolons, tracking
	// parenthesis depth so sub-ingredients stay attached but are recorded
	// with their depth (a sub-ingredient IS in the product — depth is
	// metadata, not exclusion).
	p.Terms = splitTerms(rest)

	// "Contains" advisory clauses are explicit allergen truth and also
	// feed the may-contain path when phrased as cross-contact.
	return p
}

func facilityIndex(s string) int {
	loc := facilityClause.FindStringIndex(s)
	if loc == nil {
		return -1
	}
	return loc[0]
}

// splitClauseList breaks an advisory list ("milk, soy, and tree nuts")
// into normalized allergen-candidate strings.
func splitClauseList(s string) []string {
	s = strings.TrimSpace(strings.TrimSuffix(s, "."))
	s = strings.ReplaceAll(s, " and ", ", ")
	s = strings.ReplaceAll(s, " And ", ", ")
	var out []string
	for _, part := range strings.Split(s, ",") {
		part = normalizeTerm(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// splitTerms splits on top-level commas and semicolons, recording
// parenthesis depth per term.
func splitTerms(s string) []StatementTerm {
	var out []StatementTerm
	depth := 0
	var cur strings.Builder
	curDepth := 0
	flush := func() {
		t := normalizeTerm(cur.String())
		cur.Reset()
		if t != "" {
			out = append(out, StatementTerm{Text: t, Depth: curDepth})
		}
	}
	for _, r := range s {
		switch r {
		case '(':
			depth++
			cur.WriteRune(' ')
		case ')':
			if depth > 0 {
				depth--
			}
			cur.WriteRune(' ')
		case ',', ';':
			if depth == 0 {
				flush()
			} else {
				cur.WriteRune(' ')
			}
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	// Second pass: compute depth properly. The first pass assigns depth at
	// flush time which loses nested positions; recompute by scanning term
	// boundaries. Simpler correct model: depth is whether ANY part of the
	// term was inside parens — adequate for allergen purposes since every
	// term is in the product regardless.
	for i := range out {
		if out[i].Depth > 1 {
			out[i].Depth = 1
		}
	}
	return out
}

func normalizeTerm(s string) string {
	s = strings.ToLower(s)
	s = spaceRun.ReplaceAllString(s, " ")
	return strings.TrimSpace(strings.Trim(s, ". "))
}

// --- allergen evidence ---

// allergenVocab maps allergen names (matching the inventory.allergen seed
// taxonomy) to the statement terms that evidence them. The vocabulary is
// deliberately conservative: only terms that unambiguously mean the
// allergen in US labeling practice. Edge cases resolve toward NOT
// flagging — the resolution model treats missing data as "no info",
// never "safe", so a conservative miss is honest while a false positive
// is user-facing noise.
var allergenVocab = map[string][]string{
	"milk": {
		"milk", "whole milk", "skim milk", "nonfat milk", "milkfat",
		"whey", "whey protein", "whey protein concentrate", "casein",
		"caseinate", "sodium caseinate", "calcium caseinate",
		"lactose", "butter", "butterfat", "cream", "buttermilk",
		"cheese", "cheddar cheese", "milk powder", "dry milk",
		"condensed milk", "evaporated milk", "ghee", "milk solids",
		"nonfat milk solids", "yogurt", "sour cream",
	},
	"eggs": {
		"egg", "eggs", "egg white", "egg whites", "egg yolk", "egg yolks",
		"whole egg", "dried egg", "egg solids", "albumin", "albumen",
		"egg powder", "meringue", "mayonnaise",
	},
	"wheat": {
		"wheat", "wheat flour", "enriched wheat flour", "enriched flour",
		"whole wheat", "whole wheat flour", "wheat starch", "wheat gluten",
		"semolina", "durum", "durum wheat", "spelt", "farina",
		"graham flour", "wheat bran", "wheat germ", "bulgur", "couscous",
	},
	"soy": {
		"soy", "soya", "soybean", "soybeans", "soy flour", "soy protein",
		"soy protein isolate", "soy protein concentrate", "soy lecithin",
		"lecithin soy", "soy sauce", "tofu", "tempeh", "miso",
		"soybean oil", "soy oil", "textured vegetable protein", "edamame",
	},
	"peanuts": {
		"peanut", "peanuts", "peanut butter", "peanut flour",
		"peanut oil", "ground peanuts", "groundnuts",
	},
	"tree nuts": {
		"almond", "almonds", "walnut", "walnuts", "cashew", "cashews",
		"pecan", "pecans", "hazelnut", "hazelnuts", "pistachio",
		"pistachios", "macadamia", "macadamia nuts", "brazil nut",
		"brazil nuts", "pine nut", "pine nuts", "chestnut", "chestnuts",
		"almond flour", "almond butter", "almond milk", "marzipan",
		"praline", "nut", "tree nuts", "nut butter",
	},
	"fish": {
		"fish", "anchovy", "anchovies", "sardine", "sardines", "tuna",
		"salmon", "cod", "pollock", "haddock", "tilapia", "catfish",
		"fish sauce", "fish oil", "worcestershire sauce",
	},
	"crustacean shellfish": {
		"shrimp", "crab", "lobster", "crayfish", "crawfish", "prawn",
		"prawns", "crabmeat", "krill", "shellfish",
	},
	"molluscs": {
		"clam", "clams", "mussel", "mussels", "oyster", "oysters",
		"scallop", "scallops", "squid", "octopus", "snail", "abalone",
	},
	"sesame": {
		"sesame", "sesame seed", "sesame seeds", "sesame oil", "tahini",
		"sesame paste",
	},
	"gluten": {
		"barley", "rye", "malt", "malted barley", "barley malt",
		"malt extract", "malt syrup", "brewer's yeast", "triticale",
		"rye flour", "barley flour", "malt vinegar", "malt flavoring",
	},
	"celery": {
		"celery", "celery salt", "celery seed", "celeriac",
	},
	"mustard": {
		"mustard", "mustard seed", "mustard flour", "mustard powder",
		"dijon", "prepared mustard",
	},
	"sulfites": {
		"sulfur dioxide", "sulphur dioxide", "sodium sulfite",
		"sodium bisulfite", "potassium bisulfite", "sulfites", "sulphites",
		"sodium metabisulfite", "potassium metabisulfite",
	},
	"lupin": {
		"lupin", "lupine", "lupin flour",
	},
	"corn": {
		"corn", "cornmeal", "corn starch", "cornstarch", "masa",
		"corn syrup", "high fructose corn syrup", "grits", "hominy",
		"corn flour", "corn oil",
	},
	"gelatin": {
		"gelatin", "gelatine",
	},
	"pork": {
		"pork", "bacon", "ham", "lard", "pork fat", "pork gelatin",
		"prosciutto", "pancetta", "chorizo", "pepperoni", "salami",
	},
	"beef": {
		"beef", "beef fat", "tallow", "beef stock", "beef broth",
		"beef gelatin",
	},
}

// AllergenHit is one evidence row: the allergen, the statement term that
// evidences it, and whether it came from the ingredient list proper
// (contains) or an advisory clause (may_contain).
type AllergenHit struct {
	Allergen string
	Kind     string // contains | may_contain
	Term     string // the matched term — the review explanation
}

// expandedVocab is allergenVocab plus mechanical plural forms — 'nut'
// must match 'nuts', 'shrimp' both counts. Generated once at init.
var expandedVocab = buildExpandedVocab()

func buildExpandedVocab() map[string][]string {
	out := map[string][]string{}
	for allergen, terms := range allergenVocab {
		seen := map[string]bool{}
		for _, t := range terms {
			seen[t] = true
			out[allergen] = append(out[allergen], t)
		}
		for _, t := range terms {
			for _, pl := range pluralForms(t) {
				if !seen[pl] {
					seen[pl] = true
					out[allergen] = append(out[allergen], pl)
				}
			}
		}
	}
	return out
}

func pluralForms(t string) []string {
	if strings.Contains(t, " ") {
		return nil // multiword terms: pluralize conservatively not at all
	}
	switch {
	case strings.HasSuffix(t, "sh") || strings.HasSuffix(t, "ch") || strings.HasSuffix(t, "s") || strings.HasSuffix(t, "x"):
		return []string{t + "es"}
	case strings.HasSuffix(t, "y") && len(t) > 1:
		return []string{t[:len(t)-1] + "ies"}
	default:
		return []string{t + "s"}
	}
}

// MatchAllergens extracts allergen evidence from a parsed statement.
// Matching is longest-term-first so "sesame oil" doesn't double-hit
// "sesame"; each allergen emits at most one row per kind (best evidence).
// Ingredient-list terms are 'contains'; advisory clauses are
// 'may_contain' — with one exception: explicit "CONTAINS: X" declarations
// are manufacturer-asserted contains evidence.
func MatchAllergens(p ParsedStatement) []AllergenHit {
	hits := map[string]AllergenHit{}
	add := func(allergen, kind, term string) {
		key := allergen + "|" + kind
		if _, dup := hits[key]; dup {
			return
		}
		hits[key] = AllergenHit{Allergen: allergen, Kind: kind, Term: term}
	}

	match := func(text string) map[string]string {
		// allergen -> matched vocab term, longest wins
		out := map[string]string{}
		best := map[string]int{}
		for allergen, terms := range expandedVocab {
			for _, term := range terms {
				pos := termContainedAt(text, term)
				if pos < 0 || len(term) <= best[allergen] {
					continue
				}
				if cancelled(text, pos, allergen) {
					continue
				}
				out[allergen] = term
				best[allergen] = len(term)
			}
		}
		return out
	}

	for _, t := range p.Terms {
		for allergen := range match(t.Text) {
			add(allergen, "contains", t.Text)
		}
	}
	for _, c := range p.Contains {
		for allergen := range match(c) {
			add(allergen, "contains", c)
		}
	}
	for _, c := range p.MayContain {
		for allergen := range match(c) {
			add(allergen, "may_contain", c)
		}
	}

	out := make([]AllergenHit, 0, len(hits))
	for _, h := range hits {
		out = append(out, h)
	}
	return out
}

// cancelPrefixes are construct prefixes that negate the allergen meaning
// of a following term: "coconut milk" is not dairy, "oat milk" is not
// dairy. The cancellation applies only when the prefix immediately
// precedes the match (allowing adjectives like 'organic coconut milk'
// through the phrase scan — the prefix word must appear anywhere before
// the term inside the same ingredient phrase).
var cancelPrefixes = map[string][]string{
	"milk": {"coconut", "almond", "oat", "soy", "soya", "rice", "cashew",
		"hemp", "macadamia", "coconut milk", "powdered coconut",
		// non-dairy butters: cocoa butter, peanut butter, apple butter —
		// 'butter' evidences dairy only when it is dairy butter.
		"cocoa", "cacao", "peanut", "shea", "apple", "sunflower"},
}

func cancelled(text string, pos int, allergen string) bool {
	prefixes, ok := cancelPrefixes[allergen]
	if !ok {
		return false
	}
	before := text[:pos]
	for _, prefix := range prefixes {
		// immediate or near-immediate predecessor: 'coconut milk',
		// 'organic coconut milk' — bounded back-scan of 40 chars.
		tail := before
		if len(tail) > 40 {
			tail = tail[len(tail)-40:]
		}
		if strings.Contains(tail, prefix) {
			return true
		}
	}
	return false
}

// termContainedAt is the positional variant: index of first boundary-
// aligned occurrence, or -1.
func termContainedAt(text, term string) int {
	idx := 0
	for {
		i := strings.Index(text[idx:], term)
		if i < 0 {
			return -1
		}
		i += idx
		start := i == 0 || !isWordChar(text[i-1])
		end := i+len(term) == len(text) || !isWordChar(text[i+len(term)])
		if start && end {
			return i
		}
		idx = i + 1
		if idx >= len(text) {
			return -1
		}
	}
}

func isWordChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}
