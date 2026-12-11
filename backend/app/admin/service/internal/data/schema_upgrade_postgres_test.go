package data

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"

	"go-wind-admin/app/admin/service/internal/data/ent"
	"go-wind-admin/app/admin/service/internal/data/enttest"
)

// 在真实 PostgreSQL 上把旧库形状（带 tenant_id 列、(tenant_id, code) 唯一索引和单列 tenant_id 索引）
// 升级到新形状：升级步骤删列，Schema.Create 再建出新的 (code) 唯一索引。
// 用一个临时 schema 隔离，不碰 DSN 指向库里的其他表。
func TestUpgradeDropTenantIDColumns_Postgres(t *testing.T) {
	dsn := os.Getenv("GWA_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("GWA_TEST_POSTGRES_DSN not set")
	}
	ctx := enttest.NewSystemContext(context.Background())
	schema := fmt.Sprintf("gwa_upgrade_tenant_%d", os.Getpid())

	admin, err := sql.Open("pgx", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })
	_, err = admin.ExecContext(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE")
	require.NoError(t, err)
	_, err = admin.ExecContext(ctx, "CREATE SCHEMA "+schema)
	require.NoError(t, err)
	t.Cleanup(func() {
		if _, dropErr := admin.ExecContext(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE"); dropErr != nil {
			t.Errorf("drop test schema %s: %v", schema, dropErr)
		}
	})

	cfg, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	cfg.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = db.Close() })
	drv := entsql.OpenDB(dialect.Postgres, db)
	client := ent.NewClient(ent.Driver(drv))

	// 先建出新形状，再改回旧形状：加 tenant_id，换回带租户的唯一索引，再加单列 tenant_id 索引。
	require.NoError(t, client.Schema.Create(ctx))
	for _, stmt := range []string{
		"ALTER TABLE sys_positions ADD COLUMN tenant_id bigint DEFAULT 0",
		"DROP INDEX uix_sys_positions_code",
		"CREATE UNIQUE INDEX uix_sys_positions_tenant_code ON sys_positions (tenant_id, code)",
		"CREATE INDEX idx_sys_positions_tenant_id ON sys_positions (tenant_id)",
		"ALTER TABLE sys_roles ADD COLUMN tenant_id bigint DEFAULT 0",
		"DROP INDEX uix_sys_roles_code",
		"CREATE UNIQUE INDEX uix_sys_roles_tenant_code ON sys_roles (tenant_id, code)",
		"CREATE INDEX idx_sys_roles_tenant_id ON sys_roles (tenant_id)",
		"ALTER TABLE sys_users ADD COLUMN tenant_id bigint DEFAULT 0",
	} {
		_, err = db.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	require.True(t, pgColumnExists(t, ctx, db, schema, "sys_positions", "tenant_id"))

	// 旧库里的数据：一个属于已删除租户（tenant_id = 5）的角色；一个 tenant_id = 0、类型和作用域还是 TENANT 的角色；
	// tenant_id 为 NULL 的角色（不算遗留行）；sys_users 里 tenant_id = 7 和 tenant_id 为 NULL 的账号（都算遗留行）。
	for _, stmt := range []string{
		"INSERT INTO sys_roles (name, code, type, tenant_id) VALUES ('遗留租户角色', 'PG_LEGACY_TENANT', 'SYSTEM', 5)",
		"INSERT INTO sys_roles (name, code, type, tenant_id) VALUES ('NULL 租户角色', 'PG_NULL_TENANT', 'SYSTEM', NULL)",
		"INSERT INTO sys_users (username, tenant_id) VALUES ('pg_legacy_tenant_user', 7)",
		"INSERT INTO sys_users (username, tenant_id) VALUES ('pg_null_tenant_user', NULL)",
	} {
		_, err = db.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	var tenantTypeRoleID uint32
	require.NoError(t, db.QueryRowContext(ctx,
		"INSERT INTO sys_roles (name, code, type, tenant_id) VALUES ('旧默认角色', 'PG_TENANT_TYPE', 'TENANT', 0) RETURNING id").Scan(&tenantTypeRoleID))
	_, err = db.ExecContext(ctx,
		"INSERT INTO sys_role_metadata (role_id, scope, custom_overrides) VALUES ($1, 'TENANT', '{}')", tenantTypeRoleID)
	require.NoError(t, err)

	helper := nopUpgradeLogger()

	// 有 tenant_id 非 0 的行：步骤失败，报出表名和行数，什么都不删、不改、不记录。
	err = RunPreMigrateSchemaUpgrades(ctx, drv, helper)
	require.ErrorContains(t, err, "sys_roles=1", "sys_roles 只数 tenant_id = 5 那一行，NULL 不算")
	require.ErrorContains(t, err, "sys_users=2", "sys_users 的 NULL 也算遗留行")
	require.ErrorContains(t, err, "docs/tenant_isolation.md")
	require.NotContains(t, err.Error(), "sys_positions", "没有遗留行的表不应列出")
	for _, table := range []string{"sys_positions", "sys_roles", "sys_users"} {
		require.True(t, pgColumnExists(t, ctx, db, schema, table, "tenant_id"), "%s.tenant_id 应保留", table)
	}
	require.Equal(t, "TENANT", pgString(t, ctx, db, "SELECT type FROM sys_roles WHERE id = $1", tenantTypeRoleID), "失败时不应转换角色类型")
	var recordedBefore int
	require.NoError(t, db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM sys_schema_upgrades WHERE version = 4").Scan(&recordedBefore))
	require.Zero(t, recordedBefore, "失败的 v4 不应记录")

	// 人工删掉遗留行后再启动：步骤成功。
	for _, stmt := range []string{
		"DELETE FROM sys_roles WHERE tenant_id = 5",
		"DELETE FROM sys_users WHERE tenant_id IS NULL OR tenant_id <> 0",
	} {
		_, err = db.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	require.NoError(t, RunPreMigrateSchemaUpgrades(ctx, drv, helper))
	require.NoError(t, client.Schema.Create(ctx))
	// 再跑一次：已记录的步骤不会重复执行。
	require.NoError(t, RunPreMigrateSchemaUpgrades(ctx, drv, helper))

	for _, table := range []string{"sys_positions", "sys_roles", "sys_users"} {
		require.False(t, pgColumnExists(t, ctx, db, schema, table, "tenant_id"), "%s.tenant_id 应已删除", table)
	}
	for _, index := range []string{
		"uix_sys_positions_tenant_code", "idx_sys_positions_tenant_id",
		"uix_sys_roles_tenant_code", "idx_sys_roles_tenant_id",
	} {
		require.Empty(t, pgIndexDef(t, ctx, db, schema, index), "旧索引 %s 应已删除", index)
	}
	require.Contains(t, pgIndexDef(t, ctx, db, schema, "uix_sys_positions_code"), "UNIQUE INDEX")
	require.Contains(t, pgIndexDef(t, ctx, db, schema, "uix_sys_roles_code"), "UNIQUE INDEX")

	var recorded int
	require.NoError(t, db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM sys_schema_upgrades WHERE version = 4").Scan(&recorded))
	require.Equal(t, 1, recorded, "v4 只记录一次")

	// TENANT 类型的角色转成 SYSTEM，元数据作用域转成 PLATFORM。
	require.Equal(t, "SYSTEM", pgString(t, ctx, db, "SELECT type FROM sys_roles WHERE id = $1", tenantTypeRoleID))
	require.Equal(t, "PLATFORM", pgString(t, ctx, db, "SELECT scope FROM sys_role_metadata WHERE role_id = $1", tenantTypeRoleID))

	// 新唯一索引按 code 生效。
	// 直接写行：只验证唯一索引，不依赖外键指向的组织单元是否存在。
	const insertPosition = "INSERT INTO sys_positions (name, code, org_unit_id) VALUES ($1, 'PG_UPGRADE_DUP', 1)"
	_, err = db.ExecContext(ctx, "ALTER TABLE sys_positions DISABLE TRIGGER ALL")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, insertPosition, "岗位A")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, insertPosition, "岗位B")
	require.ErrorContains(t, err, "uix_sys_positions_code", "同 code 第二行应被新唯一索引拒绝")
}

// 连接的 search_path 第一个 schema 是空的、业务表在后一个 schema：探测、统计、删列都要解析到同一张表，
// 后一个 schema 里的遗留行照样拦住升级步骤，列不删。
func TestUpgradeDropTenantIDColumns_PostgresSearchPath(t *testing.T) {
	dsn := os.Getenv("GWA_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("GWA_TEST_POSTGRES_DSN not set")
	}
	ctx := enttest.NewSystemContext(context.Background())
	emptySchema := fmt.Sprintf("gwa_upgrade_sp_empty_%d", os.Getpid())
	tableSchema := fmt.Sprintf("gwa_upgrade_sp_tables_%d", os.Getpid())

	admin, err := sql.Open("pgx", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })
	for _, schema := range []string{emptySchema, tableSchema} {
		_, err = admin.ExecContext(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE")
		require.NoError(t, err)
		_, err = admin.ExecContext(ctx, "CREATE SCHEMA "+schema)
		require.NoError(t, err)
		t.Cleanup(func() {
			if _, dropErr := admin.ExecContext(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE"); dropErr != nil {
				t.Errorf("drop test schema %s: %v", schema, dropErr)
			}
		})
	}

	open := func(searchPath string) *sql.DB {
		cfg, err := pgx.ParseConfig(dsn)
		require.NoError(t, err)
		cfg.RuntimeParams["search_path"] = searchPath
		db := stdlib.OpenDB(*cfg)
		t.Cleanup(func() { _ = db.Close() })
		return db
	}

	// 在后一个 schema 里建出旧形状的表，放一条 tenant_id = 5 的角色
	tablesDB := open(tableSchema)
	require.NoError(t, ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, tablesDB))).Schema.Create(ctx))
	for _, stmt := range []string{
		"ALTER TABLE sys_roles ADD COLUMN tenant_id bigint DEFAULT 0",
		"INSERT INTO sys_roles (name, code, type, tenant_id) VALUES ('遗留租户角色', 'PG_SP_LEGACY', 'SYSTEM', 5)",
	} {
		_, err = tablesDB.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}

	db := open(emptySchema + ", " + tableSchema)
	drv := entsql.OpenDB(dialect.Postgres, db)
	err = RunPreMigrateSchemaUpgrades(ctx, drv, nopUpgradeLogger())
	require.ErrorContains(t, err, "sys_roles=1", "后一个 schema 里的遗留行也要拦住")
	require.True(t, pgColumnExists(t, ctx, db, tableSchema, "sys_roles", "tenant_id"), "失败时不应删列")
}

func pgColumnExists(t *testing.T, ctx context.Context, db *sql.DB, schema, table, column string) bool {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = $1 AND table_name = $2 AND column_name = $3",
		schema, table, column).Scan(&n))
	return n > 0
}

func pgIndexDef(t *testing.T, ctx context.Context, db *sql.DB, schema, index string) string {
	t.Helper()
	var def string
	err := db.QueryRowContext(ctx,
		"SELECT indexdef FROM pg_indexes WHERE schemaname = $1 AND indexname = $2", schema, index).Scan(&def)
	if err == sql.ErrNoRows {
		return ""
	}
	require.NoError(t, err)
	return def
}

func pgString(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) string {
	t.Helper()
	var v string
	require.NoError(t, db.QueryRowContext(ctx, query, args...).Scan(&v), query)
	return v
}

// 在真实 PostgreSQL 上验证 v5 和字典项唯一索引：空 schema 上 v5 是空操作；旧库（没有唯一索引）里有重复值时
// v5 报错、不记录；人工去重后 v5 通过，Schema.Create 建出唯一索引；之后的重复写入报错带索引名，仓储能认出来。
func TestUpgradeCheckDictEntryValueDuplicates_Postgres(t *testing.T) {
	dsn := os.Getenv("GWA_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("GWA_TEST_POSTGRES_DSN not set")
	}
	ctx := enttest.NewSystemContext(context.Background())
	schema := fmt.Sprintf("gwa_upgrade_dict_%d", os.Getpid())

	admin, err := sql.Open("pgx", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })
	_, err = admin.ExecContext(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE")
	require.NoError(t, err)
	_, err = admin.ExecContext(ctx, "CREATE SCHEMA "+schema)
	require.NoError(t, err)
	t.Cleanup(func() {
		if _, dropErr := admin.ExecContext(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE"); dropErr != nil {
			t.Errorf("drop test schema %s: %v", schema, dropErr)
		}
	})

	cfg, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	cfg.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = db.Close() })
	drv := entsql.OpenDB(dialect.Postgres, db)
	client := ent.NewClient(ent.Driver(drv))
	helper := nopUpgradeLogger()

	// 空 schema：表不存在，v5 不做事、照常记录。
	runV5 := func() error {
		return runSchemaUpgrades(ctx, drv, []schemaUpgradeStep{
			{Version: 5, Name: "check_dict_entry_value_duplicates", Run: upgradeCheckDictEntryValueDuplicates},
		}, helper)
	}
	require.NoError(t, runV5())
	_, err = db.ExecContext(ctx, "DELETE FROM sys_schema_upgrades")
	require.NoError(t, err)

	// 旧库形状：没有唯一索引，同一类型下有重复值。
	require.NoError(t, client.Schema.Create(ctx))
	_, err = db.ExecContext(ctx, "DROP INDEX uix_sys_dict_entries_type_id_entry_value")
	require.NoError(t, err)
	var typeID uint32
	require.NoError(t, db.QueryRowContext(ctx,
		"INSERT INTO sys_dict_types (type_code, type_name) VALUES ('pg_uniq', 'pg_uniq') RETURNING id").Scan(&typeID))
	for _, v := range []string{"a", "a", "b"} {
		_, err = db.ExecContext(ctx, "INSERT INTO sys_dict_entries (entry_value, type_id) VALUES ($1, $2)", v, typeID)
		require.NoError(t, err)
	}

	err = runV5()
	require.ErrorContains(t, err, fmt.Sprintf(`type_id=%d value="a" count=2`, typeID))
	var recorded int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sys_schema_upgrades WHERE version = 5").Scan(&recorded))
	require.Zero(t, recorded, "失败的 v5 不应记录")

	_, err = db.ExecContext(ctx, "UPDATE sys_dict_entries SET entry_value = 'a2' WHERE id = (SELECT MAX(id) FROM sys_dict_entries WHERE entry_value = 'a')")
	require.NoError(t, err)
	require.NoError(t, RunPreMigrateSchemaUpgrades(ctx, drv, helper))
	require.NoError(t, client.Schema.Create(ctx))
	require.Contains(t, pgIndexDef(t, ctx, db, schema, "uix_sys_dict_entries_type_id_entry_value"), "UNIQUE INDEX")

	_, err = client.DictEntry.Create().SetDictTypeID(typeID).SetEntryValue("b").Save(ctx)
	require.Error(t, err)
	require.True(t, isDictEntryValueConflict(err), "PostgreSQL 的唯一冲突应被识别：%v", err)
	_, err = client.DictEntry.Create().SetDictTypeID(typeID + 1000).SetEntryValue("c").Save(ctx)
	require.True(t, ent.IsConstraintError(err), "外键错误：%v", err)
	require.False(t, isDictEntryValueConflict(err), "外键错误不应被当成重复值：%v", err)
}

// 在真实 PostgreSQL 上验证 v6：旧库里带 tenant_id 的四张 sys_membership* 表，完整启动顺序（v4 先删 tenant_id，
// Schema.Create，再 v6）后整表删除；同名表放在 search_path 之外的另一个 schema 里不受影响。空 schema 上 v6 是空操作。
func TestUpgradeDropMembershipTables_Postgres(t *testing.T) {
	dsn := os.Getenv("GWA_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("GWA_TEST_POSTGRES_DSN not set")
	}
	ctx := enttest.NewSystemContext(context.Background())
	schema := fmt.Sprintf("gwa_upgrade_membership_%d", os.Getpid())
	other := fmt.Sprintf("gwa_upgrade_membership_other_%d", os.Getpid())

	admin, err := sql.Open("pgx", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })
	for _, s := range []string{schema, other} {
		_, err = admin.ExecContext(ctx, "DROP SCHEMA IF EXISTS "+s+" CASCADE")
		require.NoError(t, err)
		_, err = admin.ExecContext(ctx, "CREATE SCHEMA "+s)
		require.NoError(t, err)
		t.Cleanup(func() {
			if _, dropErr := admin.ExecContext(context.Background(), "DROP SCHEMA IF EXISTS "+s+" CASCADE"); dropErr != nil {
				t.Errorf("drop test schema %s: %v", s, dropErr)
			}
		})
	}

	cfg, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	// other 排在 search_path 后面：v6 只能删当前 schema（排第一的那个）里的表，不能顺着 search_path 删到别的 schema。
	cfg.RuntimeParams["search_path"] = schema + "," + other
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = db.Close() })
	drv := entsql.OpenDB(dialect.Postgres, db)
	client := ent.NewClient(ent.Driver(drv))
	helper := nopUpgradeLogger()

	// search_path 里排在后面的 schema 有同名表：当前 schema 没有这张表时也不能删它。
	_, err = admin.ExecContext(ctx, "CREATE TABLE "+other+".sys_memberships (id serial PRIMARY KEY)")
	require.NoError(t, err)

	// 当前 schema 为空：表不存在，v6 不做事、照常记录。
	require.NoError(t, runSchemaUpgrades(ctx, drv, []schemaUpgradeStep{
		{Version: 6, Name: "drop_membership_tables", Run: upgradeDropMembershipTables},
	}, helper))
	require.NotEmpty(t, pgString(t, ctx, db, "SELECT COALESCE(to_regclass($1)::text, '')", other+".sys_memberships"), "其他 schema 的同名表不动")
	_, err = db.ExecContext(ctx, "DELETE FROM sys_schema_upgrades")
	require.NoError(t, err)

	// 旧库形状：业务表 + 带 tenant_id 的 membership 表（tenant_id 都是 0，v4 能通过）。
	require.NoError(t, client.Schema.Create(ctx))
	for _, stmt := range []string{
		"CREATE TABLE sys_memberships (id serial PRIMARY KEY, tenant_id bigint DEFAULT 0, user_id bigint, role_id bigint, is_primary boolean, status varchar)",
		"CREATE UNIQUE INDEX uix_sys_membership_tenant_user ON sys_memberships (tenant_id, user_id)",
		"CREATE TABLE sys_membership_roles (id serial PRIMARY KEY, tenant_id bigint DEFAULT 0, membership_id bigint, role_id bigint)",
		"CREATE TABLE sys_membership_positions (id serial PRIMARY KEY, tenant_id bigint DEFAULT 0, membership_id bigint, position_id bigint)",
		"CREATE TABLE sys_membership_org_units (id serial PRIMARY KEY, tenant_id bigint DEFAULT 0, membership_id bigint, org_unit_id bigint)",
		"INSERT INTO sys_memberships (user_id, role_id, is_primary, status) VALUES (1, 1, true, 'ACTIVE')",
		"INSERT INTO sys_membership_roles (membership_id, role_id) VALUES (1, 1)",
		"INSERT INTO sys_membership_positions (membership_id, position_id) VALUES (1, 1)",
		"INSERT INTO sys_membership_org_units (membership_id, org_unit_id) VALUES (1, 1)",
	} {
		_, err = db.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	require.NoError(t, RunPreMigrateSchemaUpgrades(ctx, drv, helper))
	require.NoError(t, client.Schema.Create(ctx))
	require.NoError(t, RunSchemaUpgrades(ctx, drv, "", helper))
	// 再启动一次：已记录的步骤不重复执行。
	require.NoError(t, RunPreMigrateSchemaUpgrades(ctx, drv, helper))
	require.NoError(t, RunSchemaUpgrades(ctx, drv, "", helper))

	for _, table := range membershipTables {
		require.Empty(t, pgString(t, ctx, db, "SELECT COALESCE(to_regclass($1)::text, '')", schema+"."+table), "%s 应已删除", table)
	}
	require.NotEmpty(t, pgString(t, ctx, db, "SELECT COALESCE(to_regclass($1)::text, '')", other+".sys_memberships"), "其他 schema 的同名表不动")
	var recorded int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sys_schema_upgrades WHERE version IN (4, 6)").Scan(&recorded))
	require.Equal(t, 2, recorded, "v4、v6 各记录一次")
}
