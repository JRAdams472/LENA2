// Command fdclinkrehearse is the P5 measurement harness. Against a
// database carrying the full seed catalog it runs the linking pass and
// produces the megaplan's required evidence:
//
//   - precision against the hand-labeled sample (labels.go) — the share
//     of auto-links that are CORRECT, and the false-link list when any
//   - linked-coverage: how much of the catalog gains an ingredient link,
//     by rule, with the review-queue/no-link split
//   - the curation artifact: every review-queue row with its candidates,
//     exported for human curation (docs/item-link-curation.json)
//
// Usage:
//
//	go run ./tools/fdclinkrehearse -dsn postgres://... -out outdir
//	go run ./tools/fdclinkrehearse -dsn postgres://... -sample-out sample.json   (labeling aid)
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/JRAdams472/LENA2/internal/app/fdclink"
)

type sampleRow struct {
	ItemID   int64  `json:"item_id"`
	Name     string `json:"name"`
	Brand    string `json:"brand"`
	Category string `json:"category"`
}

type precisionRow struct {
	ItemName         string `json:"item_name"`
	Expected         string `json:"expected_ingredient"` // "" means should-not-link
	Actual           string `json:"actual_ingredient"`   // "" means unlinked
	Verdict          string `json:"verdict"`             // correct | wrong_link | missed | correct_unlinked | not_in_catalog
	LinkedIngredient string `json:"-"`
}

type rehearsalReport struct {
	Linking          *fdclink.Report `json:"linking"`
	LinkingSecondRun *fdclink.Report `json:"linking_second_run"`
	Coverage         coverageBlock   `json:"coverage"`
	Precision        precisionBlock  `json:"precision"`
	GeneratedAt      time.Time       `json:"generated_at"`
}

type coverageBlock struct {
	ItemsTotal        int64            `json:"items_total"`
	LinkedBefore      int64            `json:"linked_before"`
	LinkedAfter       int64            `json:"linked_after"`
	LinkedPctAfter    float64          `json:"linked_pct_after"`
	AutoLinkedPct     float64          `json:"auto_linked_pct_of_unlinked"`
	ReviewQueueSize   int64            `json:"review_queue_size"`
	ByFoodishCategory map[string]int64 `json:"linked_by_category_top"`
}

type precisionBlock struct {
	SampleSize      int            `json:"sample_size"`
	LinkedInSample  int            `json:"linked_in_sample"`
	Correct         int            `json:"correct"`
	WrongLink       int            `json:"wrong_link"`
	Missed          int            `json:"missed"`
	CorrectUnlinked int            `json:"correct_unlinked"`
	Precision       float64        `json:"precision"` // correct / linked_in_sample
	Recall          float64        `json:"recall"`    // correct / should_link
	Rows            []precisionRow `json:"rows"`
}

func main() {
	dsn := flag.String("dsn", os.Getenv("LENA_DSN"), "postgres DSN")
	out := flag.String("out", "", "output directory for report + curation artifact")
	sampleOut := flag.String("sample-out", "", "dump a stratified sample of catalog items for labeling and exit")
	sampleSize := flag.Int("sample-size", 120, "stratified sample size for -sample-out")
	flag.Parse()
	if *dsn == "" {
		fmt.Fprintln(os.Stderr, "error: -dsn or LENA_DSN required")
		os.Exit(2)
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, *dsn)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: connect: %v\n", err)
		os.Exit(1)
	}
	defer pool.Close()

	if *sampleOut != "" {
		if err := dumpSample(ctx, pool, *sampleOut, *sampleSize); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1) //nolint:gocritic // operator CLI: process exit is the close
		}
		fmt.Printf("sample written to %s\n", *sampleOut)
		return
	}
	if *out == "" {
		fmt.Fprintln(os.Stderr, "error: -out is required for a measurement run")
		os.Exit(2)
	}

	rep := &rehearsalReport{GeneratedAt: time.Now()}

	rep.Coverage.LinkedBefore = scalarInt(ctx, pool,
		`SELECT count(*) FROM inventory.item WHERE ingredient_id IS NOT NULL AND deprecated_at IS NULL`)
	rep.Coverage.ItemsTotal = scalarInt(ctx, pool,
		`SELECT count(*) FROM inventory.item WHERE deprecated_at IS NULL`)

	eng := fdclink.NewEngine(pool, "fdclinkrehearse")
	rep.Linking, err = eng.LinkItems(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: linking pass: %v\n", err)
		os.Exit(1)
	}
	// Idempotency evidence: the second run must auto-link zero new rows.
	rep.LinkingSecondRun, err = eng.LinkItems(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: second pass: %v\n", err)
		os.Exit(1)
	}

	rep.Coverage.LinkedAfter = scalarInt(ctx, pool,
		`SELECT count(*) FROM inventory.item WHERE ingredient_id IS NOT NULL AND deprecated_at IS NULL`)
	rep.Coverage.ReviewQueueSize = scalarInt(ctx, pool,
		`SELECT count(*) FROM inventory.item_link_review`)
	if rep.Coverage.ItemsTotal > 0 {
		rep.Coverage.LinkedPctAfter = float64(rep.Coverage.LinkedAfter) / float64(rep.Coverage.ItemsTotal)
	}
	if denominator := rep.Coverage.ItemsTotal - rep.Coverage.LinkedBefore; denominator > 0 {
		rep.Coverage.AutoLinkedPct = float64(rep.Linking.AutoLinked) / float64(denominator)
	}
	rep.Coverage.ByFoodishCategory = categoryCoverage(ctx, pool)

	rep.Precision = evaluatePrecision(ctx, pool)

	if err := os.MkdirAll(*out, 0o750); err != nil {
		fmt.Fprintf(os.Stderr, "error: mkdir: %v\n", err)
		os.Exit(1)
	}
	writeJSON(filepath.Join(*out, "link-rehearsal-report.json"), rep)
	exportCurationArtifact(ctx, pool, filepath.Join(*out, "item-link-curation.json"))

	fmt.Printf("items=%d linked_before=%d linked_after=%d auto=%d review=%d\n",
		rep.Coverage.ItemsTotal, rep.Coverage.LinkedBefore, rep.Coverage.LinkedAfter,
		rep.Linking.AutoLinked, rep.Coverage.ReviewQueueSize)
	fmt.Printf("precision=%.3f recall=%.3f (correct=%d wrong=%d missed=%d)\n",
		rep.Precision.Precision, rep.Precision.Recall,
		rep.Precision.Correct, rep.Precision.WrongLink, rep.Precision.Missed)
	fmt.Printf("idempotency: second-run auto links = %d\n", rep.LinkingSecondRun.AutoLinked)
}

func scalarInt(ctx context.Context, pool *pgxpool.Pool, q string) int64 {
	var n int64
	if err := pool.QueryRow(ctx, q).Scan(&n); err != nil {
		return 0
	}
	return n
}

func writeJSON(path string, v any) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: marshal: %v\n", err)
		return
	}
	if err := os.WriteFile(path, data, 0o600); err != nil { //nolint:gosec // operator-controlled output path
		fmt.Fprintf(os.Stderr, "error: write %s: %v\n", path, err)
	}
}

func categoryCoverage(ctx context.Context, pool *pgxpool.Pool) map[string]int64 {
	rows, err := pool.Query(ctx, `
		SELECT c.name, count(*) FILTER (WHERE i.ingredient_id IS NOT NULL) AS linked
		FROM inventory.item i JOIN inventory.category c ON c.category_id = i.category_id
		WHERE i.deprecated_at IS NULL
		GROUP BY c.name ORDER BY linked DESC LIMIT 15`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var name string
		var n int64
		if rows.Scan(&name, &n) == nil {
			out[name] = n
		}
	}
	return out
}

// evaluatePrecision scores the live links against the hand-labeled
// sample. Labels are exact item names; the join is case-insensitive on
// the normalized name so seed quirks don't invalidate rows.
func evaluatePrecision(ctx context.Context, pool *pgxpool.Pool) precisionBlock {
	pb := precisionBlock{Rows: []precisionRow{}}
	for itemName, expected := range handLabels {
		row := precisionRow{ItemName: itemName, Expected: expected}
		var actual *string
		err := pool.QueryRow(ctx, `
			SELECT ing.name FROM inventory.item i
			JOIN inventory.ingredient ing ON ing.ingredient_id = i.ingredient_id
			WHERE lower(i.name) = lower($1) AND i.deprecated_at IS NULL
			LIMIT 1`, itemName).Scan(&actual)
		if err != nil {
			// either the item doesn't exist in this catalog or it is
			// unlinked — distinguish.
			var exists bool
			_ = pool.QueryRow(ctx,
				`SELECT EXISTS(SELECT 1 FROM inventory.item WHERE lower(name) = lower($1) AND deprecated_at IS NULL)`,
				itemName).Scan(&exists)
			if !exists {
				row.Verdict = "not_in_catalog"
				pb.Rows = append(pb.Rows, row)
				continue
			}
		}
		if actual != nil {
			row.Actual = *actual
		}
		pb.SampleSize++
		switch {
		case row.Actual != "" && expected != "" && strings.EqualFold(row.Actual, expected):
			row.Verdict = "correct"
			pb.Correct++
			pb.LinkedInSample++
		case row.Actual != "" && !strings.EqualFold(row.Actual, expected):
			row.Verdict = "wrong_link"
			pb.WrongLink++
			pb.LinkedInSample++
		case row.Actual != "" && expected == "":
			row.Verdict = "wrong_link"
			pb.WrongLink++
			pb.LinkedInSample++
		case row.Actual == "" && expected != "":
			row.Verdict = "missed"
			pb.Missed++
		default:
			row.Verdict = "correct_unlinked"
			pb.CorrectUnlinked++
		}
		pb.Rows = append(pb.Rows, row)
	}
	if pb.LinkedInSample > 0 {
		pb.Precision = float64(pb.Correct) / float64(pb.LinkedInSample)
	}
	shouldLink := pb.Correct + pb.Missed
	if shouldLink > 0 {
		pb.Recall = float64(pb.Correct) / float64(shouldLink)
	}
	sort.Slice(pb.Rows, func(i, j int) bool { return pb.Rows[i].ItemName < pb.Rows[j].ItemName })
	return pb
}

// exportCurationArtifact writes the review queue as the reviewed-curation
// artifact the megaplan requires — every undecided row with candidates
// and reasons, for human resolution.
func exportCurationArtifact(ctx context.Context, pool *pgxpool.Pool, path string) {
	rows, err := pool.Query(ctx, `
		SELECT r.item_id, i.name, COALESCE(b.name, ''), r.reason, r.candidates
		FROM inventory.item_link_review r
		JOIN inventory.item i ON i.item_id = r.item_id
		LEFT JOIN inventory.brand b ON b.brand_id = i.brand_id
		ORDER BY r.reason, i.name`)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: curation query: %v\n", err)
		return
	}
	defer rows.Close()
	type entry struct {
		ItemID     int64           `json:"item_id"`
		Name       string          `json:"name"`
		Brand      string          `json:"brand"`
		Reason     string          `json:"reason"`
		Candidates json.RawMessage `json:"candidates"`
	}
	entries := []entry{}
	for rows.Next() {
		var e entry
		if err := rows.Scan(&e.ItemID, &e.Name, &e.Brand, &e.Reason, &e.Candidates); err == nil {
			entries = append(entries, e)
		}
	}
	writeJSON(path, map[string]any{
		"generated_at": time.Now(),
		"rows":         entries,
		"count":        len(entries),
	})
}

// dumpSample extracts a stratified sample for hand-labeling: rows whose
// names mention common staple tokens (the linkable population) plus a
// control slice of obvious non-food rows.
func dumpSample(ctx context.Context, pool *pgxpool.Pool, path string, size int) error {
	rows, err := pool.Query(ctx, `
		WITH staple AS (
			SELECT i.item_id, i.name, COALESCE(b.name, '') AS brand, '' AS category
			FROM inventory.item i LEFT JOIN inventory.brand b ON b.brand_id = i.brand_id
			WHERE i.deprecated_at IS NULL AND i.name ~* '\m(milk|eggs?|butter|cheese|rice|flour|sugar|honey|oil|chicken|beef|pasta|bread|tomato|potato|onion|garlic|salt|pepper|yogurt|cream|oats|corn|beans?|tuna|salmon|peanut|almond|vanilla|chocolate|cinnamon|vinegar)\M'
			ORDER BY i.item_id
		), control AS (
			SELECT i.item_id, i.name, COALESCE(b.name, '') AS brand, '' AS category
			FROM inventory.item i LEFT JOIN inventory.brand b ON b.brand_id = i.brand_id
			WHERE i.deprecated_at IS NULL AND i.name !~* '\m(milk|eggs?|butter|cheese|rice|flour|sugar|honey|oil|chicken|beef|pasta|bread|tomato|potato|onion|garlic|salt|pepper|yogurt|cream|oats|corn|beans?|tuna|salmon|peanut|almond|vanilla|chocolate|cinnamon|vinegar)\M'
			ORDER BY i.item_id
		)
		(SELECT * FROM staple ORDER BY item_id LIMIT $1)
		UNION ALL
		(SELECT * FROM control ORDER BY item_id LIMIT $2)`, size*3/4, size/4)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []sampleRow{}
	for rows.Next() {
		var r sampleRow
		if err := rows.Scan(&r.ItemID, &r.Name, &r.Brand, &r.Category); err != nil {
			return err
		}
		out = append(out, r)
	}
	writeJSON(path, out)
	return rows.Err()
}
