package fdcimport

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JRAdams472/LENA2/internal/testutil"
)

func TestNormalizeGTIN(t *testing.T) {
	cases := []struct {
		raw    string
		want   string
		wantOK bool
	}{
		{"012345678905", "00012345678905", true},   // upc-a 12 digits, zero-leading
		{"12345678901234", "12345678901234", true}, // already 14
		{"12345678", "00000012345678", true},       // upc-e length
		{" 012345678905 ", "00012345678905", true}, // whitespace trimmed
		{"", "", false},
		{"   ", "", false},
		{"123456789012345", "", false},           // overlong
		{"0123ABC", "", false},                   // non-digit
		{"000000000000", "00000000000000", true}, // all-zero sentinel still normalizes
	}
	for _, c := range cases {
		got, ok := NormalizeGTIN(c.raw)
		if got != c.want || ok != c.wantOK {
			t.Errorf("NormalizeGTIN(%q) = %q,%v want %q,%v", c.raw, got, ok, c.want, c.wantOK)
		}
	}
}

func TestNameSimilar(t *testing.T) {
	if !nameSimilar("Morton Iodized Salt", "MORTON SALT IODIZED") {
		t.Error("expected shared token 'morton' to count as similar")
	}
	if nameSimilar("Pantyhose Sheer Size B", "EGGS GRADE AA LARGE") {
		t.Error("unrelated names should not be similar")
	}
	if nameSimilar("ABC", "ABC") {
		t.Error("tokens under 4 chars never count — too noisy")
	}
}

func TestParseDate(t *testing.T) {
	if got := parseDate("2021-10-28"); got != "2021-10-28" {
		t.Errorf("iso date: got %v", got)
	}
	if got := parseDate("4/8/2019"); got != "2019-04-08" {
		t.Errorf("us date: got %v", got)
	}
	if got := parseDate(""); got != nil {
		t.Errorf("empty: got %v", got)
	}
	if got := parseDate("not a date"); got != nil {
		t.Errorf("garbage: got %v", got)
	}
}

// writeZip builds a single-member zip archive with the given JSON payload.
func writeZip(t *testing.T, payload string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "archive.zip")
	f, err := os.Create(path) //nolint:gosec // test-controlled temp path
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("food.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(payload)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func brandedRows(rows ...string) string {
	return `{"BrandedFoods":[` + strings.Join(rows, ",") + `]}`
}

func brandedRow(fdcID int, gtin, desc, owner string) string {
	return fmt.Sprintf(`{"fdcId":%d,"gtinUpc":%q,"description":%q,"brandOwner":%q,"brandName":"X",
		"brandedFoodCategory":"Snacks","servingSize":28,"servingSizeUnit":"g","marketCountry":"United States",
		"publicationDate":"2021-10-28","ingredients":"SALT.",
		"foodNutrients":[{"amount":100,"nutrient":{"id":1008,"number":"208","name":"Energy","unitName":"kcal"}}]}`, fdcID, gtin, desc, owner)
}

func TestImportBrandedSuccess(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}

	zipPath := writeZip(t, brandedRows(
		brandedRow(1001, "012345678905", "TEST PRODUCT ONE", "TEST OWNER"),
		brandedRow(1002, "012345678906", "TEST PRODUCT TWO", "TEST OWNER"),
	))

	report, err := New(pool).Import(ctx, Options{
		SourceType: "branded", ArchivePath: zipPath, Operator: "test", ChunkSize: 1, // chunk=1 exercises multi-transaction path
	})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if report.Status != "completed" {
		t.Errorf("status %q", report.Status)
	}
	if report.RowsScanned != 2 || report.RowsStaged != 2 {
		t.Errorf("scanned/staged = %d/%d, want 2/2", report.RowsScanned, report.RowsStaged)
	}
	if report.NutrientRows != 2 {
		t.Errorf("nutrient rows %d, want 2", report.NutrientRows)
	}

	var count int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM inventory.item_source WHERE batch_id = $1`, report.BatchID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Errorf("staged rows in db: %d, want 2", count)
	}
	var gtin14 string
	if err := pool.QueryRow(ctx,
		`SELECT gtin14 FROM inventory.item_source WHERE batch_id = $1 AND fdc_id = 1001`, report.BatchID).Scan(&gtin14); err != nil {
		t.Fatal(err)
	}
	if gtin14 != "00012345678905" {
		t.Errorf("gtin14 %q", gtin14)
	}
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM inventory.source_nutrient WHERE batch_id = $1`, report.BatchID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Errorf("nutrient rows in db: %d, want 2", count)
	}
	var status string
	if err := pool.QueryRow(ctx,
		`SELECT status FROM inventory.import_batch WHERE batch_id = $1`, report.BatchID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "completed" {
		t.Errorf("batch status %q", status)
	}
	// Batch row carries the machine-readable report.
	var reportJSON []byte
	if err := pool.QueryRow(ctx,
		`SELECT report FROM inventory.import_batch WHERE batch_id = $1`, report.BatchID).Scan(&reportJSON); err != nil {
		t.Fatal(err)
	}
	if !json.Valid(reportJSON) {
		t.Error("batch report column is not valid json")
	}
}

func TestImportIdempotent(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}

	zipPath := writeZip(t, brandedRows(brandedRow(2001, "111111111112", "IDEMPOTENT PRODUCT", "OWNER")))
	imp := New(pool)

	r1, err := imp.Import(ctx, Options{SourceType: "branded", ArchivePath: zipPath, Operator: "test"})
	if err != nil {
		t.Fatalf("first import: %v", err)
	}
	r2, err := imp.Import(ctx, Options{SourceType: "branded", ArchivePath: zipPath, Operator: "test"})
	if err != nil {
		t.Fatalf("second import: %v", err)
	}
	if r2.BatchID != r1.BatchID {
		t.Errorf("second run opened a new batch %d, want reuse of %d", r2.BatchID, r1.BatchID)
	}
	if !r2.AlreadyComplete {
		t.Error("second run should report AlreadyComplete")
	}
	var count int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM inventory.item_source WHERE batch_id = $1`, r1.BatchID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Errorf("rows after repeated import: %d, want exactly 1", count)
	}
}

func TestImportMalformedRows(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}

	rows := brandedRows(
		brandedRow(3001, "222222222222", "GOOD PRODUCT", "OWNER"),
		`{"gtinUpc":"333333333333","description":"NO FDC ID"}`, // malformed: missing fdcId
	)
	report, err := New(pool).Import(ctx, Options{SourceType: "branded", ArchivePath: writeZip(t, rows), Operator: "test"})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if report.RowsStaged != 1 || report.RowsRejected != 1 {
		t.Errorf("staged/rejected = %d/%d, want 1/1", report.RowsStaged, report.RowsRejected)
	}
	if report.ConflictsByType["malformed_row"] != 1 {
		t.Errorf("malformed_row conflicts: %d", report.ConflictsByType["malformed_row"])
	}
	var conflictCount int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM inventory.import_conflict WHERE batch_id = $1 AND conflict_type = 'malformed_row'`,
		report.BatchID).Scan(&conflictCount); err != nil {
		t.Fatal(err)
	}
	if conflictCount != 1 {
		t.Errorf("conflict rows in db: %d, want 1", conflictCount)
	}
}

func TestImportConflictDetection(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}

	rows := brandedRows(
		brandedRow(4001, "444444444444", "DUP PRODUCT ONE", "OWNER"),
		brandedRow(4002, "444444444444", "DUP PRODUCT TWO", "OWNER"),        // gtin_duplicate
		brandedRow(4003, "NOT-A-GTIN", "BAD GTIN PRODUCT", "OWNER"),         // gtin_nonnumeric
		brandedRow(4004, "555555555555", strings.Repeat("X", 250), "OWNER"), // overlong_field
	)
	report, err := New(pool).Import(ctx, Options{SourceType: "branded", ArchivePath: writeZip(t, rows), Operator: "test"})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	// All four rows stage — conflicts flag data, they don't reject it.
	if report.RowsStaged != 4 {
		t.Errorf("staged %d, want 4", report.RowsStaged)
	}
	for typ, want := range map[string]int64{"gtin_duplicate": 1, "gtin_nonnumeric": 1, "overlong_field": 1} {
		if report.ConflictsByType[typ] != want {
			t.Errorf("%s conflicts = %d, want %d", typ, report.ConflictsByType[typ], want)
		}
	}
}

func TestImportUPCOverlapVsCollision(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}

	// Seed a catalog row whose barcode matches an incoming FDC row.
	var categoryID int64
	if err := pool.QueryRow(ctx, `SELECT category_id FROM inventory.category LIMIT 1`).Scan(&categoryID); err != nil {
		t.Fatalf("need a seeded category: %v", err)
	}
	var existingID int64
	err = pool.QueryRow(ctx,
		`INSERT INTO inventory.item (name, brand_id, upc12, category_id, unit_id, created_by)
		 VALUES ('EXISTING SALT PRODUCT', NULL, '024600010230', $1,
		         (SELECT unit_id FROM inventory.unit WHERE name = 'each'), 'fdcimport-test')
		 RETURNING item_id`, categoryID).Scan(&existingID)
	if err != nil {
		t.Fatalf("seed item: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM inventory.item WHERE item_id = $1`, existingID)
	})

	rows := brandedRows(
		// Name shares token "salt" — same product, overlap (enrichment candidate).
		brandedRow(5001, "024600010230", "SALT IODIZED TABLE", "OWNER"),
		// Different barcode, but seeded to collide with nothing — control row.
		brandedRow(5002, "024600010231", "SOMETHING ELSE ENTIRELY", "OWNER"),
	)
	report, err := New(pool).Import(ctx, Options{SourceType: "branded", ArchivePath: writeZip(t, rows), Operator: "test"})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if report.OverlapMatches != 1 {
		t.Errorf("overlap matches %d, want 1", report.OverlapMatches)
	}
	if report.ConflictsByType["upc_collision"] != 0 {
		t.Errorf("unexpected collision conflicts: %d", report.ConflictsByType["upc_collision"])
	}
}

func TestImportResume(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}

	zipPath := writeZip(t, brandedRows(
		brandedRow(6001, "666666666661", "RESUME ONE", "OWNER"),
		brandedRow(6002, "666666666662", "RESUME TWO", "OWNER"),
		brandedRow(6003, "666666666663", "RESUME THREE", "OWNER"),
	))
	imp := New(pool)

	// Simulate a crashed first run: batch row exists, first row staged,
	// cursor at row 1, status 'failed'.
	r1, err := imp.Import(ctx, Options{SourceType: "branded", ArchivePath: zipPath, Operator: "test", ChunkSize: 1})
	if err != nil {
		t.Fatalf("initial import: %v", err)
	}
	// Rewind reality: pretend only row 1 committed and the run died.
	if _, err := pool.Exec(ctx,
		`UPDATE inventory.import_batch SET status = 'failed', resume_after_row = 1, completed_at = NULL, report = NULL
		 WHERE batch_id = $1`, r1.BatchID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`DELETE FROM inventory.item_source WHERE batch_id = $1 AND row_index > 1`, r1.BatchID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`DELETE FROM inventory.source_nutrient WHERE batch_id = $1 AND fdc_id > 6001`, r1.BatchID); err != nil {
		t.Fatal(err)
	}

	// Resume: rows before the cursor must not duplicate.
	r2, err := imp.Import(ctx, Options{SourceType: "branded", ArchivePath: zipPath, Operator: "test", ChunkSize: 1})
	if err != nil {
		t.Fatalf("resume import: %v", err)
	}
	if !r2.Resumed || r2.ResumedFromRow != 1 {
		t.Errorf("resumed=%v from=%d, want true/1", r2.Resumed, r2.ResumedFromRow)
	}
	if r2.BatchID != r1.BatchID {
		t.Errorf("resume opened new batch %d, want reuse of %d", r2.BatchID, r1.BatchID)
	}
	var count int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM inventory.item_source WHERE batch_id = $1`, r1.BatchID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 3 {
		t.Errorf("staged rows after resume: %d, want exactly 3 (no duplicates)", count)
	}
	var nutrientCount int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM inventory.source_nutrient WHERE batch_id = $1`, r1.BatchID).Scan(&nutrientCount); err != nil {
		t.Fatal(err)
	}
	if nutrientCount != 3 {
		t.Errorf("nutrient rows after resume: %d, want exactly 3", nutrientCount)
	}
}

func TestImportSRLegacy(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}

	payload := `{"SRFoods":[{
		"fdcId":7001,"dataType":"SR Legacy","description":"Butter, salted","ndbNumber":1001,
		"foodCategory":{"id":1,"code":"0100","description":"Dairy and Egg Products"},
		"publicationDate":"2019-04-01",
		"foodNutrients":[{"amount":717,"nutrient":{"id":1008,"number":"208","name":"Energy","unitName":"kcal"}}],
		"foodPortions":[{"amount":1,"gramWeight":14.2,"portionDescription":"tbsp","measureUnit":{"name":"tbsp","abbreviation":"tbsp"}}]
	}]}`
	report, err := New(pool).Import(ctx, Options{SourceType: "srlegacy", ArchivePath: writeZip(t, payload), Operator: "test"})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if report.RowsStaged != 1 {
		t.Fatalf("staged %d, want 1", report.RowsStaged)
	}
	if report.PortionRows != 1 || report.NutrientRows != 1 {
		t.Errorf("portions/nutrients = %d/%d, want 1/1", report.PortionRows, report.NutrientRows)
	}
	var dataType, category string
	if err := pool.QueryRow(ctx,
		`SELECT data_type, food_category FROM inventory.ingredient_source WHERE batch_id = $1 AND fdc_id = 7001`,
		report.BatchID).Scan(&dataType, &category); err != nil {
		t.Fatal(err)
	}
	if dataType != "SR Legacy" || category != "Dairy and Egg Products" {
		t.Errorf("staged type/category = %q/%q", dataType, category)
	}
	var gramWeight float64
	if err := pool.QueryRow(ctx,
		`SELECT gram_weight FROM inventory.source_portion WHERE batch_id = $1 AND fdc_id = 7001`,
		report.BatchID).Scan(&gramWeight); err != nil {
		t.Fatal(err)
	}
	if gramWeight != 14.2 {
		t.Errorf("portion gram weight %v, want 14.2", gramWeight)
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}

	zipPath := writeZip(t, brandedRows(brandedRow(8001, "888888888888", "DRY RUN PRODUCT", "OWNER")))
	report, err := New(pool).Import(ctx, Options{SourceType: "branded", ArchivePath: zipPath, Operator: "test", DryRun: true})
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if report.RowsStaged != 1 {
		t.Errorf("dry run staged count %d — detection should still count", report.RowsStaged)
	}
	if report.BatchID != 0 {
		t.Errorf("dry run opened batch %d — must write nothing", report.BatchID)
	}
	var count int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM inventory.item_source WHERE fdc_id = 8001`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Errorf("dry run wrote %d source rows", count)
	}
	var batches int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM inventory.import_batch WHERE archive_sha256 = $1`, report.ArchiveSHA256).Scan(&batches); err != nil {
		t.Fatal(err)
	}
	if batches != 0 {
		t.Errorf("dry run created %d batch rows", batches)
	}
}
