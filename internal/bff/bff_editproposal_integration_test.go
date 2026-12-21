package bff

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/JRAdams472/LENA2/internal/testutil"
)

// runEditProposalTests proves the LEN-258 acceptance shape: a member
// proposes an upstream fix to a public recipe, the proposal lands in the
// admin review queue with denormalized display names, approval applies
// the payload to the canonical recipe in place (same id, content
// updated), rejection returns feedback to the proposer, and the proposer
// can rescind while pending. Permission probes cover non-proposer
// rescind, member access to admin endpoints, and proposals targeting
// household-private recipes.
func runEditProposalTests(t *testing.T, srv *httptest.Server, issuer *testutil.TestIssuer) {
	tokM := issuer.Token(t, "ep-m", "ep-m@example.com", "EP M")
	tokN := issuer.Token(t, "ep-n", "ep-n@example.com", "EP N")
	tokAdmin := issuer.Token(t, "ep-admin", "user-a@example.com", "EP Admin")

	for _, tok := range []string{tokM, tokN, tokAdmin} {
		status, _ := doGraphQL(t, srv, tok, `{ me { id } }`, nil)
		require.Equal(t, http.StatusOK, status)
	}

	// Seed: an ingredient and a public canonical recipe referencing it.
	status, gr := doGraphQL(t, srv, tokAdmin, `mutation Ing($input: CreateIngredientInput!) {
		createIngredient(input: $input) { id }
	}`, map[string]any{"input": map[string]any{"name": "EP Flour"}})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var ingRes struct {
		CreateIngredient struct {
			ID string `json:"id"`
		} `json:"createIngredient"`
	}
	decodeData(t, gr.Data, &ingRes)
	ingredientID := ingRes.CreateIngredient.ID
	require.NotEmpty(t, ingredientID)

	recipeInput := map[string]any{
		"name":     "EP Bread",
		"servings": 4,
		"items": []map[string]any{
			{"ingredientId": ingredientID, "quantity": 2, "unit": "cup"},
		},
		"steps": []map[string]any{
			{"stepNumber": 1, "instruction": "Mix"},
			{"stepNumber": 2, "instruction": "Bake"},
		},
	}
	status, gr = doGraphQL(t, srv, tokAdmin, `mutation CreateRecipe($input: CreateRecipeInput!) {
		createRecipe(input: $input) { id status householdId }
	}`, map[string]any{"input": recipeInput})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var recRes struct {
		Recipe struct {
			ID          string  `json:"id"`
			HouseholdID *string `json:"householdId"`
		} `json:"createRecipe"`
	}
	decodeData(t, gr.Data, &recRes)
	recipeID := recRes.Recipe.ID
	require.NotEmpty(t, recipeID)
	require.Nil(t, recRes.Recipe.HouseholdID, "admin-created recipes are public canonical")

	// --- member proposes an upstream fix: typo in step 2, quantity fix ---
	proposalInput := map[string]any{
		"name":     "EP Bread",
		"servings": 4,
		"items": []map[string]any{
			{"ingredientId": ingredientID, "quantity": 2.5, "unit": "cup"},
		},
		"steps": []map[string]any{
			{"stepNumber": 1, "instruction": "Mix"},
			{"stepNumber": 2, "instruction": "Bake at 350F"},
		},
	}
	status, gr = doGraphQL(t, srv, tokM, `mutation Propose($recipeId: ID!, $input: CreateRecipeInput!, $note: String) {
		proposeRecipeEdit(recipeId: $recipeId, input: $input, note: $note) {
			id status note
			name
			items { displayName quantity unitName }
			steps { stepNumber instruction }
			recipe { id name }
		}
	}`, map[string]any{"recipeId": recipeID, "input": proposalInput, "note": "quantity was off, added temp"})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var propRes struct {
		Proposal struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Note   string `json:"note"`
			Items  []struct {
				DisplayName string  `json:"displayName"`
				Quantity    float64 `json:"quantity"`
				UnitName    string  `json:"unitName"`
			} `json:"items"`
			Steps []struct {
				Instruction string `json:"instruction"`
			} `json:"steps"`
		} `json:"proposeRecipeEdit"`
	}
	decodeData(t, gr.Data, &propRes)
	proposalID := propRes.Proposal.ID
	require.NotEmpty(t, proposalID)
	assert.Equal(t, "pending", propRes.Proposal.Status)
	require.Len(t, propRes.Proposal.Items, 1)
	assert.Equal(t, "EP Flour", propRes.Proposal.Items[0].DisplayName, "display name denormalized into payload")
	assert.Equal(t, 2.5, propRes.Proposal.Items[0].Quantity)
	assert.NotEmpty(t, propRes.Proposal.Items[0].UnitName)
	require.Len(t, propRes.Proposal.Steps, 2)
	assert.Equal(t, "Bake at 350F", propRes.Proposal.Steps[1].Instruction)

	// --- the proposal lands in the admin review queue ---
	status, gr = doGraphQL(t, srv, tokAdmin, `{ pendingRecipeEditProposals { id note recipe { id } } }`, nil)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var queueRes struct {
		Queue []struct {
			ID     string `json:"id"`
			Recipe struct {
				ID string `json:"id"`
			} `json:"recipe"`
		} `json:"pendingRecipeEditProposals"`
	}
	decodeData(t, gr.Data, &queueRes)
	found := false
	for _, q := range queueRes.Queue {
		if q.ID == proposalID {
			found = true
			assert.Equal(t, recipeID, q.Recipe.ID)
		}
	}
	assert.True(t, found, "proposal must appear in the admin review queue")

	// --- one open proposal per (recipe, household): a second pending
	// proposal from the same household on the same recipe conflicts ---
	status, grErr := doGraphQLExpectErrors(t, srv, tokM, `mutation ProposeAgain($recipeId: ID!, $input: CreateRecipeInput!) {
		proposeRecipeEdit(recipeId: $recipeId, input: $input) { id }
	}`, map[string]any{"recipeId": recipeID, "input": proposalInput})
	require.Equal(t, http.StatusOK, status)
	require.NotEmpty(t, grErr.Errors, "duplicate pending proposal must conflict")

	// --- permission probes ---
	// Members cannot read the admin queue.
	status, grErr = doGraphQLExpectErrors(t, srv, tokM, `{ pendingRecipeEditProposals { id } }`, nil)
	require.Equal(t, http.StatusOK, status)
	require.NotEmpty(t, grErr.Errors, "admin queue must reject members")

	// The other member cannot rescind M's proposal.
	status, grErr = doGraphQLExpectErrors(t, srv, tokN, `mutation Rescind($id: ID!) {
		rescindRecipeEditProposal(id: $id) { id }
	}`, map[string]any{"id": proposalID})
	require.Equal(t, http.StatusOK, status)
	require.NotEmpty(t, grErr.Errors, "non-proposer rescind must fail")

	// Members cannot approve.
	status, grErr = doGraphQLExpectErrors(t, srv, tokM, `mutation Approve($id: ID!) {
		approveRecipeEditProposal(id: $id) { id }
	}`, map[string]any{"id": proposalID})
	require.Equal(t, http.StatusOK, status)
	require.NotEmpty(t, grErr.Errors, "member approve must fail")

	// Proposals cannot target household-private recipes: M creates one and
	// N's proposal against it is rejected (it is invisible to N).
	status, gr = doGraphQL(t, srv, tokM, `mutation CreateRecipe($input: CreateRecipeInput!) {
		createRecipe(input: $input) { id }
	}`, map[string]any{"input": map[string]any{
		"name": "EP Private", "items": []map[string]any{},
		"steps": []map[string]any{{"stepNumber": 1, "instruction": "x"}},
	}})
	require.Equal(t, http.StatusOK, status)
	var privRes struct {
		Recipe struct {
			ID string `json:"id"`
		} `json:"createRecipe"`
	}
	decodeData(t, gr.Data, &privRes)
	status, grErr = doGraphQLExpectErrors(t, srv, tokN, `mutation Propose($recipeId: ID!, $input: CreateRecipeInput!) {
		proposeRecipeEdit(recipeId: $recipeId, input: $input) { id }
	}`, map[string]any{"recipeId": privRes.Recipe.ID, "input": proposalInput})
	require.Equal(t, http.StatusOK, status)
	require.NotEmpty(t, grErr.Errors, "proposals against household recipes must fail")

	// --- my proposals: M sees their own history ---
	status, gr = doGraphQL(t, srv, tokM, `{ myRecipeEditProposals { id status note } }`, nil)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var mineRes struct {
		Mine []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"myRecipeEditProposals"`
	}
	decodeData(t, gr.Data, &mineRes)
	require.NotEmpty(t, mineRes.Mine)
	assert.Equal(t, proposalID, mineRes.Mine[0].ID)

	// --- approval applies the payload in place ---
	status, gr = doGraphQL(t, srv, tokAdmin, `mutation Approve($id: ID!) {
		approveRecipeEditProposal(id: $id) { id status }
	}`, map[string]any{"id": proposalID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var approveRes struct {
		Proposal struct {
			Status string `json:"status"`
		} `json:"approveRecipeEditProposal"`
	}
	decodeData(t, gr.Data, &approveRes)
	assert.Equal(t, "approved", approveRes.Proposal.Status)

	// The canonical recipe carries the proposed content — same id.
	status, gr = doGraphQL(t, srv, tokM, `query R($id: ID!) {
		recipe(id: $id) {
			id
			items(view: canonical) { quantity ingredient { name } }
			steps(view: canonical) { stepNumber instruction }
		}
	}`, map[string]any{"id": recipeID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var canonRes struct {
		Recipe struct {
			Items []struct {
				Quantity   float64 `json:"quantity"`
				Ingredient *struct {
					Name string `json:"name"`
				} `json:"ingredient"`
			} `json:"items"`
			Steps []struct {
				StepNumber  int32  `json:"stepNumber"`
				Instruction string `json:"instruction"`
			} `json:"steps"`
		} `json:"recipe"`
	}
	decodeData(t, gr.Data, &canonRes)
	require.Len(t, canonRes.Recipe.Items, 1)
	assert.Equal(t, 2.5, canonRes.Recipe.Items[0].Quantity, "proposed quantity applied to canonical")
	require.Len(t, canonRes.Recipe.Steps, 2)
	assert.Equal(t, "Bake at 350F", canonRes.Recipe.Steps[1].Instruction, "proposed step text applied")

	// The proposer's notification feed carries the approval.
	status, gr = doGraphQL(t, srv, tokM, `{ myNotifications { kind title body } }`, nil)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var notifRes struct {
		Notifs []struct {
			Kind  string  `json:"kind"`
			Title *string `json:"title"`
			Body  *string `json:"body"`
		} `json:"myNotifications"`
	}
	decodeData(t, gr.Data, &notifRes)
	foundNotif := false
	for _, n := range notifRes.Notifs {
		if n.Kind == "RECIPE_PROPOSAL_APPROVED" {
			foundNotif = true
			require.NotNil(t, n.Title)
			assert.Contains(t, *n.Title, "EP Bread")
		}
	}
	assert.True(t, foundNotif, "proposer must be notified of the approval")

	// --- reject + rescind cycles ---
	// Second proposal: rejected with feedback.
	propose := func() string {
		t.Helper()
		status, gr := doGraphQL(t, srv, tokM, `mutation Propose($recipeId: ID!, $input: CreateRecipeInput!) {
			proposeRecipeEdit(recipeId: $recipeId, input: $input) { id }
		}`, map[string]any{"recipeId": recipeID, "input": proposalInput})
		require.Equal(t, http.StatusOK, status)
		require.Empty(t, gr.Errors)
		var res struct {
			Proposal struct {
				ID string `json:"id"`
			} `json:"proposeRecipeEdit"`
		}
		decodeData(t, gr.Data, &res)
		return res.Proposal.ID
	}

	rejectID := propose()
	status, gr = doGraphQL(t, srv, tokAdmin, `mutation Reject($id: ID!, $reason: String!) {
		rejectRecipeEditProposal(id: $id, reason: $reason) { id status rejectionReason }
	}`, map[string]any{"id": rejectID, "reason": "2.5 cups is correct in the original test kitchen notes"})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var rejRes struct {
		Proposal struct {
			Status          string  `json:"status"`
			RejectionReason *string `json:"rejectionReason"`
		} `json:"rejectRecipeEditProposal"`
	}
	decodeData(t, gr.Data, &rejRes)
	assert.Equal(t, "rejected", rejRes.Proposal.Status)
	require.NotNil(t, rejRes.Proposal.RejectionReason)
	assert.Contains(t, *rejRes.Proposal.RejectionReason, "test kitchen")

	// Rejection notice landed.
	status, gr = doGraphQL(t, srv, tokM, `{ myNotifications { kind body } }`, nil)
	require.Equal(t, http.StatusOK, status)
	decodeData(t, gr.Data, &notifRes)
	foundNotif = false
	for _, n := range notifRes.Notifs {
		if n.Kind == "RECIPE_PROPOSAL_REJECTED" {
			foundNotif = true
			require.NotNil(t, n.Body)
			assert.Contains(t, *n.Body, "test kitchen")
		}
	}
	assert.True(t, foundNotif, "rejection feedback must reach the proposer")

	// Third proposal: rescinded by the proposer.
	rescindID := propose()
	status, gr = doGraphQL(t, srv, tokM, `mutation Rescind($id: ID!) {
		rescindRecipeEditProposal(id: $id) { id status }
	}`, map[string]any{"id": rescindID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var rescRes struct {
		Proposal struct {
			Status string `json:"status"`
		} `json:"rescindRecipeEditProposal"`
	}
	decodeData(t, gr.Data, &rescRes)
	assert.Equal(t, "rescinded", rescRes.Proposal.Status)

	// Terminal states are immutable: approving a rescinded proposal fails.
	status, grErr = doGraphQLExpectErrors(t, srv, tokAdmin, `mutation Approve($id: ID!) {
		approveRecipeEditProposal(id: $id) { id }
	}`, map[string]any{"id": rescindID})
	require.Equal(t, http.StatusOK, status)
	require.NotEmpty(t, grErr.Errors, "rescinded proposals must not be approvable")
}
