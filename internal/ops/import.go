package ops

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/JRAdams472/LENA2/internal/app/fdcimport"
)

// Import runs the streaming FDC archive importer: lena ops import
// -archive <path.zip> -type branded|foundation|srlegacy.
func Import(args []string) int {
	fs := flag.NewFlagSet("ops import", flag.ContinueOnError)
	archive := fs.String("archive", "", "path to the FDC JSON zip archive")
	sourceType := fs.String("type", "", "branded | foundation | srlegacy")
	dsn := fs.String("dsn", os.Getenv("LENA_DSN"), "postgres DSN (or LENA_DSN env)")
	chunk := fs.Int("chunk", 1000, "rows per transaction")
	operator := fs.String("operator", os.Getenv("USER"), "operator name recorded on the batch")
	reportOut := fs.String("report", "", "write machine-readable import report JSON here (default stdout)")
	dryRun := fs.Bool("dry-run", false, "scan and detect conflicts without writing anything")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *archive == "" || *sourceType == "" {
		fmt.Fprintln(os.Stderr, "error: -archive and -type are required")
		return 2
	}
	if *dsn == "" {
		fmt.Fprintln(os.Stderr, "error: -dsn or LENA_DSN is required")
		return 2
	}

	ctx := context.Background()
	pool, err := connect(ctx, *dsn)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: connect: %v\n", err)
		return 1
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
		return 1
	}
	if *reportOut != "" {
		return emitJSON(*reportOut, report)
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: marshal report: %v\n", err)
		return 1
	}
	fmt.Println(string(data))
	return 0
}
