// Command fdcmaprehearse is the Phase 4 verification harness: an isolated
// postgres testcontainer gets the real migrated+seeded catalog plus the
// Foundation and SR Legacy archives imported, then the full deterministic
// mapping pass runs exactly as the production runbook prescribes. It
// measures what megaplan P4's acceptance criteria ask:
//
//   - mapping counts: auto-mapped rows, review rows, brand/nonfood skips
//   - ingredient coverage: how much of the 413-row catalog gains a
//     representative USDA row, nutrient panel, and portion table
//   - representative sanity: the staple foods must resolve to the correct
//     canonical rows (eggs -> Egg, whole, raw, fresh, not eggnog)
//   - OCR exact-match improvement: the alias table must measurably raise
//     ingredient-exact hit rates on realistic recipe lines
//   - idempotency: a repeated pass must converge, not duplicate
//
// Not part of CI; run manually before any production mapping run.
//
// Usage:
//
//	go build -o bin/fdcmaprehearse.exe ./tools/fdcmaprehearse && ./bin/fdcmaprehearse.exe \
//	  -foundation x.zip -srlegacy y.zip [-out maprehearsal.json]
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/JRAdams472/LENA2/internal/app/fdcimport"
	"github.com/JRAdams472/LENA2/internal/app/fdcmap"
	"github.com/JRAdams472/LENA2/internal/ocrimport"
	"github.com/JRAdams472/LENA2/internal/testutil"
)

type harnessReport struct {
	AliasSamples    map[string][]string `json:"aliasSamples,omitempty"`
	StartedAt       string              `json:"startedAt"`
	DurationMs      int64               `json:"durationMs"`
	Imports         []*fdcimport.Report `json:"imports"`
	Mapping         *fdcmap.Report      `json:"mapping"`
	MappingSecond   *fdcmap.Report      `json:"mappingSecondRun"`
	StapleEvidence  []stapleRow         `json:"stapleRepresentatives"`
	Coverage        coverageStats       `json:"ingredientCoverage"`
	OCRBefore       ocrMeasurement      `json:"ocrBefore"`
	OCRAfter        ocrMeasurement      `json:"ocrAfter"`
	AliasCaseBefore ocrMeasurement      `json:"usdaPhrasingBefore"`
	AliasCaseAfter  ocrMeasurement      `json:"usdaPhrasingAfter"`
	Notes           []string            `json:"notes"`
}

type stapleRow struct {
	Ingredient   string `json:"ingredient"`
	Representant string `json:"representative"`
	FdcID        int64  `json:"fdcId"`
}

type coverageStats struct {
	IngredientsTotal     int64 `json:"ingredientsTotal"`
	WithRepresentative   int64 `json:"withRepresentative"`
	WithNutrientPanel    int64 `json:"withNutrientPanel"`
	WithPortions         int64 `json:"withPortions"`
	AliasesWritten       int64 `json:"aliasesWritten"`
	MappedSourceRows     int64 `json:"mappedSourceRows"`
	ReviewSourceRows     int64 `json:"reviewSourceRows"`
	AutoMappedIngredient int64 `json:"autoMappedIngredients"`
}

type ocrMeasurement struct {
	Cases     int      `json:"cases"`
	ExactHits int      `json:"exactIngredientHits"`
	HitRate   float64  `json:"hitRate"`
	Misses    []string `json:"misses,omitempty"`
}

// benchmarkCase mirrors tools/catalogbench/benchmark.json's OCR cases.
type benchmarkCase struct {
	Line   string `json:"line"`
	Expect string `json:"expect"`
	Note   string `json:"note"`
}

// usdaPhrasingCases are realistic lines exercising what the alias table
// exists for: USDA canonical phrasing, number variants, and plural forms
// the starter catalog does not spell that way. Before P4 these mostly
// missed the exact-ingredient path entirely.
var usdaPhrasingCases = []string{
	"2 cups potatoes, mashed",            // comma-inverted canonical form
	"1 large egg",                        // number/size variant of eggs
	"3 eggs, large",                      // USDA portion phrasing
	"1 cup buttermilk",                   // segment-exact identity
	"2 tbsp butter, unsalted",            // canonical form
	"1 cup cheddar cheese",               // reversal of 'cheese, cheddar'
	"2 cups onions, chopped",             // canonical + preparation
	"1 tsp cinnamon, ground",             // spice hypernym inversion
	"4 roma tomatoes",                    // variety alias
	"1 cup yogurt, Greek, plain, nonfat", // full canonical form
	"2 chicken breasts",                  // plural number variant
	"1 cup rice, white, long-grain, raw", // deep canonical form
}

func main() {
	foundation := flag.String("foundation", "", "path to foundation archive zip")
	srlegacy := flag.String("srlegacy", "", "path to sr legacy archive zip")
	out := flag.String("out", "", "write rehearsal JSON here (default stdout)")
	bench := flag.String("bench", "tools/catalogbench/benchmark.json", "benchmark JSON for OCR cases")
	flag.Parse()
	if *foundation == "" && *srlegacy == "" {
		fmt.Fprintln(os.Stderr, "error: supply -foundation and/or -srlegacy")
		os.Exit(2)
	}

	ctx := context.Background()
	start := time.Now()
	rep := &harnessReport{StartedAt: start.UTC().Format(time.RFC3339)}

	fmt.Fprintln(os.Stderr, "fdcmaprehearse: starting postgres container")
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
	defer func() { _ = container.Terminate(ctx) }()

	host, _ := container.Host(ctx)
	port, _ := container.MappedPort(ctx, "5432/tcp")
	dsn := fmt.Sprintf("postgres://lena:change-me@%s:%s/lena?sslmode=disable", host, port.Port())
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: connect: %v\n", err)
		os.Exit(1)
	}

	fmt.Fprintln(os.Stderr, "fdcmaprehearse: applying migrations + seed catalog")
	if err := testutil.RunMigrations(ctx, pool); err != nil {
		fmt.Fprintf(os.Stderr, "error: migrate: %v\n", err)
		os.Exit(1)
	}

	// OCR measurement BEFORE the mapping pass — no aliases exist yet, so
	// this is the honest baseline for the alias improvement evidence.
	benchCases := loadOCRCases(*bench)
	rep.OCRBefore = measureOCR(ctx, pool, benchLines(benchCases), false)
	rep.AliasCaseBefore = measureOCR(ctx, pool, usdaPhrasingCases, false)

	imp := fdcimport.New(pool)
	var batches []int64
	run := func(sourceType, path string) {
		if path == "" {
			return
		}
		fmt.Fprintf(os.Stderr, "fdcmaprehearse: importing %s\n", sourceType)
		report, err := imp.Import(ctx, fdcimport.Options{
			SourceType:  sourceType,
			ArchivePath: path,
			Operator:    "fdcmaprehearse",
			ChunkSize:   1000,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: import %s: %v\n", sourceType, err)
			os.Exit(1)
		}
		rep.Imports = append(rep.Imports, report)
		batches = append(batches, report.BatchID)
		fmt.Fprintf(os.Stderr, "  done: %d staged, %d conflicts\n", report.RowsStaged, report.RowsConflicted)
	}
	run("foundation", *foundation)
	run("srlegacy", *srlegacy)

	fmt.Fprintln(os.Stderr, "fdcmaprehearse: running mapping pass")
	engine := fdcmap.NewEngine(pool, "fdcmaprehearse")
	rep.Mapping, err = engine.MapIngredients(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: mapping: %v\n", err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "  done: %d mapped, %d review, %d aliases (%s)\n",
		rep.Mapping.AutoMapped, rep.Mapping.ReviewQueued, rep.Mapping.AliasesWritten, time.Since(start).Round(time.Second))

	// Idempotency: the second pass recomputes the same end state (rewrite
	// semantics), so artifact table COUNTS must be identical before/after —
	// not zero writes, since the pass deletes and rewrites FDC-derived rows.
	counts := func() map[string]int64 {
		out := map[string]int64{}
		for table, q := range map[string]string{
			"aliases":   "SELECT count(*) FROM inventory.ingredient_alias",
			"nutrients": "SELECT count(*) FROM inventory.ingredient_nutrient",
			"portions":  "SELECT count(*) FROM inventory.ingredient_portion",
			"reps":      "SELECT count(*) FROM inventory.ingredient_source WHERE is_representative",
		} {
			var n int64
			if pool.QueryRow(ctx, q).Scan(&n) == nil {
				out[table] = n
			}
		}
		return out
	}
	before := counts()
	fmt.Fprintln(os.Stderr, "fdcmaprehearse: idempotency pass")
	rep.MappingSecond, err = engine.MapIngredients(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: second mapping: %v\n", err)
		os.Exit(1)
	}
	afterCounts := counts()
	drift := false
	for k, v := range before {
		if afterCounts[k] != v {
			drift = true
			rep.Notes = append(rep.Notes, fmt.Sprintf("WARNING: %s count drifted across repeat pass: %d -> %d", k, v, afterCounts[k]))
		}
	}
	if !drift {
		rep.Notes = append(rep.Notes, fmt.Sprintf("idempotency verified: artifact counts stable across repeat pass (aliases=%d nutrients=%d portions=%d reps=%d)",
			afterCounts["aliases"], afterCounts["nutrients"], afterCounts["portions"], afterCounts["reps"]))
	}

	// Coverage + representative evidence.
	rep.Coverage = measureCoverage(ctx, pool)
	rep.StapleEvidence = stapleRepresentatives(ctx, pool, []string{
		"eggs", "cheddar cheese", "onion", "olive oil", "greek yogurt", "honey",
		"buttermilk", "potato", "ground cinnamon", "milk", "chicken breast", "butter",
	})

	// Alias samples for the key staples — the direct evidence of what the
	// exact-match path can now resolve.
	rep.AliasSamples = map[string][]string{}
	for _, probe := range []string{"eggs", "milk", "butter", "cheddar cheese", "garlic"} {
		rows, err := pool.Query(ctx, `
			SELECT a.alias FROM inventory.ingredient_alias a
			JOIN inventory.ingredient i ON i.ingredient_id = a.ingredient_id
			WHERE i.name = $1 ORDER BY a.alias`, probe)
		if err == nil {
			for rows.Next() {
				var a string
				if rows.Scan(&a) == nil {
					rep.AliasSamples[probe] = append(rep.AliasSamples[probe], a)
				}
			}
			rows.Close()
		}
	}

	// OCR measurement AFTER: alias-enriched snapshot on both case sets.
	rep.OCRAfter = measureOCR(ctx, pool, benchLines(benchCases), true)
	rep.AliasCaseAfter = measureOCR(ctx, pool, usdaPhrasingCases, true)

	rep.DurationMs = time.Since(start).Milliseconds()
	data, _ := json.MarshalIndent(rep, "", "  ")
	if *out != "" {
		if err := os.WriteFile(*out, data, 0o600); err != nil {
			fmt.Fprintf(os.Stderr, "error: write report: %v\n", err)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "report written to %s (%s)\n", *out, time.Since(start).Round(time.Second))
	} else {
		fmt.Println(string(data))
	}
}

func loadOCRCases(path string) []benchmarkCase {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var b struct {
		OCRCases []benchmarkCase `json:"ocrCases"`
	}
	if json.Unmarshal(data, &b) != nil {
		return nil
	}
	return b.OCRCases
}

func benchLines(cases []benchmarkCase) []string {
	var lines []string
	for _, c := range cases {
		lines = append(lines, c.Line)
	}
	return lines
}

// snapIngredient is the minimal CatalogIngredient implementation for the
// measurement snapshot — mirroring recipeimport's catalogIngredient.
type snapIngredient struct {
	id      int64
	name    string
	aliases []string
}

func (i snapIngredient) ID() string        { return fmt.Sprintf("%d", i.id) }
func (i snapIngredient) Name() string      { return i.name }
func (i snapIngredient) Aliases() []string { return i.aliases }

type snapUnit struct {
	id   int64
	name string
	abbr string
}

func (u snapUnit) ID() string           { return fmt.Sprintf("%d", u.id) }
func (u snapUnit) Name() string         { return u.name }
func (u snapUnit) Abbreviation() string { return u.abbr }

// measureOCR measures the exact-ingredient hit rate of realistic recipe
// lines through the production-shaped snapshot. When withAliases is false
// the snapshot is built without the alias table even if aliases exist in
// the database — the honest before/after control.
func measureOCR(ctx context.Context, pool *pgxpool.Pool, lines []string, withAliases bool) ocrMeasurement {
	m := ocrMeasurement{Cases: len(lines)}

	var ingredients []ocrimport.CatalogIngredient
	aliasMap := map[int64][]string{}
	if withAliases {
		rows, err := pool.Query(ctx, `SELECT ingredient_id, alias FROM inventory.ingredient_alias`)
		if err == nil {
			for rows.Next() {
				var id int64
				var alias string
				if rows.Scan(&id, &alias) == nil {
					aliasMap[id] = append(aliasMap[id], alias)
				}
			}
			rows.Close()
		}
	}
	ingRows, err := pool.Query(ctx, `SELECT ingredient_id, name FROM inventory.ingredient`)
	if err != nil {
		return m
	}
	for ingRows.Next() {
		var ig snapIngredient
		if err := ingRows.Scan(&ig.id, &ig.name); err == nil {
			ig.aliases = aliasMap[ig.id]
			ingredients = append(ingredients, ig)
		}
	}
	ingRows.Close()

	var units []ocrimport.CatalogUnit
	unitRows, err := pool.Query(ctx, `SELECT unit_id, name, coalesce(abbreviation, '') FROM inventory.unit`)
	if err == nil {
		for unitRows.Next() {
			var u snapUnit
			if err := unitRows.Scan(&u.id, &u.name, &u.abbr); err == nil {
				units = append(units, u)
			}
		}
		unitRows.Close()
	}

	snap := ocrimport.NewCatalogSnapshot(&staticCat{ingredients: ingredients, units: units})
	for _, line := range lines {
		matchText := ocrimport.MatchTextForRaw(line)
		query := ocrimport.NormalizeName(matchText)
		if query == "" {
			m.Misses = append(m.Misses, line)
			continue
		}
		if _, ok := snap.ExactIngredient(query); ok {
			m.ExactHits++
		} else {
			m.Misses = append(m.Misses, line)
		}
	}
	if m.Cases > 0 {
		m.HitRate = float64(m.ExactHits) / float64(m.Cases)
	}
	return m
}

type staticCat struct {
	ingredients []ocrimport.CatalogIngredient
	units       []ocrimport.CatalogUnit
}

func (c *staticCat) Items() []ocrimport.CatalogItem             { return nil }
func (c *staticCat) Ingredients() []ocrimport.CatalogIngredient { return c.ingredients }
func (c *staticCat) Units() []ocrimport.CatalogUnit             { return c.units }
func (c *staticCat) Categories() []ocrimport.CatalogCategory    { return nil }

func measureCoverage(ctx context.Context, pool *pgxpool.Pool) coverageStats {
	var c coverageStats
	scan := func(query string, args ...any) int64 {
		var n int64
		if pool.QueryRow(ctx, query, args...).Scan(&n) != nil {
			return 0
		}
		return n
	}
	c.IngredientsTotal = scan(`SELECT count(*) FROM inventory.ingredient`)
	c.WithRepresentative = scan(`SELECT count(DISTINCT ingredient_id) FROM inventory.ingredient_source WHERE is_representative`)
	c.WithNutrientPanel = scan(`SELECT count(DISTINCT ingredient_id) FROM inventory.ingredient_nutrient`)
	c.WithPortions = scan(`SELECT count(DISTINCT ingredient_id) FROM inventory.ingredient_portion`)
	c.AliasesWritten = scan(`SELECT count(*) FROM inventory.ingredient_alias`)
	c.MappedSourceRows = scan(`SELECT count(*) FROM inventory.ingredient_source WHERE ingredient_id IS NOT NULL`)
	c.ReviewSourceRows = scan(`SELECT count(*) FROM inventory.ingredient_source WHERE review_state = 'unreviewed'`)
	c.AutoMappedIngredient = scan(`SELECT count(DISTINCT ingredient_id) FROM inventory.ingredient_source WHERE review_state IN ('auto_mapped', 'reviewed')`)
	return c
}

func stapleRepresentatives(ctx context.Context, pool *pgxpool.Pool, names []string) []stapleRow {
	var out []stapleRow
	for _, name := range names {
		var row stapleRow
		row.Ingredient = name
		err := pool.QueryRow(ctx, `
			SELECT s.description_raw, s.fdc_id
			FROM inventory.ingredient_source s
			JOIN inventory.ingredient i ON i.ingredient_id = s.ingredient_id
			WHERE i.name = $1 AND s.is_representative
			LIMIT 1`, name).Scan(&row.Representant, &row.FdcID)
		if err != nil {
			row.Representant = "(no representative)"
		}
		out = append(out, row)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Ingredient < out[b].Ingredient })
	return out
}
