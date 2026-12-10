package data

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	paginationV1 "go-wind-admin/third_party/go-crud/api/gen/go/pagination/v1"
	crudViewer "go-wind-admin/third_party/go-crud/viewer"

	"go-wind-admin/app/admin/service/internal/data/ent/position"
	"go-wind-admin/app/admin/service/internal/data/enttest"

	identityV1 "go-wind-admin/api/gen/go/identity/service/v1"
)

// newPositionScopeFixture 四个岗位：2 个单元 × 2 个创建人，code 为 P<单元><创建人>。
func newPositionScopeFixture(t *testing.T) (*PositionRepo, map[string]uint32) {
	t.Helper()
	repo := newPositionRepoSqlite(t)
	sys := enttest.NewSystemContext(context.Background())
	ids := map[string]uint32{}
	for _, row := range []struct {
		code string
		unit uint32
		by   uint32
	}{
		{"P101_11", 101, 11},
		{"P101_12", 101, 12},
		{"P102_11", 102, 11},
		{"P102_12", 102, 12},
	} {
		p, err := repo.entClient.Client().Position.Create().
			SetName(row.code).
			SetCode(row.code).
			SetOrgUnitID(row.unit).
			SetCreatedBy(row.by).
			SetStatus(position.StatusOn).
			Save(sys)
		require.NoError(t, err)
		ids[row.code] = p.ID
	}
	return repo, ids
}

func visiblePositionCodes(t *testing.T, repo *PositionRepo, ctx context.Context) []string {
	t.Helper()
	listed, err := repo.List(ctx, &paginationV1.PagingRequest{})
	require.NoError(t, err)
	out := make([]string, 0, len(listed.GetItems()))
	for _, item := range listed.GetItems() {
		out = append(out, item.GetCode())
	}
	n, err := repo.Count(ctx, &paginationV1.PagingRequest{})
	require.NoError(t, err)
	require.Equal(t, len(out), n, "Count 与 List 的范围一致")
	require.EqualValues(t, len(out), listed.GetTotal(), "List total 与条目一致")
	return out
}

// TestPositionDataScopeGuard 岗位：ALL 全量，UNIT 按 org_unit_id，SELF 按 created_by，多档取并集；
// 未标记的 ctx（内部查询）不过滤。
func TestPositionDataScopeGuard(t *testing.T) {
	repo, _ := newPositionScopeFixture(t)
	all := []string{"P101_11", "P101_12", "P102_11", "P102_12"}

	cases := []struct {
		name string
		ctx  context.Context
		want []string
	}{
		{"ALL", scopedAs(11, allScope), all},
		{"系统上下文", WithDataScope(enttest.NewSystemContext(context.Background())), all},
		{"未标记的 ctx 不过滤（内部查询）", crudViewer.WithContext(context.Background(), crudViewer.NewUserContext(11, 0, "", []crudViewer.DataScope{selfScope})), all},
		{"UNIT[101]", scopedAs(11, unitScope(101)), []string{"P101_11", "P101_12"}},
		{"SELF 本人 11", scopedAs(11, selfScope), []string{"P101_11", "P102_11"}},
		{"UNIT[101] ∪ SELF 本人 12", scopedAs(12, unitScope(101), selfScope), []string{"P101_11", "P101_12", "P102_12"}},
		{"UNIT 目标集为空且无 SELF：一条都不匹配", scopedAs(11, unitScope()), []string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.ElementsMatch(t, c.want, visiblePositionCodes(t, repo, c.ctx))
		})
	}
}

// TestPositionDataScopeGuard_FailClosed 缺 viewer、无档位、显式 NONE：List / Count / Get 一律拒绝。
func TestPositionDataScopeGuard_FailClosed(t *testing.T) {
	repo, ids := newPositionScopeFixture(t)

	for name, ctx := range map[string]context.Context{
		"缺 viewer": WithDataScope(context.Background()),
		"无档位":      scopedAs(11),
		"显式 NONE":  scopedAs(11, noneScope),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := repo.List(ctx, &paginationV1.PagingRequest{})
			require.Error(t, err)
			_, err = repo.Count(ctx, &paginationV1.PagingRequest{})
			require.Error(t, err)
			_, err = repo.Get(ctx, &identityV1.GetPositionRequest{QueryBy: &identityV1.GetPositionRequest_Id{Id: ids["P101_11"]}})
			require.Error(t, err)
		})
	}
}

// TestPositionDataScopeGuard_Get 按 id / code 读：范围内返回，越界与不存在同样报错。
func TestPositionDataScopeGuard_Get(t *testing.T) {
	repo, ids := newPositionScopeFixture(t)
	ctx := scopedAs(11, selfScope)

	got, err := repo.Get(ctx, &identityV1.GetPositionRequest{QueryBy: &identityV1.GetPositionRequest_Id{Id: ids["P101_11"]}})
	require.NoError(t, err)
	require.Equal(t, "P101_11", got.GetCode())

	_, err = repo.Get(ctx, &identityV1.GetPositionRequest{QueryBy: &identityV1.GetPositionRequest_Id{Id: ids["P101_12"]}})
	require.Error(t, err, "越界按 id 读不到")
	_, err = repo.Get(ctx, &identityV1.GetPositionRequest{QueryBy: &identityV1.GetPositionRequest_Code{Code: "P102_12"}})
	require.Error(t, err, "越界按 code 读不到")

	// 未标记的 ctx（内部读）不过滤
	internal := crudViewer.WithContext(context.Background(), crudViewer.NewUserContext(11, 0, "", []crudViewer.DataScope{selfScope}))
	got, err = repo.Get(internal, &identityV1.GetPositionRequest{QueryBy: &identityV1.GetPositionRequest_Id{Id: ids["P101_12"]}})
	require.NoError(t, err)
	require.Equal(t, "P101_12", got.GetCode())
}

// TestPositionDataScopeGuard_IsExistAndListByIds 带范围的 ctx 下存在性预读和 ListPositionByIds
// （用户响应回填岗位名称）都按范围过滤；未标记的 ctx 不过滤。
func TestPositionDataScopeGuard_IsExistAndListByIds(t *testing.T) {
	repo, ids := newPositionScopeFixture(t)
	ctx := scopedAs(11, selfScope)

	exist, err := repo.IsExist(ctx, ids["P101_11"])
	require.NoError(t, err)
	require.True(t, exist)
	exist, err = repo.IsExist(ctx, ids["P101_12"])
	require.NoError(t, err)
	require.False(t, exist, "越界的岗位在带范围的存在性预读里看不到")

	_, err = repo.IsExist(scopedAs(11), ids["P101_11"])
	require.Error(t, err, "无档位 fail-closed")

	listed, err := repo.ListPositionByIds(ctx, []uint32{ids["P101_11"], ids["P101_12"], ids["P102_12"]})
	require.NoError(t, err)
	require.Len(t, listed, 1, "越界的岗位不应出现在带范围的 ListPositionByIds 结果里")
	require.Equal(t, "P101_11", listed[0].GetCode())

	_, err = repo.ListPositionByIds(scopedAs(11), []uint32{ids["P101_11"]})
	require.Error(t, err, "无档位 fail-closed")

	internal := crudViewer.WithContext(context.Background(), crudViewer.NewUserContext(11, 0, "", []crudViewer.DataScope{selfScope}))
	listed, err = repo.ListPositionByIds(internal, []uint32{ids["P101_12"], ids["P102_12"]})
	require.NoError(t, err)
	require.Len(t, listed, 2, "未标记的 ctx 不过滤")
}
