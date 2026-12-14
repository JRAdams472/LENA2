// Command fdcmap runs the deterministic USDA-to-ingredient mapping pass:
// Foundation/SR Legacy source rows are matched onto the curated ingredient
// catalog, representative rows selected, ingredient nutrition/portions
// populated, and aliases written. It is the operator entrypoint for
// megaplan P4 and never runs unattended in production.
//
// Usage:
//
//	go run ./tools/fdcmap -dsn postgres://... [-report out.json]
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/JRAdams472/LENA2/internal/app/fdcmap"
)

func main() {
	dsn := flag.String("dsn", os.Getenv("LENA_DSN"), "postgres DSN (or LENA_DSN env)")
	operator := flag.String("operator", os.Getenv("USER"), "operator name recorded in audit columns")
	reportOut := flag.String("report", "", "write machine-readable mapping report JSON here (default stdout)")
	flag.Parse()

	if *dsn == "" {
		fmt.Fprintln(os.Stderr, "error: -dsn or LENA_DSN is required")
		os.Exit(2)
	}
	if *operator == "" {
		*operator = "fdcmap"
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, *dsn)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: connect: %v\n", err)
		os.Exit(1)
	}
	defer pool.Close()

	engine := fdcmap.NewEngine(pool, *operator)
	report, err := engine.MapIngredients(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	report.DurationMs = time.Since(report.StartedAt).Milliseconds()

	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: marshal report: %v\n", err)
		os.Exit(1)
	}
	if *reportOut != "" {
		if err := os.WriteFile(*reportOut, data, 0o600); err != nil {
			fmt.Fprintf(os.Stderr, "error: write report: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("report written to %s\n", *reportOut)
	} else {
		fmt.Println(string(data))
	}
}
