package fdcmap

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/JRAdams472/LENA2/internal/platform/dbtx"
)

// Report is the machine-readable outcome of a mapping run — every number
// auditable, mirroring the import/activation report discipline.
type Report struct {
	StartedAt           time.Time        `json:"startedAt"`
	DurationMs          int64            `json:"durationMs"`
	RowsScanned         int64            `json:"rowsScanned"`
	AutoMapped          int64            `json:"autoMapped"`
	ReviewQueued        int64            `json:"reviewQueued"`
	Rejected            int64            `json:"rejected"`
	NoMatch             int64            `json:"noMatch"`
	IngredientsMapped   int64            `json:"ingredientsMapped"`
	IngredientsTotal    int64            `json:"ingredientsTotal"`
	Representatives     int64            `json:"representatives"`
	AliasesWritten      int64            `json:"aliasesWritten"`
	NutrientRowsWritten int64            `json:"nutrientRowsWritten"`
	PortionRowsWritten  int64            `json:"portionRowsWritten"`
	UnmappedIngredients []string         `json:"unmappedIngredients,omitempty"`
	ReviewReasons       map[string]int64 `json:"reviewReasons,omitempty"`
}

// Ingredient is the curated catalog row being mapped onto.
type Ingredient struct {
	ID     int64
	Name   string
	tokens []string
	head   string
}

// SourceRow is one staged USDA row.
type SourceRow struct {
	SourceID    int64
	BatchID     int64
	FdcID       int64
	DataType    string // "Foundation" | "SR Legacy"
	Raw         string
	ReviewState string
}

// Decision is the deterministic outcome for one source row.
type Decision struct {
	SourceID     int64
	FdcID        int64
	BatchID      int64
	IngredientID int64  // 0 when unmapped
	State        string // auto_mapped | unreviewed | rejected
	Reason       string
	parsed       ParsedDescription
	score        repScore
}

type repScore struct {
	penalty   int
	extra     int
	extras    []string
	derived   int
	baseExact bool
	baseLen   int
	segCount  int
}

// MatchAll is the pure heart of the engine: deterministic row-to-ingredient
// decisions with no persistence.
func MatchAll(ingredients []Ingredient, rows []SourceRow) []Decision {
	for i := range ingredients {
		ingredients[i].tokens = NormalizeTokens(ingredients[i].Name)
		if n := len(ingredients[i].tokens); n > 0 {
			ingredients[i].head = ingredients[i].tokens[n-1]
		}
	}
	out := make([]Decision, 0, len(rows))
	for _, row := range rows {
		out = append(out, matchRow(ingredients, row))
	}
	return out
}

func matchRow(ingredients []Ingredient, row SourceRow) Decision {
	d := Decision{SourceID: row.SourceID, FdcID: row.FdcID, BatchID: row.BatchID, State: "unreviewed"}
	p := ParseDescription(row.Raw)
	d.parsed = p
	switch {
	case p.HasBrand:
		d.State = "rejected"
		d.Reason = "brand_row"
		return d
	case p.Disqualified:
		d.State = "rejected"
		d.Reason = "nonfood_analogue"
		return d
	case len(p.Base) == 0:
		d.State = "rejected"
		d.Reason = "unparseable_base"
		return d
	}

	// Candidate ingredients come in two classes:
	//
	//  class 1 — segment-exact: a whole modifier segment normalizes to the
	//  ingredient's exact token multiset ("Milk, buttermilk, cultured" →
	//  buttermilk; "Fish, salmon" → salmon; "Pork, cured, ham" → ham).
	//  USDA uses the modifier position for the true identity of inverted
	//  commodities. Valid only when the base is a commodity container
	//  (hypernym vocabulary) or itself a catalog ingredient — otherwise
	//  the segment is a flavoring, not an identity ("Waffles, buttermilk"
	//  is a waffle product, never buttermilk).
	//
	//  class 2 — subsumption+anchored: the prototype-validated path.
	//
	// Most specific (most tokens) wins; segment-exact outranks at equal
	// specificity; remaining ties go to review.
	type candidate struct {
		ing   Ingredient
		class int
	}
	baseIsIngredient := false
	for _, ing := range ingredients {
		for _, t := range ing.tokens {
			if t == p.BaseHead {
				baseIsIngredient = true
				break
			}
		}
		if baseIsIngredient {
			break
		}
	}
	segExactAllowed := baseIsIngredient || IsHypernym(p.BaseHead)

	// Cross-commodity guard: a hypernym container in the identity segment
	// position means the row belongs to THAT commodity, not the base —
	// "Egg, fish, herring, pacific" is fish roe, never the eggs ingredient.
	if !IsHypernym(p.BaseHead) {
		for _, seg := range p.Segments {
			pure := true
			for _, t := range seg {
				if !IsPrep(t) {
					pure = false
					break
				}
			}
			if pure || len(seg) == 0 {
				continue
			}
			if IsHypernym(seg[len(seg)-1]) || IsHypernym(seg[0]) {
				d.State = "no_match"
				d.Reason = "cross_commodity_product"
				return d
			}
			break
		}
	}

	bestLen := 0
	bestClass := 3
	var cands []candidate
	consider := func(ing Ingredient, class int) {
		l := len(ing.tokens)
		if l > bestLen || (l == bestLen && class < bestClass) {
			bestLen, bestClass = l, class
			cands = []candidate{{ing, class}}
		} else if l == bestLen && class == bestClass {
			dup := false
			for _, c := range cands {
				if c.ing.ID == ing.ID {
					dup = true
				}
			}
			if !dup {
				cands = append(cands, candidate{ing, class})
			}
		}
	}

	for _, ing := range ingredients {
		if len(ing.tokens) == 0 {
			continue
		}
		if segExactAllowed {
			// Same positional discipline as hypernym anchoring: identity
			// lives in the first non-preparation segment only — later
			// segments are product forms ("Fish, whitefish, eggs" is roe,
			// never the ingredient eggs).
			nonPrepSeen := 0
			for _, seg := range p.Segments {
				pure := true
				for _, t := range seg {
					if !IsPrep(t) {
						pure = false
						break
					}
				}
				if pure {
					continue
				}
				nonPrepSeen++
				if nonPrepSeen > 1 {
					break
				}
				if len(seg) == len(ing.tokens) && InSet(ing.tokens, seg) && InSet(seg, ing.tokens) {
					consider(ing, 1)
					break
				}
			}
		}
		if !InSet(ing.tokens, p.IdentityTokens) {
			continue
		}
		if !anchored(p, ing) {
			continue
		}
		if derivedInUncoveredBase(p, ing.tokens) {
			continue
		}
		consider(ing, 2)
	}
	switch len(cands) {
	case 0:
		// Scanned and decided: nothing plausible. Distinct from the review
		// queue — 'unreviewed' is reserved for rows a human should actually
		// look at, and thousands of non-matches would bury it.
		d.State = "no_match"
		d.Reason = "no_anchored_match"
		return d
	case 1:
		d.IngredientID = cands[0].ing.ID
		d.State = "auto_mapped"
		d.score = scoreRow(p, cands[0].ing.tokens)
		return d
	default:
		names := make([]string, len(cands))
		for i, c := range cands {
			names[i] = c.ing.Name
		}
		sort.Strings(names)
		d.Reason = "ambiguous: " + strings.Join(names, "|")
		return d
	}
}

// anchored implements the prototype-validated head-anchoring rule: the
// ingredient's head noun must be the row's commodity — either directly
// (head in base), inverse-anchored for compound ingredients (base head in
// ingredient, e.g. "chicken breast" under "Chicken"), or through the
// commodity-inversion vocabulary ("Fish, salmon" / "Crustaceans, shrimp" /
// "Spices, cinnamon" / "Pork, cured, ham").
func anchored(p ParsedDescription, ing Ingredient) bool {
	for _, t := range p.Base {
		if t == ing.head {
			return true
		}
	}
	for _, t := range ing.tokens {
		if t == p.BaseHead {
			return true
		}
	}
	if IsHypernym(p.BaseHead) {
		// Only the FIRST non-preparation segment can carry the inverted
		// identity: "Fish, salmon, farmed" species-positions salmon, but
		// "Fish, whitefish, eggs" is roe — a product form, never the
		// cooking ingredient eggs.
		nonPrepSeen := 0
		for _, seg := range p.Segments {
			pure := true
			for _, t := range seg {
				if !IsPrep(t) {
					pure = false
					break
				}
			}
			if pure {
				continue
			}
			nonPrepSeen++
			if nonPrepSeen > 1 {
				break
			}
			if len(seg) <= 2 {
				for _, t := range seg {
					if t == ing.head {
						return true
					}
				}
			}
		}
	}
	return false
}

// derivedInUncoveredBase rejects rows whose base carries a product
// transformation the ingredient does not claim: corn oil is not corn,
// rice flour is not rice.
func derivedInUncoveredBase(p ParsedDescription, ingTokens []string) bool {
	claimed := map[string]bool{}
	for _, t := range ingTokens {
		claimed[t] = true
	}
	for _, t := range p.Base {
		if !claimed[t] && IsDerived(t) {
			return true
		}
	}
	return false
}

// scoreRow ranks candidate representatives: exact-base rows preferred,
// then lowest processing/identity distance, deterministic tie-breaks.
func scoreRow(p ParsedDescription, ingTokens []string) repScore {
	claimed := map[string]bool{}
	for _, t := range ingTokens {
		claimed[t] = true
	}
	s := repScore{penalty: p.Penalty, baseLen: len(p.Base), segCount: len(p.Segments)}
	exact := len(p.Base) == len(ingTokens)
	for _, t := range p.Base {
		if !claimed[t] {
			exact = false
		}
	}
	s.baseExact = exact
	seen := map[string]bool{}
	for _, t := range p.IdentityTokens {
		if seen[t] || claimed[t] || IsPrep(t) {
			continue
		}
		seen[t] = true
		switch {
		case IsDerived(t):
			s.derived++
		case IsSpecies(t):
			s.extra += 2
			s.extras = append(s.extras, t)
		default:
			s.extra++
			s.extras = append(s.extras, t)
		}
	}
	return s
}

// less reports the representative ordering.
func (s repScore) less(o repScore, sFoundation, oFoundation bool, sFdc, oFdc int64) bool {
	// Quality outranks base-exactness: a derived/product row whose base
	// happens to match exactly ("Chicken breast, roll, oven-roasted") must
	// never beat the clean canonical form just because its base aligns.
	// baseExact then breaks quality ties — where it carries real signal.
	sq, oq := s.derived*10+s.penalty+s.extra, o.derived*10+o.penalty+o.extra
	if sq != oq {
		return sq < oq
	}
	if s.baseExact != o.baseExact {
		return s.baseExact
	}
	if s.baseLen != o.baseLen {
		return s.baseLen < o.baseLen
	}
	if s.segCount != o.segCount {
		return s.segCount < o.segCount
	}
	if sFoundation != oFoundation {
		return sFoundation
	}
	return sFdc < oFdc
}

// Engine persists mapping decisions and derived artifacts.
type Engine struct {
	pool dbtx.Pool
	by   string
}

// NewEngine builds a mapping engine; operator is the audit attribution.
func NewEngine(pool dbtx.Pool, operator string) *Engine {
	return &Engine{pool: pool, by: operator}
}

// LoadInputs reads the ingredient catalog and the mappable source rows.
// Human-reviewed rows stay untouched — only unreviewed and previously
// auto-mapped rows are (re)processed, keeping the pass idempotent.
func (e *Engine) LoadInputs(ctx context.Context) ([]Ingredient, []SourceRow, error) {
	ingRows, err := e.pool.Query(ctx,
		`SELECT ingredient_id, name FROM inventory.ingredient WHERE is_active ORDER BY ingredient_id`)
	if err != nil {
		return nil, nil, fmt.Errorf("load ingredients: %w", err)
	}
	var ingredients []Ingredient
	for ingRows.Next() {
		var ing Ingredient
		if err := ingRows.Scan(&ing.ID, &ing.Name); err != nil {
			ingRows.Close()
			return nil, nil, err
		}
		ingredients = append(ingredients, ing)
	}
	ingRows.Close()

	srcRows, err := e.pool.Query(ctx, `
		SELECT ingredient_source_id, batch_id, fdc_id, data_type, description_raw, review_state
		FROM inventory.ingredient_source
		WHERE review_state IN ('unreviewed', 'auto_mapped')
		ORDER BY ingredient_source_id`)
	if err != nil {
		return nil, nil, fmt.Errorf("load source rows: %w", err)
	}
	var rows []SourceRow
	for srcRows.Next() {
		var r SourceRow
		var raw *string
		if err := srcRows.Scan(&r.SourceID, &r.BatchID, &r.FdcID, &r.DataType, &raw, &r.ReviewState); err != nil {
			srcRows.Close()
			return nil, nil, err
		}
		if raw != nil {
			r.Raw = *raw
		}
		rows = append(rows, r)
	}
	srcRows.Close()
	return ingredients, rows, nil
}
