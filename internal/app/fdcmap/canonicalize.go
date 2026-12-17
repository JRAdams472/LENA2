// Package fdcmap implements the deterministic mapping of USDA Foundation
// and SR Legacy source rows onto the curated ingredient catalog (LEN-200 /
// megaplan P4). The design constraint from the megaplan is precision over
// recall: only unambiguous deterministic matches are auto-applied;
// everything else is queued with a reason code. The matching rules here
// were validated against the real archives (8,217 rows) before
// implementation — see docs/fdc-ingredient-mapping.md for the rule
// rationale and measured coverage.
package fdcmap

import (
	"regexp"
	"strings"
)

// ParsedDescription is the deterministic decomposition of a USDA
// description such as "Rice, white, long-grain, regular, raw, enriched".
// USDA names are comma-inverted: the first segment is the commodity base,
// later segments are variety/cut qualifiers, preparation/state modifiers,
// or noise. Parenthetical content never participates in matching — it is
// either a USDA distribution note or a synonym hint.
type ParsedDescription struct {
	Raw string

	// Base is the normalized token multiset of the first comma segment.
	Base []string
	// BaseHead is the first normalized base token — the commodity noun.
	BaseHead string

	// IdentityTokens is the normalized token multiset of every segment
	// that carries food identity: the base plus variety/cut/form
	// qualifiers, minus preparation/state/noise segments.
	IdentityTokens []string

	// Penalty counts processing distance from the plainest form of the
	// food. Representative selection prefers the lowest penalty.
	Penalty int

	// Segments holds the normalized tokens of each modifier segment in
	// order, for commodity-inversion anchoring ("Fish, salmon, ...").
	Segments [][]string

	// IdentitySegments is the ordered subset of Segments that contributed
	// identity tokens — preparation/noise segments excluded. Minted
	// ingredient names are built from these in original order.
	IdentitySegments [][]string

	// BaseSurface and IdentitySurfaceSegments are the surface-form
	// counterparts of Base and IdentitySegments — the tokens before
	// singularization, index-aligned within each segment. They exist for
	// display naming only; matching never consults them.
	BaseSurface             []string
	IdentitySurfaceSegments [][]string

	// HasBrand is true when the description carries manufacturer markers
	// outside parentheticals. Brand rows never auto-map.
	HasBrand bool

	// Disqualified is true for non-food analogues of the real commodity
	// (meatless bacon, imitation crab) — they never map.
	Disqualified bool
}

// preparationVocab marks tokens/segments describing what was done to the
// food rather than what the food is. These never participate in identity.
var preparationVocab = map[string]bool{
	"raw": true, "cooked": true, "frozen": true, "canned": true,
	"dried": true, "dehydrated": true, "fresh": true, "dry": true,
	"boiled": true, "drained": true, "fried": true, "baked": true,
	"roasted": true, "grilled": true, "steamed": true, "microwaved": true,
	"microwave": true, "toasted": true, "reheated": true, "prepared": true,
	"unprepared": true, "unenriched": true, "enriched": true,
	"fortified": true, "bleached": true, "unbleached": true,
	"salted": true, "unsalted": true, "regular": true, "commercial": true,
	"table": true, "granulated": true, "powdered": true, "fluid": true,
	"whole": true, "scrambled": true, "smoked": true, "cured": true,
	"milkfat": true, "ripe": true,
}

// transformVocab marks processing that creates a different culinary
// product (puffed rice is cereal, not rice). Heavier penalty than
// preparation but not disqualifying.
var transformVocab = map[string]bool{
	"puffed": true, "flaked": true, "popped": true,
}

// preparationSegments are multiword preparation phrases matched against
// the whole normalized segment.
var preparationSegments = map[string]bool{
	"commercially prepared": true, "regular pack": true,
	"drained solids": true, "solids and liquids": true,
	"meat only": true, "meat and skin": true,
	"with skin": true, "without skin": true,
	"ready-to-heat": true, "ready-to-eat": true,
}

// noisePrefixes drop entire segments: additions ("with salt"), USDA
// distribution notes, and preparation detail.
var noisePrefixes = []string{
	"with ", "without ", "prepared ", "made with", "includes ",
	"upc ", "ns as to", "salt added",
}

// derivedVocab marks product transformations. An uncovered derived token
// in the base (rice flour, corn oil) rejects the match outright; derived
// tokens in identity heavily penalize representative selection.
var derivedVocab = map[string]bool{
	"oil": true, "flour": true, "juice": true, "sauce": true,
	"bread": true, "shake": true, "strudel": true, "pie": true,
	"cake": true, "candy": true, "cereal": true, "pudding": true,
	"chips": true, "cracker": true, "muffin": true, "noodle": true,
	"pasta": true, "soup": true, "broth": true, "stock": true,
	"wine": true, "beer": true, "liquor": true,
	// Formed/mixed product shapes — deli rolls, patties, nuggets, loaves
	// are manufactured foods, not the commodity. In segments these only
	// penalize representative selection; in an uncovered base they reject.
	"roll": true, "patty": true, "nugget": true, "loaf": true,
	"clarified": true,
}

// disqualifyVocab marks non-food analogues of the real commodity.
var disqualifyVocab = map[string]bool{
	"meatless": true, "imitation": true, "substitute": true, "analog": true,
	// "Milk, human" is a different food entirely, never the cooking
	// ingredient — same class as meatless bacon.
	"human": true,
}

// speciesVocab marks non-cow animal species in dairy/egg context —
// identity-preserving but non-default, so they cost double in
// representative selection.
var speciesVocab = map[string]bool{
	"sheep": true, "goat": true, "buffalo": true, "camel": true,
	"venison": true, "caribou": true,
}

// hypernymVocab lists USDA commodity-container bases under which the real
// ingredient appears as a modifier segment: "Fish, salmon", "Pork, cured,
// ham", "Crustaceans, shrimp", "Spices, cinnamon".
var hypernymVocab = map[string]bool{
	"fish": true, "pork": true, "crustacean": true, "mollusk": true,
	"spice": true,
}

var tokenSplit = regexp.MustCompile(`[^a-z0-9%]+`)
var allCapsToken = regexp.MustCompile(`\b[A-Z][A-Z']{2,}\b`)
var titlePossessive = regexp.MustCompile(`\b[A-Z][a-z]+'s\b`)
var parenStrip = regexp.MustCompile(`\([^)]*\)`)
var hasDigit = regexp.MustCompile(`\d`)

// singularize applies conservative English singular normalization to one
// token. The transform is a match key, never a display string — what
// matters is identical concepts collapsing deterministically on both
// sides. Handles the food-vocabulary plural classes: ies→y, oes→o
// (potatoes/tomatoes), and plain trailing s, while leaving mass nouns
// ending in ss/us/is intact (hummus, asparagus, couscous).
func singularize(tok string) string {
	switch {
	case len(tok) <= 2:
		return tok
	// Invariant nouns — plural and singular are the same word, so the
	// ies→y rule must not mangle them ("species" is not "specy").
	case tok == "species" || tok == "series":
		return tok
	case strings.HasSuffix(tok, "ies") && len(tok) > 3:
		return tok[:len(tok)-3] + "y"
	case strings.HasSuffix(tok, "oes") && len(tok) > 3:
		return tok[:len(tok)-2]
	case strings.HasSuffix(tok, "ss") || strings.HasSuffix(tok, "us") || strings.HasSuffix(tok, "is"):
		return tok
	case strings.HasSuffix(tok, "s"):
		return tok[:len(tok)-1]
	}
	return tok
}

var stopwords = map[string]bool{
	"and": true, "or": true, "the": true, "of": true, "a": true, "in": true,
}

// NormalizeTokens reduces a phrase to its normalized token multiset:
// lowercased, parentheticals stripped, punctuation split, stopwords and
// digit-bearing tokens (3.25%, 2%) dropped, singular-normalized.
func NormalizeTokens(phrase string) []string {
	norm, _ := normalizeTokensSurface(phrase)
	return norm
}

// normalizeTokensSurface is NormalizeTokens plus the parallel surface
// forms — the same tokens before singularization. The two slices are
// index-aligned because both are produced in the same loop: every
// normalized token has exactly one surface form. Display strings (minted
// ingredient names) are built from the surface forms; match keys from the
// normalized ones.
func normalizeTokensSurface(phrase string) (norm, surface []string) {
	phrase = strings.ToLower(parenStrip.ReplaceAllString(phrase, ""))
	parts := tokenSplit.Split(phrase, -1)
	for _, p := range parts {
		if p == "" || stopwords[p] || hasDigit.MatchString(p) {
			continue
		}
		norm = append(norm, singularize(p))
		surface = append(surface, p)
	}
	return norm, surface
}

// NormalizeKey is the single-string match key form of NormalizeTokens.
func NormalizeKey(phrase string) string {
	return strings.Join(NormalizeTokens(phrase), " ")
}

// ParseDescription decomposes a raw USDA description deterministically.
func ParseDescription(raw string) ParsedDescription {
	p := ParsedDescription{Raw: raw}

	// Brand detection ignores parentheticals: USDA distribution notes
	// carry apostrophes ("USDA's") that are not manufacturer markers.
	bare := parenStrip.ReplaceAllString(raw, "")
	p.HasBrand = allCapsToken.MatchString(bare) || titlePossessive.MatchString(bare)

	segments := strings.Split(raw, ",")
	baseTokens, baseSurface := normalizeTokensSurface(segments[0])
	p.Base = baseTokens
	p.BaseSurface = baseSurface
	if len(baseTokens) > 0 {
		p.BaseHead = baseTokens[0]
	}

	seen := map[string]bool{}
	add := func(tokens []string) {
		for _, t := range tokens {
			if !seen[t] {
				seen[t] = true
				p.IdentityTokens = append(p.IdentityTokens, t)
			}
		}
	}
	add(baseTokens)

	for _, seg := range segments[1:] {
		s := strings.ToLower(strings.TrimSpace(parenStrip.ReplaceAllString(seg, "")))
		if s == "" {
			continue
		}
		toks, surface := normalizeTokensSurface(seg)
		p.Segments = append(p.Segments, toks)

		noise := false
		for _, pre := range noisePrefixes {
			if strings.HasPrefix(s, pre) {
				noise = true
				break
			}
		}
		if noise {
			p.Penalty++
			continue
		}
		if preparationVocab[s] || preparationSegments[s] {
			if s != "raw" && s != "fresh" && s != "table" && s != "whole" && s != "regular" {
				p.Penalty++
			}
			continue
		}
		allPrep := len(toks) > 0
		transform := false
		for _, t := range toks {
			if transformVocab[t] {
				transform = true
			}
			if !preparationVocab[t] && !transformVocab[t] {
				allPrep = false
			}
		}
		if allPrep {
			if transform {
				p.Penalty += 4
			} else {
				p.Penalty++
			}
			continue
		}
		add(toks)
		p.IdentitySegments = append(p.IdentitySegments, toks)
		p.IdentitySurfaceSegments = append(p.IdentitySurfaceSegments, surface)
	}
	for _, t := range NormalizeTokens(raw) {
		if disqualifyVocab[t] {
			p.Disqualified = true
		}
	}
	return p
}

// InSet reports whether every token of small appears in big.
func InSet(small, big []string) bool {
	set := map[string]bool{}
	for _, t := range big {
		set[t] = true
	}
	for _, t := range small {
		if !set[t] {
			return false
		}
	}
	return true
}

// VocabCount counts vocabulary membership — used by representative scoring.
func VocabCount(tokens []string, vocab map[string]bool) int {
	n := 0
	for _, t := range tokens {
		if vocab[t] {
			n++
		}
	}
	return n
}

// IsDerived reports whether the token marks a product transformation.
func IsDerived(tok string) bool { return derivedVocab[tok] }

// IsSpecies reports whether the token is a non-default animal species.
func IsSpecies(tok string) bool { return speciesVocab[tok] }

// IsPrep reports whether the token describes preparation, not identity.
func IsPrep(tok string) bool { return preparationVocab[tok] }

// IsHypernym reports whether the token is a USDA commodity-container base.
func IsHypernym(tok string) bool { return hypernymVocab[tok] }
