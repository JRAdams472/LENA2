// Command fdcimport imports a USDA FoodData Central JSON zip archive into
// the provenance staging tables. It is an operator tool: streaming,
// chunked, resumable, idempotent, and machine-reporting. Nothing it writes
// is user-facing in Phase 1.
//
// Usage:
//
//	go run ./tools/fdcimport -archive <path.zip> -type branded|foundation|srlegacy \
//	  -dsn postgres://... [-chunk 1000] [-operator name] [-report out.json] [-dry-run]
//
// The archive itself is operator-supplied and must never be committed.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/JRAdams472/LENA2/internal/app/fdcimport"
)

func main() {
	archive := flag.String("archive", "", "path to the FDC JSON zip archive")
	sourceType := flag.String("type", "", "branded | foundation | srlegacy")
	dsn := flag.String("dsn", os.Getenv("LENA_DSN"), "postgres DSN (or LENA_DSN env)")
	chunk := flag.Int("chunk", 1000, "rows per transaction")
	operator := flag.String("operator", os.Getenv("USER"), "operator name recorded on the batch")
	reportOut := flag.String("report", "", "write machine-readable import report JSON here (default stdout)")
	dryRun := flag.Bool("dry-run", false, "scan and detect conflicts without writing anything")
	flag.Parse()

	if *archive == "" || *sourceType == "" {
		fmt.Fprintln(os.Stderr, "error: -archive and -type are required")
		os.Exit(2)
	}
	if *dsn == "" {
		fmt.Fprintln(os.Stderr, "error: -dsn or LENA_DSN is required")
		os.Exit(2)
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, *dsn)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: connect: %v\n", err)
		os.Exit(1)
	}
	defer pool.Close()

	report, err := fdcimport.New(pool).Import(ctx, fdcimport.Options{
		SourceType:  *sourceType,
		ArchivePath: *archive,
		Operator:    *operator,
		ChunkSize:   *chunk,
		DryRun:      *dryRun,
		ProgressFn: func(rows int64) {
			fmt.Fprintf(os.Stderr, "progress: %d rows scanned (%s)\n", rows, time.Now().Format("15:04:05"))
		},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: marshal report: %v\n", err)
		os.Exit(1)
	}
	if *reportOut == "" {
		fmt.Println(string(data))
	} else if err := os.WriteFile(*reportOut, data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "error: write report: %v\n", err)
		os.Exit(1)
	}
}
