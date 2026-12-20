package recipe

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/JRAdams472/LENA2/internal/platform/dbtx/dbtxtest"
	"github.com/JRAdams472/LENA2/internal/platform/domainerr"
	"github.com/JRAdams472/LENA2/internal/recipe/sqlc"
	"github.com/JRAdams472/LENA2/internal/recipe/sqlc/mock"
)

var errDB = errors.New("db failure")

func i32(v int32) *int32 { return &v }

func i64(v int64) *int64 { return &v }

func mustNum(v float64) pgtype.Numeric {
	n, err := numericFromFloat64(v)
	if err != nil {
		panic(err)
	}
	return n
}

func newService(t *testing.T) (*Service, *mock.MockQuerier) {
	t.Helper()
	ctrl := gomock.NewController(t)
	mq := mock.NewMockQuerier(ctrl)
	return &Service{
		q:    mq,
		pool: &dbtxtest.Pool{Tx: &dbtxtest.Tx{}},
		newQ: func(pgx.Tx) sqlc.Querier { return mq },
	}, mq
}

func recipeRow() sqlc.RecipeRecipe {
	return sqlc.RecipeRecipe{
		RecipeID:        7,
		Name:            "Pancakes",
		Description:     pgtype.Text{String: "fluffy", Valid: true},
		Servings:        pgtype.Int4{Int32: 4, Valid: true},
		PrepTimeMinutes: pgtype.Int4{Int32: 10, Valid: true},
		CookTimeMinutes: pgtype.Int4{Int32: 15, Valid: true},
		IsActive:        true,
		CreatedBy:       "alice",
		CreatedAt:       time.Now(),
		UpdatedBy:       pgtype.Text{String: "alice", Valid: true},
		UpdatedAt:       pgtype.Timestamptz{Time: time.Now(), Valid: true},
	}
}

func assertRecipe(t *testing.T, r Recipe) {
	t.Helper()
	assert.Equal(t, int64(7), r.RecipeID)
	assert.Equal(t, "Pancakes", r.Name)
	assert.Equal(t, "fluffy", r.Description)
	require.NotNil(t, r.Servings)
	assert.Equal(t, int32(4), *r.Servings)
	require.NotNil(t, r.PrepTimeMinutes)
	assert.Equal(t, int32(10), *r.PrepTimeMinutes)
	require.NotNil(t, r.CookTimeMinutes)
	assert.Equal(t, int32(15), *r.CookTimeMinutes)
	assert.True(t, r.IsActive)
}

func TestCreateRecipe(t *testing.T) {
	t.Run("success maps fields and audit params", func(t *testing.T) {
		svc, mq := newService(t)
		arg := Recipe{
			Name:            "Pancakes",
			Description:     "fluffy",
			Servings:        i32(4),
			PrepTimeMinutes: i32(10),
			CookTimeMinutes: i32(15),
			IsActive:        true,
		}
		want := sqlc.CreateRecipeParams{
			Name:            "Pancakes",
			Description:     textOrNull("fluffy"),
			Servings:        optInt4(i32(4)),
			PrepTimeMinutes: optInt4(i32(10)),
			CookTimeMinutes: optInt4(i32(15)),
			IsActive:        true,
			CreatedBy:       "alice",
			UpdatedBy:       textOrNull("alice"),
			Status:          RecipeStatusApproved,
		}
		mq.EXPECT().CreateRecipe(gomock.Any(), want).Return(recipeRow(), nil)

		got, err := svc.CreateRecipe(context.Background(), arg, "alice")
		require.NoError(t, err)
		assertRecipe(t, got)
	})

	t.Run("empty optional fields become NULL", func(t *testing.T) {
		svc, mq := newService(t)
		want := sqlc.CreateRecipeParams{
			Name:            "Minimal",
			Description:     pgtype.Text{},
			Servings:        pgtype.Int4{},
			PrepTimeMinutes: pgtype.Int4{},
			CookTimeMinutes: pgtype.Int4{},
			IsActive:        false,
			CreatedBy:       "bob",
			UpdatedBy:       textOrNull("bob"),
			Status:          RecipeStatusApproved,
		}
		mq.EXPECT().CreateRecipe(gomock.Any(), want).
			Return(sqlc.RecipeRecipe{RecipeID: 1, Name: "Minimal"}, nil)

		got, err := svc.CreateRecipe(context.Background(), Recipe{Name: "Minimal"}, "bob")
		require.NoError(t, err)
		assert.Equal(t, int64(1), got.RecipeID)
		assert.Equal(t, "", got.Description)
		assert.Nil(t, got.Servings)
		assert.Nil(t, got.PrepTimeMinutes)
		assert.Nil(t, got.CookTimeMinutes)
		assert.False(t, got.IsActive)
	})

	t.Run("household-owned defaults to private", func(t *testing.T) {
		svc, mq := newService(t)
		hh := int64(42)
		submitter := int64(7)
		want := sqlc.CreateRecipeParams{
			Name:              "Family Soup",
			Description:       pgtype.Text{},
			Servings:          pgtype.Int4{},
			PrepTimeMinutes:   pgtype.Int4{},
			CookTimeMinutes:   pgtype.Int4{},
			IsActive:          true,
			CreatedBy:         "carol",
			UpdatedBy:         textOrNull("carol"),
			HouseholdID:       pgtype.Int8{Int64: 42, Valid: true},
			Status:            RecipeStatusPrivate,
			SubmittedByUserID: pgtype.Int8{Int64: 7, Valid: true},
		}
		mq.EXPECT().CreateRecipe(gomock.Any(), want).
			Return(sqlc.RecipeRecipe{RecipeID: 2, Name: "Family Soup", Status: RecipeStatusPrivate}, nil)

		_, err := svc.CreateRecipe(context.Background(), Recipe{
			Name: "Family Soup", IsActive: true,
			HouseholdID: &hh, SubmittedByUserID: &submitter,
		}, "carol")
		require.NoError(t, err)
	})

	t.Run("error is wrapped", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().CreateRecipe(gomock.Any(), gomock.Any()).Return(sqlc.RecipeRecipe{}, errDB)

		_, err := svc.CreateRecipe(context.Background(), Recipe{Name: "x"}, "alice")
		require.Error(t, err)
		assert.ErrorIs(t, err, errDB)
		assert.ErrorContains(t, err, "create recipe:")
	})
}

func TestGetRecipeByID(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().GetRecipeByID(gomock.Any(), int64(7)).Return(recipeRow(), nil)

		got, err := svc.GetRecipeByID(context.Background(), 7)
		require.NoError(t, err)
		assertRecipe(t, got)
	})

	t.Run("error is wrapped", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().GetRecipeByID(gomock.Any(), int64(9)).Return(sqlc.RecipeRecipe{}, errDB)

		_, err := svc.GetRecipeByID(context.Background(), 9)
		require.Error(t, err)
		assert.ErrorIs(t, err, errDB)
		assert.ErrorContains(t, err, "get recipe by id:")
	})
}

func TestScaleRecipe(t *testing.T) {
	t.Run("success scales quantities and servings", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().GetRecipeByID(gomock.Any(), int64(7)).Return(recipeRow(), nil)
		mq.EXPECT().ListRecipeItems(gomock.Any(), int64(7)).Return([]sqlc.RecipeRecipeItem{itemRow()}, nil)
		mq.EXPECT().ListRecipeSteps(gomock.Any(), int64(7)).Return([]sqlc.RecipeRecipeStep{stepRow()}, nil)

		got, err := svc.ScaleRecipe(context.Background(), 7, 2)
		require.NoError(t, err)
		assert.Equal(t, int64(7), got.Recipe.RecipeID)
		require.NotNil(t, got.Recipe.Servings)
		assert.Equal(t, int32(2), *got.Recipe.Servings)
		require.Len(t, got.Items, 1)
		assert.InDelta(t, 0.75, got.Items[0].Quantity, 1e-9)
		assert.Equal(t, int64(42), *got.Items[0].ItemID)
		require.Len(t, got.Steps, 1)
		assert.Equal(t, int32(1), got.Steps[0].StepNumber)
	})

	t.Run("target servings must be positive", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().GetRecipeByID(gomock.Any(), int64(7)).Return(recipeRow(), nil)

		_, err := svc.ScaleRecipe(context.Background(), 7, 0)
		require.Error(t, err)
		assert.ErrorContains(t, err, "target servings")
	})

	t.Run("error when recipe has no base servings", func(t *testing.T) {
		svc, mq := newService(t)
		row := recipeRow()
		row.Servings = pgtype.Int4{}
		mq.EXPECT().GetRecipeByID(gomock.Any(), int64(7)).Return(row, nil)

		_, err := svc.ScaleRecipe(context.Background(), 7, 2)
		require.Error(t, err)
		assert.ErrorContains(t, err, "base servings")
	})
}

func TestListRecipes(t *testing.T) {
	activeRow := recipeRow()
	tests := []struct {
		name   string
		active bool
		limit  int32
		offset int32
		rows   []sqlc.RecipeRecipe
		want   []Recipe
	}{
		{
			name:   "active recipes",
			active: true,
			limit:  10,
			offset: 0,
			rows:   []sqlc.RecipeRecipe{activeRow},
			want: []Recipe{{
				RecipeID: 7, Name: "Pancakes", Description: "fluffy",
				Servings: i32(4), PrepTimeMinutes: i32(10), CookTimeMinutes: i32(15), IsActive: true,
				UpdatedAt: &activeRow.UpdatedAt.Time,
			}},
		},
		{
			name:   "inactive recipes",
			active: false,
			limit:  5,
			offset: 20,
			rows:   []sqlc.RecipeRecipe{{RecipeID: 3, Name: "Old", IsActive: false}},
			want:   []Recipe{{RecipeID: 3, Name: "Old"}},
		},
		{
			name:   "empty page",
			active: true,
			limit:  10,
			offset: 100,
			rows:   []sqlc.RecipeRecipe{},
			want:   []Recipe{},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc, mq := newService(t)
			mq.EXPECT().ListRecipes(gomock.Any(), sqlc.ListRecipesParams{
				IsActive: tc.active, Lim: tc.limit, Off: tc.offset,
			}).Return(tc.rows, nil)

			got, err := svc.ListRecipes(context.Background(), 0, tc.active, tc.limit, tc.offset, false)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("error is wrapped", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().ListRecipes(gomock.Any(), gomock.Any()).Return(nil, errDB)

		_, err := svc.ListRecipes(context.Background(), 0, true, 10, 0, false)
		require.Error(t, err)
		assert.ErrorIs(t, err, errDB)
		assert.ErrorContains(t, err, "list recipes:")
	})
}

func TestUpdateRecipe(t *testing.T) {
	t.Run("success passes mapped params", func(t *testing.T) {
		svc, mq := newService(t)
		arg := Recipe{
			Name:            "Waffles",
			Description:     "crispy",
			Servings:        i32(2),
			PrepTimeMinutes: i32(5),
			CookTimeMinutes: i32(8),
			IsActive:        true,
		}
		want := sqlc.UpdateRecipeParams{
			RecipeID:        7,
			Name:            "Waffles",
			Description:     textOrNull("crispy"),
			Servings:        optInt4(i32(2)),
			PrepTimeMinutes: optInt4(i32(5)),
			CookTimeMinutes: optInt4(i32(8)),
			IsActive:        true,
			UpdatedBy:       textOrNull("carol"),
		}
		mq.EXPECT().UpdateRecipe(gomock.Any(), want).Return(int64(1), nil)

		require.NoError(t, svc.UpdateRecipe(context.Background(), 7, arg, "carol"))
	})

	t.Run("deactivate and clear optional fields", func(t *testing.T) {
		svc, mq := newService(t)
		want := sqlc.UpdateRecipeParams{
			RecipeID:        7,
			Name:            "Waffles",
			IsActive:        false,
			UpdatedBy:       textOrNull("carol"),
			Servings:        pgtype.Int4{},
			PrepTimeMinutes: pgtype.Int4{},
			CookTimeMinutes: pgtype.Int4{},
			Description:     pgtype.Text{},
		}
		mq.EXPECT().UpdateRecipe(gomock.Any(), want).Return(int64(1), nil)

		require.NoError(t, svc.UpdateRecipe(context.Background(), 7, Recipe{Name: "Waffles"}, "carol"))
	})

	t.Run("error propagates", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().UpdateRecipe(gomock.Any(), gomock.Any()).Return(int64(0), errDB)

		err := svc.UpdateRecipe(context.Background(), 7, Recipe{}, "carol")
		assert.ErrorIs(t, err, errDB)
	})

	t.Run("zero rows is not found", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().UpdateRecipe(gomock.Any(), gomock.Any()).Return(int64(0), nil)

		err := svc.UpdateRecipe(context.Background(), 7, Recipe{}, "carol")
		assert.ErrorIs(t, err, domainerr.ErrNotFound)
	})
}

func TestDeleteRecipe(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().DeleteRecipe(gomock.Any(), int64(7)).Return(int64(1), nil)

		require.NoError(t, svc.DeleteRecipe(context.Background(), 7))
	})

	t.Run("error propagates", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().DeleteRecipe(gomock.Any(), int64(7)).Return(int64(0), errDB)

		assert.ErrorIs(t, svc.DeleteRecipe(context.Background(), 7), errDB)
	})
}

func itemRow() sqlc.RecipeRecipeItem {
	return sqlc.RecipeRecipeItem{
		RecipeItemID: 55,
		RecipeID:     7,
		ItemID:       pgtype.Int8{Int64: 42, Valid: true},
		Quantity:     mustNum(1.5),
		UnitID:       3,
		SectionName:  pgtype.Text{String: "filling", Valid: true},
		DisplayOrder: 2,
		Notes:        pgtype.Text{String: "sifted", Valid: true},
		IsOptional:   true,
	}
}

func TestAddRecipeItem(t *testing.T) {
	t.Run("success passes mapped params", func(t *testing.T) {
		svc, mq := newService(t)
		arg := RecipeItem{
			RecipeID:     7,
			ItemID:       i64(42),
			Quantity:     1.5,
			UnitID:       3,
			SectionName:  "filling",
			DisplayOrder: 2,
			Notes:        "sifted",
			IsOptional:   true,
		}
		want := sqlc.AddRecipeItemParams{
			RecipeID:     7,
			ItemID:       pgtype.Int8{Int64: 42, Valid: true},
			Quantity:     mustNum(1.5),
			UnitID:       3,
			SectionName:  textOrNull("filling"),
			DisplayOrder: 2,
			Notes:        textOrNull("sifted"),
			IsOptional:   true,
		}
		mq.EXPECT().AddRecipeItem(gomock.Any(), want).Return(nil)

		require.NoError(t, svc.AddRecipeItem(context.Background(), arg))
	})

	t.Run("empty notes become NULL", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().AddRecipeItem(gomock.Any(), sqlc.AddRecipeItemParams{
			RecipeID: 7,
			ItemID:   pgtype.Int8{Int64: 42, Valid: true},
			Quantity: mustNum(2),
			UnitID:   10,
			Notes:    pgtype.Text{},
		}).Return(nil)

		require.NoError(t, svc.AddRecipeItem(context.Background(),
			RecipeItem{RecipeID: 7, ItemID: i64(42), Quantity: 2, UnitID: 10}))
	})

	t.Run("error propagates", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().AddRecipeItem(gomock.Any(), gomock.Any()).Return(errDB)

		assert.ErrorIs(t, svc.AddRecipeItem(context.Background(), RecipeItem{ItemID: i64(1), Quantity: 1}), errDB)
	})
}

func TestListRecipeItems(t *testing.T) {
	t.Run("success maps rows", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().ListRecipeItems(gomock.Any(), int64(7)).
			Return([]sqlc.RecipeRecipeItem{itemRow()}, nil)

		got, err := svc.ListRecipeItems(context.Background(), 7)
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, int64(55), got[0].RecipeItemID)
		assert.Equal(t, int64(7), got[0].RecipeID)
		assert.Equal(t, int64(42), *got[0].ItemID)
		assert.InDelta(t, 1.5, got[0].Quantity, 1e-9)
		assert.Equal(t, int64(3), got[0].UnitID)
		assert.Equal(t, "filling", got[0].SectionName)
		assert.Equal(t, int32(2), got[0].DisplayOrder)
		assert.Equal(t, "sifted", got[0].Notes)
		assert.True(t, got[0].IsOptional)
	})

	t.Run("null quantity maps to zero", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().ListRecipeItems(gomock.Any(), int64(7)).
			Return([]sqlc.RecipeRecipeItem{{RecipeID: 7, ItemID: pgtype.Int8{Int64: 9, Valid: true}, UnitID: 15}}, nil)

		got, err := svc.ListRecipeItems(context.Background(), 7)
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, float64(0), got[0].Quantity)
	})

	t.Run("error is wrapped", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().ListRecipeItems(gomock.Any(), int64(7)).Return(nil, errDB)

		_, err := svc.ListRecipeItems(context.Background(), 7)
		require.Error(t, err)
		assert.ErrorIs(t, err, errDB)
		assert.ErrorContains(t, err, "list recipe items:")
	})
}

func TestRemoveRecipeItem(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().RemoveRecipeItem(gomock.Any(), int64(55)).Return(nil)

		require.NoError(t, svc.RemoveRecipeItem(context.Background(), 55))
	})

	t.Run("error propagates", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().RemoveRecipeItem(gomock.Any(), int64(55)).Return(errDB)

		assert.ErrorIs(t, svc.RemoveRecipeItem(context.Background(), 55), errDB)
	})
}

func stepRow() sqlc.RecipeRecipeStep {
	return sqlc.RecipeRecipeStep{
		StepID:      11,
		RecipeID:    7,
		StepNumber:  1,
		Instruction: "Mix dry ingredients",
		CreatedBy:   "alice",
		CreatedAt:   time.Now(),
		UpdatedBy:   pgtype.Text{String: "alice", Valid: true},
	}
}

func TestAddRecipeStep(t *testing.T) {
	t.Run("success maps fields and audit params", func(t *testing.T) {
		svc, mq := newService(t)
		want := sqlc.AddRecipeStepParams{
			RecipeID:    7,
			StepNumber:  1,
			Instruction: "Mix dry ingredients",
			CreatedBy:   "alice",
			UpdatedBy:   textOrNull("alice"),
		}
		mq.EXPECT().AddRecipeStep(gomock.Any(), want).Return(stepRow(), nil)

		got, err := svc.AddRecipeStep(context.Background(), 7, 1, "Mix dry ingredients", "alice")
		require.NoError(t, err)
		assert.Equal(t, int64(11), got.StepID)
		assert.Equal(t, int64(7), got.RecipeID)
		assert.Equal(t, int32(1), got.StepNumber)
		assert.Equal(t, "Mix dry ingredients", got.Instruction)
	})

	t.Run("error is wrapped", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().AddRecipeStep(gomock.Any(), gomock.Any()).
			Return(sqlc.RecipeRecipeStep{}, errDB)

		_, err := svc.AddRecipeStep(context.Background(), 7, 1, "x", "alice")
		require.Error(t, err)
		assert.ErrorIs(t, err, errDB)
		assert.ErrorContains(t, err, "add recipe step:")
	})
}

func TestListRecipeSteps(t *testing.T) {
	t.Run("success returns rows in query order", func(t *testing.T) {
		svc, mq := newService(t)
		rows := []sqlc.RecipeRecipeStep{
			{StepID: 11, RecipeID: 7, StepNumber: 1, Instruction: "Mix"},
			{StepID: 12, RecipeID: 7, StepNumber: 2, Instruction: "Cook"},
			{StepID: 13, RecipeID: 7, StepNumber: 3, Instruction: "Serve"},
		}
		mq.EXPECT().ListRecipeSteps(gomock.Any(), int64(7)).Return(rows, nil)

		got, err := svc.ListRecipeSteps(context.Background(), 7)
		require.NoError(t, err)
		require.Len(t, got, 3)
		assert.Equal(t, []int32{1, 2, 3},
			[]int32{got[0].StepNumber, got[1].StepNumber, got[2].StepNumber})
		assert.Equal(t, "Cook", got[1].Instruction)
	})

	t.Run("empty list", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().ListRecipeSteps(gomock.Any(), int64(7)).
			Return([]sqlc.RecipeRecipeStep{}, nil)

		got, err := svc.ListRecipeSteps(context.Background(), 7)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("error is wrapped", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().ListRecipeSteps(gomock.Any(), int64(7)).Return(nil, errDB)

		_, err := svc.ListRecipeSteps(context.Background(), 7)
		require.Error(t, err)
		assert.ErrorIs(t, err, errDB)
		assert.ErrorContains(t, err, "list recipe steps:")
	})
}

func TestUpdateRecipeStep(t *testing.T) {
	t.Run("success passes mapped params", func(t *testing.T) {
		svc, mq := newService(t)
		want := sqlc.UpdateRecipeStepParams{
			StepID:      11,
			StepNumber:  2,
			Instruction: "Fold gently",
			UpdatedBy:   textOrNull("bob"),
		}
		mq.EXPECT().UpdateRecipeStep(gomock.Any(), want).Return(int64(1), nil)

		require.NoError(t, svc.UpdateRecipeStep(context.Background(), 11, 2, "Fold gently", "bob"))
	})

	t.Run("reorder step number", func(t *testing.T) {
		svc, mq := newService(t)
		want := sqlc.UpdateRecipeStepParams{
			StepID:      13,
			StepNumber:  1,
			Instruction: "Serve",
			UpdatedBy:   textOrNull("bob"),
		}
		mq.EXPECT().UpdateRecipeStep(gomock.Any(), want).Return(int64(1), nil)

		require.NoError(t, svc.UpdateRecipeStep(context.Background(), 13, 1, "Serve", "bob"))
	})

	t.Run("error propagates", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().UpdateRecipeStep(gomock.Any(), gomock.Any()).Return(int64(0), errDB)

		assert.ErrorIs(t, svc.UpdateRecipeStep(context.Background(), 11, 2, "x", "bob"), errDB)
	})
}

func TestDeleteRecipeStep(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().DeleteRecipeStep(gomock.Any(), int64(11)).Return(int64(1), nil)

		require.NoError(t, svc.DeleteRecipeStep(context.Background(), 11))
	})

	t.Run("error propagates", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().DeleteRecipeStep(gomock.Any(), int64(11)).Return(int64(0), errDB)

		assert.ErrorIs(t, svc.DeleteRecipeStep(context.Background(), 11), errDB)
	})
}

func TestCountRecipes(t *testing.T) {
	t.Run("success returns count", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().CountRecipes(gomock.Any(), sqlc.CountRecipesParams{IsActive: true}).Return(int64(42), nil)

		n, err := svc.CountRecipes(context.Background(), 0, true, false)
		require.NoError(t, err)
		assert.Equal(t, int64(42), n)
	})

	t.Run("error is wrapped", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().CountRecipes(gomock.Any(), sqlc.CountRecipesParams{IsActive: false, HouseholdID: 0}).Return(int64(0), errDB)

		_, err := svc.CountRecipes(context.Background(), 0, false, false)
		require.Error(t, err)
		assert.ErrorIs(t, err, errDB)
		assert.ErrorContains(t, err, "count recipes:")
	})
}

func ratingRow() sqlc.RecipeRecipeRating {
	return sqlc.RecipeRecipeRating{
		UserID:    3,
		RecipeID:  7,
		Rating:    4,
		CreatedBy: "alice",
		CreatedAt: time.Now(),
		UpdatedBy: pgtype.Text{String: "alice", Valid: true},
	}
}

func TestSetRating(t *testing.T) {
	t.Run("success maps fields and audit params", func(t *testing.T) {
		svc, mq := newService(t)
		want := sqlc.UpsertRecipeRatingParams{
			UserID:    3,
			RecipeID:  7,
			Rating:    4,
			CreatedBy: "alice",
			UpdatedBy: textOrNull("alice"),
		}
		mq.EXPECT().UpsertRecipeRating(gomock.Any(), want).Return(ratingRow(), nil)

		got, err := svc.SetRating(context.Background(), 3, 7, 4, "alice")
		require.NoError(t, err)
		assert.Equal(t, int64(3), got.UserID)
		assert.Equal(t, int64(7), got.RecipeID)
		assert.Equal(t, int16(4), got.Rating)
	})

	t.Run("rejects out-of-range ratings", func(t *testing.T) {
		svc, _ := newService(t)
		for _, r := range []int16{0, 6, -1, 100} {
			_, err := svc.SetRating(context.Background(), 3, 7, r, "alice")
			require.Error(t, err)
			assert.ErrorContains(t, err, "between 1 and 5")
		}
	})

	t.Run("error is wrapped", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().UpsertRecipeRating(gomock.Any(), gomock.Any()).
			Return(sqlc.RecipeRecipeRating{}, errDB)

		_, err := svc.SetRating(context.Background(), 3, 7, 5, "alice")
		require.Error(t, err)
		assert.ErrorIs(t, err, errDB)
		assert.ErrorContains(t, err, "set rating:")
	})
}

func TestClearRating(t *testing.T) {
	t.Run("deletes the user's rating row", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().DeleteRecipeRating(gomock.Any(), sqlc.DeleteRecipeRatingParams{UserID: 3, RecipeID: 7}).
			Return(nil)

		require.NoError(t, svc.ClearRating(context.Background(), 3, 7))
	})

	t.Run("absent rating is a no-op success", func(t *testing.T) {
		svc, mq := newService(t)
		// :exec reports no row count — clearing an unrated recipe succeeds.
		mq.EXPECT().DeleteRecipeRating(gomock.Any(), gomock.Any()).Return(nil)

		require.NoError(t, svc.ClearRating(context.Background(), 3, 99))
	})

	t.Run("error is wrapped", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().DeleteRecipeRating(gomock.Any(), gomock.Any()).Return(errDB)

		err := svc.ClearRating(context.Background(), 3, 7)
		require.Error(t, err)
		assert.ErrorIs(t, err, errDB)
		assert.ErrorContains(t, err, "clear rating:")
	})
}

func TestGetUserRating(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().GetRecipeRating(gomock.Any(), sqlc.GetRecipeRatingParams{UserID: 3, RecipeID: 7}).
			Return(ratingRow(), nil)

		got, err := svc.GetUserRating(context.Background(), 3, 7)
		require.NoError(t, err)
		assert.Equal(t, int16(4), got.Rating)
	})

	t.Run("no rows propagates for ErrNoRows checks", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().GetRecipeRating(gomock.Any(), gomock.Any()).
			Return(sqlc.RecipeRecipeRating{}, pgx.ErrNoRows)

		_, err := svc.GetUserRating(context.Background(), 3, 7)
		require.Error(t, err)
		assert.ErrorIs(t, err, domainerr.ErrNotFound)
	})
}

func TestListRecipeRatings(t *testing.T) {
	t.Run("success maps rows", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().ListRecipeRatings(gomock.Any(), sqlc.ListRecipeRatingsParams{UserID: 3, RecipeIds: []int64{7, 8}}).
			Return([]sqlc.RecipeRecipeRating{
				{UserID: 3, RecipeID: 7, Rating: 4},
				{UserID: 3, RecipeID: 8, Rating: 2},
			}, nil)

		got, err := svc.ListRecipeRatings(context.Background(), 3, []int64{7, 8})
		require.NoError(t, err)
		require.Len(t, got, 2)
		assert.Equal(t, int16(4), got[0].Rating)
		assert.Equal(t, int64(8), got[1].RecipeID)
	})

	t.Run("error is wrapped", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().ListRecipeRatings(gomock.Any(), gomock.Any()).Return(nil, errDB)

		_, err := svc.ListRecipeRatings(context.Background(), 3, []int64{7})
		require.Error(t, err)
		assert.ErrorIs(t, err, errDB)
		assert.ErrorContains(t, err, "list recipe ratings:")
	})
}

func TestListRatingSummaries(t *testing.T) {
	t.Run("success maps rows", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().ListRecipeRatingSummaries(gomock.Any(), []int64{7, 8}).
			Return([]sqlc.ListRecipeRatingSummariesRow{
				{RecipeID: 7, AverageRating: 4.5, RatingCount: 2},
			}, nil)

		got, err := svc.ListRatingSummaries(context.Background(), []int64{7, 8})
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, int64(7), got[0].RecipeID)
		assert.InDelta(t, 4.5, got[0].AverageRating, 1e-9)
		assert.Equal(t, int64(2), got[0].RatingCount)
	})

	t.Run("error is wrapped", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().ListRecipeRatingSummaries(gomock.Any(), gomock.Any()).Return(nil, errDB)

		_, err := svc.ListRatingSummaries(context.Background(), []int64{7})
		require.Error(t, err)
		assert.ErrorIs(t, err, errDB)
		assert.ErrorContains(t, err, "list rating summaries:")
	})
}

func TestListRatedAtLeast(t *testing.T) {
	t.Run("success maps rows", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().ListRecipeRatingsAtLeast(gomock.Any(), sqlc.ListRecipeRatingsAtLeastParams{UserID: 3, Rating: 4}).
			Return([]sqlc.ListRecipeRatingsAtLeastRow{
				{RecipeID: 8, Rating: 4},
				{RecipeID: 7, Rating: 5},
			}, nil)

		got, err := svc.ListRatedAtLeast(context.Background(), 3, 4)
		require.NoError(t, err)
		require.Len(t, got, 2)
		assert.Equal(t, int64(8), got[0].RecipeID)
		assert.Equal(t, int16(4), got[0].Rating)
		assert.Equal(t, int64(3), got[0].UserID)
		assert.Equal(t, int64(7), got[1].RecipeID)
	})

	t.Run("error is wrapped", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().ListRecipeRatingsAtLeast(gomock.Any(), gomock.Any()).Return(nil, errDB)

		_, err := svc.ListRatedAtLeast(context.Background(), 3, 4)
		require.Error(t, err)
		assert.ErrorIs(t, err, errDB)
		assert.ErrorContains(t, err, "list rated at least:")
	})
}

func TestGetRecipesByIDs(t *testing.T) {
	t.Run("success maps rows", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().GetRecipesByIDs(gomock.Any(), []int64{7, 8}).Return([]sqlc.RecipeRecipe{
			{RecipeID: 7, Name: "A", IsActive: true},
			{RecipeID: 8, Name: "B", IsActive: false},
		}, nil)

		got, err := svc.GetRecipesByIDs(context.Background(), []int64{7, 8})
		require.NoError(t, err)
		require.Len(t, got, 2)
		assert.Equal(t, int64(7), got[0].RecipeID)
		assert.Equal(t, "A", got[0].Name)
		assert.Equal(t, int64(8), got[1].RecipeID)
	})

	t.Run("error is wrapped", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().GetRecipesByIDs(gomock.Any(), gomock.Any()).Return(nil, errDB)

		_, err := svc.GetRecipesByIDs(context.Background(), []int64{7})
		require.Error(t, err)
		assert.ErrorIs(t, err, errDB)
		assert.ErrorContains(t, err, "get recipes by ids:")
	})
}

func TestRecipeStepTimingFields(t *testing.T) {
	dur := int32(20)
	dep := int32(1)

	t.Run("addRecipeStep maps timing fields into params", func(t *testing.T) {
		svc, mq := newService(t)
		want := sqlc.AddRecipeStepParams{
			RecipeID:            7,
			StepNumber:          2,
			Instruction:         "Bake until golden",
			DurationMinutes:     pgtype.Int4{Int32: 20, Valid: true},
			StepType:            pgtype.Text{String: "cook", Valid: true},
			IsPassive:           true,
			DependsOnStepNumber: pgtype.Int4{Int32: 1, Valid: true},
			Appliance:           pgtype.Text{String: "oven", Valid: true},
			CreatedBy:           "alice",
			UpdatedBy:           textOrNull("alice"),
		}
		mq.EXPECT().AddRecipeStep(gomock.Any(), want).Return(stepRow(), nil)

		_, err := addRecipeStep(context.Background(), svc.q, RecipeStep{
			RecipeID: 7, StepNumber: 2, Instruction: "Bake until golden",
			DurationMinutes: &dur, StepType: "cook", IsPassive: true,
			DependsOnStepNumber: &dep, Appliance: "oven",
		}, "alice")
		require.NoError(t, err)
	})

	t.Run("toRecipeStep maps timing fields back", func(t *testing.T) {
		row := stepRow()
		row.DurationMinutes = pgtype.Int4{Int32: 20, Valid: true}
		row.StepType = pgtype.Text{String: "cook", Valid: true}
		row.IsPassive = true
		row.DependsOnStepNumber = pgtype.Int4{Int32: 1, Valid: true}
		row.Appliance = pgtype.Text{String: "oven", Valid: true}

		got := toRecipeStep(row)
		require.NotNil(t, got.DurationMinutes)
		assert.Equal(t, int32(20), *got.DurationMinutes)
		assert.Equal(t, "cook", got.StepType)
		assert.True(t, got.IsPassive)
		require.NotNil(t, got.DependsOnStepNumber)
		assert.Equal(t, int32(1), *got.DependsOnStepNumber)
		assert.Equal(t, "oven", got.Appliance)
	})

	t.Run("null timing fields map to zero values", func(t *testing.T) {
		got := toRecipeStep(stepRow())
		assert.Nil(t, got.DurationMinutes)
		assert.Empty(t, got.StepType)
		assert.False(t, got.IsPassive)
		assert.Nil(t, got.DependsOnStepNumber)
		assert.Empty(t, got.Appliance)
	})
}

func categoryGroupRow() sqlc.RecipeCategoryGroup {
	return sqlc.RecipeCategoryGroup{
		CategoryGroupID: 3, Name: "Cuisine", Exclusive: true, DisplayOrder: 6,
		CreatedBy: "seed", CreatedAt: time.Now(),
	}
}

func categoryRow() sqlc.RecipeCategory {
	return sqlc.RecipeCategory{
		CategoryID: 21, CategoryGroupID: 3, Name: "Mexican",
		CreatedBy: "seed", CreatedAt: time.Now(),
	}
}

func TestCategoryGroupCRUD(t *testing.T) {
	t.Run("create maps fields and audit", func(t *testing.T) {
		svc, mq := newService(t)
		want := sqlc.CreateCategoryGroupParams{
			Name: "Cuisine", Exclusive: true, DisplayOrder: 6,
			CreatedBy: "alice", UpdatedBy: textOrNull("alice"),
		}
		mq.EXPECT().CreateCategoryGroup(gomock.Any(), want).Return(categoryGroupRow(), nil)

		got, err := svc.CreateCategoryGroup(context.Background(), CategoryGroup{
			Name: "Cuisine", Exclusive: true, DisplayOrder: 6,
		}, "alice")
		require.NoError(t, err)
		assert.Equal(t, int64(3), got.CategoryGroupID)
		assert.Equal(t, "Cuisine", got.Name)
		assert.True(t, got.Exclusive)
	})

	t.Run("update", func(t *testing.T) {
		svc, mq := newService(t)
		want := sqlc.UpdateCategoryGroupParams{
			CategoryGroupID: 3, Name: "Region", Exclusive: false, DisplayOrder: 2,
			UpdatedBy: textOrNull("bob"),
		}
		mq.EXPECT().UpdateCategoryGroup(gomock.Any(), want).
			Return(sqlc.RecipeCategoryGroup{CategoryGroupID: 3, Name: "Region", DisplayOrder: 2}, nil)

		got, err := svc.UpdateCategoryGroup(context.Background(), 3, CategoryGroup{
			Name: "Region", DisplayOrder: 2,
		}, "bob")
		require.NoError(t, err)
		assert.Equal(t, "Region", got.Name)
		assert.False(t, got.Exclusive)
	})

	t.Run("delete blocks group that still has categories", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().CountCategoriesInGroup(gomock.Any(), int64(3)).Return(int64(2), nil)

		err := svc.DeleteCategoryGroup(context.Background(), 3)
		require.Error(t, err)
		assert.ErrorContains(t, err, "still has categories")
	})

	t.Run("delete empty group", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().CountCategoriesInGroup(gomock.Any(), int64(3)).Return(int64(0), nil)
		mq.EXPECT().DeleteCategoryGroup(gomock.Any(), int64(3)).Return(int64(1), nil)

		require.NoError(t, svc.DeleteCategoryGroup(context.Background(), 3))
	})

	t.Run("list orders by display order", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().ListCategoryGroups(gomock.Any()).Return([]sqlc.RecipeCategoryGroup{
			categoryGroupRow(),
		}, nil)

		got, err := svc.ListCategoryGroups(context.Background())
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "Cuisine", got[0].Name)
	})
}

func TestCategoryCRUD(t *testing.T) {
	t.Run("create maps fields", func(t *testing.T) {
		svc, mq := newService(t)
		want := sqlc.CreateCategoryParams{
			CategoryGroupID: 3, Name: "Mexican",
			CreatedBy: "alice", UpdatedBy: textOrNull("alice"),
		}
		mq.EXPECT().CreateCategory(gomock.Any(), want).Return(categoryRow(), nil)

		got, err := svc.CreateCategory(context.Background(), Category{
			CategoryGroupID: 3, Name: "Mexican",
		}, "alice")
		require.NoError(t, err)
		assert.Equal(t, int64(21), got.CategoryID)
		assert.Equal(t, "Mexican", got.Name)
	})

	t.Run("delete", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().DeleteCategory(gomock.Any(), int64(21)).Return(int64(1), nil)
		require.NoError(t, svc.DeleteCategory(context.Background(), 21))
	})

	t.Run("list by group", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().ListCategoriesByGroup(gomock.Any(), int64(3)).
			Return([]sqlc.RecipeCategory{categoryRow()}, nil)

		got, err := svc.ListCategoriesByGroup(context.Background(), 3)
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "Mexican", got[0].Name)
	})

	t.Run("list for recipes groups rows by recipe", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().ListCategoriesForRecipes(gomock.Any(), []int64{7, 9}).
			Return([]sqlc.ListCategoriesForRecipesRow{
				{RecipeID: 7, CategoryID: 21, CategoryGroupID: 3, Name: "Mexican",
					GroupName: "Cuisine", GroupExclusive: true, GroupDisplayOrder: 6},
				{RecipeID: 9, CategoryID: 40, CategoryGroupID: 1, Name: "Dinner",
					GroupName: "Course", GroupExclusive: true, GroupDisplayOrder: 1},
				{RecipeID: 9, CategoryID: 21, CategoryGroupID: 3, Name: "Mexican",
					GroupName: "Cuisine", GroupExclusive: true, GroupDisplayOrder: 6},
			}, nil)

		got, err := svc.ListCategoriesForRecipes(context.Background(), []int64{7, 9})
		require.NoError(t, err)
		require.Len(t, got[7], 1)
		require.Len(t, got[9], 2)
		assert.Equal(t, "Cuisine", got[7][0].GroupName)
		assert.True(t, got[7][0].GroupExclusive)
	})
}

func TestSetRecipeCategories(t *testing.T) {
	lookup := func(ids ...int64) []sqlc.ListCategoriesByIDsRow {
		rows := make([]sqlc.ListCategoriesByIDsRow, len(ids))
		for i, id := range ids {
			rows[i] = sqlc.ListCategoriesByIDsRow{CategoryID: id}
		}
		return rows
	}
	cuisine := func(id int64, name string) sqlc.ListCategoriesByIDsRow {
		return sqlc.ListCategoriesByIDsRow{
			CategoryID: id, CategoryGroupID: 3, Name: name,
			GroupName: "Cuisine", GroupExclusive: true,
		}
	}
	dishType := func(id int64, name string) sqlc.ListCategoriesByIDsRow {
		return sqlc.ListCategoriesByIDsRow{
			CategoryID: id, CategoryGroupID: 2, Name: name,
			GroupName: "Dish Type", GroupExclusive: false,
		}
	}

	t.Run("replaces assignments atomically", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().GetRecipeByID(gomock.Any(), int64(7)).Return(recipeRow(), nil)
		mq.EXPECT().ListCategoriesByIDs(gomock.Any(), []int64{21, 40}).
			Return([]sqlc.ListCategoriesByIDsRow{cuisine(21, "Mexican"), dishType(40, "Soup")}, nil)
		mq.EXPECT().ClearRecipeCategories(gomock.Any(), int64(7)).Return(nil)
		mq.EXPECT().AddRecipeCategories(gomock.Any(), sqlc.AddRecipeCategoriesParams{
			RecipeID: 7, Column2: []int64{21, 40}, AssignedBy: "alice",
		}).Return(nil)

		require.NoError(t, svc.SetRecipeCategories(context.Background(), 7, []int64{21, 40}, "alice"))
	})

	t.Run("empty set clears all", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().GetRecipeByID(gomock.Any(), int64(7)).Return(recipeRow(), nil)
		mq.EXPECT().ClearRecipeCategories(gomock.Any(), int64(7)).Return(nil)

		require.NoError(t, svc.SetRecipeCategories(context.Background(), 7, nil, "alice"))
	})

	t.Run("two categories from one exclusive group is rejected", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().GetRecipeByID(gomock.Any(), int64(7)).Return(recipeRow(), nil)
		mq.EXPECT().ListCategoriesByIDs(gomock.Any(), []int64{21, 22}).
			Return([]sqlc.ListCategoriesByIDsRow{cuisine(21, "Mexican"), cuisine(22, "Italian")}, nil)

		err := svc.SetRecipeCategories(context.Background(), 7, []int64{21, 22}, "alice")
		require.Error(t, err)
		var ve *domainerr.ValidationError
		require.ErrorAs(t, err, &ve)
		assert.ErrorContains(t, err, "Mexican")
		assert.ErrorContains(t, err, "Italian")
	})

	t.Run("two categories from a non-exclusive group is fine", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().GetRecipeByID(gomock.Any(), int64(7)).Return(recipeRow(), nil)
		mq.EXPECT().ListCategoriesByIDs(gomock.Any(), []int64{40, 41}).
			Return([]sqlc.ListCategoriesByIDsRow{dishType(40, "Soup"), dishType(41, "Casserole")}, nil)
		mq.EXPECT().ClearRecipeCategories(gomock.Any(), int64(7)).Return(nil)
		mq.EXPECT().AddRecipeCategories(gomock.Any(), gomock.Any()).Return(nil)

		require.NoError(t, svc.SetRecipeCategories(context.Background(), 7, []int64{40, 41}, "alice"))
	})

	t.Run("unknown category id is rejected", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().GetRecipeByID(gomock.Any(), int64(7)).Return(recipeRow(), nil)
		mq.EXPECT().ListCategoriesByIDs(gomock.Any(), []int64{21, 99}).Return(lookup(21), nil)

		err := svc.SetRecipeCategories(context.Background(), 7, []int64{21, 99}, "alice")
		require.Error(t, err)
		var ve *domainerr.ValidationError
		require.ErrorAs(t, err, &ve)
	})

	t.Run("missing recipe propagates not found", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().GetRecipeByID(gomock.Any(), int64(7)).
			Return(sqlc.RecipeRecipe{}, pgx.ErrNoRows)

		err := svc.SetRecipeCategories(context.Background(), 7, []int64{21}, "alice")
		require.Error(t, err)
		assert.ErrorIs(t, err, domainerr.ErrNotFound)
	})
}

func TestSearchRecipes(t *testing.T) {
	t.Run("filters and ranking sets map to params", func(t *testing.T) {
		svc, mq := newService(t)
		arg := RecipeSearch{
			Active: true, Search: "soup", CategoryIDs: []int64{21},
			IncludeIDs: []int64{7}, FavoriteIDs: []int64{7},
			UsedIDs: []int64{9}, ViewedIDs: []int64{8},
			SearchTerms: []string{"taco"}, Limit: 10, Offset: 20,
		}
		mq.EXPECT().SearchRecipes(gomock.Any(), arg.params()).Return([]sqlc.RecipeRecipe{recipeRow()}, nil)

		got, err := svc.SearchRecipes(context.Background(), arg)
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "Pancakes", got[0].Name)
	})

	t.Run("count uses same filters without ranking", func(t *testing.T) {
		svc, mq := newService(t)
		mq.EXPECT().CountSearchRecipes(gomock.Any(), sqlc.CountSearchRecipesParams{
			IsActive: true, Search: "soup", CategoryIds: []int64{21},
			IncludeIds: []int64{7}, ExcludeIds: []int64{3},
		}).Return(int64(4), nil)

		n, err := svc.CountSearchRecipes(context.Background(), RecipeSearch{
			Active: true, Search: "soup", CategoryIDs: []int64{21},
			IncludeIDs: []int64{7}, ExcludeIDs: []int64{3},
		})
		require.NoError(t, err)
		assert.Equal(t, int64(4), n)
	})
}

func TestAddRecipeItem_NonPositiveQuantity(t *testing.T) {
	// The guard fires before the querier is touched, so nil is fine.
	for _, qty := range []float64{-1, 0} {
		err := addRecipeItem(context.Background(), nil, RecipeItem{Quantity: qty})
		require.Error(t, err, "qty=%v", qty)
		assert.True(t, errors.Is(err, domainerr.ErrValidation), "want ValidationError, got %v", err)
		assert.Contains(t, err.Error(), "greater than zero")
	}
}
