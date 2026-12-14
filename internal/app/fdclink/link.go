package fdclink

import (
	"sort"
	"strings"
)

// ItemInput is one catalog item as the linker sees it — canonical item
// fields plus whatever FDC evidence activation attached. Seed rows have
// name and brand only; activated rows add category and statement.
type ItemInput struct {
	ItemID    int64
	Name      string
	BrandName string
	Category  string // FDC branded/food category, "" when unknown
	Statement string // ingredients statement, "" when unknown
}

// IngredientInput is the curated ingredient catalog with its alias table.
type IngredientInput struct {
	ID      int64
	Name    string
	Aliases []string
	tokens  []string
	head    string
	forms   map[string]bool // all normalized name/alias forms
}

// Decision is the deterministic outcome for one item.
type Decision struct {
	ItemID       int64
	IngredientID int64  // 0 when no high-confidence link
	State        string // auto_link | review | no_link
	Reason       string
	Rule         string  // which rule fired — audit evidence
	Candidates   []int64 // review queue: plausible ingredient ids
}

// PrepareIngredients compiles the catalog once per run.
func PrepareIngredients(names map[int64]string, aliases map[int64][]string) []IngredientInput {
	out := make([]IngredientInput, 0, len(names))
	for id, name := range names {
		ing := IngredientInput{ID: id, Name: name, Aliases: aliases[id], forms: map[string]bool{}}
		ing.tokens = normalizeTokens(name)
		if len(ing.tokens) > 0 {
			ing.head = ing.tokens[len(ing.tokens)-1]
		}
		ing.forms[normalizeName(name)] = true
		for _, a := range ing.Aliases {
			ing.forms[normalizeName(a)] = true
		}
		out = append(out, ing)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// LinkOne is the pure heart of the linker: deterministic, no persistence.
// Rules in precedence order — first high-confidence hit wins; ambiguity
// or weak evidence degrades to review/no-link, never a guess.
func LinkOne(ingredients []IngredientInput, item ItemInput) Decision {
	d := Decision{ItemID: item.ItemID, State: "no_link"}

	nameNorm := normalizeName(stripBrandPrefix(item.Name, item.BrandName))
	nameNorm = stripTrailingNoise(nameNorm)
	if nameNorm == "" {
		d.Reason = "empty_name"
		return d
	}

	// Rule 1 — exact name/alias match: the product IS the ingredient
	// ("Honey", "Great Value Whole Milk" -> whole milk alias forms).
	if ing, ok := exactForm(ingredients, nameNorm); ok {
		d.State = "auto_link"
		d.Rule = "exact_name"
		d.IngredientID = ing.ID
		return d
	}

	// Rule 2 — single-ingredient statement consistent with the name:
	// "ingredients: whole milk" on a milk-named product is the strongest
	// evidence US labeling offers.
	if item.Statement != "" {
		p := ParseStatement(item.Statement)
		if len(p.Terms) == 1 {
			if ing, ok := matchTerm(ingredients, p.Terms[0].Text); ok {
				if nameConsistent(nameNorm, ing) {
					d.State = "auto_link"
					d.Rule = "single_ingredient_statement"
					d.IngredientID = ing.ID
					return d
				}
			}
		}
	}

	// Rule 3 — head-noun dominance: the product name's final food noun is
	// an ingredient head, and every token of that ingredient appears in
	// the name in order ("Cracker Barrel Sharp Cheddar Cheese" -> cheddar
	// cheese). Composite-food guards keep "milk chocolate" off milk.
	headTokens := strings.Fields(nameNorm)
	var headCands []IngredientInput
	for _, ing := range ingredients {
		if len(ing.tokens) == 0 || len(ing.tokens) > len(headTokens) {
			continue
		}
		// ingredient tokens must form the TAIL of the product name —
		// dominance in English product naming is final-position.
		tail := headTokens[len(headTokens)-len(ing.tokens):]
		if strings.Join(tail, " ") != strings.Join(ing.tokens, " ") {
			continue
		}
		if compositeGuard(ingredients, ing, headTokens) {
			continue
		}
		headCands = append(headCands, ing)
	}
	switch len(headCands) {
	case 1:
		ing := headCands[0]
		// Without FDC category/statement evidence, require the name to be
		// short — long marketing tails on seed rows are too noisy for
		// token-only linking. Activated rows carry corroborating evidence.
		if item.Category != "" || item.Statement != "" || len(headTokens) <= len(ing.tokens)+2 {
			d.State = "auto_link"
			d.Rule = "head_dominance"
			d.IngredientID = ing.ID
			return d
		}
		d.State = "review"
		d.Reason = "weak_evidence"
		d.Candidates = []int64{ing.ID}
		return d
	case 0:
		// fall through to first-term statement evidence
	default:
		// Multiple ingredients share the tail (e.g. 'rice' and 'jasmine
		// rice' overlap) — most specific (most tokens) wins if unique.
		best := 0
		for _, c := range headCands {
			if len(c.tokens) > best {
				best = len(c.tokens)
			}
		}
		var winners []IngredientInput
		for _, c := range headCands {
			if len(c.tokens) == best {
				winners = append(winners, c)
			}
		}
		if len(winners) == 1 {
			d.State = "auto_link"
			d.Rule = "head_dominance_specific"
			d.IngredientID = winners[0].ID
			return d
		}
		d.State = "review"
		d.Reason = "ambiguous_candidates"
		for _, c := range winners {
			d.Candidates = append(d.Candidates, c.ID)
		}
		return d
	}

	// Rule 4 — statement-first dominance: the first statement term names
	// an ingredient that is plausible given the product name. First
	// position is the majority ingredient by weight in US labeling.
	if item.Statement != "" {
		p := ParseStatement(item.Statement)
		if len(p.Terms) > 0 {
			if ing, ok := matchTerm(ingredients, p.Terms[0].Text); ok {
				if nameConsistent(nameNorm, ing) || len(p.Terms) <= 2 {
					d.State = "review"
					d.Reason = "statement_first_needs_review"
					d.Candidates = []int64{ing.ID}
					return d
				}
			}
		}
	}

	d.Reason = "no_anchored_match"
	return d
}

// altFoodCompounds are plant/alternative-food tokens that form a
// different food when they precede milk/butter/cheese — 'coconut milk'
// is not dairy milk, 'cocoa butter' is not butter. When the catalog
// carries the compound ('coconut milk' is an ingredient) the multi-token
// match wins on specificity anyway; this guard covers products whose
// compound is NOT in the catalog.
var altFoodCompounds = map[string]bool{
	"coconut": true, "almond": true, "oat": true, "soy": true,
	"rice": true, "cashew": true, "hemp": true, "macadamia": true,
	"peanut": true, "cocoa": true, "cacao": true, "shea": true,
	"apple": true, "sunflower": true,
}

// compositeGuard blocks the false-link shape where a single-token staple
// ('milk', 'butter') tail-matches a product that is actually a compound
// alternative food. Multi-token matches are safe by construction: the
// tail fully consumed is the identity.
func compositeGuard(_ []IngredientInput, ing IngredientInput, headTokens []string) bool {
	if len(ing.tokens) > 1 || len(headTokens) <= len(ing.tokens) {
		return false
	}
	// Only milk-class staples are compoundable this way.
	if ing.head != "milk" && ing.head != "butter" && ing.head != "cream" {
		return false
	}
	preceding := headTokens[len(headTokens)-len(ing.tokens)-1]
	return altFoodCompounds[preceding]
}

// exactForm finds an ingredient whose normalized name or alias equals the
// normalized product name. Multiple exact hits across different
// ingredients degrade to no-match (a genuinely ambiguous catalog state).
func exactForm(ingredients []IngredientInput, nameNorm string) (IngredientInput, bool) {
	var hit *IngredientInput
	for i := range ingredients {
		if ingredients[i].forms[nameNorm] {
			if hit != nil {
				return IngredientInput{}, false
			}
			hit = &ingredients[i]
		}
	}
	if hit == nil {
		return IngredientInput{}, false
	}
	return *hit, true
}

// matchTerm matches a statement term against ingredient forms. Terms are
// noisier than product names — trailing qualifiers ('milk solids',
// 'tomato puree') resolve through word-boundary head matching when exact
// form fails.
func matchTerm(ingredients []IngredientInput, term string) (IngredientInput, bool) {
	if ing, ok := exactForm(ingredients, term); ok {
		return ing, true
	}
	// try trailing-tail alignment of the term against ingredient tokens
	termTokens := strings.Fields(normalizeName(term))
	var hits []IngredientInput
	for _, ing := range ingredients {
		if len(ing.tokens) == 0 || len(ing.tokens) > len(termTokens) {
			continue
		}
		tail := termTokens[len(termTokens)-len(ing.tokens):]
		if strings.Join(tail, " ") == strings.Join(ing.tokens, " ") {
			hits = append(hits, ing)
		}
	}
	if len(hits) == 1 {
		return hits[0], true
	}
	// most specific of multiple
	if len(hits) > 1 {
		best := hits[0]
		tie := false
		for _, h := range hits[1:] {
			if len(h.tokens) > len(best.tokens) {
				best = h
				tie = false
			} else if len(h.tokens) == len(best.tokens) {
				tie = true
			}
		}
		if !tie {
			return best, true
		}
	}
	return IngredientInput{}, false
}

// nameConsistent is the cross-check between statement evidence and the
// product name: at least one ingredient token must appear in the name.
// "Ingredients: whole milk" on a product named 'Cheese Puffs' is a
// contradiction — never auto-link on it.
func nameConsistent(nameNorm string, ing IngredientInput) bool {
	for _, t := range ing.tokens {
		if strings.Contains(nameNorm, t) {
			return true
		}
	}
	return false
}

// stripBrandPrefix removes a leading brand name — seed catalog rows embed
// it ("Riceland American Jasmine Rice" / brand Riceland), and head-token
// analysis must not count it as product identity.
func stripBrandPrefix(name, brand string) string {
	if brand == "" {
		return name
	}
	n := strings.ToLower(strings.TrimSpace(name))
	b := strings.ToLower(strings.TrimSpace(brand))
	if strings.HasPrefix(n, b+" ") {
		return name[len(b)+1:]
	}
	return name
}

func normalizeName(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteRune(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func normalizeTokens(s string) []string {
	return strings.Fields(normalizeName(s))
}

// stripTrailingNoise removes trailing tokens that are packaging and form
// metadata rather than product identity — US seed-catalog names carry
// pack counts ("- 2 Ct"), weight/size suffixes ("12 Oz"), and grind/form
// modifiers ("Coarse") AFTER the food name. Removing them exposes the
// dominant-ingredient tail. Conservative: only recognized noise shapes,
// applied right-to-left, never more than four tokens.
func stripTrailingNoise(norm string) string {
	tokens := strings.Fields(norm)
	for i := 0; i < 4 && len(tokens) > 1; i++ {
		last := tokens[len(tokens)-1]
		switch {
		case packUnits[last] && len(tokens) >= 2 && isDigits(tokens[len(tokens)-2]):
			tokens = tokens[:len(tokens)-2] // "2 ct", "12 pk"
		case sizeUnits[last] && len(tokens) >= 2 && isDigits(tokens[len(tokens)-2]):
			tokens = tokens[:len(tokens)-2] // "16 oz", "1 lb"
		case formModifiers[last]:
			tokens = tokens[:len(tokens)-1] // "coarse", "light"
		default:
			return strings.Join(tokens, " ")
		}
	}
	return strings.Join(tokens, " ")
}

var packUnits = map[string]bool{
	"ct": true, "pk": true, "pack": true, "count": true, "ea": true,
}

var sizeUnits = map[string]bool{
	"oz": true, "lb": true, "lbs": true, "g": true, "kg": true,
	"ml": true, "l": true, "fl": true,
}

// formModifiers are trailing words that describe form/grade, never
// identity — 'Morton Kosher Salt Coarse' is kosher salt. Deliberately
// short: every entry must be safe to drop from ANY food name.
var formModifiers = map[string]bool{
	"coarse": true, "fine": true, "light": true, "lite": true,
	"plain": true, "original": true,
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
