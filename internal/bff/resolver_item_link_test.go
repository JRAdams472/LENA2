package bff

import (
	"testing"

	graphql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/JRAdams472/LENA2/internal/inventory"
)

func TestItemLinkReviewResolvers(t *testing.T) {
	t.Run("itemLinkReviews returns queue rows", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().ListItemLinkReviews(gomock.Any()).Return([]inventory.ItemLinkReview{
			{
				ItemID: 42, ItemName: "Harvest Eggs", BrandName: "Harvest",
				Reason: "weak_evidence",
				Candidates: []inventory.ItemLinkCandidate{
					{IngredientID: 7, Name: "eggs"},
				},
			},
		}, nil)
		r := &Resolver{InventoryService: inv}
		rows, err := r.ItemLinkReviews(invCtx())
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, graphql.ID("42"), rows[0].ItemID())
		assert.Equal(t, "Harvest Eggs", rows[0].ItemName())
		assert.Equal(t, "weak_evidence", rows[0].Reason())
		require.Len(t, rows[0].Candidates(), 1)
		assert.Equal(t, "eggs", rows[0].Candidates()[0].Name())
	})

	t.Run("itemLinkReviews forbidden for non-admin", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.ItemLinkReviews(invUserCtx())
		require.ErrorContains(t, err, "forbidden")
	})

	t.Run("resolveItemLinkReview accepts with ingredient", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().ResolveItemLinkReview(gomock.Any(), int64(42), invInt64Ptr(7), invTestEmail).Return(nil)
		r := &Resolver{InventoryService: inv}
		ok, err := r.ResolveItemLinkReview(invCtx(), struct {
			ItemID       graphql.ID
			IngredientID *graphql.ID
		}{ItemID: "42", IngredientID: gqlIDPtr("7")})
		require.NoError(t, err)
		assert.True(t, ok)
	})

	t.Run("resolveItemLinkReview dismisses with nil", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().ResolveItemLinkReview(gomock.Any(), int64(42), (*int64)(nil), invTestEmail).Return(nil)
		r := &Resolver{InventoryService: inv}
		ok, err := r.ResolveItemLinkReview(invCtx(), struct {
			ItemID       graphql.ID
			IngredientID *graphql.ID
		}{ItemID: "42"})
		require.NoError(t, err)
		assert.True(t, ok)
	})

	t.Run("resolveItemLinkReview forbidden for non-admin", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.ResolveItemLinkReview(invUserCtx(), struct {
			ItemID       graphql.ID
			IngredientID *graphql.ID
		}{ItemID: "42", IngredientID: gqlIDPtr("7")})
		require.ErrorContains(t, err, "forbidden")
	})
}
