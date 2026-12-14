package fdclink

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Engine applies deterministic linking decisions to the catalog.
type Engine struct {
	pool     *pgxpool.Pool
	operator string
}

// NewEngine constructs the linker against a catalog database. operator is
// recorded in audit columns on every row the engine writes.
func NewEngine(pool *pgxpool.Pool, operator string) *Engine {
	return &Engine{pool: pool, operator: operator}
}

// Report is the run artifact — counts are the coverage metrics the
// megaplan requires, by rule and by review reason.
type Report struct {
	ItemsScanned        int64            `json:"itemsScanned"`
	AutoLinked          int64            `json:"autoLinked"`
	ReviewQueued        int64            `json:"reviewQueued"`
	NoLink              int64            `json:"noLink"`
	AlreadyLinked       int64            `json:"alreadyLinked"`
	StatementsParsed    int64            `json:"statementsParsed"`
	AllergenSuggestions int64            `json:"allergenSuggestionsWritten"`
	LinksByRule         map[string]int64 `json:"linksByRule"`
	ReviewReasons       map[string]int64 `json:"reviewReasons"`
	DurationSeconds     float64          `json:"durationSeconds"`
}

// LinkItems runs the full pass: load the ingredient catalog with aliases,
// decide every unlinked active item, persist high-confidence links (never
// overwriting existing links), refresh the review queue, then derive
// allergen suggestions from statements across the whole catalog.
// Idempotent: re-running recomputes the same end state.
func (e *Engine) LinkItems(ctx context.Context) (*Report, error) {
	start := time.Now()
	r := &Report{LinksByRule: map[string]int64{}, ReviewReasons: map[string]int64{}}

	names, aliases, err := e.loadIngredients(ctx)
	if err != nil {
		return nil, err
	}
	ingredients := PrepareIngredients(names, aliases)

	items, err := e.loadItems(ctx)
	if err != nil {
		return nil, err
	}

	var reviewIDs []int64
	for _, it := range items {
		r.ItemsScanned++
		if it.linked {
			r.AlreadyLinked++
			continue
		}
		d := LinkOne(ingredients, it.input)
		switch d.State {
		case "auto_link":
			if err := e.applyLink(ctx, d); err != nil {
				return nil, err
			}
			r.AutoLinked++
			r.LinksByRule[d.Rule]++
		case "review":
			if err := e.queueReview(ctx, ingredients, d); err != nil {
				return nil, err
			}
			r.ReviewQueued++
			r.ReviewReasons[d.Reason]++
			reviewIDs = append(reviewIDs, d.ItemID)
		default:
			r.NoLink++
		}
	}
	// The review queue reflects the CURRENT run only: items that
	// auto-linked or no longer qualify leave the queue.
	if err := e.pruneReviewQueue(ctx, reviewIDs); err != nil {
		return nil, err
	}

	if err := e.deriveAllergenSuggestions(ctx, r); err != nil {
		return nil, err
	}

	r.DurationSeconds = time.Since(start).Seconds()
	return r, nil
}

type itemRow struct {
	input  ItemInput
	linked bool
}

func (e *Engine) loadIngredients(ctx context.Context) (map[int64]string, map[int64][]string, error) {
	names := map[int64]string{}
	rows, err := e.pool.Query(ctx, `SELECT ingredient_id, name FROM inventory.ingredient WHERE is_active`)
	if err != nil {
		return nil, nil, fmt.Errorf("load ingredients: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, nil, err
		}
		names[id] = name
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	aliases := map[int64][]string{}
	arows, err := e.pool.Query(ctx, `SELECT ingredient_id, alias FROM inventory.ingredient_alias`)
	if err != nil {
		return nil, nil, fmt.Errorf("load aliases: %w", err)
	}
	defer arows.Close()
	for arows.Next() {
		var id int64
		var alias string
		if err := arows.Scan(&id, &alias); err != nil {
			return nil, nil, err
		}
		aliases[id] = append(aliases[id], alias)
	}
	return names, aliases, arows.Err()
}

func (e *Engine) loadItems(ctx context.Context) ([]itemRow, error) {
	// Category evidence comes from the FDC source row when the item was
	// materialized through activation; seed rows have neither and rely on
	// name tokens alone. Deprecated rows are excluded — a hidden row
	// should not accumulate review-queue noise.
	rows, err := e.pool.Query(ctx, `
		SELECT i.item_id, i.name, COALESCE(b.name, ''),
		       COALESCE(i.ingredients_statement, ''),
		       COALESCE((SELECT s.branded_category FROM inventory.item_source s
		                 WHERE s.item_id = i.item_id AND s.branded_category IS NOT NULL
		                 ORDER BY s.item_source_id LIMIT 1), ''),
		       i.ingredient_id IS NOT NULL
		FROM inventory.item i
		LEFT JOIN inventory.brand b ON b.brand_id = i.brand_id
		WHERE i.deprecated_at IS NULL`)
	if err != nil {
		return nil, fmt.Errorf("load items: %w", err)
	}
	defer rows.Close()
	var out []itemRow
	for rows.Next() {
		var r itemRow
		var name, brand, stmt, cat string
		var id int64
		if err := rows.Scan(&id, &name, &brand, &stmt, &cat, &r.linked); err != nil {
			return nil, err
		}
		r.input = ItemInput{ItemID: id, Name: name, BrandName: brand, Category: cat, Statement: stmt}
		out = append(out, r)
	}
	return out, rows.Err()
}

// applyLink writes the link with a double guard: the UPDATE itself
// requires ingredient_id IS NULL, so even a concurrent human edit can
// never be overwritten — the write simply no-ops.
func (e *Engine) applyLink(ctx context.Context, d Decision) error {
	tag, err := e.pool.Exec(ctx, `
		UPDATE inventory.item
		SET ingredient_id = $1, ingredient_link_source = 'auto_p5',
		    updated_by = $3, updated_at = now()
		WHERE item_id = $2 AND ingredient_id IS NULL`,
		d.IngredientID, d.ItemID, e.operator)
	if err != nil {
		return fmt.Errorf("apply link item %d: %w", d.ItemID, err)
	}
	if tag.RowsAffected() == 0 {
		// A human linked it while the pass ran — defer to the human.
		return nil
	}
	return nil
}

type reviewCandidate struct {
	IngredientID int64  `json:"ingredient_id"`
	Name         string `json:"name"`
}

func (e *Engine) queueReview(ctx context.Context, ingredients []IngredientInput, d Decision) error {
	names := map[int64]string{}
	for _, ing := range ingredients {
		names[ing.ID] = ing.Name
	}
	cands := []reviewCandidate{}
	for _, id := range d.Candidates {
		cands = append(cands, reviewCandidate{IngredientID: id, Name: names[id]})
	}
	payload, err := json.Marshal(cands)
	if err != nil {
		return err
	}
	_, err = e.pool.Exec(ctx, `
		INSERT INTO inventory.item_link_review (item_id, candidates, reason)
		VALUES ($1, $2, $3)
		ON CONFLICT (item_id) DO UPDATE
		SET candidates = EXCLUDED.candidates, reason = EXCLUDED.reason, created_at = now()`,
		d.ItemID, payload, d.Reason)
	return err
}

func (e *Engine) pruneReviewQueue(ctx context.Context, keep []int64) error {
	_, err := e.pool.Exec(ctx, `
		DELETE FROM inventory.item_link_review
		WHERE item_id <> ALL(COALESCE($1::bigint[], '{}'::bigint[]))
		   OR item_id IN (SELECT item_id FROM inventory.item WHERE ingredient_id IS NOT NULL)`,
		keep)
	return err
}

// deriveAllergenSuggestions parses every statement in the catalog and
// proposes allergen flags through the existing review queue. Dedup order:
//  1. item already carries the flag directly — nothing to propose
//  2. the linked ingredient already carries it — the union derivation
//     covers the item, a proposal would be noise
//  3. the partial unique index kills exact duplicate open proposals
func (e *Engine) deriveAllergenSuggestions(ctx context.Context, r *Report) error {
	rows, err := e.pool.Query(ctx, `
		SELECT item_id, ingredients_statement FROM inventory.item
		WHERE ingredients_statement IS NOT NULL AND ingredients_statement <> ''
		  AND deprecated_at IS NULL`)
	if err != nil {
		return fmt.Errorf("load statements: %w", err)
	}
	type stmtRow struct {
		id   int64
		stmt string
	}
	var stmts []stmtRow
	for rows.Next() {
		var s stmtRow
		if err := rows.Scan(&s.id, &s.stmt); err != nil {
			rows.Close()
			return err
		}
		stmts = append(stmts, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	// allergen name -> id, and item/ingredient coverage sets for dedup
	allergenIDs, err := e.loadAllergenIDs(ctx)
	if err != nil {
		return err
	}
	itemCovered, err := e.loadItemAllergenCoverage(ctx)
	if err != nil {
		return err
	}

	for _, s := range stmts {
		r.StatementsParsed++
		p := ParseStatement(s.stmt)
		hits := MatchAllergens(p)
		seen := map[string]bool{}
		for _, h := range hits {
			// contains outranks may_contain for the same allergen — the
			// (item, allergen) row is singular, so propose the stronger.
			if seen[h.Allergen] {
				continue
			}
			seen[h.Allergen] = true
			allergenID, ok := allergenIDs[h.Allergen]
			if !ok {
				continue
			}
			if itemCovered[s.id] != nil && itemCovered[s.id][allergenID] {
				continue
			}
			rationale := fmt.Sprintf("statement evidence: %s clause, term %q in: %s",
				h.Kind, h.Term, truncate(s.stmt, 300))
			tag, err := e.pool.Exec(ctx, `
				INSERT INTO inventory.allergen_suggestion
				    (target_kind, item_id, allergen_id, kind, rationale, status, source, created_by)
				VALUES ('item', $1, $2, $3, $4, 'pending', 'statement_p5', $5)
				ON CONFLICT DO NOTHING`,
				s.id, allergenID, h.Kind, rationale, e.operator)
			if err != nil {
				return fmt.Errorf("suggest allergen item %d: %w", s.id, err)
			}
			r.AllergenSuggestions += tag.RowsAffected()
		}
	}
	return nil
}

func (e *Engine) loadAllergenIDs(ctx context.Context) (map[string]int64, error) {
	rows, err := e.pool.Query(ctx, `SELECT allergen_id, name FROM inventory.allergen WHERE is_active`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[strings.ToLower(name)] = id
	}
	return out, rows.Err()
}

// loadItemAllergenCoverage returns item -> allergen ids already accounted
// for, either by a direct flag or through the linked ingredient's flags
// (the runtime union makes a duplicate proposal noise).
func (e *Engine) loadItemAllergenCoverage(ctx context.Context) (map[int64]map[int64]bool, error) {
	out := map[int64]map[int64]bool{}
	add := func(itemID, allergenID int64) {
		if out[itemID] == nil {
			out[itemID] = map[int64]bool{}
		}
		out[itemID][allergenID] = true
	}
	rows, err := e.pool.Query(ctx, `SELECT item_id, allergen_id FROM inventory.item_allergen`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var i, a int64
		if err := rows.Scan(&i, &a); err != nil {
			rows.Close()
			return nil, err
		}
		add(i, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = e.pool.Query(ctx, `
		SELECT i.item_id, ia.allergen_id
		FROM inventory.item i
		JOIN inventory.ingredient_allergen ia ON ia.ingredient_id = i.ingredient_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var i, a int64
		if err := rows.Scan(&i, &a); err != nil {
			return nil, err
		}
		add(i, a)
	}
	return out, rows.Err()
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
