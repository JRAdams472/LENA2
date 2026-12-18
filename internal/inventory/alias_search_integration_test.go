package inventory

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Alias-aware ingredient search (LEN-241): typed input matches
// inventory.ingredient_alias rows in addition to canonical names — EXISTS
// semantics, so a row matching on both name and alias still appears once,
// and exact-name hits rank above alias-only hits.

func TestAliasAwareIngredientSearchIntegration(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	ctx := context.Background()
	svc, pool := newIntegrationServiceWithPool(t, ctx)

	mkIngredient := func(name string) int64 {
		ing, _, err := svc.GetOrCreateIngredient(ctx, name, nil, nil, itBy)
		require.NoError(t, err)
		return ing.IngredientID
	}
	mkAlias := func(ingID int64, alias string) {
		_, err := pool.Exec(ctx,
			`INSERT INTO inventory.ingredient_alias (ingredient_id, alias, source, created_by)
			 VALUES ($1, $2, 'curated', 'integration-test')`, ingID, alias)
		require.NoError(t, err)
	}

	// "egg" is reachable only through its alias; "it large eggshell powder"
	// is a direct name hit for the search "it large eggs".
	eggID := mkIngredient("it alias egg")
	mkAlias(eggID, "it large eggs")
	nameHitID := mkIngredient("it large eggshell powder")
	// The name hit also carries a matching alias — it must still appear once.
	mkAlias(nameHitID, "it large eggs, shell-on")

	rank := RankParams{SearchTerms: []string{"it large eggs"}}

	t.Run("alias hit finds the ingredient and name hit ranks first", func(t *testing.T) {
		got, err := svc.SearchIngredients(ctx, "it large eggs", rank, "", false, 50, 0)
		require.NoError(t, err)

		positions := map[int64]int{}
		for i, ing := range got {
			positions[ing.IngredientID] = i
		}
		eggPos, eggFound := positions[eggID]
		namePos, nameFound := positions[nameHitID]
		assert.True(t, eggFound, "alias-only match should be found")
		assert.True(t, nameFound, "name match should be found")
		require.True(t, eggFound && nameFound)
		assert.Less(t, namePos, eggPos, "exact-name hit must rank above alias-only hit")
	})

	t.Run("no duplicates when both name and alias match", func(t *testing.T) {
		got, err := svc.SearchIngredients(ctx, "it large eggs", rank, "", false, 50, 0)
		require.NoError(t, err)
		count := 0
		for _, ing := range got {
			if ing.IngredientID == nameHitID {
				count++
			}
		}
		assert.Equal(t, 1, count, "row matching on both name and alias must appear exactly once")
	})

	t.Run("count agrees with the row scan", func(t *testing.T) {
		got, err := svc.SearchIngredients(ctx, "it large eggs", rank, "", false, 50, 0)
		require.NoError(t, err)
		n, err := svc.CountSearchIngredients(ctx, "it large eggs")
		require.NoError(t, err)
		assert.Equal(t, int64(len(got)), n)
	})

	t.Run("exact-name precision is unchanged", func(t *testing.T) {
		got, err := svc.SearchIngredients(ctx, "it alias egg", RankParams{SearchTerms: []string{"it alias egg"}}, "", false, 50, 0)
		require.NoError(t, err)
		require.NotEmpty(t, got)
		assert.Equal(t, eggID, got[0].IngredientID)
	})
}
