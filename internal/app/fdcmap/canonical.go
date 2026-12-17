package fdcmap

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

// canonical.go — runtime canonical matching (LEN-230 P2). The map and mint
// passes run in bulk; this file is the per-ingredient runtime counterpart:
// when a member mints an ingredient inline, the creation path asks two
// questions of the canonical machinery —
//
//  1. Does an existing ingredient already carry this food's canonical
//     identity? (fold — never mint a duplicate of a food we already know)
//  2. Do Foundation/SR Legacy source rows canonicalize to the same
//     identity? (attach — copy their panel, portions, and aliases so the
//     new ingredient is never nutritionally empty when USDA knows the food)
//
// Both use the mint pass's identity-key definition exactly: preparation
// state and institutional spec noise collapse, variety and form survive.

// CanonicalIdentityKey reduces any description or ingredient name to the
// mint pass's canonical identity key. Exported for the runtime creation
// path — matching behavior everywhere else is unchanged.
func CanonicalIdentityKey(raw string) string {
	return identityKey(ParseDescription(raw))
}

// canonicalKeyCache memoizes identity keys per source row. Parsing the
// full archive costs ~15 µs per row (~110 ms at production scale), and
// description_raw is immutable once staged — so the first scan pays the
// parse cost once and every later creation-time scan reuses it. Rows are
// append-only in practice; even if one were deleted, the scan itself
// decides which ids are consulted, so a stale entry is dead weight rather
// than a correctness hazard.
var canonicalKeyCache = struct {
	mu   sync.RWMutex
	keys map[int64]string
}{keys: map[int64]string{}}

func cachedIdentityKey(id int64, raw string) string {
	canonicalKeyCache.mu.RLock()
	key, ok := canonicalKeyCache.keys[id]
	canonicalKeyCache.mu.RUnlock()
	if ok {
		return key
	}
	key = CanonicalIdentityKey(raw)
	canonicalKeyCache.mu.Lock()
	canonicalKeyCache.keys[id] = key
	canonicalKeyCache.mu.Unlock()
	return key
}

// FindCanonicalIngredient scans the active catalog for the ingredient
// whose own name canonicalizes to the given key — the exact-key rule that
// distinguishes a food's canonical home ("amaranth grain" for amaranth
// rows) from a lossy parent the map pass settled for ("crackers" for matzo
// rows). Returns nil when no exact-key ingredient exists.
func (e *Engine) FindCanonicalIngredient(ctx context.Context, key string) (*Ingredient, error) {
	if key == "" {
		return nil, nil
	}
	ingredients, err := e.loadAllIngredients(ctx)
	if err != nil {
		return nil, err
	}
	for _, ing := range ingredients {
		if CanonicalIdentityKey(ing.Name) == key {
			found := ing
			return &found, nil
		}
	}
	return nil, nil
}

// AttachByCanonicalKey copies the canonical nutrient panel, portions, and
// aliases onto a freshly minted ingredient when Foundation/SR Legacy rows
// share its canonical identity. Rows still homeless (no_match, unreviewed)
// attach to the ingredient — it becomes their canonical home exactly as if
// the mint pass had placed them. Rows already mapped elsewhere keep their
// attachment: their panel is copied because the food is the same, but the
// existing mapping is never re-decided at runtime. Returns false when no
// row matches — the ingredient stays empty and honest.
func (e *Engine) AttachByCanonicalKey(ctx context.Context, ingredientID int64, ingredientName, key string) (bool, error) {
	if key == "" {
		return false, nil
	}
	rows, err := e.loadMappableRows(ctx)
	if err != nil {
		return false, err
	}
	var matched []SourceRow
	for _, row := range rows {
		if cachedIdentityKey(row.SourceID, row.Raw) == key {
			matched = append(matched, row)
		}
	}
	if len(matched) == 0 {
		return false, nil
	}

	dataTypes := map[int64]string{}
	for _, row := range matched {
		dataTypes[row.FdcID] = row.DataType
	}

	// Homeless rows attach; already-mapped rows are left exactly as they
	// are. When homeless rows exist the representative comes from them —
	// it will belong to this ingredient, so representative bookkeeping is
	// meaningful. When every match belongs elsewhere the rawest foreign
	// row still donates its panel, but its flag is never touched.
	var homeless []SourceRow
	for _, row := range matched {
		if row.ReviewState == "no_match" || row.ReviewState == "unreviewed" {
			homeless = append(homeless, row)
		}
	}
	repPool := matched
	ownRep := false
	if len(homeless) > 0 {
		repPool = homeless
		ownRep = true
		if err := e.attachRows(ctx, homeless, ingredientID); err != nil {
			return false, fmt.Errorf("attach canonical rows: %w", err)
		}
	}
	rep := pickMintRepresentative(repPool, dataTypes)

	repReport := &Report{}
	repDecision := Decision{
		SourceID:     rep.SourceID,
		FdcID:        rep.FdcID,
		BatchID:      rep.BatchID,
		IngredientID: ingredientID,
		State:        "auto_mapped",
		parsed:       ParseDescription(rep.Raw),
	}
	if err := e.applyRepresentativeMode(ctx, ingredientID, repDecision, repReport, ownRep); err != nil {
		return false, fmt.Errorf("canonical representative: %w", err)
	}
	decisions := make([]Decision, 0, len(matched))
	for _, row := range matched {
		decisions = append(decisions, Decision{
			SourceID:     row.SourceID,
			FdcID:        row.FdcID,
			BatchID:      row.BatchID,
			IngredientID: ingredientID,
			State:        "auto_mapped",
			parsed:       ParseDescription(row.Raw),
		})
	}
	if err := e.writeAliases(ctx, ingredientID, strings.ToLower(ingredientName), decisions, repReport); err != nil {
		return false, fmt.Errorf("canonical aliases: %w", err)
	}
	return true, nil
}

// loadMappableRows reads every source row the matching machinery may draw
// nutrition from — rejected brand/analogue rows excluded. Unlike the mint
// pass (which only consumes no_match), the runtime attach consults
// already-mapped rows too: their canonical identity still describes the
// food, and copying the panel never disturbs the existing mapping.
func (e *Engine) loadMappableRows(ctx context.Context) ([]SourceRow, error) {
	rows, err := e.pool.Query(ctx, `
		SELECT ingredient_source_id, batch_id, fdc_id, data_type, description_raw, review_state
		FROM inventory.ingredient_source
		WHERE review_state != 'rejected'
		ORDER BY ingredient_source_id`)
	if err != nil {
		return nil, fmt.Errorf("load source rows: %w", err)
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
