package fdcmap

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// MintReport is the machine-readable outcome of a mint run (LEN-230 P1):
// every number auditable, mirroring the mapping report discipline.
type MintReport struct {
	StartedAt           time.Time        `json:"startedAt"`
	DurationMs          int64            `json:"durationMs"`
	NoMatchRowsScanned  int64            `json:"noMatchRowsScanned"`
	IdentitiesExamined  int64            `json:"identitiesExamined"`
	IngredientsMinted   int64            `json:"ingredientsMinted"`
	CollisionsFolded    int64            `json:"collisionsFolded"`
	RowsMapped          int64            `json:"rowsMapped"`
	GroupsSkipped       int64            `json:"groupsSkipped"`
	Representatives     int64            `json:"representatives"`
	AliasesWritten      int64            `json:"aliasesWritten"`
	NutrientRowsWritten int64            `json:"nutrientRowsWritten"`
	PortionRowsWritten  int64            `json:"portionRowsWritten"`
	MintedIngredients   []string         `json:"mintedIngredients,omitempty"`
	SkippedReasons      map[string]int64 `json:"skippedReasons,omitempty"`
}

// mintPrepVocab extends the shared preparation vocabulary with tokens the
// mapping pass never needed to classify — they only matter when grouping
// rows into one-food-per-ingredient. Kept mint-local on purpose: the
// shared vocabularies drive the validated row-to-ingredient matching, and
// widening them here would re-decide existing mappings. "ground" is
// deliberately absent — it is noise for spices but the identity of ground
// beef; the token stays ambiguous rather than wrong.
var mintPrepVocab = map[string]bool{
	"uncooked": true, "heated": true, "industrial": true, "retail": true,
	// Cooking methods absent from the shared vocabulary — a braised beef
	// cut is not a different ingredient from the raw cut, so these never
	// survive into identity groups or display names.
	"simmered": true, "braised": true, "stewed": true, "poached": true,
	"sauteed": true, "broiled": true, "panfried": true,
	"reconstituted": true, "bottled": true, "unheated": true,
	// "heat" only ever appears in USDA's cooking-method segments
	// ("dry heat", "moist heat") — no ingredient identity is heat.
	"heat": true,
}

// mintNoiseVocab marks institutional spec-sheet tokens that are neither
// preparation nor culinary identity: USDA grade/trim classifications and
// distribution-category fillers. Filtering them collapses the trim/grade
// permutation explosion ("separable lean only, trimmed to 1/8 fat,
// choice" vs "select") into the single cooking ingredient they all are.
var mintNoiseVocab = map[string]bool{
	// Grade/trim spec — "choice/select/prime grade", "separable lean
	// only", "trimmed to <n> fat" (digits already dropped).
	"choice": true, "select": true, "prime": true, "grade": true,
	"trimmed": true, "separable": true, "lean": true, "only": true,
	"fat": true,
	// Commodity life-stage filler — all catalog beans are mature seeds.
	"mature": true, "classe": true,
	// Distribution-category filler — never part of the food's name.
	"beverage": true, "babyfood": true,
	// "to" is not a stopword in the shared normalizer, so spec phrases
	// like "trimmed to 0\" fat" leak it into identity otherwise.
	"to": true,
}

// mintNoiseSegments drop whole normalized segments that survive token
// filtering but carry no identity — enumeration notes and category tails.
var mintNoiseSegments = map[string]bool{
	"all classe": true, "all grade": true,
	"ready to drink": true, "ready to heat": true, "ready to eat": true,
	"fast food": true, "not reconstituted": true, "mature seed": true,
}

func mintNoiseToken(t string) bool {
	// Shared preparation vocabulary is included: tokens like "dry"
	// normally never reach identity because their whole segment is
	// preparation — but mixed segments ("dry heat") sneak them in.
	return mintPrepVocab[t] || mintNoiseVocab[t] || IsPrep(t)
}

// filterMintTokens returns the index positions of tokens that survive
// mint-local noise filtering. Both normalized and surface slices are
// index-aligned within a segment, so the same positions select from each.
func filterMintTokens(tokens []string) []int {
	var keep []int
	for i, t := range tokens {
		if !mintNoiseToken(t) {
			keep = append(keep, i)
		}
	}
	return keep
}

func mintIdentityTokens(p ParsedDescription) []string {
	out := make([]string, 0, len(p.IdentityTokens))
	for _, t := range p.IdentityTokens {
		if mintNoiseToken(t) {
			continue
		}
		out = append(out, t)
	}
	return out
}

// identityKey groups rows that are the same food ignoring preparation
// state: the sorted normalized identity token multiset.
func identityKey(p ParsedDescription) string {
	tokens := mintIdentityTokens(p)
	sort.Strings(tokens)
	return strings.Join(tokens, " ")
}

// mintName builds the display name for a minted ingredient from the
// group's cleanest row. USDA names are comma-inverted with the commodity
// first, so identity modifiers precede the base in natural order
// ("Rice, white, long-grain" -> "white long grain rice"); hypernym
// containers invert entirely, the modifier being the food itself
// ("Fish, salmon" -> "salmon"). Everything is normalized tokens — matching
// the lowercase style of the starter catalog.
func mintName(p ParsedDescription) string {
	baseTokens := make([]string, 0, len(p.Base))
	for i, t := range p.Base {
		if !mintNoiseToken(t) && i < len(p.BaseSurface) {
			baseTokens = append(baseTokens, p.BaseSurface[i])
		}
	}
	base := strings.Join(baseTokens, " ")
	mods := make([]string, 0, len(p.IdentitySegments))
	for si, seg := range p.IdentitySegments {
		if mintNoiseSegments[strings.Join(seg, " ")] {
			continue
		}
		if len(seg) > 0 && (seg[0] == "include" || seg[0] == "excludes") {
			continue
		}
		var surface []string
		if si < len(p.IdentitySurfaceSegments) {
			surface = p.IdentitySurfaceSegments[si]
		}
		kept := make([]string, 0, len(seg))
		for _, i := range filterMintTokens(seg) {
			if i < len(surface) {
				kept = append(kept, surface[i])
			} else {
				kept = append(kept, seg[i])
			}
		}
		if len(kept) > 0 {
			mods = append(mods, strings.Join(kept, " "))
		}
	}
	if len(mods) == 0 {
		return base
	}
	if IsHypernym(p.BaseHead) {
		return strings.Join(mods, " ")
	}
	return strings.Join(append(mods, base), " ")
}

func normalizeMintName(name string) string {
	return strings.ToLower(strings.Join(strings.Fields(name), " "))
}

// MintMissing runs the creation pass over source rows the mapping pass
// could not match to any existing ingredient: group no_match rows by
// canonical identity, mint one ingredient per distinct food, attach the
// group's rows to it, then reuse the mapping pass's representative/alias
// machinery so panels, portions, and aliases land exactly as they do for
// pre-existing ingredients. Idempotent: a second run finds every minted
// name already present and folds the rows into mappings instead — and the
// rows themselves are no longer no_match, so nothing reprocesses.
func (e *Engine) MintMissing(ctx context.Context) (*MintReport, error) {
	start := time.Now()
	r := &MintReport{StartedAt: start, SkippedReasons: map[string]int64{}}

	ingredients, err := e.loadAllIngredients(ctx)
	if err != nil {
		return nil, err
	}
	// Normalized-name collision index — includes names minted earlier in
	// this same run, so two groups converging on one display name fold
	// together rather than violating the unique index.
	byNormName := map[string]int64{}
	for _, ing := range ingredients {
		byNormName[normalizeMintName(ing.Name)] = ing.ID
	}

	rows, err := e.loadNoMatchRows(ctx)
	if err != nil {
		return nil, err
	}
	r.NoMatchRowsScanned = int64(len(rows))

	// Group rows by canonical identity. Row order inside a group is
	// deterministic (source id order from the query) so representative
	// selection ties break the same way on every run.
	type group struct {
		key  string
		rows []SourceRow
	}
	groups := map[string]*group{}
	var order []string
	for _, row := range rows {
		p := ParseDescription(row.Raw)
		key := identityKey(p)
		if key == "" {
			r.GroupsSkipped++
			r.SkippedReasons["empty_identity"]++
			continue
		}
		g, ok := groups[key]
		if !ok {
			g = &group{key: key}
			groups[key] = g
			order = append(order, key)
		}
		g.rows = append(g.rows, row)
	}
	sort.Strings(order) // fully deterministic mint order
	r.IdentitiesExamined = int64(len(order))

	dataTypes := map[int64]string{}
	for _, row := range rows {
		dataTypes[row.FdcID] = row.DataType
	}

	for _, key := range order {
		g := groups[key]
		rep := pickMintRepresentative(g.rows, dataTypes)
		name := mintName(ParseDescription(rep.Raw))
		norm := normalizeMintName(name)
		if norm == "" {
			r.GroupsSkipped++
			r.SkippedReasons["empty_name"]++
			continue
		}

		ingredientID, minted, err := e.mintOrFold(ctx, norm, byNormName)
		if err != nil {
			return nil, fmt.Errorf("mint %q: %w", name, err)
		}
		byNormName[norm] = ingredientID
		if minted {
			r.IngredientsMinted++
			r.MintedIngredients = append(r.MintedIngredients, norm)
		} else {
			r.CollisionsFolded++
		}

		if err := e.attachRows(ctx, g.rows, ingredientID); err != nil {
			return nil, fmt.Errorf("attach rows for %q: %w", name, err)
		}
		r.RowsMapped += int64(len(g.rows))

		// Representative + aliases reuse the mapping pass's machinery
		// verbatim — same nutrient canonicalization, same provenance.
		repReport := &Report{}
		repDecision := Decision{
			SourceID:     rep.SourceID,
			FdcID:        rep.FdcID,
			BatchID:      rep.BatchID,
			IngredientID: ingredientID,
			State:        "auto_mapped",
			parsed:       ParseDescription(rep.Raw),
		}
		if err := e.applyRepresentative(ctx, ingredientID, repDecision, repReport); err != nil {
			return nil, fmt.Errorf("representative for %q: %w", name, err)
		}
		decisions := make([]Decision, 0, len(g.rows))
		for _, row := range g.rows {
			decisions = append(decisions, Decision{
				SourceID:     row.SourceID,
				FdcID:        row.FdcID,
				BatchID:      row.BatchID,
				IngredientID: ingredientID,
				State:        "auto_mapped",
				parsed:       ParseDescription(row.Raw),
			})
		}
		if err := e.writeAliases(ctx, ingredientID, norm, decisions, repReport); err != nil {
			return nil, fmt.Errorf("aliases for %q: %w", name, err)
		}
		r.Representatives += repReport.Representatives
		r.AliasesWritten += repReport.AliasesWritten
		r.NutrientRowsWritten += repReport.NutrientRowsWritten
		r.PortionRowsWritten += repReport.PortionRowsWritten
	}

	r.DurationMs = time.Since(start).Milliseconds()
	return r, nil
}

// pickMintRepresentative chooses the cleanest row in an identity group.
// Scoring treats the group's own identity as the ingredient tokens, so
// extras vanish and the ordering reduces to processing distance — the
// rawest, plainest form wins, Foundation preferred at ties.
func pickMintRepresentative(rows []SourceRow, dataTypes map[int64]string) SourceRow {
	type scored struct {
		row   SourceRow
		score repScore
	}
	var best scored
	for i, row := range rows {
		p := ParseDescription(row.Raw)
		identity := append([]string(nil), p.IdentityTokens...)
		s := scored{row: row, score: scoreRow(p, identity)}
		if i == 0 {
			best = s
			continue
		}
		cf := dataTypes[s.row.FdcID] == "Foundation"
		bf := dataTypes[best.row.FdcID] == "Foundation"
		if s.score.less(best.score, cf, bf, s.row.FdcID, best.row.FdcID) {
			best = s
		}
	}
	return best.row
}

func (e *Engine) loadAllIngredients(ctx context.Context) ([]Ingredient, error) {
	rows, err := e.pool.Query(ctx,
		`SELECT ingredient_id, name FROM inventory.ingredient WHERE is_active ORDER BY ingredient_id`)
	if err != nil {
		return nil, fmt.Errorf("load ingredients: %w", err)
	}
	defer rows.Close()
	var out []Ingredient
	for rows.Next() {
		var ing Ingredient
		if err := rows.Scan(&ing.ID, &ing.Name); err != nil {
			return nil, err
		}
		out = append(out, ing)
	}
	return out, rows.Err()
}

func (e *Engine) loadNoMatchRows(ctx context.Context) ([]SourceRow, error) {
	rows, err := e.pool.Query(ctx, `
		SELECT ingredient_source_id, batch_id, fdc_id, data_type, description_raw, review_state
		FROM inventory.ingredient_source
		WHERE review_state = 'no_match'
		ORDER BY ingredient_source_id`)
	if err != nil {
		return nil, fmt.Errorf("load no_match rows: %w", err)
	}
	defer rows.Close()
	var out []SourceRow
	for rows.Next() {
		var row SourceRow
		var raw *string
		if err := rows.Scan(&row.SourceID, &row.BatchID, &row.FdcID, &row.DataType, &raw, &row.ReviewState); err != nil {
			return nil, err
		}
		if raw != nil {
			row.Raw = *raw
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// mintOrFold inserts the ingredient or folds into the existing row when
// the normalized name is already taken — either by the starter catalog or
// by an earlier group in this same run. Both uniqueness layers are
// handled: the plain unique constraint on name and the normalized unique
// index — a normalized collision surfaces as a unique violation at insert
// time, which we convert into a lookup just like GetOrCreateIngredient.
func (e *Engine) mintOrFold(ctx context.Context, norm string, byNormName map[string]int64) (int64, bool, error) {
	if id, ok := byNormName[norm]; ok {
		return id, false, nil
	}
	var id int64
	err := e.pool.QueryRow(ctx, `
		INSERT INTO inventory.ingredient (name, is_active, created_by, updated_by)
		VALUES ($1, TRUE, $2, $2)
		RETURNING ingredient_id`, norm, e.by).Scan(&id)
	if err == nil {
		return id, true, nil
	}
	var existing int64
	if err2 := e.pool.QueryRow(ctx,
		`SELECT ingredient_id FROM inventory.ingredient
		 WHERE lower(btrim(regexp_replace(name, '\s+', ' ', 'g'))) = $1
		 ORDER BY ingredient_id LIMIT 1`, norm).Scan(&existing); err2 != nil {
		return 0, false, fmt.Errorf("fold after insert conflict: %w (lookup: %w)", err, err2)
	}
	return existing, false, nil
}

func (e *Engine) attachRows(ctx context.Context, rows []SourceRow, ingredientID int64) error {
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin attach tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, row := range rows {
		if _, err := tx.Exec(ctx, `
			UPDATE inventory.ingredient_source
			SET ingredient_id = $2, review_state = 'auto_mapped'
			WHERE ingredient_source_id = $1`, row.SourceID, ingredientID); err != nil {
			return fmt.Errorf("attach source %d: %w", row.SourceID, err)
		}
	}
	return tx.Commit(ctx)
}
