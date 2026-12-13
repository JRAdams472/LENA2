// Command fdcactivate applies staged FDC rows to the canonical catalog:
// overlap enrichment, classification/deprecation, and (for verification)
// single-row materialization. It is the operator entrypoint for megaplan
// P3 controlled activation and never runs unattended in production — see
// docs/fdc-import-operator.md for the run sequence.
//
// Usage:
//
//	go run ./tools/fdcactivate -op enrich -batch 3 -dsn postgres://...
//	go run ./tools/fdcactivate -op all -batch 3,4,5 [-report out.json]
//	go run ./tools/fdcactivate -op materialize -batch 3 -fdc-id 123456
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/JRAdams472/LENA2/internal/app/fdcactivate"
)

func main() {
	op := flag.String("op", "", "enrich | classify | all | materialize")
	batchList := flag.String("batch", "", "comma-separated import_batch ids (enrichment runs per batch; classification attributes to the last)")
	fdcID := flag.Int64("fdc-id", 0, "materialize op: fdc_id of the staged row")
	dsn := flag.String("dsn", os.Getenv("LENA_DSN"), "postgres DSN (or LENA_DSN env)")
	operator := flag.String("operator", os.Getenv("USER"), "operator name recorded in audit columns")
	reportOut := flag.String("report", "", "write machine-readable activation report JSON here (default stdout)")
	flag.Parse()

	if *op == "" || *batchList == "" {
		fmt.Fprintln(os.Stderr, "error: -op and -batch are required")
		os.Exit(2)
	}
	if *dsn == "" {
		fmt.Fprintln(os.Stderr, "error: -dsn or LENA_DSN is required")
		os.Exit(2)
	}
	var batches []int64
	for _, part := range strings.Split(*batchList, ",") {
		id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: bad batch id %q\n", part)
			os.Exit(2)
		}
		batches = append(batches, id)
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, *dsn)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: connect: %v\n", err)
		os.Exit(1)
	}
	defer pool.Close()

	eng := fdcactivate.NewEngine(pool, *operator)
	started := time.Now()

	switch *op {
	case "materialize":
		if *fdcID == 0 {
			fmt.Fprintln(os.Stderr, "error: -fdc-id is required for materialize")
			os.Exit(2)
		}
		res, err := eng.Materialize(ctx, batches[0], *fdcID, "")
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		emit(*reportOut, res)
		return

	case "enrich", "classify", "all":
		report := &fdcactivate.Report{
			BatchID:          batches[len(batches)-1],
			StartedAt:        started,
			ClassifiedCounts: map[string]int64{},
		}
		if *op == "enrich" || *op == "all" {
			for _, b := range batches {
				if err := eng.EnrichOverlaps(ctx, b, report); err != nil {
					fmt.Fprintf(os.Stderr, "error: enrich batch %d: %v\n", b, err)
					os.Exit(1)
				}
				fmt.Fprintf(os.Stderr, "enrich batch %d done: %d enriched, %d conflicts, %d user-sovereign (%s)\n",
					b, report.Enriched, report.EnrichConflicts, report.SkippedUserSovereign, time.Since(started).Round(time.Second))
			}
		}
		if *op == "classify" || *op == "all" {
			if err := eng.ClassifyCurrentOnly(ctx, batches[len(batches)-1], report); err != nil {
				fmt.Fprintf(os.Stderr, "error: classify: %v\n", err)
				os.Exit(1)
			}
			fmt.Fprintf(os.Stderr, "classify done: %d deprecated, %d referenced-preserved (%s)\n",
				report.Deprecated, report.ReferencedPreserved, time.Since(started).Round(time.Second))
		}
		report.DurationMs = time.Since(started).Milliseconds()
		emit(*reportOut, report)

	default:
		fmt.Fprintf(os.Stderr, "error: unknown -op %q\n", *op)
		os.Exit(2)
	}
}

func emit(out string, v any) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: marshal report: %v\n", err)
		os.Exit(1)
	}
	if out == "" {
		fmt.Println(string(data))
	} else if err := os.WriteFile(out, data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "error: write report: %v\n", err)
		os.Exit(1)
	}
}
