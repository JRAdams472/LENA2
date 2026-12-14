// Package ocrimport supports the recipe OCR import pipeline: draft types,
// catalog matching, and the admin review model.
package ocrimport

import (
	"fmt"
	"sort"
	"strings"
)

// CatalogItem is a canonical catalog row used for ingredient matching.
type CatalogItem interface {
	ID() string
	Name() string
}

// CatalogIngredient is a generic ingredient used for fuzzy suggestions.
type CatalogIngredient interface {
	ID() string
	Name() string
}

// AliasedIngredient is an optional CatalogIngredient extension (LEN-200):
// ingredients carrying USDA canonical forms and number-variant aliases
// resolve those phrasings on the exact-match path while still displaying
// the canonical catalog name in suggestions.
type AliasedIngredient interface {
	Aliases() []string
}

// CatalogUnit is a canonical unit of measure.
type CatalogUnit interface {
	ID() string
	Name() string
	Abbreviation() string
}

// CatalogCategory is a catalog category used only for future enrichment.
type CatalogCategory interface {
	ID() string
	Name() string
}

// Catalog provides a snapshot of the inventory catalog to CatalogSnapshot.
type Catalog interface {
	Items() []CatalogItem
	Ingredients() []CatalogIngredient
	Units() []CatalogUnit
	Categories() []CatalogCategory
}

// StaticCatalog is a simple in-memory Catalog used by tests and adapters.
type StaticCatalog struct {
	ItemsField       []CatalogItem
	IngredientsField []CatalogIngredient
	UnitsField       []CatalogUnit
	CategoriesField  []CatalogCategory
}

// Items returns the catalog items.
func (c *StaticCatalog) Items() []CatalogItem { return c.ItemsField }

// Ingredients returns the catalog ingredients.
func (c *StaticCatalog) Ingredients() []CatalogIngredient { return c.IngredientsField }

// Units returns the catalog units.
func (c *StaticCatalog) Units() []CatalogUnit { return c.UnitsField }

// Categories returns the catalog categories.
func (c *StaticCatalog) Categories() []CatalogCategory { return c.CategoriesField }

// CatalogSnapshot is an in-memory view of the LENA2 inventory catalog used for
// mapping free-text ingredients and units to canonical catalog rows.
type CatalogSnapshot struct {
	Items       []CatalogItem
	Ingredients []CatalogIngredient
	Units       []CatalogUnit
	Categories  []CatalogCategory

	itemIndex             map[string][]CatalogItem
	ingredientIndex       map[string][]CatalogIngredient
	sortedIngredientIndex map[string][]CatalogIngredient
	unitByName            map[string]CatalogUnit
	unitByAbbr            map[string]CatalogUnit
	unitAliases           map[string]string // raw normalized form -> canonical unit name
}

// Suggestion is a candidate catalog match for an OCR'd ingredient.
type Suggestion struct {
	ID    string  `json:"id"`
	Name  string  `json:"name"`
	Kind  string  `json:"kind"` // "item" or "ingredient"
	Score float64 `json:"score"`
}

// MatchResult is the outcome of mapping one DraftItem against the catalog.
type MatchResult struct {
	DraftItem DraftItem `json:"draftItem"`
	ItemID    string    `json:"itemId"`
	// ItemKind records which catalog the selected ItemID belongs to:
	// "item" (branded product) or "ingredient" (generic). Empty means
	// "item" — reviews saved before the field existed only ever held items.
	ItemKind    string       `json:"itemKind,omitempty"`
	ItemName    string       `json:"itemName"`
	Unit        string       `json:"unit"`
	UnitID      string       `json:"unitId"`
	Confidence  float64      `json:"confidence"`
	Suggestions []Suggestion `json:"suggestions"`
	Status      string       `json:"status"` // "accepted", "suggested", "unmatched"
	Notes       string       `json:"notes"`
	Approved    bool         `json:"approved"`
}

// NewCatalogSnapshot builds a snapshot with normalized lookup indexes.
func NewCatalogSnapshot(catalog Catalog) *CatalogSnapshot {
	items := catalog.Items()
	ingredients := catalog.Ingredients()
	units := catalog.Units()
	categories := catalog.Categories()

	s := &CatalogSnapshot{
		Items:                 items,
		Ingredients:           ingredients,
		Units:                 units,
		Categories:            categories,
		itemIndex:             make(map[string][]CatalogItem),
		ingredientIndex:       make(map[string][]CatalogIngredient),
		sortedIngredientIndex: make(map[string][]CatalogIngredient),
		unitByName:            make(map[string]CatalogUnit),
		unitByAbbr:            make(map[string]CatalogUnit),
		unitAliases:           buildUnitAliases(units),
	}

	for _, it := range items {
		key := NormalizeName(it.Name())
		s.itemIndex[key] = append(s.itemIndex[key], it)
	}
	for _, in := range ingredients {
		key := NormalizeName(in.Name())
		s.ingredientIndex[key] = append(s.ingredientIndex[key], in)
		if sw := SortedWords(in.Name()); sw != "" {
			if _, taken := s.sortedIngredientIndex[sw]; !taken {
				s.sortedIngredientIndex[sw] = []CatalogIngredient{in}
			}
		}
		// Aliased ingredients (LEN-200): USDA canonical forms and number
		// variants resolve to the same ingredient on the exact path. The
		// canonical name keeps index priority because it is inserted first.
		if aliased, ok := in.(AliasedIngredient); ok {
			for _, alias := range aliased.Aliases() {
				akey := NormalizeName(alias)
				if akey == "" || akey == key {
					continue
				}
				if _, taken := s.ingredientIndex[akey]; !taken {
					s.ingredientIndex[akey] = []CatalogIngredient{in}
				}
				if sw := SortedWords(alias); sw != "" {
					if _, taken := s.sortedIngredientIndex[sw]; !taken {
						s.sortedIngredientIndex[sw] = []CatalogIngredient{in}
					}
				}
			}
		}
	}
	for _, u := range units {
		s.unitByName[strings.ToLower(u.Name())] = u
		if u.Abbreviation() != "" {
			s.unitByAbbr[strings.ToLower(u.Abbreviation())] = u
		}
	}
	return s
}

// UnitCount returns the number of units in the snapshot.
func (s *CatalogSnapshot) UnitCount() int { return len(s.Units) }

// ItemCount returns the number of items in the snapshot.
func (s *CatalogSnapshot) ItemCount() int { return len(s.Items) }

// ResolveUnit turns a raw unit string into a canonical catalog unit. It uses a
// static alias table and then matches lower-cased name or abbreviation.
func (s *CatalogSnapshot) ResolveUnit(raw string) (CatalogUnit, bool) {
	if raw == "" {
		// Unquantified ingredients default to "each" if available.
		if u, ok := s.unitByName["each"]; ok {
			return u, true
		}
		return nil, false
	}

	clean := strings.ToLower(strings.TrimSpace(raw))
	clean = strings.TrimSuffix(clean, ".")

	// Static aliases for common printed forms.
	if canonical, ok := s.unitAliases[clean]; ok {
		clean = canonical
	}

	// Direct lookup by name or abbreviation.
	if u, ok := s.unitByName[clean]; ok {
		return u, true
	}
	if u, ok := s.unitByAbbr[clean]; ok {
		return u, true
	}

	// Try simple de-pluralized version.
	sing := singularize(clean)
	if sing != clean {
		if u, ok := s.unitByName[sing]; ok {
			return u, true
		}
		if u, ok := s.unitByAbbr[sing]; ok {
			return u, true
		}
	}

	return nil, false
}

// ingredientBoost nudges generic-ingredient candidates above same-scored
// branded SKUs when ranking suggestions. Recipes want the generic item
// ("water", "salt") more often than a specific product.
const ingredientBoost = 0.05

// matchStopwords are tokens that carry no matching signal even at length.
var matchStopwords = map[string]bool{
	"and": true, "the": true, "for": true, "with": true, "per": true,
	"fresh": true, "dried": true, "chopped": true, "minced": true, "sliced": true,
}

// ContentWords returns the normalized tokens that are meaningful for
// matching — the exported wrapper used by bounded database-side candidate
// preselection (LEN-198).
func (s *CatalogSnapshot) ContentWords(str string) map[string]bool {
	return s.contentWords(str)
}

// contentWords returns the normalized tokens that are meaningful for matching:
// at least 3 chars, not purely numeric, and not a catalog unit (name,
// abbreviation, or alias) or generic cooking verb/stopword.
func (s *CatalogSnapshot) contentWords(str string) map[string]bool {
	out := make(map[string]bool)
	for _, w := range strings.Fields(NormalizeName(str)) {
		if len(w) < 3 || isNumericToken(w) || matchStopwords[w] {
			continue
		}
		if _, ok := s.unitByName[w]; ok {
			continue
		}
		if _, ok := s.unitByAbbr[w]; ok {
			continue
		}
		if _, ok := s.unitAliases[w]; ok {
			continue
		}
		out[w] = true
	}
	return out
}

func isNumericToken(w string) bool {
	for _, r := range w {
		if r < '0' || r > '9' {
			return false
		}
	}
	return len(w) > 0
}

// sharesContentWord reports whether the candidate name shares at least one
// content word with the query words. Jaro-Winkler is character-level, so
// without this gate "2-3 dried ancho chiles" scores 0.84 against
// "Strudel Apple Mini 3.2 Oz" purely on shared digits and short tokens.
func (s *CatalogSnapshot) sharesContentWord(queryWords map[string]bool, name string) bool {
	if len(queryWords) == 0 {
		return true // nothing to gate on — fail open
	}
	for w := range s.contentWords(name) {
		if queryWords[w] {
			return true
		}
	}
	return false
}

// MatchItem maps a raw ingredient string to the catalog. It returns the best
// result along with suggestions and a status string.
func (s *CatalogSnapshot) MatchItem(raw string, autoAccept, reviewThreshold float64) MatchResult {
	result := MatchResult{
		Status: "unmatched",
	}

	if strings.TrimSpace(raw) == "" {
		result.Notes = "empty ingredient"
		return result
	}

	// Score the bare ingredient noun phrase — a leading quantity/unit left
	// over from a dirty draft line only feeds noise into the fuzzy sweep.
	matchText := raw
	if qty, _, _, rest := splitLeadingQuantity(raw); qty != nil && strings.TrimSpace(rest) != "" {
		matchText = rest
	}

	query := NormalizeName(matchText)

	// Exact normalized match on item name.
	if items, ok := s.itemIndex[query]; ok && len(items) > 0 {
		it := items[0]
		return MatchResult{
			ItemID:     it.ID(),
			ItemKind:   "item",
			ItemName:   it.Name(),
			Confidence: 1.0,
			Status:     "accepted",
		}
	}

	// Exact normalized match on ingredient name.
	if ings, ok := s.ingredientIndex[query]; ok && len(ings) > 0 {
		in := ings[0]
		return MatchResult{
			ItemID:      "",
			ItemName:    in.Name(),
			Confidence:  1.0,
			Status:      "suggested",
			Notes:       fmt.Sprintf("matched generic ingredient %s; create or choose a catalog item", in.ID()),
			Suggestions: []Suggestion{{ID: in.ID(), Name: in.Name(), Kind: "ingredient", Score: 1.0}},
		}
	}

	return s.fuzzyMatch(result, matchText, autoAccept, reviewThreshold)
}

// MatchTextForRaw strips a leading quantity/unit from a raw OCR line —
// the same noise reduction MatchItem applies before fuzzy scoring.
// Exported so database-candidate matchers (LEN-198) score identical text.
func MatchTextForRaw(raw string) string {
	matchText := raw
	if qty, _, _, rest := splitLeadingQuantity(raw); qty != nil && strings.TrimSpace(rest) != "" {
		matchText = rest
	}
	return matchText
}

// ExactIngredient reports whether the normalized query exactly matches a
// generic ingredient in the snapshot — the ingredient fast path of
// MatchItem, exported for database-candidate matching flows.
//
// When the literal query misses, one fallback strips leading/trailing
// pure-preparation tokens and retries (LEN-200): recipes write the cook's
// preparation into the ingredient text ("shredded cheddar cheese",
// "garlic, minced") but the catalog correctly models the food itself.
// The vocabulary is deliberately conservative — words that change what
// the food IS (ground, dried, fresh, frozen) are never stripped.
func (s *CatalogSnapshot) ExactIngredient(query string) (CatalogIngredient, bool) {
	if ings, ok := s.ingredientIndex[query]; ok && len(ings) > 0 {
		return ings[0], true
	}
	stripped := stripPreparationTokens(query)
	if stripped != "" && stripped != query {
		if ings, ok := s.ingredientIndex[stripped]; ok && len(ings) > 0 {
			return ings[0], true
		}
	}
	// Word-order fallback (LEN-200): the same token multiset in any order
	// is the same food in practice — "cinnamon ground" is "ground
	// cinnamon", "eggs large" is "large eggs". Still exact matching: every
	// token must be present, none added, none missing.
	for _, q := range []string{query, stripped} {
		if q == "" {
			continue
		}
		sw := SortedWords(q)
		if ings, ok := s.sortedIngredientIndex[sw]; ok && len(ings) > 0 {
			return ings[0], true
		}
	}
	return nil, false
}

// preparationStripVocab is the closed set of pure-preparation words the
// exact-ingredient fallback may drop. Every word here describes what the
// cook did to the food, never what the food is — "ground" is excluded
// because it carries identity for spices and meat, "dried"/"fresh"/
// "frozen" because they distinguish genuinely different foods.
var preparationStripVocab = map[string]bool{
	"shredded": true, "chopped": true, "minced": true, "diced": true,
	"sliced": true, "grated": true, "crushed": true, "melted": true,
	"softened": true, "cubed": true, "peeled": true, "julienned": true,
	"halved": true, "quartered": true, "beaten": true, "mashed": true,
}

// stripPreparationTokens removes leading and trailing preparation words.
// Interior words stay — stripping inside a multi-word name could produce
// phantom matches ("cheddar shredded cheese" is not a phrasing anyway).
func stripPreparationTokens(query string) string {
	tokens := strings.Fields(query)
	for len(tokens) > 0 && preparationStripVocab[tokens[0]] {
		tokens = tokens[1:]
	}
	for len(tokens) > 0 && preparationStripVocab[tokens[len(tokens)-1]] {
		tokens = tokens[:len(tokens)-1]
	}
	return strings.Join(tokens, " ")
}

// ScoreItemCandidates runs the fuzzy matching pipeline over a bounded,
// database-preselected candidate list instead of the snapshot sweep
// (LEN-198). Exact normalized matches inside the candidate set win at
// confidence 1.0; everything else follows the same thresholds, content-word
// gate, ingredient boost, and suggestion shaping as the legacy sweep. The
// adapter supplies generic-ingredient candidates through the ingredients
// parameter so the boost semantics are preserved.
func (s *CatalogSnapshot) ScoreItemCandidates(matchText string, items []CatalogItem, ingredients []CatalogIngredient, autoAccept, reviewThreshold float64) MatchResult {
	result := MatchResult{Status: "unmatched"}
	query := NormalizeName(matchText)

	for _, it := range items {
		if NormalizeName(it.Name()) == query {
			return MatchResult{
				ItemID:     it.ID(),
				ItemKind:   "item",
				ItemName:   it.Name(),
				Confidence: 1.0,
				Status:     "accepted",
			}
		}
	}
	for _, in := range ingredients {
		if NormalizeName(in.Name()) == query {
			return MatchResult{
				ItemID:      "",
				ItemName:    in.Name(),
				Confidence:  1.0,
				Status:      "suggested",
				Notes:       fmt.Sprintf("matched generic ingredient %s; create or choose a catalog item", in.ID()),
				Suggestions: []Suggestion{{ID: in.ID(), Name: in.Name(), Kind: "ingredient", Score: 1.0}},
			}
		}
	}

	candidates := s.scoreCandidateList(matchText, items, ingredients)
	if len(candidates) == 0 {
		return result
	}
	best := candidates[0]
	if best.score >= autoAccept && best.kind == "item" {
		return MatchResult{
			ItemID:     best.id,
			ItemKind:   "item",
			ItemName:   best.name,
			Confidence: best.score,
			Status:     "accepted",
		}
	}

	suggestions := make([]Suggestion, 0, 3)
	for _, c := range candidates {
		if c.score < reviewThreshold || len(suggestions) >= 3 {
			break
		}
		suggestions = append(suggestions, Suggestion{ID: c.id, Name: c.name, Kind: c.kind, Score: c.score})
	}
	result.Suggestions = suggestions

	if best.score < reviewThreshold {
		return result
	}
	result.Status = "suggested"
	if best.kind == "item" {
		result.ItemID = best.id
		result.ItemKind = "item"
		result.ItemName = best.name
		result.Confidence = best.score
	} else {
		result.Notes = fmt.Sprintf("matched generic ingredient %s; create or choose a catalog item", best.id)
	}
	return result
}

// scoredCandidate is one fuzzy-match contender.
type scoredCandidate struct {
	id    string
	name  string
	kind  string
	score float64
}

// fuzzyMatch sweeps items and ingredients sharing a content word with the
// query, ranks them (generic ingredients get a small boost over same-scored
// branded products), and maps the top hit to a status.
func (s *CatalogSnapshot) fuzzyMatch(result MatchResult, matchText string, autoAccept, reviewThreshold float64) MatchResult {
	candidates := s.fuzzyCandidates(matchText)
	if len(candidates) == 0 {
		return result
	}
	best := candidates[0]
	if best.score >= autoAccept && best.kind == "item" {
		return MatchResult{
			ItemID:     best.id,
			ItemKind:   "item",
			ItemName:   best.name,
			Confidence: best.score,
			Status:     "accepted",
		}
	}

	suggestions := make([]Suggestion, 0, 3)
	for _, c := range candidates {
		if c.score < reviewThreshold || len(suggestions) >= 3 {
			break
		}
		suggestions = append(suggestions, Suggestion{ID: c.id, Name: c.name, Kind: c.kind, Score: c.score})
	}
	result.Suggestions = suggestions

	if best.score < reviewThreshold {
		result.Status = "unmatched"
		return result
	}
	result.Status = "suggested"
	if best.kind == "item" {
		result.ItemID = best.id
		result.ItemKind = "item"
		result.ItemName = best.name
		result.Confidence = best.score
	} else {
		result.Notes = fmt.Sprintf("matched generic ingredient %s; create or choose a catalog item", best.id)
	}
	return result
}

// fuzzyCandidates scores every item/ingredient that shares a content word
// with the query, ranked by boosted score.
func (s *CatalogSnapshot) fuzzyCandidates(matchText string) []scoredCandidate {
	return s.scoreCandidateList(matchText, s.Items, s.Ingredients)
}

// scoreCandidateList is the candidate-list core shared by the legacy
// full-snapshot sweep and the bounded database-preselection path.
func (s *CatalogSnapshot) scoreCandidateList(matchText string, items []CatalogItem, ingredients []CatalogIngredient) []scoredCandidate {
	candidates := make([]scoredCandidate, 0, len(items)+len(ingredients))
	queryWords := s.contentWords(matchText)

	for _, it := range items {
		if !s.sharesContentWord(queryWords, it.Name()) {
			continue
		}
		candidates = append(candidates, scoredCandidate{it.ID(), it.Name(), "item", Similarity(matchText, it.Name())})
	}
	for _, in := range ingredients {
		if !s.sharesContentWord(queryWords, in.Name()) {
			continue
		}
		candidates = append(candidates, scoredCandidate{in.ID(), in.Name(), "ingredient", Similarity(matchText, in.Name())})
	}

	sort.Slice(candidates, func(i, j int) bool {
		si, sj := candidates[i].score, candidates[j].score
		if candidates[i].kind == "ingredient" {
			si += ingredientBoost
		}
		if candidates[j].kind == "ingredient" {
			sj += ingredientBoost
		}
		return si > sj
	})
	return candidates
}

// MapDraftItem combines unit normalization and ingredient matching into a
// single MatchResult. The DraftItem is embedded for round-tripping.
func (s *CatalogSnapshot) MapDraftItem(d DraftItem, autoAccept, reviewThreshold float64) MatchResult {
	result := s.MatchItem(d.Ingredient, autoAccept, reviewThreshold)
	result.DraftItem = d

	unit, ok := s.ResolveUnit(derefString(d.Unit))
	if !ok {
		result.Status = "suggested"
		if result.Notes != "" {
			result.Notes += "; "
		}
		result.Notes += fmt.Sprintf("unknown unit %q", derefString(d.Unit))
		return result
	}
	result.Unit = unit.Name()
	result.UnitID = unit.ID()

	return result
}

func buildUnitAliases(units []CatalogUnit) map[string]string {
	aliases := map[string]string{
		"tbs":   "tablespoon",
		"tbsp":  "tablespoon",
		"tsp":   "teaspoon",
		"oz":    "ounce",
		"fl oz": "fluid ounce",
		"lb":    "pound",
		"lbs":   "pound",
		"g":     "gram",
		"kg":    "kilogram",
		"ml":    "milliliter",
		"l":     "liter",
		"pt":    "pint",
		"qt":    "quart",
		"gal":   "gallon",
		"ea":    "each",
		"pkg":   "package",
	}

	for _, u := range units {
		aliases[strings.ToLower(u.Name())] = u.Name()
		if u.Abbreviation() != "" {
			aliases[strings.ToLower(u.Abbreviation())] = u.Name()
		}
	}

	return aliases
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
