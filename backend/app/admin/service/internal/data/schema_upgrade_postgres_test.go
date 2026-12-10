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
	} {
		_, err = db.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	require.True(t, pgColumnExists(t, ctx, db, schema, "sys_positions", "tenant_id"))

	helper := nopUpgradeLogger()
	require.NoError(t, RunPreMigrateSchemaUpgrades(ctx, drv, helper))
	require.NoError(t, client.Schema.Create(ctx))
	// 再跑一次：已记录的步骤不会重复执行。
	require.NoError(t, RunPreMigrateSchemaUpgrades(ctx, drv, helper))

	for _, table := range []string{"sys_positions", "sys_roles"} {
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
