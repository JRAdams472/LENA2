package ops

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/JRAdams472/LENA2/internal/app/fdclink"
	"github.com/JRAdams472/LENA2/internal/app/fdcmap"
)

// Map runs the ingredient mapping pass: lena ops map.
func Map(args []string) int {
	fs := flag.NewFlagSet("ops map", flag.ContinueOnError)
	dsn := fs.String("dsn", os.Getenv("LENA_DSN"), "postgres DSN (or LENA_DSN env)")
	operator := fs.String("operator", os.Getenv("USER"), "operator name recorded in audit columns")
	reportOut := fs.String("report", "", "write machine-readable mapping report JSON here (default stdout)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *dsn == "" {
		fmt.Fprintln(os.Stderr, "error: -dsn or LENA_DSN is required")
		return 2
	}
	if *operator == "" {
		*operator = "fdcmap"
	}

	ctx := context.Background()
	pool, err := connect(ctx, *dsn)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: connect: %v\n", err)
		return 1
	}
	defer pool.Close()

	engine := fdcmap.NewEngine(pool, *operator)
	report, err := engine.MapIngredients(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	report.DurationMs = time.Since(report.StartedAt).Milliseconds()
	return emitJSON(*reportOut, report)
}

// Mint runs the missing-ingredient creation pass: lena ops mint.
func Mint(args []string) int {
	fs := flag.NewFlagSet("ops mint", flag.ContinueOnError)
	dsn := fs.String("dsn", os.Getenv("LENA_DSN"), "postgres DSN (or LENA_DSN env)")
	operator := fs.String("operator", os.Getenv("USER"), "operator name recorded in audit columns")
	reportOut := fs.String("report", "", "write machine-readable mint report JSON here (default stdout)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *dsn == "" {
		fmt.Fprintln(os.Stderr, "error: -dsn or LENA_DSN is required")
		return 2
	}
	if *operator == "" {
		*operator = "fdcmint"
	}

	ctx := context.Background()
	pool, err := connect(ctx, *dsn)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: connect: %v\n", err)
		return 1
	}
	defer pool.Close()

	engine := fdcmap.NewEngine(pool, *operator)
	report, err := engine.MintMissing(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	report.DurationMs = time.Since(report.StartedAt).Milliseconds()
	return emitJSON(*reportOut, report)
}

// Link runs the product-to-ingredient linking pass: lena ops link.
func Link(args []string) int {
	fs := flag.NewFlagSet("ops link", flag.ContinueOnError)
	dsn := fs.String("dsn", os.Getenv("LENA_DSN"), "postgres DSN (or LENA_DSN env)")
	operator := fs.String("operator", os.Getenv("USER"), "operator name recorded in audit columns")
	reportOut := fs.String("report", "", "write machine-readable linking report JSON here (default stdout)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *dsn == "" {
		fmt.Fprintln(os.Stderr, "error: -dsn or LENA_DSN is required")
		return 2
	}
	if *operator == "" {
		*operator = "fdclink"
	}

	ctx := context.Background()
	pool, err := connect(ctx, *dsn)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: connect: %v\n", err)
		return 1
	}
	defer pool.Close()

	engine := fdclink.NewEngine(pool, *operator)
	report, err := engine.LinkItems(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	return emitJSON(*reportOut, report)
}
