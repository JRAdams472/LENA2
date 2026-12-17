package fdcmap

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/JRAdams472/LENA2/internal/app/fdcactivate"
)

// MapIngredients runs the full deterministic mapping pass: decide every
// mappable source row, persist decisions, select one representative row
// per ingredient, copy that row's nutrient panel and portions onto the
// ingredient, and write canonical aliases. Everything is idempotent —
// re-running recomputes the same end state, and artifacts are rewritten
// only for ingredients whose representative set is FDC-derived.
func (e *Engine) MapIngredients(ctx context.Context) (*Report, error) {
	start := time.Now()
	r := &Report{StartedAt: start, ReviewReasons: map[string]int64{}}

	ingredients, rows, err := e.LoadInputs(ctx)
	if err != nil {
		return nil, err
	}
	r.IngredientsTotal = int64(len(ingredients))
	r.RowsScanned = int64(len(rows))

	decisions := MatchAll(ingredients, rows)
	if err := e.persistDecisions(ctx, decisions, r); err != nil {
		return nil, err
	}

	// Representative selection among auto-mapped rows, per ingredient.
	// Human-reviewed mappings participate too: a reviewed link is stronger
	// evidence than any automatic one, so those rows outrank.
	mapped := map[int64][]Decision{} // ingredient -> rows
	dataTypes := map[int64]string{}  // fdc -> data type
	for _, row := range rows {
		dataTypes[row.FdcID] = row.DataType
	}
	for _, d := range decisions {
		if d.State == "auto_mapped" && d.IngredientID != 0 {
			mapped[d.IngredientID] = append(mapped[d.IngredientID], d)
		}
	}
	reviewed, err := e.loadReviewedMappings(ctx)
	if err != nil {
		return nil, err
	}
	for ingID, rows := range reviewed {
		mapped[ingID] = append(rows, mapped[ingID]...)
	}

	ingredientNames := map[int64]string{}
	for _, ing := range ingredients {
		ingredientNames[ing.ID] = ing.Name
	}

	mappedCount := 0
	var unmapped []string
	for _, ing := range ingredients {
		rows, ok := mapped[ing.ID]
		if !ok || len(rows) == 0 {
			unmapped = append(unmapped, ing.Name)
			continue
		}
		mappedCount++
		rep := chooseRepresentative(rows, dataTypes)
		if err := e.applyRepresentative(ctx, ing.ID, rep, r); err != nil {
			return nil, fmt.Errorf("ingredient %q: %w", ing.Name, err)
		}
		if err := e.writeAliases(ctx, ing.ID, ing.Name, rows, r); err != nil {
			return nil, fmt.Errorf("aliases for %q: %w", ing.Name, err)
		}
	}
	r.IngredientsMapped = int64(mappedCount)
	if len(unmapped) > 0 {
		r.UnmappedIngredients = unmapped
	}
	r.DurationMs = time.Since(start).Milliseconds()
	return r, nil
}

func (e *Engine) persistDecisions(ctx context.Context, decisions []Decision, r *Report) error {
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin decisions tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	for _, d := range decisions {
		switch d.State {
		case "auto_mapped":
			r.AutoMapped++
		case "rejected":
			r.Rejected++
		case "no_match":
			r.NoMatch++
		case "unreviewed":
			r.ReviewQueued++
		}
		if d.Reason != "" {
			key := strings.SplitN(d.Reason, ":", 2)[0]
			r.ReviewReasons[key]++
		}
		var ingID *int64
		if d.IngredientID != 0 {
			v := d.IngredientID
			ingID = &v
		}
		if _, err := tx.Exec(ctx, `
			UPDATE inventory.ingredient_source
			SET ingredient_id = $2, review_state = $3
			WHERE ingredient_source_id = $1`, d.SourceID, ingID, d.State); err != nil {
			return fmt.Errorf("persist decision for source %d: %w", d.SourceID, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit decisions: %w", err)
	}
	return nil
}

// loadReviewedMappings reads human-reviewed mappings so representative
// selection respects them. They are loaded as Decisions with a strong
// score bias: reviewed rows always outrank auto-mapped ones.
func (e *Engine) loadReviewedMappings(ctx context.Context) (map[int64][]Decision, error) {
	rows, err := e.pool.Query(ctx, `
		SELECT ingredient_source_id, batch_id, fdc_id, ingredient_id, description_raw
		FROM inventory.ingredient_source
		WHERE review_state = 'reviewed' AND ingredient_id IS NOT NULL`)
	if err != nil {
		return nil, fmt.Errorf("load reviewed mappings: %w", err)
	}
	out := map[int64][]Decision{}
	for rows.Next() {
		var d Decision
		var ingID int64
		var raw *string
		if err := rows.Scan(&d.SourceID, &d.BatchID, &d.FdcID, &ingID, &raw); err != nil {
			rows.Close()
			return nil, err
		}
		if raw != nil {
			d.parsed = ParseDescription(*raw)
		}
		d.IngredientID = ingID
		d.State = "reviewed"
		// Reviewed rows win representative selection regardless of score.
		d.score = repScore{penalty: -1000, baseExact: true}
		out[ingID] = append(out[ingID], d)
	}
	rows.Close()
	return out, nil
}

func chooseRepresentative(rows []Decision, dataTypes map[int64]string) Decision {
	best := rows[0]
	for _, cand := range rows[1:] {
		cf := dataTypes[cand.FdcID] == "Foundation"
		bf := dataTypes[best.FdcID] == "Foundation"
		if cand.score.less(best.score, cf, bf, cand.FdcID, best.FdcID) {
			best = cand
		}
	}
	return best
}

// applyRepresentative marks the representative source row and rewrites the
// ingredient's nutrient panel and portions from it. Rewrite scope is the
// ingredient's own FDC-derived rows only — hand-curated rows (fdc_id NULL)
// are never touched.
func (e *Engine) applyRepresentative(ctx context.Context, ingredientID int64, rep Decision, r *Report) error {
	return e.applyRepresentativeMode(ctx, ingredientID, rep, r, true)
}

// applyRepresentativeMode is applyRepresentative with control over the
// representative bookkeeping. touchFlags is false when the representative
// row belongs to a different ingredient (runtime canonical attach copying
// a panel across) — the panel and portions rewrite identically, but the
// other ingredient's flag stays exactly as the map/mint passes left it.
func (e *Engine) applyRepresentativeMode(ctx context.Context, ingredientID int64, rep Decision, r *Report, touchFlags bool) error {
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin representative tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if touchFlags {
		if _, err := tx.Exec(ctx, `
			UPDATE inventory.ingredient_source SET is_representative = FALSE
			WHERE ingredient_id = $1 AND is_representative`, ingredientID); err != nil {
			return fmt.Errorf("clear representative flags: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE inventory.ingredient_source SET is_representative = TRUE
			WHERE ingredient_source_id = $1`, rep.SourceID); err != nil {
			return fmt.Errorf("mark representative: %w", err)
		}
		r.Representatives++
	}

	if _, err := tx.Exec(ctx, `
		DELETE FROM inventory.ingredient_nutrient WHERE ingredient_id = $1 AND fdc_id IS NOT NULL`, ingredientID); err != nil {
		return fmt.Errorf("clear ingredient nutrients: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM inventory.ingredient_portion WHERE ingredient_id = $1 AND fdc_id IS NOT NULL`, ingredientID); err != nil {
		return fmt.Errorf("clear ingredient portions: %w", err)
	}

	// Nutrients: same canonicalization the activation pass uses for items —
	// USDA nutrient numbers map onto catalog nutrient types, per-100g basis.
	nutRows, err := tx.Query(ctx, `
		SELECT coalesce(nutrient_number, ''), coalesce(nutrient_unit, ''), amount
		FROM inventory.source_nutrient
		WHERE batch_id = $1 AND fdc_id = $2 AND amount IS NOT NULL`, rep.BatchID, rep.FdcID)
	if err != nil {
		return fmt.Errorf("read source nutrients: %w", err)
	}
	var entries []fdcactivate.NutrientEntry
	for nutRows.Next() {
		var ne fdcactivate.NutrientEntry
		if err := nutRows.Scan(&ne.Number, &ne.Unit, &ne.Amount); err != nil {
			nutRows.Close()
			return fmt.Errorf("scan nutrient: %w", err)
		}
		// Same numeric(10,4) outlier policy as activation: junk values skip.
		if ne.Amount < 999999 && ne.Amount > -999999 {
			entries = append(entries, ne)
		}
	}
	nutRows.Close()

	canonical := fdcactivate.CanonicalNutrients(entries)
	if len(canonical) > 0 {
		names := make([]string, 0, len(canonical))
		for name := range canonical {
			names = append(names, name)
		}
		typeRows, err := tx.Query(ctx,
			`SELECT name, nutrient_id FROM inventory.nutrient_type WHERE name = ANY($1)`, names)
		if err != nil {
			return fmt.Errorf("lookup nutrient types: %w", err)
		}
		ids := map[string]int64{}
		for typeRows.Next() {
			var name string
			var id int64
			if err := typeRows.Scan(&name, &id); err != nil {
				typeRows.Close()
				return err
			}
			ids[name] = id
		}
		typeRows.Close()

		var gramID int64
		if err := tx.QueryRow(ctx, `SELECT unit_id FROM inventory.unit WHERE name = 'gram'`).Scan(&gramID); err != nil {
			return fmt.Errorf("lookup gram unit: %w", err)
		}
		for name, amount := range canonical {
			id, ok := ids[name]
			if !ok {
				continue
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO inventory.ingredient_nutrient (ingredient_id, nutrient_id, amount, basis_quantity, basis_unit_id, fdc_id, created_by)
				VALUES ($1, $2, $3, 100, $4, $5, $6)
				ON CONFLICT (ingredient_id, nutrient_id) DO UPDATE
				SET amount = EXCLUDED.amount, fdc_id = EXCLUDED.fdc_id`,
				ingredientID, id, amount, gramID, rep.FdcID, e.by); err != nil {
				return fmt.Errorf("insert nutrient %s: %w", name, err)
			}
			r.NutrientRowsWritten++
		}
	}

	// Portions: verbatim copy from the representative row — they are the
	// count/volume-to-gram bridges nutrition resolution needs.
	portRows, err := tx.Query(ctx, `
		SELECT seq, amount, gram_weight, portion_description, measure_unit
		FROM inventory.source_portion
		WHERE batch_id = $1 AND fdc_id = $2 ORDER BY seq`, rep.BatchID, rep.FdcID)
	if err != nil {
		return fmt.Errorf("read source portions: %w", err)
	}
	type portionRow struct {
		seq        int
		amount     *float64
		gramWeight *float64
		desc       *string
		unit       *string
	}
	var portions []portionRow
	for portRows.Next() {
		var pr portionRow
		if err := portRows.Scan(&pr.seq, &pr.amount, &pr.gramWeight, &pr.desc, &pr.unit); err != nil {
			portRows.Close()
			return fmt.Errorf("scan portion: %w", err)
		}
		portions = append(portions, pr)
	}
	portRows.Close()
	for _, pr := range portions {
		if _, err := tx.Exec(ctx, `
			INSERT INTO inventory.ingredient_portion (ingredient_id, seq, amount, gram_weight, portion_description, measure_unit, fdc_id, created_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (ingredient_id, seq) DO NOTHING`,
			ingredientID, pr.seq, pr.amount, pr.gramWeight, pr.desc, pr.unit, rep.FdcID, e.by); err != nil {
			return fmt.Errorf("insert portion: %w", err)
		}
		r.PortionRowsWritten++
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit representative: %w", err)
	}
	return nil
}
