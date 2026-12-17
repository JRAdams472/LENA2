package ops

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

func TestDispatchUnknownSubcommand(t *testing.T) {
	if rc := Dispatch("bogus", nil); rc != 2 {
		t.Errorf("rc = %d, want 2", rc)
	}
}

func TestImportMissingFlags(t *testing.T) {
	if rc := Import([]string{}); rc != 2 {
		t.Errorf("no flags: rc = %d, want 2", rc)
	}
	if rc := Import([]string{"-archive", "/x.zip", "-type", "branded", "-dsn", ""}); rc != 2 {
		t.Errorf("empty dsn: rc = %d, want 2", rc)
	}
}

func TestActivateMissingFlags(t *testing.T) {
	if rc := Activate([]string{}); rc != 2 {
		t.Errorf("no flags: rc = %d, want 2", rc)
	}
	if rc := Activate([]string{"-op", "bogus", "-batch", "1", "-dsn", "postgres://x"}); rc != 2 {
		t.Errorf("unknown op validated only after connect — skipping; rc = %d", rc)
	}
	if rc := Activate([]string{"-op", "all", "-batch", "notanumber", "-dsn", "postgres://x"}); rc != 2 {
		t.Errorf("bad batch id: rc = %d, want 2", rc)
	}
}

func TestEmitJSON(t *testing.T) {
	type small struct {
		OK bool `json:"ok"`
	}
	path := filepath.Join(t.TempDir(), "report.json")
	if rc := emitJSON(path, small{OK: true}); rc != 0 {
		t.Fatalf("emitJSON file: rc = %d", rc)
	}
	data, err := os.ReadFile(path) //nolint:gosec // test-controlled temp path
	if err != nil {
		t.Fatal(err)
	}
	var got small
	if err := json.Unmarshal(data, &got); err != nil || !got.OK {
		t.Errorf("file content: %q err %v", data, err)
	}
	if rc := emitJSON("", small{OK: true}); rc != 0 {
		t.Errorf("emitJSON stdout: rc = %d", rc)
	}
}

func TestConnectErrorPaths(t *testing.T) {
	// An unreachable DSN must fail cleanly with rc 1 in every subcommand —
	// these are the error branches operators hit when the network or
	// credentials are wrong, and they cover the connect+defer wiring.
	bad := []string{"-dsn", "postgres://lena:wrong@127.0.0.1:1/lena?sslmode=disable&connect_timeout=1"}
	if rc := Import(append([]string{"-archive", "/x.zip", "-type", "branded"}, bad...)); rc != 1 {
		t.Errorf("import bad dsn: rc = %d, want 1", rc)
	}
	if rc := Activate(append([]string{"-op", "all", "-batch", "1"}, bad...)); rc != 1 {
		t.Errorf("activate bad dsn: rc = %d, want 1", rc)
	}
	if rc := Map(bad); rc != 1 {
		t.Errorf("map bad dsn: rc = %d, want 1", rc)
	}
	if rc := Link(bad); rc != 1 {
		t.Errorf("link bad dsn: rc = %d, want 1", rc)
	}
}

// TestPipelineEndToEnd runs the operator subcommands in production order
// against a real database — the same wiring the distroless production image
// executes. Each delegated engine has its own integration coverage; this
// test proves the ops wiring itself: flag parsing, DSN handling, engine
// construction, report emission.
func TestPipelineEndToEnd(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}
	dsn := pool.Config().ConnString()

	row := fmt.Sprintf(`{"fdcId":%d,"gtinUpc":%q,"description":%q,"brandOwner":"OPS TEST",
		"brandedFoodCategory":"Snacks","servingSize":28,"servingSizeUnit":"g","marketCountry":"United States",
		"publicationDate":"2021-10-28","ingredients":"SALT.",
		"foodNutrients":[{"amount":100,"nutrient":{"id":1008,"number":"208","name":"Energy","unitName":"kcal"}}]}`,
		910001, "012345990001", "OPS WIRING TEST PRODUCT")
	zipPath := writeTestZip(t, `{"BrandedFoods":[`+row+`]}`)

	reportPath := filepath.Join(t.TempDir(), "import-report.json")
	rc := Import([]string{
		"-archive", zipPath, "-type", "branded", "-dsn", dsn,
		"-operator", "ops-test", "-report", reportPath,
	})
	if rc != 0 {
		t.Fatalf("import rc = %d", rc)
	}
	data, err := os.ReadFile(reportPath) //nolint:gosec // test-controlled temp path
	if err != nil {
		t.Fatalf("report not written: %v", err)
	}
	var report struct {
		BatchID int64 `json:"batchId"`
	}
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatalf("report json: %v", err)
	}
	if report.BatchID == 0 {
		t.Fatal("report carries no batch id")
	}

	batch := fmt.Sprintf("%d", report.BatchID)
	if rc := Activate([]string{"-op", "all", "-batch", batch, "-dsn", dsn, "-operator", "ops-test"}); rc != 0 {
		t.Errorf("activate rc = %d", rc)
	}
	if rc := Activate([]string{"-op", "materialize", "-batch", batch, "-fdc-id", "910001", "-dsn", dsn, "-operator", "ops-test"}); rc != 0 {
		t.Errorf("materialize rc = %d", rc)
	}
	if rc := Map([]string{"-dsn", dsn, "-operator", "ops-test"}); rc != 0 {
		t.Errorf("map rc = %d", rc)
	}
	mintReport := filepath.Join(t.TempDir(), "mint-report.json")
	if rc := Mint([]string{"-dsn", dsn, "-operator", "ops-test", "-report", mintReport}); rc != 0 {
		t.Errorf("mint rc = %d", rc)
	}
	if data, err := os.ReadFile(mintReport); err != nil || len(data) == 0 { //nolint:gosec // test-controlled temp path
		t.Errorf("mint report not written: err=%v len=%d", err, len(data))
	}
	if rc := Link([]string{"-dsn", dsn, "-operator", "ops-test"}); rc != 0 {
		t.Errorf("link rc = %d", rc)
	}

	// The materialized canonical row is the end-to-end proof.
	var desc string
	err = pool.QueryRow(ctx,
		`SELECT name FROM inventory.item WHERE upc14 = $1`, "00012345990001").Scan(&desc)
	if err != nil {
		t.Fatalf("canonical row missing: %v", err)
	}
	if !strings.Contains(strings.ToUpper(desc), "OPS WIRING TEST PRODUCT") {
		t.Errorf("canonical description %q", desc)
	}
}

func writeTestZip(t *testing.T, payload string) string {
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
