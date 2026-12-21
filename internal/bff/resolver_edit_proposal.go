package bff

import (
	"context"
	"errors"
	"fmt"
	"strings"

	graphql "github.com/graph-gophers/graphql-go"

	"github.com/JRAdams472/LENA2/internal/household"
	"github.com/JRAdams472/LENA2/internal/platform/currentuser"
	"github.com/JRAdams472/LENA2/internal/platform/domainerr"
	"github.com/JRAdams472/LENA2/internal/recipe"
)

// Edit proposals (LEN-258): members propose upstream fixes to public
// canonical recipes. The proposal snapshots the full intended content
// (CreateRecipeInput shape) with display names denormalized in; approval
// applies the payload to the canonical recipe in place, exactly as if an
// admin had performed the edit — identity, meal slots, event copies, and
// grocery references all survive.

// editProposalResolver wraps one proposal row.
type editProposalResolver struct {
	inv      ItemReader
	rec      RecipeService
	up       UserPrefsService
	user     currentuser.User
	proposal recipe.EditProposal
	recipe   recipe.Recipe
	as       *allergySource
}

func (r *editProposalResolver) ID() graphql.ID {
	return graphql.ID(fmt.Sprintf("%d", r.proposal.ProposalID))
}

func (r *editProposalResolver) Recipe(ctx context.Context) (*recipeResolver, error) {
	return &recipeResolver{inv: r.inv, rec: r.rec, up: r.up, user: r.user, recipe: r.recipe, as: r.as}, nil
}

func (r *editProposalResolver) Status() string { return r.proposal.Status }

func (r *editProposalResolver) Note() string { return r.proposal.Note }

func (r *editProposalResolver) ProposedByUserID() graphql.ID {
	return graphql.ID(fmt.Sprintf("%d", r.proposal.ProposedByUserID))
}

func (r *editProposalResolver) CreatedAt() graphql.Time { return graphqlTime(r.proposal.CreatedAt) }

func (r *editProposalResolver) RejectionReason() *string {
	if r.proposal.RejectionReason == "" {
		return nil
	}
	return &r.proposal.RejectionReason
}

func (r *editProposalResolver) Name() string { return r.proposal.Payload.Name }

func (r *editProposalResolver) Description() *string {
	if r.proposal.Payload.Description == "" {
		return nil
	}
	return &r.proposal.Payload.Description
}

func (r *editProposalResolver) Servings() *int32 { return r.proposal.Payload.Servings }

func (r *editProposalResolver) PrepTimeMinutes() *int32 { return r.proposal.Payload.PrepTimeMinutes }

func (r *editProposalResolver) CookTimeMinutes() *int32 { return r.proposal.Payload.CookTimeMinutes }

type editProposalItemResolver struct {
	item recipe.EditProposalItem
}

func (r *editProposalItemResolver) ItemID() *graphql.ID {
	if r.item.ItemID == nil {
		return nil
	}
	id := graphql.ID(fmt.Sprintf("%d", *r.item.ItemID))
	return &id
}

func (r *editProposalItemResolver) IngredientID() *graphql.ID {
	if r.item.IngredientID == nil {
		return nil
	}
	id := graphql.ID(fmt.Sprintf("%d", *r.item.IngredientID))
	return &id
}

func (r *editProposalItemResolver) DisplayName() string { return r.item.DisplayName }
func (r *editProposalItemResolver) Quantity() float64   { return r.item.Quantity }
func (r *editProposalItemResolver) UnitName() string    { return r.item.UnitName }
func (r *editProposalItemResolver) Section() *string    { return optString(r.item.SectionName) }
func (r *editProposalItemResolver) DisplayOrder() int32 { return r.item.DisplayOrder }
func (r *editProposalItemResolver) Notes() *string      { return optString(r.item.Notes) }
func (r *editProposalItemResolver) IsOptional() bool    { return r.item.IsOptional }

func (r *editProposalResolver) Items() []*editProposalItemResolver {
	out := make([]*editProposalItemResolver, 0, len(r.proposal.Payload.Items))
	for i := range r.proposal.Payload.Items {
		out = append(out, &editProposalItemResolver{item: r.proposal.Payload.Items[i]})
	}
	return out
}

type editProposalStepResolver struct {
	step recipe.EditProposalStep
}

func (r *editProposalStepResolver) StepNumber() int32           { return r.step.StepNumber }
func (r *editProposalStepResolver) Instruction() string         { return r.step.Instruction }
func (r *editProposalStepResolver) DurationMinutes() *int32     { return r.step.DurationMinutes }
func (r *editProposalStepResolver) StepType() *string           { return optString(r.step.StepType) }
func (r *editProposalStepResolver) IsPassive() bool             { return r.step.IsPassive }
func (r *editProposalStepResolver) DependsOnStepNumber() *int32 { return r.step.DependsOnStepNumber }
func (r *editProposalStepResolver) Appliance() *string          { return optString(r.step.Appliance) }

func (r *editProposalResolver) Steps() []*editProposalStepResolver {
	out := make([]*editProposalStepResolver, 0, len(r.proposal.Payload.Steps))
	for i := range r.proposal.Payload.Steps {
		out = append(out, &editProposalStepResolver{step: r.proposal.Payload.Steps[i]})
	}
	return out
}

func optString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// resolveProposalTarget loads the canonical recipe a proposal targets.
func (r *Resolver) resolveProposalTarget(ctx context.Context, recipeID int64) (recipe.Recipe, error) {
	return r.RecipeService.GetRecipeByID(ctx, recipeID)
}

// denormalizeProposalNames fills displayName/unitName on payload items by
// batch-loading the referenced catalog rows. Item names win over
// ingredient names when both are present, mirroring the recipe detail
// page's display preference.
func (r *Resolver) denormalizeProposalNames(ctx context.Context, items []recipe.RecipeItem) ([]recipe.EditProposalItem, error) {
	itemIDs, ingredientIDs, unitIDs := []int64{}, []int64{}, []int64{}
	for _, it := range items {
		if it.ItemID != nil {
			itemIDs = append(itemIDs, *it.ItemID)
		}
		if it.IngredientID != nil {
			ingredientIDs = append(ingredientIDs, *it.IngredientID)
		}
		unitIDs = append(unitIDs, it.UnitID)
	}
	itemNames := map[int64]string{}
	if len(itemIDs) > 0 {
		rows, err := r.InventoryService.GetItemsByIDs(ctx, itemIDs)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			itemNames[row.ItemID] = row.Name
		}
	}
	ingredientNames := map[int64]string{}
	if len(ingredientIDs) > 0 {
		rows, err := r.InventoryService.GetIngredientsByIDs(ctx, ingredientIDs)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			ingredientNames[row.IngredientID] = row.Name
		}
	}
	unitNames := map[int64]string{}
	if len(unitIDs) > 0 {
		rows, err := r.InventoryService.GetUnitsByIDs(ctx, unitIDs)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			unitNames[row.UnitID] = row.Name
		}
	}
	out := make([]recipe.EditProposalItem, 0, len(items))
	for _, it := range items {
		name := ""
		if it.ItemID != nil {
			name = itemNames[*it.ItemID]
		}
		if name == "" && it.IngredientID != nil {
			name = ingredientNames[*it.IngredientID]
		}
		out = append(out, recipe.EditProposalItem{
			ItemID:       it.ItemID,
			IngredientID: it.IngredientID,
			DisplayName:  name,
			Quantity:     it.Quantity,
			UnitID:       it.UnitID,
			UnitName:     unitNames[it.UnitID],
			SectionName:  it.SectionName,
			DisplayOrder: it.DisplayOrder,
			Notes:        it.Notes,
			IsOptional:   it.IsOptional,
		})
	}
	return out, nil
}

// ProposeRecipeEdit submits a member's upstream fix proposal for a public
// recipe. The input carries the full intended content — the web flow
// pre-fills the editor with the canonical recipe, so what arrives is what
// the proposer wants the recipe to become.
func (r *Resolver) ProposeRecipeEdit(ctx context.Context, args struct {
	RecipeID graphql.ID
	Input    createRecipeInput
	Note     *string
}) (*editProposalResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.RecipeID))
	if err != nil {
		return nil, err
	}
	existing, err := r.RecipeService.GetRecipeByID(ctx, id)
	if err != nil {
		return nil, err
	}
	// Proposals target public canonical recipes only — household recipes
	// are edited directly by their owners, and a private row must never
	// confirm its existence to other households.
	if existing.HouseholdID != nil {
		return nil, badInputf("edit proposals apply to public recipes only")
	}
	if existing.Status != recipe.RecipeStatusApproved {
		return nil, badInputf("recipe %d is not a public recipe", id)
	}
	if s := args.Input.Servings; s != nil && *s <= 0 {
		return nil, badInputf(msgServingsPositive)
	}
	items, steps, err := parseRecipeChildren(ctx, r.InventoryService, args.Input.Items, args.Input.Steps)
	if err != nil {
		return nil, err
	}
	if err := r.screenRecipeText(args.Input); err != nil {
		return nil, err
	}
	categoryIDs, err := parseCategoryIDs(args.Input.CategoryIDs)
	if err != nil {
		return nil, err
	}
	propItems, err := r.denormalizeProposalNames(ctx, items)
	if err != nil {
		return nil, err
	}
	// Merge semantics mirror updateRecipe: empty scalar fields fall back
	// to the canonical current values, so the payload always carries the
	// full intended post-approval content.
	patch, err := mergeRecipePatch(existing, args.Input)
	if err != nil {
		return nil, err
	}
	payload := recipe.EditProposalPayload{
		Name:            patch.Name,
		Description:     patch.Description,
		Servings:        patch.Servings,
		PrepTimeMinutes: patch.PrepTimeMinutes,
		CookTimeMinutes: patch.CookTimeMinutes,
		CategoryIDs:     categoryIDs,
		Items:           propItems,
	}
	for _, st := range steps {
		payload.Steps = append(payload.Steps, recipe.EditProposalStep{
			StepNumber:          st.StepNumber,
			Instruction:         st.Instruction,
			DurationMinutes:     st.DurationMinutes,
			StepType:            st.StepType,
			IsPassive:           st.IsPassive,
			DependsOnStepNumber: st.DependsOnStepNumber,
			Appliance:           st.Appliance,
		})
	}
	note := strings.TrimSpace(derefString(args.Note))
	proposal, err := r.RecipeService.CreateEditProposal(ctx, id, u.HouseholdID, u.UserID, note, payload)
	if err != nil {
		return nil, err
	}
	return &editProposalResolver{inv: r.InventoryService, rec: r.RecipeService, up: r.UserPrefsService, user: u, proposal: proposal, recipe: existing, as: r.allergySrc(u)}, nil
}

// RescindRecipeEditProposal pulls the caller's own pending proposal back
// before an admin decides.
func (r *Resolver) RescindRecipeEditProposal(ctx context.Context, args struct{ ID graphql.ID }) (*editProposalResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	proposal, err := r.RecipeService.GetEditProposalByID(ctx, id)
	if err != nil {
		return nil, err
	}
	// Only the proposer may rescind — admins use reject instead.
	if proposal.ProposedByUserID != u.UserID {
		return nil, badInputf("only the proposer can rescind a proposal")
	}
	if err := r.RecipeService.RescindEditProposal(ctx, id, u.UserID); err != nil {
		if errors.Is(err, domainerr.ErrNotFound) {
			return nil, badInputf("proposal %d is not pending review", id)
		}
		return nil, err
	}
	updated, err := r.RecipeService.GetEditProposalByID(ctx, id)
	if err != nil {
		return nil, err
	}
	target, err := r.resolveProposalTarget(ctx, updated.RecipeID)
	if err != nil {
		return nil, err
	}
	return &editProposalResolver{inv: r.InventoryService, rec: r.RecipeService, up: r.UserPrefsService, user: u, proposal: updated, recipe: target, as: r.allergySrc(u)}, nil
}

// ApproveRecipeEditProposal applies the proposal payload to the canonical
// recipe in place and notifies the proposer — one transaction, so a failed
// apply (e.g. a name collision with another public recipe) never marks
// the proposal approved.
func (r *Resolver) ApproveRecipeEditProposal(ctx context.Context, args struct{ ID graphql.ID }) (*editProposalResolver, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	proposal, err := r.RecipeService.GetEditProposalByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if proposal.Status != recipe.ProposalStatusPending {
		return nil, badInputf("proposal %d is not pending review", id)
	}
	existing, err := r.RecipeService.GetRecipeByID(ctx, proposal.RecipeID)
	if err != nil {
		return nil, err
	}
	items, steps := proposal.Payload.ToRecipeChildren()
	patch := recipe.Recipe{
		Name:            proposal.Payload.Name,
		Description:     proposal.Payload.Description,
		Servings:        proposal.Payload.Servings,
		PrepTimeMinutes: proposal.Payload.PrepTimeMinutes,
		CookTimeMinutes: proposal.Payload.CookTimeMinutes,
		IsActive:        existing.IsActive,
	}
	err = r.unitOfWork().InTx(ctx, func(ctx context.Context) error {
		if err := r.RecipeService.UpdateRecipeWithChildren(ctx, proposal.RecipeID, patch, items, steps, u.Email); err != nil {
			return err
		}
		if proposal.Payload.CategoryIDs != nil {
			if err := r.RecipeService.SetRecipeCategories(ctx, proposal.RecipeID, proposal.Payload.CategoryIDs, u.Email); err != nil {
				return err
			}
		}
		if err := r.RecipeService.ApproveEditProposal(ctx, id, u.UserID); err != nil {
			return err
		}
		return r.notifyProposalDecision(ctx, proposal, existing.Name, u, household.KindRecipeProposalApproved, "")
	})
	if err != nil {
		if errors.Is(err, domainerr.ErrConflict) {
			return nil, &clientError{
				msg:  "a public recipe with that name already exists — edit the recipe name before approving this proposal",
				code: codeConflict,
			}
		}
		if errors.Is(err, domainerr.ErrNotFound) {
			return nil, badInputf("proposal %d is not pending review", id)
		}
		return nil, err
	}
	r.refreshEmbeddingAsync(proposal.RecipeID)
	updated, err := r.RecipeService.GetEditProposalByID(ctx, id)
	if err != nil {
		return nil, err
	}
	target, err := r.resolveProposalTarget(ctx, updated.RecipeID)
	if err != nil {
		return nil, err
	}
	return &editProposalResolver{inv: r.InventoryService, rec: r.RecipeService, up: r.UserPrefsService, user: u, proposal: updated, recipe: target, as: r.allergySrc(u)}, nil
}

// RejectRecipeEditProposal returns the proposal with the admin's feedback.
func (r *Resolver) RejectRecipeEditProposal(ctx context.Context, args struct {
	ID     graphql.ID
	Reason string
}) (*editProposalResolver, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	reason := strings.TrimSpace(args.Reason)
	if reason == "" {
		return nil, badInputf("rejection reason is required")
	}
	proposal, err := r.RecipeService.GetEditProposalByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if proposal.Status != recipe.ProposalStatusPending {
		return nil, badInputf("proposal %d is not pending review", id)
	}
	existing, err := r.RecipeService.GetRecipeByID(ctx, proposal.RecipeID)
	if err != nil {
		return nil, err
	}
	err = r.unitOfWork().InTx(ctx, func(ctx context.Context) error {
		if err := r.RecipeService.RejectEditProposal(ctx, id, u.UserID, reason); err != nil {
			return err
		}
		return r.notifyProposalDecision(ctx, proposal, existing.Name, u, household.KindRecipeProposalRejected, reason)
	})
	if err != nil {
		if errors.Is(err, domainerr.ErrNotFound) {
			return nil, badInputf("proposal %d is not pending review", id)
		}
		return nil, err
	}
	updated, err := r.RecipeService.GetEditProposalByID(ctx, id)
	if err != nil {
		return nil, err
	}
	target, err := r.resolveProposalTarget(ctx, updated.RecipeID)
	if err != nil {
		return nil, err
	}
	return &editProposalResolver{inv: r.InventoryService, rec: r.RecipeService, up: r.UserPrefsService, user: u, proposal: updated, recipe: target, as: r.allergySrc(u)}, nil
}

// notifyProposalDecision tells the proposal's author how the review
// ended — user-directed like the submission pipeline's notices, so
// active-household feed scoping can never hide it.
func (r *Resolver) notifyProposalDecision(ctx context.Context, proposal recipe.EditProposal, recipeName string, admin currentuser.User, kind household.NotificationKind, reason string) error {
	title := "Edit proposal approved: " + recipeName
	body := "Your proposed changes are now part of the public recipe — thank you for improving the catalog."
	if kind == household.KindRecipeProposalRejected {
		title = "Edit proposal rejected: " + recipeName
		body = reason
	}
	return r.HouseholdService.CreateRecipeNotification(ctx, proposal.ProposedByUserID, kind, nil, &admin.UserID, &proposal.RecipeID, title, body)
}

// PendingRecipeEditProposals is the admin review queue, oldest first.
func (r *Resolver) PendingRecipeEditProposals(ctx context.Context) ([]*editProposalResolver, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return nil, err
	}
	proposals, err := r.RecipeService.ListPendingEditProposals(ctx)
	if err != nil {
		return nil, err
	}
	return r.wrapProposals(ctx, u, proposals)
}

// MyRecipeEditProposals is the caller's own proposal history, newest
// first — the member-facing tracking surface.
func (r *Resolver) MyRecipeEditProposals(ctx context.Context) ([]*editProposalResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	proposals, err := r.RecipeService.ListEditProposalsByUser(ctx, u.UserID)
	if err != nil {
		return nil, err
	}
	return r.wrapProposals(ctx, u, proposals)
}

// RecipeEditProposalsForRecipe feeds the review section on the canonical
// recipe's detail page.
func (r *Resolver) RecipeEditProposalsForRecipe(ctx context.Context, args struct{ RecipeID graphql.ID }) ([]*editProposalResolver, error) {
	u, err := requireAdmin(ctx)
	if err != nil {
		return nil, err
	}
	recipeID, err := parseID(string(args.RecipeID))
	if err != nil {
		return nil, err
	}
	proposals, err := r.RecipeService.ListPendingEditProposalsForRecipe(ctx, recipeID)
	if err != nil {
		return nil, err
	}
	return r.wrapProposals(ctx, u, proposals)
}

func (r *Resolver) wrapProposals(ctx context.Context, u currentuser.User, proposals []recipe.EditProposal) ([]*editProposalResolver, error) {
	out := make([]*editProposalResolver, 0, len(proposals))
	for _, p := range proposals {
		target, err := r.resolveProposalTarget(ctx, p.RecipeID)
		if err != nil {
			return nil, err
		}
		out = append(out, &editProposalResolver{inv: r.InventoryService, rec: r.RecipeService, up: r.UserPrefsService, user: u, proposal: p, recipe: target, as: r.allergySrc(u)})
	}
	return out, nil
}
