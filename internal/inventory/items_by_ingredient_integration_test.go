package inventory

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Ingredient-aware item pickers (LEN-240): the reverse lookup returns
// catalog rows linked to one ingredient, visibility-scoped like search —
// approved rows for everyone, a member's own pending submissions, never
// deprecated rows, never another member's pending rows.

func TestItemsByIngredientIntegration(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	ctx := context.Background()
	svc, pool := newIntegrationServiceWithPool(t, ctx)

	cat, err := svc.CreateCategory(ctx, "IT IBI Category", "", false, itBy)
	require.NoError(t, err)
	ing, _, err := svc.GetOrCreateIngredient(ctx, "it ibi matzo meal", nil, nil, itBy)
	require.NoError(t, err)

	mkItem := func(name string) Item {
		it, err := svc.CreateItem(ctx, Item{
			Name:       name,
			CategoryID: cat.CategoryID,
			UnitID:     unitID(t, ctx, svc, "g"),
			IsMetric:   true,
		}, itBy)
		require.NoError(t, err)
		return it
	}
	link := func(itemID int64) {
		_, err := pool.Exec(ctx,
			`UPDATE inventory.item SET ingredient_id = $1 WHERE item_id = $2`, ing.IngredientID, itemID)
		require.NoError(t, err)
	}

	linked := mkItem("IT IBI Linked Zebra")
	link(linked.ItemID)
	linkedA := mkItem("IT IBI Linked Alpha")
	link(linkedA.ItemID)
	unlinked := mkItem("IT IBI Unlinked")

	// Integration-created rows are approved by construction (submitted_by is
	// null). The seed user's own itemsByIngredient call should see both
	// linked rows in name order, and not the unlinked one.
	got, err := svc.ItemsByIngredient(ctx, 0, ing.IngredientID, 50)
	require.NoError(t, err)
	names := make([]string, 0, len(got))
	for _, it := range got {
		names = append(names, it.Name)
	}
	assert.Equal(t, []string{"IT IBI Linked Alpha", "IT IBI Linked Zebra"}, names)
	assert.NotContains(t, names, unlinked.Name)

	t.Run("deprecated rows are excluded", func(t *testing.T) {
		dep := mkItem("IT IBI Deprecated")
		link(dep.ItemID)
		_, err := pool.Exec(ctx,
			`UPDATE inventory.item SET deprecated_at = now() WHERE item_id = $1`, dep.ItemID)
		require.NoError(t, err)

		got, err := svc.ItemsByIngredient(ctx, 0, ing.IngredientID, 50)
		require.NoError(t, err)
		for _, it := range got {
			assert.NotEqual(t, dep.ItemID, it.ItemID)
		}
	})

	t.Run("another member's pending row is invisible, own pending row visible", func(t *testing.T) {
		mkUser := func(subject string) int64 {
			var id int64
			row := pool.QueryRow(ctx,
				`INSERT INTO identity.users (provider, external_subject, email, created_by)
				 VALUES ('it', $1, $2, 'integration-test') RETURNING user_id`, subject, subject+"@it.example")
			require.NoError(t, row.Scan(&id))
			return id
		}
		otherUser := mkUser("ibi-other")
		ownUser := mkUser("ibi-own")

		pending := mkItem("IT IBI Pending")
		link(pending.ItemID)
		// Pending + submitted by a different user — invisible to the caller.
		_, err := pool.Exec(ctx,
			`UPDATE inventory.item SET status = 'pending', submitted_by_user_id = $1 WHERE item_id = $2`, otherUser, pending.ItemID)
		require.NoError(t, err)

		got, err := svc.ItemsByIngredient(ctx, ownUser, ing.IngredientID, 50)
		require.NoError(t, err)
		for _, it := range got {
			assert.NotEqual(t, pending.ItemID, it.ItemID)
		}

		// Same row as the caller's own submission — visible.
		_, err = pool.Exec(ctx,
			`UPDATE inventory.item SET submitted_by_user_id = $1 WHERE item_id = $2`, ownUser, pending.ItemID)
		require.NoError(t, err)
		got, err = svc.ItemsByIngredient(ctx, ownUser, ing.IngredientID, 50)
		require.NoError(t, err)
		found := false
		for _, it := range got {
			if it.ItemID == pending.ItemID {
				found = true
			}
		}
		assert.True(t, found, "own pending submission should be visible")
	})
}
