package inventory

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/JRAdams472/LENA2/internal/inventory/sqlc"
	"github.com/JRAdams472/LENA2/internal/inventory/sqlc/mock"
	"github.com/JRAdams472/LENA2/internal/platform/dbtx/dbtxtest"
	"github.com/JRAdams472/LENA2/internal/platform/domainerr"
)

var errBoom = errors.New("boom")

func newTestService(t *testing.T) (*Service, *mock.MockQuerier) {
	t.Helper()
	ctrl := gomock.NewController(t)
	q := mock.NewMockQuerier(ctrl)
	return &Service{
		q:    q,
		pool: &dbtxtest.Pool{Tx: &dbtxtest.Tx{}},
		newQ: func(pgx.Tx) sqlc.Querier { return q },
	}, q
}

func TestCreateBrand(t *testing.T) {
	ctx := context.Background()
	now := time.Now()

	s, q := newTestService(t)
	q.EXPECT().CreateBrand(ctx, sqlc.CreateBrandParams{Name: "Acme", CreatedBy: "admin@example.com"}).
		Return(sqlc.InventoryBrand{BrandID: 7, Name: "Acme", CreatedAt: now, Status: BrandStatusApproved}, nil)

	b, err := s.CreateBrand(ctx, "Acme", "admin@example.com")
	require.NoError(t, err)
	assert.Equal(t, Brand{BrandID: 7, Name: "Acme", CreatedAt: now, Status: BrandStatusApproved}, b)
}

func TestCreateBrand_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().CreateBrand(ctx, gomock.Any()).Return(sqlc.InventoryBrand{}, errBoom)

	_, err := s.CreateBrand(ctx, "Acme", "admin@example.com")
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "create brand:")
}

func TestGetBrandByID(t *testing.T) {
	ctx := context.Background()
	now := time.Now()

	s, q := newTestService(t)
	q.EXPECT().GetBrandByID(ctx, int64(7)).
		Return(sqlc.InventoryBrand{BrandID: 7, Name: "Acme", CreatedAt: now}, nil)

	b, err := s.GetBrandByID(ctx, 7)
	require.NoError(t, err)
	assert.Equal(t, int64(7), b.BrandID)
	assert.Equal(t, "Acme", b.Name)
	assert.Equal(t, now, b.CreatedAt)
}

func TestGetBrandByID_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().GetBrandByID(ctx, int64(7)).Return(sqlc.InventoryBrand{}, errBoom)

	_, err := s.GetBrandByID(ctx, 7)
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "get brand by id:")
}

func TestListBrands(t *testing.T) {
	ctx := context.Background()
	now := time.Now()

	s, q := newTestService(t)
	q.EXPECT().ListBrands(ctx).Return([]sqlc.InventoryBrand{
		{BrandID: 1, Name: "A", CreatedAt: now},
		{BrandID: 2, Name: "B", CreatedAt: now},
	}, nil)

	brands, err := s.ListBrands(ctx)
	require.NoError(t, err)
	require.Len(t, brands, 2)
	assert.Equal(t, "A", brands[0].Name)
	assert.Equal(t, "B", brands[1].Name)
}

func TestListBrands_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().ListBrands(ctx).Return(nil, errBoom)

	_, err := s.ListBrands(ctx)
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "list brands:")
}

func TestUpdateBrand(t *testing.T) {
	ctx := context.Background()
	now := time.Now()

	s, q := newTestService(t)
	q.EXPECT().UpdateBrand(ctx, sqlc.UpdateBrandParams{BrandID: 7, Name: "New", UpdatedBy: pgtype.Text{String: "it-user", Valid: true}}).
		Return(sqlc.InventoryBrand{BrandID: 7, Name: "New", CreatedAt: now}, nil)

	b, err := s.UpdateBrand(ctx, 7, "New", "it-user")
	require.NoError(t, err)
	assert.Equal(t, "New", b.Name)
}

func TestUpdateBrand_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().UpdateBrand(ctx, sqlc.UpdateBrandParams{BrandID: 7, Name: "New", UpdatedBy: pgtype.Text{String: "it-user", Valid: true}}).
		Return(sqlc.InventoryBrand{}, errBoom)

	_, err := s.UpdateBrand(ctx, 7, "New", "it-user")
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "update brand:")
}

func TestDeleteBrand(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().DeleteBrand(ctx, int64(7)).Return(int64(1), nil)

	assert.NoError(t, s.DeleteBrand(ctx, 7))
}

func TestDeleteBrand_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().DeleteBrand(ctx, int64(7)).Return(int64(0), errBoom)

	assert.ErrorIs(t, s.DeleteBrand(ctx, 7), errBoom)
}

func TestCreateCategory(t *testing.T) {
	ctx := context.Background()

	s, q := newTestService(t)
	q.EXPECT().CreateCategory(ctx, sqlc.CreateCategoryParams{
		Name:        "Produce",
		Description: pgtype.Text{String: "fresh", Valid: true},
		IsActive:    true,
		IsProtein:   true,
		CreatedBy:   "alice",
		UpdatedBy:   pgtype.Text{String: "alice", Valid: true},
	}).Return(sqlc.InventoryCategory{
		CategoryID:  3,
		Name:        "Produce",
		Description: pgtype.Text{String: "fresh", Valid: true},
		IsActive:    true,
	}, nil)

	c, err := s.CreateCategory(ctx, "Produce", "fresh", true, "alice")
	require.NoError(t, err)
	assert.Equal(t, Category{CategoryID: 3, Name: "Produce", Description: "fresh", IsActive: true}, c)
}

func TestCreateCategory_EmptyDescription(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().CreateCategory(ctx, gomock.Cond(func(arg sqlc.CreateCategoryParams) bool {
		return !arg.Description.Valid && arg.CreatedBy == "alice" &&
			arg.UpdatedBy.Valid && arg.UpdatedBy.String == "alice"
	})).Return(sqlc.InventoryCategory{CategoryID: 4, Name: "X", IsActive: true}, nil)

	c, err := s.CreateCategory(ctx, "X", "", false, "alice")
	require.NoError(t, err)
	assert.Equal(t, "", c.Description)
}

func TestCreateCategory_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().CreateCategory(ctx, gomock.Any()).Return(sqlc.InventoryCategory{}, errBoom)

	_, err := s.CreateCategory(ctx, "X", "", false, "alice")
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "create category:")
}

func TestGetCategoryByID(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().GetCategoryByID(ctx, int64(3)).Return(sqlc.InventoryCategory{
		CategoryID:  3,
		Name:        "Produce",
		Description: pgtype.Text{String: "fresh", Valid: true},
		IsActive:    true,
	}, nil)

	c, err := s.GetCategoryByID(ctx, 3)
	require.NoError(t, err)
	assert.Equal(t, "fresh", c.Description)
	assert.True(t, c.IsActive)
}

func TestGetCategoryByID_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().GetCategoryByID(ctx, int64(3)).Return(sqlc.InventoryCategory{}, errBoom)

	_, err := s.GetCategoryByID(ctx, 3)
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "get category by id:")
}

func TestListCategories(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().ListCategories(ctx).Return([]sqlc.InventoryCategory{
		{CategoryID: 1, Name: "A", IsActive: true},
	}, nil)

	cats, err := s.ListCategories(ctx)
	require.NoError(t, err)
	require.Len(t, cats, 1)
	assert.Equal(t, "A", cats[0].Name)
}

func TestListCategories_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().ListCategories(ctx).Return(nil, errBoom)

	_, err := s.ListCategories(ctx)
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "list categories:")
}

func TestUpdateCategory(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().UpdateCategory(ctx, sqlc.UpdateCategoryParams{
		CategoryID:  3,
		Name:        "Produce",
		Description: pgtype.Text{String: "ripe", Valid: true},
		IsActive:    false,
		IsProtein:   true,
		UpdatedBy:   pgtype.Text{String: "bob", Valid: true},
	}).Return(sqlc.InventoryCategory{
		CategoryID:  3,
		Name:        "Produce",
		Description: pgtype.Text{String: "ripe", Valid: true},
		IsActive:    false,
	}, nil)

	c, err := s.UpdateCategory(ctx, 3, "Produce", "ripe", false, true, "bob")
	require.NoError(t, err)
	assert.Equal(t, "ripe", c.Description)
	assert.False(t, c.IsActive)
}

func TestUpdateCategory_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().UpdateCategory(ctx, gomock.Any()).Return(sqlc.InventoryCategory{}, errBoom)

	_, err := s.UpdateCategory(ctx, 3, "Produce", "ripe", false, true, "bob")
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "update category:")
}

func TestDeleteCategory(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().DeleteCategory(ctx, int64(3)).Return(int64(1), nil)
	assert.NoError(t, s.DeleteCategory(ctx, 3))

	q.EXPECT().DeleteCategory(ctx, int64(9)).Return(int64(0), errBoom)
	assert.ErrorIs(t, s.DeleteCategory(ctx, 9), errBoom)
}

func TestCreateItem(t *testing.T) {
	ctx := context.Background()
	brandID := int64(5)

	s, q := newTestService(t)
	q.EXPECT().CreateItem(ctx, sqlc.CreateItemParams{
		Name:       "Apple",
		BrandID:    pgtype.Int8{Int64: 5, Valid: true},
		Upc12:      pgtype.Text{String: "012345678901", Valid: true},
		Upc14:      pgtype.Text{},
		CategoryID: 3,
		UnitID:     14,
		Status:     ItemStatusApproved,
		CreatedBy:  "alice",
		UpdatedBy:  pgtype.Text{String: "alice", Valid: true},
		NetWeight:  pgtype.Numeric{},
		IsMetric:   false,
	}).Return(sqlc.InventoryItem{
		ItemID:     11,
		Name:       "Apple",
		BrandID:    pgtype.Int8{Int64: 5, Valid: true},
		Upc12:      pgtype.Text{String: "012345678901", Valid: true},
		CategoryID: 3,
		UnitID:     14,
	}, nil)

	it, err := s.CreateItem(ctx, Item{
		Name:       "Apple",
		BrandID:    &brandID,
		Upc12:      "012345678901",
		CategoryID: 3,
		UnitID:     14,
	}, "alice")
	require.NoError(t, err)
	assert.Equal(t, int64(11), it.ItemID)
	require.NotNil(t, it.BrandID)
	assert.Equal(t, int64(5), *it.BrandID)
	assert.Equal(t, "012345678901", it.Upc12)
	assert.Equal(t, "", it.Upc14)
}

func TestCreateItem_NullBrand(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().CreateItem(ctx, gomock.Cond(func(arg sqlc.CreateItemParams) bool {
		return !arg.BrandID.Valid
	})).Return(sqlc.InventoryItem{ItemID: 12, Name: "X"}, nil)

	it, err := s.CreateItem(ctx, Item{Name: "X"}, "alice")
	require.NoError(t, err)
	assert.Nil(t, it.BrandID)
}

func TestCreateItem_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().CreateItem(ctx, gomock.Any()).Return(sqlc.InventoryItem{}, errBoom)

	_, err := s.CreateItem(ctx, Item{Name: "X"}, "alice")
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "create item:")
}

func TestSubmitItem(t *testing.T) {
	ctx := context.Background()

	s, q := newTestService(t)
	q.EXPECT().CreateItem(ctx, sqlc.CreateItemParams{
		Name:              "Scan Bar",
		Upc12:             pgtype.Text{String: "012345678901", Valid: true},
		CategoryID:        3,
		UnitID:            14,
		Status:            ItemStatusPending,
		SubmittedByUserID: pgtype.Int8{Int64: 42, Valid: true},
		CreatedBy:         "bob",
		UpdatedBy:         pgtype.Text{String: "bob", Valid: true},
		NetWeight:         pgtype.Numeric{},
		IsMetric:          false,
	}).Return(sqlc.InventoryItem{
		ItemID:            21,
		Name:              "Scan Bar",
		CategoryID:        3,
		UnitID:            14,
		Status:            ItemStatusPending,
		SubmittedByUserID: pgtype.Int8{Int64: 42, Valid: true},
	}, nil)

	it, err := s.SubmitItem(ctx, Item{
		Name:       "Scan Bar",
		Upc12:      "012345678901",
		CategoryID: 3,
		UnitID:     14,
	}, 42, "bob")
	require.NoError(t, err)
	assert.Equal(t, int64(21), it.ItemID)
	assert.Equal(t, ItemStatusPending, it.Status)
	require.NotNil(t, it.SubmittedByUserID)
	assert.Equal(t, int64(42), *it.SubmittedByUserID)
}

func TestSubmitItem_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().CreateItem(ctx, gomock.Any()).Return(sqlc.InventoryItem{}, errBoom)

	_, err := s.SubmitItem(ctx, Item{Name: "X"}, 42, "bob")
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "submit item:")
}

func TestGetItemByUpc(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().GetItemByUpc(ctx, sqlc.GetItemByUpcParams{
		Upc12:             pgtype.Text{String: "012345678901", Valid: true},
		SubmittedByUserID: pgtype.Int8{Int64: 7, Valid: true},
	}).Return(sqlc.InventoryItem{
		ItemID: 11,
		Name:   "Milk",
		Status: ItemStatusApproved,
	}, nil)

	it, err := s.GetItemByUpc(ctx, "012345678901", 7)
	require.NoError(t, err)
	assert.Equal(t, int64(11), it.ItemID)
	assert.Equal(t, ItemStatusApproved, it.Status)
}

func TestGetItemByUpc_NotFound(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().GetItemByUpc(ctx, gomock.Any()).Return(sqlc.InventoryItem{}, pgx.ErrNoRows)

	_, err := s.GetItemByUpc(ctx, "000000000000", 7)
	assert.ErrorIs(t, err, domainerr.ErrNotFound)
}

func TestListPendingItems(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().ListPendingItems(ctx, sqlc.ListPendingItemsParams{Limit: 10, Offset: 0}).
		Return([]sqlc.InventoryItem{{ItemID: 5, Name: "Pending Bar", Status: ItemStatusPending}}, nil)

	items, err := s.ListPendingItems(ctx, 10, 0)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, ItemStatusPending, items[0].Status)
}

func TestCountPendingItems(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().CountPendingItems(ctx).Return(int64(3), nil)

	got, err := s.CountPendingItems(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(3), got)
}

func TestSetItemStatus_Approve(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().SetItemStatus(ctx, gomock.Cond(func(arg sqlc.SetItemStatusParams) bool {
		return arg.ItemID == 11 &&
			arg.Status == ItemStatusApproved &&
			arg.ApprovedByUserID.Valid && arg.ApprovedByUserID.Int64 == 9 &&
			arg.ApprovedAt.Valid
	})).Return(int64(1), nil)

	require.NoError(t, s.SetItemStatus(ctx, 11, ItemStatusApproved, 9, "admin@example.com"))
}

func TestSetItemStatus_Reject(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().SetItemStatus(ctx, gomock.Cond(func(arg sqlc.SetItemStatusParams) bool {
		return arg.ItemID == 11 &&
			arg.Status == ItemStatusRejected &&
			!arg.ApprovedByUserID.Valid &&
			!arg.ApprovedAt.Valid
	})).Return(int64(1), nil)

	require.NoError(t, s.SetItemStatus(ctx, 11, ItemStatusRejected, 9, "admin@example.com"))
}

func TestSetItemNutrients(t *testing.T) {
	ctx := context.Background()
	tx := &invStubTx{row: invFakeRow{values: []any{int64(11), int64(2), "Protein", pgtype.Text{String: "g", Valid: true}, mustNumeric(t, 12.5)}}}
	s := NewService(&invStubPool{tx: tx})

	err := s.SetItemNutrients(ctx, 11, []NutrientEntry{{NutrientID: 2, Amount: 12.5}}, "bob")
	require.NoError(t, err)
	// 1 DELETE + 1 INSERT, then commit.
	assert.Equal(t, 1, tx.execCalls)
	assert.Equal(t, 1, tx.rowCalls)
	assert.True(t, tx.committed)
	assert.False(t, tx.rolledBack)
}

func TestSetItemNutrients_BadAmount(t *testing.T) {
	ctx := context.Background()
	tx := &invStubTx{}
	s := NewService(&invStubPool{tx: tx})

	err := s.SetItemNutrients(ctx, 11, []NutrientEntry{{NutrientID: 2, Amount: math.NaN()}}, "bob")
	assert.ErrorContains(t, err, "set food nutrients:")
	assert.True(t, tx.rolledBack)
	assert.False(t, tx.committed)
}

// invStubTx is a pgx.Tx stand-in for inventory InTx tests; QueryRow returns
// the configured fake row and Exec is counted.
type invStubTx struct {
	row        pgx.Row
	execCalls  int
	rowCalls   int
	closed     bool
	committed  bool
	rolledBack bool
}

func (f *invStubTx) Begin(context.Context) (pgx.Tx, error) { return nil, errors.New("nested tx") }
func (f *invStubTx) Commit(context.Context) error {
	f.committed = true
	f.closed = true
	return nil
}
func (f *invStubTx) Rollback(context.Context) error {
	if !f.closed {
		f.rolledBack = true
		f.closed = true
	}
	return nil
}
func (f *invStubTx) CopyFrom(context.Context, pgx.Identifier, []string, pgx.CopyFromSource) (int64, error) {
	return 0, errors.New("not implemented")
}
func (f *invStubTx) SendBatch(context.Context, *pgx.Batch) pgx.BatchResults { return nil }
func (f *invStubTx) LargeObjects() pgx.LargeObjects                         { return pgx.LargeObjects{} }
func (f *invStubTx) Prepare(context.Context, string, string) (*pgconn.StatementDescription, error) {
	return nil, errors.New("not implemented")
}
func (f *invStubTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	f.execCalls++
	return pgconn.CommandTag{}, nil
}
func (f *invStubTx) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("not implemented")
}
func (f *invStubTx) QueryRow(context.Context, string, ...any) pgx.Row {
	f.rowCalls++
	return f.row
}
func (f *invStubTx) Conn() *pgx.Conn { return nil }

// invStubPool satisfies dbtx.Pool for tests.
type invStubPool struct {
	tx *invStubTx
}

func (p *invStubPool) Begin(context.Context) (pgx.Tx, error) { return p.tx, nil }
func (p *invStubPool) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("not implemented")
}
func (p *invStubPool) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("not implemented")
}
func (p *invStubPool) QueryRow(context.Context, string, ...any) pgx.Row { return nil }

// invFakeRow is a pgx.Row that assigns the configured values into Scan's
// destinations in order.
type invFakeRow struct {
	values []any
}

func (r invFakeRow) Scan(dest ...any) error {
	for i, v := range r.values {
		switch d := dest[i].(type) {
		case *int64:
			*d = v.(int64)
		case *string:
			*d = v.(string)
		case *pgtype.Text:
			*d = v.(pgtype.Text)
		case *pgtype.Numeric:
			*d = v.(pgtype.Numeric)
		default:
			return fmt.Errorf("invFakeRow: unsupported dest type %T", dest[i])
		}
	}
	return nil
}

func mustNumeric(t *testing.T, f float64) pgtype.Numeric {
	t.Helper()
	n, err := numericFromFloat64(f)
	require.NoError(t, err)
	return n
}

func TestGetItemByID(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().GetItemByID(ctx, int64(11)).Return(sqlc.InventoryItem{
		ItemID:     11,
		Name:       "Apple",
		BrandID:    pgtype.Int8{Int64: 5, Valid: true},
		Upc12:      pgtype.Text{String: "012345678901", Valid: true},
		Upc14:      pgtype.Text{String: "12345678901234", Valid: true},
		CategoryID: 3,
		UnitID:     14,
	}, nil)

	it, err := s.GetItemByID(ctx, 11)
	require.NoError(t, err)
	assert.Equal(t, "Apple", it.Name)
	require.NotNil(t, it.BrandID)
	assert.Equal(t, int64(5), *it.BrandID)
	assert.Equal(t, "012345678901", it.Upc12)
	assert.Equal(t, "12345678901234", it.Upc14)
}

func TestGetItemByID_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().GetItemByID(ctx, int64(11)).Return(sqlc.InventoryItem{}, errBoom)

	_, err := s.GetItemByID(ctx, 11)
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "get item by id:")
}

func TestListItems(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().ListItems(ctx, sqlc.ListItemsParams{
		SubmittedByUserID: pgtype.Int8{Int64: 7, Valid: true},
		Limit:             10,
		Offset:            20,
	}).
		Return([]sqlc.InventoryItem{{ItemID: 1, Name: "A"}}, nil)

	items, err := s.ListItems(ctx, 7, 10, 20)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "A", items[0].Name)
}

func TestListItems_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().ListItems(ctx, gomock.Any()).Return(nil, errBoom)

	_, err := s.ListItems(ctx, 7, 10, 20)
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "list items:")
}

func TestUpdateItem(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().UpdateItem(ctx, sqlc.UpdateItemParams{
		ItemID:     11,
		Name:       "Pear",
		BrandID:    pgtype.Int8{},
		Upc12:      pgtype.Text{},
		Upc14:      pgtype.Text{},
		CategoryID: 3,
		UnitID:     11,
		UpdatedBy:  pgtype.Text{String: "bob", Valid: true},
		NetWeight:  pgtype.Numeric{},
		IsMetric:   false,
	}).Return(int64(1), nil)

	err := s.UpdateItem(ctx, 11, Item{Name: "Pear", CategoryID: 3, UnitID: 11}, "bob")
	assert.NoError(t, err)
}

func TestUpdateItem_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().UpdateItem(ctx, gomock.Any()).Return(int64(0), errBoom)

	assert.ErrorIs(t, s.UpdateItem(ctx, 11, Item{}, "bob"), errBoom)
}

func TestUpdateItem_NotFound(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().UpdateItem(ctx, gomock.Any()).Return(int64(0), nil)

	assert.ErrorIs(t, s.UpdateItem(ctx, 11, Item{}, "bob"), domainerr.ErrNotFound)
}

func TestDeleteItem(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().DeleteItem(ctx, int64(11)).Return(int64(1), nil)
	assert.NoError(t, s.DeleteItem(ctx, 11))

	q.EXPECT().DeleteItem(ctx, int64(9)).Return(int64(0), errBoom)
	assert.ErrorIs(t, s.DeleteItem(ctx, 9), errBoom)
}

func TestCreateFlavorProfile(t *testing.T) {
	ctx := context.Background()
	now := time.Now()

	s, q := newTestService(t)
	q.EXPECT().CreateFlavorProfile(ctx, sqlc.CreateFlavorProfileParams{
		Name:      "Sweet",
		IsActive:  true,
		CreatedBy: "alice",
		UpdatedBy: pgtype.Text{String: "alice", Valid: true},
	}).Return(sqlc.InventoryFlavorProfile{
		FlavorID:  2,
		Name:      "Sweet",
		IsActive:  true,
		CreatedAt: now,
	}, nil)

	f, err := s.CreateFlavorProfile(ctx, "Sweet", "alice")
	require.NoError(t, err)
	assert.Equal(t, FlavorProfile{FlavorID: 2, Name: "Sweet", IsActive: true, CreatedAt: now}, f)
}

func TestCreateFlavorProfile_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().CreateFlavorProfile(ctx, gomock.Any()).Return(sqlc.InventoryFlavorProfile{}, errBoom)

	_, err := s.CreateFlavorProfile(ctx, "Sweet", "alice")
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "create flavor profile:")
}

func TestGetFlavorProfileByID(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().GetFlavorProfileByID(ctx, int64(2)).
		Return(sqlc.InventoryFlavorProfile{FlavorID: 2, Name: "Sour", IsActive: true}, nil)

	f, err := s.GetFlavorProfileByID(ctx, 2)
	require.NoError(t, err)
	assert.Equal(t, "Sour", f.Name)
}

func TestGetFlavorProfileByID_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().GetFlavorProfileByID(ctx, int64(2)).Return(sqlc.InventoryFlavorProfile{}, errBoom)

	_, err := s.GetFlavorProfileByID(ctx, 2)
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "get flavor profile by id:")
}

func TestListFlavorProfiles(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().ListFlavorProfiles(ctx).Return([]sqlc.InventoryFlavorProfile{
		{FlavorID: 1, Name: "Bitter", IsActive: true},
		{FlavorID: 2, Name: "Sour", IsActive: false},
	}, nil)

	fps, err := s.ListFlavorProfiles(ctx)
	require.NoError(t, err)
	require.Len(t, fps, 2)
	assert.False(t, fps[1].IsActive)
}

func TestListFlavorProfiles_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().ListFlavorProfiles(ctx).Return(nil, errBoom)

	_, err := s.ListFlavorProfiles(ctx)
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "list flavor profiles:")
}

func TestUpdateFlavorProfile(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().UpdateFlavorProfile(ctx, sqlc.UpdateFlavorProfileParams{
		FlavorID:  2,
		Name:      "Umami",
		IsActive:  false,
		UpdatedBy: pgtype.Text{String: "bob", Valid: true},
	}).Return(sqlc.InventoryFlavorProfile{FlavorID: 2, Name: "Umami", IsActive: false}, nil)

	f, err := s.UpdateFlavorProfile(ctx, 2, "Umami", false, "bob")
	require.NoError(t, err)
	assert.Equal(t, "Umami", f.Name)
	assert.False(t, f.IsActive)
}

func TestUpdateFlavorProfile_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().UpdateFlavorProfile(ctx, gomock.Any()).Return(sqlc.InventoryFlavorProfile{}, errBoom)

	_, err := s.UpdateFlavorProfile(ctx, 2, "Umami", false, "bob")
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "update flavor profile:")
}

func TestDeleteFlavorProfile(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().DeleteFlavorProfile(ctx, int64(2)).Return(int64(1), nil)
	assert.NoError(t, s.DeleteFlavorProfile(ctx, 2))

	q.EXPECT().DeleteFlavorProfile(ctx, int64(9)).Return(int64(0), errBoom)
	assert.ErrorIs(t, s.DeleteFlavorProfile(ctx, 9), errBoom)
}

func TestCreateNutrientType(t *testing.T) {
	ctx := context.Background()
	now := time.Now()

	s, q := newTestService(t)
	q.EXPECT().CreateNutrientType(ctx, sqlc.CreateNutrientTypeParams{
		Name: "Sodium",
		Unit: pgtype.Text{String: "mg", Valid: true},
	}).Return(sqlc.InventoryNutrientType{
		NutrientID: 4,
		Name:       "Sodium",
		Unit:       pgtype.Text{String: "mg", Valid: true},
		CreatedAt:  now,
	}, nil)

	n, err := s.CreateNutrientType(ctx, "Sodium", "mg")
	require.NoError(t, err)
	assert.Equal(t, NutrientType{NutrientID: 4, Name: "Sodium", Unit: "mg", CreatedAt: now}, n)
}

func TestCreateNutrientType_EmptyUnit(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().CreateNutrientType(ctx, gomock.Cond(func(arg sqlc.CreateNutrientTypeParams) bool {
		return !arg.Unit.Valid
	})).Return(sqlc.InventoryNutrientType{NutrientID: 5, Name: "X"}, nil)

	n, err := s.CreateNutrientType(ctx, "X", "")
	require.NoError(t, err)
	assert.Equal(t, "", n.Unit)
}

func TestCreateNutrientType_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().CreateNutrientType(ctx, gomock.Any()).Return(sqlc.InventoryNutrientType{}, errBoom)

	_, err := s.CreateNutrientType(ctx, "X", "")
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "create nutrient type:")
}

func TestGetNutrientTypeByID(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().GetNutrientTypeByID(ctx, int64(4)).Return(sqlc.InventoryNutrientType{
		NutrientID: 4,
		Name:       "Sodium",
		Unit:       pgtype.Text{String: "mg", Valid: true},
	}, nil)

	n, err := s.GetNutrientTypeByID(ctx, 4)
	require.NoError(t, err)
	assert.Equal(t, "mg", n.Unit)
}

func TestGetNutrientTypeByID_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().GetNutrientTypeByID(ctx, int64(4)).Return(sqlc.InventoryNutrientType{}, errBoom)

	_, err := s.GetNutrientTypeByID(ctx, 4)
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "get nutrient type by id:")
}

func TestListNutrientTypes(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().ListNutrientTypes(ctx).Return([]sqlc.InventoryNutrientType{
		{NutrientID: 1, Name: "Calories", Unit: pgtype.Text{String: "kcal", Valid: true}},
	}, nil)

	nts, err := s.ListNutrientTypes(ctx)
	require.NoError(t, err)
	require.Len(t, nts, 1)
	assert.Equal(t, "kcal", nts[0].Unit)
}

func TestListNutrientTypes_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().ListNutrientTypes(ctx).Return(nil, errBoom)

	_, err := s.ListNutrientTypes(ctx)
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "list nutrient types:")
}

func TestUpdateNutrientType(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().UpdateNutrientType(ctx, sqlc.UpdateNutrientTypeParams{
		NutrientID: 4,
		Name:       "Salt",
		Unit:       pgtype.Text{String: "g", Valid: true},
	}).Return(sqlc.InventoryNutrientType{
		NutrientID: 4,
		Name:       "Salt",
		Unit:       pgtype.Text{String: "g", Valid: true},
	}, nil)

	n, err := s.UpdateNutrientType(ctx, 4, "Salt", "g")
	require.NoError(t, err)
	assert.Equal(t, "g", n.Unit)
}

func TestUpdateNutrientType_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().UpdateNutrientType(ctx, gomock.Any()).Return(sqlc.InventoryNutrientType{}, errBoom)

	_, err := s.UpdateNutrientType(ctx, 4, "Salt", "g")
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "update nutrient type:")
}

func TestDeleteNutrientType(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().DeleteNutrientType(ctx, int64(4)).Return(int64(1), nil)
	assert.NoError(t, s.DeleteNutrientType(ctx, 4))

	q.EXPECT().DeleteNutrientType(ctx, int64(9)).Return(int64(0), errBoom)
	assert.ErrorIs(t, s.DeleteNutrientType(ctx, 9), errBoom)
}

func TestListFoodNutrientsByItem(t *testing.T) {
	ctx := context.Background()
	amount, err := numericFromFloat64(12.5)
	require.NoError(t, err)
	basis, err := numericFromFloat64(100)
	require.NoError(t, err)

	s, q := newTestService(t)
	q.EXPECT().ListFoodNutrientsByItem(ctx, int64(11)).Return([]sqlc.ListFoodNutrientsByItemRow{
		{NutrientID: 4, Name: "Sodium", Unit: pgtype.Text{String: "mg", Valid: true}, Amount: amount, BasisQuantity: basis, BasisUnitID: 2},
	}, nil)

	fns, err := s.ListFoodNutrientsByItem(ctx, 11)
	require.NoError(t, err)
	require.Len(t, fns, 1)
	assert.Equal(t, int64(4), fns[0].NutrientID)
	assert.Equal(t, "Sodium", fns[0].Name)
	assert.Equal(t, "mg", fns[0].Unit)
	assert.InDelta(t, 12.5, fns[0].Amount, 1e-9)
}

func TestListFoodNutrientsByItem_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().ListFoodNutrientsByItem(ctx, int64(11)).Return(nil, errBoom)

	_, err := s.ListFoodNutrientsByItem(ctx, 11)
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "list food nutrients by item:")
}

func TestCreateFoodNutrient(t *testing.T) {
	ctx := context.Background()
	amount, err := numericFromFloat64(12.5)
	require.NoError(t, err)

	s, q := newTestService(t)
	q.EXPECT().CreateFoodNutrient(ctx, gomock.Cond(func(arg sqlc.CreateFoodNutrientParams) bool {
		v, err := numericToFloat64(arg.Amount)
		return arg.FoodID == 11 && arg.NutrientID == 4 && arg.CreatedBy == "alice" &&
			err == nil && v == 12.5
	})).Return(sqlc.CreateFoodNutrientRow{
		FoodID:        11,
		NutrientID:    4,
		Name:          "Protein",
		Unit:          pgtype.Text{String: "g", Valid: true},
		Amount:        amount,
		BasisQuantity: mustNumeric(t, 100),
		BasisUnitID:   2,
	}, nil)

	fn, err := s.CreateFoodNutrient(ctx, 11, 4, 12.5, "alice")
	require.NoError(t, err)
	assert.Equal(t, int64(11), fn.ItemID)
	assert.Equal(t, int64(4), fn.NutrientID)
	assert.Equal(t, "Protein", fn.Name)
	assert.Equal(t, "g", fn.Unit)
	assert.InDelta(t, 12.5, fn.Amount, 1e-9)
}

func TestCreateFoodNutrient_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().CreateFoodNutrient(ctx, gomock.Any()).Return(sqlc.CreateFoodNutrientRow{}, errBoom)

	_, err := s.CreateFoodNutrient(ctx, 11, 4, 12.5, "alice")
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "create food nutrient:")
}

func TestDeleteFoodNutrient(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().DeleteFoodNutrient(ctx, sqlc.DeleteFoodNutrientParams{FoodID: 11, NutrientID: 4}).Return(int64(1), nil)
	assert.NoError(t, s.DeleteFoodNutrient(ctx, 11, 4))

	q.EXPECT().DeleteFoodNutrient(ctx, sqlc.DeleteFoodNutrientParams{FoodID: 11, NutrientID: 9}).Return(int64(0), errBoom)
	assert.ErrorIs(t, s.DeleteFoodNutrient(ctx, 11, 9), errBoom)
}

func TestCreateFoodFlavor(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().CreateFoodFlavor(ctx, sqlc.CreateFoodFlavorParams{
		FoodID:    11,
		FlavorID:  2,
		Intensity: 3,
		CreatedBy: "alice",
	}).Return(sqlc.CreateFoodFlavorRow{FoodID: 11, FlavorID: 2, Name: "Spicy", Intensity: 3}, nil)

	ff, err := s.CreateFoodFlavor(ctx, 11, 2, 3, "alice")
	require.NoError(t, err)
	assert.Equal(t, FoodFlavor{ItemID: 11, FlavorID: 2, Name: "Spicy", Intensity: 3}, ff)
}

func TestCreateFoodFlavor_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().CreateFoodFlavor(ctx, gomock.Any()).Return(sqlc.CreateFoodFlavorRow{}, errBoom)

	_, err := s.CreateFoodFlavor(ctx, 11, 2, 3, "alice")
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "create food flavor:")
}

func TestListFoodFlavorsByItem(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().ListFoodFlavorsByItem(ctx, int64(11)).Return([]sqlc.ListFoodFlavorsByItemRow{
		{FlavorID: 1, Name: "Salty", Intensity: 2},
		{FlavorID: 2, Name: "Sweet", Intensity: 5},
	}, nil)

	ffs, err := s.ListFoodFlavorsByItem(ctx, 11)
	require.NoError(t, err)
	require.Len(t, ffs, 2)
	assert.Equal(t, "Salty", ffs[0].Name)
	assert.Equal(t, int16(5), ffs[1].Intensity)
}

func TestListFoodFlavorsByItem_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().ListFoodFlavorsByItem(ctx, int64(11)).Return(nil, errBoom)

	_, err := s.ListFoodFlavorsByItem(ctx, 11)
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "list food flavors by item:")
}

func TestDeleteFoodFlavor(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().DeleteFoodFlavor(ctx, sqlc.DeleteFoodFlavorParams{FoodID: 11, FlavorID: 2}).Return(int64(1), nil)
	assert.NoError(t, s.DeleteFoodFlavor(ctx, 11, 2))

	q.EXPECT().DeleteFoodFlavor(ctx, sqlc.DeleteFoodFlavorParams{FoodID: 11, FlavorID: 9}).Return(int64(0), errBoom)
	assert.ErrorIs(t, s.DeleteFoodFlavor(ctx, 11, 9), errBoom)
}

func TestCountItems(t *testing.T) {
	ctx := context.Background()

	s, q := newTestService(t)
	q.EXPECT().CountItems(ctx, pgtype.Int8{Int64: 7, Valid: true}).Return(int64(42), nil)

	got, err := s.CountItems(ctx, 7)
	require.NoError(t, err)
	assert.Equal(t, int64(42), got)
}

func TestCountItems_Error(t *testing.T) {
	ctx := context.Background()

	s, q := newTestService(t)
	q.EXPECT().CountItems(ctx, gomock.Any()).Return(int64(0), errBoom)

	_, err := s.CountItems(ctx, 7)
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "count items:")
}

func TestListFoodNutrientsByItems(t *testing.T) {
	ctx := context.Background()
	amount, err := numericFromFloat64(12.5)
	require.NoError(t, err)

	s, q := newTestService(t)
	q.EXPECT().ListFoodNutrientsByItems(ctx, []int64{11, 12}).Return([]sqlc.ListFoodNutrientsByItemsRow{
		{FoodID: 11, NutrientID: 4, Name: "Sodium", Unit: pgtype.Text{String: "mg", Valid: true}, Amount: amount, BasisQuantity: mustNumeric(t, 100), BasisUnitID: 2},
		{FoodID: 12, NutrientID: 5, Name: "Sugar", Unit: pgtype.Text{String: "g", Valid: true}, Amount: amount, BasisQuantity: mustNumeric(t, 100), BasisUnitID: 2},
	}, nil)

	fns, err := s.ListFoodNutrientsByItems(ctx, []int64{11, 12})
	require.NoError(t, err)
	require.Len(t, fns, 2)
	assert.Equal(t, int64(11), fns[0].ItemID)
	assert.Equal(t, int64(4), fns[0].NutrientID)
	assert.InDelta(t, 12.5, fns[0].Amount, 1e-9)
	assert.Equal(t, int64(12), fns[1].ItemID)
	assert.Equal(t, int64(5), fns[1].NutrientID)
	assert.InDelta(t, 12.5, fns[1].Amount, 1e-9)
}

func TestListFoodNutrientsByItems_Error(t *testing.T) {
	ctx := context.Background()

	s, q := newTestService(t)
	q.EXPECT().ListFoodNutrientsByItems(ctx, []int64{11}).Return(nil, errBoom)

	_, err := s.ListFoodNutrientsByItems(ctx, []int64{11})
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "list food nutrients by items:")
}

func TestNumericHelpers(t *testing.T) {
	t.Run("numericFromFloat64 rejects NaN", func(t *testing.T) {
		_, err := numericFromFloat64(math.NaN())
		require.Error(t, err)
	})

	t.Run("numericToFloat64 errors on NULL numeric", func(t *testing.T) {
		_, err := numericToFloat64(pgtype.Numeric{})
		require.Error(t, err)
		assert.ErrorContains(t, err, "NULL")
	})
}

func TestCreateIngredient(t *testing.T) {
	ctx := context.Background()
	catID := int64(3)
	unitID := int64(10)

	s, q := newTestService(t)
	q.EXPECT().CreateIngredient(ctx, sqlc.CreateIngredientParams{
		Name:          "All-Purpose Flour",
		CategoryID:    pgtype.Int8{Int64: 3, Valid: true},
		DefaultUnitID: pgtype.Int8{Int64: 10, Valid: true},
		IsActive:      true,
		CreatedBy:     "tester",
		UpdatedBy:     pgtype.Text{String: "tester", Valid: true},
	}).Return(sqlc.InventoryIngredient{
		IngredientID:  9,
		Name:          "All-Purpose Flour",
		CategoryID:    pgtype.Int8{Int64: 3, Valid: true},
		DefaultUnitID: pgtype.Int8{Int64: 10, Valid: true},
		IsActive:      true,
	}, nil)

	in, err := s.CreateIngredient(ctx, Ingredient{
		Name:          "All-Purpose Flour",
		CategoryID:    &catID,
		DefaultUnitID: &unitID,
		IsActive:      true,
	}, "tester")
	require.NoError(t, err)
	assert.Equal(t, int64(9), in.IngredientID)
	assert.Equal(t, "All-Purpose Flour", in.Name)
	require.NotNil(t, in.CategoryID)
	assert.Equal(t, int64(3), *in.CategoryID)
	require.NotNil(t, in.DefaultUnitID)
	assert.Equal(t, int64(10), *in.DefaultUnitID)
	assert.True(t, in.IsActive)
}

func TestCreateIngredient_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().CreateIngredient(ctx, gomock.Any()).Return(sqlc.InventoryIngredient{}, errBoom)

	_, err := s.CreateIngredient(ctx, Ingredient{Name: "x", IsActive: true}, "tester")
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "create ingredient:")
}

func TestGetIngredientByID(t *testing.T) {
	ctx := context.Background()

	s, q := newTestService(t)
	q.EXPECT().GetIngredientByID(ctx, int64(9)).Return(sqlc.InventoryIngredient{
		IngredientID: 9, Name: "All-Purpose Flour", IsActive: true,
	}, nil)

	in, err := s.GetIngredientByID(ctx, 9)
	require.NoError(t, err)
	assert.Equal(t, int64(9), in.IngredientID)
	assert.Nil(t, in.CategoryID)
	assert.Nil(t, in.DefaultUnitID)
}

func TestGetIngredientByID_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().GetIngredientByID(ctx, int64(9)).Return(sqlc.InventoryIngredient{}, errBoom)

	_, err := s.GetIngredientByID(ctx, 9)
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "get ingredient by id:")
}

func TestGetIngredientsByIDs(t *testing.T) {
	ctx := context.Background()

	s, q := newTestService(t)
	q.EXPECT().GetIngredientsByIDs(ctx, []int64{1, 2}).Return([]sqlc.InventoryIngredient{
		{IngredientID: 1, Name: "Flour", IsActive: true},
		{IngredientID: 2, Name: "Sugar", IsActive: true},
	}, nil)

	ins, err := s.GetIngredientsByIDs(ctx, []int64{1, 2})
	require.NoError(t, err)
	require.Len(t, ins, 2)
	assert.Equal(t, "Flour", ins[0].Name)
	assert.Equal(t, "Sugar", ins[1].Name)
}

func TestListIngredients(t *testing.T) {
	ctx := context.Background()

	s, q := newTestService(t)
	q.EXPECT().ListIngredients(ctx, sqlc.ListIngredientsParams{Limit: 10, Offset: 0}).Return([]sqlc.InventoryIngredient{
		{IngredientID: 1, Name: "Flour", IsActive: true},
	}, nil)

	ins, err := s.ListIngredients(ctx, 10, 0)
	require.NoError(t, err)
	require.Len(t, ins, 1)
	assert.Equal(t, "Flour", ins[0].Name)
}

func TestListIngredients_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().ListIngredients(ctx, gomock.Any()).Return(nil, errBoom)

	_, err := s.ListIngredients(ctx, 10, 0)
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "list ingredients:")
}

func TestCountIngredients(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().CountIngredients(ctx).Return(int64(42), nil)

	n, err := s.CountIngredients(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(42), n)
}

func TestUpdateIngredient(t *testing.T) {
	ctx := context.Background()

	unitID := int64(11)
	s, q := newTestService(t)
	q.EXPECT().UpdateIngredient(ctx, sqlc.UpdateIngredientParams{
		IngredientID:  9,
		Name:          "Bread Flour",
		CategoryID:    pgtype.Int8{},
		DefaultUnitID: pgtype.Int8{Int64: 11, Valid: true},
		IsActive:      false,
		UpdatedBy:     pgtype.Text{String: "tester", Valid: true},
	}).Return(sqlc.InventoryIngredient{
		IngredientID:  9,
		Name:          "Bread Flour",
		DefaultUnitID: pgtype.Int8{Int64: 11, Valid: true},
	}, nil)

	in, err := s.UpdateIngredient(ctx, 9, Ingredient{
		Name:          "Bread Flour",
		DefaultUnitID: &unitID,
	}, "tester")
	require.NoError(t, err)
	assert.Equal(t, "Bread Flour", in.Name)
	require.NotNil(t, in.DefaultUnitID)
	assert.Equal(t, int64(11), *in.DefaultUnitID)
	assert.False(t, in.IsActive)
}

func TestUpdateIngredient_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().UpdateIngredient(ctx, gomock.Any()).Return(sqlc.InventoryIngredient{}, errBoom)

	_, err := s.UpdateIngredient(ctx, 9, Ingredient{Name: "x"}, "tester")
	assert.ErrorIs(t, err, errBoom)
	assert.ErrorContains(t, err, "update ingredient:")
}

func TestDeleteIngredient(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().DeleteIngredient(ctx, int64(9)).Return(int64(1), nil)

	require.NoError(t, s.DeleteIngredient(ctx, 9))
}

func TestDeleteIngredient_Error(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().DeleteIngredient(ctx, int64(9)).Return(int64(0), errBoom)

	assert.ErrorIs(t, s.DeleteIngredient(ctx, 9), errBoom)
}

func TestSearchItems_MapsRankParams(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	rank := RankParams{
		FavoriteIDs:  []int64{1},
		PersonalIDs:  []int64{2, 3},
		HouseholdIDs: []int64{4},
		GlobalIDs:    []int64{5},
		SearchTerms:  []string{"milk"},
	}
	user := pgtype.Int8{Int64: 7, Valid: true}
	search := pgtype.Text{String: "milk", Valid: true}
	// Searched tier resolves to IDs; 3 is already engaged personally so the
	// union dedupes it.
	q.EXPECT().MatchItemIDsByTerms(ctx, sqlc.MatchItemIDsByTermsParams{
		SubmittedByUserID: user,
		Search:            search,
		SearchTerms:       rank.SearchTerms,
	}).Return([]int64{3, 6}, nil)
	engaged := []int64{1, 2, 3, 4, 6, 5}
	// RankedItems returns the engaged rows unordered — the service applies
	// the tier sort (deliberately reversed here).
	q.EXPECT().RankedItems(ctx, sqlc.RankedItemsParams{
		SubmittedByUserID: user,
		IncludeDeprecated: pgtype.Bool{Bool: false, Valid: true},
		Search:            search,
		EngagedIds:        engaged,
	}).Return([]sqlc.InventoryItem{
		{ItemID: 5, Name: "Global Milk"},
		{ItemID: 6, Name: "Searched Milk"},
		{ItemID: 4, Name: "Household Milk"},
		{ItemID: 3, Name: "Personal Milk"},
		{ItemID: 2, Name: "Other Milk"},
		{ItemID: 1, Name: "Fav Milk"},
	}, nil)
	// Page of 7 takes all six ranked rows then fills from the remainder at
	// remainder-offset 0. A term is present and no explicit sort was
	// requested, so the fill comes from the relevance-ranked,
	// variant-collapsed query (LEN-198) rather than the plain browse scan.
	q.EXPECT().SearchItemsRanked(ctx, sqlc.SearchItemsRankedParams{
		SubmittedByUserID: user,
		IncludeDeprecated: pgtype.Bool{Bool: false, Valid: true},
		Search:            search,
		EngagedIds:        engaged,
		Limit:             1,
		Offset:            0,
	}).Return([]sqlc.InventoryItem{{ItemID: 42, Name: "Plain Milk"}}, nil)

	got, err := s.SearchItems(ctx, 7, "milk", nil, rank, "", false, false, 7, 0)
	require.NoError(t, err)
	require.Len(t, got, 7)
	// Tier order: favorite 1, personal 2 then 3, household 4, searched 6,
	// global 5, then the index-ordered remainder.
	ids := make([]int64, len(got))
	for i := range got {
		ids[i] = got[i].ItemID
	}
	assert.Equal(t, []int64{1, 2, 3, 4, 6, 5, 42}, ids)
}

func TestSearchItems_PageIntoRemainder(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	rank := RankParams{PersonalIDs: []int64{9}}
	user := pgtype.Int8{Int64: 7, Valid: true}
	engaged := []int64{9}
	q.EXPECT().RankedItems(ctx, sqlc.RankedItemsParams{
		SubmittedByUserID: user,
		IncludeDeprecated: pgtype.Bool{Bool: false, Valid: true},
		Search:            pgtype.Text{Valid: false},
		EngagedIds:        engaged,
	}).Return([]sqlc.InventoryItem{{ItemID: 9, Name: "Used"}}, nil)
	// Offset 2 is past the single ranked row, so the remainder serves the
	// whole page at remainder-offset 1.
	q.EXPECT().SearchItemsRemainder(ctx, sqlc.SearchItemsRemainderParams{
		SubmittedByUserID: user,
		IncludeDeprecated: pgtype.Bool{Bool: false, Valid: true},
		Search:            pgtype.Text{Valid: false},
		EngagedIds:        engaged,
		Limit:             3,
		Offset:            1,
	}).Return([]sqlc.InventoryItem{
		{ItemID: 10, Name: "B"},
		{ItemID: 11, Name: "C"},
		{ItemID: 12, Name: "D"},
	}, nil)

	got, err := s.SearchItems(ctx, 7, "", nil, rank, "", false, false, 3, 2)
	require.NoError(t, err)
	require.Len(t, got, 3)
	assert.Equal(t, int64(10), got[0].ItemID)
}

func TestSearchItems_NoEngagement(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	// No engagement signals: no RankedItems/term-match calls at all — the
	// remainder serves the page directly (cold start).
	q.EXPECT().SearchItemsRemainder(ctx, sqlc.SearchItemsRemainderParams{
		SubmittedByUserID: pgtype.Int8{Int64: 7, Valid: true},
		IncludeDeprecated: pgtype.Bool{Bool: false, Valid: true},
		Search:            pgtype.Text{Valid: false},
		EngagedIds:        nil,
		Limit:             2,
		Offset:            0,
	}).Return([]sqlc.InventoryItem{{ItemID: 1, Name: "A"}, {ItemID: 2, Name: "B"}}, nil)

	got, err := s.SearchItems(ctx, 7, "", nil, RankParams{}, "", false, false, 2, 0)
	require.NoError(t, err)
	require.Len(t, got, 2)
}

func TestSearchBrands_MapsRankParams(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	rank := RankParams{PersonalIDs: []int64{9}, GlobalIDs: []int64{8}, SearchTerms: []string{"acme"}}
	q.EXPECT().SearchBrands(ctx, sqlc.SearchBrandsParams{
		SubmittedByUserID: pgtype.Int8{Int64: 7, Valid: true},
		RegexpReplace:     "acme",
		Limit:             5,
		PersonalIds:       rank.PersonalIDs,
		HouseholdIds:      rank.HouseholdIDs,
		SearchTerms:       rank.SearchTerms,
		GlobalIds:         rank.GlobalIDs,
	}).Return([]sqlc.InventoryBrand{{BrandID: 9, Name: "Acme"}}, nil)

	got, err := s.SearchBrands(ctx, "acme", 7, rank, 5)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, int64(9), got[0].BrandID)
}

func TestSearchIngredients_MapsRankParams(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	rank := RankParams{PersonalIDs: []int64{4}}
	q.EXPECT().SearchIngredients(ctx, sqlc.SearchIngredientsParams{
		Search:       pgtype.Text{String: "flour", Valid: true},
		PersonalIds:  rank.PersonalIDs,
		HouseholdIds: rank.HouseholdIDs,
		SearchTerms:  rank.SearchTerms,
		GlobalIds:    rank.GlobalIDs,
		Limit:        10,
		Offset:       0,
	}).Return([]sqlc.InventoryIngredient{{IngredientID: 4, Name: "Flour"}}, nil)

	got, err := s.SearchIngredients(ctx, "flour", rank, "", false, 10, 0)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, int64(4), got[0].IngredientID)
}

func TestGetOrCreateIngredient_Existing(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().FindIngredientByNormalizedName(ctx, "corn").
		Return(sqlc.InventoryIngredient{IngredientID: 9, Name: "corn", IsActive: true}, nil)

	in, _, err := s.GetOrCreateIngredient(ctx, "  CORN  ", nil, nil, "alice")
	require.NoError(t, err)
	assert.Equal(t, int64(9), in.IngredientID)
}

func TestGetOrCreateIngredient_Creates(t *testing.T) {
	ctx := context.Background()
	catID, unitID := int64(3), int64(4)
	s, q := newTestService(t)
	q.EXPECT().FindIngredientByNormalizedName(ctx, "polenta").Return(sqlc.InventoryIngredient{}, pgx.ErrNoRows)
	q.EXPECT().CreateIngredient(ctx, sqlc.CreateIngredientParams{
		Name:          "polenta",
		CategoryID:    pgtype.Int8{Int64: 3, Valid: true},
		DefaultUnitID: pgtype.Int8{Int64: 4, Valid: true},
		IsActive:      true,
		CreatedBy:     "alice",
		UpdatedBy:     pgtype.Text{String: "alice", Valid: true},
	}).Return(sqlc.InventoryIngredient{IngredientID: 12, Name: "polenta", IsActive: true}, nil)

	in, _, err := s.GetOrCreateIngredient(ctx, "  polenta ", &catID, &unitID, "alice")
	require.NoError(t, err)
	assert.Equal(t, int64(12), in.IngredientID)
}

func TestGetOrCreateIngredient_InsertRace(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().FindIngredientByNormalizedName(ctx, "corn").Return(sqlc.InventoryIngredient{}, pgx.ErrNoRows)
	q.EXPECT().CreateIngredient(ctx, gomock.Any()).
		Return(sqlc.InventoryIngredient{}, &pgconn.PgError{Code: "23505"})
	// The losing inserter re-reads and returns the winner's row.
	q.EXPECT().FindIngredientByNormalizedName(ctx, "corn").
		Return(sqlc.InventoryIngredient{IngredientID: 9, Name: "corn"}, nil)

	in, _, err := s.GetOrCreateIngredient(ctx, "corn", nil, nil, "alice")
	require.NoError(t, err)
	assert.Equal(t, int64(9), in.IngredientID)
}

func TestGetOrCreateIngredient_Blank(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestService(t)
	_, _, err := s.GetOrCreateIngredient(ctx, "   ", nil, nil, "alice")
	assert.ErrorIs(t, err, domainerr.ErrValidation)
}

func TestResolveItemIngredient(t *testing.T) {
	ctx := context.Background()
	params := sqlc.GetItemIngredientParams{ItemID: 11, HouseholdID: 2}

	t.Run("override wins", func(t *testing.T) {
		s, q := newTestService(t)
		q.EXPECT().GetItemIngredient(ctx, params).Return(sqlc.GetItemIngredientRow{
			OverrideIngredientID: pgtype.Int8{Int64: 8, Valid: true},
			IngredientID:         pgtype.Int8{Int64: 7, Valid: true},
		}, nil)
		got, err := s.ResolveItemIngredient(ctx, 2, 11)
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, int64(8), *got)
	})

	t.Run("catalog link", func(t *testing.T) {
		s, q := newTestService(t)
		q.EXPECT().GetItemIngredient(ctx, params).Return(sqlc.GetItemIngredientRow{
			IngredientID: pgtype.Int8{Int64: 7, Valid: true},
		}, nil)
		got, err := s.ResolveItemIngredient(ctx, 2, 11)
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, int64(7), *got)
	})

	t.Run("unlinked", func(t *testing.T) {
		s, q := newTestService(t)
		q.EXPECT().GetItemIngredient(ctx, params).Return(sqlc.GetItemIngredientRow{}, nil)
		got, err := s.ResolveItemIngredient(ctx, 2, 11)
		require.NoError(t, err)
		assert.Nil(t, got)
	})
}

func TestResolveIngredientItems(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().ListItemsForIngredient(ctx, sqlc.ListItemsForIngredientParams{
		IngredientID:      7,
		HouseholdID:       2,
		SubmittedByUserID: pgtype.Int8{Int64: 5, Valid: true},
	}).Return([]sqlc.InventoryItem{{ItemID: 11, Name: "Green Giant Corn"}}, nil)

	items, err := s.ResolveIngredientItems(ctx, 2, 7, 5)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "Green Giant Corn", items[0].Name)
}

func TestMergeIngredients(t *testing.T) {
	ctx := context.Background()
	nn := func(v int64) pgtype.Int8 { return pgtype.Int8{Int64: v, Valid: true} }

	t.Run("repoints every reference then deletes source", func(t *testing.T) {
		s, q := newTestService(t)
		q.EXPECT().GetIngredientByID(ctx, int64(1)).Return(sqlc.InventoryIngredient{IngredientID: 1}, nil)
		q.EXPECT().GetIngredientByID(ctx, int64(2)).Return(sqlc.InventoryIngredient{IngredientID: 2}, nil)
		q.EXPECT().MergeIngredientRefsItem(ctx, sqlc.MergeIngredientRefsItemParams{IngredientID: nn(1), IngredientID_2: nn(2)}).Return(nil)
		q.EXPECT().MergeIngredientRefsOverride(ctx, sqlc.MergeIngredientRefsOverrideParams{IngredientID: 1, IngredientID_2: 2}).Return(nil)
		q.EXPECT().MergeIngredientRefsUsual(ctx, sqlc.MergeIngredientRefsUsualParams{IngredientID: 1, IngredientID_2: 2}).Return(nil)
		q.EXPECT().DeleteIngredientRefsUsual(ctx, int64(1)).Return(nil)
		q.EXPECT().MergeIngredientRefsRecipeItem(ctx, sqlc.MergeIngredientRefsRecipeItemParams{IngredientID: nn(1), IngredientID_2: nn(2)}).Return(nil)
		q.EXPECT().DemoteIngredientRefsRecipeItem(ctx, nn(1)).Return(nil)
		q.EXPECT().DeleteIngredientRefsRecipeItem(ctx, nn(1)).Return(nil)
		q.EXPECT().MergeIngredientRefsMealSlot(ctx, sqlc.MergeIngredientRefsMealSlotParams{IngredientID: nn(1), IngredientID_2: nn(2)}).Return(nil)
		q.EXPECT().DemoteIngredientRefsMealSlot(ctx, nn(1)).Return(nil)
		q.EXPECT().DeleteIngredientRefsMealSlot(ctx, nn(1)).Return(nil)
		q.EXPECT().MergeIngredientRefsEventRecipeItem(ctx, sqlc.MergeIngredientRefsEventRecipeItemParams{IngredientID: nn(1), IngredientID_2: nn(2)}).Return(nil)
		q.EXPECT().DemoteIngredientRefsEventRecipeItem(ctx, nn(1)).Return(nil)
		q.EXPECT().DeleteIngredientRefsEventRecipeItem(ctx, nn(1)).Return(nil)
		q.EXPECT().MergeIngredientRefsGroceryLine(ctx, sqlc.MergeIngredientRefsGroceryLineParams{IngredientID: nn(1), IngredientID_2: nn(2)}).Return(nil)
		q.EXPECT().DemoteIngredientRefsGroceryLine(ctx, nn(1)).Return(nil)
		q.EXPECT().DeleteIngredientRefsGroceryLine(ctx, nn(1)).Return(nil)
		q.EXPECT().MergeIngredientRefsAisle(ctx, sqlc.MergeIngredientRefsAisleParams{IngredientID: nn(1), IngredientID_2: nn(2)}).Return(nil)
		q.EXPECT().DeleteIngredientRefsAisle(ctx, nn(1)).Return(nil)
		q.EXPECT().MergeIngredientRefsRoute(ctx, sqlc.MergeIngredientRefsRouteParams{IngredientID: nn(1), IngredientID_2: nn(2)}).Return(nil)
		q.EXPECT().DeleteIngredientRefsRoute(ctx, nn(1)).Return(nil)
		q.EXPECT().DeleteIngredient(ctx, int64(1)).Return(int64(1), nil)

		require.NoError(t, s.MergeIngredients(ctx, 1, 2))
	})

	t.Run("same id rejected", func(t *testing.T) {
		s, _ := newTestService(t)
		assert.ErrorIs(t, s.MergeIngredients(ctx, 7, 7), domainerr.ErrValidation)
	})

	t.Run("missing source", func(t *testing.T) {
		s, q := newTestService(t)
		q.EXPECT().GetIngredientByID(ctx, int64(1)).Return(sqlc.InventoryIngredient{}, pgx.ErrNoRows)
		assert.Error(t, s.MergeIngredients(ctx, 1, 2))
	})
}

// ---------- allergen suggestion review queue (LEN-23) ----------

func TestCreateAllergenSuggestions(t *testing.T) {
	ctx := context.Background()

	t.Run("creates ingredient and item rows", func(t *testing.T) {
		s, q := newTestService(t)
		rid := int64(10)
		uid := int64(7)
		q.EXPECT().CreateAllergenSuggestion(ctx, sqlc.CreateAllergenSuggestionParams{
			RecipeID:          pgtype.Int8{Int64: 10, Valid: true},
			TargetKind:        "ingredient",
			IngredientID:      pgtype.Int8{Int64: 51, Valid: true},
			AllergenID:        2,
			Kind:              "contains",
			Rationale:         pgtype.Text{String: "flour", Valid: true},
			SuggestedByUserID: pgtype.Int8{Int64: 7, Valid: true},
			CreatedBy:         "admin@example.com",
		}).Return(sqlc.InventoryAllergenSuggestion{AllergenSuggestionID: 100}, nil)
		q.EXPECT().CreateAllergenSuggestion(ctx, sqlc.CreateAllergenSuggestionParams{
			RecipeID:          pgtype.Int8{Int64: 10, Valid: true},
			TargetKind:        "item",
			ItemID:            pgtype.Int8{Int64: 200, Valid: true},
			AllergenID:        1,
			Kind:              "may_contain",
			SuggestedByUserID: pgtype.Int8{Int64: 7, Valid: true},
			CreatedBy:         "admin@example.com",
		}).Return(sqlc.InventoryAllergenSuggestion{AllergenSuggestionID: 101}, nil)

		got, err := s.CreateAllergenSuggestions(ctx, []NewAllergenSuggestion{
			{RecipeID: &rid, TargetKind: "ingredient", TargetID: 51, AllergenID: 2, Kind: "contains", Rationale: "flour", SuggestedBy: &uid},
			{RecipeID: &rid, TargetKind: "item", TargetID: 200, AllergenID: 1, Kind: "may_contain", SuggestedBy: &uid},
		}, "admin@example.com")
		require.NoError(t, err)
		require.Len(t, got, 2)
		assert.Equal(t, int64(100), got[0].AllergenSuggestionID)
		assert.Equal(t, int64(101), got[1].AllergenSuggestionID)
	})

	t.Run("pending duplicate skipped", func(t *testing.T) {
		s, q := newTestService(t)
		q.EXPECT().CreateAllergenSuggestion(ctx, gomock.Any()).Return(sqlc.InventoryAllergenSuggestion{}, pgx.ErrNoRows)
		got, err := s.CreateAllergenSuggestions(ctx, []NewAllergenSuggestion{
			{TargetKind: "ingredient", TargetID: 51, AllergenID: 2, Kind: "contains"},
		}, "admin@example.com")
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("invalid kind rejected before insert", func(t *testing.T) {
		s, _ := newTestService(t)
		_, err := s.CreateAllergenSuggestions(ctx, []NewAllergenSuggestion{
			{TargetKind: "ingredient", TargetID: 51, AllergenID: 2, Kind: "bogus"},
		}, "admin@example.com")
		assert.Error(t, err)
	})

	t.Run("invalid target rejected", func(t *testing.T) {
		s, _ := newTestService(t)
		_, err := s.CreateAllergenSuggestions(ctx, []NewAllergenSuggestion{
			{TargetKind: "recipe", TargetID: 51, AllergenID: 2, Kind: "contains"},
		}, "admin@example.com")
		assert.Error(t, err)
	})
}

func TestAcceptAllergenSuggestion(t *testing.T) {
	ctx := context.Background()
	pending := func() sqlc.InventoryAllergenSuggestion {
		return sqlc.InventoryAllergenSuggestion{
			AllergenSuggestionID: 5,
			TargetKind:           "ingredient",
			IngredientID:         pgtype.Int8{Int64: 51, Valid: true},
			AllergenID:           2,
			Kind:                 "contains",
			Status:               "pending",
		}
	}

	t.Run("ingredient flag + status in one tx", func(t *testing.T) {
		s, q := newTestService(t)
		q.EXPECT().SetAllergenSuggestionStatus(ctx, sqlc.SetAllergenSuggestionStatusParams{
			AllergenSuggestionID: 5,
			Status:               "accepted",
			ReviewedByUserID:     pgtype.Int8{Int64: 9, Valid: true},
			UpdatedBy:            pgtype.Text{String: "admin@example.com", Valid: true},
		}).Return(pending(), nil)
		q.EXPECT().UpsertIngredientAllergen(ctx, sqlc.UpsertIngredientAllergenParams{
			IngredientID: 51,
			AllergenID:   2,
			Kind:         "contains",
			CreatedBy:    "admin@example.com",
			UpdatedBy:    pgtype.Text{String: "admin@example.com", Valid: true},
		}).Return(int64(1), nil)
		require.NoError(t, s.AcceptAllergenSuggestion(ctx, 5, 9, "admin@example.com"))
	})

	t.Run("item flag path", func(t *testing.T) {
		s, q := newTestService(t)
		row := pending()
		row.TargetKind = "item"
		row.IngredientID = pgtype.Int8{}
		row.ItemID = pgtype.Int8{Int64: 200, Valid: true}
		q.EXPECT().SetAllergenSuggestionStatus(ctx, gomock.Any()).Return(row, nil)
		q.EXPECT().UpsertItemAllergen(ctx, sqlc.UpsertItemAllergenParams{
			ItemID:     200,
			AllergenID: 2,
			Kind:       "contains",
			CreatedBy:  "admin@example.com",
			UpdatedBy:  pgtype.Text{String: "admin@example.com", Valid: true},
		}).Return(int64(1), nil)
		require.NoError(t, s.AcceptAllergenSuggestion(ctx, 5, 9, "admin@example.com"))
	})

	t.Run("already reviewed returns error", func(t *testing.T) {
		s, q := newTestService(t)
		q.EXPECT().SetAllergenSuggestionStatus(ctx, gomock.Any()).
			Return(sqlc.InventoryAllergenSuggestion{}, pgx.ErrNoRows)
		assert.Error(t, s.AcceptAllergenSuggestion(ctx, 5, 9, "admin@example.com"))
	})

	t.Run("flag write failure rolls back", func(t *testing.T) {
		s, q := newTestService(t)
		q.EXPECT().SetAllergenSuggestionStatus(ctx, gomock.Any()).Return(pending(), nil)
		q.EXPECT().UpsertIngredientAllergen(ctx, gomock.Any()).Return(int64(0), errBoom)
		assert.Error(t, s.AcceptAllergenSuggestion(ctx, 5, 9, "admin@example.com"))
	})
}

func TestDismissAllergenSuggestion(t *testing.T) {
	ctx := context.Background()

	t.Run("marks dismissed", func(t *testing.T) {
		s, q := newTestService(t)
		q.EXPECT().SetAllergenSuggestionStatus(ctx, sqlc.SetAllergenSuggestionStatusParams{
			AllergenSuggestionID: 5,
			Status:               "dismissed",
			ReviewedByUserID:     pgtype.Int8{Int64: 9, Valid: true},
			UpdatedBy:            pgtype.Text{String: "admin@example.com", Valid: true},
		}).Return(sqlc.InventoryAllergenSuggestion{AllergenSuggestionID: 5, Status: "dismissed"}, nil)
		require.NoError(t, s.DismissAllergenSuggestion(ctx, 5, 9, "admin@example.com"))
	})

	t.Run("already reviewed errors", func(t *testing.T) {
		s, q := newTestService(t)
		q.EXPECT().SetAllergenSuggestionStatus(ctx, gomock.Any()).
			Return(sqlc.InventoryAllergenSuggestion{}, pgx.ErrNoRows)
		assert.Error(t, s.DismissAllergenSuggestion(ctx, 5, 9, "admin@example.com"))
	})
}

// The catalog-change hook invalidates the recipeimport mapping snapshot; it
// must fire on every write that changes the name-indexed catalog (items,
// ingredients, units) and stay silent on link-only writes.
func TestCatalogChangeHook(t *testing.T) {
	ctx := context.Background()

	fires := []struct {
		name   string
		expect func(q *mock.MockQuerier)
		call   func(s *Service) error
	}{
		{"CreateItem", func(q *mock.MockQuerier) {
			q.EXPECT().CreateItem(ctx, gomock.Any()).Return(sqlc.InventoryItem{}, nil)
		}, func(s *Service) error {
			_, err := s.CreateItem(ctx, Item{Name: "Flour"}, "admin@example.com")
			return err
		}},
		{"SubmitItem", func(q *mock.MockQuerier) {
			q.EXPECT().CreateItem(ctx, gomock.Any()).Return(sqlc.InventoryItem{}, nil)
		}, func(s *Service) error {
			_, err := s.SubmitItem(ctx, Item{Name: "Flour"}, 5, "user@example.com")
			return err
		}},
		{"SetItemStatus", func(q *mock.MockQuerier) {
			q.EXPECT().SetItemStatus(ctx, gomock.Any()).Return(int64(1), nil)
		}, func(s *Service) error {
			return s.SetItemStatus(ctx, 7, ItemStatusApproved, 9, "admin@example.com")
		}},
		{"UpdateItem", func(q *mock.MockQuerier) {
			q.EXPECT().UpdateItem(ctx, gomock.Any()).Return(int64(1), nil)
		}, func(s *Service) error {
			return s.UpdateItem(ctx, 7, Item{Name: "Bread Flour"}, "admin@example.com")
		}},
		{"DeleteItem", func(q *mock.MockQuerier) {
			q.EXPECT().DeleteItem(ctx, int64(7)).Return(int64(1), nil)
		}, func(s *Service) error {
			return s.DeleteItem(ctx, 7)
		}},
		{"CreateIngredient", func(q *mock.MockQuerier) {
			q.EXPECT().CreateIngredient(ctx, gomock.Any()).Return(sqlc.InventoryIngredient{}, nil)
		}, func(s *Service) error {
			_, err := s.CreateIngredient(ctx, Ingredient{Name: "flour"}, "admin@example.com")
			return err
		}},
		{"UpdateIngredient", func(q *mock.MockQuerier) {
			q.EXPECT().UpdateIngredient(ctx, gomock.Any()).Return(sqlc.InventoryIngredient{}, nil)
		}, func(s *Service) error {
			_, err := s.UpdateIngredient(ctx, 7, Ingredient{Name: "bread flour"}, "admin@example.com")
			return err
		}},
		{"DeleteIngredient", func(q *mock.MockQuerier) {
			q.EXPECT().DeleteIngredient(ctx, int64(7)).Return(int64(1), nil)
		}, func(s *Service) error {
			return s.DeleteIngredient(ctx, 7)
		}},
		{"GetOrCreateIngredient creates", func(q *mock.MockQuerier) {
			q.EXPECT().FindIngredientByNormalizedName(ctx, "flour").Return(sqlc.InventoryIngredient{}, pgx.ErrNoRows)
			q.EXPECT().CreateIngredient(ctx, gomock.Any()).Return(sqlc.InventoryIngredient{}, nil)
		}, func(s *Service) error {
			_, _, err := s.GetOrCreateIngredient(ctx, "Flour", nil, nil, "admin@example.com")
			return err
		}},
		{"CreateUnit", func(q *mock.MockQuerier) {
			q.EXPECT().CreateUnit(ctx, gomock.Any()).Return(sqlc.InventoryUnit{}, nil)
		}, func(s *Service) error {
			_, err := s.CreateUnit(ctx, Unit{Name: "pinch", Kind: "count"}, "admin@example.com")
			return err
		}},
	}
	for _, tc := range fires {
		t.Run("fires on "+tc.name, func(t *testing.T) {
			s, q := newTestService(t)
			var calls atomic.Int64
			s.SetCatalogChangeHook(func() { calls.Add(1) })
			tc.expect(q)
			require.NoError(t, tc.call(s))
			assert.Equal(t, int64(1), calls.Load())
		})
	}

	t.Run("fires on MergeIngredients", func(t *testing.T) {
		s, q := newTestService(t)
		var calls atomic.Int64
		s.SetCatalogChangeHook(func() { calls.Add(1) })
		// Merge runs inside InTx — the pool stub replays every statement
		// on the shared mock.
		q.EXPECT().GetIngredientByID(ctx, gomock.Any()).Return(sqlc.InventoryIngredient{}, nil).Times(2)
		q.EXPECT().MergeIngredientRefsItem(ctx, gomock.Any()).Return(nil)
		q.EXPECT().MergeIngredientRefsOverride(ctx, gomock.Any()).Return(nil)
		q.EXPECT().MergeIngredientRefsUsual(ctx, gomock.Any()).Return(nil)
		q.EXPECT().DeleteIngredientRefsUsual(ctx, gomock.Any()).Return(nil)
		q.EXPECT().MergeIngredientRefsRecipeItem(ctx, gomock.Any()).Return(nil)
		q.EXPECT().DemoteIngredientRefsRecipeItem(ctx, gomock.Any()).Return(nil)
		q.EXPECT().DeleteIngredientRefsRecipeItem(ctx, gomock.Any()).Return(nil)
		q.EXPECT().MergeIngredientRefsMealSlot(ctx, gomock.Any()).Return(nil)
		q.EXPECT().DemoteIngredientRefsMealSlot(ctx, gomock.Any()).Return(nil)
		q.EXPECT().DeleteIngredientRefsMealSlot(ctx, gomock.Any()).Return(nil)
		q.EXPECT().MergeIngredientRefsEventRecipeItem(ctx, gomock.Any()).Return(nil)
		q.EXPECT().DemoteIngredientRefsEventRecipeItem(ctx, gomock.Any()).Return(nil)
		q.EXPECT().DeleteIngredientRefsEventRecipeItem(ctx, gomock.Any()).Return(nil)
		q.EXPECT().MergeIngredientRefsGroceryLine(ctx, gomock.Any()).Return(nil)
		q.EXPECT().DemoteIngredientRefsGroceryLine(ctx, gomock.Any()).Return(nil)
		q.EXPECT().DeleteIngredientRefsGroceryLine(ctx, gomock.Any()).Return(nil)
		q.EXPECT().MergeIngredientRefsAisle(ctx, gomock.Any()).Return(nil)
		q.EXPECT().DeleteIngredientRefsAisle(ctx, gomock.Any()).Return(nil)
		q.EXPECT().MergeIngredientRefsRoute(ctx, gomock.Any()).Return(nil)
		q.EXPECT().DeleteIngredientRefsRoute(ctx, gomock.Any()).Return(nil)
		q.EXPECT().DeleteIngredient(ctx, int64(1)).Return(int64(1), nil)
		require.NoError(t, s.MergeIngredients(ctx, 1, 2))
		assert.Equal(t, int64(1), calls.Load())
	})

	silent := []struct {
		name   string
		expect func(q *mock.MockQuerier)
		call   func(s *Service) error
	}{
		{"CreateBrand", func(q *mock.MockQuerier) {
			q.EXPECT().CreateBrand(ctx, gomock.Any()).Return(sqlc.InventoryBrand{}, nil)
		}, func(s *Service) error {
			_, err := s.CreateBrand(ctx, "Acme", "admin@example.com")
			return err
		}},
		{"SetItemIngredient", func(q *mock.MockQuerier) {
			q.EXPECT().SetItemIngredient(ctx, gomock.Any()).Return(int64(1), nil)
		}, func(s *Service) error {
			id := int64(3)
			return s.SetItemIngredient(ctx, 7, &id, "admin@example.com")
		}},
		{"GetOrCreateIngredient hit", func(q *mock.MockQuerier) {
			q.EXPECT().FindIngredientByNormalizedName(ctx, "flour").Return(sqlc.InventoryIngredient{IngredientID: 4, Name: "flour"}, nil)
		}, func(s *Service) error {
			_, _, err := s.GetOrCreateIngredient(ctx, "Flour", nil, nil, "admin@example.com")
			return err
		}},
	}
	for _, tc := range silent {
		t.Run("silent on "+tc.name, func(t *testing.T) {
			s, q := newTestService(t)
			var calls atomic.Int64
			s.SetCatalogChangeHook(func() { calls.Add(1) })
			tc.expect(q)
			require.NoError(t, tc.call(s))
			assert.Equal(t, int64(0), calls.Load())
		})
	}
}

func allergenRows() []sqlc.InventoryAllergen {
	return []sqlc.InventoryAllergen{
		{AllergenID: 1, Name: "Peanuts", IsActive: true},
		{AllergenID: 2, Name: "Dairy", IsActive: true},
	}
}

func TestListAllergens_CacheHit(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	// Two reads inside the TTL issue a single DB round-trip.
	q.EXPECT().ListAllergens(ctx).Return(allergenRows(), nil).Times(1)

	first, err := s.ListAllergens(ctx)
	require.NoError(t, err)
	second, err := s.ListAllergens(ctx)
	require.NoError(t, err)
	assert.Equal(t, first, second)
	assert.Len(t, first, 2)
}

func TestListAllergens_CacheReturnsCopy(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().ListAllergens(ctx).Return(allergenRows(), nil).Times(1)

	first, err := s.ListAllergens(ctx)
	require.NoError(t, err)
	// Mutating the caller's slice must not corrupt the shared cache entry.
	first[0].Name = "vandalized"
	second, err := s.ListAllergens(ctx)
	require.NoError(t, err)
	assert.Equal(t, "Peanuts", second[0].Name)
}

func TestListAllergens_CacheExpiry(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	// A zero TTL expires entries immediately, so every read hits the DB.
	orig := allergenCacheTTL
	allergenCacheTTL = 0
	t.Cleanup(func() { allergenCacheTTL = orig })
	q.EXPECT().ListAllergens(ctx).Return(allergenRows(), nil).Times(2)

	_, err := s.ListAllergens(ctx)
	require.NoError(t, err)
	_, err = s.ListAllergens(ctx)
	require.NoError(t, err)
}

func TestCreateAllergen_InvalidatesCache(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().ListAllergens(ctx).Return(allergenRows(), nil).Times(2)
	q.EXPECT().CreateAllergen(ctx, gomock.Any()).
		Return(sqlc.InventoryAllergen{AllergenID: 3, Name: "Sesame", IsActive: true}, nil)

	_, err := s.ListAllergens(ctx)
	require.NoError(t, err)
	_, err = s.CreateAllergen(ctx, "Sesame", "", "admin@example.com")
	require.NoError(t, err)
	// The write invalidated the cache, so the next read goes to the DB.
	_, err = s.ListAllergens(ctx)
	require.NoError(t, err)
}

func TestUpdateAllergen_InvalidatesCache(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().ListAllergens(ctx).Return(allergenRows(), nil).Times(2)
	q.EXPECT().UpdateAllergen(ctx, gomock.Any()).
		Return(sqlc.InventoryAllergen{AllergenID: 1, Name: "Peanuts", IsActive: false}, nil)

	_, err := s.ListAllergens(ctx)
	require.NoError(t, err)
	_, err = s.UpdateAllergen(ctx, 1, "Peanuts", "", false, "admin@example.com")
	require.NoError(t, err)
	_, err = s.ListAllergens(ctx)
	require.NoError(t, err)
}

func TestListAllergens_InTxBypassesCache(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	// In-transaction reads never touch the shared cache: they could observe
	// uncommitted writes that must not leak to other readers on rollback.
	q.EXPECT().ListAllergens(ctx).Return(allergenRows(), nil).Times(3)

	txSvc := s.WithTx(&dbtxtest.Tx{})
	_, err := txSvc.ListAllergens(ctx)
	require.NoError(t, err)
	_, err = txSvc.ListAllergens(ctx)
	require.NoError(t, err)

	// The in-tx reads also must not have populated the parent cache.
	_, err = s.ListAllergens(ctx)
	require.NoError(t, err)
	_, err = s.ListAllergens(ctx)
	require.NoError(t, err)
}

func unitRow(id int64, name, abbr string) sqlc.InventoryUnit {
	return sqlc.InventoryUnit{
		UnitID:       id,
		Name:         name,
		Abbreviation: pgtype.Text{String: abbr, Valid: abbr != ""},
		Kind:         "volume",
		IsActive:     true,
	}
}

func TestGetUnitByName_CacheHit(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	// Repeated resolution of one unit — the per-line write-path pattern —
	// issues a single DB round-trip.
	q.EXPECT().GetUnitByName(ctx, "cup").Return(unitRow(1, "cup", "c"), nil).Times(1)

	first, err := s.GetUnitByName(ctx, "cup")
	require.NoError(t, err)
	second, err := s.GetUnitByName(ctx, "cup")
	require.NoError(t, err)
	assert.Equal(t, first, second)
	assert.Equal(t, int64(1), first.UnitID)
}

func TestGetUnitByName_CaseInsensitiveCoalescing(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	// The SQL match is case-insensitive, so differently-cased inputs share
	// one cache entry.
	q.EXPECT().GetUnitByName(ctx, "Cup").Return(unitRow(1, "cup", "c"), nil).Times(1)

	_, err := s.GetUnitByName(ctx, "Cup")
	require.NoError(t, err)
	_, err = s.GetUnitByName(ctx, "cup")
	require.NoError(t, err)
	_, err = s.GetUnitByName(ctx, "CUP")
	require.NoError(t, err)
}

func TestGetUnitByName_ErrorsNotCached(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	// Unknown units must keep hitting the DB — negative caching would
	// wrongly reject a unit created moments later.
	q.EXPECT().GetUnitByName(ctx, "furlong").Return(sqlc.InventoryUnit{}, errBoom).Times(2)

	_, err := s.GetUnitByName(ctx, "furlong")
	assert.ErrorIs(t, err, errBoom)
	_, err = s.GetUnitByName(ctx, "furlong")
	assert.ErrorIs(t, err, errBoom)
}

func TestGetUnitByName_CacheExpiry(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	orig := unitCacheTTL
	unitCacheTTL = 0
	t.Cleanup(func() { unitCacheTTL = orig })
	q.EXPECT().GetUnitByName(ctx, "cup").Return(unitRow(1, "cup", "c"), nil).Times(2)

	_, err := s.GetUnitByName(ctx, "cup")
	require.NoError(t, err)
	_, err = s.GetUnitByName(ctx, "cup")
	require.NoError(t, err)
}

func TestCreateUnit_InvalidatesCache(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().GetUnitByName(ctx, "cup").Return(unitRow(1, "cup", "c"), nil).Times(2)
	q.EXPECT().CreateUnit(ctx, gomock.Any()).Return(unitRow(2, "pinch", ""), nil)

	_, err := s.GetUnitByName(ctx, "cup")
	require.NoError(t, err)
	_, err = s.CreateUnit(ctx, Unit{Name: "pinch", Kind: "volume"}, "admin@example.com")
	require.NoError(t, err)
	_, err = s.GetUnitByName(ctx, "cup")
	require.NoError(t, err)
}

func TestGetUnitByName_InTxBypassesCache(t *testing.T) {
	ctx := context.Background()
	s, q := newTestService(t)
	q.EXPECT().GetUnitByName(ctx, "cup").Return(unitRow(1, "cup", "c"), nil).Times(3)

	txSvc := s.WithTx(&dbtxtest.Tx{})
	_, err := txSvc.GetUnitByName(ctx, "cup")
	require.NoError(t, err)
	_, err = txSvc.GetUnitByName(ctx, "cup")
	require.NoError(t, err)

	// In-tx reads must not populate the parent cache either.
	_, err = s.GetUnitByName(ctx, "cup")
	require.NoError(t, err)
	_, err = s.GetUnitByName(ctx, "cup")
	require.NoError(t, err)
}
