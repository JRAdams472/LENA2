package bff

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/graph-gophers/graphql-go"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/JRAdams472/LENA2/internal/analytics"
	"github.com/JRAdams472/LENA2/internal/event"
	"github.com/JRAdams472/LENA2/internal/grocery"
	"github.com/JRAdams472/LENA2/internal/household"
	"github.com/JRAdams472/LENA2/internal/identity"
	"github.com/JRAdams472/LENA2/internal/inventory"
	"github.com/JRAdams472/LENA2/internal/mealplan"
	"github.com/JRAdams472/LENA2/internal/platform/currentuser"
	"github.com/JRAdams472/LENA2/internal/platform/instacartclient"
	"github.com/JRAdams472/LENA2/internal/recipe"
	"github.com/JRAdams472/LENA2/internal/testutil"
	"github.com/JRAdams472/LENA2/internal/userprefs"
	"github.com/JRAdams472/LENA2/internal/wine"
)

// fakeIDP is a stub Instacart Developer Platform server: it records every
// products_link request body (plus the Authorization header) and returns a
// deterministic products_link_url.
type fakeIDP struct {
	*httptest.Server
	mu   sync.Mutex
	reqs []map[string]any
}

func newFakeIDP(t *testing.T) *fakeIDP {
	f := &fakeIDP{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		body["_auth"] = r.Header.Get("Authorization")
		f.mu.Lock()
		f.reqs = append(f.reqs, body)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"products_link_url":"https://instacart.test/list/abc123"}`))
	}))
	t.Cleanup(f.Close)
	return f
}

// last returns the most recent recorded request, or nil.
func (f *fakeIDP) last() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.reqs) == 0 {
		return nil
	}
	return f.reqs[len(f.reqs)-1]
}

type graphqlResponse struct {
	Data   json.RawMessage `json:"data"`
	Errors []struct {
		Message    string         `json:"message"`
		Extensions map[string]any `json:"extensions"`
	} `json:"errors"`
}

func TestBFF_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}

	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)

	issuer := testutil.NewTestIssuer(t)

	// The shopping-link subtest exercises the real instacartclient against
	// this stub, so the resolver gets a configured provider end to end.
	idp := newFakeIDP(t)

	identitySvc := identity.NewService(pool)
	// The authenticator writes household.households, so it needs the real
	// household service — the fake returns IDs the FK would reject.
	authenticator := mustNewAuthenticatorWithHouseholds(t, AuthConfig{
		Issuers:     []string{issuer.URL},
		Audiences:   []string{issuer.Audience},
		AdminEmails: []string{"auth@example.com", "user-a@example.com"},
	}, identitySvc, household.NewService(pool))

	resolver := NewResolver(pool, Services{
		Analytics: analytics.NewService(pool, analytics.Config{}),
		Event:     event.NewService(pool),
		Grocery:   grocery.NewService(pool),
		Inventory: inventory.NewService(pool),
		MealPlan:  mealplan.NewService(pool),
		Recipe:    recipe.NewService(pool),
		UserPrefs: userprefs.NewService(pool),
		Wine:      wine.NewService(pool),
		Identity:  identitySvc,
		Household: household.NewService(pool),
		Auth:      authenticator,
		Shopping:  instacartclient.New(idp.URL, "test-key", 5*time.Second),
	}, Options{})

	e := echo.New()
	handler, err := NewGraphQLHandler(resolver, 10*time.Second, 0, 0)
	require.NoError(t, err)
	e.POST("/graphql", handler, authenticator.Middleware())
	srv := httptest.NewServer(e)
	defer srv.Close()

	t.Run("auth", func(t *testing.T) {
		runAuthTests(t, srv, issuer, authenticator)
	})
	t.Run("authorization", func(t *testing.T) {
		runAuthorizationTests(t, srv, issuer)
	})
	t.Run("end to end", func(t *testing.T) {
		runEndToEndTests(t, srv, issuer)
	})
	t.Run("household", func(t *testing.T) {
		runHouseholdTests(t, srv, issuer)
	})
	t.Run("household management", func(t *testing.T) {
		runHouseholdManagementTests(t, srv, issuer)
	})
	t.Run("multi-household", func(t *testing.T) {
		runMultiHouseholdTests(t, srv, issuer)
	})
	t.Run("events", func(t *testing.T) {
		runEventTests(t, srv, issuer)
	})
	t.Run("household recipe lifecycle", func(t *testing.T) {
		runHouseholdRecipeLifecycleTests(t, srv, issuer)
	})
	t.Run("recipe submission pipeline", func(t *testing.T) {
		runRecipeSubmissionTests(t, srv, issuer)
	})
	t.Run("recipe edit proposals", func(t *testing.T) {
		runEditProposalTests(t, srv, issuer)
	})
	t.Run("disclaimer gate", func(t *testing.T) {
		runDisclaimerTests(t, srv, issuer, pool)
	})
	t.Run("allergy lazy source", func(t *testing.T) {
		runAllergyLazySourceTests(t, srv, issuer)
	})
	t.Run("allergy sweep", func(t *testing.T) {
		runAllergySweepTests(t, srv, issuer)
	})
	t.Run("shopping link", func(t *testing.T) {
		runShoppingLinkTests(t, srv, issuer, idp)
	})
	t.Run("delete account", func(t *testing.T) {
		runDeleteAccountTests(t, srv, issuer, pool)
	})
}

// runAuthorizationTests verifies that a plain member (a valid token, no
// admin role) is rejected with FORBIDDEN — not UNAUTHENTICATED — on
// admin-only mutations across every domain.
func runAuthorizationTests(t *testing.T, srv *httptest.Server, issuer *testutil.TestIssuer) {
	member := issuer.Token(t, "member-user", "member@example.com", "Member User")

	// Provision the member's identity row so rejection comes from the role
	// check, not user creation.
	status, _ := doGraphQL(t, srv, member, `{ me { id } }`, nil)
	require.Equal(t, http.StatusOK, status)

	adminOps := []struct {
		domain string
		query  string
	}{
		{"inventory/approveItem", `mutation { approveItem(id: "1") { id } }`},
		{"inventory/rejectBrand", `mutation { rejectBrand(id: "1") { id } }`},
		{"inventory/createNutrientType", `mutation { createNutrientType(input: { name: "x", unit: "g" }) { id } }`},
		{"inventory/createCategory", `mutation { createCategory(input: { name: "x" }) { id } }`},
		{"wine/createBottle", `mutation { createBottle(input: { typeId: "1", countryId: "1", regionId: "1", vintageYear: 2020, bottleSize: "750ml" }) { id } }`},
		{"recipe-import/approveRecipeImport", `mutation { approveRecipeImport(id: "1") { id } }`},
		{"recipe-import/submitRecipeScan", `mutation { submitRecipeScan(fileBase64: "aGk=") { id } }`},
		{"identity/setUserRole", `mutation { setUserRole(userId: "1", role: admin) { id } }`},
		{"identity/setUserActive", `mutation { setUserActive(userId: "1", isActive: false) { id } }`},
		{"identity/users", `query { users { items { id } pageInfo { totalCount } } }`},
		{"recipe-import/pendingRecipeImports", `query { pendingRecipeImports { items { id } pageInfo { totalCount } } }`},
		{"recipe/approveRecipe", `mutation { approveRecipe(id: "1") { id } }`},
		{"recipe/rejectRecipe", `mutation { rejectRecipe(id: "1", reason: "x") { id } }`},
		{"recipe/pendingRecipes", `query { pendingRecipes { items { id } } }`},
	}
	for _, op := range adminOps {
		t.Run("member "+op.domain+" is forbidden", func(t *testing.T) {
			status, gr := doGraphQLExpectErrors(t, srv, member, op.query, nil)
			require.Equal(t, http.StatusOK, status)
			require.NotEmpty(t, gr.Errors, "expected a graphql error")
			code, _ := gr.Errors[0].Extensions["code"].(string)
			assert.Equal(t, codeForbidden, code,
				"admin-only operation must reject members with FORBIDDEN, not %s", code)
			assert.NotEqual(t, codeUnauthenticated, code,
				"a valid member token must not be reported as unauthenticated")
		})
	}

	// createRecipe is intentionally NOT in the admin-only table: members may
	// author recipes into their own household, where they land as private.
	t.Run("member createRecipe lands household-private", func(t *testing.T) {
		status, gr := doGraphQL(t, srv, member,
			`mutation { createRecipe(input: { name: "member-authz-soup", items: [], steps: [] }) { id householdId status } }`, nil)
		require.Equal(t, http.StatusOK, status)
		require.Empty(t, gr.Errors, "member create should succeed, got %v", gr.Errors)
		var data struct {
			CreateRecipe struct {
				ID          string  `json:"id"`
				HouseholdID *string `json:"householdId"`
				Status      string  `json:"status"`
			} `json:"createRecipe"`
		}
		require.NoError(t, json.Unmarshal(gr.Data, &data))
		require.NotNil(t, data.CreateRecipe.HouseholdID, "member-created recipe must belong to the member's household")
		assert.Equal(t, "private", data.CreateRecipe.Status)
	})
}

func runAuthTests(t *testing.T, srv *httptest.Server, issuer *testutil.TestIssuer, authenticator *Authenticator) {
	t.Run("no token returns 401", func(t *testing.T) {
		status, _ := doGraphQL(t, srv, "", `{ me { email } }`, nil)
		assert.Equal(t, http.StatusUnauthorized, status)
	})

	t.Run("garbage token returns 401", func(t *testing.T) {
		status, _ := doGraphQL(t, srv, "not.a.jwt", `{ me { email } }`, nil)
		assert.Equal(t, http.StatusUnauthorized, status)
	})

	t.Run("untrusted issuer token returns 401", func(t *testing.T) {
		otherIssuer := testutil.NewTestIssuer(t)
		tok := otherIssuer.Token(t, "other", "other@example.com", "Other")
		status, _ := doGraphQL(t, srv, tok, `{ me { email } }`, nil)
		assert.Equal(t, http.StatusUnauthorized, status)
	})

	t.Run("valid token returns current user", func(t *testing.T) {
		tok := issuer.Token(t, "auth-user", "auth@example.com", "Auth User")
		status, gr := doGraphQL(t, srv, tok, `{ me { id email } }`, nil)
		require.Equal(t, http.StatusOK, status)

		var data struct {
			Me struct {
				ID    string `json:"id"`
				Email string `json:"email"`
			} `json:"me"`
		}
		decodeData(t, gr.Data, &data)
		require.NotEmpty(t, data.Me.ID)
		assert.Equal(t, "auth@example.com", data.Me.Email)
	})

	t.Run("admin email promotes user to admin", func(t *testing.T) {
		tok := issuer.Token(t, "admin-user", "auth@example.com", "Admin User")
		u, _, err := authenticator.authenticate(context.Background(), tok)
		require.NoError(t, err)
		assert.True(t, u.IsAdmin)
	})

	t.Run("jwks rotation is handled with forced refetch", func(t *testing.T) {
		tok1 := issuer.Token(t, "rot-user", "user-a@example.com", "Rot User")
		_, _, err := authenticator.authenticate(context.Background(), tok1)
		require.NoError(t, err)

		issuer.RotateKey(t)

		// The forced refresh is rate-limited; age the cached entry past the
		// minimum interval so the refetch is allowed to hit the issuer.
		authenticator.mu.Lock()
		authenticator.jwks[issuer.URL].fetchedAt = time.Now().Add(-jwksMinRefreshInterval)
		authenticator.mu.Unlock()

		tok2 := issuer.Token(t, "rot-user", "user-a@example.com", "Rot User")
		_, _, err = authenticator.authenticate(context.Background(), tok2)
		require.NoError(t, err)
	})
}

func runEndToEndTests(t *testing.T, srv *httptest.Server, issuer *testutil.TestIssuer) {
	tokA := issuer.Token(t, "user-a", "user-a@example.com", "User A")
	tokB := issuer.Token(t, "user-b", "user-b@example.com", "User B")

	// createBrand + brands query
	status, gr := doGraphQL(t, srv, tokA, `mutation { createBrand(input: { name: "Integration Brand" }) { id name } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var brandRes struct {
		CreateBrand struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"createBrand"`
	}
	decodeData(t, gr.Data, &brandRes)
	require.NotEmpty(t, brandRes.CreateBrand.ID)
	assert.Equal(t, "Integration Brand", brandRes.CreateBrand.Name)

	// brands is paginated (pageSize caps at 100) and the seed catalog is
	// large, so walk pages until the created brand appears.
	foundBrand := false
	for page := 1; !foundBrand; page++ {
		status, gr = doGraphQL(t, srv, tokA, `query Brands($p: Int!) { brands(page: $p, pageSize: 100) { items { id name } } }`, map[string]any{"p": page})
		require.Equal(t, http.StatusOK, status)
		var brandsRes struct {
			Brands struct {
				Items []struct {
					ID   string `json:"id"`
					Name string `json:"name"`
				} `json:"items"`
			} `json:"brands"`
		}
		decodeData(t, gr.Data, &brandsRes)
		foundBrand = containsBrand(brandsRes.Brands.Items, brandRes.CreateBrand.ID)
		if len(brandsRes.Brands.Items) < 100 {
			break
		}
	}
	require.True(t, foundBrand, "created brand should appear in paged brands query")

	// createCategory + category query
	status, gr = doGraphQL(t, srv, tokA, `mutation { createCategory(input: { name: "Integration Category", description: "Milk products" }) { id name description } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var catRes struct {
		CreateCategory struct {
			ID          string  `json:"id"`
			Name        string  `json:"name"`
			Description *string `json:"description"`
		} `json:"createCategory"`
	}
	decodeData(t, gr.Data, &catRes)
	require.NotEmpty(t, catRes.CreateCategory.ID)
	assert.Equal(t, "Integration Category", catRes.CreateCategory.Name)

	status, gr = doGraphQL(t, srv, tokA, `query Category($id: ID!) { category(id: $id) { id name } }`, map[string]any{
		"id": catRes.CreateCategory.ID,
	})
	require.Equal(t, http.StatusOK, status)
	var catQuery struct {
		Category *struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"category"`
	}
	decodeData(t, gr.Data, &catQuery)
	require.NotNil(t, catQuery.Category)
	assert.Equal(t, catRes.CreateCategory.ID, catQuery.Category.ID)

	// createItem
	status, gr = doGraphQL(t, srv, tokA, `mutation CreateItem($input: CreateItemInput!) { createItem(input: $input) { id name category { id name } unit netWeight isMetric } }`, map[string]any{
		"input": map[string]any{
			"name":       "Integration Milk",
			"categoryId": catRes.CreateCategory.ID,
			"unit":       "gallon",
			"netWeight":  128.0,
			"isMetric":   false,
		},
	})
	require.Equal(t, http.StatusOK, status)
	var itemRes struct {
		CreateItem struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			Category struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"category"`
			Unit string `json:"unit"`
		} `json:"createItem"`
	}
	decodeData(t, gr.Data, &itemRes)
	require.NotEmpty(t, itemRes.CreateItem.ID)
	assert.Equal(t, "Integration Milk", itemRes.CreateItem.Name)
	assert.Equal(t, catRes.CreateCategory.ID, itemRes.CreateItem.Category.ID)

	// updateItem
	status, gr = doGraphQL(t, srv, tokA, `mutation UpdateItem($id: ID!, $input: UpdateItemInput!) { updateItem(id: $id, input: $input) { id name unit } }`, map[string]any{
		"id": itemRes.CreateItem.ID,
		"input": map[string]any{
			"name": "Updated Milk",
		},
	})
	require.Equal(t, http.StatusOK, status)
	var updateItemRes struct {
		UpdateItem struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Unit string `json:"unit"`
		} `json:"updateItem"`
	}
	decodeData(t, gr.Data, &updateItemRes)
	assert.Equal(t, "Updated Milk", updateItemRes.UpdateItem.Name)
	assert.Equal(t, itemRes.CreateItem.Unit, updateItemRes.UpdateItem.Unit)

	// wine reference data + bottle
	status, gr = doGraphQL(t, srv, tokA, `mutation { createType(input: { name: "Integration Type", description: "Red wine" }) { id name } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var typeRes struct {
		CreateType struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"createType"`
	}
	decodeData(t, gr.Data, &typeRes)
	require.NotEmpty(t, typeRes.CreateType.ID)

	status, gr = doGraphQL(t, srv, tokA, `mutation { createCountry(input: { name: "Integrationland", isoCode: "INT", description: "USA" }) { id name isoCode } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var countryRes struct {
		CreateCountry struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			IsoCode string `json:"isoCode"`
		} `json:"createCountry"`
	}
	decodeData(t, gr.Data, &countryRes)
	require.NotEmpty(t, countryRes.CreateCountry.ID)

	status, gr = doGraphQL(t, srv, tokA, `mutation CreateRegion($input: CreateRegionInput!) { createRegion(input: $input) { id name country { id name } } }`, map[string]any{
		"input": map[string]any{
			"countryId": countryRes.CreateCountry.ID,
			"name":      "Integration Valley",
		},
	})
	require.Equal(t, http.StatusOK, status)
	var regionRes struct {
		CreateRegion struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Country struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"country"`
		} `json:"createRegion"`
	}
	decodeData(t, gr.Data, &regionRes)
	require.NotEmpty(t, regionRes.CreateRegion.ID)
	assert.Equal(t, countryRes.CreateCountry.ID, regionRes.CreateRegion.Country.ID)

	status, gr = doGraphQL(t, srv, tokA, `mutation { createVintage(input: { year: 1999, description: "Great year" }) { id year } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var vintageRes struct {
		CreateVintage struct {
			ID   string `json:"id"`
			Year int    `json:"year"`
		} `json:"createVintage"`
	}
	decodeData(t, gr.Data, &vintageRes)
	require.NotEmpty(t, vintageRes.CreateVintage.ID)

	status, gr = doGraphQL(t, srv, tokA, `mutation { createGrapeVariety(input: { name: "Integration Grape" }) { id name } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var grapeRes struct {
		CreateGrapeVariety struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"createGrapeVariety"`
	}
	decodeData(t, gr.Data, &grapeRes)
	require.NotEmpty(t, grapeRes.CreateGrapeVariety.ID)

	status, gr = doGraphQL(t, srv, tokA, `mutation { createWineFlavorProfile(input: { name: "Integration Oaky", description: "Oaky profile" }) { id name } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var wineFlavRes struct {
		CreateWineFlavorProfile struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"createWineFlavorProfile"`
	}
	decodeData(t, gr.Data, &wineFlavRes)
	require.NotEmpty(t, wineFlavRes.CreateWineFlavorProfile.ID)

	status, gr = doGraphQL(t, srv, tokA, `mutation CreateBottle($input: CreateBottleInput!) { createBottle(input: $input) { id typeId countryId regionId vintageYear bottleSize } }`, map[string]any{
		"input": map[string]any{
			"typeId":      typeRes.CreateType.ID,
			"countryId":   countryRes.CreateCountry.ID,
			"regionId":    regionRes.CreateRegion.ID,
			"vintageYear": 1999,
			"bottleSize":  "750ml",
		},
	})
	require.Equal(t, http.StatusOK, status)
	var bottleRes struct {
		CreateBottle struct {
			ID          string `json:"id"`
			TypeID      string `json:"typeId"`
			CountryID   string `json:"countryId"`
			RegionID    string `json:"regionId"`
			VintageYear int    `json:"vintageYear"`
			BottleSize  string `json:"bottleSize"`
		} `json:"createBottle"`
	}
	decodeData(t, gr.Data, &bottleRes)
	require.NotEmpty(t, bottleRes.CreateBottle.ID)
	assert.Equal(t, typeRes.CreateType.ID, bottleRes.CreateBottle.TypeID)

	status, gr = doGraphQL(t, srv, tokA, `query Bottle($id: ID!) { bottle(id: $id) { id typeId countryId regionId vintageYear bottleSize } }`, map[string]any{
		"id": bottleRes.CreateBottle.ID,
	})
	require.Equal(t, http.StatusOK, status)
	var bottleQuery struct {
		Bottle *struct {
			ID          string `json:"id"`
			TypeID      string `json:"typeId"`
			CountryID   string `json:"countryId"`
			RegionID    string `json:"regionId"`
			VintageYear int    `json:"vintageYear"`
			BottleSize  string `json:"bottleSize"`
		} `json:"bottle"`
	}
	decodeData(t, gr.Data, &bottleQuery)
	require.NotNil(t, bottleQuery.Bottle)
	assert.Equal(t, bottleRes.CreateBottle.ID, bottleQuery.Bottle.ID)

	// createRecipe with items and steps
	status, gr = doGraphQL(t, srv, tokA, `mutation CreateRecipe($input: CreateRecipeInput!) { createRecipe(input: $input) { id name items { item { id name } quantity unit } steps { stepNumber instruction } } }`, map[string]any{
		"input": map[string]any{
			"name":            "Integration Pancakes",
			"description":     "Fluffy pancakes",
			"servings":        4,
			"prepTimeMinutes": 10,
			"cookTimeMinutes": 15,
			"items": []map[string]any{
				{
					"itemId":     itemRes.CreateItem.ID,
					"quantity":   2.0,
					"unit":       "cup",
					"notes":      "sifted",
					"isOptional": false,
				},
			},
			"steps": []map[string]any{
				{"stepNumber": 1, "instruction": "Mix dry ingredients"},
			},
		},
	})
	require.Equal(t, http.StatusOK, status)
	var recipeRes struct {
		CreateRecipe struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			Items []struct {
				Item struct {
					ID   string `json:"id"`
					Name string `json:"name"`
				} `json:"item"`
				Quantity float64 `json:"quantity"`
				Unit     string  `json:"unit"`
			} `json:"items"`
			Steps []struct {
				StepNumber  int32  `json:"stepNumber"`
				Instruction string `json:"instruction"`
			} `json:"steps"`
		} `json:"createRecipe"`
	}
	decodeData(t, gr.Data, &recipeRes)
	require.NotEmpty(t, recipeRes.CreateRecipe.ID)
	assert.Equal(t, "Integration Pancakes", recipeRes.CreateRecipe.Name)
	assert.Len(t, recipeRes.CreateRecipe.Items, 1)
	assert.Equal(t, itemRes.CreateItem.ID, recipeRes.CreateRecipe.Items[0].Item.ID)
	assert.Len(t, recipeRes.CreateRecipe.Steps, 1)

	// setRecipeFavorite + query isFavorite
	status, gr = doGraphQL(t, srv, tokA, `mutation SetRecipeFavorite($recipeId: ID!) { setRecipeFavorite(recipeId: $recipeId, isFavorite: true) }`, map[string]any{
		"recipeId": recipeRes.CreateRecipe.ID,
	})
	require.Equal(t, http.StatusOK, status)
	var favRes struct {
		SetRecipeFavorite bool `json:"setRecipeFavorite"`
	}
	decodeData(t, gr.Data, &favRes)
	require.True(t, favRes.SetRecipeFavorite)

	status, gr = doGraphQL(t, srv, tokA, `query Recipe($id: ID!) { recipe(id: $id) { id name isFavorite } }`, map[string]any{
		"id": recipeRes.CreateRecipe.ID,
	})
	require.Equal(t, http.StatusOK, status)
	var recipeQuery struct {
		Recipe *struct {
			ID         string `json:"id"`
			Name       string `json:"name"`
			IsFavorite bool   `json:"isFavorite"`
		} `json:"recipe"`
	}
	decodeData(t, gr.Data, &recipeQuery)
	require.NotNil(t, recipeQuery.Recipe)
	assert.True(t, recipeQuery.Recipe.IsFavorite)

	// createMealPlan, addMealSlot, addMealSlotItem
	status, gr = doGraphQL(t, srv, tokA, `mutation CreateMealPlan($input: CreateMealPlanInput!) { createMealPlan(input: $input) { id name weekStartDate isActive } }`, map[string]any{
		"input": map[string]any{
			"name":               "Integration Plan",
			"weekStartDate":      "2025-01-06",
			"weekStartDayOfWeek": 1,
		},
	})
	require.Equal(t, http.StatusOK, status)
	var mealPlanRes struct {
		CreateMealPlan struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			WeekStartDate string `json:"weekStartDate"`
			IsActive      bool   `json:"isActive"`
		} `json:"createMealPlan"`
	}
	decodeData(t, gr.Data, &mealPlanRes)
	require.NotEmpty(t, mealPlanRes.CreateMealPlan.ID)
	assert.Equal(t, "Integration Plan", mealPlanRes.CreateMealPlan.Name)

	status, gr = doGraphQL(t, srv, tokA, `mutation AddMealSlot($input: AddMealSlotInput!) { addMealSlot(input: $input) { id dayOfWeek mealType recipe { id name } } }`, map[string]any{
		"input": map[string]any{
			"mealPlanId": mealPlanRes.CreateMealPlan.ID,
			"dayOfWeek":  1,
			"mealType":   "Dinner",
			"recipeId":   recipeRes.CreateRecipe.ID,
			"servings":   4,
		},
	})
	require.Equal(t, http.StatusOK, status)
	var slotRes struct {
		AddMealSlot struct {
			ID        string `json:"id"`
			DayOfWeek int    `json:"dayOfWeek"`
			MealType  string `json:"mealType"`
			Recipe    *struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"recipe"`
		} `json:"addMealSlot"`
	}
	decodeData(t, gr.Data, &slotRes)
	require.NotEmpty(t, slotRes.AddMealSlot.ID)
	require.NotNil(t, slotRes.AddMealSlot.Recipe)
	assert.Equal(t, recipeRes.CreateRecipe.ID, slotRes.AddMealSlot.Recipe.ID)

	status, gr = doGraphQL(t, srv, tokA, `mutation AddMealSlotItem($input: AddMealSlotItemInput!) { addMealSlotItem(input: $input) { id item { id name } quantity unit } }`, map[string]any{
		"input": map[string]any{
			"slotId":       slotRes.AddMealSlot.ID,
			"itemId":       itemRes.CreateItem.ID,
			"quantity":     1.0,
			"unit":         "cup",
			"isFromRecipe": false,
		},
	})
	require.Equal(t, http.StatusOK, status)
	var slotItemRes struct {
		AddMealSlotItem struct {
			ID       string  `json:"id"`
			Quantity float64 `json:"quantity"`
			Unit     string  `json:"unit"`
			Item     *struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"item"`
		} `json:"addMealSlotItem"`
	}
	decodeData(t, gr.Data, &slotItemRes)
	require.NotEmpty(t, slotItemRes.AddMealSlotItem.ID)
	assert.Equal(t, itemRes.CreateItem.ID, slotItemRes.AddMealSlotItem.Item.ID)

	status, gr = doGraphQL(t, srv, tokA, `query MealPlan($id: ID!) { mealPlan(id: $id) { id name slots { id dayOfWeek mealType items { id quantity unit } } } }`, map[string]any{
		"id": mealPlanRes.CreateMealPlan.ID,
	})
	require.Equal(t, http.StatusOK, status)
	var mealPlanQuery struct {
		MealPlan *struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			Slots []struct {
				ID        string `json:"id"`
				DayOfWeek int    `json:"dayOfWeek"`
				MealType  string `json:"mealType"`
				Items     []struct {
					ID       string  `json:"id"`
					Quantity float64 `json:"quantity"`
					Unit     string  `json:"unit"`
				} `json:"items"`
			} `json:"slots"`
		} `json:"mealPlan"`
	}
	decodeData(t, gr.Data, &mealPlanQuery)
	require.NotNil(t, mealPlanQuery.MealPlan)
	assert.Equal(t, mealPlanRes.CreateMealPlan.ID, mealPlanQuery.MealPlan.ID)
	require.Len(t, mealPlanQuery.MealPlan.Slots, 1)
	require.Len(t, mealPlanQuery.MealPlan.Slots[0].Items, 1)

	// generate grocery list, add manual item, toggle checked
	status, gr = doGraphQL(t, srv, tokA, `mutation GenerateGroceryList($mealPlanId: ID!) { generateGroceryList(mealPlanId: $mealPlanId) { id items { id source isChecked } } }`, map[string]any{
		"mealPlanId": mealPlanRes.CreateMealPlan.ID,
	})
	require.Equal(t, http.StatusOK, status)
	var groceryListRes struct {
		GenerateGroceryList struct {
			ID    string `json:"id"`
			Items []struct {
				ID        string `json:"id"`
				Source    string `json:"source"`
				IsChecked bool   `json:"isChecked"`
			} `json:"items"`
		} `json:"generateGroceryList"`
	}
	decodeData(t, gr.Data, &groceryListRes)
	require.NotEmpty(t, groceryListRes.GenerateGroceryList.ID)

	status, gr = doGraphQL(t, srv, tokA, `mutation AddGroceryItem($input: AddGroceryItemInput!) { addGroceryItem(input: $input) { id manualItemName quantityNeeded unitOfMeasure isChecked source } }`, map[string]any{
		"input": map[string]any{
			"groceryListId":  groceryListRes.GenerateGroceryList.ID,
			"manualItemName": "Bananas",
			"quantity":       2.0,
			"unit":           "bunch",
		},
	})
	require.Equal(t, http.StatusOK, status)
	var groceryItemRes struct {
		AddGroceryItem struct {
			ID             string  `json:"id"`
			ManualItemName string  `json:"manualItemName"`
			QuantityNeeded float64 `json:"quantityNeeded"`
			UnitOfMeasure  string  `json:"unitOfMeasure"`
			IsChecked      bool    `json:"isChecked"`
			Source         string  `json:"source"`
		} `json:"addGroceryItem"`
	}
	decodeData(t, gr.Data, &groceryItemRes)
	require.NotEmpty(t, groceryItemRes.AddGroceryItem.ID)
	assert.False(t, groceryItemRes.AddGroceryItem.IsChecked)

	status, gr = doGraphQL(t, srv, tokA, `mutation ToggleGroceryItem($groceryListItemId: ID!) { toggleGroceryItemChecked(groceryListItemId: $groceryListItemId) { id isChecked } }`, map[string]any{
		"groceryListItemId": groceryItemRes.AddGroceryItem.ID,
	})
	require.Equal(t, http.StatusOK, status)
	var toggleRes struct {
		ToggleGroceryItemChecked struct {
			ID        string `json:"id"`
			IsChecked bool   `json:"isChecked"`
		} `json:"toggleGroceryItemChecked"`
	}
	decodeData(t, gr.Data, &toggleRes)
	assert.True(t, toggleRes.ToggleGroceryItemChecked.IsChecked)

	status, gr = doGraphQL(t, srv, tokA, `query GroceryList($id: ID!) { groceryList(id: $id) { id items { id manualItemName quantityNeeded unitOfMeasure isChecked } } }`, map[string]any{
		"id": groceryListRes.GenerateGroceryList.ID,
	})
	require.Equal(t, http.StatusOK, status)
	var groceryListQuery struct {
		GroceryList *struct {
			ID    string `json:"id"`
			Items []struct {
				ID             string  `json:"id"`
				ManualItemName string  `json:"manualItemName"`
				QuantityNeeded float64 `json:"quantityNeeded"`
				UnitOfMeasure  string  `json:"unitOfMeasure"`
				IsChecked      bool    `json:"isChecked"`
			} `json:"items"`
		} `json:"groceryList"`
	}
	decodeData(t, gr.Data, &groceryListQuery)
	require.NotNil(t, groceryListQuery.GroceryList)
	assert.True(t, findGroceryItemChecked(groceryListQuery.GroceryList.Items, groceryItemRes.AddGroceryItem.ID))

	// adjustUserItem + userItems
	status, gr = doGraphQL(t, srv, tokA, `mutation AdjustUserItem($itemId: ID!) { adjustUserItem(itemId: $itemId, quantity: 5.0) { id currentQty item { id name } } }`, map[string]any{
		"itemId": itemRes.CreateItem.ID,
	})
	require.Equal(t, http.StatusOK, status)
	var userItemRes struct {
		AdjustUserItem struct {
			ID         string  `json:"id"`
			CurrentQty float64 `json:"currentQty"`
			Item       struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"item"`
		} `json:"adjustUserItem"`
	}
	decodeData(t, gr.Data, &userItemRes)
	require.NotEmpty(t, userItemRes.AdjustUserItem.ID)
	assert.InDelta(t, 5.0, userItemRes.AdjustUserItem.CurrentQty, 0.001)

	status, gr = doGraphQL(t, srv, tokA, `{ userItems { items { id currentQty item { id name } } pageInfo { totalCount } } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var userItemsRes struct {
		UserItems struct {
			Items []struct {
				ID         string  `json:"id"`
				CurrentQty float64 `json:"currentQty"`
				Item       struct {
					ID   string `json:"id"`
					Name string `json:"name"`
				} `json:"item"`
			} `json:"items"`
			PageInfo struct {
				TotalCount int `json:"totalCount"`
			} `json:"pageInfo"`
		} `json:"userItems"`
	}
	decodeData(t, gr.Data, &userItemsRes)
	require.True(t, containsUserItemID(userItemsRes.UserItems.Items, userItemRes.AdjustUserItem.ID))

	// cross-user isolation: user B cannot read user A's meal plan —
	// not-found is indistinguishable from foreign-owned, so the wire
	// answer is a NOT_FOUND error with null data.
	status, gr = doGraphQLExpectErrors(t, srv, tokB, `query MealPlan($id: ID!) { mealPlan(id: $id) { id name } }`, map[string]any{
		"id": mealPlanRes.CreateMealPlan.ID,
	})
	require.Equal(t, http.StatusOK, status)
	require.Len(t, gr.Errors, 1)
	assert.Equal(t, codeNotFound, gr.Errors[0].Extensions["code"])
	var crossUser struct {
		MealPlan *struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"mealPlan"`
	}
	decodeData(t, gr.Data, &crossUser)
	assert.Nil(t, crossUser.MealPlan)

	status, gr = doGraphQL(t, srv, tokB, `{ mealPlans { items { id } pageInfo { totalCount } } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var bMealPlans struct {
		MealPlans struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
			PageInfo struct {
				TotalCount int `json:"totalCount"`
			} `json:"pageInfo"`
		} `json:"mealPlans"`
	}
	decodeData(t, gr.Data, &bMealPlans)
	assert.False(t, containsID(bMealPlans.MealPlans.Items, mealPlanRes.CreateMealPlan.ID))
}

// runHouseholdTests exercises the household lifecycle over GraphQL:
// search → invite → accept → shared pantry visibility → leave. It uses
// fresh users so joining a household cannot disturb the cross-user
// isolation assertions in runEndToEndTests.
func runHouseholdTests(t *testing.T, srv *httptest.Server, issuer *testutil.TestIssuer) {
	tokC := issuer.Token(t, "hh-c", "hh-c@example.com", "HH C")
	tokD := issuer.Token(t, "hh-d", "hh-d@example.com", "HH D")

	meID := func(token string) string {
		status, gr := doGraphQL(t, srv, token, `{ me { id isSearchable household { id myRole members { user { id displayName } role isMe } } } }`, nil)
		require.Equal(t, http.StatusOK, status)
		var res struct {
			Me struct {
				ID           string `json:"id"`
				IsSearchable bool   `json:"isSearchable"`
				Household    *struct {
					ID      string `json:"id"`
					MyRole  string `json:"myRole"`
					Members []struct {
						User struct {
							ID          string `json:"id"`
							DisplayName string `json:"displayName"`
						} `json:"user"`
						Role string `json:"role"`
						IsMe bool   `json:"isMe"`
					} `json:"members"`
				} `json:"household"`
			} `json:"me"`
		}
		decodeData(t, gr.Data, &res)
		return res.Me.ID
	}
	idC := meID(tokC)
	idD := meID(tokD)

	// Searchability is opt-in: D must enable it before C can find them.
	status, gr := doGraphQL(t, srv, tokD, `mutation OptIn {
		updateMyProfile(input: {isSearchable: true}) { id isSearchable }
	}`, nil)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)

	// C finds the opted-in D by term.
	status, gr = doGraphQL(t, srv, tokC, `query Search($term: String!) {
		searchHouseholdUsers(term: $term) { id displayName }
	}`, map[string]any{"term": "hh-d"})
	require.Equal(t, http.StatusOK, status)
	var searchRes struct {
		Search []struct {
			ID          string `json:"id"`
			DisplayName string `json:"displayName"`
		} `json:"searchHouseholdUsers"`
	}
	decodeData(t, gr.Data, &searchRes)
	require.Len(t, searchRes.Search, 1)
	assert.Equal(t, idD, searchRes.Search[0].ID)

	// C invites D.
	status, gr = doGraphQL(t, srv, tokC, `mutation Invite($userId: ID!) {
		inviteHouseholdMember(userId: $userId) { id status fromUser { id } toUser { id } }
	}`, map[string]any{"userId": idD})
	require.Equal(t, http.StatusOK, status)
	var inviteRes struct {
		Invite struct {
			ID       string `json:"id"`
			Status   string `json:"status"`
			FromUser struct {
				ID string `json:"id"`
			} `json:"fromUser"`
			ToUser struct {
				ID string `json:"id"`
			} `json:"toUser"`
		} `json:"inviteHouseholdMember"`
	}
	decodeData(t, gr.Data, &inviteRes)
	assert.Equal(t, "PENDING", inviteRes.Invite.Status)
	assert.Equal(t, idC, inviteRes.Invite.FromUser.ID)
	assert.Equal(t, idD, inviteRes.Invite.ToUser.ID)

	// D sees the pending invite and accepts it.
	status, gr = doGraphQL(t, srv, tokD, `{ householdInvites { id status } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var invitesRes struct {
		Invites []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"householdInvites"`
	}
	decodeData(t, gr.Data, &invitesRes)
	require.Len(t, invitesRes.Invites, 1)

	status, gr = doGraphQL(t, srv, tokD, `mutation Accept($inviteId: ID!) {
		acceptHouseholdInvite(inviteId: $inviteId) { id myRole members { user { id } role isMe } }
	}`, map[string]any{"inviteId": inviteRes.Invite.ID})
	require.Equal(t, http.StatusOK, status)
	var acceptRes struct {
		Accept struct {
			ID      string `json:"id"`
			MyRole  string `json:"myRole"`
			Members []struct {
				User struct {
					ID string `json:"id"`
				} `json:"user"`
				Role string `json:"role"`
				IsMe bool   `json:"isMe"`
			} `json:"members"`
		} `json:"acceptHouseholdInvite"`
	}
	decodeData(t, gr.Data, &acceptRes)
	require.Len(t, acceptRes.Accept.Members, 2)
	// D joins as a member; C remains the owner.
	assert.Equal(t, "MEMBER", acceptRes.Accept.MyRole)
	roles := map[string]string{}
	for _, m := range acceptRes.Accept.Members {
		roles[m.User.ID] = m.Role
	}
	assert.Equal(t, "OWNER", roles[idC])
	assert.Equal(t, "MEMBER", roles[idD])

	// The invite fan-out produced an unread notification for C
	// (invite_accepted); D's feed holds invite_received.
	status, gr = doGraphQL(t, srv, tokC, `{ unreadNotificationCount }`, nil)
	require.Equal(t, http.StatusOK, status)
	var unreadC struct {
		Count int `json:"unreadNotificationCount"`
	}
	decodeData(t, gr.Data, &unreadC)
	assert.Equal(t, 1, unreadC.Count)
	status, gr = doGraphQL(t, srv, tokC, `mutation { markAllNotificationsRead }`, nil)
	require.Equal(t, http.StatusOK, status)

	// C puts an item in the shared pantry; D sees it.
	status, gr = doGraphQL(t, srv, tokC, `{ items(page: 1, pageSize: 1) { items { id } } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var itemsRes struct {
		Items struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		} `json:"items"`
	}
	decodeData(t, gr.Data, &itemsRes)
	require.NotEmpty(t, itemsRes.Items.Items)
	itemID := itemsRes.Items.Items[0].ID

	status, gr = doGraphQL(t, srv, tokC, `mutation Adjust($itemId: ID!) {
		adjustUserItem(itemId: $itemId, quantity: 3.0) { id currentQty }
	}`, map[string]any{"itemId": itemID})
	require.Equal(t, http.StatusOK, status)

	status, gr = doGraphQL(t, srv, tokD, `{ userItems { items { currentQty } pageInfo { totalCount } } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var pantryRes struct {
		UserItems struct {
			Items []struct {
				CurrentQty float64 `json:"currentQty"`
			} `json:"items"`
			PageInfo struct {
				TotalCount int `json:"totalCount"`
			} `json:"pageInfo"`
		} `json:"userItems"`
	}
	decodeData(t, gr.Data, &pantryRes)
	require.Equal(t, 1, pantryRes.UserItems.PageInfo.TotalCount, "household member should see shared pantry stock")
	assert.InDelta(t, 3.0, pantryRes.UserItems.Items[0].CurrentQty, 0.001)

	// D leaves: fresh household of one, shared stock stays behind.
	status, gr = doGraphQL(t, srv, tokD, `mutation { leaveHousehold }`, nil)
	require.Equal(t, http.StatusOK, status)

	status, gr = doGraphQL(t, srv, tokD, `{ myHousehold { id myRole members { user { id } role } } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var myHH struct {
		MyHousehold *struct {
			ID      string `json:"id"`
			MyRole  string `json:"myRole"`
			Members []struct {
				User struct {
					ID string `json:"id"`
				} `json:"user"`
				Role string `json:"role"`
			} `json:"members"`
		} `json:"myHousehold"`
	}
	decodeData(t, gr.Data, &myHH)
	require.NotNil(t, myHH.MyHousehold)
	require.Len(t, myHH.MyHousehold.Members, 1)
	assert.Equal(t, "OWNER", myHH.MyHousehold.MyRole)
	assert.NotEqual(t, acceptRes.Accept.ID, myHH.MyHousehold.ID)

	// C was notified that D left.
	status, gr = doGraphQL(t, srv, tokC, `{ unreadNotificationCount }`, nil)
	require.Equal(t, http.StatusOK, status)
	decodeData(t, gr.Data, &unreadC)
	assert.Equal(t, 1, unreadC.Count)

	status, gr = doGraphQL(t, srv, tokD, `{ userItems { pageInfo { totalCount } } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var afterLeave struct {
		UserItems struct {
			PageInfo struct {
				TotalCount int `json:"totalCount"`
			} `json:"pageInfo"`
		} `json:"userItems"`
	}
	decodeData(t, gr.Data, &afterLeave)
	assert.Equal(t, 0, afterLeave.UserItems.PageInfo.TotalCount)
}

// runHouseholdManagementTests exercises the multi-member and role surface:
// a three-member household, owner rename/setRole/transfer, the admin
// boundary, member removal, and the notification trail each step leaves.
func runHouseholdManagementTests(t *testing.T, srv *httptest.Server, issuer *testutil.TestIssuer) {
	tokE := issuer.Token(t, "hh-e", "hh-e@example.com", "HH E")
	tokF := issuer.Token(t, "hh-f", "hh-f@example.com", "HH F")
	tokG := issuer.Token(t, "hh-g", "hh-g@example.com", "HH G")

	meID := func(token string) string {
		status, gr := doGraphQL(t, srv, token, `{ me { id } }`, nil)
		require.Equal(t, http.StatusOK, status)
		var res struct {
			Me struct {
				ID string `json:"id"`
			} `json:"me"`
		}
		decodeData(t, gr.Data, &res)
		return res.Me.ID
	}
	idE, idF, idG := meID(tokE), meID(tokF), meID(tokG)

	inviteAndAccept := func(ownerTok, memberTok, memberID string) {
		// Invites require the target to be discoverable (LEN-29 finding 3);
		// the invitee opts in exactly as a real user would.
		status, gr := doGraphQL(t, srv, memberTok, `mutation OptIn {
			updateMyProfile(input: {isSearchable: true}) { id }
		}`, nil)
		require.Equal(t, http.StatusOK, status)
		require.Empty(t, gr.Errors)
		status, gr = doGraphQL(t, srv, ownerTok, `mutation Invite($userId: ID!) {
			inviteHouseholdMember(userId: $userId) { id }
		}`, map[string]any{"userId": memberID})
		require.Equal(t, http.StatusOK, status)
		var inv struct {
			Invite struct {
				ID string `json:"id"`
			} `json:"inviteHouseholdMember"`
		}
		decodeData(t, gr.Data, &inv)
		status, gr = doGraphQL(t, srv, memberTok, `mutation Accept($inviteId: ID!) {
			acceptHouseholdInvite(inviteId: $inviteId) { id }
		}`, map[string]any{"inviteId": inv.Invite.ID})
		require.Equal(t, http.StatusOK, status)
	}
	inviteAndAccept(tokE, tokF, idF)
	inviteAndAccept(tokE, tokG, idG)

	// Three-member household: E owner, F and G members.
	status, gr := doGraphQL(t, srv, tokE, `{ myHousehold { name myRole members { user { id } role } } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var hhRes struct {
		Household struct {
			Name    *string `json:"name"`
			MyRole  string  `json:"myRole"`
			Members []struct {
				User struct {
					ID string `json:"id"`
				} `json:"user"`
				Role string `json:"role"`
			} `json:"members"`
		} `json:"myHousehold"`
	}
	decodeData(t, gr.Data, &hhRes)
	require.Len(t, hhRes.Household.Members, 3)
	assert.Equal(t, "OWNER", hhRes.Household.MyRole)
	assert.Nil(t, hhRes.Household.Name)

	// E renames; F's feed records the event.
	status, gr = doGraphQL(t, srv, tokE, `mutation { renameHousehold(name: "Casa E") { name } }`, nil)
	require.Equal(t, http.StatusOK, status)
	status, gr = doGraphQL(t, srv, tokF, `{ myNotifications { kind actor { id } } unreadNotificationCount }`, nil)
	require.Equal(t, http.StatusOK, status)
	var notifRes struct {
		Notifs []struct {
			Kind  string `json:"kind"`
			Actor *struct {
				ID string `json:"id"`
			} `json:"actor"`
		} `json:"myNotifications"`
		Unread int `json:"unreadNotificationCount"`
	}
	decodeData(t, gr.Data, &notifRes)
	kinds := map[string]bool{}
	for _, n := range notifRes.Notifs {
		kinds[n.Kind] = true
	}
	assert.True(t, kinds["HOUSEHOLD_RENAMED"], "rename must fan out to members")
	assert.True(t, kinds["MEMBER_JOINED"], "accepts must notify existing members")
	assert.Greater(t, notifRes.Unread, 0)

	// E promotes G to admin.
	status, gr = doGraphQL(t, srv, tokE, `mutation SetRole($userId: ID!) {
		setHouseholdRole(userId: $userId, role: ADMIN) { members { user { id } role } }
	}`, map[string]any{"userId": idG})
	require.Equal(t, http.StatusOK, status)
	var roleRes struct {
		HH struct {
			Members []struct {
				User struct {
					ID string `json:"id"`
				} `json:"user"`
				Role string `json:"role"`
			} `json:"members"`
		} `json:"setHouseholdRole"`
	}
	decodeData(t, gr.Data, &roleRes)
	roles := map[string]string{}
	for _, m := range roleRes.HH.Members {
		roles[m.User.ID] = m.Role
	}
	assert.Equal(t, "ADMIN", roles[idG])
	assert.Equal(t, "OWNER", roles[idE])

	// Admins cannot transfer ownership or set roles — owner-only.
	_, grErr := doGraphQLExpectErrors(t, srv, tokG, `mutation Transfer($userId: ID!) {
		transferHouseholdOwnership(userId: $userId) { id }
	}`, map[string]any{"userId": idF})
	require.NotEmpty(t, grErr.Errors)
	assert.Equal(t, codeForbidden, grErr.Errors[0].Extensions["code"])

	// Admins can remove a member: G removes F.
	status, gr = doGraphQL(t, srv, tokG, `mutation Remove($userId: ID!) {
		removeHouseholdMember(userId: $userId) { members { user { id } } }
	}`, map[string]any{"userId": idF})
	require.Equal(t, http.StatusOK, status)
	var removeRes struct {
		HH struct {
			Members []struct {
				User struct {
					ID string `json:"id"`
				} `json:"user"`
			} `json:"members"`
		} `json:"removeHouseholdMember"`
	}
	decodeData(t, gr.Data, &removeRes)
	require.Len(t, removeRes.HH.Members, 2)

	// F lands in a fresh single-member household with a removal notice.
	status, gr = doGraphQL(t, srv, tokF, `{ myHousehold { myRole } myNotifications { kind } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var fRes struct {
		HH *struct {
			MyRole string `json:"myRole"`
		} `json:"myHousehold"`
		Notifs []struct {
			Kind string `json:"kind"`
		} `json:"myNotifications"`
	}
	decodeData(t, gr.Data, &fRes)
	require.NotNil(t, fRes.HH)
	assert.Equal(t, "OWNER", fRes.HH.MyRole)
	fKinds := map[string]bool{}
	for _, n := range fRes.Notifs {
		fKinds[n.Kind] = true
	}
	assert.True(t, fKinds["MEMBER_REMOVED"], "removed member must be notified")

	// E transfers ownership to G, then leaves as a member.
	status, gr = doGraphQL(t, srv, tokE, `mutation Transfer($userId: ID!) {
		transferHouseholdOwnership(userId: $userId) { myRole members { user { id } role } }
	}`, map[string]any{"userId": idG})
	require.Equal(t, http.StatusOK, status)
	var transferRes struct {
		HH struct {
			MyRole  string `json:"myRole"`
			Members []struct {
				User struct {
					ID string `json:"id"`
				} `json:"user"`
				Role string `json:"role"`
			} `json:"members"`
		} `json:"transferHouseholdOwnership"`
	}
	decodeData(t, gr.Data, &transferRes)
	assert.Equal(t, "MEMBER", transferRes.HH.MyRole)
	roles = map[string]string{}
	for _, m := range transferRes.HH.Members {
		roles[m.User.ID] = m.Role
	}
	assert.Equal(t, "OWNER", roles[idG])

	status, gr = doGraphQL(t, srv, tokE, `mutation { leaveHousehold }`, nil)
	require.Equal(t, http.StatusOK, status)

	// G is sole owner of the remaining household; the rename persisted.
	status, gr = doGraphQL(t, srv, tokG, `{ myHousehold { name myRole members { user { id } } } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var gRes struct {
		HH struct {
			Name    *string `json:"name"`
			MyRole  string  `json:"myRole"`
			Members []struct {
				User struct {
					ID string `json:"id"`
				} `json:"user"`
			} `json:"members"`
		} `json:"myHousehold"`
	}
	decodeData(t, gr.Data, &gRes)
	require.Len(t, gRes.HH.Members, 1)
	assert.Equal(t, "OWNER", gRes.HH.MyRole)
	require.NotNil(t, gRes.HH.Name)
	assert.Equal(t, "Casa E", *gRes.HH.Name)
}

// runMultiHouseholdTests exercises the LEN-26 surface end to end:
// accepting adds a membership instead of moving, myHouseholds lists both,
// setActiveHousehold switches scope (including notification feeds),
// createHousehold spawns a third, the merge option dissolves a sole-owned
// source (and rejects shared ones), and leaveHousehold targets a specific
// household without touching the active pointer.
func runMultiHouseholdTests(t *testing.T, srv *httptest.Server, issuer *testutil.TestIssuer) {
	tokK := issuer.Token(t, "mh-k", "mh-k@example.com", "MH K")
	tokL := issuer.Token(t, "mh-l", "mh-l@example.com", "MH L")

	type hhLite struct {
		ID       string `json:"id"`
		IsActive bool   `json:"isActive"`
		MyRole   string `json:"myRole"`
	}
	myHouseholds := func(token string) []hhLite {
		t.Helper()
		status, gr := doGraphQL(t, srv, token, `{ myHouseholds { id isActive myRole } }`, nil)
		require.Equal(t, http.StatusOK, status)
		var res struct {
			HHs []hhLite `json:"myHouseholds"`
		}
		decodeData(t, gr.Data, &res)
		return res.HHs
	}
	activeID := func(token string) string {
		t.Helper()
		for _, hh := range myHouseholds(token) {
			if hh.IsActive {
				return hh.ID
			}
		}
		return ""
	}
	notifKinds := func(token string) map[string]bool {
		t.Helper()
		status, gr := doGraphQL(t, srv, token, `{ myNotifications { kind } }`, nil)
		require.Equal(t, http.StatusOK, status)
		var res struct {
			Notifs []struct {
				Kind string `json:"kind"`
			} `json:"myNotifications"`
		}
		decodeData(t, gr.Data, &res)
		out := map[string]bool{}
		for _, n := range res.Notifs {
			out[n.Kind] = true
		}
		return out
	}
	meID := func(token string) string {
		t.Helper()
		status, gr := doGraphQL(t, srv, token, `{ me { id } }`, nil)
		require.Equal(t, http.StatusOK, status)
		var res struct {
			Me struct {
				ID string `json:"id"`
			} `json:"me"`
		}
		decodeData(t, gr.Data, &res)
		return res.Me.ID
	}
	invite := func(ownerTok, memberID string) string {
		t.Helper()
		status, gr := doGraphQL(t, srv, ownerTok, `mutation Invite($userId: ID!) {
			inviteHouseholdMember(userId: $userId) { id }
		}`, map[string]any{"userId": memberID})
		require.Equal(t, http.StatusOK, status)
		var res struct {
			Invite struct {
				ID string `json:"id"`
			} `json:"inviteHouseholdMember"`
		}
		decodeData(t, gr.Data, &res)
		return res.Invite.ID
	}
	accept := func(memberTok, inviteID string, mergeFrom any) {
		t.Helper()
		status, gr := doGraphQL(t, srv, memberTok, `mutation Accept($inviteId: ID!, $mergeFrom: ID) {
			acceptHouseholdInvite(inviteId: $inviteId, mergeFromHouseholdId: $mergeFrom) { id }
		}`, map[string]any{"inviteId": inviteID, "mergeFrom": mergeFrom})
		require.Equal(t, http.StatusOK, status)
		require.Empty(t, gr.Errors)
	}

	// --- accept adds a membership; the old household is kept ---
	idK := meID(tokK)
	kSolo := activeID(tokK)
	require.NotEmpty(t, kSolo)
	status, gr := doGraphQL(t, srv, tokK, `mutation { updateMyProfile(input: {isSearchable: true}) { id } }`, nil)
	require.Equal(t, http.StatusOK, status)
	inviteID := invite(tokL, idK)
	lHH := activeID(tokL)
	accept(tokK, inviteID, nil)

	mine := myHouseholds(tokK)
	require.Len(t, mine, 2, "accept must add a membership, not move")
	assert.Equal(t, lHH, activeID(tokK), "accepting activates the joined household")
	byID := map[string]hhLite{}
	for _, hh := range mine {
		byID[hh.ID] = hh
	}
	assert.Equal(t, "OWNER", byID[kSolo].MyRole, "solo household membership survives")
	assert.Equal(t, "MEMBER", byID[lHH].MyRole)

	// --- notification feed follows the active household ---
	// K switches back to the solo household FIRST; then L's rename writes
	// a household-scoped notice that must stay invisible until K switches
	// back to L's.
	status, _ = doGraphQL(t, srv, tokK, `mutation Switch($id: ID!) {
		setActiveHousehold(householdId: $id) { id isActive }
	}`, map[string]any{"id": kSolo})
	require.Equal(t, http.StatusOK, status)
	status, _ = doGraphQL(t, srv, tokL, `mutation { renameHousehold(name: "Casa L") { id } }`, nil)
	require.Equal(t, http.StatusOK, status)
	assert.False(t, notifKinds(tokK)["HOUSEHOLD_RENAMED"], "solo feed excludes L's household notices")
	// The user-global invite_received notice is visible in every feed.
	assert.True(t, notifKinds(tokK)["INVITE_RECEIVED"])
	status, _ = doGraphQL(t, srv, tokK, `mutation Switch($id: ID!) {
		setActiveHousehold(householdId: $id) { id isActive }
	}`, map[string]any{"id": lHH})
	require.Equal(t, http.StatusOK, status)
	assert.True(t, notifKinds(tokK)["HOUSEHOLD_RENAMED"], "switching back reveals L's notices")

	// --- switching to a household you don't belong to fails ---
	status, gr = doGraphQL(t, srv, tokL, `mutation CreateSolo { createHousehold(name: "L Annex") { id } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var annexRes struct {
		HH hhLite `json:"createHousehold"`
	}
	decodeData(t, gr.Data, &annexRes)
	_, grErr := doGraphQLExpectErrors(t, srv, tokK, `mutation Switch($id: ID!) {
		setActiveHousehold(householdId: $id) { id }
	}`, map[string]any{"id": annexRes.HH.ID})
	require.NotEmpty(t, grErr.Errors)

	// --- createHousehold spawns and activates a third household ---
	status, gr = doGraphQL(t, srv, tokK, `mutation { createHousehold(name: "Beach House") { id name isActive myRole } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var createRes struct {
		HH struct {
			ID       string  `json:"id"`
			Name     *string `json:"name"`
			IsActive bool    `json:"isActive"`
			MyRole   string  `json:"myRole"`
		} `json:"createHousehold"`
	}
	decodeData(t, gr.Data, &createRes)
	assert.Equal(t, "Beach House", *createRes.HH.Name)
	assert.True(t, createRes.HH.IsActive)
	assert.Equal(t, "OWNER", createRes.HH.MyRole)
	require.Len(t, myHouseholds(tokK), 3)

	// --- merge: sole-owned source dissolves into the joined household ---
	tokM := issuer.Token(t, "mh-m", "mh-m@example.com", "MH M")
	tokN := issuer.Token(t, "mh-n", "mh-n@example.com", "MH N")
	idM := meID(tokM)
	mSolo := activeID(tokM)
	// Stock M's solo pantry so the merge has data to move.
	status, gr = doGraphQL(t, srv, tokM, `{ items(page: 1, pageSize: 1) { items { id } } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var itemsRes struct {
		Items struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		} `json:"items"`
	}
	decodeData(t, gr.Data, &itemsRes)
	require.NotEmpty(t, itemsRes.Items.Items)
	status, gr = doGraphQL(t, srv, tokM, `mutation Stock($itemId: ID!) {
		adjustUserItem(itemId: $itemId, quantity: 2.0) { id }
	}`, map[string]any{"itemId": itemsRes.Items.Items[0].ID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)

	status, gr = doGraphQL(t, srv, tokM, `mutation { updateMyProfile(input: {isSearchable: true}) { id } }`, nil)
	require.Equal(t, http.StatusOK, status)
	accept(tokM, invite(tokN, idM), mSolo)

	mine = myHouseholds(tokM)
	require.Len(t, mine, 1, "merge must dissolve the solo source household")
	assert.Equal(t, activeID(tokN), mine[0].ID)
	// The moved stock is visible under N's household (now M's active).
	status, gr = doGraphQL(t, srv, tokM, `{ userItems { pageInfo { totalCount } } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var stockRes struct {
		UI struct {
			PageInfo struct {
				TotalCount int `json:"totalCount"`
			} `json:"pageInfo"`
		} `json:"userItems"`
	}
	decodeData(t, gr.Data, &stockRes)
	assert.Equal(t, 1, stockRes.UI.PageInfo.TotalCount, "merged pantry item must land in the joined household")

	// --- merge from a shared household is rejected; the invite stays
	// pending because the whole transaction rolled back ---
	tokO := issuer.Token(t, "mh-o", "mh-o@example.com", "MH O")
	tokP := issuer.Token(t, "mh-p", "mh-p@example.com", "MH P")
	tokQ := issuer.Token(t, "mh-q", "mh-q@example.com", "MH Q")
	idO, idP := meID(tokO), meID(tokP)
	status, gr = doGraphQL(t, srv, tokP, `mutation { updateMyProfile(input: {isSearchable: true}) { id } }`, nil)
	require.Equal(t, http.StatusOK, status)
	status, gr = doGraphQL(t, srv, tokO, `mutation { updateMyProfile(input: {isSearchable: true}) { id } }`, nil)
	require.Equal(t, http.StatusOK, status)
	accept(tokP, invite(tokO, idP), nil)
	sharedHH := activeID(tokO) // O's original solo, now shared with P

	invQ := invite(tokQ, idO)
	_, grErr = doGraphQLExpectErrors(t, srv, tokO, `mutation Accept($inviteId: ID!, $mergeFrom: ID) {
		acceptHouseholdInvite(inviteId: $inviteId, mergeFromHouseholdId: $mergeFrom) { id }
	}`, map[string]any{"inviteId": invQ, "mergeFrom": sharedHH})
	require.NotEmpty(t, grErr.Errors, "shared households must not dissolve")
	// The rejected accept rolled the invite back to pending — a plain
	// re-accept still works.
	accept(tokO, invQ, nil)
	assert.Equal(t, activeID(tokQ), activeID(tokO))
	mine = myHouseholds(tokO)
	require.Len(t, mine, 2, "kept the shared household plus the joined one")

	// --- leaving a non-active household drops only that membership ---
	status, gr = doGraphQL(t, srv, tokO, `mutation Leave($id: ID) {
		leaveHousehold(householdId: $id)
	}`, map[string]any{"id": sharedHH})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	mine = myHouseholds(tokO)
	require.Len(t, mine, 1)
	assert.Equal(t, activeID(tokQ), activeID(tokO), "leaving the inactive household must not move the pointer")
	// O is no longer a member of the shared household — P still is.
	pMine := myHouseholds(tokP)
	require.Len(t, pMine, 2, "P keeps the shared household and its original solo")
	sharedOK := false
	for _, hh := range pMine {
		if hh.ID == sharedHH {
			sharedOK = true
		}
	}
	assert.True(t, sharedOK)

	// --- pantry isolation: stock stays inside the household it was
	// added to, even though K holds three memberships ---
	// K's active household is "Beach House" (created and activated above).
	kItem := itemsRes.Items.Items[0].ID
	status, gr = doGraphQL(t, srv, tokK, `mutation Stock($itemId: ID!) {
		adjustUserItem(itemId: $itemId, quantity: 1.0) { id }
	}`, map[string]any{"itemId": kItem})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)

	pantryHas := func(token, itemID string) bool {
		t.Helper()
		status, gr := doGraphQL(t, srv, token, `{ userItems(page: 1, pageSize: 100) { items { item { id } } } }`, nil)
		require.Equal(t, http.StatusOK, status)
		var res struct {
			UI struct {
				Items []struct {
					Item struct {
						ID string `json:"id"`
					} `json:"item"`
				} `json:"items"`
			} `json:"userItems"`
		}
		decodeData(t, gr.Data, &res)
		for _, ui := range res.UI.Items {
			if ui.Item.ID == itemID {
				return true
			}
		}
		return false
	}
	beachHH := activeID(tokK)
	assert.True(t, pantryHas(tokK, kItem), "stocked item must be in the active household's pantry")

	status, _ = doGraphQL(t, srv, tokK, `mutation Switch($id: ID!) {
		setActiveHousehold(householdId: $id) { id }
	}`, map[string]any{"id": kSolo})
	require.Equal(t, http.StatusOK, status)
	assert.False(t, pantryHas(tokK, kItem), "another household's pantry must not leak into the solo household")

	status, _ = doGraphQL(t, srv, tokK, `mutation Switch($id: ID!) {
		setActiveHousehold(householdId: $id) { id }
	}`, map[string]any{"id": lHH})
	require.Equal(t, http.StatusOK, status)
	assert.False(t, pantryHas(tokK, kItem), "the joined household's pantry must not leak either")
	status, _ = doGraphQL(t, srv, tokK, `mutation Switch($id: ID!) {
		setActiveHousehold(householdId: $id) { id }
	}`, map[string]any{"id": beachHH})
	require.Equal(t, http.StatusOK, status)
	assert.True(t, pantryHas(tokK, kItem), "switching back restores the stocked household's pantry")

	// --- allergen records follow the member into every household ---
	// K records a milk allergy; warnings name K wherever K is a member,
	// and a household K doesn't belong to sees no warning for K.
	adminTok := issuer.Token(t, "mh-admin", "auth@example.com", "MH Admin")
	status, gr = doGraphQL(t, srv, adminTok, `{ allergens { id name } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var allergenRes struct {
		Allergens []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"allergens"`
	}
	decodeData(t, gr.Data, &allergenRes)
	milkID := ""
	for _, a := range allergenRes.Allergens {
		if a.Name == "milk" {
			milkID = a.ID
		}
	}
	require.NotEmpty(t, milkID, "seed catalog must contain the milk allergen")

	status, gr = doGraphQL(t, srv, adminTok, `mutation Flag($itemId: ID!, $allergenId: ID!) {
		setItemAllergen(itemId: $itemId, allergenId: $allergenId, kind: contains)
	}`, map[string]any{"itemId": kItem, "allergenId": milkID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	status, gr = doGraphQL(t, srv, tokK, `mutation { acceptDisclaimer }`, nil)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	status, gr = doGraphQL(t, srv, tokK, `mutation Allergy($allergenId: ID!) {
		setMyAllergy(allergenId: $allergenId, kind: allergy, on: true)
	}`, map[string]any{"allergenId": milkID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)

	// allergyWarnings resolve through the pantry row, which preloads the
	// allergy context scoped to the caller's ACTIVE household members.
	warnsK := func(token string) bool {
		t.Helper()
		status, gr := doGraphQL(t, srv, token, `{ userItems(page: 1, pageSize: 100) {
			items { item { id allergyWarnings { member { displayName } } } }
		} }`, nil)
		require.Equal(t, http.StatusOK, status)
		var res struct {
			UI struct {
				Items []struct {
					Item struct {
						ID       string `json:"id"`
						Warnings []struct {
							Member struct {
								DisplayName *string `json:"displayName"`
							} `json:"member"`
						} `json:"allergyWarnings"`
					} `json:"item"`
				} `json:"items"`
			} `json:"userItems"`
		}
		decodeData(t, gr.Data, &res)
		for _, ui := range res.UI.Items {
			if ui.Item.ID != kItem {
				continue
			}
			for _, w := range ui.Item.Warnings {
				if w.Member.DisplayName != nil && *w.Member.DisplayName == "MH K" {
					return true
				}
			}
		}
		return false
	}
	assert.True(t, warnsK(tokK), "K's record must warn in Beach House")

	// The same item in the joined household's pantry still warns for K —
	// the record is user-scoped and K is a member there.
	status, _ = doGraphQL(t, srv, tokK, `mutation Switch($id: ID!) {
		setActiveHousehold(householdId: $id) { id }
	}`, map[string]any{"id": lHH})
	require.Equal(t, http.StatusOK, status)
	status, gr = doGraphQL(t, srv, tokK, `mutation Stock($itemId: ID!) {
		adjustUserItem(itemId: $itemId, quantity: 1.0) { id }
	}`, map[string]any{"itemId": kItem})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	assert.True(t, warnsK(tokK), "K's record must warn in the joined household too")

	// L's annex has no K membership — the same item there warns nobody.
	status, gr = doGraphQL(t, srv, tokL, `mutation Stock($itemId: ID!) {
		adjustUserItem(itemId: $itemId, quantity: 1.0) { id }
	}`, map[string]any{"itemId": kItem})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	assert.False(t, warnsK(tokL), "L's annex has no K membership — no warning for K there")
}

// TestIntegrationGroceryTogglePantrySync exercises the atomic toggle +
// pantry adjustment path in ToggleGroceryItemChecked (A2-01): checking a
// catalog item must add its quantity to the user's pantry, and
// unchecking must subtract it back — both inside one transaction.
func TestIntegrationGroceryTogglePantrySync(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)

	invSvc := inventory.NewService(pool)
	grocerySvc := grocery.NewService(pool)
	upSvc := userprefs.NewService(pool)

	userID := testutil.MustUser(ctx, t, pool, "toggle-sync@example.com")

	brand, err := invSvc.CreateBrand(ctx, "IT Toggle Brand", "it")
	require.NoError(t, err)
	cat, err := invSvc.CreateCategory(ctx, "IT Toggle Category", "", false, "it")
	require.NoError(t, err)
	unit, err := invSvc.GetUnitByName(ctx, "each")
	require.NoError(t, err)
	netWeight := 1.0
	item, err := invSvc.CreateItem(ctx, inventory.Item{
		Name:       "IT Toggle Item",
		BrandID:    &brand.BrandID,
		CategoryID: cat.CategoryID,
		UnitID:     unit.UnitID,
		NetWeight:  &netWeight,
	}, "it")
	require.NoError(t, err)

	list, err := grocerySvc.CreateGroceryList(ctx, userID, nil, "it")
	require.NoError(t, err)
	gli, err := grocerySvc.AddGroceryListItem(ctx, grocery.GroceryListItem{
		GroceryListID:  list.GroceryListID,
		ItemID:         &item.ItemID,
		QuantityNeeded: 3.0,
		UnitID:         &item.UnitID,
	}, userID, "it")
	require.NoError(t, err)

	resolver := NewResolver(pool, Services{
		Analytics: analytics.NewService(pool, analytics.Config{}),
		Grocery:   grocerySvc,
		Inventory: invSvc,
		MealPlan:  mealplan.NewService(pool),
		Recipe:    recipe.NewService(pool),
		UserPrefs: upSvc,
		Wine:      wine.NewService(pool),
		Identity:  identity.NewService(pool),
	}, Options{})

	uctx := currentuser.WithUser(ctx, currentuser.User{UserID: userID, HouseholdID: userID, Email: "toggle-sync@example.com"})
	gliID := graphql.ID(strconv.FormatInt(gli.GroceryListItemID, 10))

	toggled, err := resolver.ToggleGroceryItemChecked(uctx, struct{ GroceryListItemID graphql.ID }{GroceryListItemID: gliID})
	require.NoError(t, err)
	assert.True(t, toggled.IsChecked())

	pantry, err := upSvc.GetHouseholdItemByItem(ctx, userID, item.ItemID)
	require.NoError(t, err)
	require.NotNil(t, pantry, "checking the item should create a pantry row")
	assert.InDelta(t, 3.0, pantry.CurrentQty, 0.0001)

	untoggled, err := resolver.ToggleGroceryItemChecked(uctx, struct{ GroceryListItemID graphql.ID }{GroceryListItemID: gliID})
	require.NoError(t, err)
	assert.False(t, untoggled.IsChecked())

	pantry, err = upSvc.GetHouseholdItemByItem(ctx, userID, item.ItemID)
	require.NoError(t, err)
	require.NotNil(t, pantry)
	assert.InDelta(t, 0.0, pantry.CurrentQty, 0.0001)
}

// TestIntegrationGenerateGroceryList exercises the composed generation
// path (A1-04): two recipes sharing an ingredient produce one aggregated
// grocery line with the summed quantity minus pantry stock, all inside
// one unit of work.
func TestIntegrationGenerateGroceryList(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	ctx := context.Background()
	pool, err := testutil.SharedTestDB(t, ctx)
	require.NoError(t, err)

	invSvc := inventory.NewService(pool)
	grocerySvc := grocery.NewService(pool)
	mpSvc := mealplan.NewService(pool)
	recipeSvc := recipe.NewService(pool)
	upSvc := userprefs.NewService(pool)

	userID := testutil.MustUser(ctx, t, pool, "grocery-gen@example.com")

	brand, err := invSvc.CreateBrand(ctx, "IT Gen Brand", "it")
	require.NoError(t, err)
	cat, err := invSvc.CreateCategory(ctx, "IT Gen Category", "", false, "it")
	require.NoError(t, err)
	kg, err := invSvc.GetUnitByName(ctx, "kilogram")
	require.NoError(t, err)
	flour, err := invSvc.CreateItem(ctx, inventory.Item{
		Name: "IT Gen Flour", BrandID: &brand.BrandID, CategoryID: cat.CategoryID, UnitID: kg.UnitID,
	}, "it")
	require.NoError(t, err)

	servings := int32(4)
	mkRecipe := func(name string, flourKg float64) recipe.Recipe {
		rec, err := recipeSvc.CreateRecipeWithChildren(ctx,
			recipe.Recipe{Name: name, IsActive: true, Servings: &servings},
			[]recipe.RecipeItem{{ItemID: ptrInt64(flour.ItemID), Quantity: flourKg, UnitID: kg.UnitID}},
			nil, "it")
		require.NoError(t, err)
		return rec
	}
	bread := mkRecipe("IT Gen Bread", 2)
	cake := mkRecipe("IT Gen Cake", 1)

	plan, err := mpSvc.CreateMealPlan(ctx, mealplan.MealPlan{
		HouseholdID: userID, Name: "IT Gen Plan", WeekStartDate: time.Now(), IsActive: true,
	}, "it")
	require.NoError(t, err)
	for i, rec := range []recipe.Recipe{bread, cake} {
		_, err = mpSvc.AddMealSlot(ctx, mealplan.MealSlot{
			MealPlanID: plan.MealPlanID, DayOfWeek: int16(i + 1), MealType: "dinner", RecipeID: &rec.RecipeID,
		}, userID, "it")
		require.NoError(t, err)
	}

	// Pantry already holds 1 kg of flour.
	_, err = upSvc.UpsertHouseholdItem(ctx, userprefs.HouseholdItem{
		HouseholdID: userID, ItemID: flour.ItemID, CurrentQty: 1,
	}, "it")
	require.NoError(t, err)

	resolver := NewResolver(pool, Services{
		Analytics: analytics.NewService(pool, analytics.Config{}),
		Grocery:   grocerySvc,
		Inventory: invSvc,
		MealPlan:  mpSvc,
		Recipe:    recipeSvc,
		UserPrefs: upSvc,
		Wine:      wine.NewService(pool),
		Identity:  identity.NewService(pool),
	}, Options{})
	uctx := currentuser.WithUser(ctx, currentuser.User{UserID: userID, HouseholdID: userID, Email: "grocery-gen@example.com"})
	planID := graphql.ID(strconv.FormatInt(plan.MealPlanID, 10))

	res, err := resolver.GenerateGroceryList(uctx, struct{ MealPlanID *graphql.ID }{MealPlanID: &planID})
	require.NoError(t, err)
	items, err := res.Items(ctx)
	require.NoError(t, err)
	require.Len(t, items, 1, "two recipes sharing flour must aggregate to one line")
	assert.InDelta(t, 2.0, items[0].QuantityNeeded(), 0.0001, "3 kg needed minus 1 kg on hand")

	// A fully stocked pantry omits the line entirely.
	_, err = upSvc.UpsertHouseholdItem(ctx, userprefs.HouseholdItem{
		HouseholdID: userID, ItemID: flour.ItemID, CurrentQty: 10,
	}, "it")
	require.NoError(t, err)
	res2, err := resolver.GenerateGroceryList(uctx, struct{ MealPlanID *graphql.ID }{MealPlanID: &planID})
	require.NoError(t, err)
	items2, err := res2.Items(ctx)
	require.NoError(t, err)
	assert.Empty(t, items2, "fully stocked pantry produces no grocery lines")

	// Regenerate-in-place: generation against the same plan reuses the
	// same list — no duplicate is created, generated lines are refreshed,
	// and manual lines survive.
	assert.Equal(t, res.ID(), res2.ID(), "second generation must reuse the same list")
	lists, err := grocerySvc.ListGroceryLists(ctx, userID, "", false, 50, 0)
	require.NoError(t, err)
	assert.Len(t, lists, 1, "regeneration must not stack up duplicate lists")

	listID, err := strconv.ParseInt(string(res.ID()), 10, 64)
	require.NoError(t, err)
	_, err = grocerySvc.AddGroceryListItem(ctx, grocery.GroceryListItem{
		GroceryListID:  listID,
		ManualItemName: "IT Gen Candles",
		Source:         "manual",
		QuantityNeeded: 1,
	}, userID, "it")
	require.NoError(t, err)

	// Drop pantry stock so the plan contributes again, then regenerate.
	_, err = upSvc.UpsertHouseholdItem(ctx, userprefs.HouseholdItem{
		HouseholdID: userID, ItemID: flour.ItemID, CurrentQty: 0,
	}, "it")
	require.NoError(t, err)
	res3, err := resolver.GenerateGroceryList(uctx, struct{ MealPlanID *graphql.ID }{MealPlanID: &planID})
	require.NoError(t, err)
	assert.Equal(t, res.ID(), res3.ID())
	items3, err := res3.Items(ctx)
	require.NoError(t, err)
	require.Len(t, items3, 2, "regenerated flour line plus preserved manual line")

	var sawManual, sawGenerated bool
	for _, it := range items3 {
		switch it.Source() {
		case "manual":
			sawManual = true
		case "mealplan":
			sawGenerated = true
			assert.InDelta(t, 3.0, it.QuantityNeeded(), 0.0001)
		}
	}
	assert.True(t, sawManual, "manual lines survive regeneration")
	assert.True(t, sawGenerated, "generated lines are recomputed")
}

// doGraphQL posts a query and requires a clean response: decodable body
// and zero GraphQL errors. Negative tests that expect errors must use
// doGraphQLExpectErrors so a regression can never hide behind a swallowed
// error.
func doGraphQL(t *testing.T, srv *httptest.Server, token, query string, vars map[string]any) (int, graphqlResponse) {
	t.Helper()
	status, gr := doGraphQLExpectErrors(t, srv, token, query, vars)
	for _, e := range gr.Errors {
		t.Logf("graphql error: %s", e.Message)
	}
	require.Empty(t, gr.Errors, "unexpected graphql errors")
	return status, gr
}

// doGraphQLExpectErrors is doGraphQL without the error assertion, for
// tests that exercise rejection paths (401s, FORBIDDEN, validation).
func doGraphQLExpectErrors(t *testing.T, srv *httptest.Server, token, query string, vars map[string]any) (int, graphqlResponse) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"query":     query,
		"variables": vars,
	})
	require.NoError(t, err)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/graphql", bytes.NewReader(payload))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	var gr graphqlResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&gr), "graphql response must decode")
	return resp.StatusCode, gr
}

func decodeData(t *testing.T, data json.RawMessage, v any) {
	t.Helper()
	require.NoError(t, json.Unmarshal(data, v))
}

func containsBrand(brands []struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}, id string) bool {
	for _, b := range brands {
		if b.ID == id {
			return true
		}
	}
	return false
}

func findGroceryItemChecked(items []struct {
	ID             string  `json:"id"`
	ManualItemName string  `json:"manualItemName"`
	QuantityNeeded float64 `json:"quantityNeeded"`
	UnitOfMeasure  string  `json:"unitOfMeasure"`
	IsChecked      bool    `json:"isChecked"`
}, id string) bool {
	for _, it := range items {
		if it.ID == id {
			return it.IsChecked
		}
	}
	return false
}

func containsUserItemID(items []struct {
	ID         string  `json:"id"`
	CurrentQty float64 `json:"currentQty"`
	Item       struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"item"`
}, id string) bool {
	for _, it := range items {
		if it.ID == id {
			return true
		}
	}
	return false
}

func containsID(items []struct {
	ID string `json:"id"`
}, id string) bool {
	for _, it := range items {
		if it.ID == id {
			return true
		}
	}
	return false
}

// runEventTests exercises the household-scoped event surface: a two-member
// household where both members see and mutate shared events, the
// event_created/event_updated/event_deleted notification fan-out, target-time
// validation, and isolation from other households.
func runEventTests(t *testing.T, srv *httptest.Server, issuer *testutil.TestIssuer) {
	tokH := issuer.Token(t, "ev-h", "ev-h@example.com", "EV H")
	tokI := issuer.Token(t, "ev-i", "ev-i@example.com", "EV I")
	tokJ := issuer.Token(t, "ev-j", "ev-j@example.com", "EV J")

	meID := func(token string) string {
		status, gr := doGraphQL(t, srv, token, `{ me { id } }`, nil)
		require.Equal(t, http.StatusOK, status)
		var res struct {
			Me struct {
				ID string `json:"id"`
			} `json:"me"`
		}
		decodeData(t, gr.Data, &res)
		return res.Me.ID
	}
	idI := meID(tokI)

	// H invites I; I accepts. J stays in a household of one. Invites
	// require the target to be discoverable, so I opts in first.
	status, gr := doGraphQL(t, srv, tokI, `mutation OptIn {
		updateMyProfile(input: {isSearchable: true}) { id }
	}`, nil)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	status, gr = doGraphQL(t, srv, tokH, `mutation Invite($userId: ID!) {
		inviteHouseholdMember(userId: $userId) { id }
	}`, map[string]any{"userId": idI})
	require.Equal(t, http.StatusOK, status)
	var inviteRes struct {
		Invite struct {
			ID string `json:"id"`
		} `json:"inviteHouseholdMember"`
	}
	decodeData(t, gr.Data, &inviteRes)

	status, gr = doGraphQL(t, srv, tokI, `mutation Accept($inviteId: ID!) {
		acceptHouseholdInvite(inviteId: $inviteId) { id }
	}`, map[string]any{"inviteId": inviteRes.Invite.ID})
	require.Equal(t, http.StatusOK, status)

	// Clear H's invite_accepted notification so the unread counts below
	// reflect only event activity.
	status, gr = doGraphQL(t, srv, tokH, `mutation { markAllNotificationsRead }`, nil)
	require.Equal(t, http.StatusOK, status)

	// H creates an event; I sees it listed (shared household scope) and is
	// notified with the event deep-link.
	status, gr = doGraphQL(t, srv, tokH, `mutation {
		createFoodEvent(input: { name: "Friendsgiving", eventDate: "2026-11-26", slotGranularityMinutes: 30 }) {
			id name eventDate slotGranularityMinutes isActive
		}
	}`, nil)
	require.Equal(t, http.StatusOK, status)
	var createRes struct {
		Event struct {
			ID                     string `json:"id"`
			Name                   string `json:"name"`
			EventDate              string `json:"eventDate"`
			SlotGranularityMinutes int    `json:"slotGranularityMinutes"`
			IsActive               bool   `json:"isActive"`
		} `json:"createFoodEvent"`
	}
	decodeData(t, gr.Data, &createRes)
	eventID := createRes.Event.ID
	assert.Equal(t, "Friendsgiving", createRes.Event.Name)
	assert.Equal(t, "2026-11-26", createRes.Event.EventDate)
	assert.Equal(t, 30, createRes.Event.SlotGranularityMinutes)
	assert.True(t, createRes.Event.IsActive)

	status, gr = doGraphQL(t, srv, tokI, `{
		foodEvents(page: 1, pageSize: 10) {
			items { id name }
			pageInfo { totalCount }
		}
	}`, nil)
	require.Equal(t, http.StatusOK, status)
	var listRes struct {
		FoodEvents struct {
			Items []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"items"`
			PageInfo struct {
				TotalCount int `json:"totalCount"`
			} `json:"pageInfo"`
		} `json:"foodEvents"`
	}
	decodeData(t, gr.Data, &listRes)
	require.Len(t, listRes.FoodEvents.Items, 1)
	assert.Equal(t, eventID, listRes.FoodEvents.Items[0].ID)

	status, gr = doGraphQL(t, srv, tokI, `{ myNotifications(limit: 5) { id kind foodEventId } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var notifRes struct {
		Notifs []struct {
			ID          string  `json:"id"`
			Kind        string  `json:"kind"`
			FoodEventID *string `json:"foodEventId"`
		} `json:"myNotifications"`
	}
	decodeData(t, gr.Data, &notifRes)
	var sawEventCreated bool
	for _, n := range notifRes.Notifs {
		if n.Kind == "EVENT_CREATED" {
			sawEventCreated = true
			require.NotNil(t, n.FoodEventID)
			assert.Equal(t, eventID, *n.FoodEventID)
		}
	}
	assert.True(t, sawEventCreated, "invitee should get an event_created notification with the deep-link")

	// I adds a recipe slot (free-form, no recipe row — recipeId is optional).
	status, gr = doGraphQL(t, srv, tokI, `mutation AddSlot($eventId: ID!) {
		addEventRecipe(input: { foodEventId: $eventId, mealType: "dinner", targetTime: "2026-11-26T18:30:00Z", servings: 8, notes: "turkey" }) {
			id mealType servings notes
		}
	}`, map[string]any{"eventId": eventID})
	require.Equal(t, http.StatusOK, status)
	var addRes struct {
		Slot struct {
			ID       string  `json:"id"`
			MealType string  `json:"mealType"`
			Servings *int    `json:"servings"`
			Notes    *string `json:"notes"`
		} `json:"addEventRecipe"`
	}
	decodeData(t, gr.Data, &addRes)
	slotID := addRes.Slot.ID
	assert.Equal(t, "dinner", addRes.Slot.MealType)
	require.NotNil(t, addRes.Slot.Servings)
	assert.Equal(t, 8, *addRes.Slot.Servings)

	// Off-boundary and off-date target times are rejected with BAD_USER_INPUT.
	status, gr = doGraphQLExpectErrors(t, srv, tokI, `mutation BadSlot($eventId: ID!) {
		addEventRecipe(input: { foodEventId: $eventId, mealType: "dinner", targetTime: "2026-11-26T18:07:00Z" }) { id }
	}`, map[string]any{"eventId": eventID})
	require.Equal(t, http.StatusOK, status)
	require.NotEmpty(t, gr.Errors)
	assert.Equal(t, codeBadUserInput, gr.Errors[0].Extensions["code"])

	status, gr = doGraphQLExpectErrors(t, srv, tokI, `mutation BadDate($eventId: ID!) {
		addEventRecipe(input: { foodEventId: $eventId, mealType: "dinner", targetTime: "2026-11-27T18:00:00Z" }) { id }
	}`, map[string]any{"eventId": eventID})
	require.Equal(t, http.StatusOK, status)
	require.NotEmpty(t, gr.Errors)
	assert.Equal(t, codeBadUserInput, gr.Errors[0].Extensions["code"])

	// H reads the slot back through the event.
	status, gr = doGraphQL(t, srv, tokH, `query Event($id: ID!) {
		foodEvent(id: $id) { id recipes { id mealType notes } }
	}`, map[string]any{"id": eventID})
	require.Equal(t, http.StatusOK, status)
	var evRes struct {
		Event *struct {
			ID      string `json:"id"`
			Recipes []struct {
				ID       string `json:"id"`
				MealType string `json:"mealType"`
			} `json:"recipes"`
		} `json:"foodEvent"`
	}
	decodeData(t, gr.Data, &evRes)
	require.NotNil(t, evRes.Event)
	require.Len(t, evRes.Event.Recipes, 1)
	assert.Equal(t, slotID, evRes.Event.Recipes[0].ID)

	// The timeline computes on read; a free-form slot has no steps and is
	// flagged unschedulable rather than dropped.
	status, gr = doGraphQL(t, srv, tokI, `query Timeline($id: ID!) {
		eventTimeline(foodEventId: $id) {
			foodEventId warnings
			recipes { eventRecipeId name unschedulable warnings startBy }
		}
	}`, map[string]any{"id": eventID})
	require.Equal(t, http.StatusOK, status)
	var tlRes struct {
		Timeline *struct {
			FoodEventID string `json:"foodEventId"`
			Recipes     []struct {
				EventRecipeID string   `json:"eventRecipeId"`
				Name          string   `json:"name"`
				Unschedulable bool     `json:"unschedulable"`
				Warnings      []string `json:"warnings"`
				StartBy       *string  `json:"startBy"`
			} `json:"recipes"`
		} `json:"eventTimeline"`
	}
	decodeData(t, gr.Data, &tlRes)
	require.NotNil(t, tlRes.Timeline)
	assert.Equal(t, eventID, tlRes.Timeline.FoodEventID)
	require.Len(t, tlRes.Timeline.Recipes, 1)
	assert.Equal(t, slotID, tlRes.Timeline.Recipes[0].EventRecipeID)
	assert.Equal(t, "turkey", tlRes.Timeline.Recipes[0].Name)
	assert.True(t, tlRes.Timeline.Recipes[0].Unschedulable)
	assert.Nil(t, tlRes.Timeline.Recipes[0].StartBy)

	// Snapshot steps belong to the slot, not any shared recipe — a
	// free-form slot gets its own hand-entered schedule.
	status, gr = doGraphQL(t, srv, tokI, `mutation AddStep($slotId: ID!) {
		addEventRecipeStep(eventRecipeId: $slotId, input: { instruction: "pick up turkey", durationMinutes: 60, stepType: "other" }) {
			id stepNumber instruction durationMinutes
		}
	}`, map[string]any{"slotId": slotID})
	require.Equal(t, http.StatusOK, status)
	var stepRes struct {
		Step struct {
			ID              string `json:"id"`
			StepNumber      int    `json:"stepNumber"`
			Instruction     string `json:"instruction"`
			DurationMinutes *int   `json:"durationMinutes"`
		} `json:"addEventRecipeStep"`
	}
	decodeData(t, gr.Data, &stepRes)
	assert.Equal(t, 1, stepRes.Step.StepNumber)
	assert.Equal(t, "pick up turkey", stepRes.Step.Instruction)

	status, gr = doGraphQL(t, srv, tokI, `query Timeline($id: ID!) {
		eventTimeline(foodEventId: $id) {
			recipes { unschedulable startBy steps { stepNumber startTime endTime scheduledMinutes } }
		}
	}`, map[string]any{"id": eventID})
	require.Equal(t, http.StatusOK, status)
	var tlRes2 struct {
		Timeline *struct {
			Recipes []struct {
				Unschedulable bool    `json:"unschedulable"`
				StartBy       *string `json:"startBy"`
				Steps         []struct {
					StepNumber       int    `json:"stepNumber"`
					StartTime        string `json:"startTime"`
					EndTime          string `json:"endTime"`
					ScheduledMinutes int    `json:"scheduledMinutes"`
				} `json:"steps"`
			} `json:"recipes"`
		} `json:"eventTimeline"`
	}
	decodeData(t, gr.Data, &tlRes2)
	require.NotNil(t, tlRes2.Timeline)
	require.Len(t, tlRes2.Timeline.Recipes, 1)
	assert.False(t, tlRes2.Timeline.Recipes[0].Unschedulable)
	require.NotNil(t, tlRes2.Timeline.Recipes[0].StartBy)
	require.Len(t, tlRes2.Timeline.Recipes[0].Steps, 1)
	// 60 minutes on a 30-minute grid ends exactly at the 18:30 target.
	assert.Equal(t, "2026-11-26T17:30:00Z", tlRes2.Timeline.Recipes[0].Steps[0].StartTime)
	assert.Equal(t, "2026-11-26T18:30:00Z", tlRes2.Timeline.Recipes[0].Steps[0].EndTime)

	// The slot's steps field exposes the same snapshot.
	status, gr = doGraphQL(t, srv, tokH, `query EventSteps($id: ID!) {
		foodEvent(id: $id) { recipes { id steps { stepNumber instruction } } }
	}`, map[string]any{"id": eventID})
	require.Equal(t, http.StatusOK, status)
	var stepsRes struct {
		Event *struct {
			Recipes []struct {
				Steps []struct {
					StepNumber  int    `json:"stepNumber"`
					Instruction string `json:"instruction"`
				} `json:"steps"`
			} `json:"recipes"`
		} `json:"foodEvent"`
	}
	decodeData(t, gr.Data, &stepsRes)
	require.NotNil(t, stepsRes.Event)
	require.Len(t, stepsRes.Event.Recipes, 1)
	require.Len(t, stepsRes.Event.Recipes[0].Steps, 1)
	assert.Equal(t, "pick up turkey", stepsRes.Event.Recipes[0].Steps[0].Instruction)

	// A linked recipe materializes an ingredient snapshot scaled by
	// servings ÷ base_servings. The item ID comes from the global catalog.
	status, gr = doGraphQL(t, srv, tokI, `{ items(page: 1, pageSize: 1) { items { id } } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var anyItem struct {
		Items struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		} `json:"items"`
	}
	decodeData(t, gr.Data, &anyItem)
	require.NotEmpty(t, anyItem.Items.Items)

	// An admin-created public recipe: the member household links it into
	// its event. (Members author their own private recipes — that path is
	// covered by the household recipe lifecycle tests.)
	tokAdmin := issuer.Token(t, "ev-admin", "user-a@example.com", "EV Admin")
	status, gr = doGraphQL(t, srv, tokAdmin, `mutation CreateRecipe($input: CreateRecipeInput!) {
		createRecipe(input: $input) { id }
	}`, map[string]any{"input": map[string]any{
		"name":     "EV Gravy",
		"servings": 4,
		"items": []map[string]any{
			{"itemId": anyItem.Items.Items[0].ID, "quantity": 2.0, "unit": "cup"},
		},
		"steps": []map[string]any{
			{"stepNumber": 1, "instruction": "Simmer"},
		},
	}})
	require.Equal(t, http.StatusOK, status)
	var evRecipeRes struct {
		Recipe struct {
			ID string `json:"id"`
		} `json:"createRecipe"`
	}
	decodeData(t, gr.Data, &evRecipeRes)

	status, gr = doGraphQL(t, srv, tokI, `mutation AddLinkedSlot($eventId: ID!, $recipeId: ID!) {
		addEventRecipe(input: { foodEventId: $eventId, recipeId: $recipeId, mealType: "dinner", targetTime: "2026-11-26T18:00:00Z", servings: 8 }) {
			id servings baseServings scalingFactor
			items { id quantity baseQuantity unit item { id name } }
		}
	}`, map[string]any{"eventId": eventID, "recipeId": evRecipeRes.Recipe.ID})
	require.Equal(t, http.StatusOK, status)
	var linkedRes struct {
		Slot struct {
			ID            string  `json:"id"`
			Servings      *int    `json:"servings"`
			BaseServings  *int    `json:"baseServings"`
			ScalingFactor float64 `json:"scalingFactor"`
			Items         []struct {
				ID           string  `json:"id"`
				Quantity     float64 `json:"quantity"`
				BaseQuantity float64 `json:"baseQuantity"`
				Unit         string  `json:"unit"`
			} `json:"items"`
		} `json:"addEventRecipe"`
	}
	decodeData(t, gr.Data, &linkedRes)
	require.NotNil(t, linkedRes.Slot.BaseServings)
	assert.Equal(t, 4, *linkedRes.Slot.BaseServings)
	assert.Equal(t, 2.0, linkedRes.Slot.ScalingFactor)
	require.Len(t, linkedRes.Slot.Items, 1)
	// 8 servings on a recipe written for 4 doubles the copied amount.
	assert.Equal(t, 4.0, linkedRes.Slot.Items[0].Quantity)
	assert.Equal(t, 2.0, linkedRes.Slot.Items[0].BaseQuantity)
	linkedSlotID := linkedRes.Slot.ID
	linkedItemID := linkedRes.Slot.Items[0].ID

	// Editing the snapshot item changes the event's copy only; the shared
	// recipe item keeps its original quantity.
	status, gr = doGraphQL(t, srv, tokI, `mutation EditItem($id: ID!, $itemId: ID!) {
		updateEventRecipeItem(id: $id, input: { itemId: $itemId, quantity: 5, unit: "cup" }) {
			id baseQuantity
		}
	}`, map[string]any{"id": linkedItemID, "itemId": anyItem.Items.Items[0].ID})
	require.Equal(t, http.StatusOK, status)
	var editItemRes struct {
		Item struct {
			BaseQuantity float64 `json:"baseQuantity"`
		} `json:"updateEventRecipeItem"`
	}
	decodeData(t, gr.Data, &editItemRes)
	assert.Equal(t, 5.0, editItemRes.Item.BaseQuantity)

	status, gr = doGraphQL(t, srv, tokI, `query OrigRecipe($id: ID!) { recipe(id: $id) { items { quantity } } }`,
		map[string]any{"id": evRecipeRes.Recipe.ID})
	require.Equal(t, http.StatusOK, status)
	var origRecipe struct {
		Recipe *struct {
			Items []struct {
				Quantity float64 `json:"quantity"`
			} `json:"items"`
		} `json:"recipe"`
	}
	decodeData(t, gr.Data, &origRecipe)
	require.NotNil(t, origRecipe.Recipe)
	require.Len(t, origRecipe.Recipe.Items, 1)
	assert.Equal(t, 2.0, origRecipe.Recipe.Items[0].Quantity)

	// Syncing re-copies the recipe and restores the snapshot.
	status, gr = doGraphQL(t, srv, tokI, `mutation SyncSlot($id: ID!) {
		syncEventRecipe(eventRecipeId: $id) { items { baseQuantity } }
	}`, map[string]any{"id": linkedSlotID})
	require.Equal(t, http.StatusOK, status)
	var syncRes struct {
		Slot struct {
			Items []struct {
				BaseQuantity float64 `json:"baseQuantity"`
			} `json:"items"`
		} `json:"syncEventRecipe"`
	}
	decodeData(t, gr.Data, &syncRes)
	require.Len(t, syncRes.Slot.Items, 1)
	assert.Equal(t, 2.0, syncRes.Slot.Items[0].BaseQuantity)

	// J is a different household: no visibility, no mutation.
	status, gr = doGraphQL(t, srv, tokJ, `{ foodEvents(page: 1, pageSize: 10) { items { id } pageInfo { totalCount } } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var jList struct {
		FoodEvents struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		} `json:"foodEvents"`
	}
	decodeData(t, gr.Data, &jList)
	assert.Empty(t, jList.FoodEvents.Items)

	status, gr = doGraphQLExpectErrors(t, srv, tokJ, `query Peek($id: ID!) { foodEvent(id: $id) { id } }`, map[string]any{"id": eventID})
	require.Equal(t, http.StatusOK, status)
	require.NotEmpty(t, gr.Errors, "foreign-household read must fail")
	assert.Equal(t, codeNotFound, gr.Errors[0].Extensions["code"])

	// I updates the slot; H's unread count climbs. Mark H's earlier event
	// notifications read first so the count isolates this mutation.
	status, gr = doGraphQL(t, srv, tokH, `mutation { markAllNotificationsRead }`, nil)
	require.Equal(t, http.StatusOK, status)

	status, gr = doGraphQL(t, srv, tokI, `mutation Upd($id: ID!) {
		updateEventRecipe(id: $id, input: { servings: 10 }) { id servings }
	}`, map[string]any{"id": slotID})
	require.Equal(t, http.StatusOK, status)

	status, gr = doGraphQL(t, srv, tokH, `{ unreadNotificationCount }`, nil)
	require.Equal(t, http.StatusOK, status)
	var unreadH struct {
		Count int `json:"unreadNotificationCount"`
	}
	decodeData(t, gr.Data, &unreadH)
	assert.Equal(t, 1, unreadH.Count)

	// Delete the event; members get event_deleted (deep-link nulled by SET NULL).
	status, gr = doGraphQL(t, srv, tokH, `mutation Del($id: ID!) { deleteFoodEvent(id: $id) }`, map[string]any{"id": eventID})
	require.Equal(t, http.StatusOK, status)

	status, gr = doGraphQL(t, srv, tokI, `{ myNotifications(limit: 10) { kind foodEventId } }`, nil)
	require.Equal(t, http.StatusOK, status)
	decodeData(t, gr.Data, &notifRes)
	var sawDeleted bool
	for _, n := range notifRes.Notifs {
		if n.Kind == "EVENT_DELETED" {
			sawDeleted = true
		}
	}
	assert.True(t, sawDeleted)
}

// runAllergyLazySourceTests covers LEN-71: every resolver path that
// reaches allergens/allergyWarnings must have either a preloaded context
// or a lazy allergySource — never nil. Exercises the three paths that
// regressed: item(id), mutation-response householdDelta item children,
// and rateRecipe (which additionally dropped `items` silently).
func runAllergyLazySourceTests(t *testing.T, srv *httptest.Server, issuer *testutil.TestIssuer) {
	// Admin token — recipe/delta writes and allergen flags are admin ops.
	admin := issuer.Token(t, "als-admin", "auth@example.com", "ALS Admin")
	status, gr := doGraphQL(t, srv, admin, `{ me { id } }`, nil)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)

	// A catalog item + the seed "milk" allergen.
	status, gr = doGraphQL(t, srv, admin, `{ items(page: 1, pageSize: 1) { items { id } } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var itemsRes struct {
		Items struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		} `json:"items"`
	}
	decodeData(t, gr.Data, &itemsRes)
	require.NotEmpty(t, itemsRes.Items.Items)
	flaggedItem := itemsRes.Items.Items[0].ID

	status, gr = doGraphQL(t, srv, admin, `{ allergens { id name } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var allergenRes struct {
		Allergens []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"allergens"`
	}
	decodeData(t, gr.Data, &allergenRes)
	milkID := ""
	for _, a := range allergenRes.Allergens {
		if a.Name == "milk" {
			milkID = a.ID
		}
	}
	require.NotEmpty(t, milkID, "seed catalog must contain the milk allergen")

	status, gr = doGraphQL(t, srv, admin, `mutation Flag($itemId: ID!, $allergenId: ID!) {
		setItemAllergen(itemId: $itemId, allergenId: $allergenId, kind: contains)
	}`, map[string]any{"itemId": flaggedItem, "allergenId": milkID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)

	// The admin's own record makes their solo household the warning source.
	status, gr = doGraphQL(t, srv, admin, `mutation { acceptDisclaimer }`, nil)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	status, gr = doGraphQL(t, srv, admin, `mutation Allergy($allergenId: ID!) {
		setMyAllergy(allergenId: $allergenId, kind: allergy, on: true)
	}`, map[string]any{"allergenId": milkID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)

	// --- LEN-71 repro: item(id) lazy-loads its allergy context ---
	status, gr = doGraphQL(t, srv, admin, `query Item($id: ID!) {
		item(id: $id) {
			allergens { allergen { name } kind }
			allergyWarnings { member { displayName } entityKind }
		}
	}`, map[string]any{"id": flaggedItem})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors, "item(id) allergen fields must resolve via the lazy source")
	var itemRes struct {
		Item struct {
			Allergens []struct {
				Allergen struct {
					Name string `json:"name"`
				} `json:"allergen"`
				Kind string `json:"kind"`
			} `json:"allergens"`
			Warnings []struct {
				Member struct {
					DisplayName *string `json:"displayName"`
				} `json:"member"`
				EntityKind string `json:"entityKind"`
			} `json:"allergyWarnings"`
		} `json:"item"`
	}
	decodeData(t, gr.Data, &itemRes)
	require.Len(t, itemRes.Item.Allergens, 1)
	assert.Equal(t, "milk", itemRes.Item.Allergens[0].Allergen.Name)
	require.Len(t, itemRes.Item.Warnings, 1)
	require.NotNil(t, itemRes.Item.Warnings[0].Member.DisplayName)
	assert.Equal(t, "ALS Admin", *itemRes.Item.Warnings[0].Member.DisplayName)

	// --- recipe fixture for the mutation-response paths ---
	status, gr = doGraphQL(t, srv, admin, `mutation CreateRecipe($input: CreateRecipeInput!) {
		createRecipe(input: $input) { id items { item { id allergyWarnings { member { displayName } } } } }
	}`, map[string]any{
		"input": map[string]any{
			"name":     "ALS Fixture Stew",
			"servings": 2,
			"items": []map[string]any{
				{"itemId": flaggedItem, "quantity": 1.0, "unit": "cup"},
			},
			"steps": []map[string]any{},
		},
	})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var createRes struct {
		CreateRecipe struct {
			ID    string `json:"id"`
			Items []struct {
				Item struct {
					ID       string `json:"id"`
					Warnings []struct {
						Member struct {
							DisplayName *string `json:"displayName"`
						} `json:"member"`
					} `json:"allergyWarnings"`
				} `json:"item"`
			} `json:"items"`
		} `json:"createRecipe"`
	}
	decodeData(t, gr.Data, &createRes)
	require.NotEmpty(t, createRes.CreateRecipe.ID)
	recipeID := createRes.CreateRecipe.ID
	require.Len(t, createRes.CreateRecipe.Items, 1, "mutation-response items must resolve")
	require.Len(t, createRes.CreateRecipe.Items[0].Item.Warnings, 1)

	// --- rateRecipe: items must not silently empty and allergen fields
	// must resolve (previously a half-built children struct broke both) ---
	status, gr = doGraphQL(t, srv, admin, `mutation Rate($id: ID!) {
		rateRecipe(recipeId: $id, rating: 4) {
			items { quantity unit }
			allergens { allergen { name } kind }
			allergyWarnings { member { displayName } }
		}
	}`, map[string]any{"id": recipeID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var rateRes struct {
		RateRecipe struct {
			Items []struct {
				Quantity float64 `json:"quantity"`
				Unit     string  `json:"unit"`
			} `json:"items"`
			Allergens []struct {
				Allergen struct {
					Name string `json:"name"`
				} `json:"allergen"`
				Kind string `json:"kind"`
			} `json:"allergens"`
			Warnings []struct {
				Member struct {
					DisplayName *string `json:"displayName"`
				} `json:"member"`
			} `json:"allergyWarnings"`
		} `json:"rateRecipe"`
	}
	decodeData(t, gr.Data, &rateRes)
	require.NotEmpty(t, rateRes.RateRecipe.Items, "rateRecipe must return the recipe's items, not an empty list")
	require.Len(t, rateRes.RateRecipe.Warnings, 1)
	assert.Equal(t, "ALS Admin", *rateRes.RateRecipe.Warnings[0].Member.DisplayName)

	// --- householdDelta children on a mutation response carry no
	// recipeChildren preload — the lazy source must cover them ---
	status, gr = doGraphQL(t, srv, admin, `{ units { id name } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var unitsRes struct {
		Units []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"units"`
	}
	decodeData(t, gr.Data, &unitsRes)
	cupID := ""
	for _, un := range unitsRes.Units {
		if un.Name == "cup" {
			cupID = un.ID
		}
	}
	require.NotEmpty(t, cupID, "seed catalog must contain the cup unit")

	status, gr = doGraphQL(t, srv, admin, `mutation Delta($id: ID!, $itemId: ID!, $unitId: ID!) {
		setRecipeDelta(recipeId: $id, items: [{ kind: add, itemId: $itemId, quantity: 2, unitId: $unitId }], steps: []) { id }
	}`, map[string]any{"id": recipeID, "itemId": flaggedItem, "unitId": cupID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)

	status, gr = doGraphQL(t, srv, admin, `mutation Update($id: ID!, $input: CreateRecipeInput!) {
		updateRecipe(id: $id, input: $input) {
			householdDelta {
				items { kind item { id allergyWarnings { member { displayName } } } }
			}
		}
	}`, map[string]any{
		"id": recipeID,
		"input": map[string]any{
			"name":     "ALS Fixture Stew",
			"servings": 2,
			"items": []map[string]any{
				{"itemId": flaggedItem, "quantity": 1.0, "unit": "cup"},
			},
			"steps": []map[string]any{},
		},
	})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors, "delta item children on a mutation response must resolve via the lazy source")
	var updateRes struct {
		UpdateRecipe struct {
			Delta struct {
				Items []struct {
					Kind string `json:"kind"`
					Item struct {
						ID       string `json:"id"`
						Warnings []struct {
							Member struct {
								DisplayName *string `json:"displayName"`
							} `json:"member"`
						} `json:"allergyWarnings"`
					} `json:"item"`
				} `json:"items"`
			} `json:"householdDelta"`
		} `json:"updateRecipe"`
	}
	decodeData(t, gr.Data, &updateRes)
	var sawAdded bool
	for _, di := range updateRes.UpdateRecipe.Delta.Items {
		if di.Kind == "add" && di.Item.ID == flaggedItem {
			sawAdded = true
			require.Len(t, di.Item.Warnings, 1, "delta item's allergyWarnings must resolve on the mutation response")
			assert.Equal(t, "ALS Admin", *di.Item.Warnings[0].Member.DisplayName)
		}
	}
	assert.True(t, sawAdded, "the added delta item must appear on householdDelta.items")
}

// countAllergyWarnings walks decoded GraphQL data and sums the length of
// every allergyWarnings array — a cheap proxy for the LEN-71 invariant:
// every allergen-bearing node in the response resolved its warnings list.
func countAllergyWarnings(v any) int {
	switch t := v.(type) {
	case map[string]any:
		n := 0
		for k, val := range t {
			if k == "allergyWarnings" {
				if arr, ok := val.([]any); ok {
					n += len(arr)
					continue
				}
			}
			n += countAllergyWarnings(val)
		}
		return n
	case []any:
		n := 0
		for _, e := range t {
			n += countAllergyWarnings(e)
		}
		return n
	}
	return 0
}

// runAllergySweepTests is the LEN-71 P2 structural regression sweep: every
// public entry point that can reach allergen-bearing fields must return
// zero errors — never "allergy context unavailable" — and rows that
// deterministically reach the milk-flagged fixture must report at least
// one warning for the allergic household member.
func runAllergySweepTests(t *testing.T, srv *httptest.Server, issuer *testutil.TestIssuer) {
	admin := issuer.Token(t, "swp-admin", "auth@example.com", "SWP Admin")
	status, gr := doGraphQL(t, srv, admin, `{ me { id } }`, nil)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)

	// Catalog item index 1 (index 0 is already milk-flagged by the lazy
	// source subtest) and catalog ingredient index 0, both flagged milk.
	status, gr = doGraphQL(t, srv, admin, `{ items(page: 1, pageSize: 2) { items { id } } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var itemsRes struct {
		Items struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		} `json:"items"`
	}
	decodeData(t, gr.Data, &itemsRes)
	require.GreaterOrEqual(t, len(itemsRes.Items.Items), 2)
	flaggedItem := itemsRes.Items.Items[1].ID

	// The seed catalog ships no base ingredients — create one.
	status, gr = doGraphQL(t, srv, admin, `mutation Ing($input: CreateIngredientInput!) {
		createIngredient(input: $input) { id }
	}`, map[string]any{"input": map[string]any{"name": "Sweep Flour"}})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var ingredientRes struct {
		CreateIngredient struct {
			ID string `json:"id"`
		} `json:"createIngredient"`
	}
	decodeData(t, gr.Data, &ingredientRes)
	flaggedIngredient := ingredientRes.CreateIngredient.ID
	require.NotEmpty(t, flaggedIngredient)

	status, gr = doGraphQL(t, srv, admin, `{ allergens { id name } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var allergenRes struct {
		Allergens []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"allergens"`
	}
	decodeData(t, gr.Data, &allergenRes)
	milkID := ""
	for _, a := range allergenRes.Allergens {
		if a.Name == "milk" {
			milkID = a.ID
		}
	}
	require.NotEmpty(t, milkID, "seed catalog must contain the milk allergen")

	status, gr = doGraphQL(t, srv, admin, `mutation Flag($itemId: ID!, $ingredientId: ID!, $allergenId: ID!) {
		item: setItemAllergen(itemId: $itemId, allergenId: $allergenId, kind: contains)
		ingredient: setIngredientAllergen(ingredientId: $ingredientId, allergenId: $allergenId, kind: contains)
	}`, map[string]any{"itemId": flaggedItem, "ingredientId": flaggedIngredient, "allergenId": milkID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)

	status, gr = doGraphQL(t, srv, admin, `mutation { acceptDisclaimer }`, nil)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	status, gr = doGraphQL(t, srv, admin, `mutation Allergy($allergenId: ID!) {
		setMyAllergy(allergenId: $allergenId, kind: allergy, on: true)
	}`, map[string]any{"allergenId": milkID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)

	// Fixture graph: recipe containing the flagged item, a meal-plan slot
	// on it, an event dish on it, a grocery line for it, and a pantry row.
	status, gr = doGraphQL(t, srv, admin, `mutation CreateRecipe($input: CreateRecipeInput!) {
		createRecipe(input: $input) { id }
	}`, map[string]any{
		"input": map[string]any{
			"name":     "Sweep Fixture Soup",
			"servings": 2,
			"items": []map[string]any{
				{"itemId": flaggedItem, "quantity": 1.0, "unit": "cup"},
			},
			"steps": []map[string]any{},
		},
	})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var createRes struct {
		CreateRecipe struct {
			ID string `json:"id"`
		} `json:"createRecipe"`
	}
	decodeData(t, gr.Data, &createRes)
	recipeID := createRes.CreateRecipe.ID
	require.NotEmpty(t, recipeID)

	status, gr = doGraphQL(t, srv, admin, `mutation Plan($input: CreateMealPlanInput!) {
		createMealPlan(input: $input) { id }
	}`, map[string]any{
		"input": map[string]any{"name": "Sweep Plan", "weekStartDate": "2026-10-12"},
	})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var planRes struct {
		CreateMealPlan struct {
			ID string `json:"id"`
		} `json:"createMealPlan"`
	}
	decodeData(t, gr.Data, &planRes)
	planID := planRes.CreateMealPlan.ID
	require.NotEmpty(t, planID)

	status, gr = doGraphQL(t, srv, admin, `mutation Slot($input: AddMealSlotInput!) {
		addMealSlot(input: $input) { id }
	}`, map[string]any{
		"input": map[string]any{
			"mealPlanId": planID,
			"dayOfWeek":  1,
			"mealType":   "Dinner",
			"recipeId":   recipeID,
			"servings":   2,
		},
	})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)

	status, gr = doGraphQL(t, srv, admin, `mutation Event($input: CreateFoodEventInput!) {
		createFoodEvent(input: $input) { id }
	}`, map[string]any{
		"input": map[string]any{"name": "Sweep Feast", "eventDate": "2026-11-26"},
	})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var eventRes struct {
		CreateFoodEvent struct {
			ID string `json:"id"`
		} `json:"createFoodEvent"`
	}
	decodeData(t, gr.Data, &eventRes)
	eventID := eventRes.CreateFoodEvent.ID
	require.NotEmpty(t, eventID)

	status, gr = doGraphQL(t, srv, admin, `mutation Dish($input: AddEventRecipeInput!) {
		addEventRecipe(input: $input) { id }
	}`, map[string]any{
		"input": map[string]any{
			"foodEventId": eventID,
			"recipeId":    recipeID,
			"mealType":    "dinner",
			"targetTime":  "2026-11-26T18:00:00Z",
			"servings":    4,
		},
	})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)

	// generateGroceryList creates the household's first list from the plan
	// — the flagged recipe's lines land on it — then a direct line for the
	// flagged catalog item.
	status, gr = doGraphQL(t, srv, admin, `mutation GenList($planId: ID!) {
		generateGroceryList(mealPlanId: $planId) { id }
	}`, map[string]any{"planId": planID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var listRes struct {
		GenerateGroceryList struct {
			ID string `json:"id"`
		} `json:"generateGroceryList"`
	}
	decodeData(t, gr.Data, &listRes)
	groceryListID := listRes.GenerateGroceryList.ID
	require.NotEmpty(t, groceryListID)

	status, gr = doGraphQL(t, srv, admin, `mutation Grocery($input: AddGroceryItemInput!) {
		addGroceryItem(input: $input) { id }
	}`, map[string]any{
		"input": map[string]any{
			"groceryListId": groceryListID,
			"itemId":        flaggedItem,
			"quantity":      1.0,
			"unit":          "cup",
		},
	})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)

	status, gr = doGraphQL(t, srv, admin, `mutation Pantry($itemId: ID!) {
		adjustUserItem(itemId: $itemId, quantity: 2) { id }
	}`, map[string]any{"itemId": flaggedItem})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)

	warnings := `{ member { id } entityKind }`
	flags := `{ allergen { name } kind }`
	rows := []struct {
		name        string
		query       string
		vars        map[string]any
		minWarnings int
	}{
		{"item(id) lazy", `query($id: ID!) { item(id: $id) { allergens ` + flags + ` allergyWarnings ` + warnings + ` } }`,
			map[string]any{"id": flaggedItem}, 1},
		{"items preload", `query { items(page: 1, pageSize: 50) { items { allergens ` + flags + ` allergyWarnings ` + warnings + ` } } }`,
			nil, 1},
		{"ingredient(id)", `query($id: ID!) { ingredient(id: $id) { allergens ` + flags + ` allergyWarnings ` + warnings + ` } }`,
			map[string]any{"id": flaggedIngredient}, 1},
		{"ingredients preload", `query { ingredients(search: "Sweep Flour") { items { allergens ` + flags + ` allergyWarnings ` + warnings + ` } } }`,
			nil, 1},
		{"recipe(id)", `query($id: ID!) { recipe(id: $id) { allergens ` + flags + ` allergyWarnings ` + warnings + ` items { item { allergens ` + flags + ` } } } }`,
			map[string]any{"id": recipeID}, 1},
		{"recipes preload", `query { recipes(search: "Sweep Fixture Soup") { items { allergens ` + flags + ` allergyWarnings ` + warnings + ` items { item { allergens ` + flags + ` } } } } }`,
			nil, 1},
		{"scaledRecipe", `query($id: ID!) { scaledRecipe(id: $id, servings: 4) { allergens ` + flags + ` allergyWarnings ` + warnings + ` } }`,
			map[string]any{"id": recipeID}, 1},
		{"recommendedRecipes", `query { recommendedRecipes(limit: 5) { recipe { allergens ` + flags + ` allergyWarnings ` + warnings + ` } } }`,
			nil, 0},
		{"userItems nested item", `query { userItems(page: 1, pageSize: 50) { items { item { allergens ` + flags + ` allergyWarnings ` + warnings + ` } } } }`,
			nil, 1},
		{"pendingItems", `query { pendingItems(page: 1, pageSize: 10) { items { allergens ` + flags + ` allergyWarnings ` + warnings + ` } } }`,
			nil, 0},
		{"mealPlan(id) slots", `query($id: ID!) { mealPlan(id: $id) { slots { allergens ` + flags + ` allergyWarnings ` + warnings + ` recipe { allergens ` + flags + ` } items { item { allergens ` + flags + ` } } } } }`,
			map[string]any{"id": planID}, 1},
		{"mealPlans preload", `query { mealPlans(page: 1, pageSize: 10) { items { slots { allergyWarnings ` + warnings + ` } } } }`,
			nil, 1},
		{"foodEvent(id) dishes", `query($id: ID!) { foodEvent(id: $id) { recipes { allergens ` + flags + ` allergyWarnings ` + warnings + ` recipe { allergens ` + flags + ` } } } }`,
			map[string]any{"id": eventID}, 1},
		{"foodEvents preload", `query { foodEvents(page: 1, pageSize: 10) { items { recipes { allergyWarnings ` + warnings + ` } } } }`,
			nil, 1},
		{"groceryList(id) lines", `query($id: ID!) { groceryList(id: $id) { items { allergens ` + flags + ` allergyWarnings ` + warnings + ` item { allergens ` + flags + ` } } } }`,
			map[string]any{"id": groceryListID}, 1},
		{"groceryLists preload", `query { groceryLists(page: 1, pageSize: 10) { items { items { allergyWarnings ` + warnings + ` } } } }`,
			nil, 1},
		{"groceryRouteGroups", `query($id: ID!) { groceryRouteGroups(groceryListId: $id) { items { item { allergens ` + flags + ` allergyWarnings ` + warnings + ` } } } }`,
			map[string]any{"id": groceryListID}, 1},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			status, gr := doGraphQL(t, srv, admin, row.query, row.vars)
			require.Equal(t, http.StatusOK, status)
			require.Empty(t, gr.Errors, "%s must not error (allergy context unavailable regression)", row.name)
			var payload map[string]any
			decodeData(t, gr.Data, &payload)
			assert.GreaterOrEqual(t, countAllergyWarnings(payload), row.minWarnings,
				"%s should surface the milk-flagged fixture's warning", row.name)
		})
	}
}

// runShoppingLinkTests exercises createShoppingLink end to end: a real
// resolver wired to a stub Instacart IDP server, with a real grocery list
// built through the generate path.
func runShoppingLinkTests(t *testing.T, srv *httptest.Server, issuer *testutil.TestIssuer, idp *fakeIDP) {
	// The fixture needs createRecipe, which is @admin — the same trade the
	// allergy sweep makes; the feature itself is not role-gated.
	user := issuer.Token(t, "shop-admin", "auth@example.com", "Shop Admin")

	status, gr := doGraphQL(t, srv, user, `{ shopperProviders }`, nil)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var providersRes struct {
		ShopperProviders []string `json:"shopperProviders"`
	}
	decodeData(t, gr.Data, &providersRes)
	assert.Equal(t, []string{"INSTACART"}, providersRes.ShopperProviders)

	// Fixture: a catalog item on a recipe, planned, generated into a list,
	// plus a manual line — the two name-resolution paths.
	status, gr = doGraphQL(t, srv, user, `{ items(page: 1, pageSize: 1) { items { id name } } }`, nil)
	require.Equal(t, http.StatusOK, status)
	var itemsRes struct {
		Items struct {
			Items []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"items"`
		} `json:"items"`
	}
	decodeData(t, gr.Data, &itemsRes)
	require.NotEmpty(t, itemsRes.Items.Items)
	catalogItem := itemsRes.Items.Items[0]

	status, gr = doGraphQL(t, srv, user, `mutation R($input: CreateRecipeInput!) {
		createRecipe(input: $input) { id }
	}`, map[string]any{"input": map[string]any{
		"name": "Shop Fixture Soup", "servings": 2,
		"items": []map[string]any{{"itemId": catalogItem.ID, "quantity": 1.0, "unit": "cup"}},
		"steps": []map[string]any{},
	}})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var recRes struct {
		CreateRecipe struct {
			ID string `json:"id"`
		} `json:"createRecipe"`
	}
	decodeData(t, gr.Data, &recRes)

	status, gr = doGraphQL(t, srv, user, `mutation P($input: CreateMealPlanInput!) {
		createMealPlan(input: $input) { id }
	}`, map[string]any{"input": map[string]any{"name": "Shop Plan", "weekStartDate": "2026-10-12"}})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var planRes struct {
		CreateMealPlan struct {
			ID string `json:"id"`
		} `json:"createMealPlan"`
	}
	decodeData(t, gr.Data, &planRes)

	status, gr = doGraphQL(t, srv, user, `mutation S($input: AddMealSlotInput!) {
		addMealSlot(input: $input) { id }
	}`, map[string]any{"input": map[string]any{
		"mealPlanId": planRes.CreateMealPlan.ID, "dayOfWeek": 1,
		"mealType": "Dinner", "recipeId": recRes.CreateRecipe.ID, "servings": 2,
	}})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)

	status, gr = doGraphQL(t, srv, user, `mutation G($planId: ID!) {
		generateGroceryList(mealPlanId: $planId) { id items { id isChecked manualItemName } }
	}`, map[string]any{"planId": planRes.CreateMealPlan.ID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var listRes struct {
		GenerateGroceryList struct {
			ID    string `json:"id"`
			Items []struct {
				ID             string  `json:"id"`
				IsChecked      bool    `json:"isChecked"`
				ManualItemName *string `json:"manualItemName"`
			} `json:"items"`
		} `json:"generateGroceryList"`
	}
	decodeData(t, gr.Data, &listRes)
	listID := listRes.GenerateGroceryList.ID
	require.NotEmpty(t, listID)
	require.NotEmpty(t, listRes.GenerateGroceryList.Items)

	status, gr = doGraphQL(t, srv, user, `mutation M($input: AddGroceryItemInput!) {
		addGroceryItem(input: $input) { id }
	}`, map[string]any{"input": map[string]any{
		"groceryListId": listID, "manualItemName": "Paper towels", "quantity": 1.0, "unit": "each",
	}})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)

	// Check off the first generated line so unchecked filtering is visible
	// in the request body.
	checkedLine := listRes.GenerateGroceryList.Items[0].ID
	status, gr = doGraphQL(t, srv, user, `mutation T($id: ID!) {
		toggleGroceryItemChecked(groceryListItemId: $id) { isChecked }
	}`, map[string]any{"id": checkedLine})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)

	status, gr = doGraphQL(t, srv, user, `mutation L($id: ID!) {
		createShoppingLink(groceryListId: $id) { provider url }
	}`, map[string]any{"id": listID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var linkRes struct {
		CreateShoppingLink struct {
			Provider string `json:"provider"`
			URL      string `json:"url"`
		} `json:"createShoppingLink"`
	}
	decodeData(t, gr.Data, &linkRes)
	assert.Equal(t, "INSTACART", linkRes.CreateShoppingLink.Provider)
	assert.Equal(t, "https://instacart.test/list/abc123", linkRes.CreateShoppingLink.URL)

	// The stub saw a Bearer-authed products_link POST whose line_items
	// ship the unchecked manual line and exclude the checked recipe line.
	req := idp.last()
	require.NotNil(t, req, "IDP stub received no request")
	assert.Equal(t, "Bearer test-key", req["_auth"])
	assert.Equal(t, "shopping_list", req["link_type"])
	lines, ok := req["line_items"].([]any)
	require.True(t, ok)
	require.Len(t, lines, 1, "only the unchecked manual line should ship")
	line := lines[0].(map[string]any)
	assert.Equal(t, "Paper towels", line["name"])
	assert.Equal(t, []any{map[string]any{"quantity": 1.0, "unit": "each"}}, line["line_item_measurements"])

	// includeChecked ships both lines; the catalog line carries its UPCs,
	// brand filter, and cup measurement for exact-match shopping.
	status, gr = doGraphQL(t, srv, user, `mutation L($id: ID!) {
		createShoppingLink(groceryListId: $id, includeChecked: true) { url }
	}`, map[string]any{"id": listID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	lines, ok = idp.last()["line_items"].([]any)
	require.True(t, ok)
	require.Len(t, lines, 2, "includeChecked should ship every line")
	byName := map[string]map[string]any{}
	for _, l := range lines {
		byName[l.(map[string]any)["name"].(string)] = l.(map[string]any)
	}
	cat := byName[catalogItem.Name]
	require.NotNil(t, cat, "checked catalog line should ship with includeChecked")
	assert.NotEmpty(t, cat["upcs"], "catalog line should carry its UPCs")
	assert.NotNil(t, cat["filters"], "catalog line should carry brand filters")

	// An unknown provider value is rejected — enum literals fail at
	// schema-validation time, before the resolver runs.
	status, gr = doGraphQLExpectErrors(t, srv, user, `mutation L($id: ID!) {
		createShoppingLink(groceryListId: $id, provider: BOGUS) { url }
	}`, map[string]any{"id": listID})
	require.Equal(t, http.StatusOK, status)
	require.NotEmpty(t, gr.Errors)
}

// runDeleteAccountTests covers LEN-146: a sole-member account purges its
// user row, household, and household content in one mutation, while a
// member leaving a shared household deletes only their own rows.
func runDeleteAccountTests(t *testing.T, srv *httptest.Server, issuer *testutil.TestIssuer, pool *pgxpool.Pool) {
	ctx := context.Background()
	count := func(t *testing.T, query string, args ...any) int64 {
		t.Helper()
		var n int64
		require.NoError(t, pool.QueryRow(ctx, query, args...).Scan(&n))
		return n
	}
	idFor := func(token string) string {
		status, gr := doGraphQL(t, srv, token, `{ me { id } }`, nil)
		require.Equal(t, http.StatusOK, status)
		var res struct {
			Me struct {
				ID string `json:"id"`
			} `json:"me"`
		}
		decodeData(t, gr.Data, &res)
		return res.Me.ID
	}

	t.Run("sole household purged", func(t *testing.T) {
		tok := issuer.Token(t, "del-solo", "del-solo@example.com", "Del Solo")
		id := idFor(tok)
		userID, err := strconv.ParseInt(id, 10, 64)
		require.NoError(t, err)

		// Give the default household content: a meal plan and a list.
		status, gr := doGraphQL(t, srv, tok, `mutation { createMealPlan(input: {name: "Solo plan", weekStartDate: "2030-01-06"}) { id } }`, nil)
		require.Equal(t, http.StatusOK, status)
		require.Empty(t, gr.Errors)
		status, gr = doGraphQL(t, srv, tok, `mutation { generateGroceryList { id } }`, nil)
		require.Equal(t, http.StatusOK, status)
		require.Empty(t, gr.Errors)

		var householdID int64
		require.NoError(t, pool.QueryRow(ctx,
			`SELECT household_id FROM identity.users WHERE user_id = $1`, userID).Scan(&householdID))
		require.Equal(t, int64(1), count(t, `SELECT count(*) FROM mealplan.meal_plan WHERE household_id = $1`, householdID))
		require.Equal(t, int64(1), count(t, `SELECT count(*) FROM grocery.grocery_list WHERE household_id = $1`, householdID))

		status, gr = doGraphQL(t, srv, tok, `mutation { deleteMyAccount }`, nil)
		require.Equal(t, http.StatusOK, status)
		require.Empty(t, gr.Errors)
		var del struct {
			Delete bool `json:"deleteMyAccount"`
		}
		decodeData(t, gr.Data, &del)
		assert.True(t, del.Delete)

		// Everything the user owned is gone — identity, sessions, the
		// sole-member household, and its content.
		assert.Zero(t, count(t, `SELECT count(*) FROM identity.users WHERE user_id = $1`, userID))
		assert.Zero(t, count(t, `SELECT count(*) FROM identity.session WHERE user_id = $1`, userID))
		assert.Zero(t, count(t, `SELECT count(*) FROM household.household_member WHERE user_id = $1`, userID))
		assert.Zero(t, count(t, `SELECT count(*) FROM household.households WHERE household_id = $1`, householdID))
		assert.Zero(t, count(t, `SELECT count(*) FROM mealplan.meal_plan WHERE household_id = $1`, householdID))
		assert.Zero(t, count(t, `SELECT count(*) FROM grocery.grocery_list WHERE household_id = $1`, householdID))

		// The same provider credential re-provisions a brand-new account —
		// re-registration works, but nothing of the old account survives.
		assert.NotEqual(t, id, idFor(tok))
	})

	// LEN-170 H15: a sole member leaving dissolves the household in the
	// same transaction — the row and all household-owned content are gone,
	// and the leaver lands in a fresh household.
	t.Run("sole-member leave dissolves household", func(t *testing.T) {
		tok := issuer.Token(t, "leave-solo", "leave-solo@example.com", "Leave Solo")
		idFor(tok) // provision the user + default household

		var householdID int64
		require.NoError(t, pool.QueryRow(ctx,
			`SELECT household_id FROM identity.users WHERE email = 'leave-solo@example.com'`).Scan(&householdID))

		// Give the household content on each NO ACTION edge: pantry stock,
		// a meal plan, and a grocery list.
		var categoryID, itemID int64
		require.NoError(t, pool.QueryRow(ctx,
			`INSERT INTO inventory.category (name, created_by) VALUES ('Leave Dissolve Cat', 'test')
			 ON CONFLICT (name) DO UPDATE SET name = EXCLUDED.name RETURNING category_id`).Scan(&categoryID))
		require.NoError(t, pool.QueryRow(ctx,
			`INSERT INTO inventory.item (name, category_id, unit_id, created_by)
			 VALUES ('Leave Dissolve Item', $1, (SELECT unit_id FROM inventory.unit WHERE name = 'each'), 'test')
			 RETURNING item_id`, categoryID).Scan(&itemID))
		status, gr := doGraphQL(t, srv, tok, `mutation Stock($itemId: ID!) {
			adjustUserItem(itemId: $itemId, quantity: 2) { id }
		}`, map[string]any{"itemId": strconv.FormatInt(itemID, 10)})
		require.Equal(t, http.StatusOK, status)
		require.Empty(t, gr.Errors)
		status, gr = doGraphQL(t, srv, tok, `mutation { createMealPlan(input: {name: "Leave plan", weekStartDate: "2030-03-02"}) { id } }`, nil)
		require.Equal(t, http.StatusOK, status)
		require.Empty(t, gr.Errors)
		status, gr = doGraphQL(t, srv, tok, `mutation { generateGroceryList { id } }`, nil)
		require.Equal(t, http.StatusOK, status)
		require.Empty(t, gr.Errors)
		require.Equal(t, int64(1), count(t, `SELECT count(*) FROM userprefs.household_item WHERE household_id = $1`, householdID))
		require.Equal(t, int64(1), count(t, `SELECT count(*) FROM mealplan.meal_plan WHERE household_id = $1`, householdID))
		require.Equal(t, int64(1), count(t, `SELECT count(*) FROM grocery.grocery_list WHERE household_id = $1`, householdID))

		status, gr = doGraphQL(t, srv, tok, `mutation { leaveHousehold }`, nil)
		require.Equal(t, http.StatusOK, status)
		require.Empty(t, gr.Errors)

		// The dissolved household left nothing behind — if any household-owned
		// row had survived, the households delete would have hit its NO ACTION
		// FK edge and the mutation would have failed instead.
		assert.Zero(t, count(t, `SELECT count(*) FROM household.households WHERE household_id = $1`, householdID))
		assert.Zero(t, count(t, `SELECT count(*) FROM household.household_member WHERE household_id = $1`, householdID))
		assert.Zero(t, count(t, `SELECT count(*) FROM userprefs.household_item WHERE household_id = $1`, householdID))
		assert.Zero(t, count(t, `SELECT count(*) FROM mealplan.meal_plan WHERE household_id = $1`, householdID))
		assert.Zero(t, count(t, `SELECT count(*) FROM grocery.grocery_list WHERE household_id = $1`, householdID))

		// The leaver was repointed to a brand-new household — not the
		// dissolved one.
		var newHID int64
		require.NoError(t, pool.QueryRow(ctx,
			`SELECT household_id FROM identity.users WHERE email = 'leave-solo@example.com'`).Scan(&newHID))
		assert.NotEqual(t, householdID, newHID)
	})

	t.Run("shared household preserved", func(t *testing.T) {
		tokA := issuer.Token(t, "del-a", "del-a@example.com", "Del A")
		tokB := issuer.Token(t, "del-b", "del-b@example.com", "Del B")
		idA, idB := idFor(tokA), idFor(tokB)

		// B opts into search, A invites, B joins A's household.
		status, _ := doGraphQL(t, srv, tokB, `mutation { updateMyProfile(input: {isSearchable: true}) { id } }`, nil)
		require.Equal(t, http.StatusOK, status)
		status, gr := doGraphQL(t, srv, tokA, `mutation Invite($userId: ID!) {
			inviteHouseholdMember(userId: $userId) { id }
		}`, map[string]any{"userId": idB})
		require.Equal(t, http.StatusOK, status)
		var inv struct {
			Invite struct {
				ID string `json:"id"`
			} `json:"inviteHouseholdMember"`
		}
		decodeData(t, gr.Data, &inv)
		status, gr = doGraphQL(t, srv, tokB, `mutation Accept($inviteId: ID!) {
			acceptHouseholdInvite(inviteId: $inviteId) { id }
		}`, map[string]any{"inviteId": inv.Invite.ID})
		require.Equal(t, http.StatusOK, status)
		require.Empty(t, gr.Errors)

		// B adds shared content — a meal plan in the joint household.
		status, gr = doGraphQL(t, srv, tokB, `mutation { createMealPlan(input: {name: "Shared plan", weekStartDate: "2030-02-03"}) { id } }`, nil)
		require.Equal(t, http.StatusOK, status)
		require.Empty(t, gr.Errors)

		userA, err := strconv.ParseInt(idA, 10, 64)
		require.NoError(t, err)
		userB, err := strconv.ParseInt(idB, 10, 64)
		require.NoError(t, err)
		var sharedHID int64
		require.NoError(t, pool.QueryRow(ctx,
			`SELECT household_id FROM identity.users WHERE user_id = $1`, userA).Scan(&sharedHID))

		status, gr = doGraphQL(t, srv, tokA, `mutation { deleteMyAccount }`, nil)
		require.Equal(t, http.StatusOK, status)
		require.Empty(t, gr.Errors)

		// A's rows are gone; the household, B's membership, and B's plan stay.
		assert.Zero(t, count(t, `SELECT count(*) FROM identity.users WHERE user_id = $1`, userA))
		assert.Zero(t, count(t, `SELECT count(*) FROM household.household_member WHERE user_id = $1`, userA))
		assert.Equal(t, int64(1), count(t, `SELECT count(*) FROM household.households WHERE household_id = $1`, sharedHID))
		assert.Equal(t, int64(1), count(t, `SELECT count(*) FROM household.household_member WHERE household_id = $1 AND user_id = $2`, sharedHID, userB))
		assert.Equal(t, int64(1), count(t, `SELECT count(*) FROM mealplan.meal_plan WHERE household_id = $1`, sharedHID))

		// A owned the shared household — ownership must hand off to B
		// rather than strand it ownerless.
		var role string
		require.NoError(t, pool.QueryRow(ctx,
			`SELECT role FROM household.household_member WHERE household_id = $1 AND user_id = $2`,
			sharedHID, userB).Scan(&role))
		assert.Equal(t, "owner", role)

		// B still resolves as the household's sole remaining member.
		status, gr = doGraphQL(t, srv, tokB, `{ me { id household { members { user { id } } } } }`, nil)
		require.Equal(t, http.StatusOK, status)
		var meB struct {
			Me struct {
				Household struct {
					Members []struct {
						User struct {
							ID string `json:"id"`
						} `json:"user"`
					} `json:"members"`
				} `json:"household"`
			} `json:"me"`
		}
		decodeData(t, gr.Data, &meB)
		require.Len(t, meB.Me.Household.Members, 1)
		assert.Equal(t, idB, meB.Me.Household.Members[0].User.ID)
	})
}

func TestMain(m *testing.M) {
	os.Exit(testutil.SharedDBTestMain(m))
}

// runDisclaimerTests exercises the LEN-31 consent gate end to end: a fresh
// user is refused DISCLAIMER_REQUIRED on setMyAllergy, acceptDisclaimer
// flips me.disclaimerAccepted, the retry succeeds, and clearing stays
// ungated.
func runDisclaimerTests(t *testing.T, srv *httptest.Server, issuer *testutil.TestIssuer, pool *pgxpool.Pool) {
	tok := issuer.Token(t, "disc-user", "disc@example.com", "Disc User")

	// Find the milk allergen in the seed catalog.
	status, gr := doGraphQL(t, srv, tok, `{ allergens { id name } }`, nil)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var allergenRes struct {
		Allergens []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"allergens"`
	}
	decodeData(t, gr.Data, &allergenRes)
	milkID := ""
	for _, a := range allergenRes.Allergens {
		if a.Name == "milk" {
			milkID = a.ID
		}
	}
	require.NotEmpty(t, milkID, "seed catalog must contain the milk allergen")

	// Fresh user starts unaccepted.
	status, gr = doGraphQL(t, srv, tok, `{ me { disclaimerAccepted } }`, nil)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var meRes struct {
		Me struct {
			DisclaimerAccepted bool `json:"disclaimerAccepted"`
		} `json:"me"`
	}
	decodeData(t, gr.Data, &meRes)
	assert.False(t, meRes.Me.DisclaimerAccepted)

	// Recording is refused with the DISCLAIMER_REQUIRED extension code.
	status, gr = doGraphQLExpectErrors(t, srv, tok, `mutation Allergy($allergenId: ID!) {
		setMyAllergy(allergenId: $allergenId, kind: allergy, on: true)
	}`, map[string]any{"allergenId": milkID})
	require.Equal(t, http.StatusOK, status)
	require.NotEmpty(t, gr.Errors)
	assert.Equal(t, "DISCLAIMER_REQUIRED", gr.Errors[0].Extensions["code"])

	// Clearing is ungated even before acceptance — seed the record
	// directly since the mutation itself is gated, then remove it.
	status, gr = doGraphQL(t, srv, tok, `{ me { id } }`, nil)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	var idRes struct {
		Me struct {
			ID string `json:"id"`
		} `json:"me"`
	}
	decodeData(t, gr.Data, &idRes)
	uid, err := strconv.ParseInt(idRes.Me.ID, 10, 64)
	require.NoError(t, err)
	allergenID, err := strconv.ParseInt(milkID, 10, 64)
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(),
		`INSERT INTO userprefs.user_allergen (user_id, allergen_id, kind, created_by, updated_by)
		 VALUES ($1, $2, 'allergy', 'test', 'test')`, uid, allergenID)
	require.NoError(t, err)

	status, gr = doGraphQL(t, srv, tok, `mutation Allergy($allergenId: ID!) {
		setMyAllergy(allergenId: $allergenId, kind: allergy, on: false)
	}`, map[string]any{"allergenId": milkID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)

	// Accepting flips the flag and unblocks recording.
	status, gr = doGraphQL(t, srv, tok, `mutation { acceptDisclaimer }`, nil)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)

	status, gr = doGraphQL(t, srv, tok, `{ me { disclaimerAccepted } }`, nil)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
	decodeData(t, gr.Data, &meRes)
	assert.True(t, meRes.Me.DisclaimerAccepted)

	status, gr = doGraphQL(t, srv, tok, `mutation Allergy($allergenId: ID!) {
		setMyAllergy(allergenId: $allergenId, kind: allergy, on: true)
	}`, map[string]any{"allergenId": milkID})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, gr.Errors)
}
