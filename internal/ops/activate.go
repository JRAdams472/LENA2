package ops

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/JRAdams472/LENA2/internal/app/fdcactivate"
)

// Activate runs the activation pipeline: lena ops activate -op
// enrich|classify|all|materialize -batch <ids> [-fdc-id n].
func Activate(args []string) int {
	fs := flag.NewFlagSet("ops activate", flag.ContinueOnError)
	op := fs.String("op", "", "enrich | classify | all | materialize")
	batchList := fs.String("batch", "", "comma-separated import_batch ids")
	fdcID := fs.Int64("fdc-id", 0, "materialize op: fdc_id of the staged row")
	dsn := fs.String("dsn", os.Getenv("LENA_DSN"), "postgres DSN (or LENA_DSN env)")
	operator := fs.String("operator", os.Getenv("USER"), "operator name recorded in audit columns")
	reportOut := fs.String("report", "", "write machine-readable activation report JSON here (default stdout)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *op == "" || *batchList == "" {
		fmt.Fprintln(os.Stderr, "error: -op and -batch are required")
		return 2
	}
	if *dsn == "" {
		fmt.Fprintln(os.Stderr, "error: -dsn or LENA_DSN is required")
		return 2
	}
	var batches []int64
	for _, part := range strings.Split(*batchList, ",") {
		id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: bad batch id %q\n", part)
			return 2
		}
		batches = append(batches, id)
	}

	ctx := context.Background()
	pool, err := connect(ctx, *dsn)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: connect: %v\n", err)
		return 1
	}
	defer pool.Close()

	eng := fdcactivate.NewEngine(pool, *operator)
	started := time.Now()

	switch *op {
	case "materialize":
		if *fdcID == 0 {
			fmt.Fprintln(os.Stderr, "error: -fdc-id is required for materialize")
			return 2
		}
		res, err := eng.Materialize(ctx, batches[0], *fdcID, "")
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		return emitJSON(*reportOut, res)

	case "enrich", "classify", "all":
		report := &fdcactivate.Report{
			ClassifiedCounts: map[string]int64{},
		}
		if *op == "enrich" || *op == "all" {
			for _, b := range batches {
				if err := eng.EnrichOverlaps(ctx, b, report); err != nil {
					fmt.Fprintf(os.Stderr, "error: enrich batch %d: %v\n", b, err)
					return 1
				}
				fmt.Fprintf(os.Stderr, "enrich batch %d done: %d enriched, %d conflicts, %d user-sovereign (%s)\n",
					b, report.Enriched, report.EnrichConflicts, report.SkippedUserSovereign, time.Since(started).Round(time.Second))
			}
		}
		if *op == "classify" || *op == "all" {
			if err := eng.ClassifyCurrentOnly(ctx, batches[len(batches)-1], report); err != nil {
				fmt.Fprintf(os.Stderr, "error: classify: %v\n", err)
				return 1
			}
			fmt.Fprintf(os.Stderr, "classify done: %d deprecated, %d referenced-preserved (%s)\n",
				report.Deprecated, report.ReferencedPreserved, time.Since(started).Round(time.Second))
		}
		report.DurationMs = time.Since(started).Milliseconds()
		return emitJSON(*reportOut, report)

	default:
		fmt.Fprintf(os.Stderr, "error: unknown -op %q\n", *op)
		return 2
	}
}
