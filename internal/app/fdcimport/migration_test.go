package fdcimport

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/JRAdams472/LENA2/internal/testutil"
)

// TestMigrationReversibility proves 0063 applies, rolls back, and
// re-applies cleanly on top of the full migrated schema — the acceptance
// gate for the staging model.
func TestMigrationReversibility(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}

	root := migrationDir(t)
	up, err := os.ReadFile(filepath.Join(root, "0063_fdc_import_staging.up.sql")) //nolint:gosec // repo-relative fixture path
	if err != nil {
		t.Fatal(err)
	}
	down, err := os.ReadFile(filepath.Join(root, "0063_fdc_import_staging.down.sql")) //nolint:gosec // repo-relative fixture path
	if err != nil {
		t.Fatal(err)
	}
	// Migration 0065 adds inventory.item.deprecated_by_batch referencing
	// import_batch — real rollback order is reverse-chronological, so the
	// later migration rolls back first.
	down65, err := os.ReadFile(filepath.Join(root, "0065_catalog_activation.down.sql")) //nolint:gosec // repo-relative fixture path
	if err != nil {
		t.Fatal(err)
	}
	up65, err := os.ReadFile(filepath.Join(root, "0065_catalog_activation.up.sql")) //nolint:gosec // repo-relative fixture path
	if err != nil {
		t.Fatal(err)
	}

	tables := []string{"import_batch", "item_source", "ingredient_source", "source_nutrient", "source_portion", "import_conflict"}
	exists := func(table string) bool {
		var n int
		if err := pool.QueryRow(ctx,
			`SELECT count(*) FROM information_schema.tables
			 WHERE table_schema = 'inventory' AND table_name = $1`, table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}

	// SharedTestDB applies all up migrations — tables must be present.
	for _, tbl := range tables {
		if !exists(tbl) {
			t.Fatalf("table inventory.%s missing after up migration", tbl)
		}
	}

	// Roll back in reverse-chronological order, as production would.
	if _, err := pool.Exec(ctx, string(down65)); err != nil {
		t.Fatalf("down 0065 migration: %v", err)
	}
	if _, err := pool.Exec(ctx, string(down)); err != nil {
		t.Fatalf("down migration: %v", err)
	}
	for _, tbl := range tables {
		if exists(tbl) {
			t.Errorf("table inventory.%s survived down migration", tbl)
		}
	}

	// Re-apply — must be clean, no leftover objects blocking recreation.
	if _, err := pool.Exec(ctx, string(up)); err != nil {
		t.Fatalf("re-applied up migration: %v", err)
	}
	if _, err := pool.Exec(ctx, string(up65)); err != nil {
		t.Fatalf("re-applied up 0065 migration: %v", err)
	}
	for _, tbl := range tables {
		if !exists(tbl) {
			t.Errorf("table inventory.%s missing after re-applied up migration", tbl)
		}
	}
}

func migrationDir(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		candidate := filepath.Join(dir, "migrations", "0063_fdc_import_staging.up.sql")
		if _, err := os.Stat(candidate); err == nil {
			return filepath.Join(dir, "migrations")
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("migrations directory not found walking up from test package")
		}
		dir = parent
	}
}
