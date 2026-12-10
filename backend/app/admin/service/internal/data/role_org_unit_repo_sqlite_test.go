package data

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"go-wind-admin/app/admin/service/internal/data/enttest"
	bLogger "go-wind-admin/third_party/kratos-bootstrap/logger"
)

// newRoleOrgUnitRepoSqlite 用 enttest helper 构造一个可直接做关联 CRUD 的 RoleOrgUnitRepo。
// 白盒构造逐字段复刻 NewRoleOrgUnitRepo 的初始化（该仓库只有 log 与 entClient 两个字段）。
func newRoleOrgUnitRepoSqlite(t *testing.T) *RoleOrgUnitRepo {
	t.Helper()
	entClient := enttest.NewEntClientForTest(t)
	return &RoleOrgUnitRepo{
		log:       bLogger.NewHelper(bLogger.NopLogger()),
		entClient: entClient,
	}
}

// TestRoleOrgUnitRepoSqlite_AssignListReplaceClean 覆盖 RoleOrgUnitRepo 的关联生命周期：
// AssignOrgUnits（写入，含单元存在性校验）→ ent client 直查确认落库 →
// ListOrgUnitIDs/ListOrgUnitIDsByRoleIDs（查询）→ ReplaceOrgUnits（整体替换）→
// CleanOrgUnits（清理）→ 计数归零。
func TestRoleOrgUnitRepoSqlite_AssignListReplaceClean(t *testing.T) {
	repo := newRoleOrgUnitRepoSqlite(t)
	ctx := enttest.NewSystemContext(context.Background())

	// 局部闭包直插 org_unit 父行：AssignOrgUnits 要求单元真实存在。
	// 包内不引入通用 helper，避免与并行测试文件的包级符号撞名。
	createOrgUnitRow := func(name string) uint32 {
		row, err := repo.entClient.Client().OrgUnit.Create().
			SetName(name).
			Save(ctx)
		require.NoError(t, err, "直插 org_unit 父行应成功")
		return row.ID
	}

	const testRole = uint32(7101)
	unitA := createOrgUnitRow(fmt.Sprintf("sqlite单元A-%d", 7001))
	unitB := createOrgUnitRow(fmt.Sprintf("sqlite单元B-%d", 7002))

	tx, err := repo.entClient.Client().Tx(ctx)
	require.NoError(t, err)
	// 无论断言成败都释放事务连接：Commit 成功后 Rollback 返回 ErrTxDone 被忽略；
	// 断言失败（Goexit）时回滚，避免残留写锁阻塞后续测试。
	defer func() { _ = tx.Rollback() }()
	require.NoError(t, repo.AssignOrgUnits(ctx, tx, 0, testRole, []uint32{unitA, unitB}),
		"给角色分配两个存在的单元应通过校验")
	require.NoError(t, tx.Commit())

	// ent client 直查：两条关联确实落库
	rowCount, err := repo.entClient.Client().RoleOrgUnit.Query().Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, rowCount, "sys_role_org_units 应有 2 条关联记录")

	// 按角色列出单元 ID
	unitIDs, err := repo.ListOrgUnitIDs(ctx, testRole)
	require.NoError(t, err)
	require.ElementsMatch(t, []uint32{unitA, unitB}, unitIDs, "按角色查询应返回两条关联的单元 ID")

	// 按角色列表分组查询
	grouped, err := repo.ListOrgUnitIDsByRoleIDs(ctx, []uint32{testRole})
	require.NoError(t, err)
	require.ElementsMatch(t, []uint32{unitA, unitB}, grouped[testRole], "分组查询应返回该角色关联的单元 ID")

	// 整体替换：仅保留 unitA
	tx2, err := repo.entClient.Client().Tx(ctx)
	require.NoError(t, err)
	defer func() { _ = tx2.Rollback() }()
	require.NoError(t, repo.ReplaceOrgUnits(ctx, tx2, 0, testRole, []uint32{unitA}))
	require.NoError(t, tx2.Commit())

	afterReplace, err := repo.ListOrgUnitIDs(ctx, testRole)
	require.NoError(t, err)
	require.Equal(t, []uint32{unitA}, afterReplace, "整体替换后应仅保留新集合中的单元 ID")

	rowCount, err = repo.entClient.Client().RoleOrgUnit.Query().Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, rowCount, "替换后表内应只有 1 条关联")

	// 清理：按角色删除全部关联
	tx3, err := repo.entClient.Client().Tx(ctx)
	require.NoError(t, err)
	defer func() { _ = tx3.Rollback() }()
	require.NoError(t, repo.CleanOrgUnits(ctx, tx3, testRole))
	require.NoError(t, tx3.Commit())

	rowCount, err = repo.entClient.Client().RoleOrgUnit.Query().Count(ctx)
	require.NoError(t, err)
	require.Zero(t, rowCount, "清理后 sys_role_org_units 计数应归零")

	empty, err := repo.ListOrgUnitIDs(ctx, testRole)
	require.NoError(t, err)
	require.Empty(t, empty, "清理后按角色查询应无单元 ID")
}

// TestRoleOrgUnitRepoSqlite_MissingUnitRejected 验证 AssignOrgUnits 的
// 存在性校验：含不存在单元的单元集应被整体拒绝，不落任何行。
func TestRoleOrgUnitRepoSqlite_MissingUnitRejected(t *testing.T) {
	repo := newRoleOrgUnitRepoSqlite(t)
	ctx := enttest.NewSystemContext(context.Background())

	const testRole = uint32(7102)
	row, err := repo.entClient.Client().OrgUnit.Create().
		SetName(fmt.Sprintf("sqlite单元A-%d", 7003)).
		Save(ctx)
	require.NoError(t, err, "直插 org_unit 父行应成功")
	unitExisting := row.ID
	unitMissing := unitExisting + 1000

	// 单个不存在的单元 → 拒绝
	tx, err := repo.entClient.Client().Tx(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	require.Error(t, repo.AssignOrgUnits(ctx, tx, 0, testRole, []uint32{unitMissing}),
		"分配不存在的单元应被拒绝")
	_ = tx.Rollback()

	// 混合集（含一个不存在的单元）→ 整体拒绝
	tx2, err := repo.entClient.Client().Tx(ctx)
	require.NoError(t, err)
	defer func() { _ = tx2.Rollback() }()
	require.Error(t, repo.AssignOrgUnits(ctx, tx2, 0, testRole, []uint32{unitExisting, unitMissing}),
		"含不存在单元的单元集应被整体拒绝")
	_ = tx2.Rollback()

	rowCount, err := repo.entClient.Client().RoleOrgUnit.Query().Count(ctx)
	require.NoError(t, err)
	require.Zero(t, rowCount, "被拒绝的分配不应落任何关联行")

	empty, err := repo.ListOrgUnitIDs(ctx, testRole)
	require.NoError(t, err)
	require.Empty(t, empty, "被拒绝的角色应无关联单元 ID")
}
