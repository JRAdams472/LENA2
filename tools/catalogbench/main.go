// Command catalogbench measures catalog search, barcode lookup, and OCR
// matching quality against the real migrated+seeded database in an isolated
// testcontainer. It is the Phase 0 measurement harness for the catalog
// enrichment program: same harness before and after enrichment, machine-
// readable results.
//
// Usage:
//
//	go run ./tools/catalogbench -bench tools/catalogbench/benchmark.json \
//	  -out report.json -md report.md
//
// The harness is read-only against the database it creates; it never touches
// any production or development instance.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	benchPath := flag.String("bench", "tools/catalogbench/benchmark.json", "benchmark definition JSON")
	outJSON := flag.String("out", "", "write machine-readable report JSON here (default stdout)")
	outMD := flag.String("md", "", "write human-readable Markdown report here")
	keep := flag.Bool("keep-container", false, "do not terminate the postgres container (debugging)")
	hold := flag.Bool("hold", false, "block after completion so a kept container stays debuggable (print connection details)")
	externalDSN := flag.String("dsn", "", "measure an existing database as-is instead of starting a testcontainer (read-only)")
	brandedArchive := flag.String("branded-archive", "", "optional FDC branded zip — stage + project rows into the catalog for full-scale measurement")
	scaleRows := flag.Int64("scale-rows", 0, "cap projected scale rows (0 = all)")
	flag.Parse()

	ctx := context.Background()
	start := time.Now()
	var scaleInfo *scaleLoadReport

	var db *benchDB
	if *externalDSN != "" {
		// External-DSN mode measures an operator-supplied database as-is —
		// the P6 rehearsal uses it to compare latency before and after the
		// enrichment pipeline against the same running instance. The harness
		// is read-only either way: it never writes to the target.
		fmt.Fprintln(os.Stderr, "catalogbench: connecting to external database (read-only measurement)")
		pool, err := pgxpool.New(ctx, *externalDSN)
		if err != nil {
			return fmt.Errorf("connect external dsn: %w", err)
		}
		db = &benchDB{pool: pool}
		defer pool.Close()
	} else {
		fmt.Fprintln(os.Stderr, "catalogbench: starting postgres container")
		var err error
		db, err = startBenchDB(ctx)
		if err != nil {
			return fmt.Errorf("start db: %w", err)
		}
		if !*keep {
			defer func() {
				fmt.Fprintln(os.Stderr, "catalogbench: terminating container")
				_ = db.terminate()
			}()
		}

		fmt.Fprintln(os.Stderr, "catalogbench: applying migrations + seeds (this takes a few minutes)")
		if err := migrateAndSeed(ctx, db.pool); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}

	bench, err := loadBenchmark(*benchPath)
	if err != nil {
		return fmt.Errorf("load benchmark: %w", err)
	}

	if *brandedArchive != "" && *externalDSN == "" {
		fmt.Fprintln(os.Stderr, "catalogbench: loading scale catalog (staging import + projection)")
		scale, err := loadScaleCatalog(ctx, db.pool, *brandedArchive, *scaleRows)
		if err != nil {
			return fmt.Errorf("scale load: %w", err)
		}
		fmt.Fprintf(os.Stderr, "catalogbench: scale catalog ready — %d projected rows, %d total items\n",
			scale.ProjectedItems, scale.TotalCatalogItems)
		scaleInfo = scale
	}

	fmt.Fprintln(os.Stderr, "catalogbench: running benchmark")
	report, err := runBenchmark(ctx, db.pool, bench)
	if err != nil {
		return fmt.Errorf("run: %w", err)
	}
	report.GeneratedAt = start.UTC().Format(time.RFC3339)
	report.Scale = scaleInfo
	report.DurationMs = time.Since(start).Milliseconds()

	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	if *outJSON == "" {
		fmt.Println(string(data))
	} else if err := os.WriteFile(*outJSON, data, 0o600); err != nil {
		return fmt.Errorf("write json: %w", err)
	}
	if *outMD != "" {
		if err := os.WriteFile(*outMD, []byte(renderReport(report)), 0o600); err != nil {
			return fmt.Errorf("write md: %w", err)
		}
	}
	fmt.Fprintf(os.Stderr, "catalogbench: done in %.1fs\n", time.Since(start).Seconds())
	if *hold && *keep {
		fmt.Fprintf(os.Stderr, "catalogbench: holding — connection: %s\n", db.pool.Config().ConnString())
		select {}
	}
	return nil
}
