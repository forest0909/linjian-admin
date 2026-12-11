package data

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/stretchr/testify/require"

	"go-wind-admin/app/admin/service/internal/data/ent"
	"go-wind-admin/app/admin/service/internal/data/ent/menu"
	"go-wind-admin/app/admin/service/internal/data/enttest"
	bLogger "go-wind-admin/third_party/kratos-bootstrap/logger"
)

func nopUpgradeLogger() *bLogger.Helper { return bLogger.NewHelper(bLogger.NopLogger()) }

type upgradeRecord struct {
	Version int
	Name    string
}

func readUpgradeRecords(t *testing.T, drv *entsql.Driver) []upgradeRecord {
	t.Helper()
	var rows entsql.Rows
	require.NoError(t, drv.Query(context.Background(),
		"SELECT version, name FROM sys_schema_upgrades ORDER BY version", []any{}, &rows))
	defer rows.Close()
	var out []upgradeRecord
	for rows.Next() {
		var r upgradeRecord
		require.NoError(t, rows.Scan(&r.Version, &r.Name))
		out = append(out, r)
	}
	require.NoError(t, rows.Err())
	return out
}

func sqliteTableExists(t *testing.T, drv *entsql.Driver, name string) bool {
	t.Helper()
	var rows entsql.Rows
	require.NoError(t, drv.Query(context.Background(),
		"SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?", []any{name}, &rows))
	defer rows.Close()
	require.True(t, rows.Next())
	var n int
	require.NoError(t, rows.Scan(&n))
	return n > 0
}

// TestRunSchemaUpgrades_FreshDB 全新库：自动迁移前、后两批步骤各执行一次并各记一行；再启动一次不新增记录。
func TestRunSchemaUpgrades_FreshDB(t *testing.T) {
	entClient := enttest.NewEntClientForTest(t)
	drv := entClient.Driver()
	ctx := context.Background()

	start := func() {
		require.NoError(t, RunPreMigrateSchemaUpgrades(ctx, drv, nopUpgradeLogger()))
		require.NoError(t, RunSchemaUpgrades(ctx, drv, "", nopUpgradeLogger()))
	}
	start()
	want := make([]upgradeRecord, 0, len(schemaUpgradeSteps("")))
	for _, s := range schemaUpgradeSteps("") {
		want = append(want, upgradeRecord{Version: s.Version, Name: s.Name})
	}
	require.Equal(t, want, readUpgradeRecords(t, drv))

	start()
	require.Equal(t, want, readUpgradeRecords(t, drv))
}

// TestRunPreMigrateSchemaUpgrades_OnlyPreSteps 自动迁移之前只跑标了 BeforeAutoMigrate 的步骤，
// 之后只跑其余步骤；v4 drop_tenant_id_columns、v5 check_dict_entry_value_duplicates 属于前一批，
// v3、v6 drop_membership_tables 属于后一批。
func TestRunPreMigrateSchemaUpgrades_OnlyPreSteps(t *testing.T) {
	entClient := enttest.NewEntClientForTest(t)
	drv := entClient.Driver()
	ctx := context.Background()

	require.NoError(t, RunPreMigrateSchemaUpgrades(ctx, drv, nopUpgradeLogger()))
	require.Equal(t, []upgradeRecord{{Version: 4, Name: "drop_tenant_id_columns"}, {Version: 5, Name: "check_dict_entry_value_duplicates"}}, readUpgradeRecords(t, drv))

	require.NoError(t, RunSchemaUpgrades(ctx, drv, "", nopUpgradeLogger()))
	require.Equal(t, []upgradeRecord{{Version: 3, Name: "rewrite_legacy_avatar_urls"}, {Version: 4, Name: "drop_tenant_id_columns"}, {Version: 5, Name: "check_dict_entry_value_duplicates"},
		{Version: 6, Name: "drop_membership_tables"}},
		readUpgradeRecords(t, drv))
}

// TestUpgradeDropTenantIDColumns_SQLite SQLite 上 v4（和 v5）在空库（表都不存在）和新表形上都是空操作，只记一行；
// 表里还有 tenant_id 时报错（SQLite 只用于全新的测试库，不在这里重建表）。
func TestUpgradeDropTenantIDColumns_SQLite(t *testing.T) {
	ctx := context.Background()

	db, err := sql.Open("sqlite", fmt.Sprintf("file:upgrade_empty_%d?mode=memory&cache=shared", time.Now().UnixNano()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	empty := entsql.OpenDB(dialect.SQLite, db)
	require.NoError(t, RunPreMigrateSchemaUpgrades(ctx, empty, nopUpgradeLogger()))
	require.NoError(t, RunPreMigrateSchemaUpgrades(ctx, empty, nopUpgradeLogger()))
	require.Equal(t, []upgradeRecord{{Version: 4, Name: "drop_tenant_id_columns"}, {Version: 5, Name: "check_dict_entry_value_duplicates"}}, readUpgradeRecords(t, empty))
	require.False(t, sqliteTableExists(t, empty, "sys_users"), "空库上不建任何业务表")

	db2, err := sql.Open("sqlite", fmt.Sprintf("file:upgrade_legacy_%d?mode=memory&cache=shared", time.Now().UnixNano()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db2.Close() })
	legacy := entsql.OpenDB(dialect.SQLite, db2)
	require.NoError(t, legacy.Exec(ctx, "CREATE TABLE sys_roles (id integer PRIMARY KEY, tenant_id integer, code text)", []any{}, nil))
	err = RunPreMigrateSchemaUpgrades(ctx, legacy, nopUpgradeLogger())
	require.ErrorContains(t, err, "sys_roles still has tenant_id")
	require.Empty(t, readUpgradeRecords(t, legacy), "失败的步骤不写记录")
}

// TestRunSchemaUpgrades_SkipsApplied 执行过的步骤不再执行，新追加的步骤只执行新的那一步。
func TestRunSchemaUpgrades_SkipsApplied(t *testing.T) {
	entClient := enttest.NewEntClientForTest(t)
	drv := entClient.Driver()
	ctx := context.Background()

	var order []int
	step := func(v int) schemaUpgradeStep {
		return schemaUpgradeStep{Version: v, Name: "s", Run: func(context.Context, *ent.Client, dialect.Driver, *bLogger.Helper) error {
			order = append(order, v)
			return nil
		}}
	}

	require.NoError(t, runSchemaUpgrades(ctx, drv, []schemaUpgradeStep{step(1), step(2)}, nopUpgradeLogger()))
	require.Equal(t, []int{1, 2}, order)

	require.NoError(t, runSchemaUpgrades(ctx, drv, []schemaUpgradeStep{step(1), step(2)}, nopUpgradeLogger()))
	require.Equal(t, []int{1, 2}, order, "重复启动不应重复执行")

	require.NoError(t, runSchemaUpgrades(ctx, drv, []schemaUpgradeStep{step(1), step(2), step(5)}, nopUpgradeLogger()))
	require.Equal(t, []int{1, 2, 5}, order)
	require.Len(t, readUpgradeRecords(t, drv), 3)
}

// TestRunSchemaUpgrades_FailedStepRollsBack 某步失败：返回原始错误，该步的写入回滚、不写记录，后续步骤不执行；
// 修好后重启从失败的那一步继续。
func TestRunSchemaUpgrades_FailedStepRollsBack(t *testing.T) {
	entClient := enttest.NewEntClientForTest(t)
	drv := entClient.Driver()
	ctx := context.Background()
	sysCtx := enttest.NewSystemContext(ctx)

	boom := errors.New("boom")
	fail := true
	var ran []int
	steps := func() []schemaUpgradeStep {
		return []schemaUpgradeStep{
			{Version: 1, Name: "ok", Run: func(context.Context, *ent.Client, dialect.Driver, *bLogger.Helper) error {
				ran = append(ran, 1)
				return nil
			}},
			{Version: 2, Name: "writes_then_fails", Run: func(ctx context.Context, c *ent.Client, _ dialect.Driver, _ *bLogger.Helper) error {
				ran = append(ran, 2)
				// ent 写入走本步事务，失败时一起回滚
				c.Menu.Create().SetPath("/upgrade-probe").SetName("Probe").SetType(menu.TypeCatalog).SaveX(ctx)
				if fail {
					return boom
				}
				return nil
			}},
			{Version: 3, Name: "after", Run: func(context.Context, *ent.Client, dialect.Driver, *bLogger.Helper) error {
				ran = append(ran, 3)
				return nil
			}},
		}
	}

	err := runSchemaUpgrades(ctx, drv, steps(), nopUpgradeLogger())
	require.ErrorIs(t, err, boom)
	require.Contains(t, err.Error(), "step 2 writes_then_fails")
	require.Equal(t, []int{1, 2}, ran, "失败后不再执行后续步骤")
	require.Equal(t, []upgradeRecord{{Version: 1, Name: "ok"}}, readUpgradeRecords(t, drv), "失败的步骤不写记录")
	require.Zero(t, entClient.Client().Menu.Query().Where(menu.PathEQ("/upgrade-probe")).CountX(sysCtx), "失败步骤的写入应回滚")

	fail = false
	ran = nil
	require.NoError(t, runSchemaUpgrades(ctx, drv, steps(), nopUpgradeLogger()))
	require.Equal(t, []int{2, 3}, ran)
	require.Len(t, readUpgradeRecords(t, drv), 3)
	require.Equal(t, 1, entClient.Client().Menu.Query().Where(menu.PathEQ("/upgrade-probe")).CountX(sysCtx))
}

// TestRunSchemaUpgrades_RejectsOutOfOrderSteps 版本号必须严格递增，写错时启动失败而不是悄悄跳过。
func TestRunSchemaUpgrades_RejectsOutOfOrderSteps(t *testing.T) {
	entClient := enttest.NewEntClientForTest(t)
	noop := func(context.Context, *ent.Client, dialect.Driver, *bLogger.Helper) error { return nil }
	err := runSchemaUpgrades(context.Background(), entClient.Driver(),
		[]schemaUpgradeStep{{Version: 2, Name: "b", Run: noop}, {Version: 1, Name: "a", Run: noop}}, nopUpgradeLogger())
	require.ErrorContains(t, err, "out of order")
}

// TestSchemaUpgradeRecordInsert 记录行 INSERT 的方言构造：PostgreSQL（含 pgx 驱动名）用 $n，MySQL / SQLite 用 ?。
func TestSchemaUpgradeRecordInsert(t *testing.T) {
	at := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	step := schemaUpgradeStep{Version: 7, Name: "x"}

	for _, drv := range []string{dialect.Postgres, "pgx"} {
		q, args := schemaUpgradeRecordInsert(drv, step, at)
		require.Equal(t, `INSERT INTO "sys_schema_upgrades" ("version", "name", "applied_at") VALUES ($1, $2, $3)`, q, drv)
		require.Equal(t, []any{7, "x", at}, args)
	}
	q, _ := schemaUpgradeRecordInsert(dialect.MySQL, step, at)
	require.Equal(t, "INSERT INTO `sys_schema_upgrades` (`version`, `name`, `applied_at`) VALUES (?, ?, ?)", q)
	q, _ = schemaUpgradeRecordInsert(dialect.SQLite, step, at)
	require.Equal(t, "INSERT INTO `sys_schema_upgrades` (`version`, `name`, `applied_at`) VALUES (?, ?, ?)", q)
}

// TestUpgradeRewriteLegacyAvatarURLs v3：{download_host}/images/avatar/{本人ID}/{name} 改写成 /admin/v1/avatars/{ID}/{name}；
// 外链、别人的头像目录、其他 host、已是新地址、空值都不动。没配 download_host 时什么都不改。
func TestUpgradeRewriteLegacyAvatarURLs(t *testing.T) {
	entClient := enttest.NewEntClientForTest(t)
	drv := entClient.Driver()
	client := entClient.Client()
	ctx := context.Background()
	sysCtx := enttest.NewSystemContext(ctx)

	avatars := map[string]string{
		"legacy":   "minio:9000/images/avatar/%d/abc.png",
		"external": "https://cdn.example.com/images/avatar/%d/abc.png",
		"other":    "minio:9000/images/avatar/999/abc.png",
		"host":     "other:9000/images/avatar/%d/abc.png",
		"nested":   "minio:9000/images/avatar/%d/sub/abc.png",
		"new":      "/admin/v1/avatars/%d/abc.png",
		"empty":    "",
	}
	ids := map[string]uint32{}
	for name, tpl := range avatars {
		u := client.User.Create().SetUsername("u-" + name).SaveX(sysCtx)
		ids[name] = u.ID
		v := tpl
		if strings.Contains(tpl, "%d") {
			v = fmt.Sprintf(tpl, u.ID)
		}
		avatars[name] = v
		client.User.UpdateOneID(u.ID).SetAvatar(v).ExecX(sysCtx)
	}
	avatarOf := func(name string) *string {
		return client.User.GetX(sysCtx, ids[name]).Avatar
	}

	// 没配 download_host：认不出旧地址，什么都不改
	require.NoError(t, runSchemaUpgrades(ctx, drv, schemaUpgradePhase(schemaUpgradeSteps(""), false), nopUpgradeLogger()))
	require.Equal(t, avatars["legacy"], *avatarOf("legacy"))

	_, err := drv.ExecContext(ctx, "DELETE FROM sys_schema_upgrades")
	require.NoError(t, err)
	require.NoError(t, runSchemaUpgrades(ctx, drv, schemaUpgradePhase(schemaUpgradeSteps("minio:9000"), false), nopUpgradeLogger()))

	require.Equal(t, fmt.Sprintf("/admin/v1/avatars/%d/abc.png", ids["legacy"]), *avatarOf("legacy"))
	for _, name := range []string{"external", "other", "host", "nested", "new", "empty"} {
		require.Equal(t, avatars[name], *avatarOf(name), name)
	}
}

// TestUpgradeCheckDictEntryValueDuplicates_SQLite v5：同一 type_id 下有重复 entry_value 时报错退出，
// 列出重复的组（超过上限只列前若干组）、什么都不改、不写记录；没有重复（不同类型同值、type_id 为 NULL 的行、
// 只差大小写的值都不算）时通过并记一行；表不存在时同样通过。
func TestUpgradeCheckDictEntryValueDuplicates_SQLite(t *testing.T) {
	ctx := context.Background()
	open := func(name string) *entsql.Driver {
		db, err := sql.Open("sqlite", fmt.Sprintf("file:upgrade_dict_%s_%d?mode=memory&cache=shared", name, time.Now().UnixNano()))
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		return entsql.OpenDB(dialect.SQLite, db)
	}
	createTable := func(drv *entsql.Driver) {
		require.NoError(t, drv.Exec(ctx,
			"CREATE TABLE sys_dict_entries (id integer PRIMARY KEY, entry_value text NOT NULL, type_id integer)", []any{}, nil))
	}
	insert := func(drv *entsql.Driver, typeID any, value string) {
		require.NoError(t, drv.Exec(ctx, "INSERT INTO sys_dict_entries (entry_value, type_id) VALUES (?, ?)", []any{value, typeID}, nil))
	}
	runV5 := func(drv *entsql.Driver) error {
		return runSchemaUpgrades(ctx, drv, []schemaUpgradeStep{
			{Version: 5, Name: "check_dict_entry_value_duplicates", Run: upgradeCheckDictEntryValueDuplicates},
		}, nopUpgradeLogger())
	}

	// 表不存在
	missing := open("missing")
	require.NoError(t, runV5(missing))
	require.Equal(t, []upgradeRecord{{Version: 5, Name: "check_dict_entry_value_duplicates"}}, readUpgradeRecords(t, missing))

	// 没有重复
	clean := open("clean")
	createTable(clean)
	insert(clean, 1, "male")
	insert(clean, 1, "Male")
	insert(clean, 2, "male")
	insert(clean, nil, "x")
	insert(clean, nil, "x")
	require.NoError(t, runV5(clean))
	require.Len(t, readUpgradeRecords(t, clean), 1)

	// 有重复：报错列出 (type_id, value, count)，不写记录，数据不动
	dup := open("dup")
	createTable(dup)
	insert(dup, 1, "male")
	insert(dup, 1, "male")
	insert(dup, 1, "male")
	insert(dup, 2, "on")
	insert(dup, 2, "on")
	insert(dup, 2, "off")
	err := runV5(dup)
	require.ErrorContains(t, err, `type_id=1 value="male" count=3; type_id=2 value="on" count=2`)
	require.ErrorContains(t, err, "nothing was changed")
	require.NotContains(t, err.Error(), "more groups")
	require.NotContains(t, err.Error(), `"off"`)
	require.Empty(t, readUpgradeRecords(t, dup), "失败的步骤不写记录")
	n, qerr := queryUpgradeCount(ctx, dup, "SELECT COUNT(*) FROM sys_dict_entries")
	require.NoError(t, qerr)
	require.EqualValues(t, 6, n)

	// 重复组超过上限：只列前 dictEntryDuplicateListCap 组
	many := open("many")
	createTable(many)
	for i := 0; i < dictEntryDuplicateListCap+3; i++ {
		insert(many, i+1, "v")
		insert(many, i+1, "v")
	}
	err = runV5(many)
	require.ErrorContains(t, err, "more groups not listed")
	require.Equal(t, dictEntryDuplicateListCap, strings.Count(err.Error(), "type_id="))
}

// TestUpgradeDropMembershipTables_SQLite v6：旧库里的四张 sys_membership* 表（带数据和索引）在完整的启动顺序
// （自动迁移前的步骤、Schema.Create、自动迁移后的步骤）后被删掉，其他表和数据不动；再启动一次不重复执行。
// 全新库（表从没建过）上 v6 是空操作、照常记录，见 TestRunSchemaUpgrades_FreshDB 和下面的 missing 分支。
func TestUpgradeDropMembershipTables_SQLite(t *testing.T) {
	ctx := context.Background()
	sysCtx := enttest.NewSystemContext(ctx)

	db, err := sql.Open("sqlite", fmt.Sprintf("file:upgrade_membership_%d?mode=memory&cache=shared&_pragma=foreign_keys(1)", time.Now().UnixNano()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	drv := entsql.OpenDB(dialect.SQLite, db)
	client := ent.NewClient(ent.Driver(drv))

	// 旧库：业务表加上删除前 ent 建出的四张 membership 表（去租户后的表形，SQLite 上没有 tenant_id）。
	require.NoError(t, client.Schema.Create(sysCtx))
	for _, stmt := range []string{
		"CREATE TABLE sys_memberships (id integer PRIMARY KEY AUTOINCREMENT, user_id integer, org_unit_id integer, role_id integer, position_id integer, is_primary bool, status text)",
		"CREATE UNIQUE INDEX uix_sys_membership_user ON sys_memberships (user_id)",
		"CREATE TABLE sys_membership_roles (id integer PRIMARY KEY AUTOINCREMENT, membership_id integer, role_id integer, is_primary bool, status text)",
		"CREATE UNIQUE INDEX uix_sys_membership_role_membership_role ON sys_membership_roles (membership_id, role_id)",
		"CREATE TABLE sys_membership_positions (id integer PRIMARY KEY AUTOINCREMENT, membership_id integer, position_id integer, is_primary bool, status text)",
		"CREATE TABLE sys_membership_org_units (id integer PRIMARY KEY AUTOINCREMENT, membership_id integer, org_unit_id integer, position_id integer, role_id integer, is_primary bool, status text)",
		"INSERT INTO sys_memberships (user_id, role_id, is_primary, status) VALUES (1, 1, 1, 'ACTIVE')",
		"INSERT INTO sys_membership_roles (membership_id, role_id, is_primary, status) VALUES (1, 1, 1, 'ACTIVE')",
		"INSERT INTO sys_membership_positions (membership_id, position_id, is_primary, status) VALUES (1, 1, 1, 'ACTIVE')",
		"INSERT INTO sys_membership_org_units (membership_id, org_unit_id, is_primary, status) VALUES (1, 1, 1, 'ACTIVE')",
	} {
		require.NoError(t, drv.Exec(ctx, stmt, []any{}, nil), stmt)
	}
	u := client.User.Create().SetUsername("keep-me").SaveX(sysCtx)

	start := func() {
		require.NoError(t, RunPreMigrateSchemaUpgrades(ctx, drv, nopUpgradeLogger()))
		require.NoError(t, client.Schema.Create(sysCtx))
		require.NoError(t, RunSchemaUpgrades(ctx, drv, "", nopUpgradeLogger()))
	}
	start()
	for _, table := range membershipTables {
		require.False(t, sqliteTableExists(t, drv, table), "%s 应已删除", table)
	}
	require.Equal(t, "keep-me", *client.User.GetX(sysCtx, u.ID).Username, "其他表的数据不动")
	require.Contains(t, readUpgradeRecords(t, drv), upgradeRecord{Version: 6, Name: "drop_membership_tables"})

	start()
	require.Len(t, readUpgradeRecords(t, drv), len(schemaUpgradeSteps("")), "再启动一次不新增记录")

	// 表从没建过：v6 不做事、照常记录。
	db2, err := sql.Open("sqlite", fmt.Sprintf("file:upgrade_membership_missing_%d?mode=memory&cache=shared", time.Now().UnixNano()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db2.Close() })
	missing := entsql.OpenDB(dialect.SQLite, db2)
	require.NoError(t, runSchemaUpgrades(ctx, missing, []schemaUpgradeStep{
		{Version: 6, Name: "drop_membership_tables", Run: upgradeDropMembershipTables},
	}, nopUpgradeLogger()))
	require.Equal(t, []upgradeRecord{{Version: 6, Name: "drop_membership_tables"}}, readUpgradeRecords(t, missing))
}
