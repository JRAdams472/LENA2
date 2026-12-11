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
)

func main() {
	benchPath := flag.String("bench", "tools/catalogbench/benchmark.json", "benchmark definition JSON")
	outJSON := flag.String("out", "", "write machine-readable report JSON here (default stdout)")
	outMD := flag.String("md", "", "write human-readable Markdown report here")
	keep := flag.Bool("keep-container", false, "do not terminate the postgres container (debugging)")
	flag.Parse()

	ctx := context.Background()
	start := time.Now()

	fmt.Fprintln(os.Stderr, "catalogbench: starting postgres container")
	db, err := startBenchDB(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: start db: %v\n", err)
		os.Exit(1)
	}
	if !*keep {
		defer func() {
			fmt.Fprintln(os.Stderr, "catalogbench: terminating container")
			_ = db.terminate()
		}()
	}

	fmt.Fprintln(os.Stderr, "catalogbench: applying migrations + seeds (this takes a few minutes)")
	if err := migrateAndSeed(ctx, db.pool); err != nil {
		fmt.Fprintf(os.Stderr, "error: migrate: %v\n", err)
		os.Exit(1)
	}

	bench, err := loadBenchmark(*benchPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: load benchmark: %v\n", err)
		os.Exit(1)
	}

	fmt.Fprintln(os.Stderr, "catalogbench: running benchmark")
	report, err := runBenchmark(ctx, db.pool, bench)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: run: %v\n", err)
		os.Exit(1)
	}
	report.GeneratedAt = start.UTC().Format(time.RFC3339)
	report.DurationMs = time.Since(start).Milliseconds()

	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: marshal: %v\n", err)
		os.Exit(1)
	}
	if *outJSON == "" {
		fmt.Println(string(data))
	} else if err := os.WriteFile(*outJSON, data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "error: write json: %v\n", err)
		os.Exit(1)
	}
	if *outMD != "" {
		if err := os.WriteFile(*outMD, []byte(renderReport(report)), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "error: write md: %v\n", err)
			os.Exit(1)
		}
	}
	fmt.Fprintf(os.Stderr, "catalogbench: done in %.1fs\n", time.Since(start).Seconds())
}
