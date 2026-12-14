// Command fdclink runs the deterministic product-to-ingredient linking
// pass: high-confidence links are written onto canonical items with
// auto_p5 provenance, ambiguous rows are refreshed in the review queue,
// and allergen evidence from ingredient statements enters the
// allergen_suggestion queue as pending proposals. It is the operator
// entrypoint for megaplan P5 and never runs unattended in production.
// Existing links — curated, admin, or household — are never overwritten.
//
// Usage:
//
//	go run ./tools/fdclink -dsn postgres://... [-report out.json]
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/JRAdams472/LENA2/internal/app/fdclink"
)

func main() {
	dsn := flag.String("dsn", os.Getenv("LENA_DSN"), "postgres DSN (or LENA_DSN env)")
	operator := flag.String("operator", os.Getenv("USER"), "operator name recorded in audit columns")
	reportOut := flag.String("report", "", "write machine-readable linking report JSON here (default stdout)")
	flag.Parse()

	if *dsn == "" {
		fmt.Fprintln(os.Stderr, "error: -dsn or LENA_DSN is required")
		os.Exit(2)
	}
	if *operator == "" {
		*operator = "fdclink"
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, *dsn)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: connect: %v\n", err)
		os.Exit(1)
	}
	defer pool.Close()

	engine := fdclink.NewEngine(pool, *operator)
	report, err := engine.LinkItems(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1) //nolint:gocritic // operator CLI: process exit is the close
	}

	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: marshal report: %v\n", err)
		os.Exit(1)
	}
	if *reportOut != "" {
		if err := os.WriteFile(*reportOut, data, 0o600); err != nil { //nolint:gosec // operator-controlled output path
			fmt.Fprintf(os.Stderr, "error: write report: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("report written to %s\n", *reportOut)
	} else {
		fmt.Println(string(data))
	}
}
