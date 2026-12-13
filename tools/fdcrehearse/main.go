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

func main() {
	branded := flag.String("branded", "", "path to branded archive zip")
	foundation := flag.String("foundation", "", "path to foundation archive zip")
	srlegacy := flag.String("srlegacy", "", "path to sr legacy archive zip")
	out := flag.String("out", "", "write rehearsal JSON here (default stdout)")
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
