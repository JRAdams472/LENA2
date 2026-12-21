package recipe

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/JRAdams472/LENA2/internal/platform/domainerr"
	"github.com/JRAdams472/LENA2/internal/recipe/sqlc"
)

// Edit-proposal statuses (LEN-258). The lifecycle mirrors the submission
// pipeline: pending until an admin decides, rescinded when the proposer
// pulls it back first.
const (
	ProposalStatusPending   = "pending"
	ProposalStatusApproved  = "approved"
	ProposalStatusRejected  = "rejected"
	ProposalStatusRescinded = "rescinded"
)

// EditProposalItem is one proposed ingredient line. Display names are
// denormalized into the payload at proposal time so the admin review
// surface renders self-contained even if catalog rows are later merged
// or renamed; the ids remain authoritative for the apply.
type EditProposalItem struct {
	ItemID       *int64  `json:"itemId,omitempty"`
	IngredientID *int64  `json:"ingredientId,omitempty"`
	DisplayName  string  `json:"displayName"`
	Quantity     float64 `json:"quantity"`
	UnitID       int64   `json:"unitId"`
	UnitName     string  `json:"unitName"`
	SectionName  string  `json:"section,omitempty"`
	DisplayOrder int32   `json:"displayOrder,omitempty"`
	Notes        string  `json:"notes,omitempty"`
	IsOptional   bool    `json:"isOptional,omitempty"`
}

// EditProposalStep is one proposed instruction step.
type EditProposalStep struct {
	StepNumber          int32  `json:"stepNumber"`
	Instruction         string `json:"instruction"`
	DurationMinutes     *int32 `json:"durationMinutes,omitempty"`
	StepType            string `json:"stepType,omitempty"`
	IsPassive           bool   `json:"isPassive,omitempty"`
	DependsOnStepNumber *int32 `json:"dependsOnStepNumber,omitempty"`
	Appliance           string `json:"appliance,omitempty"`
}

// EditProposalPayload snapshots the full proposed recipe content in the
// shape UpdateRecipeWithChildren consumes. Approval applies it verbatim —
// the proposal is pre-validated at creation time, so the apply path only
// re-validates referential integrity.
type EditProposalPayload struct {
	Name            string             `json:"name"`
	Description     string             `json:"description,omitempty"`
	Servings        *int32             `json:"servings,omitempty"`
	PrepTimeMinutes *int32             `json:"prepTimeMinutes,omitempty"`
	CookTimeMinutes *int32             `json:"cookTimeMinutes,omitempty"`
	CategoryIDs     []int64            `json:"categoryIds,omitempty"`
	Items           []EditProposalItem `json:"items"`
	Steps           []EditProposalStep `json:"steps"`
}

// ToRecipeChildren converts the payload into the service write shapes for
// the approval apply path.
func (p EditProposalPayload) ToRecipeChildren() (items []RecipeItem, steps []RecipeStep) {
	items = make([]RecipeItem, 0, len(p.Items))
	for i, pi := range p.Items {
		order := pi.DisplayOrder
		if order == 0 {
			order = int32(i + 1)
		}
		items = append(items, RecipeItem{
			ItemID:       pi.ItemID,
			IngredientID: pi.IngredientID,
			Quantity:     pi.Quantity,
			UnitID:       pi.UnitID,
			SectionName:  pi.SectionName,
			DisplayOrder: order,
			Notes:        pi.Notes,
			IsOptional:   pi.IsOptional,
		})
	}
	steps = make([]RecipeStep, 0, len(p.Steps))
	for _, ps := range p.Steps {
		steps = append(steps, RecipeStep{
			StepNumber:          ps.StepNumber,
			Instruction:         ps.Instruction,
			DurationMinutes:     ps.DurationMinutes,
			StepType:            ps.StepType,
			IsPassive:           ps.IsPassive,
			DependsOnStepNumber: ps.DependsOnStepNumber,
			Appliance:           ps.Appliance,
		})
	}
	return items, steps
}

// EditProposal is a member's proposed upstream fix for a public recipe.
type EditProposal struct {
	ProposalID       int64
	RecipeID         int64
	HouseholdID      int64
	ProposedByUserID int64
	Status           string
	Note             string
	Payload          EditProposalPayload
	RejectionReason  string
	ReviewedByUserID *int64
	ReviewedAt       *time.Time
	CreatedAt        time.Time
}

func toEditProposal(row sqlc.RecipeEditProposal) (EditProposal, error) {
	p := EditProposal{
		ProposalID:       row.ProposalID,
		RecipeID:         row.RecipeID,
		HouseholdID:      row.HouseholdID,
		ProposedByUserID: row.ProposedByUserID,
		Status:           row.Status,
		Note:             row.Note,
		CreatedAt:        row.CreatedAt,
	}
	if row.RejectionReason.Valid {
		p.RejectionReason = row.RejectionReason.String
	}
	if row.ReviewedByUserID.Valid {
		id := row.ReviewedByUserID.Int64
		p.ReviewedByUserID = &id
	}
	if row.ReviewedAt.Valid {
		t := row.ReviewedAt.Time
		p.ReviewedAt = &t
	}
	if err := json.Unmarshal(row.Payload, &p.Payload); err != nil {
		return p, fmt.Errorf("decode edit proposal %d payload: %w", row.ProposalID, err)
	}
	return p, nil
}

// CreateEditProposal stores a validated proposal payload.
func (s *Service) CreateEditProposal(ctx context.Context, recipeID, householdID, userID int64, note string, payload EditProposalPayload) (EditProposal, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return EditProposal{}, fmt.Errorf("encode edit proposal payload: %w", err)
	}
	row, err := s.q.CreateEditProposal(ctx, sqlc.CreateEditProposalParams{
		RecipeID:         recipeID,
		HouseholdID:      householdID,
		ProposedByUserID: userID,
		Note:             note,
		Payload:          raw,
	})
	if err != nil {
		return EditProposal{}, fmt.Errorf("create edit proposal: %w", domainerr.FromStorage(err))
	}
	return toEditProposal(row)
}

// GetEditProposalByID fetches one proposal regardless of status.
func (s *Service) GetEditProposalByID(ctx context.Context, proposalID int64) (EditProposal, error) {
	row, err := s.q.GetEditProposalByID(ctx, proposalID)
	if err != nil {
		return EditProposal{}, fmt.Errorf("get edit proposal %d: %w", proposalID, domainerr.FromStorage(err))
	}
	return toEditProposal(row)
}

// ListPendingEditProposals is the admin review queue, oldest first.
func (s *Service) ListPendingEditProposals(ctx context.Context) ([]EditProposal, error) {
	rows, err := s.q.ListPendingEditProposals(ctx)
	if err != nil {
		return nil, fmt.Errorf("list pending edit proposals: %w", err)
	}
	out := make([]EditProposal, 0, len(rows))
	for _, row := range rows {
		p, err := toEditProposal(row)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// ListEditProposalsByUser is a member's own proposal history, newest first.
func (s *Service) ListEditProposalsByUser(ctx context.Context, userID int64) ([]EditProposal, error) {
	rows, err := s.q.ListEditProposalsByUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list edit proposals by user: %w", err)
	}
	out := make([]EditProposal, 0, len(rows))
	for _, row := range rows {
		p, err := toEditProposal(row)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// ListPendingEditProposalsForRecipe feeds the review section on the
// canonical recipe's detail page.
func (s *Service) ListPendingEditProposalsForRecipe(ctx context.Context, recipeID int64) ([]EditProposal, error) {
	rows, err := s.q.ListPendingEditProposalsForRecipe(ctx, recipeID)
	if err != nil {
		return nil, fmt.Errorf("list pending edit proposals for recipe: %w", err)
	}
	out := make([]EditProposal, 0, len(rows))
	for _, row := range rows {
		p, err := toEditProposal(row)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// RescindEditProposal pulls a pending proposal back; scoped to the
// proposer so one member can never rescind another's.
func (s *Service) RescindEditProposal(ctx context.Context, proposalID, userID int64) error {
	n, err := s.q.RescindEditProposal(ctx, sqlc.RescindEditProposalParams{
		ProposalID:       proposalID,
		ProposedByUserID: userID,
	})
	if err != nil {
		return fmt.Errorf("rescind edit proposal: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("rescind edit proposal: %w", domainerr.ErrNotFound)
	}
	return nil
}

// ApproveEditProposal marks the proposal approved; the payload apply runs
// in the same transaction through the resolver's unit of work.
func (s *Service) ApproveEditProposal(ctx context.Context, proposalID, adminUserID int64) error {
	n, err := s.q.ApproveEditProposal(ctx, sqlc.ApproveEditProposalParams{
		ProposalID:       proposalID,
		ReviewedByUserID: pgtype.Int8{Int64: adminUserID, Valid: true},
	})
	if err != nil {
		return fmt.Errorf("approve edit proposal: %w", domainerr.FromStorage(err))
	}
	if n == 0 {
		return fmt.Errorf("approve edit proposal: %w", domainerr.ErrNotFound)
	}
	return nil
}

// RejectEditProposal returns the proposal to the proposer with feedback.
func (s *Service) RejectEditProposal(ctx context.Context, proposalID, adminUserID int64, reason string) error {
	n, err := s.q.RejectEditProposal(ctx, sqlc.RejectEditProposalParams{
		ProposalID:       proposalID,
		ReviewedByUserID: pgtype.Int8{Int64: adminUserID, Valid: true},
		RejectionReason:  textOrNull(reason),
	})
	if err != nil {
		return fmt.Errorf("reject edit proposal: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("reject edit proposal: %w", domainerr.ErrNotFound)
	}
	return nil
}
