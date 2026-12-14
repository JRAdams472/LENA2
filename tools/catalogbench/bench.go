package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/JRAdams472/LENA2/internal/inventory"
	"github.com/JRAdams472/LENA2/internal/ocrimport"
	"github.com/JRAdams472/LENA2/internal/testutil"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

// benchmark is the committed judgment-set definition.
type benchmark struct {
	Version      int          `json:"version"`
	SearchCases  []searchCase `json:"searchCases"`
	UPCCases     []upcCase    `json:"upcCases"`
	OCRCases     []ocrCase    `json:"ocrCases"`
	NoiseProbes  []string     `json:"noiseProbes"`
	AutoAccept   float64      `json:"autoAccept"`
	ReviewThresh float64      `json:"reviewThreshold"`
}

type searchCase struct {
	Query    string   `json:"query"`
	Relevant []string `json:"relevant"` // acceptable item names (exact match, case-insensitive)
	Note     string   `json:"note,omitempty"`
}

type upcCase struct {
	UPC    string `json:"upc"`
	Expect string `json:"expect"` // "hit" or "miss"
	Slice  string `json:"slice"`  // current-only, overlap, fdc-only, nonfood
	Note   string `json:"note,omitempty"`
}

type ocrCase struct {
	Line   string `json:"line"`
	Expect string `json:"expect"` // accepted, suggested, unmatched
	Note   string `json:"note,omitempty"`
}

// report is the machine-readable output.
type report struct {
	GeneratedAt   string             `json:"generatedAt"`
	DurationMs    int64              `json:"durationMs"`
	CatalogCounts catalogCounts      `json:"catalogCounts"`
	UPC           upcMetrics         `json:"upc"`
	Search        searchMetrics      `json:"search"`
	OCR           ocrMetrics         `json:"ocr"`
	Storage       storageMetrics     `json:"storage"`
	NoiseProbes   []noiseProbeResult `json:"noiseProbes"`
	Scale         *scaleLoadReport   `json:"scale,omitempty"`
	ExplainPlans  map[string]string  `json:"explainPlans,omitempty"`
}

type catalogCounts struct {
	Items       int64 `json:"items"`
	Brands      int64 `json:"brands"`
	Ingredients int64 `json:"ingredients"`
	Categories  int64 `json:"categories"`
	Nutrients   int64 `json:"nutrientRows"`
}

type upcMetrics struct {
	Total       int            `json:"total"`
	Hits        int            `json:"hits"`
	Misses      int            `json:"misses"`
	HitRate     float64        `json:"hitRate"`
	CorrectRate float64        `json:"correctExpectationRate"`
	BySlice     map[string]int `json:"hitsBySlice"`
	SliceTotals map[string]int `json:"totalsBySlice"`
	Failures    []string       `json:"failures,omitempty"`
}

type searchMetrics struct {
	Cases           int     `json:"cases"`
	MeanPrecision5  float64 `json:"meanPrecisionAt5"`
	MeanPrecision10 float64 `json:"meanPrecisionAt10"`
	MeanRecall5     float64 `json:"meanRecallAt5"`
	MeanRecall10    float64 `json:"meanRecallAt10"`
	MeanLatencyMs   float64 `json:"meanLatencyMs"`
	P95LatencyMs    float64 `json:"p95LatencyMs"`
	ZeroResultCases int     `json:"zeroResultCases"`
}

type ocrMetrics struct {
	Cases             int          `json:"cases"`
	Accepted          int          `json:"accepted"`
	Suggested         int          `json:"suggested"`
	Unmatched         int          `json:"unmatched"`
	ExpectationRate   float64      `json:"correctExpectationRate"`
	MeanLatencyMs     float64      `json:"meanLatencyMs"`
	P95LatencyMs      float64      `json:"p95LatencyMs"`
	SnapshotBuildMs   int64        `json:"snapshotBuildMs"`
	SnapshotHeapBytes uint64       `json:"snapshotHeapBytes"`
	SnapshotItems     int          `json:"snapshotItems"`
	MeanCandidates    float64      `json:"meanCandidatesPerLine"`
	MaxCandidates     int          `json:"maxCandidatesPerLine"`
	Failures          []ocrFailure `json:"failures,omitempty"`
}

type ocrFailure struct {
	Line    string `json:"line"`
	Expect  string `json:"expect"`
	Got     string `json:"got"`
	Matched string `json:"matched,omitempty"`
}

type storageMetrics struct {
	TableSizesBytes    map[string]int64 `json:"tableSizesBytes"`
	IndexSizesBytes    map[string]int64 `json:"indexSizesBytes"`
	TotalDatabaseBytes int64            `json:"totalDatabaseBytes"`
	DumpBytes          int64            `json:"pgDumpBytes"`
}

type noiseProbeResult struct {
	Query      string  `json:"query"`
	MatchCount int64   `json:"matchCount"`
	LatencyMs  float64 `json:"latencyMs"`
}

func loadBenchmark(path string) (*benchmark, error) {
	data, err := os.ReadFile(path) //nolint:gosec // G304: benchmark-definition path is the operator-supplied purpose of the tool flag.
	if err != nil {
		return nil, err
	}
	var b benchmark
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, err
	}
	if b.AutoAccept == 0 {
		b.AutoAccept = 0.92
	}
	if b.ReviewThresh == 0 {
		b.ReviewThresh = 0.75
	}
	return &b, nil
}

// benchDB wraps the pool with its container termination hook.
type benchDB struct {
	pool      *pgxpool.Pool
	terminate func() error
}

func startBenchDB(ctx context.Context) (*benchDB, error) {
	container, err := postgres.Run(ctx, "pgvector/pgvector:pg18",
		postgres.WithDatabase("lena"),
		postgres.WithUsername("lena"),
		postgres.WithPassword("change-me"),
		testcontainers.WithWaitStrategy(
			wait.ForAll(
				wait.ForLog("database system is ready to accept connections").WithOccurrence(2),
				wait.ForListeningPort("5432/tcp"),
			),
		),
	)
	if err != nil {
		return nil, fmt.Errorf("start postgres container: %w", err)
	}
	host, err := container.Host(ctx)
	if err != nil {
		return nil, err
	}
	port, err := container.MappedPort(ctx, "5432/tcp")
	if err != nil {
		return nil, err
	}
	dsn := fmt.Sprintf("postgres://lena:change-me@%s:%s/lena?sslmode=disable", host, port.Port())
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	return &benchDB{
		pool: pool,
		terminate: func() error {
			pool.Close()
			return container.Terminate(ctx)
		},
	}, nil
}

// migrateAndSeed applies migrations and seed scripts through the shared
// testutil runner, which handles the psql \copy meta-command in the UPC seed
// by converting it to a pgx CopyFrom — the same fidelity integration tests
// get.
func migrateAndSeed(ctx context.Context, pool *pgxpool.Pool) error {
	return testutil.RunMigrations(ctx, pool)
}

func runBenchmark(ctx context.Context, pool *pgxpool.Pool, b *benchmark) (*report, error) {
	r := &report{}
	if err := measureCounts(ctx, pool, r); err != nil {
		return nil, err
	}
	if err := measureUPC(ctx, pool, b, r); err != nil {
		return nil, err
	}
	if err := measureSearch(ctx, pool, b, r); err != nil {
		return nil, err
	}
	if err := measureOCR(ctx, pool, b, r); err != nil {
		return nil, err
	}
	if err := measureStorage(ctx, pool, r); err != nil {
		return nil, err
	}
	if err := measureExplainPlans(ctx, pool, b, r); err != nil {
		return nil, err
	}
	return r, nil
}

// measureExplainPlans captures EXPLAIN (ANALYZE, BUFFERS) output for the
// query shapes that carry the scaling risk, executed with the worst-case
// high-frequency probe terms from the judgment set. The plans are the
// production-safety evidence: index usage and bounded row counts at full
// catalog scale, not small-fixture optimism.
func measureExplainPlans(ctx context.Context, pool *pgxpool.Pool, b *benchmark, r *report) error {
	probe := "cheese"
	if len(b.NoiseProbes) > 0 {
		probe = b.NoiseProbes[0]
	}
	plans := map[string]string{
		"rankedSearch": fmt.Sprintf(`
EXPLAIN (ANALYZE, BUFFERS)
SELECT * FROM (
  SELECT DISTINCT ON (lower(name), brand_id) *
  FROM inventory.item
  WHERE (status = 'approved' OR submitted_by_user_id = 0)
    AND lower(name) LIKE '%%' || lower('%s') || '%%'
    AND item_id NOT IN (SELECT unnest(ARRAY[]::bigint[]))
  ORDER BY lower(name), brand_id,
    CASE
      WHEN lower(name) = lower('%[1]s') THEN 0
      WHEN lower(name) LIKE lower('%[1]s') || '%%' THEN 1
      WHEN lower(name) LIKE '%% ' || lower('%[1]s') || '%%' THEN 2
      ELSE 3
    END,
    similarity(lower(name), lower('%[1]s')) DESC,
    name, item_id
) dedup
ORDER BY
  CASE
    WHEN lower(name) = lower('%[1]s') THEN 0
    WHEN lower(name) LIKE lower('%[1]s') || '%%' THEN 1
    WHEN lower(name) LIKE '%% ' || lower('%[1]s') || '%%' THEN 2
    ELSE 3
  END,
  similarity(lower(name), lower('%[1]s')) DESC,
  name, item_id
LIMIT 10`, probe),
		"ocrCandidatePreselection": fmt.Sprintf(`
EXPLAIN (ANALYZE, BUFFERS)
SELECT item_id, name
FROM inventory.item
WHERE status = 'approved'
  AND lower(name) LIKE '%%' || lower('%s') || '%%'
ORDER BY similarity(lower(name), lower('%[1]s')) DESC, length(name), name
LIMIT 200`, probe),
		"exactBarcodeLookup": `
EXPLAIN (ANALYZE, BUFFERS)
SELECT item_id, name FROM inventory.item WHERE (upc12 = '0030000473208' OR upc14 = '0030000473208') LIMIT 5`,
	}
	r.ExplainPlans = map[string]string{}
	for name, q := range plans {
		rows, err := pool.Query(ctx, q)
		if err != nil {
			return fmt.Errorf("explain %s: %w", name, err)
		}
		var lines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				rows.Close()
				return err
			}
			lines = append(lines, line)
		}
		rows.Close()
		r.ExplainPlans[name] = strings.Join(lines, "\n")
	}
	return nil
}

func measureCounts(ctx context.Context, pool *pgxpool.Pool, r *report) error {
	queries := []struct {
		sql  string
		dest *int64
	}{
		{"SELECT count(*) FROM inventory.item", &r.CatalogCounts.Items},
		{"SELECT count(*) FROM inventory.brand", &r.CatalogCounts.Brands},
		{"SELECT count(*) FROM inventory.ingredient", &r.CatalogCounts.Ingredients},
		{"SELECT count(*) FROM inventory.category", &r.CatalogCounts.Categories},
		{"SELECT count(*) FROM inventory.food_nutrient", &r.CatalogCounts.Nutrients},
	}
	for _, q := range queries {
		if err := pool.QueryRow(ctx, q.sql).Scan(q.dest); err != nil {
			return fmt.Errorf("count: %w", err)
		}
	}
	return nil
}

func measureUPC(ctx context.Context, pool *pgxpool.Pool, b *benchmark, r *report) error {
	m := upcMetrics{BySlice: map[string]int{}, SliceTotals: map[string]int{}}
	correct := 0
	for _, c := range b.UPCCases {
		var itemID int64
		err := pool.QueryRow(ctx,
			"SELECT item_id FROM inventory.item WHERE upc12 = $1 OR upc14 = $1", c.UPC).Scan(&itemID)
		hit := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("upc lookup: %w", err)
		}
		m.Total++
		m.SliceTotals[c.Slice]++
		if hit {
			m.Hits++
			m.BySlice[c.Slice]++
		} else {
			m.Misses++
		}
		wantHit := c.Expect == "hit"
		if hit == wantHit {
			correct++
		} else {
			m.Failures = append(m.Failures, fmt.Sprintf("%s (%s): expected %s, hit=%v", c.UPC, c.Slice, c.Expect, hit))
		}
	}
	if m.Total > 0 {
		m.HitRate = float64(m.Hits) / float64(m.Total)
		m.CorrectRate = float64(correct) / float64(m.Total)
	}
	r.UPC = m
	return nil
}

func measureSearch(ctx context.Context, pool *pgxpool.Pool, b *benchmark, r *report) error {
	svc := inventory.NewService(pool)
	m := searchMetrics{}
	var latencies []float64
	for _, c := range b.SearchCases {
		start := time.Now()
		items, err := svc.SearchItems(ctx, 0, c.Query, nil, inventory.RankParams{}, "", false, false, 10, 0)
		lat := float64(time.Since(start).Microseconds()) / 1000
		if err != nil {
			return fmt.Errorf("search %q: %w", c.Query, err)
		}
		latencies = append(latencies, lat)
		m.Cases++
		if len(items) == 0 {
			m.ZeroResultCases++
			continue
		}
		relevant := map[string]bool{}
		for _, name := range c.Relevant {
			relevant[strings.ToLower(name)] = true
		}
		var hits5, hits10 int
		for i, it := range items {
			if relevant[strings.ToLower(it.Name)] {
				if i < 5 {
					hits5++
				}
				hits10++
			}
		}
		n5 := min(len(items), 5)
		n10 := min(len(items), 10)
		m.MeanPrecision5 += float64(hits5) / float64(n5)
		m.MeanPrecision10 += float64(hits10) / float64(n10)
		if len(c.Relevant) > 0 {
			m.MeanRecall5 += float64(hits5) / float64(len(c.Relevant))
			m.MeanRecall10 += float64(hits10) / float64(len(c.Relevant))
		}
	}
	if m.Cases > 0 {
		m.MeanPrecision5 /= float64(m.Cases)
		m.MeanPrecision10 /= float64(m.Cases)
		m.MeanRecall5 /= float64(m.Cases)
		m.MeanRecall10 /= float64(m.Cases)
		m.MeanLatencyMs = mean(latencies)
		m.P95LatencyMs = percentile(latencies, 0.95)
	}
	r.Search = m

	// Noise probes: how many rows match broad terms, and how long the
	// remainder query takes — the scaling hazard the program exists to fix.
	for _, q := range b.NoiseProbes {
		start := time.Now()
		var count int64
		if err := pool.QueryRow(ctx,
			"SELECT count(*) FROM inventory.item WHERE lower(name) LIKE '%' || lower($1) || '%'", q).Scan(&count); err != nil {
			return fmt.Errorf("noise probe: %w", err)
		}
		r.NoiseProbes = append(r.NoiseProbes, noiseProbeResult{
			Query:      q,
			MatchCount: count,
			LatencyMs:  float64(time.Since(start).Microseconds()) / 1000,
		})
	}
	return nil
}

// simple adapters for the OCR static catalog.
type benchItem struct {
	id   int64
	name string
}

func (i benchItem) ID() string   { return fmt.Sprint(i.id) }
func (i benchItem) Name() string { return i.name }

type benchUnit struct {
	id         int64
	name, abbr string
}

func (u benchUnit) ID() string           { return fmt.Sprint(u.id) }
func (u benchUnit) Name() string         { return u.name }
func (u benchUnit) Abbreviation() string { return u.abbr }

// measureOCR exercises the bounded production matching path (LEN-198): the
// snapshot carries only units/ingredients, and item candidates are
// preselected database-side per line — mirroring recipeimport's
// mapDraftItemBounded. Latency, memory, and candidate counts are the proof
// that cost is bounded per line regardless of catalog size.
func measureOCR(ctx context.Context, pool *pgxpool.Pool, b *benchmark, r *report) error {
	// Memory baseline before snapshot construction.
	var memBefore runtime.MemStats
	runtime.ReadMemStats(&memBefore)

	buildStart := time.Now()
	cat := &ocrimport.StaticCatalog{}
	ingRows, err := pool.Query(ctx, "SELECT ingredient_id, name FROM inventory.ingredient")
	if err != nil {
		return fmt.Errorf("load ingredients: %w", err)
	}
	for ingRows.Next() {
		var ig benchItem
		if err := ingRows.Scan(&ig.id, &ig.name); err != nil {
			ingRows.Close()
			return err
		}
		cat.IngredientsField = append(cat.IngredientsField, ig)
	}
	ingRows.Close()
	unitRows, err := pool.Query(ctx, "SELECT unit_id, name, coalesce(abbreviation, '') FROM inventory.unit")
	if err != nil {
		return fmt.Errorf("load units: %w", err)
	}
	for unitRows.Next() {
		var u benchUnit
		if err := unitRows.Scan(&u.id, &u.name, &u.abbr); err != nil {
			unitRows.Close()
			return err
		}
		cat.UnitsField = append(cat.UnitsField, u)
	}
	unitRows.Close()

	snap := ocrimport.NewCatalogSnapshot(cat)
	buildMs := time.Since(buildStart).Milliseconds()
	var memAfter runtime.MemStats
	runtime.ReadMemStats(&memAfter)

	m := ocrMetrics{
		SnapshotBuildMs:   buildMs,
		SnapshotHeapBytes: memAfter.HeapAlloc - memBefore.HeapAlloc,
		SnapshotItems:     len(cat.ItemsField),
	}
	svc := inventory.NewService(pool)
	var latencies []float64
	correct := 0
	for _, c := range b.OCRCases {
		start := time.Now()
		res, ncand, err := matchLineBounded(ctx, svc, snap, c.Line, b.AutoAccept, b.ReviewThresh)
		if err != nil {
			return fmt.Errorf("ocr line %q: %w", c.Line, err)
		}
		latencies = append(latencies, float64(time.Since(start).Microseconds())/1000)
		m.MeanCandidates += float64(ncand)
		if ncand > m.MaxCandidates {
			m.MaxCandidates = ncand
		}
		m.Cases++
		switch res.Status {
		case "accepted":
			m.Accepted++
		case "suggested":
			m.Suggested++
		default:
			m.Unmatched++
		}
		if expectationMet(res.Status, c.Expect) {
			correct++
		} else {
			m.Failures = append(m.Failures, ocrFailure{
				Line:    c.Line,
				Expect:  c.Expect,
				Got:     res.Status,
				Matched: res.ItemName,
			})
		}
	}
	if m.Cases > 0 {
		m.ExpectationRate = float64(correct) / float64(m.Cases)
		m.MeanLatencyMs = mean(latencies)
		m.P95LatencyMs = percentile(latencies, 0.95)
		m.MeanCandidates /= float64(m.Cases)
	}
	r.OCR = m
	return nil
}

// benchCandidateCap mirrors the production cap in recipeimport.
const benchCandidateCap = 200

// matchLineBounded replicates recipeimport's bounded per-line matching flow
// (LEN-198): exact item lookup, exact generic-ingredient lookup, then
// trigram-preselected candidates scored with the original similarity logic.
// Returns the match result and the number of item candidates scored — the
// boundedness evidence.
func matchLineBounded(ctx context.Context, svc *inventory.Service, snap *ocrimport.CatalogSnapshot, line string, autoAccept, reviewThresh float64) (ocrimport.MatchResult, int, error) {
	matchText := ocrimport.MatchTextForRaw(line)
	query := ocrimport.NormalizeName(matchText)
	if query == "" {
		return ocrimport.MatchResult{Status: "unmatched", Notes: "empty ingredient"}, 0, nil
	}

	// Ingredient-exact deliberately outranks item-exact, mirroring
	// recipeimport (LEN-198): a recipe line means the generic food.
	if ing, ok := snap.ExactIngredient(query); ok {
		return ocrimport.MatchResult{
			ItemName:    ing.Name(),
			Confidence:  1.0,
			Status:      "suggested",
			Notes:       "matched generic ingredient",
			Suggestions: []ocrimport.Suggestion{{ID: ing.ID(), Name: ing.Name(), Kind: "ingredient", Score: 1.0}},
		}, 0, nil
	}

	if exact, err := svc.ExactItemsByName(ctx, matchText); err == nil && len(exact) > 0 {
		return ocrimport.MatchResult{
			ItemID:     fmt.Sprint(exact[0].ItemID),
			ItemKind:   "item",
			ItemName:   exact[0].Name,
			Confidence: 1.0,
			Status:     "accepted",
		}, 1, nil
	}

	words := rankedContentWordsBench(snap, matchText)
	var cands []inventory.ItemCandidate
	for _, w := range words {
		if len(cands) > 0 {
			break
		}
		found, err := svc.SelectItemCandidates(ctx, w, matchText, benchCandidateCap)
		if err != nil {
			return ocrimport.MatchResult{}, 0, fmt.Errorf("select candidates: %w", err)
		}
		cands = found
	}
	items := make([]ocrimport.CatalogItem, 0, len(cands))
	for _, cd := range cands {
		items = append(items, benchItem{id: cd.ItemID, name: cd.Name})
	}
	return snap.ScoreItemCandidates(matchText, items, snap.Ingredients, autoAccept, reviewThresh), len(items), nil
}

// rankedContentWordsBench mirrors recipeimport.rankedContentWords.
func rankedContentWordsBench(snap *ocrimport.CatalogSnapshot, matchText string) []string {
	words := make([]string, 0, 8)
	for w := range snap.ContentWords(matchText) {
		words = append(words, w)
	}
	sort.Slice(words, func(i, j int) bool {
		if len(words[i]) != len(words[j]) {
			return len(words[i]) > len(words[j])
		}
		return words[i] < words[j]
	})
	if len(words) > 3 {
		words = words[:3]
	}
	return words
}

func measureStorage(ctx context.Context, pool *pgxpool.Pool, r *report) error {
	m := storageMetrics{
		TableSizesBytes: map[string]int64{},
		IndexSizesBytes: map[string]int64{},
	}
	rows, err := pool.Query(ctx, `
		SELECT n.nspname || '.' || relname, pg_total_relation_size(c.oid), pg_indexes_size(c.oid)
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind = 'r' AND n.nspname NOT IN ('pg_catalog', 'information_schema')
		ORDER BY 2 DESC`)
	if err != nil {
		return fmt.Errorf("table sizes: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var total, indexes int64
		if err := rows.Scan(&name, &total, &indexes); err != nil {
			return err
		}
		m.TableSizesBytes[name] = total
		m.IndexSizesBytes[name] = indexes
	}
	if err := pool.QueryRow(ctx, "SELECT pg_database_size('lena')").Scan(&m.TotalDatabaseBytes); err != nil {
		return err
	}
	// pg_dump size approximation: sum of row content via COPY is expensive;
	// use pg_database_size as the storage floor and note that compressed
	// backup size in production is measured separately. Here we measure the
	// database size directly as the backup-size proxy.
	m.DumpBytes = m.TotalDatabaseBytes
	r.Storage = m
	return nil
}

// expectationMet reports whether a status satisfies an expectation. The
// expectation may be a single status or pipe-separated alternatives
// ("accepted|suggested") for cases where either resolution is correct — for
// example when both a generic ingredient and an exact-named staple product
// exist in the catalog.
func expectationMet(got, expect string) bool {
	for _, alt := range strings.Split(expect, "|") {
		if strings.TrimSpace(alt) == got {
			return true
		}
	}
	return false
}

func mean(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	var sum float64
	for _, x := range xs {
		sum += x
	}
	return sum / float64(len(xs))
}

func percentile(xs []float64, p float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	sorted := append([]float64{}, xs...)
	sort.Float64s(sorted)
	idx := int(float64(len(sorted))*p + 0.5)
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func renderReport(r *report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Catalog benchmark report\n\n- generated %s in %.1fs\n\n", r.GeneratedAt, float64(r.DurationMs)/1000)
	fmt.Fprintf(&b, "## Catalog shape\n\n- items: %d\n- brands: %d\n- ingredients: %d\n- categories: %d\n- nutrient rows: %d\n\n",
		r.CatalogCounts.Items, r.CatalogCounts.Brands, r.CatalogCounts.Ingredients, r.CatalogCounts.Categories, r.CatalogCounts.Nutrients)
	fmt.Fprintf(&b, "## UPC lookup\n\n- cases: %d, hits: %d (%.0f%%), expectation-correct: %.0f%%\n\n",
		r.UPC.Total, r.UPC.Hits, r.UPC.HitRate*100, r.UPC.CorrectRate*100)
	for slice, total := range r.UPC.SliceTotals {
		fmt.Fprintf(&b, "- slice `%s`: %d/%d hits\n", slice, r.UPC.BySlice[slice], total)
	}
	fmt.Fprintf(&b, "\n## Item search\n\n- cases: %d\n- precision@5: %.2f, precision@10: %.2f\n- recall@5: %.2f, recall@10: %.2f\n- latency mean/p95: %.1f/%.1f ms\n- zero-result cases: %d\n\n",
		r.Search.Cases, r.Search.MeanPrecision5, r.Search.MeanPrecision10, r.Search.MeanRecall5, r.Search.MeanRecall10, r.Search.MeanLatencyMs, r.Search.P95LatencyMs, r.Search.ZeroResultCases)
	fmt.Fprintf(&b, "## OCR/recipe matching\n\n- cases: %d\n- accepted: %d, suggested: %d, unmatched: %d\n- expectation-correct: %.0f%%\n- latency mean/p95: %.2f/%.2f ms\n- snapshot build: %d ms, heap growth: %.1f MiB, items: %d\n\n",
		r.OCR.Cases, r.OCR.Accepted, r.OCR.Suggested, r.OCR.Unmatched, r.OCR.ExpectationRate*100, r.OCR.MeanLatencyMs, r.OCR.P95LatencyMs, r.OCR.SnapshotBuildMs, float64(r.OCR.SnapshotHeapBytes)/(1<<20), r.OCR.SnapshotItems)
	if len(r.OCR.Failures) > 0 {
		fmt.Fprintf(&b, "### OCR expectation failures\n\n")
		for _, f := range r.OCR.Failures {
			fmt.Fprintf(&b, "- `%s`: expected %s, got %s (matched %q)\n", f.Line, f.Expect, f.Got, f.Matched)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "## Storage\n\n- database total: %.1f MiB\n\n", float64(r.Storage.TotalDatabaseBytes)/(1<<20))
	type ts struct {
		name string
		size int64
	}
	var sizes []ts
	for n, s := range r.Storage.TableSizesBytes {
		sizes = append(sizes, ts{n, s})
	}
	sort.Slice(sizes, func(i, j int) bool { return sizes[i].size > sizes[j].size })
	fmt.Fprintf(&b, "### Largest tables\n\n")
	for i, t := range sizes {
		if i >= 10 {
			break
		}
		fmt.Fprintf(&b, "- `%s`: %.1f MiB\n", t.name, float64(t.size)/(1<<20))
	}
	fmt.Fprintf(&b, "\n## Noise probes (broad-term match counts)\n\n")
	for _, p := range r.NoiseProbes {
		fmt.Fprintf(&b, "- `%s`: %d rows match, count query %.1f ms\n", p.Query, p.MatchCount, p.LatencyMs)
	}
	return b.String()
}
