package bff

import (
	"context"
	"strconv"
	"time"

	graphql "github.com/graph-gophers/graphql-go"

	"github.com/JRAdams472/LENA2/internal/inventory"
)

// itemLinkReviewResolver renders one row of the P5 linking review queue.
type itemLinkReviewResolver struct {
	row inventory.ItemLinkReview
}

func (r *itemLinkReviewResolver) ItemID() graphql.ID {
	return graphql.ID(strconv.FormatInt(r.row.ItemID, 10))
}
func (r *itemLinkReviewResolver) ItemName() string  { return r.row.ItemName }
func (r *itemLinkReviewResolver) BrandName() string { return r.row.BrandName }
func (r *itemLinkReviewResolver) Reason() string    { return r.row.Reason }
func (r *itemLinkReviewResolver) CreatedAt() string {
	return r.row.CreatedAt.UTC().Format(time.RFC3339)
}
func (r *itemLinkReviewResolver) Candidates() []*itemLinkCandidateResolver {
	out := make([]*itemLinkCandidateResolver, len(r.row.Candidates))
	for i, c := range r.row.Candidates {
		out[i] = &itemLinkCandidateResolver{c: c}
	}
	return out
}

type itemLinkCandidateResolver struct {
	c inventory.ItemLinkCandidate
}

func (r *itemLinkCandidateResolver) IngredientID() graphql.ID {
	return graphql.ID(strconv.FormatInt(r.c.IngredientID, 10))
}
func (r *itemLinkCandidateResolver) Name() string { return r.c.Name }

// ItemLinkReviews lists the linking review queue — admin only. Rows the
// deterministic linker refused to decide wait here for human resolution.
func (r *Resolver) ItemLinkReviews(ctx context.Context) ([]*itemLinkReviewResolver, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return nil, err
	}
	rows, err := r.InventoryService.ListItemLinkReviews(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*itemLinkReviewResolver, len(rows))
	for i, row := range rows {
		out[i] = &itemLinkReviewResolver{row: row}
	}
	return out, nil
}

// ResolveItemLinkReview is the human decision on one queue row: an
// ingredient id accepts (writing the catalog link with admin
// provenance), null dismisses the row as not-linkable.
func (r *Resolver) ResolveItemLinkReview(ctx context.Context, args struct {
	ItemID       graphql.ID
	IngredientID *graphql.ID
}) (bool, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return false, err
	}
	itemID, err := parseID(string(args.ItemID))
	if err != nil {
		return false, err
	}
	var ingredientID *int64
	if args.IngredientID != nil {
		v, err := parseID(string(*args.IngredientID))
		if err != nil {
			return false, err
		}
		ingredientID = &v
	}
	if err := r.InventoryService.ResolveItemLinkReview(ctx, itemID, ingredientID, u.Email); err != nil {
		return false, err
	}
	return true, nil
}
