// Command fdcverify is the Phase 1 end-to-end verification harness: it
// spins up an isolated postgres testcontainer, applies migrations and the
// real seeded catalog, then imports operator-supplied FDC archives at full
// scale while tracking heap usage — proving the streaming import never
// materializes the archive. Not part of CI; run manually.
//
// Usage:
//
//	go build -o bin/fdcverify.exe ./tools/fdcverify && ./bin/fdcverify.exe \
//	  -branded C:/path/branded.zip [-foundation x.zip] [-srlegacy y.zip] [-out verify.json]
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

	"github.com/JRAdams472/LENA2/internal/app/fdcimport"
	"github.com/JRAdams472/LENA2/internal/testutil"
)

type verifyReport struct {
	StartedAt       string              `json:"startedAt"`
	DurationMs      int64               `json:"durationMs"`
	PeakHeapAllocMB float64             `json:"peakHeapAllocMB"`
	PeakSysMB       float64             `json:"peakSysMB"`
	Imports         []*fdcimport.Report `json:"imports"`
	TableSizes      map[string]string   `json:"tableSizes"`
	RowCounts       map[string]int64    `json:"rowCounts"`
	Notes           []string            `json:"notes"`
}

func main() {
	branded := flag.String("branded", "", "path to branded archive zip")
	foundation := flag.String("foundation", "", "path to foundation archive zip")
	srlegacy := flag.String("srlegacy", "", "path to sr legacy archive zip")
	out := flag.String("out", "", "write verification JSON here (default stdout)")
	flag.Parse()

	ctx := context.Background()
	start := time.Now()
	vr := &verifyReport{
		StartedAt:  start.UTC().Format(time.RFC3339),
		TableSizes: map[string]string{},
		RowCounts:  map[string]int64{},
	}

	var peakHeap, peakSys uint64
	done := make(chan bool)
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
				if m.Sys > peakSys {
					peakSys = m.Sys
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
	}()

	fmt.Fprintln(os.Stderr, "fdcverify: starting postgres container")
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
	defer func() {
		fmt.Fprintln(os.Stderr, "fdcverify: terminating container")
		_ = container.Terminate(ctx)
	}()

	host, _ := container.Host(ctx)
	port, _ := container.MappedPort(ctx, "5432/tcp")
	dsn := fmt.Sprintf("postgres://lena:change-me@%s:%s/lena?sslmode=disable", host, port.Port())
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: connect: %v\n", err)
		os.Exit(1)
	}

	fmt.Fprintln(os.Stderr, "fdcverify: applying migrations + seed catalog (few minutes)")
	if err := testutil.RunMigrations(ctx, pool); err != nil {
		fmt.Fprintf(os.Stderr, "error: migrate: %v\n", err)
		os.Exit(1)
	}

	imp := fdcimport.New(pool)
	run := func(sourceType, path string) {
		if path == "" {
			return
		}
		fmt.Fprintf(os.Stderr, "fdcverify: importing %s from %s\n", sourceType, path)
		report, err := imp.Import(ctx, fdcimport.Options{
			SourceType:  sourceType,
			ArchivePath: path,
			Operator:    "fdcverify",
			ChunkSize:   1000,
			ProgressFn: func(rows int64) {
				fmt.Fprintf(os.Stderr, "  progress: %d rows (%s)\n", rows, time.Now().Format("15:04:05"))
			},
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: import %s: %v\n", sourceType, err)
			os.Exit(1)
		}
		vr.Imports = append(vr.Imports, report)
		fmt.Fprintf(os.Stderr, "  done: %d staged, %d conflicts, %d rejected, %d overlap matches\n",
			report.RowsStaged, report.RowsConflicted, report.RowsRejected, report.OverlapMatches)
	}

	run("branded", *branded)
	run("foundation", *foundation)
	run("srlegacy", *srlegacy)

	// Idempotency proof at scale: re-run the first archive.
	if *branded != "" {
		fmt.Fprintln(os.Stderr, "fdcverify: re-running branded import (idempotency check)")
		before := countRows(ctx, pool)
		report, err := imp.Import(ctx, fdcimport.Options{
			SourceType: "branded", ArchivePath: *branded, Operator: "fdcverify",
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: re-import: %v\n", err)
			os.Exit(1)
		}
		after := countRows(ctx, pool)
		if !report.AlreadyComplete {
			vr.Notes = append(vr.Notes, "WARN: re-import did not report AlreadyComplete")
		}
		if before != after {
			vr.Notes = append(vr.Notes, fmt.Sprintf("FAIL: row count changed on re-import: %d -> %d", before, after))
		} else {
			vr.Notes = append(vr.Notes, fmt.Sprintf("idempotency verified: %d rows before and after re-import", after))
		}
	}

	for _, tbl := range []string{"import_batch", "item_source", "ingredient_source", "source_nutrient", "source_portion", "import_conflict"} {
		var size string
		if err := pool.QueryRow(ctx,
			`SELECT pg_size_pretty(pg_total_relation_size($1))`, "inventory."+tbl).Scan(&size); err == nil {
			vr.TableSizes[tbl] = size
		}
		var n int64
		if err := pool.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FROM inventory.%s`, tbl)).Scan(&n); err == nil {
			vr.RowCounts[tbl] = n
		}
	}
	var dbSize string
	if err := pool.QueryRow(ctx, `SELECT pg_size_pretty(pg_database_size('lena'))`).Scan(&dbSize); err == nil {
		vr.TableSizes["_database_total"] = dbSize
	}

	done <- true
	vr.DurationMs = time.Since(start).Milliseconds()
	vr.PeakHeapAllocMB = float64(peakHeap) / 1024 / 1024
	vr.PeakSysMB = float64(peakSys) / 1024 / 1024

	data, _ := json.MarshalIndent(vr, "", "  ")
	if *out == "" {
		fmt.Println(string(data))
	} else if err := os.WriteFile(*out, data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "error: write: %v\n", err)
		os.Exit(1)
	}
	fmt.Fprintln(os.Stderr, "fdcverify: complete")
}

func countRows(ctx context.Context, pool *pgxpool.Pool) int64 {
	var n int64
	_ = pool.QueryRow(ctx,
		`SELECT (SELECT count(*) FROM inventory.item_source) +
		        (SELECT count(*) FROM inventory.ingredient_source) +
		        (SELECT count(*) FROM inventory.source_nutrient) +
		        (SELECT count(*) FROM inventory.source_portion)`).Scan(&n)
	return n
}
