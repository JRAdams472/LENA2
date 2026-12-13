package fdcactivate

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/JRAdams472/LENA2/internal/testutil"
)

// TestMigration0065Reversibility proves the activation migration applies,
// rolls back, and re-applies cleanly on top of the full migrated schema.
func TestMigration0065Reversibility(t *testing.T) {
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}

	root := migrationDir(t)
	up, err := os.ReadFile(filepath.Join(root, "0065_catalog_activation.up.sql")) //nolint:gosec // repo-relative fixture path
	if err != nil {
		t.Fatal(err)
	}
	down, err := os.ReadFile(filepath.Join(root, "0065_catalog_activation.down.sql")) //nolint:gosec // repo-relative fixture path
	if err != nil {
		t.Fatal(err)
	}

	columns := []struct{ table, column string }{
		{"item", "classification"},
		{"item", "classified_at"},
		{"item", "deprecated_at"},
		{"item", "serving_size"},
		{"item", "serving_unit_id"},
		{"item", "household_serving_text"},
		{"item", "ingredients_statement"},
		{"item_source", "activation"},
		{"item_source", "activated_at"},
	}
	exists := func(table, column string) bool {
		var n int
		if err := pool.QueryRow(ctx,
			`SELECT count(*) FROM information_schema.columns
			 WHERE table_schema = 'inventory' AND table_name = $1 AND column_name = $2`, table, column).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}

	for _, c := range columns {
		if !exists(c.table, c.column) {
			t.Fatalf("inventory.%s.%s missing after up migration", c.table, c.column)
		}
	}

	if _, err := pool.Exec(ctx, string(down)); err != nil {
		t.Fatalf("down migration: %v", err)
	}
	for _, c := range columns {
		if exists(c.table, c.column) {
			t.Errorf("inventory.%s.%s survived down migration", c.table, c.column)
		}
	}

	if _, err := pool.Exec(ctx, string(up)); err != nil {
		t.Fatalf("re-applied up migration: %v", err)
	}
	for _, c := range columns {
		if !exists(c.table, c.column) {
			t.Errorf("inventory.%s.%s missing after re-applied up migration", c.table, c.column)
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
		candidate := filepath.Join(dir, "migrations", "0065_catalog_activation.up.sql")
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
