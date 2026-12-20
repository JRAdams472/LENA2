package bff

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/JRAdams472/LENA2/internal/testutil"
)

// runRecipeSubmissionTests proves the P4 acceptance criteria: the full
// submit → review → approve round-trip converts a private recipe to public
// with references intact (a meal slot written before the transition still
// resolves the same recipe id after it), and the reject → edit → resubmit
// cycle works with the edit-lock enforced while pending.
func runRecipeSubmissionTests(t *testing.T, srv *httptest.Server, issuer *testutil.TestIssuer) {
	tokH := issuer.Token(t, "sub-h", "sub-h@example.com", "Sub H")
	tokX := issuer.Token(t, "sub-x", "sub-x@example.com", "Sub X")
	tokAdmin := issuer.Token(t, "sub-admin", "user-a@example.com", "Sub Admin")

	for _, tok := range []string{tokH, tokX, tokAdmin} {
		status, _ := doGraphQL(t, srv, tok, `{ me { id } }`, nil)
		require.Equal(t, http.StatusOK, status)
	}

	// Recipe id helper: create a private recipe as H with the given name.
	createPrivate := func(name string) string {
		t.Helper()
		status, gr := doGraphQL(t, srv, tokH, `mutation CreateRecipe($input: CreateRecipeInput!) {
			createRecipe(input: $input) { id status householdId }
		}`, map[string]any{"input": map[string]any{
			"name":     name,
			"servings": 4,
			"items":    []map[string]any{},
			"steps":    []map[string]any{{"stepNumber": 1, "instruction": "Cook"}},
		}})
		require.Equal(t, http.StatusOK, status)
		require.Empty(t, gr.Errors)
		var res struct {
			Recipe struct {
				ID string `json:"id"`
			} `json:"createRecipe"`
		}
		decodeData(t, gr.Data, &res)
		require.NotEmpty(t, res.Recipe.ID)
		return res.Recipe.ID
	}
	recipeStatus := func(token, id string) (string, *string) {
		t.Helper()
		status, gr := doGraphQL(t, srv, token, `query R($id: ID!) { recipe(id: $id) { status rejectionReason } }`, map[string]any{"id": id})
		require.Equal(t, http.StatusOK, status)
		var res struct {
			Recipe *struct {
				Status          string  `json:"status"`
				RejectionReason *string `json:"rejectionReason"`
			} `json:"recipe"`
		}
		decodeData(t, gr.Data, &res)
		require.NotNil(t, res.Recipe)
		return res.Recipe.Status, res.Recipe.RejectionReason
	}

	recipeID := createPrivate("SUB Pie")

	// --- reference for the survival proof: H slots the private recipe ---
	status, gr := doGraphQL(t, srv, tokH, `mutation CreateMealPlan($input: CreateMealPlanInput!) {
		createMealPlan(input: $input) { id }
	}`, map[string]any{"input": map[string]any{
		"name": "SUB Plan", "weekStartDate": "2025-03-03", "weekStartDayOfWeek": 1,
	}})
	require.Equal(t, http.StatusOK, status)
	var planRes struct {
		Plan struct {
			ID string `json:"id"`
		} `json:"createMealPlan"`
	}
	decodeData(t, gr.Data, &planRes)

	status, gr = doGraphQL(t, srv, tokH, `mutation AddMealSlot($input: AddMealSlotInput!) {
		addMealSlot(input: $input) { id recipe { id } }
	}`, map[string]any{"input": map[string]any{
		"mealPlanId": planRes.Plan.ID, "dayOfWeek": 3, "mealType": "Dinner",
		"recipeId": recipeID, "servings": 4,
	}})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)

	// --- submit: status flips to pending, edit-lock engages ---
	status, gr = doGraphQL(t, srv, tokH, `mutation Submit($id: ID!) {
		submitRecipeForApproval(id: $id) { id status submittedByMe }
	}`, map[string]any{"id": recipeID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var subRes struct {
		Recipe struct {
			Status        string `json:"status"`
			SubmittedByMe bool   `json:"submittedByMe"`
		} `json:"submitRecipeForApproval"`
	}
	decodeData(t, gr.Data, &subRes)
	assert.Equal(t, "pending", subRes.Recipe.Status)
	assert.True(t, subRes.Recipe.SubmittedByMe)

	st, _ := recipeStatus(tokH, recipeID)
	assert.Equal(t, "pending", st)

	// Edit-lock: updating a pending recipe fails.
	status, grE := doGraphQLExpectErrors(t, srv, tokH, `mutation Update($id: ID!, $input: CreateRecipeInput!) {
		updateRecipe(id: $id, input: $input) { id }
	}`, map[string]any{"id": recipeID, "input": map[string]any{"name": "SUB Pie renamed", "items": []map[string]any{}, "steps": []map[string]any{{"stepNumber": 1, "instruction": "Cook"}}}})
	require.Equal(t, http.StatusOK, status)
	require.NotEmpty(t, grE.Errors, "pending recipes must be edit-locked")

	// Cross-household probe: X cannot submit H's recipe.
	status, grX := doGraphQLExpectErrors(t, srv, tokX, `mutation Submit($id: ID!) {
		submitRecipeForApproval(id: $id) { id }
	}`, map[string]any{"id": recipeID})
	require.Equal(t, http.StatusOK, status)
	require.NotEmpty(t, grX.Errors, "stranger must not submit another household's recipe")

	// Members are barred from the admin decision mutations and the queue.
	status, grX2 := doGraphQLExpectErrors(t, srv, tokX, `mutation Approve($id: ID!) {
		approveRecipe(id: $id) { id }
	}`, map[string]any{"id": recipeID})
	require.Equal(t, http.StatusOK, status)
	require.NotEmpty(t, grX2.Errors)
	assert.Equal(t, codeForbidden, grX2.Errors[0].Extensions["code"])

	// --- rescind: back to private, edits unlock ---
	status, gr = doGraphQL(t, srv, tokH, `mutation Rescind($id: ID!) {
		rescindRecipeSubmission(id: $id) { id status }
	}`, map[string]any{"id": recipeID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	st, _ = recipeStatus(tokH, recipeID)
	assert.Equal(t, "private", st)

	status, gr = doGraphQL(t, srv, tokH, `mutation Update($id: ID!, $input: CreateRecipeInput!) {
		updateRecipe(id: $id, input: $input) { id }
	}`, map[string]any{"id": recipeID, "input": map[string]any{"name": "SUB Pie", "items": []map[string]any{}, "steps": []map[string]any{{"stepNumber": 1, "instruction": "Cook"}}}})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors, "edits unlock after rescind")

	// --- resubmit, admin review: reject with reason ---
	status, gr = doGraphQL(t, srv, tokH, `mutation Submit($id: ID!) {
		submitRecipeForApproval(id: $id) { id }
	}`, map[string]any{"id": recipeID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)

	// The recipe appears in the admin's pending queue.
	status, gr = doGraphQL(t, srv, tokAdmin, `{ pendingRecipes { items { id name status submittedAt } pageInfo { totalCount } } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var pendRes struct {
		Pending struct {
			Items []struct {
				ID          string  `json:"id"`
				SubmittedAt *string `json:"submittedAt"`
			} `json:"items"`
			PageInfo struct {
				TotalCount int `json:"totalCount"`
			} `json:"pageInfo"`
		} `json:"pendingRecipes"`
	}
	decodeData(t, gr.Data, &pendRes)
	inQueue := false
	for _, item := range pendRes.Pending.Items {
		if item.ID == recipeID {
			inQueue = true
			assert.NotNil(t, item.SubmittedAt, "queue rows carry the submission time")
		}
	}
	assert.True(t, inQueue, "submission should appear in the admin queue")

	status, gr = doGraphQL(t, srv, tokAdmin, `mutation Reject($id: ID!, $reason: String!) {
		rejectRecipe(id: $id, reason: $reason) { id status }
	}`, map[string]any{"id": recipeID, "reason": "Needs a real ingredient list"})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)

	st, reason := recipeStatus(tokH, recipeID)
	assert.Equal(t, "rejected", st)
	require.NotNil(t, reason)
	assert.Equal(t, "Needs a real ingredient list", *reason)

	// The submitter's notification feed carries the rejection.
	status, gr = doGraphQL(t, srv, tokH, `{ myNotifications { kind title body } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var notifRes struct {
		Notifs []struct {
			Kind  string  `json:"kind"`
			Title *string `json:"title"`
			Body  *string `json:"body"`
		} `json:"myNotifications"`
	}
	decodeData(t, gr.Data, &notifRes)
	sawReject := false
	for _, n := range notifRes.Notifs {
		if n.Kind == "RECIPE_REJECTED" {
			sawReject = true
			require.NotNil(t, n.Body)
			assert.Equal(t, "Needs a real ingredient list", *n.Body)
		}
	}
	assert.True(t, sawReject, "submitter should be notified of the rejection")

	// --- fix + resubmit cycle: rejected recipes are editable ---
	status, gr = doGraphQL(t, srv, tokH, `mutation Update($id: ID!, $input: CreateRecipeInput!) {
		updateRecipe(id: $id, input: $input) { id }
	}`, map[string]any{"id": recipeID, "input": map[string]any{"name": "SUB Pie", "description": "Now with actual ingredients", "items": []map[string]any{}, "steps": []map[string]any{{"stepNumber": 1, "instruction": "Cook"}}}})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors, "rejected recipes must be editable")

	status, gr = doGraphQL(t, srv, tokH, `mutation Submit($id: ID!) {
		submitRecipeForApproval(id: $id) { id status }
	}`, map[string]any{"id": recipeID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors, "resubmission after rejection should work")
	st, reason = recipeStatus(tokH, recipeID)
	assert.Equal(t, "pending", st)
	assert.Nil(t, reason, "resubmission clears the prior rejection reason")

	// --- approve: in-place conversion, references survive ---
	status, gr = doGraphQL(t, srv, tokAdmin, `mutation Approve($id: ID!) {
		approveRecipe(id: $id) { id status householdId }
	}`, map[string]any{"id": recipeID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var apprRes struct {
		Recipe struct {
			Status      string  `json:"status"`
			HouseholdID *string `json:"householdId"`
		} `json:"approveRecipe"`
	}
	decodeData(t, gr.Data, &apprRes)
	assert.Equal(t, "approved", apprRes.Recipe.Status)
	assert.Nil(t, apprRes.Recipe.HouseholdID, "approval converts to public in place")

	// The meal slot written before the transition still resolves the same
	// recipe id — the conversion preserved identity.
	status, gr = doGraphQL(t, srv, tokH, `query Plan($id: ID!) {
		mealPlan(id: $id) { slots { recipe { id name } } }
	}`, map[string]any{"id": planRes.Plan.ID})
	require.Equal(t, http.StatusOK, status)
	var planCheck struct {
		Plan *struct {
			Slots []struct {
				Recipe *struct {
					ID   string `json:"id"`
					Name string `json:"name"`
				} `json:"recipe"`
			} `json:"slots"`
		} `json:"mealPlan"`
	}
	decodeData(t, gr.Data, &planCheck)
	require.NotNil(t, planCheck.Plan)
	require.Len(t, planCheck.Plan.Slots, 1)
	require.NotNil(t, planCheck.Plan.Slots[0].Recipe)
	assert.Equal(t, recipeID, planCheck.Plan.Slots[0].Recipe.ID, "meal slot survives the private→public transition")

	// The stranger household can now read it — approval widened visibility.
	status, gr = doGraphQL(t, srv, tokX, `query R($id: ID!) { recipe(id: $id) { id name status } }`, map[string]any{"id": recipeID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors, "approved recipe should be publicly readable")
	var xRead struct {
		Recipe *struct {
			Status string `json:"status"`
		} `json:"recipe"`
	}
	decodeData(t, gr.Data, &xRead)
	require.NotNil(t, xRead.Recipe)
	assert.Equal(t, "approved", xRead.Recipe.Status)

	// The approval notification landed too.
	status, gr = doGraphQL(t, srv, tokH, `{ myNotifications { kind } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var notifKinds struct {
		Notifs []struct {
			Kind string `json:"kind"`
		} `json:"myNotifications"`
	}
	decodeData(t, gr.Data, &notifKinds)
	sawApprove := false
	for _, n := range notifKinds.Notifs {
		if n.Kind == "RECIPE_APPROVED" {
			sawApprove = true
		}
	}
	assert.True(t, sawApprove, "submitter should be notified of the approval")

	// --- name collision: a public recipe already holds the name ---
	collisionID := createPrivate("SUB Pie")
	status, gr = doGraphQL(t, srv, tokH, `mutation Submit($id: ID!) {
		submitRecipeForApproval(id: $id) { id }
	}`, map[string]any{"id": collisionID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)

	status, grC := doGraphQLExpectErrors(t, srv, tokAdmin, `mutation Approve($id: ID!) {
		approveRecipe(id: $id) { id }
	}`, map[string]any{"id": collisionID})
	require.Equal(t, http.StatusOK, status)
	require.NotEmpty(t, grC.Errors, "approving into a name collision must fail")
	assert.Equal(t, codeConflict, grC.Errors[0].Extensions["code"])
	assert.Contains(t, grC.Errors[0].Message, "rename")

	// The colliding recipe is still pending — the admin renames during
	// review, then approval succeeds.
	status, gr = doGraphQL(t, srv, tokAdmin, `mutation Update($id: ID!, $input: CreateRecipeInput!) {
		updateRecipe(id: $id, input: $input) { id }
	}`, map[string]any{"id": collisionID, "input": map[string]any{"name": "SUB Pie (H household)", "items": []map[string]any{}, "steps": []map[string]any{{"stepNumber": 1, "instruction": "Cook"}}}})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors, "admins may rename during review even though members are edit-locked")

	status, gr = doGraphQL(t, srv, tokAdmin, `mutation Approve($id: ID!) {
		approveRecipe(id: $id) { id status }
	}`, map[string]any{"id": collisionID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors, "approval succeeds after the collision is resolved")
}
