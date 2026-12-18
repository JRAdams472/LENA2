package bff

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/JRAdams472/LENA2/internal/analytics"
	"github.com/JRAdams472/LENA2/internal/bff/mock"
	"github.com/JRAdams472/LENA2/internal/inventory"
	"github.com/JRAdams472/LENA2/internal/platform/domainerr"
	"github.com/JRAdams472/LENA2/internal/testutil"
)

var errInvBoom = errors.New("boom")

const invTestEmail = "inv@example.com"

func invCtx() context.Context {
	return testutil.WithAdmin(context.Background(), 7, invTestEmail)
}

func invUserCtx() context.Context {
	return testutil.WithUser(context.Background(), 7, invTestEmail)
}

func invStrPtr(s string) *string { return &s }
func invBoolPtr(b bool) *bool    { return &b }

func newInvMock(t *testing.T) *mock.MockInventoryService {
	t.Helper()
	return mock.NewMockInventoryService(gomock.NewController(t))
}

func TestResolver_Inventory_Brand(t *testing.T) {
	t.Run("happy path", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetBrandByID(gomock.Any(), int64(3)).Return(inventory.Brand{BrandID: 3, Name: "Acme"}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.Brand(invCtx(), struct{ ID graphql.ID }{ID: "3"})
		require.NoError(t, err)
		assert.Equal(t, graphql.ID("3"), res.ID())
		assert.Equal(t, "Acme", res.Name())
	})

	t.Run("unauthorized", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.Brand(context.Background(), struct{ ID graphql.ID }{ID: "3"})
		require.ErrorContains(t, err, "unauthorized")
	})

	t.Run("invalid id", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.Brand(invCtx(), struct{ ID graphql.ID }{ID: "abc"})
		require.Error(t, err)
	})

	t.Run("service error", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetBrandByID(gomock.Any(), int64(3)).Return(inventory.Brand{}, errInvBoom)
		r := &Resolver{InventoryService: inv}
		_, err := r.Brand(invCtx(), struct{ ID graphql.ID }{ID: "3"})
		require.ErrorIs(t, err, errInvBoom)
	})
}

func TestResolver_Inventory_Brands(t *testing.T) {
	type pageArgs = struct {
		Page     int32
		PageSize int32
	}

	t.Run("happy path", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().ListBrandsVisible(gomock.Any(), int64(7), int32(25), int32(0)).Return([]inventory.Brand{
			{BrandID: 1, Name: "Acme", Status: inventory.BrandStatusApproved},
			{BrandID: 2, Name: "Beta", Status: inventory.BrandStatusApproved},
		}, nil)
		inv.EXPECT().CountBrandsVisible(gomock.Any(), int64(7)).Return(int64(2), nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.Brands(invCtx(), pageArgs{Page: 1, PageSize: 25})
		require.NoError(t, err)
		require.Len(t, res.Items(), 2)
		assert.Equal(t, graphql.ID("1"), res.Items()[0].ID())
		assert.Equal(t, "Acme", res.Items()[0].Name())
		assert.Equal(t, graphql.ID("2"), res.Items()[1].ID())
		assert.Equal(t, int32(2), res.PageInfo().TotalCount())
	})

	t.Run("unauthorized", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.Brands(context.Background(), pageArgs{})
		require.ErrorContains(t, err, "unauthorized")
	})

	t.Run("service error", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().ListBrandsVisible(gomock.Any(), int64(7), int32(25), int32(0)).Return(nil, errInvBoom)
		r := &Resolver{InventoryService: inv}
		_, err := r.Brands(invCtx(), pageArgs{Page: 1, PageSize: 25})
		require.ErrorIs(t, err, errInvBoom)
	})
}

func TestResolver_Inventory_Category(t *testing.T) {
	t.Run("happy path", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetCategoryByID(gomock.Any(), int64(4)).Return(inventory.Category{
			CategoryID: 4, Name: "Produce", Description: "Fresh",
		}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.Category(invCtx(), struct{ ID graphql.ID }{ID: "4"})
		require.NoError(t, err)
		assert.Equal(t, graphql.ID("4"), res.ID())
		assert.Equal(t, "Produce", res.Name())
		require.NotNil(t, res.Description())
		assert.Equal(t, "Fresh", *res.Description())
	})

	t.Run("nil description", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetCategoryByID(gomock.Any(), int64(4)).Return(inventory.Category{CategoryID: 4, Name: "Produce"}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.Category(invCtx(), struct{ ID graphql.ID }{ID: "4"})
		require.NoError(t, err)
		assert.Nil(t, res.Description())
	})

	t.Run("unauthorized", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.Category(context.Background(), struct{ ID graphql.ID }{ID: "4"})
		require.ErrorContains(t, err, "unauthorized")
	})
}

func TestResolver_Inventory_Categories(t *testing.T) {
	inv := newInvMock(t)
	inv.EXPECT().ListCategories(gomock.Any()).Return([]inventory.Category{
		{CategoryID: 1, Name: "Produce"},
	}, nil)
	r := &Resolver{InventoryService: inv}
	res, err := r.Categories(invCtx())
	require.NoError(t, err)
	require.Len(t, res, 1)
	assert.Equal(t, graphql.ID("1"), res[0].ID())
	assert.Equal(t, "Produce", res[0].Name())

	_, err = r.Categories(context.Background())
	require.ErrorContains(t, err, "unauthorized")
}

func TestResolver_Inventory_FlavorProfiles(t *testing.T) {
	inv := newInvMock(t)
	inv.EXPECT().ListFlavorProfiles(gomock.Any()).Return([]inventory.FlavorProfile{
		{FlavorID: 9, Name: "Spicy", IsActive: true},
	}, nil)
	r := &Resolver{InventoryService: inv}
	res, err := r.FlavorProfiles(invCtx())
	require.NoError(t, err)
	require.Len(t, res, 1)
	assert.Equal(t, graphql.ID("9"), res[0].ID())
	assert.Equal(t, "Spicy", res[0].Name())
	assert.True(t, res[0].IsActive())

	_, err = r.FlavorProfiles(context.Background())
	require.ErrorContains(t, err, "unauthorized")
}

func TestResolver_Inventory_NutrientTypes(t *testing.T) {
	inv := newInvMock(t)
	inv.EXPECT().ListNutrientTypes(gomock.Any()).Return([]inventory.NutrientType{
		{NutrientID: 2, Name: "Sodium", Unit: "mg"},
	}, nil)
	r := &Resolver{InventoryService: inv}
	res, err := r.NutrientTypes(invCtx())
	require.NoError(t, err)
	require.Len(t, res, 1)
	assert.Equal(t, graphql.ID("2"), res[0].ID())
	assert.Equal(t, "Sodium", res[0].Name())
	assert.Equal(t, "mg", res[0].Unit())

	_, err = r.NutrientTypes(context.Background())
	require.ErrorContains(t, err, "unauthorized")
}

func TestResolver_Inventory_Item(t *testing.T) {
	t.Run("happy path", func(t *testing.T) {
		brandID := int64(8)
		inv := newInvMock(t)
		inv.EXPECT().GetItemByID(gomock.Any(), int64(5)).Return(inventory.Item{
			ItemID: 5, Name: "Milk", BrandID: &brandID, Upc12: "012345678901",
			CategoryID: 2, UnitID: 9,
		}, nil)
		inv.EXPECT().GetUnitByID(gomock.Any(), int64(9)).Return(inventory.Unit{UnitID: 9, Name: "gallon"}, nil)
		inv.EXPECT().GetBrandByID(gomock.Any(), int64(8)).Return(inventory.Brand{BrandID: 8, Name: "DairyCo"}, nil)
		inv.EXPECT().GetCategoryByID(gomock.Any(), int64(2)).Return(inventory.Category{CategoryID: 2, Name: "Dairy"}, nil)
		inv.EXPECT().ListFoodNutrientsByItem(gomock.Any(), int64(5)).Return([]inventory.FoodNutrient{
			{NutrientID: 1, Name: "Calcium", Unit: "mg", Amount: 300},
		}, nil)
		inv.EXPECT().ListFoodFlavorsByItem(gomock.Any(), int64(5)).Return([]inventory.FoodFlavor{
			{FlavorID: 4, Name: "Sweet", Intensity: 2},
		}, nil)

		r := &Resolver{InventoryService: inv}
		res, err := r.Item(invCtx(), struct{ ID graphql.ID }{ID: "5"})
		require.NoError(t, err)
		ctx := invCtx()
		assert.Equal(t, graphql.ID("5"), res.ID())
		assert.Equal(t, "Milk", res.Name())
		require.NotNil(t, res.Upc12())
		assert.Equal(t, "012345678901", *res.Upc12())
		assert.Nil(t, res.Upc14())
		unit, err := res.Unit(ctx)
		require.NoError(t, err)
		assert.Equal(t, "gallon", unit)

		brand, err := res.Brand(ctx)
		require.NoError(t, err)
		assert.Equal(t, "DairyCo", brand.Name())

		cat, err := res.Category(ctx)
		require.NoError(t, err)
		assert.Equal(t, "Dairy", cat.Name())

		nutrients, err := res.Nutrients(ctx)
		require.NoError(t, err)
		require.Len(t, nutrients, 1)
		assert.Equal(t, 300.0, nutrients[0].Amount())
		nt, err := nutrients[0].Nutrient(ctx)
		require.NoError(t, err)
		assert.Equal(t, "Calcium", nt.Name())

		flavors, err := res.Flavors(ctx)
		require.NoError(t, err)
		require.Len(t, flavors, 1)
		assert.Equal(t, int32(2), flavors[0].Intensity())
		fp, err := flavors[0].Flavor(ctx)
		require.NoError(t, err)
		assert.Equal(t, "Sweet", fp.Name())
	})

	t.Run("no brand", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetItemByID(gomock.Any(), int64(5)).Return(inventory.Item{ItemID: 5, Name: "Milk", CategoryID: 2}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.Item(invCtx(), struct{ ID graphql.ID }{ID: "5"})
		require.NoError(t, err)
		brand, err := res.Brand(invCtx())
		require.NoError(t, err)
		assert.Nil(t, brand)
	})

	t.Run("unauthorized", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.Item(context.Background(), struct{ ID graphql.ID }{ID: "5"})
		require.ErrorContains(t, err, "unauthorized")
	})

	t.Run("invalid id", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.Item(invCtx(), struct{ ID graphql.ID }{ID: "abc"})
		require.Error(t, err)
	})
}

func TestResolver_Inventory_Items(t *testing.T) {
	type pageArgs = struct {
		Page          int32
		PageSize      int32
		Search        *string
		BrandID       *graphql.ID
		Sort          *string
		SortDesc      *bool
		IncludeLegacy *bool
	}

	t.Run("happy path", func(t *testing.T) {
		inv := newInvMock(t)
		up := mock.NewMockUserPrefsService(gomock.NewController(t))
		inv.EXPECT().SearchItems(gomock.Any(), int64(7), "", (*int64)(nil), inventory.RankParams{FavoriteIDs: []int64{2}}, "", false, false, int32(10), int32(10)).Return([]inventory.Item{
			{ItemID: 1, Name: "Milk"},
			{ItemID: 2, Name: "Eggs"},
		}, nil)
		inv.EXPECT().CountSearchItems(gomock.Any(), int64(7), "", (*int64)(nil), false).Return(int64(5), nil)
		up.EXPECT().ListFavoriteItemIDs(gomock.Any(), int64(7)).Return([]int64{2}, nil)
		inv.EXPECT().GetCategoriesByIDs(gomock.Any(), []int64{0}).Return(nil, nil)
		inv.EXPECT().ListFoodNutrientsByItems(gomock.Any(), []int64{1, 2}).Return(nil, nil)
		inv.EXPECT().ListFoodFlavorsByItems(gomock.Any(), []int64{1, 2}).Return(nil, nil)
		inv.EXPECT().ResolveItemIngredients(gomock.Any(), int64(7), []int64{1, 2}).Return(map[int64]*int64{1: nil, 2: nil}, nil)
		inv.EXPECT().ListItemAllergensByItems(gomock.Any(), []int64{1, 2}).Return(nil, nil)
		r := &Resolver{InventoryService: inv, UserPrefsService: up}
		res, err := r.Items(invCtx(), pageArgs{Page: 2, PageSize: 10})
		require.NoError(t, err)
		require.Len(t, res.Items(), 2)
		assert.Equal(t, graphql.ID("1"), res.Items()[0].ID())
		pi := res.PageInfo()
		assert.Equal(t, int32(2), pi.PageNumber())
		assert.Equal(t, int32(10), pi.PageSize())
		assert.Equal(t, int32(5), pi.TotalCount())
	})

	t.Run("clamps page and page size", func(t *testing.T) {
		inv := newInvMock(t)
		up := mock.NewMockUserPrefsService(gomock.NewController(t))
		up.EXPECT().ListFavoriteItemIDs(gomock.Any(), int64(7)).Return(nil, nil)
		inv.EXPECT().SearchItems(gomock.Any(), int64(7), "", (*int64)(nil), inventory.RankParams{}, "", false, false, int32(100), int32(0)).Return([]inventory.Item{}, nil)
		inv.EXPECT().CountSearchItems(gomock.Any(), int64(7), "", (*int64)(nil), false).Return(int64(0), nil)
		r := &Resolver{InventoryService: inv, UserPrefsService: up}
		res, err := r.Items(invCtx(), pageArgs{Page: 0, PageSize: 500})
		require.NoError(t, err)
		pi := res.PageInfo()
		assert.Equal(t, int32(1), pi.PageNumber())
		assert.Equal(t, int32(100), pi.PageSize())
		assert.Equal(t, int32(0), pi.TotalCount())
	})

	t.Run("unauthorized", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.Items(context.Background(), pageArgs{Page: 1, PageSize: 10})
		require.ErrorContains(t, err, "unauthorized")
	})

	t.Run("service error", func(t *testing.T) {
		inv := newInvMock(t)
		up := mock.NewMockUserPrefsService(gomock.NewController(t))
		up.EXPECT().ListFavoriteItemIDs(gomock.Any(), int64(7)).Return(nil, nil)
		inv.EXPECT().SearchItems(gomock.Any(), int64(7), "", (*int64)(nil), inventory.RankParams{}, "", false, false, int32(10), int32(0)).Return(nil, errInvBoom)
		r := &Resolver{InventoryService: inv, UserPrefsService: up}
		_, err := r.Items(invCtx(), pageArgs{Page: 1, PageSize: 10})
		require.ErrorIs(t, err, errInvBoom)
	})

	t.Run("passes search term through", func(t *testing.T) {
		inv := newInvMock(t)
		up := mock.NewMockUserPrefsService(gomock.NewController(t))
		up.EXPECT().ListFavoriteItemIDs(gomock.Any(), int64(7)).Return(nil, nil)
		inv.EXPECT().SearchItems(gomock.Any(), int64(7), "milk", (*int64)(nil), inventory.RankParams{}, "", false, false, int32(25), int32(0)).Return([]inventory.Item{}, nil)
		inv.EXPECT().CountSearchItems(gomock.Any(), int64(7), "milk", (*int64)(nil), false).Return(int64(0), nil)
		r := &Resolver{InventoryService: inv, UserPrefsService: up}
		res, err := r.Items(invCtx(), pageArgs{Page: 1, PageSize: 25, Search: invStrPtr("  milk  ")})
		require.NoError(t, err)
		assert.Equal(t, int32(0), res.PageInfo().TotalCount())
	})

	t.Run("passes brand id through", func(t *testing.T) {
		inv := newInvMock(t)
		up := mock.NewMockUserPrefsService(gomock.NewController(t))
		up.EXPECT().ListFavoriteItemIDs(gomock.Any(), int64(7)).Return(nil, nil)
		brand := int64(42)
		inv.EXPECT().SearchItems(gomock.Any(), int64(7), "", &brand, inventory.RankParams{}, "", false, false, int32(25), int32(0)).Return([]inventory.Item{}, nil)
		inv.EXPECT().CountSearchItems(gomock.Any(), int64(7), "", &brand, false).Return(int64(0), nil)
		r := &Resolver{InventoryService: inv, UserPrefsService: up}
		bid := graphql.ID("42")
		res, err := r.Items(invCtx(), pageArgs{Page: 1, PageSize: 25, BrandID: &bid})
		require.NoError(t, err)
		assert.Equal(t, int32(0), res.PageInfo().TotalCount())
	})

	t.Run("passes sort through", func(t *testing.T) {
		inv := newInvMock(t)
		up := mock.NewMockUserPrefsService(gomock.NewController(t))
		up.EXPECT().ListFavoriteItemIDs(gomock.Any(), int64(7)).Return(nil, nil)
		inv.EXPECT().SearchItems(gomock.Any(), int64(7), "", (*int64)(nil), inventory.RankParams{}, "name", true, false, int32(25), int32(0)).Return([]inventory.Item{}, nil)
		inv.EXPECT().CountSearchItems(gomock.Any(), int64(7), "", (*int64)(nil), false).Return(int64(0), nil)
		r := &Resolver{InventoryService: inv, UserPrefsService: up}
		res, err := r.Items(invCtx(), pageArgs{Page: 1, PageSize: 25, Sort: invStrPtr("name"), SortDesc: invBoolPtr(true)})
		require.NoError(t, err)
		assert.Equal(t, int32(0), res.PageInfo().TotalCount())
	})

	t.Run("rejects unknown sort key", func(t *testing.T) {
		inv := newInvMock(t)
		r := &Resolver{InventoryService: inv}
		_, err := r.Items(invCtx(), pageArgs{Page: 1, PageSize: 25, Sort: invStrPtr("brand")})
		require.ErrorContains(t, err, `sort "brand" is not supported`)
	})
}

func TestResolver_Inventory_CreateBrand(t *testing.T) {
	inv := newInvMock(t)
	inv.EXPECT().CreateBrand(gomock.Any(), "Acme", gomock.Any()).Return(inventory.Brand{BrandID: 1, Name: "Acme", Status: inventory.BrandStatusApproved}, nil)
	r := &Resolver{InventoryService: inv}
	res, err := r.CreateBrand(invCtx(), struct{ Input createBrandInput }{Input: createBrandInput{Name: "Acme"}})
	require.NoError(t, err)
	assert.Equal(t, graphql.ID("1"), res.ID())
	assert.Equal(t, "Acme", res.Name())

	_, err = r.CreateBrand(context.Background(), struct{ Input createBrandInput }{Input: createBrandInput{Name: "X"}})
	require.ErrorContains(t, err, "unauthorized")
}

func TestResolver_Inventory_UpdateBrand(t *testing.T) {
	type args = struct {
		ID    graphql.ID
		Input updateBrandInput
	}

	inv := newInvMock(t)
	inv.EXPECT().UpdateBrand(gomock.Any(), int64(1), "NewName", gomock.Any()).Return(inventory.Brand{BrandID: 1, Name: "NewName"}, nil)
	r := &Resolver{InventoryService: inv}
	res, err := r.UpdateBrand(invCtx(), args{ID: "1", Input: updateBrandInput{Name: "NewName"}})
	require.NoError(t, err)
	assert.Equal(t, "NewName", res.Name())

	_, err = r.UpdateBrand(context.Background(), args{ID: "1"})
	require.ErrorContains(t, err, "unauthorized")

	_, err = r.UpdateBrand(invCtx(), args{ID: "abc"})
	require.Error(t, err)
}

func TestResolver_Inventory_DeleteBrand(t *testing.T) {
	inv := newInvMock(t)
	inv.EXPECT().DeleteBrand(gomock.Any(), int64(1)).Return(nil)
	r := &Resolver{InventoryService: inv}
	ok, err := r.DeleteBrand(invCtx(), struct{ ID graphql.ID }{ID: "1"})
	require.NoError(t, err)
	assert.True(t, ok)

	_, err = r.DeleteBrand(context.Background(), struct{ ID graphql.ID }{ID: "1"})
	require.ErrorContains(t, err, "unauthorized")
}

func TestResolver_Inventory_CreateCategory(t *testing.T) {
	inv := newInvMock(t)
	inv.EXPECT().CreateCategory(gomock.Any(), "Produce", "Fresh", true, invTestEmail).
		Return(inventory.Category{CategoryID: 2, Name: "Produce", Description: "Fresh", IsProtein: true}, nil)
	r := &Resolver{InventoryService: inv}
	res, err := r.CreateCategory(invCtx(), struct{ Input createCategoryInput }{
		Input: createCategoryInput{Name: "Produce", Description: invStrPtr("Fresh"), IsProtein: invBoolPtr(true)},
	})
	require.NoError(t, err)
	assert.Equal(t, graphql.ID("2"), res.ID())
	require.NotNil(t, res.Description())
	assert.Equal(t, "Fresh", *res.Description())

	_, err = r.CreateCategory(context.Background(), struct{ Input createCategoryInput }{})
	require.ErrorContains(t, err, "unauthorized")
}

func TestResolver_Inventory_UpdateCategory(t *testing.T) {
	type args = struct {
		ID    graphql.ID
		Input updateCategoryInput
	}

	inv := newInvMock(t)
	inv.EXPECT().GetCategoryByID(gomock.Any(), int64(2)).
		Return(inventory.Category{CategoryID: 2, Name: "Old", Description: "Desc", IsActive: true}, nil)
	inv.EXPECT().UpdateCategory(gomock.Any(), int64(2), "New", "Desc", false, true, invTestEmail).
		Return(inventory.Category{CategoryID: 2, Name: "New", Description: "Desc", IsProtein: true}, nil)
	r := &Resolver{InventoryService: inv}
	res, err := r.UpdateCategory(invCtx(), args{
		ID:    "2",
		Input: updateCategoryInput{Name: invStrPtr("New"), IsActive: invBoolPtr(false), IsProtein: invBoolPtr(true)},
	})
	require.NoError(t, err)
	assert.Equal(t, "New", res.Name())

	_, err = r.UpdateCategory(context.Background(), args{ID: "2"})
	require.ErrorContains(t, err, "unauthorized")
}

func TestResolver_Inventory_DeleteCategory(t *testing.T) {
	inv := newInvMock(t)
	inv.EXPECT().DeleteCategory(gomock.Any(), int64(2)).Return(nil)
	r := &Resolver{InventoryService: inv}
	ok, err := r.DeleteCategory(invCtx(), struct{ ID graphql.ID }{ID: "2"})
	require.NoError(t, err)
	assert.True(t, ok)
}

func TestResolver_Inventory_CreateItem(t *testing.T) {
	inv := newInvMock(t)
	brandID := graphql.ID("8")
	expected := inventory.Item{
		Name: "Milk", BrandID: invInt64Ptr(8), Upc12: "0123", CategoryID: 2,
		UnitID: 9, NetWeight: invFloat64Ptr(32), IsMetric: false,
	}
	inv.EXPECT().GetUnitByName(gomock.Any(), "gal").Return(inventory.Unit{UnitID: 9, Name: "gallon"}, nil).AnyTimes()
	inv.EXPECT().CreateItem(gomock.Any(), expected, invTestEmail).
		Return(inventory.Item{ItemID: 5, Name: "Milk", BrandID: invInt64Ptr(8), CategoryID: 2, UnitID: 9, NetWeight: invFloat64Ptr(32), IsMetric: false}, nil)
	r := &Resolver{InventoryService: inv}
	res, err := r.CreateItem(invCtx(), struct{ Input createItemInput }{
		Input: createItemInput{
			Name: "Milk", BrandID: &brandID, Upc12: invStrPtr("0123"),
			CategoryID: "2", Unit: "gal",
			NetWeight: invFloat64Ptr(32), IsMetric: invBoolPtr(false),
		},
	})
	require.NoError(t, err)
	assert.Equal(t, graphql.ID("5"), res.ID())
	assert.Equal(t, "Milk", res.Name())

	_, err = r.CreateItem(context.Background(), struct{ Input createItemInput }{})
	require.ErrorContains(t, err, "unauthorized")

	_, err = r.CreateItem(invUserCtx(), struct{ Input createItemInput }{
		Input: createItemInput{Name: "Milk", CategoryID: "2"},
	})
	require.ErrorContains(t, err, "forbidden")

	_, err = r.CreateItem(invCtx(), struct{ Input createItemInput }{
		Input: createItemInput{Name: "Milk", CategoryID: "abc"},
	})
	require.Error(t, err)

}

func invInt64Ptr(v int64) *int64       { return &v }
func invFloat64Ptr(v float64) *float64 { return &v }

func TestResolver_Inventory_UpdateItem(t *testing.T) {
	type args = struct {
		ID    graphql.ID
		Input updateItemInput
	}

	inv := newInvMock(t)
	inv.EXPECT().GetItemByID(gomock.Any(), int64(5)).
		Return(inventory.Item{ItemID: 5, Name: "Old", CategoryID: 2, UnitID: 9}, nil)
	inv.EXPECT().UpdateItem(gomock.Any(), int64(5), inventory.Item{
		Name: "New", CategoryID: 2, UnitID: 9,
	}, invTestEmail).Return(nil)
	inv.EXPECT().GetItemByID(gomock.Any(), int64(5)).
		Return(inventory.Item{ItemID: 5, Name: "New", CategoryID: 2, UnitID: 9}, nil)
	r := &Resolver{InventoryService: inv}
	res, err := r.UpdateItem(invCtx(), args{ID: "5", Input: updateItemInput{Name: invStrPtr("New")}})
	require.NoError(t, err)
	assert.Equal(t, "New", res.Name())

	_, err = r.UpdateItem(context.Background(), args{ID: "5"})
	require.ErrorContains(t, err, "unauthorized")

	_, err = r.UpdateItem(invCtx(), args{ID: "abc"})
	require.Error(t, err)
}

func TestResolver_Inventory_DeleteItem(t *testing.T) {
	inv := newInvMock(t)
	inv.EXPECT().DeleteItem(gomock.Any(), int64(5)).Return(nil)
	r := &Resolver{InventoryService: inv}
	ok, err := r.DeleteItem(invCtx(), struct{ ID graphql.ID }{ID: "5"})
	require.NoError(t, err)
	assert.True(t, ok)

	_, err = r.DeleteItem(context.Background(), struct{ ID graphql.ID }{ID: "5"})
	require.ErrorContains(t, err, "unauthorized")
}

func TestResolver_Inventory_FlavorProfileMutations(t *testing.T) {
	type updateArgs = struct {
		ID    graphql.ID
		Input updateFlavorProfileInput
	}

	t.Run("create", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().CreateFlavorProfile(gomock.Any(), "Spicy", invTestEmail).
			Return(inventory.FlavorProfile{FlavorID: 9, Name: "Spicy", IsActive: true}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.CreateFlavorProfile(invCtx(), struct{ Input createFlavorProfileInput }{
			Input: createFlavorProfileInput{Name: "Spicy"},
		})
		require.NoError(t, err)
		assert.Equal(t, graphql.ID("9"), res.ID())
		assert.True(t, res.IsActive())
	})

	t.Run("update", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetFlavorProfileByID(gomock.Any(), int64(9)).
			Return(inventory.FlavorProfile{FlavorID: 9, Name: "Spicy", IsActive: true}, nil)
		inv.EXPECT().UpdateFlavorProfile(gomock.Any(), int64(9), "Mild", false, invTestEmail).
			Return(inventory.FlavorProfile{FlavorID: 9, Name: "Mild"}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.UpdateFlavorProfile(invCtx(), updateArgs{
			ID:    "9",
			Input: updateFlavorProfileInput{Name: invStrPtr("Mild"), IsActive: invBoolPtr(false)},
		})
		require.NoError(t, err)
		assert.Equal(t, "Mild", res.Name())
	})

	t.Run("delete", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().DeleteFlavorProfile(gomock.Any(), int64(9)).Return(nil)
		r := &Resolver{InventoryService: inv}
		ok, err := r.DeleteFlavorProfile(invCtx(), struct{ ID graphql.ID }{ID: "9"})
		require.NoError(t, err)
		assert.True(t, ok)
	})

	t.Run("unauthorized", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.CreateFlavorProfile(context.Background(), struct{ Input createFlavorProfileInput }{})
		require.ErrorContains(t, err, "unauthorized")
		_, err = r.UpdateFlavorProfile(context.Background(), updateArgs{ID: "9"})
		require.ErrorContains(t, err, "unauthorized")
		_, err = r.DeleteFlavorProfile(context.Background(), struct{ ID graphql.ID }{ID: "9"})
		require.ErrorContains(t, err, "unauthorized")
	})
}

func TestResolver_Inventory_NutrientTypeMutations(t *testing.T) {
	type updateArgs = struct {
		ID    graphql.ID
		Input updateNutrientTypeInput
	}

	t.Run("create", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().CreateNutrientType(gomock.Any(), "Sodium", "mg").
			Return(inventory.NutrientType{NutrientID: 2, Name: "Sodium", Unit: "mg"}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.CreateNutrientType(invCtx(), struct{ Input createNutrientTypeInput }{
			Input: createNutrientTypeInput{Name: "Sodium", Unit: "mg"},
		})
		require.NoError(t, err)
		assert.Equal(t, graphql.ID("2"), res.ID())
		assert.Equal(t, "mg", res.Unit())
	})

	t.Run("update", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetNutrientTypeByID(gomock.Any(), int64(2)).
			Return(inventory.NutrientType{NutrientID: 2, Name: "Sodium", Unit: "mg"}, nil)
		inv.EXPECT().UpdateNutrientType(gomock.Any(), int64(2), "Sodium", "g").
			Return(inventory.NutrientType{NutrientID: 2, Name: "Sodium", Unit: "g"}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.UpdateNutrientType(invCtx(), updateArgs{
			ID:    "2",
			Input: updateNutrientTypeInput{Unit: invStrPtr("g")},
		})
		require.NoError(t, err)
		assert.Equal(t, "g", res.Unit())
	})

	t.Run("delete", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().DeleteNutrientType(gomock.Any(), int64(2)).Return(nil)
		r := &Resolver{InventoryService: inv}
		ok, err := r.DeleteNutrientType(invCtx(), struct{ ID graphql.ID }{ID: "2"})
		require.NoError(t, err)
		assert.True(t, ok)
	})

	t.Run("unauthorized", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.CreateNutrientType(context.Background(), struct{ Input createNutrientTypeInput }{})
		require.ErrorContains(t, err, "unauthorized")
		_, err = r.UpdateNutrientType(context.Background(), updateArgs{ID: "2"})
		require.ErrorContains(t, err, "unauthorized")
		_, err = r.DeleteNutrientType(context.Background(), struct{ ID graphql.ID }{ID: "2"})
		require.ErrorContains(t, err, "unauthorized")
	})
}

func TestResolver_Inventory_FoodNutrientMutations(t *testing.T) {
	type removeArgs = struct {
		ItemID     graphql.ID
		NutrientID graphql.ID
	}

	approvedItem := inventory.Item{ItemID: 5, Status: inventory.ItemStatusApproved}

	t.Run("add", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetItemByID(gomock.Any(), int64(5)).Return(approvedItem, nil)
		inv.EXPECT().CreateFoodNutrient(gomock.Any(), int64(5), int64(2), 300.0, invTestEmail).
			Return(inventory.FoodNutrient{NutrientID: 2, Name: "Sodium", Unit: "mg", Amount: 300}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.AddFoodNutrient(invCtx(), struct{ Input addFoodNutrientInput }{
			Input: addFoodNutrientInput{ItemID: "5", NutrientID: "2", Amount: 300},
		})
		require.NoError(t, err)
		assert.Equal(t, 300.0, res.Amount())
		nt, err := res.Nutrient(invCtx())
		require.NoError(t, err)
		assert.Equal(t, graphql.ID("2"), nt.ID())
		assert.Equal(t, "Sodium", nt.Name())
	})

	t.Run("remove", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetItemByID(gomock.Any(), int64(5)).Return(approvedItem, nil)
		inv.EXPECT().DeleteFoodNutrient(gomock.Any(), int64(5), int64(2)).Return(nil)
		r := &Resolver{InventoryService: inv}
		ok, err := r.RemoveFoodNutrient(invCtx(), removeArgs{ItemID: "5", NutrientID: "2"})
		require.NoError(t, err)
		assert.True(t, ok)
	})

	t.Run("service error", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetItemByID(gomock.Any(), int64(5)).Return(approvedItem, nil)
		inv.EXPECT().DeleteFoodNutrient(gomock.Any(), int64(5), int64(2)).Return(errInvBoom)
		r := &Resolver{InventoryService: inv}
		ok, err := r.RemoveFoodNutrient(invCtx(), removeArgs{ItemID: "5", NutrientID: "2"})
		require.ErrorIs(t, err, errInvBoom)
		assert.False(t, ok)
	})

	t.Run("unauthorized and invalid ids", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.AddFoodNutrient(context.Background(), struct{ Input addFoodNutrientInput }{})
		require.ErrorContains(t, err, "unauthorized")
		_, err = r.RemoveFoodNutrient(context.Background(), removeArgs{ItemID: "5", NutrientID: "2"})
		require.ErrorContains(t, err, "unauthorized")
		_, err = r.AddFoodNutrient(invCtx(), struct{ Input addFoodNutrientInput }{
			Input: addFoodNutrientInput{ItemID: "abc", NutrientID: "2"},
		})
		require.Error(t, err)
	})
}

func TestResolver_Inventory_FoodFlavorMutations(t *testing.T) {
	type removeArgs = struct {
		ItemID   graphql.ID
		FlavorID graphql.ID
	}
	approvedItem := inventory.Item{ItemID: 5, Status: inventory.ItemStatusApproved}

	t.Run("add", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetItemByID(gomock.Any(), int64(5)).Return(approvedItem, nil)
		inv.EXPECT().CreateFoodFlavor(gomock.Any(), int64(5), int64(9), int16(3), invTestEmail).
			Return(inventory.FoodFlavor{FlavorID: 9, Name: "Spicy", Intensity: 3}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.AddFoodFlavor(invCtx(), struct{ Input addFoodFlavorInput }{
			Input: addFoodFlavorInput{ItemID: "5", FlavorID: "9", Intensity: 3},
		})
		require.NoError(t, err)
		assert.Equal(t, int32(3), res.Intensity())
		f, err := res.Flavor(invCtx())
		require.NoError(t, err)
		assert.Equal(t, "Spicy", f.Name())
	})

	t.Run("remove", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetItemByID(gomock.Any(), int64(5)).Return(approvedItem, nil)
		inv.EXPECT().DeleteFoodFlavor(gomock.Any(), int64(5), int64(9)).Return(nil)
		r := &Resolver{InventoryService: inv}
		ok, err := r.RemoveFoodFlavor(invCtx(), removeArgs{ItemID: "5", FlavorID: "9"})
		require.NoError(t, err)
		assert.True(t, ok)
	})

	t.Run("unauthorized and invalid ids", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.AddFoodFlavor(context.Background(), struct{ Input addFoodFlavorInput }{})
		require.ErrorContains(t, err, "unauthorized")
		_, err = r.RemoveFoodFlavor(context.Background(), removeArgs{ItemID: "5", FlavorID: "9"})
		require.ErrorContains(t, err, "unauthorized")
		_, err = r.RemoveFoodFlavor(invCtx(), removeArgs{ItemID: "5", FlavorID: "abc"})
		require.Error(t, err)
	})
}

func TestResolver_Inventory_Ingredient(t *testing.T) {
	t.Run("happy path", func(t *testing.T) {
		catID := int64(4)
		inv := newInvMock(t)
		unitID := int64(10)
		inv.EXPECT().GetIngredientByID(gomock.Any(), int64(9)).Return(inventory.Ingredient{
			IngredientID: 9, Name: "All-Purpose Flour", CategoryID: &catID,
			DefaultUnitID: &unitID, IsActive: true,
		}, nil)
		inv.EXPECT().GetUnitByID(gomock.Any(), int64(10)).Return(inventory.Unit{UnitID: 10, Name: "gram"}, nil)
		inv.EXPECT().GetCategoryByID(gomock.Any(), int64(4)).Return(inventory.Category{
			CategoryID: 4, Name: "Baking",
		}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.Ingredient(invCtx(), struct{ ID graphql.ID }{ID: "9"})
		require.NoError(t, err)
		assert.Equal(t, graphql.ID("9"), res.ID())
		assert.Equal(t, "All-Purpose Flour", res.Name())
		du, err := res.DefaultUnit(invCtx())
		require.NoError(t, err)
		require.NotNil(t, du)
		assert.Equal(t, "gram", *du)
		assert.True(t, res.IsActive())
		cat, err := res.Category(invCtx())
		require.NoError(t, err)
		assert.Equal(t, "Baking", cat.Name())
	})

	t.Run("nil category and unit", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetIngredientByID(gomock.Any(), int64(9)).Return(inventory.Ingredient{
			IngredientID: 9, Name: "Flour", IsActive: true,
		}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.Ingredient(invCtx(), struct{ ID graphql.ID }{ID: "9"})
		require.NoError(t, err)
		du, err := res.DefaultUnit(invCtx())
		require.NoError(t, err)
		assert.Nil(t, du)
		cat, err := res.Category(invCtx())
		require.NoError(t, err)
		assert.Nil(t, cat)
	})

	t.Run("unauthorized", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.Ingredient(context.Background(), struct{ ID graphql.ID }{ID: "9"})
		require.ErrorContains(t, err, "unauthorized")
	})

	t.Run("invalid id", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.Ingredient(invCtx(), struct{ ID graphql.ID }{ID: "abc"})
		require.Error(t, err)
	})

	t.Run("service error", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetIngredientByID(gomock.Any(), int64(9)).Return(inventory.Ingredient{}, errInvBoom)
		r := &Resolver{InventoryService: inv}
		_, err := r.Ingredient(invCtx(), struct{ ID graphql.ID }{ID: "9"})
		require.ErrorIs(t, err, errInvBoom)
	})
}

func TestResolver_Inventory_Ingredients(t *testing.T) {
	t.Run("happy path", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().SearchIngredients(gomock.Any(), "", inventory.RankParams{}, "", false, int32(25), int32(0)).Return([]inventory.Ingredient{
			{IngredientID: 1, Name: "Flour", IsActive: true},
			{IngredientID: 2, Name: "Sugar", IsActive: true},
		}, nil)
		inv.EXPECT().CountSearchIngredients(gomock.Any(), "").Return(int64(42), nil)
		inv.EXPECT().ListIngredientAllergensByIngredients(gomock.Any(), []int64{1, 2}).Return(nil, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.Ingredients(invCtx(), struct {
			Page     int32
			PageSize int32
			Search   *string
			Sort     *string
			SortDesc *bool
		}{Page: 1, PageSize: 25})
		require.NoError(t, err)
		require.Len(t, res.Items(), 2)
		assert.Equal(t, int32(42), res.PageInfo().TotalCount())
	})

	t.Run("unauthorized", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.Ingredients(context.Background(), struct {
			Page     int32
			PageSize int32
			Search   *string
			Sort     *string
			SortDesc *bool
		}{Page: 1, PageSize: 25})
		require.ErrorContains(t, err, "unauthorized")
	})
}

func TestResolver_Inventory_IngredientMutations(t *testing.T) {
	t.Run("create", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetUnitByName(gomock.Any(), "g").Return(inventory.Unit{UnitID: 10, Name: "gram"}, nil)
		inv.EXPECT().CreateIngredient(gomock.Any(), inventory.Ingredient{
			Name:          "Flour",
			DefaultUnitID: invInt64Ptr(10),
			IsActive:      true,
		}, invTestEmail).Return(inventory.Ingredient{IngredientID: 9, Name: "Flour", IsActive: true}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.CreateIngredient(invCtx(), struct{ Input createIngredientInput }{
			Input: createIngredientInput{Name: "Flour", DefaultUnit: invStrPtr("g")},
		})
		require.NoError(t, err)
		assert.Equal(t, graphql.ID("9"), res.ID())
	})

	t.Run("update", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetIngredientByID(gomock.Any(), int64(9)).Return(inventory.Ingredient{
			IngredientID: 9, Name: "Flour", IsActive: true,
		}, nil)
		inv.EXPECT().UpdateIngredient(gomock.Any(), int64(9), inventory.Ingredient{
			Name:     "Bread Flour",
			IsActive: true,
		}, invTestEmail).Return(inventory.Ingredient{IngredientID: 9, Name: "Bread Flour", IsActive: true}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.UpdateIngredient(invCtx(), struct {
			ID    graphql.ID
			Input updateIngredientInput
		}{ID: "9", Input: updateIngredientInput{Name: invStrPtr("Bread Flour")}})
		require.NoError(t, err)
		assert.Equal(t, "Bread Flour", res.Name())
	})

	t.Run("delete", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().DeleteIngredient(gomock.Any(), int64(9)).Return(nil)
		r := &Resolver{InventoryService: inv}
		ok, err := r.DeleteIngredient(invCtx(), struct{ ID graphql.ID }{ID: "9"})
		require.NoError(t, err)
		assert.True(t, ok)
	})

	t.Run("forbidden for non-admin", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.CreateIngredient(invUserCtx(), struct{ Input createIngredientInput }{
			Input: createIngredientInput{Name: "Flour"},
		})
		require.ErrorContains(t, err, "forbidden")
		_, err = r.UpdateIngredient(invUserCtx(), struct {
			ID    graphql.ID
			Input updateIngredientInput
		}{ID: "9", Input: updateIngredientInput{}})
		require.ErrorContains(t, err, "forbidden")
		_, err = r.DeleteIngredient(invUserCtx(), struct{ ID graphql.ID }{ID: "9"})
		require.ErrorContains(t, err, "forbidden")
	})

	t.Run("unauthorized", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.CreateIngredient(context.Background(), struct{ Input createIngredientInput }{})
		require.ErrorContains(t, err, "unauthorized")
	})
}

func TestResolver_Inventory_IngredientLinking(t *testing.T) {
	t.Run("getOrCreateIngredient returns the normalized match", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetOrCreateIngredient(gomock.Any(), "Corn", (*int64)(nil), (*int64)(nil), invTestEmail).
			Return(inventory.Ingredient{IngredientID: 5, Name: "corn", IsActive: true}, inventory.IngredientCreateMeta{}, nil)
		r := &Resolver{InventoryService: inv}
		// Members may free-create; the service dedupes on normalized name.
		res, err := r.GetOrCreateIngredient(invUserCtx(), struct{ Input createIngredientInput }{
			Input: createIngredientInput{Name: "Corn"},
		})
		require.NoError(t, err)
		assert.Equal(t, graphql.ID("5"), res.ID())
		assert.Equal(t, "corn", res.Name())
	})

	t.Run("getOrCreateIngredient exposes creation metadata", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetOrCreateIngredient(gomock.Any(), "Amaranth", (*int64)(nil), (*int64)(nil), invTestEmail).
			Return(
				inventory.Ingredient{IngredientID: 9, Name: "amaranth", IsActive: true},
				inventory.IngredientCreateMeta{Created: true, NutritionAttached: true},
				nil,
			)
		r := &Resolver{InventoryService: inv}
		res, err := r.GetOrCreateIngredient(invUserCtx(), struct{ Input createIngredientInput }{
			Input: createIngredientInput{Name: "Amaranth"},
		})
		require.NoError(t, err)
		// The guided nutrition popup (P3) keys off these two fields.
		require.NotNil(t, res.JustCreated())
		assert.True(t, *res.JustCreated())
		require.NotNil(t, res.NutritionAttached())
		assert.True(t, *res.NutritionAttached())
	})

	t.Run("getOrCreateIngredient unauthorized", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.GetOrCreateIngredient(context.Background(), struct{ Input createIngredientInput }{
			Input: createIngredientInput{Name: "Corn"},
		})
		require.ErrorContains(t, err, "unauthorized")
	})

	t.Run("mergeIngredient repoints the source into the target", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().MergeIngredients(gomock.Any(), int64(3), int64(9)).Return(nil)
		r := &Resolver{InventoryService: inv}
		ok, err := r.MergeIngredient(invCtx(), struct {
			FromID graphql.ID
			IntoID graphql.ID
		}{FromID: "3", IntoID: "9"})
		require.NoError(t, err)
		assert.True(t, ok)
	})

	t.Run("mergeIngredient forbidden for non-admin", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.MergeIngredient(invUserCtx(), struct {
			FromID graphql.ID
			IntoID graphql.ID
		}{FromID: "3", IntoID: "9"})
		require.ErrorContains(t, err, "forbidden")
	})

	t.Run("setItemIngredient links then clears the catalog link", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().SetItemIngredient(gomock.Any(), int64(42), invInt64Ptr(7), invTestEmail).Return(nil)
		inv.EXPECT().SetItemIngredient(gomock.Any(), int64(42), (*int64)(nil), invTestEmail).Return(nil)
		r := &Resolver{InventoryService: inv}
		ok, err := r.SetItemIngredient(invCtx(), struct {
			ItemID       graphql.ID
			IngredientID *graphql.ID
		}{ItemID: "42", IngredientID: gqlIDPtr("7")})
		require.NoError(t, err)
		assert.True(t, ok)
		ok, err = r.SetItemIngredient(invCtx(), struct {
			ItemID       graphql.ID
			IngredientID *graphql.ID
		}{ItemID: "42"})
		require.NoError(t, err)
		assert.True(t, ok)
	})

	t.Run("setItemIngredient forbidden for non-admin", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.SetItemIngredient(invUserCtx(), struct {
			ItemID       graphql.ID
			IngredientID *graphql.ID
		}{ItemID: "42", IngredientID: gqlIDPtr("7")})
		require.ErrorContains(t, err, "forbidden")
	})

	t.Run("setHouseholdItemIngredient sets then clears the override", func(t *testing.T) {
		up := mock.NewMockUserPrefsService(gomock.NewController(t))
		up.EXPECT().SetItemIngredientOverride(gomock.Any(), int64(7), int64(42), int64(7), invTestEmail).Return(nil)
		up.EXPECT().ClearItemIngredientOverride(gomock.Any(), int64(7), int64(42)).Return(nil)
		r := &Resolver{UserPrefsService: up}
		ok, err := r.SetHouseholdItemIngredient(invUserCtx(), struct {
			ItemID       graphql.ID
			IngredientID *graphql.ID
		}{ItemID: "42", IngredientID: gqlIDPtr("7")})
		require.NoError(t, err)
		assert.True(t, ok)
		ok, err = r.SetHouseholdItemIngredient(invUserCtx(), struct {
			ItemID       graphql.ID
			IngredientID *graphql.ID
		}{ItemID: "42"})
		require.NoError(t, err)
		assert.True(t, ok)
	})
}

func TestResolver_ItemByUpc(t *testing.T) {
	type args = struct{ Code string }

	t.Run("upc12 found", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetItemByUpc(gomock.Any(), "012345678901", int64(7)).
			Return(inventory.Item{ItemID: 3, Name: "Milk", Status: inventory.ItemStatusApproved}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.ItemByUpc(invUserCtx(), args{Code: "012345678901"})
		require.NoError(t, err)
		require.NotNil(t, res)
		assert.Equal(t, graphql.ID("3"), res.ID())
	})

	t.Run("ean13 is padded to upc14", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetItemByUpc(gomock.Any(), "04012345678901", int64(7)).
			Return(inventory.Item{ItemID: 4, Name: "Bread", Status: inventory.ItemStatusApproved}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.ItemByUpc(invUserCtx(), args{Code: "4012345678901"})
		require.NoError(t, err)
		require.NotNil(t, res)
	})

	t.Run("upc14 found", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetItemByUpc(gomock.Any(), "12345678901234", int64(7)).
			Return(inventory.Item{ItemID: 5}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.ItemByUpc(invUserCtx(), args{Code: "12345678901234"})
		require.NoError(t, err)
		require.NotNil(t, res)
	})

	t.Run("not found returns nil", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetItemByUpc(gomock.Any(), "999999999999", int64(7)).
			Return(inventory.Item{}, fmt.Errorf("get item by upc: %w", domainerr.ErrNotFound))
		r := &Resolver{InventoryService: inv}
		res, err := r.ItemByUpc(invUserCtx(), args{Code: "999999999999"})
		require.NoError(t, err)
		assert.Nil(t, res)
	})

	t.Run("bad length returns nil", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		res, err := r.ItemByUpc(invUserCtx(), args{Code: "12345"})
		require.NoError(t, err)
		assert.Nil(t, res)
	})

	t.Run("non-digit input rejected", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.ItemByUpc(invUserCtx(), args{Code: "12A45678901"})
		require.ErrorContains(t, err, "digits")
	})

	t.Run("unauthorized", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.ItemByUpc(context.Background(), args{Code: "012345678901"})
		require.ErrorContains(t, err, "unauthorized")
	})
}

func TestResolver_PendingItems(t *testing.T) {
	type pageArgs = struct {
		Page     int32
		PageSize int32
	}

	t.Run("admin sees pending", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().ListPendingItems(gomock.Any(), int32(25), int32(0)).Return([]inventory.Item{
			{ItemID: 9, Name: "Scan Bar", Status: inventory.ItemStatusPending},
		}, nil)
		inv.EXPECT().CountPendingItems(gomock.Any()).Return(int64(1), nil)
		inv.EXPECT().GetCategoriesByIDs(gomock.Any(), []int64{0}).Return(nil, nil)
		inv.EXPECT().ListFoodNutrientsByItems(gomock.Any(), []int64{9}).Return(nil, nil)
		inv.EXPECT().ListFoodFlavorsByItems(gomock.Any(), []int64{9}).Return(nil, nil)
		// Admin browse resolves with household 0 — catalog link only.
		inv.EXPECT().ResolveItemIngredients(gomock.Any(), int64(0), []int64{9}).Return(map[int64]*int64{9: nil}, nil)
		inv.EXPECT().ListItemAllergensByItems(gomock.Any(), []int64{9}).Return(nil, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.PendingItems(invCtx(), pageArgs{Page: 1, PageSize: 25})
		require.NoError(t, err)
		require.Len(t, res.Items(), 1)
		assert.Equal(t, "pending", res.Items()[0].Status())
	})

	t.Run("forbidden for non-admin", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.PendingItems(invUserCtx(), pageArgs{Page: 1, PageSize: 25})
		require.ErrorContains(t, err, "forbidden")
	})
}

func TestResolver_SubmitItem(t *testing.T) {
	type args = struct{ Input createItemInput }

	t.Run("creates pending item", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetUnitByName(gomock.Any(), "each").Return(inventory.Unit{UnitID: 1, Name: "each"}, nil)
		inv.EXPECT().SubmitItem(gomock.Any(), gomock.Cond(func(it inventory.Item) bool {
			return it.Name == "Scan Bar" && it.Upc12 == "012345678901" && it.CategoryID == 3 && it.UnitID == 1 &&
				it.NetWeight != nil && *it.NetWeight == 16 && it.IsMetric == false
		}), int64(7), invTestEmail).Return(inventory.Item{
			ItemID:            21,
			Name:              "Scan Bar",
			Status:            inventory.ItemStatusPending,
			SubmittedByUserID: ptrInt64(7),
			NetWeight:         invFloat64Ptr(16),
			IsMetric:          false,
		}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.SubmitItem(invUserCtx(), args{Input: createItemInput{
			Name:       "Scan Bar",
			Upc12:      invStrPtr("012345678901"),
			CategoryID: "3",
			Unit:       "each",
			NetWeight:  invFloat64Ptr(16),
			IsMetric:   invBoolPtr(false),
		}})
		require.NoError(t, err)
		assert.Equal(t, graphql.ID("21"), res.ID())
		assert.Equal(t, "pending", res.Status())
		assert.True(t, res.SubmittedByMe(invUserCtx()))
	})

	t.Run("duplicate upc is a friendly error", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetUnitByName(gomock.Any(), "each").Return(inventory.Unit{UnitID: 1}, nil)
		inv.EXPECT().SubmitItem(gomock.Any(), gomock.Cond(func(i inventory.Item) bool {
			return i.Name == "Scan Bar" && i.UnitID == 1 && i.CategoryID == 3
		}), int64(7), invTestEmail).
			Return(inventory.Item{}, domainerr.ErrConflict)
		r := &Resolver{InventoryService: inv}
		_, err := r.SubmitItem(invUserCtx(), args{Input: createItemInput{
			Name:       "Scan Bar",
			CategoryID: "3",
			Unit:       "each",
			NetWeight:  invFloat64Ptr(16),
			IsMetric:   invBoolPtr(false),
		}})
		require.ErrorContains(t, err, "already exists")
	})

	t.Run("unauthorized", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.SubmitItem(context.Background(), args{})
		require.ErrorContains(t, err, "unauthorized")
	})
}

func TestResolver_ApproveRejectItem(t *testing.T) {
	type idArgs = struct{ ID graphql.ID }

	t.Run("approve marks approved", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().SetItemStatus(gomock.Any(), int64(9), inventory.ItemStatusApproved, int64(7), invTestEmail).Return(nil)
		inv.EXPECT().GetItemByID(gomock.Any(), int64(9)).Return(inventory.Item{ItemID: 9, Status: inventory.ItemStatusApproved}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.ApproveItem(invCtx(), idArgs{ID: "9"})
		require.NoError(t, err)
		assert.Equal(t, "approved", res.Status())
	})

	t.Run("reject marks rejected", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().SetItemStatus(gomock.Any(), int64(9), inventory.ItemStatusRejected, int64(7), invTestEmail).Return(nil)
		inv.EXPECT().GetItemByID(gomock.Any(), int64(9)).Return(inventory.Item{ItemID: 9, Status: inventory.ItemStatusRejected}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.RejectItem(invCtx(), idArgs{ID: "9"})
		require.NoError(t, err)
		assert.Equal(t, "rejected", res.Status())
	})

	t.Run("forbidden for non-admin", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.ApproveItem(invUserCtx(), idArgs{ID: "9"})
		require.ErrorContains(t, err, "forbidden")
		_, err = r.RejectItem(invUserCtx(), idArgs{ID: "9"})
		require.ErrorContains(t, err, "forbidden")
	})
}

func TestResolver_SetItemNutrients(t *testing.T) {
	type args = struct {
		ItemID  graphql.ID
		Entries []itemNutrientEntryInput
	}
	pendingMine := inventory.Item{
		ItemID:            11,
		Status:            inventory.ItemStatusPending,
		SubmittedByUserID: ptrInt64(7),
	}

	t.Run("creator sets nutrients on pending item", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetItemByID(gomock.Any(), int64(11)).Return(pendingMine, nil)
		inv.EXPECT().SetItemNutrients(gomock.Any(), int64(11), []inventory.NutrientEntry{
			{NutrientID: 2, Amount: 12.5},
		}, invTestEmail).Return(nil)
		inv.EXPECT().GetItemByID(gomock.Any(), int64(11)).Return(pendingMine, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.SetItemNutrients(invUserCtx(), args{
			ItemID:  "11",
			Entries: []itemNutrientEntryInput{{NutrientID: "2", Amount: 12.5}},
		})
		require.NoError(t, err)
		assert.Equal(t, graphql.ID("11"), res.ID())
	})

	t.Run("other user cannot set nutrients on pending item", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetItemByID(gomock.Any(), int64(11)).Return(pendingMine, nil)
		r := &Resolver{InventoryService: inv}
		_, err := r.SetItemNutrients(testutil.WithUser(context.Background(), 99, "other@example.com"), args{
			ItemID:  "11",
			Entries: []itemNutrientEntryInput{{NutrientID: "2", Amount: 1}},
		})
		require.ErrorContains(t, err, "forbidden")
	})

	t.Run("non-admin cannot set nutrients on approved item", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetItemByID(gomock.Any(), int64(11)).Return(inventory.Item{
			ItemID: 11,
			Status: inventory.ItemStatusApproved,
		}, nil)
		r := &Resolver{InventoryService: inv}
		_, err := r.SetItemNutrients(invUserCtx(), args{ItemID: "11"})
		require.ErrorContains(t, err, "forbidden")
	})

	t.Run("duplicate nutrient rejected", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetItemByID(gomock.Any(), int64(11)).Return(pendingMine, nil)
		r := &Resolver{InventoryService: inv}
		_, err := r.SetItemNutrients(invUserCtx(), args{
			ItemID: "11",
			Entries: []itemNutrientEntryInput{
				{NutrientID: "2", Amount: 1},
				{NutrientID: "2", Amount: 2},
			},
		})
		require.ErrorContains(t, err, "duplicate")
	})

	t.Run("negative amount rejected", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetItemByID(gomock.Any(), int64(11)).Return(pendingMine, nil)
		r := &Resolver{InventoryService: inv}
		_, err := r.SetItemNutrients(invUserCtx(), args{
			ItemID:  "11",
			Entries: []itemNutrientEntryInput{{NutrientID: "2", Amount: -1}},
		})
		require.ErrorContains(t, err, "negative")
	})
}

func TestResolver_SetIngredientNutrients(t *testing.T) {
	type args = struct {
		IngredientID graphql.ID
		Entries      []itemNutrientEntryInput
	}
	ing := inventory.Ingredient{IngredientID: 21, Name: "matzo meal"}

	t.Run("member writes a manual panel", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().SetIngredientNutrients(gomock.Any(), int64(21), []inventory.NutrientEntry{
			{NutrientID: 2, Amount: 395},
			{NutrientID: 5, Amount: 9.8},
		}, invTestEmail).Return(nil)
		inv.EXPECT().GetIngredientByID(gomock.Any(), int64(21)).Return(ing, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.SetIngredientNutrients(invUserCtx(), args{
			IngredientID: "21",
			Entries: []itemNutrientEntryInput{
				{NutrientID: "2", Amount: 395},
				{NutrientID: "5", Amount: 9.8},
			},
		})
		require.NoError(t, err)
		assert.Equal(t, graphql.ID("21"), res.ID())
	})

	t.Run("replace semantics pass entries through verbatim", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().SetIngredientNutrients(gomock.Any(), int64(21), []inventory.NutrientEntry{
			{NutrientID: 2, Amount: 120},
		}, invTestEmail).Return(nil)
		inv.EXPECT().GetIngredientByID(gomock.Any(), int64(21)).Return(ing, nil)
		r := &Resolver{InventoryService: inv}
		_, err := r.SetIngredientNutrients(invUserCtx(), args{
			IngredientID: "21",
			Entries:      []itemNutrientEntryInput{{NutrientID: "2", Amount: 120}},
		})
		require.NoError(t, err)
	})

	t.Run("empty entries clear the panel", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().SetIngredientNutrients(gomock.Any(), int64(21), []inventory.NutrientEntry{}, invTestEmail).Return(nil)
		inv.EXPECT().GetIngredientByID(gomock.Any(), int64(21)).Return(ing, nil)
		r := &Resolver{InventoryService: inv}
		_, err := r.SetIngredientNutrients(invUserCtx(), args{IngredientID: "21"})
		require.NoError(t, err)
	})

	t.Run("duplicate nutrient rejected", func(t *testing.T) {
		inv := newInvMock(t)
		r := &Resolver{InventoryService: inv}
		_, err := r.SetIngredientNutrients(invUserCtx(), args{
			IngredientID: "21",
			Entries: []itemNutrientEntryInput{
				{NutrientID: "2", Amount: 1},
				{NutrientID: "2", Amount: 2},
			},
		})
		require.ErrorContains(t, err, "duplicate")
	})

	t.Run("negative amount rejected", func(t *testing.T) {
		inv := newInvMock(t)
		r := &Resolver{InventoryService: inv}
		_, err := r.SetIngredientNutrients(invUserCtx(), args{
			IngredientID: "21",
			Entries:      []itemNutrientEntryInput{{NutrientID: "2", Amount: -1}},
		})
		require.ErrorContains(t, err, "negative")
	})
}

func TestResolver_ItemVisibility(t *testing.T) {
	type idArgs = struct{ ID graphql.ID }
	pendingOther := inventory.Item{
		ItemID:            11,
		Status:            inventory.ItemStatusPending,
		SubmittedByUserID: ptrInt64(99),
	}

	t.Run("pending item hidden from other users", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetItemByID(gomock.Any(), int64(11)).Return(pendingOther, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.Item(invUserCtx(), idArgs{ID: "11"})
		require.NoError(t, err)
		assert.Nil(t, res)
	})

	t.Run("pending item visible to submitter", func(t *testing.T) {
		inv := newInvMock(t)
		mine := inventory.Item{ItemID: 11, Status: inventory.ItemStatusPending, SubmittedByUserID: ptrInt64(7)}
		inv.EXPECT().GetItemByID(gomock.Any(), int64(11)).Return(mine, nil)
		an := newAnalyticsMock(t)
		an.EXPECT().GetUserSelectionCounts(gomock.Any(), int64(7), analytics.EntityItem, []int64{11}).Return(nil, nil)
		an.EXPECT().GetGlobalSelectionCounts(gomock.Any(), analytics.EntityItem, []int64{11}).Return(nil, nil)
		r := &Resolver{InventoryService: inv, AnalyticsService: an}
		res, err := r.Item(invUserCtx(), idArgs{ID: "11"})
		require.NoError(t, err)
		require.NotNil(t, res)
	})

	t.Run("pending item visible to admin", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetItemByID(gomock.Any(), int64(11)).Return(pendingOther, nil)
		an := newAnalyticsMock(t)
		an.EXPECT().GetUserSelectionCounts(gomock.Any(), int64(7), analytics.EntityItem, []int64{11}).Return(nil, nil)
		an.EXPECT().GetGlobalSelectionCounts(gomock.Any(), analytics.EntityItem, []int64{11}).Return(nil, nil)
		r := &Resolver{InventoryService: inv, AnalyticsService: an}
		res, err := r.Item(invCtx(), idArgs{ID: "11"})
		require.NoError(t, err)
		require.NotNil(t, res)
	})

	t.Run("rejected item hidden from non-admin", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetItemByID(gomock.Any(), int64(11)).Return(inventory.Item{
			ItemID: 11, Status: inventory.ItemStatusRejected, SubmittedByUserID: ptrInt64(7),
		}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.Item(invUserCtx(), idArgs{ID: "11"})
		require.NoError(t, err)
		assert.Nil(t, res)
	})
}

func TestResolver_UpdateItem_CreatorCanEditPending(t *testing.T) {
	type args = struct {
		ID    graphql.ID
		Input updateItemInput
	}
	pendingMine := inventory.Item{
		ItemID:            11,
		Name:              "Scan Bar",
		Status:            inventory.ItemStatusPending,
		SubmittedByUserID: ptrInt64(7),
		CategoryID:        3,
		UnitID:            1,
	}

	t.Run("submitter updates pending item", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetItemByID(gomock.Any(), int64(11)).Return(pendingMine, nil)
		inv.EXPECT().UpdateItem(gomock.Any(), int64(11), gomock.Cond(func(it inventory.Item) bool {
			return it.Name == "Renamed"
		}), invTestEmail).Return(nil)
		inv.EXPECT().GetItemByID(gomock.Any(), int64(11)).Return(pendingMine, nil)
		r := &Resolver{InventoryService: inv}
		_, err := r.UpdateItem(invUserCtx(), args{ID: "11", Input: updateItemInput{Name: invStrPtr("Renamed")}})
		require.NoError(t, err)
	})

	t.Run("non-admin cannot update approved item", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetItemByID(gomock.Any(), int64(11)).Return(inventory.Item{
			ItemID: 11, Status: inventory.ItemStatusApproved,
		}, nil)
		r := &Resolver{InventoryService: inv}
		_, err := r.UpdateItem(invUserCtx(), args{ID: "11", Input: updateItemInput{Name: invStrPtr("Renamed")}})
		require.ErrorContains(t, err, "forbidden")
	})

	t.Run("non-submitter cannot update pending item", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().GetItemByID(gomock.Any(), int64(11)).Return(inventory.Item{
			ItemID: 11, Status: inventory.ItemStatusPending, SubmittedByUserID: ptrInt64(99),
		}, nil)
		r := &Resolver{InventoryService: inv}
		_, err := r.UpdateItem(invUserCtx(), args{ID: "11", Input: updateItemInput{Name: invStrPtr("Renamed")}})
		require.ErrorContains(t, err, "forbidden")
	})
}

func ptrInt64(v int64) *int64 { return &v }

func TestResolver_Inventory_SubmitBrand(t *testing.T) {
	t.Run("member submits a pending brand", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().SubmitBrand(gomock.Any(), "Acme", int64(7), invTestEmail).
			Return(inventory.Brand{BrandID: 9, Name: "Acme", Status: inventory.BrandStatusPending}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.SubmitBrand(invUserCtx(), struct{ Input createBrandInput }{Input: createBrandInput{Name: " Acme "}})
		require.NoError(t, err)
		assert.Equal(t, graphql.ID("9"), res.ID())
	})

	t.Run("unauthenticated is rejected", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.SubmitBrand(context.Background(), struct{ Input createBrandInput }{Input: createBrandInput{Name: "X"}})
		require.Error(t, err)
	})

	t.Run("service conflict maps to client conflict", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().SubmitBrand(gomock.Any(), "Acme", int64(7), invTestEmail).
			Return(inventory.Brand{}, domainerr.ErrConflict)
		r := &Resolver{InventoryService: inv}
		_, err := r.SubmitBrand(invUserCtx(), struct{ Input createBrandInput }{Input: createBrandInput{Name: "Acme"}})
		require.Error(t, err)
		var ce *clientError
		require.ErrorAs(t, err, &ce)
		assert.Equal(t, codeConflict, ce.code)
		assert.Contains(t, ce.msg, "already exists")
	})

	t.Run("other service errors pass through unmapped", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().SubmitBrand(gomock.Any(), "Acme", int64(7), invTestEmail).
			Return(inventory.Brand{}, errInvBoom)
		r := &Resolver{InventoryService: inv}
		_, err := r.SubmitBrand(invUserCtx(), struct{ Input createBrandInput }{Input: createBrandInput{Name: "Acme"}})
		require.ErrorIs(t, err, errInvBoom)
	})
}

func TestResolver_Inventory_PendingBrands(t *testing.T) {
	t.Run("admin gets paged queue", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().ListPendingBrands(gomock.Any(), int32(25), int32(25)).
			Return([]inventory.Brand{{BrandID: 4, Name: "Pending Co", Status: inventory.BrandStatusPending}}, nil)
		inv.EXPECT().CountPendingBrands(gomock.Any()).Return(int64(26), nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.PendingBrands(invCtx(), struct{ Page, PageSize int32 }{Page: 2, PageSize: 25})
		require.NoError(t, err)
		require.Len(t, res.Items(), 1)
		assert.Equal(t, int32(26), res.PageInfo().TotalCount())
	})

	t.Run("non-admin is forbidden", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.PendingBrands(invUserCtx(), struct{ Page, PageSize int32 }{Page: 1, PageSize: 25})
		require.Error(t, err)
	})
}

func TestResolver_Inventory_ApproveRejectBrand(t *testing.T) {
	t.Run("approve sets approved status", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().SetBrandStatus(gomock.Any(), int64(4), inventory.BrandStatusApproved, int64(7), invTestEmail).
			Return(nil)
		inv.EXPECT().GetBrandByID(gomock.Any(), int64(4)).
			Return(inventory.Brand{BrandID: 4, Name: "Co", Status: inventory.BrandStatusApproved}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.ApproveBrand(invCtx(), struct{ ID graphql.ID }{ID: "4"})
		require.NoError(t, err)
		assert.Equal(t, graphql.ID("4"), res.ID())
	})

	t.Run("reject sets rejected status", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().SetBrandStatus(gomock.Any(), int64(4), inventory.BrandStatusRejected, int64(7), invTestEmail).
			Return(nil)
		inv.EXPECT().GetBrandByID(gomock.Any(), int64(4)).
			Return(inventory.Brand{BrandID: 4, Name: "Co", Status: inventory.BrandStatusRejected}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.RejectBrand(invCtx(), struct{ ID graphql.ID }{ID: "4"})
		require.NoError(t, err)
		assert.Equal(t, graphql.ID("4"), res.ID())
	})

	t.Run("non-admin approve is forbidden", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.ApproveBrand(invUserCtx(), struct{ ID graphql.ID }{ID: "4"})
		require.Error(t, err)
	})

	t.Run("non-admin reject is forbidden", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.RejectBrand(invUserCtx(), struct{ ID graphql.ID }{ID: "4"})
		require.Error(t, err)
	})

	t.Run("invalid id", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.ApproveBrand(invCtx(), struct{ ID graphql.ID }{ID: "abc"})
		require.Error(t, err)
	})
}

func TestResolver_Inventory_SearchBrands(t *testing.T) {
	t.Run("engagement ids flow into rank params", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		inv := mock.NewMockInventoryService(ctrl)
		an := mock.NewMockAnalyticsService(ctrl)
		an.EXPECT().EntityEngagementSets(gomock.Any(), int64(7), int64(7), analytics.EntityBrand).Return(analytics.EntityEngagement{
			PersonalIDs:  []int64{5, 6},
			HouseholdIDs: []int64{8},
			GlobalIDs:    []int64{9},
			SearchTerms:  []string{"acme"},
		}, nil)
		inv.EXPECT().SearchBrands(gomock.Any(), "acme", int64(7), inventory.RankParams{
			PersonalIDs:  []int64{5, 6},
			HouseholdIDs: []int64{8},
			GlobalIDs:    []int64{9},
			SearchTerms:  []string{"acme"},
		}, int32(20)).Return([]inventory.Brand{{BrandID: 5, Name: "Acme"}}, nil)
		an.EXPECT().GetUserSelectionCounts(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)
		an.EXPECT().GetGlobalSelectionCounts(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)

		r := &Resolver{InventoryService: inv, AnalyticsService: an}
		res, err := r.SearchBrands(invCtx(), struct {
			Term  string
			Limit int32
		}{Term: "acme", Limit: 20})
		require.NoError(t, err)
		require.Len(t, res, 1)
		assert.Equal(t, graphql.ID("5"), res[0].ID())
	})

	t.Run("unauthorized", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.SearchBrands(context.Background(), struct {
			Term  string
			Limit int32
		}{Term: "x", Limit: 5})
		require.ErrorContains(t, err, "unauthorized")
	})
}

func TestResolver_ImportableItems(t *testing.T) {
	type args = struct {
		Search string
		Cap    int32
	}

	t.Run("returns composed offers", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().SearchImportableItems(gomock.Any(), "granola", int32(10)).
			Return([]inventory.ImportableItem{
				{BatchID: 3, FdcID: 555, DisplayName: "Chocolate Chip Granola Bar", BrandDisplay: "Quaker", Category: "Snacks", ServingSizeUnit: "g", Gtin14: "00012345678905"},
			}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.ImportableItems(invUserCtx(), args{Search: "granola", Cap: 10})
		require.NoError(t, err)
		require.Len(t, res, 1)
		assert.Equal(t, "Chocolate Chip Granola Bar", res[0].DisplayName())
		assert.Equal(t, graphql.ID("555"), res[0].FdcID())
		assert.Equal(t, graphql.ID("3"), res[0].BatchID())
	})

	t.Run("blank search short-circuits without a service call", func(t *testing.T) {
		inv := newInvMock(t)
		r := &Resolver{InventoryService: inv}
		res, err := r.ImportableItems(invUserCtx(), args{Search: "  ", Cap: 10})
		require.NoError(t, err)
		assert.Empty(t, res)
	})
}

func TestResolver_MaterializeImportableItem(t *testing.T) {
	type args = struct {
		BatchID graphql.ID
		FdcID   graphql.ID
	}

	t.Run("materializes and returns the catalog row", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().MaterializeImportableItem(gomock.Any(), int64(3), int64(555), "user:7").
			Return(int64(42), nil)
		inv.EXPECT().GetItemByID(gomock.Any(), int64(42)).
			Return(inventory.Item{ItemID: 42, Name: "Chocolate Chip Granola Bar", Status: inventory.ItemStatusApproved}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.MaterializeImportableItem(invUserCtx(), args{BatchID: "3", FdcID: "555"})
		require.NoError(t, err)
		require.NotNil(t, res)
		assert.Equal(t, graphql.ID("42"), res.ID())
	})

	t.Run("idempotent re-pick returns the same item", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().MaterializeImportableItem(gomock.Any(), int64(3), int64(555), "user:7").
			Return(int64(42), nil)
		inv.EXPECT().GetItemByID(gomock.Any(), int64(42)).
			Return(inventory.Item{ItemID: 42}, nil)
		r := &Resolver{InventoryService: inv}
		res, err := r.MaterializeImportableItem(invUserCtx(), args{BatchID: "3", FdcID: "555"})
		require.NoError(t, err)
		assert.Equal(t, graphql.ID("42"), res.ID())
	})
}

func TestResolver_Inventory_ItemsByIngredient(t *testing.T) {
	t.Run("happy path", func(t *testing.T) {
		inv := newInvMock(t)
		up := mock.NewMockUserPrefsService(gomock.NewController(t))
		inv.EXPECT().ItemsByIngredient(gomock.Any(), int64(7), int64(55), int32(100)).Return([]inventory.Item{
			{ItemID: 1, Name: "Manischewitz Matzo Meal"},
			{ItemID: 2, Name: "Yehuda Matzo Meal"},
		}, nil)
		inv.EXPECT().GetCategoriesByIDs(gomock.Any(), []int64{0}).Return(nil, nil)
		inv.EXPECT().ListFoodNutrientsByItems(gomock.Any(), []int64{1, 2}).Return(nil, nil)
		inv.EXPECT().ListFoodFlavorsByItems(gomock.Any(), []int64{1, 2}).Return(nil, nil)
		inv.EXPECT().ResolveItemIngredients(gomock.Any(), int64(7), []int64{1, 2}).Return(map[int64]*int64{1: nil, 2: nil}, nil)
		inv.EXPECT().ListItemAllergensByItems(gomock.Any(), []int64{1, 2}).Return(nil, nil)
		r := &Resolver{InventoryService: inv, UserPrefsService: up}
		res, err := r.ItemsByIngredient(invCtx(), struct {
			IngredientID graphql.ID
		}{IngredientID: "55"})
		require.NoError(t, err)
		require.Len(t, res, 2)
		assert.Equal(t, graphql.ID("1"), res[0].ID())
	})

	t.Run("unauthorized", func(t *testing.T) {
		r := &Resolver{InventoryService: newInvMock(t)}
		_, err := r.ItemsByIngredient(context.Background(), struct {
			IngredientID graphql.ID
		}{IngredientID: "55"})
		require.ErrorContains(t, err, "unauthorized")
	})

	t.Run("service error", func(t *testing.T) {
		inv := newInvMock(t)
		inv.EXPECT().ItemsByIngredient(gomock.Any(), int64(7), int64(55), int32(100)).Return(nil, errInvBoom)
		r := &Resolver{InventoryService: inv}
		_, err := r.ItemsByIngredient(invCtx(), struct {
			IngredientID graphql.ID
		}{IngredientID: "55"})
		require.Error(t, err)
	})
}
