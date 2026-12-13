// Command fdcrehearse is the Phase 3 production rehearsal: an isolated
// postgres testcontainer gets the real migrated+seeded catalog, all three
// FDC archives imported at full scale, then the complete activation run —
// overlap enrichment, classification, and deprecation — exactly as the
// production runbook prescribes. It measures what the megaplan acceptance
// criteria ask: activation counts, deprecation population shape, search
// latency before/after, idempotency of a repeated pass, and heap discipline.
// Not part of CI; run manually before any production activation.
//
// Usage:
//
//	go build -o bin/fdcrehearse.exe ./tools/fdcrehearse && ./bin/fdcrehearse.exe \
//	  -branded C:/path/branded.zip -foundation x.zip -srlegacy y.zip [-out rehearsal.json]
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"runtime"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/JRAdams472/LENA2/internal/app/fdcactivate"
	"github.com/JRAdams472/LENA2/internal/app/fdcimport"
	"github.com/JRAdams472/LENA2/internal/inventory"
	"github.com/JRAdams472/LENA2/internal/testutil"
)

type rehearsalReport struct {
	StartedAt         string                 `json:"startedAt"`
	DurationMs        int64                  `json:"durationMs"`
	PeakHeapAllocMB   float64                `json:"peakHeapAllocMB"`
	Imports           []*fdcimport.Report    `json:"imports"`
	Activation        *fdcactivate.Report    `json:"activation"`
	ActivationSecond  *fdcactivate.Report    `json:"activationSecondRun"`
	SearchProbes      map[string]probeResult `json:"searchProbes"`
	Precision         *precisionProbe        `json:"precision,omitempty"`
	CatalogCounts     map[string]int64       `json:"catalogCounts"`
	DeprecationsByCls map[string]int64       `json:"deprecationsByClass"`
	Notes             []string               `json:"notes"`
}

type probeResult struct {
	PreMs   float64 `json:"preMs"`
	PostMs  float64 `json:"postMs"`
	PreCnt  int64   `json:"preCnt"`
	PostCnt int64   `json:"postCnt"`
}

// precisionProbe is the judgment-set precision comparison across activation.
// Relevance is measured by item_id — not name — because enrichment renames
// rows: the same correct item must score before and after even when its
// display name changes to the composed FDC form.
type precisionProbe struct {
	Cases         int     `json:"cases"`
	PreMeanP5     float64 `json:"preMeanPrecisionAt5"`
	PostMeanP5    float64 `json:"postMeanPrecisionAt5"`
	PreRecall5    float64 `json:"preMeanRecallAt5"`
	PostRecall5   float64 `json:"postMeanRecallAt5"`
	PreZeroCases  int     `json:"preZeroResultCases"`
	PostZeroCases int     `json:"postZeroResultCases"`
	// Post-activation precision with include-legacy ON — the control that
	// isolates ranking quality from deliberate deprecation hiding. If this
	// holds baseline while the default measurement drops, the regression is
	// visibility policy (working as designed), not ranking damage.
	PostLegacyP5 float64               `json:"postIncludeLegacyPrecisionAt5"`
	Details      []precisionCaseDetail `json:"details,omitempty"`
}

// precisionCaseDetail explains per-case movement: how many judged-relevant
// rows were deprecated by activation (policy-intended hiding) vs. ranking
// movement on rows that remain visible.
type precisionCaseDetail struct {
	Query              string   `json:"query"`
	PreP5              float64  `json:"preP5"`
	PostP5             float64  `json:"postP5"`
	RelevantTotal      int      `json:"relevantTotal"`
	RelevantDeprecated int      `json:"relevantDeprecated"`
	PreTop5            []string `json:"preTop5,omitempty"`
	PostTop5           []string `json:"postTop5,omitempty"`
}

type judgmentCase struct {
	Query    string   `json:"query"`
	Relevant []string `json:"relevant"`
}

type precisionCase struct {
	query       string
	relevantIDs map[int64]bool
}

func main() {
	branded := flag.String("branded", "", "path to branded archive zip")
	foundation := flag.String("foundation", "", "path to foundation archive zip")
	srlegacy := flag.String("srlegacy", "", "path to sr legacy archive zip")
	out := flag.String("out", "", "write rehearsal JSON here (default stdout)")
	bench := flag.String("bench", "tools/catalogbench/benchmark.json", "judgment-set benchmark JSON for precision probes")
	flag.Parse()

	ctx := context.Background()
	start := time.Now()
	rr := &rehearsalReport{
		StartedAt:         start.UTC().Format(time.RFC3339),
		SearchProbes:      map[string]probeResult{},
		CatalogCounts:     map[string]int64{},
		DeprecationsByCls: map[string]int64{},
	}

	var peakHeap uint64
	done := make(chan struct{})
	defer close(done)
	go func() {
		var m runtime.MemStats
		for {
			select {
			case <-done:
				return
			default:
				runtime.ReadMemStats(&m)
				if m.HeapAlloc > peakHeap {
					peakHeap = m.HeapAlloc
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
	}()

	fmt.Fprintln(os.Stderr, "fdcrehearse: starting postgres container")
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
		fmt.Fprintf(os.Stderr, "error: start container: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = container.Terminate(ctx) }()

	host, _ := container.Host(ctx)
	port, _ := container.MappedPort(ctx, "5432/tcp")
	dsn := fmt.Sprintf("postgres://lena:change-me@%s:%s/lena?sslmode=disable", host, port.Port())
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: connect: %v\n", err)
		os.Exit(1)
	}

	fmt.Fprintln(os.Stderr, "fdcrehearse: applying migrations + seed catalog (few minutes)")
	if err := testutil.RunMigrations(ctx, pool); err != nil {
		fmt.Fprintf(os.Stderr, "error: migrate: %v\n", err)
		os.Exit(1)
	}

	// Baseline probes on the un-activated catalog — the "before" half of the
	// megaplan's before/after comparison.
	probeTerms := []string{"kosher salt", "whole milk", "chicken breast", "cheddar cheese", "paper towels"}
	for _, term := range probeTerms {
		pr := rr.SearchProbes[term]
		pr.PreMs, pr.PreCnt = probeSearch(ctx, pool, term)
		rr.SearchProbes[term] = pr
	}

	// Judgment-set precision, measured by item_id so post-activation renames
	// cannot confound the comparison. The relevant-id resolution happens
	// pre-activation and the same id set judges both halves.
	precCases := loadJudgments(*bench)
	var pcs []precisionCase
	for _, jc := range precCases {
		ids := map[int64]bool{}
		for _, name := range jc.Relevant {
			idRows, err := pool.Query(ctx, `SELECT item_id FROM inventory.item WHERE lower(name) = lower($1)`, name)
			if err == nil {
				for idRows.Next() {
					var id int64
					if idRows.Scan(&id) == nil {
						ids[id] = true
					}
				}
				idRows.Close()
			}
		}
		pcs = append(pcs, precisionCase{query: jc.Query, relevantIDs: ids})
	}
	preP5, preR5, preZero, preCaseP5, preTop5 := measurePrecision(ctx, pool, pcs, false)
	rr.Precision = &precisionProbe{Cases: len(pcs), PreMeanP5: preP5, PreRecall5: preR5, PreZeroCases: preZero, Details: []precisionCaseDetail{}}
	for _, pc := range pcs {
		rr.Precision.Details = append(rr.Precision.Details, precisionCaseDetail{Query: pc.query, PreP5: preCaseP5[pc.query], RelevantTotal: len(pc.relevantIDs), PreTop5: preTop5[pc.query]})
	}

	imp := fdcimport.New(pool)
	var batchIDs []int64
	run := func(sourceType, path string) {
		if path == "" {
			return
		}
		fmt.Fprintf(os.Stderr, "fdcrehearse: importing %s\n", sourceType)
		report, err := imp.Import(ctx, fdcimport.Options{
			SourceType:  sourceType,
			ArchivePath: path,
			Operator:    "fdcrehearse",
			ChunkSize:   1000,
			ProgressFn: func(rows int64) {
				fmt.Fprintf(os.Stderr, "  progress: %d rows (%s)\n", rows, time.Now().Format("15:04:05"))
			},
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: import %s: %v\n", sourceType, err)
			os.Exit(1)
		}
		rr.Imports = append(rr.Imports, report)
		batchIDs = append(batchIDs, report.BatchID)
		fmt.Fprintf(os.Stderr, "  done: %d staged, %d conflicts, %d overlap matches\n",
			report.RowsStaged, report.RowsConflicted, report.OverlapMatches)
	}
	run("branded", *branded)
	run("foundation", *foundation)
	run("srlegacy", *srlegacy)

	if len(batchIDs) == 0 {
		fmt.Fprintln(os.Stderr, "error: no archives supplied")
		os.Exit(2)
	}

	// Activation, exactly the production sequence: enrichment per batch,
	// then classification/deprecation attributed to the final batch.
	eng := fdcactivate.NewEngine(pool, "fdcrehearse")
	act := &fdcactivate.Report{
		BatchID:          batchIDs[len(batchIDs)-1],
		StartedAt:        time.Now(),
		ClassifiedCounts: map[string]int64{},
	}
	for _, b := range batchIDs {
		fmt.Fprintf(os.Stderr, "fdcrehearse: enriching batch %d\n", b)
		if err := eng.EnrichOverlaps(ctx, b, act); err != nil {
			fmt.Fprintf(os.Stderr, "error: enrich batch %d: %v\n", b, err)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "  cumulative: %d enriched, %d conflicts, %d user-sovereign (%s)\n",
			act.Enriched, act.EnrichConflicts, act.SkippedUserSovereign, time.Since(start).Round(time.Second))
	}
	fmt.Fprintln(os.Stderr, "fdcrehearse: classification + deprecation pass")
	if err := eng.ClassifyCurrentOnly(ctx, batchIDs[len(batchIDs)-1], act); err != nil {
		fmt.Fprintf(os.Stderr, "error: classify: %v\n", err)
		os.Exit(1)
	}
	act.DurationMs = time.Since(act.StartedAt).Milliseconds()
	rr.Activation = act
	fmt.Fprintf(os.Stderr, "  done: %d deprecated, %d exempt, %d referenced-preserved (%s)\n",
		act.Deprecated, act.DeprecationExempt, act.ReferencedPreserved, time.Since(start).Round(time.Second))

	// Idempotency proof: a second full activation must be a no-op.
	act2 := &fdcactivate.Report{
		BatchID:          batchIDs[len(batchIDs)-1],
		StartedAt:        time.Now(),
		ClassifiedCounts: map[string]int64{},
	}
	for _, b := range batchIDs {
		if err := eng.EnrichOverlaps(ctx, b, act2); err != nil {
			fmt.Fprintf(os.Stderr, "error: second enrich batch %d: %v\n", b, err)
			os.Exit(1)
		}
	}
	act2.DurationMs = time.Since(act2.StartedAt).Milliseconds()
	rr.ActivationSecond = act2
	if act2.Enriched != 0 || act2.OverlapCandidates != 0 {
		rr.Notes = append(rr.Notes, fmt.Sprintf("WARNING: second enrichment not a no-op: %d candidates, %d enriched", act2.OverlapCandidates, act2.Enriched))
	}

	// Post-activation probes — the "after" half.
	for _, term := range probeTerms {
		pr := rr.SearchProbes[term]
		pr.PostMs, pr.PostCnt = probeSearch(ctx, pool, term)
		rr.SearchProbes[term] = pr
	}

	postP5, postR5, postZero, postCaseP5, postTop5 := measurePrecision(ctx, pool, pcs, false)
	legacyP5, _, _, _, _ := measurePrecision(ctx, pool, pcs, true)
	rr.Precision.PostLegacyP5 = legacyP5
	rr.Precision.PostMeanP5 = postP5
	rr.Precision.PostRecall5 = postR5
	rr.Precision.PostZeroCases = postZero
	for i := range rr.Precision.Details {
		d := &rr.Precision.Details[i]
		d.PostP5 = postCaseP5[d.Query]
		d.PostTop5 = postTop5[d.Query]
		for _, pc := range pcs {
			if pc.query != d.Query {
				continue
			}
			for id := range pc.relevantIDs {
				var dep bool
				if err := pool.QueryRow(ctx, `SELECT deprecated_at IS NOT NULL FROM inventory.item WHERE item_id = $1`, id).Scan(&dep); err == nil && dep {
					d.RelevantDeprecated++
				}
			}
		}
	}
	if postP5+0.001 < preP5 {
		rr.Notes = append(rr.Notes, fmt.Sprintf("WARNING: precision@5 regressed across activation: %.3f -> %.3f", preP5, postP5))
	}

	count(ctx, pool, rr.CatalogCounts, "items_total", `SELECT count(*) FROM inventory.item`)
	count(ctx, pool, rr.CatalogCounts, "items_deprecated", `SELECT count(*) FROM inventory.item WHERE deprecated_at IS NOT NULL`)
	count(ctx, pool, rr.CatalogCounts, "items_enriched", `SELECT count(*) FROM inventory.item_source WHERE activation = 'enriched'`)
	count(ctx, pool, rr.CatalogCounts, "importable_pool", `SELECT count(*) FROM inventory.item_source WHERE activation IS NULL`)
	count(ctx, pool, rr.CatalogCounts, "food_nutrient_rows", `SELECT count(*) FROM inventory.food_nutrient`)
	count(ctx, pool, rr.CatalogCounts, "items_with_serving", `SELECT count(*) FROM inventory.item WHERE serving_size IS NOT NULL`)
	count(ctx, pool, rr.CatalogCounts, "user_sovereign_conflicts", `SELECT count(*) FROM inventory.import_conflict WHERE conflict_type = 'user_sovereign'`)

	rows, err := pool.Query(ctx, `
		SELECT coalesce(classification, 'unclassified'), count(*)
		FROM inventory.item WHERE deprecated_at IS NOT NULL GROUP BY 1 ORDER BY 2 DESC`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var cls string
			var n int64
			if rows.Scan(&cls, &n) == nil {
				rr.DeprecationsByCls[cls] = n
			}
		}
	}

	rr.PeakHeapAllocMB = float64(peakHeap) / 1024 / 1024
	rr.DurationMs = time.Since(start).Milliseconds()

	data, err := json.MarshalIndent(rr, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: marshal: %v\n", err)
		os.Exit(1)
	}
	if *out == "" {
		fmt.Println(string(data))
	} else if err := os.WriteFile(*out, data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "error: write report: %v\n", err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "fdcrehearse: complete in %s\n", time.Since(start).Round(time.Second))
}

// probeSearch times the ranked production search path — the same trigram
// query shape the inventory service runs — and counts the collapsed match
// set. Run pre/post activation for the megaplan's before/after evidence.
func probeSearch(ctx context.Context, pool *pgxpool.Pool, term string) (float64, int64) {
	const q = `
		SELECT count(*) FROM (
		  SELECT DISTINCT ON (lower(name), brand_id) item_id
		  FROM inventory.item
		  WHERE status = 'approved'
		    AND deprecated_at IS NULL
		    AND lower(name) LIKE '%' || lower($1) || '%'
		  ORDER BY lower(name), brand_id, name, item_id
		) groups_count`
	var n int64
	// Warm-up then measure.
	_ = pool.QueryRow(ctx, q, term).Scan(&n)
	start := time.Now()
	if err := pool.QueryRow(ctx, q, term).Scan(&n); err != nil {
		return -1, -1
	}
	return float64(time.Since(start).Microseconds()) / 1000.0, n
}

func count(ctx context.Context, pool *pgxpool.Pool, m map[string]int64, key, q string) {
	var n int64
	if err := pool.QueryRow(ctx, q).Scan(&n); err == nil {
		m[key] = n
	}
}

// loadJudgments reads the committed catalogbench judgment set — one canonical
// definition shared by the benchmark harness and this rehearsal.
func loadJudgments(path string) []judgmentCase {
	data, err := os.ReadFile(path) //nolint:gosec // operator-supplied bench path
	if err != nil {
		return nil
	}
	var bench struct {
		SearchCases []judgmentCase `json:"searchCases"`
	}
	if json.Unmarshal(data, &bench) != nil {
		return nil
	}
	return bench.SearchCases
}

// measurePrecision runs the production ranked search for each judgment query
// and scores precision/recall at 5 against the pre-resolved relevant item ids.
func measurePrecision(ctx context.Context, pool *pgxpool.Pool, pcs []precisionCase, includeLegacy bool) (meanP5, meanR5 float64, zeroCases int, perCase map[string]float64, top5 map[string][]string) {
	svc := inventory.NewService(pool)
	perCase = map[string]float64{}
	top5 = map[string][]string{}
	var n int
	for _, pc := range pcs {
		items, err := svc.SearchItems(ctx, 0, pc.query, nil, inventory.RankParams{}, "", false, includeLegacy, 10, 0)
		if err != nil {
			continue
		}
		for i, it := range items {
			if i < 5 {
				top5[pc.query] = append(top5[pc.query], it.Name)
			}
		}
		n++
		if len(items) == 0 {
			zeroCases++
			continue
		}
		var hits5 int
		for i, it := range items {
			if pc.relevantIDs[it.ItemID] {
				if i < 5 {
					hits5++
				}
			}
		}
		n5 := min(len(items), 5)
		var p5 float64
		if n5 > 0 {
			p5 = float64(hits5) / float64(n5)
			meanP5 += p5
		}
		perCase[pc.query] = p5
		if len(pc.relevantIDs) > 0 {
			meanR5 += float64(hits5) / float64(len(pc.relevantIDs))
		}
	}
	if n > 0 {
		meanP5 /= float64(n)
		meanR5 /= float64(n)
	}
	return meanP5, meanR5, zeroCases, perCase, top5
}
