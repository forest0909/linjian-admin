package data

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"

	bLogger "go-wind-admin/third_party/kratos-bootstrap/logger"

	"go-wind-admin/app/admin/service/internal/data/ent"
	"go-wind-admin/app/admin/service/internal/data/ent/user"
	"go-wind-admin/pkg/oss"
	"go-wind-admin/third_party/go-crud/viewer"
)

// 版本化的数据库升级步骤。
//
// ent 自动迁移（Schema.Create）只加表、加列、加索引；删表删列、数据回填、清理旧数据这类
// 一次性的事写成这里的步骤。启动时在 Schema.Create 之后、默认数据播种之前，按版本号
// 顺序执行还没执行过的步骤，每步成功后在 sys_schema_upgrades 记一行，以后不再执行。
// 标了 BeforeAutoMigrate 的步骤改在 Schema.Create 之前执行（删列删索引这类必须先于
// 自动迁移的改动）。两处都在外层的启动锁（AcquireStartupLock）里，多实例互斥。
//
// 写步骤的约定（见 docs/field_change_guide.md「升级步骤」）：
//   - 只往列表末尾追加，版本号递增，已发布的步骤不改不删。唯一的例外是 2026-12 去租户时
//     删掉了 v1 purge_legacy_tenant_config 和 v2 drop_legacy_tenant_tables：它们只服务于
//     多租户时代的旧库，那样的库已经不存在了（没有生产库）。版本号 1、2 保留，不再使用；
//   - 全新库也会执行每一步，所以要对空库安全（DROP TABLE IF EXISTS、按条件删）；
//   - 每步在一个事务里执行，记录行和步骤同一事务提交。MySQL 的 DDL 会隐式提交，
//     含 DDL 的步骤在 MySQL 上做不到原子，失败后重启会整步重跑，所以步骤要能重复执行。

// schemaUpgradeTable 升级记录表。不放进 ent schema：它只给本文件用，不需要生成代码。
const schemaUpgradeTable = "sys_schema_upgrades"

// createSchemaUpgradeTableSQL PostgreSQL / MySQL / SQLite 通用。
const createSchemaUpgradeTableSQL = `CREATE TABLE IF NOT EXISTS sys_schema_upgrades (
    version INTEGER NOT NULL PRIMARY KEY,
    name VARCHAR(255) NOT NULL,
    applied_at TIMESTAMP NOT NULL
)`

// schemaUpgradeStep 一个升级步骤。client 绑定在本步的事务上；drv 用来执行原生 SQL（同一事务），
// drv.Dialect() 是数据库方言。
type schemaUpgradeStep struct {
	Version int
	Name    string
	// BeforeAutoMigrate 为 true 时在 Schema.Create 之前执行（RunPreMigrateSchemaUpgrades）。
	BeforeAutoMigrate bool
	Run               func(ctx context.Context, client *ent.Client, drv dialect.Driver, l *bLogger.Helper) error
}

// schemaUpgradeSteps 全部升级步骤，按版本号升序，只追加。
// legacyAvatarHost 是 MinIO 的 download_host，v3 用它认出旧版头像地址。
func schemaUpgradeSteps(legacyAvatarHost string) []schemaUpgradeStep {
	return []schemaUpgradeStep{
		// 版本 1、2 已删除并保留不用，见文件头的说明。
		{Version: 3, Name: "rewrite_legacy_avatar_urls", Run: upgradeRewriteLegacyAvatarURLs(legacyAvatarHost)},
		{Version: 4, Name: "drop_tenant_id_columns", BeforeAutoMigrate: true, Run: upgradeDropTenantIDColumns},
		{Version: 5, Name: "check_dict_entry_value_duplicates", BeforeAutoMigrate: true, Run: upgradeCheckDictEntryValueDuplicates},
		{Version: 6, Name: "drop_membership_tables", Run: upgradeDropMembershipTables},
	}
}

// RunPreMigrateSchemaUpgrades 执行还没执行过的、要在 Schema.Create 之前跑的升级步骤。
func RunPreMigrateSchemaUpgrades(ctx context.Context, drv *entsql.Driver, l *bLogger.Helper) error {
	return runSchemaUpgrades(ctx, drv, schemaUpgradePhase(schemaUpgradeSteps(""), true), l)
}

// RunSchemaUpgrades 执行还没执行过的、在 Schema.Create 之后跑的升级步骤。任何一步失败立即返回原始错误，该步不写记录。
func RunSchemaUpgrades(ctx context.Context, drv *entsql.Driver, legacyAvatarHost string, l *bLogger.Helper) error {
	return runSchemaUpgrades(ctx, drv, schemaUpgradePhase(schemaUpgradeSteps(legacyAvatarHost), false), l)
}

// schemaUpgradePhase 挑出 Schema.Create 之前（before=true）或之后执行的步骤，保持原顺序。
func schemaUpgradePhase(steps []schemaUpgradeStep, before bool) []schemaUpgradeStep {
	out := make([]schemaUpgradeStep, 0, len(steps))
	for _, s := range steps {
		if s.BeforeAutoMigrate == before {
			out = append(out, s)
		}
	}
	return out
}

func runSchemaUpgrades(ctx context.Context, drv *entsql.Driver, steps []schemaUpgradeStep, l *bLogger.Helper) error {
	ctx = viewer.WithSystemContext(ctx)

	if err := drv.Exec(ctx, createSchemaUpgradeTableSQL, []any{}, nil); err != nil {
		return fmt.Errorf("create %s: %w", schemaUpgradeTable, err)
	}
	applied, err := appliedSchemaUpgrades(ctx, drv)
	if err != nil {
		return fmt.Errorf("read %s: %w", schemaUpgradeTable, err)
	}

	last := 0
	for _, step := range steps {
		if step.Version <= last {
			return fmt.Errorf("schema upgrade steps out of order: version %d after %d", step.Version, last)
		}
		last = step.Version
		if applied[step.Version] {
			continue
		}
		l.Infof(ctx, "[UPGRADE] running step %d %s", step.Version, step.Name)
		if err = runSchemaUpgradeStep(ctx, drv, step, l); err != nil {
			return fmt.Errorf("schema upgrade step %d %s: %w", step.Version, step.Name, err)
		}
		l.Infof(ctx, "[UPGRADE] step %d %s done", step.Version, step.Name)
	}
	return nil
}

func appliedSchemaUpgrades(ctx context.Context, drv *entsql.Driver) (map[int]bool, error) {
	var rows entsql.Rows
	if err := drv.Query(ctx, "SELECT version FROM "+schemaUpgradeTable, []any{}, &rows); err != nil {
		return nil, err
	}
	defer rows.Close()
	applied := make(map[int]bool)
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		applied[v] = true
	}
	return applied, rows.Err()
}

func runSchemaUpgradeStep(ctx context.Context, drv *entsql.Driver, step schemaUpgradeStep, l *bLogger.Helper) (err error) {
	tx, err := drv.Tx(ctx)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if committed {
			return
		}
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			l.Errorf(ctx, "[UPGRADE] rollback step %d failed: %v", step.Version, rbErr)
		}
	}()

	txDrv := upgradeTxDriver{ExecQuerier: tx, name: drv.Dialect()}
	client := ent.NewClient(ent.Driver(txDrv))
	if err = step.Run(ctx, client, txDrv, l); err != nil {
		return err
	}

	query, args := schemaUpgradeRecordInsert(drv.Dialect(), step, time.Now().UTC())
	if err = tx.Exec(ctx, query, args, nil); err != nil {
		return fmt.Errorf("record step: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	committed = true
	return nil
}

// schemaUpgradeRecordInsert 按方言构造记录行的 INSERT（PostgreSQL 用 $n 占位符）。
func schemaUpgradeRecordInsert(driverName string, step schemaUpgradeStep, at time.Time) (string, []any) {
	if isPostgresDriver(driverName) {
		driverName = dialect.Postgres
	}
	return entsql.Dialect(driverName).
		Insert(schemaUpgradeTable).
		Columns("version", "name", "applied_at").
		Values(step.Version, step.Name, at).
		Query()
}

// upgradeTxDriver 把一个已开启的事务包成 ent 驱动，让步骤里的 ent 读写都落在这个事务上。
type upgradeTxDriver struct {
	dialect.ExecQuerier
	name string
}

func (d upgradeTxDriver) Tx(context.Context) (dialect.Tx, error) { return dialect.NopTx(d), nil }
func (d upgradeTxDriver) Close() error                           { return nil }
func (d upgradeTxDriver) Dialect() string                        { return d.name }

// ───────────────────────── 步骤 ─────────────────────────

// upgradeRewriteLegacyAvatarURLs v3：把旧版存进 user.avatar 的 {download_host}/images/avatar/{userId}/{name}
// 改写成 /admin/v1/avatars/{userId}/{name}。旧值没有协议头、指向私有桶，任何部署下都显示不出来。
// 只改能确认是本系统给该用户上传的头像对象的值；外链（ImageUrl 设置的）和其他值不动。
// 没配 download_host 时认不出旧地址，什么都不改。
func upgradeRewriteLegacyAvatarURLs(legacyAvatarHost string) func(context.Context, *ent.Client, dialect.Driver, *bLogger.Helper) error {
	return func(ctx context.Context, client *ent.Client, _ dialect.Driver, l *bLogger.Helper) error {
		if legacyAvatarHost == "" {
			l.Infof(ctx, "[UPGRADE] oss.minio.download_host is empty, legacy avatar urls cannot be recognized, skipped")
			return nil
		}
		users, err := client.User.Query().
			Where(user.AvatarNotNil(), user.AvatarNEQ("")).
			Select(user.FieldID, user.FieldAvatar).
			All(ctx)
		if err != nil {
			return fmt.Errorf("query user avatars: %w", err)
		}
		rewritten := 0
		for _, u := range users {
			object, ok := oss.LegacyAvatarObject(legacyAvatarHost, *u.Avatar, u.ID)
			if !ok {
				continue
			}
			newURL := oss.AvatarURL(u.ID, path.Base(object))
			if err = client.User.UpdateOneID(u.ID).SetAvatar(newURL).Exec(ctx); err != nil {
				return fmt.Errorf("rewrite avatar of user %d: %w", u.ID, err)
			}
			rewritten++
		}
		if rewritten > 0 {
			l.Infof(ctx, "[UPGRADE] rewrote %d legacy avatar urls", rewritten)
		}
		return nil
	}
}

// tenantIDTables 去租户前带 tenant_id 列的表。
var tenantIDTables = []string{
	"files",
	"internal_message_categories",
	"internal_message_recipients",
	"internal_messages",
	"sys_dict_entries",
	"sys_dict_entry_i18n",
	"sys_dict_types",
	"sys_login_audit_logs",
	"sys_membership_org_units",
	"sys_membership_positions",
	"sys_membership_roles",
	"sys_memberships",
	"sys_operation_audit_logs",
	"sys_org_units",
	"sys_positions",
	"sys_role_field_permissions",
	"sys_role_metadata",
	"sys_role_org_units",
	"sys_role_permissions",
	"sys_roles",
	"sys_tasks",
	"sys_user_credentials",
	"sys_user_org_units",
	"sys_user_positions",
	"sys_user_roles",
	"sys_users",
}

// upgradeDropTenantIDColumns v4：删掉 tenant_id 列和所有含它的索引。
// 在 Schema.Create 之前执行：去掉 tenant_id 后的新索引（如唯一的 code）要建在新表形上，
// 旧索引也不能和新索引撞名。表或列不存在时什么都不做（全新库）。
// 只差 tenant_id 的重复行会让随后的 Schema.Create 建唯一索引失败，那是要人工处理的数据问题。
//
// PostgreSQL 和 MySQL 上删列之前先做两件事：
//   - 还有 tenant_id 非 0 的行就报错退出，什么都不删、不记录，下次启动再查。这些行属于已删除的租户
//     （登录不了的账号、它们的角色和数据），列一删就会悄悄变成有效数据，必须先人工处理。
//     sys_users、sys_user_credentials 里 tenant_id 为 NULL 的行也算：旧版登录按 tenant_id = 0 查，
//     这些账号以前同样登录不了。
//
// PostgreSQL 上每张表只按 search_path 解析一次（to_regclass），探测、统计、转换、删列都用解析出的
// 带 schema 的限定名，不会出现探测看的是一个 schema、ALTER 落到另一个 schema 的情况。
//   - 角色类型 TENANT 改成 SYSTEM、角色元数据作用域 TENANT 改成 PLATFORM。放在自动迁移之前，
//     MySQL 收窄 ENUM 时才不会碰到旧值。
func upgradeDropTenantIDColumns(ctx context.Context, _ *ent.Client, drv dialect.Driver, l *bLogger.Helper) error {
	name := drv.Dialect()
	if isPostgresDriver(name) || name == dialect.MySQL {
		if err := checkLegacyTenantRows(ctx, drv); err != nil {
			return err
		}
		if err := convertTenantRoleValues(ctx, drv, l); err != nil {
			return err
		}
	}
	switch {
	case isPostgresDriver(name):
		// PostgreSQL 删列时一并删掉含该列的索引和约束。
		for _, table := range tenantIDTables {
			ref, _, exists, err := resolveUpgradeTable(ctx, drv, table)
			if err != nil {
				return fmt.Errorf("resolve table %s: %w", table, err)
			}
			if !exists {
				continue
			}
			if err = drv.Exec(ctx, "ALTER TABLE "+ref+" DROP COLUMN IF EXISTS tenant_id", []any{}, nil); err != nil {
				return fmt.Errorf("drop %s.tenant_id: %w", ref, err)
			}
		}
	case name == dialect.MySQL:
		// MySQL 删列只会把列从多列索引里去掉、留下形状变了的旧索引，所以先删索引再删列。
		for _, table := range tenantIDTables {
			indexes, err := queryUpgradeStrings(ctx, drv,
				"SELECT DISTINCT INDEX_NAME FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = 'tenant_id'", table)
			if err != nil {
				return fmt.Errorf("list tenant_id indexes of %s: %w", table, err)
			}
			for _, index := range indexes {
				if err = drv.Exec(ctx, "ALTER TABLE `"+table+"` DROP INDEX `"+index+"`", []any{}, nil); err != nil {
					return fmt.Errorf("drop index %s.%s: %w", table, index, err)
				}
			}
			columns, err := queryUpgradeStrings(ctx, drv,
				"SELECT COLUMN_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = 'tenant_id'", table)
			if err != nil {
				return fmt.Errorf("check %s.tenant_id: %w", table, err)
			}
			if len(columns) > 0 {
				if err = drv.Exec(ctx, "ALTER TABLE `"+table+"` DROP COLUMN tenant_id", []any{}, nil); err != nil {
					return fmt.Errorf("drop %s.tenant_id: %w", table, err)
				}
			}
		}
	case name == dialect.SQLite:
		// SQLite 只用于全新的测试库，不会有 tenant_id；万一有就报错，不在这里重建表。
		for _, table := range tenantIDTables {
			columns, err := queryUpgradeStrings(ctx, drv, "SELECT name FROM pragma_table_info(?) WHERE name = 'tenant_id'", table)
			if err != nil {
				return fmt.Errorf("check %s.tenant_id: %w", table, err)
			}
			if len(columns) > 0 {
				return fmt.Errorf("sqlite table %s still has tenant_id, recreate the database", table)
			}
		}
	default:
		return fmt.Errorf("unsupported dialect %q", name)
	}
	l.Infof(ctx, "[UPGRADE] dropped tenant_id columns and their indexes where present")
	return nil
}

// tenantNullIsLegacyTables 这些表里 tenant_id 为 NULL 的行也算遗留行：旧版密码登录按 tenant_id = 0
// 查凭据和用户，NULL 的账号以前登录不了，删列后不能悄悄变成能登录。其他表 NULL 照旧不算。
var tenantNullIsLegacyTables = map[string]bool{
	"sys_users":            true,
	"sys_user_credentials": true,
}

// checkLegacyTenantRows 统计每张还带 tenant_id 列的表里的遗留行（tenant_id 非空且非 0；
// tenantNullIsLegacyTables 里的表 NULL 也算），有就返回一个列出全部表和行数的错误。
func checkLegacyTenantRows(ctx context.Context, drv dialect.Driver) error {
	var found []string
	for _, table := range tenantIDTables {
		ref, schema, exists, err := resolveUpgradeTable(ctx, drv, table)
		if err != nil {
			return fmt.Errorf("resolve table %s: %w", table, err)
		}
		if exists {
			exists, err = upgradeColumnExists(ctx, drv, schema, table, "tenant_id")
			if err != nil {
				return fmt.Errorf("check %s.tenant_id: %w", table, err)
			}
		}
		if !exists {
			continue
		}
		where := "tenant_id IS NOT NULL AND tenant_id <> 0"
		if tenantNullIsLegacyTables[table] {
			where = "tenant_id IS NULL OR tenant_id <> 0"
		}
		n, err := queryUpgradeCount(ctx, drv, "SELECT COUNT(*) FROM "+ref+" WHERE "+where)
		if err != nil {
			return fmt.Errorf("count legacy tenant rows of %s: %w", table, err)
		}
		if n > 0 {
			found = append(found, fmt.Sprintf("%s=%d", table, n))
		}
	}
	if len(found) > 0 {
		return fmt.Errorf("rows of removed tenants (tenant_id not 0, or NULL in sys_users / sys_user_credentials) still exist: %s; "+
			"nothing was changed, remove or keep them by hand as described in docs/tenant_isolation.md, then restart",
			strings.Join(found, ", "))
	}
	return nil
}

// convertTenantRoleValues 把已删除的角色类型 TENANT 改成 SYSTEM、角色元数据作用域 TENANT 改成 PLATFORM。表或列不存在时跳过。
func convertTenantRoleValues(ctx context.Context, drv dialect.Driver, l *bLogger.Helper) error {
	for _, c := range []struct{ table, column, to string }{
		{"sys_roles", "type", "SYSTEM"},
		{"sys_role_metadata", "scope", "PLATFORM"},
	} {
		ref, schema, exists, err := resolveUpgradeTable(ctx, drv, c.table)
		if err != nil {
			return fmt.Errorf("resolve table %s: %w", c.table, err)
		}
		if exists {
			exists, err = upgradeColumnExists(ctx, drv, schema, c.table, c.column)
			if err != nil {
				return fmt.Errorf("check %s.%s: %w", c.table, c.column, err)
			}
		}
		if !exists {
			continue
		}
		column := c.column
		if drv.Dialect() == dialect.MySQL {
			column = "`" + column + "`"
		}
		var res sql.Result
		query := "UPDATE " + ref + " SET " + column + " = '" + c.to + "' WHERE " + column + " = 'TENANT'"
		if err = drv.Exec(ctx, query, []any{}, &res); err != nil {
			return fmt.Errorf("convert %s.%s TENANT to %s: %w", c.table, c.column, c.to, err)
		}
		if n, raErr := res.RowsAffected(); raErr != nil {
			l.Warnf(ctx, "[UPGRADE] rows affected of %s.%s conversion unknown: %v", c.table, c.column, raErr)
		} else if n > 0 {
			l.Infof(ctx, "[UPGRADE] converted %d rows of %s.%s from TENANT to %s", n, c.table, c.column, c.to)
		}
	}
	return nil
}

// dictEntryDuplicateListCap v5 报错里最多列出多少组重复。
const dictEntryDuplicateListCap = 20

// upgradeCheckDictEntryValueDuplicates v5：随后的自动迁移要在 sys_dict_entries 上建唯一索引
// uix_sys_dict_entries_type_id_entry_value，已有重复值时建索引会失败、只留下数据库的原始报错。
// 这一步在自动迁移之前查重：有同一 type_id 下 entry_value 相同的行就报错退出，列出前若干组
// （类型 ID、值、行数），什么都不改、不记录，人工处理后重启再查。只查不改，索引由自动迁移建。
// type_id 或 entry_value 为 NULL 的行不参与唯一判定（三种数据库的唯一索引都允许多个 NULL），不算重复。
// 表不存在（全新库）时什么都不做。
func upgradeCheckDictEntryValueDuplicates(ctx context.Context, _ *ent.Client, drv dialect.Driver, _ *bLogger.Helper) error {
	const table = "sys_dict_entries"
	ref, schema, exists, err := resolveUpgradeTable(ctx, drv, table)
	if err != nil {
		return fmt.Errorf("resolve table %s: %w", table, err)
	}
	if exists {
		if drv.Dialect() == dialect.SQLite {
			var columns []string
			columns, err = queryUpgradeStrings(ctx, drv, "SELECT name FROM pragma_table_info(?) WHERE name = 'type_id'", table)
			exists = len(columns) > 0
		} else {
			exists, err = upgradeColumnExists(ctx, drv, schema, table, "type_id")
		}
		if err != nil {
			return fmt.Errorf("check %s.type_id: %w", table, err)
		}
	}
	if !exists {
		return nil
	}

	var rows entsql.Rows
	query := "SELECT type_id, entry_value, COUNT(*) FROM " + ref +
		" WHERE type_id IS NOT NULL AND entry_value IS NOT NULL" +
		" GROUP BY type_id, entry_value HAVING COUNT(*) > 1" +
		" ORDER BY type_id, entry_value" +
		fmt.Sprintf(" LIMIT %d", dictEntryDuplicateListCap+1)
	if err = drv.Query(ctx, query, []any{}, &rows); err != nil {
		return fmt.Errorf("find duplicate values in %s: %w", table, err)
	}
	defer rows.Close()
	var found []string
	for rows.Next() {
		var (
			typeID int64
			value  string
			n      int64
		)
		if err = rows.Scan(&typeID, &value, &n); err != nil {
			return fmt.Errorf("scan duplicate values in %s: %w", table, err)
		}
		found = append(found, fmt.Sprintf("type_id=%d value=%q count=%d", typeID, value, n))
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("find duplicate values in %s: %w", table, err)
	}
	if len(found) == 0 {
		return nil
	}
	more := ""
	if len(found) > dictEntryDuplicateListCap {
		found = found[:dictEntryDuplicateListCap]
		more = "; more groups not listed"
	}
	return fmt.Errorf("dict entries with the same value under one dict type exist (%s%s); "+
		"nothing was changed, the unique index uix_sys_dict_entries_type_id_entry_value cannot be created until they are removed or renamed by hand, then restart",
		strings.Join(found, "; "), more)
}

// membershipTables 已删除的成员关系（Membership）子系统的表，依赖表在前。
// 四张表之间、其他表和它们之间都没有外键（ent schema 里没有边），顺序只是按依赖关系排。
var membershipTables = []string{
	"sys_membership_org_units",
	"sys_membership_positions",
	"sys_membership_roles",
	"sys_memberships",
}

// upgradeDropMembershipTables v6：删掉 Membership 的四张表。Membership 是多租户时代"用户在某个租户里的身份"，
// 去租户后没有任何代码读写这些表，ent schema 也已删除，自动迁移不会再建它们。
// 不查数据、不备份（没有生产库）。表不存在（全新库）时什么都不做。
// 在自动迁移之后执行，排在 v4 之后：旧库上 v4 先删掉这几张表的 tenant_id 列，v6 再整表删除。
func upgradeDropMembershipTables(ctx context.Context, _ *ent.Client, drv dialect.Driver, l *bLogger.Helper) error {
	// PostgreSQL 只删当前 schema（自动迁移建表的那个）里的表，不用 resolveUpgradeTable：
	// 它按 search_path 解析，当前 schema 没有这张表时会找到排在后面的 schema 里的同名表，删错地方。
	prefix := ""
	if isPostgresDriver(drv.Dialect()) {
		schemas, err := queryUpgradeStrings(ctx, drv, "SELECT current_schema()")
		if err != nil {
			return fmt.Errorf("query current schema: %w", err)
		}
		if len(schemas) == 0 || schemas[0] == "" {
			return fmt.Errorf("query current schema: no current schema")
		}
		prefix = pgQuoteIdent(schemas[0]) + "."
	}
	for _, table := range membershipTables {
		ref := "`" + table + "`"
		if prefix != "" {
			ref = prefix + pgQuoteIdent(table)
		}
		if err := drv.Exec(ctx, "DROP TABLE IF EXISTS "+ref, []any{}, nil); err != nil {
			return fmt.Errorf("drop table %s: %w", table, err)
		}
	}
	l.Infof(ctx, "[UPGRADE] dropped membership tables where present")
	return nil
}

// resolveUpgradeTable 解析表名，返回之后所有语句都要用的引用 ref 和所在 schema。
// PostgreSQL：按连接的 search_path 用 to_regclass 解析（和不带 schema 的 ALTER/UPDATE 解析到同一张表），
// ref 是带引号的 "schema"."table"；表不存在时 exists=false。
// MySQL：当前库（DATABASE()），ref 是 `table`，表是否存在交给随后的列探测判断（列探测同样限定 DATABASE()）。
func resolveUpgradeTable(ctx context.Context, drv dialect.Driver, table string) (ref, schema string, exists bool, err error) {
	if !isPostgresDriver(drv.Dialect()) {
		return "`" + table + "`", "", true, nil
	}
	schemas, err := queryUpgradeStrings(ctx, drv,
		"SELECT n.nspname FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace WHERE c.oid = to_regclass($1)", table)
	if err != nil || len(schemas) == 0 {
		return "", "", false, err
	}
	schema = schemas[0]
	return pgQuoteIdent(schema) + "." + pgQuoteIdent(table), schema, true, nil
}

func pgQuoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// upgradeColumnExists 查某表有没有某列。PostgreSQL 限定 resolveUpgradeTable 解析出的 schema；MySQL 限定当前库。
func upgradeColumnExists(ctx context.Context, drv dialect.Driver, schema, table, column string) (bool, error) {
	if isPostgresDriver(drv.Dialect()) {
		columns, err := queryUpgradeStrings(ctx, drv,
			"SELECT column_name FROM information_schema.columns WHERE table_schema = $1 AND table_name = $2 AND column_name = $3",
			schema, table, column)
		return len(columns) > 0, err
	}
	columns, err := queryUpgradeStrings(ctx, drv,
		"SELECT COLUMN_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ?",
		table, column)
	return len(columns) > 0, err
}

// queryUpgradeCount 执行只返回一个整数的查询。
func queryUpgradeCount(ctx context.Context, drv dialect.Driver, query string) (int64, error) {
	var rows entsql.Rows
	if err := drv.Query(ctx, query, []any{}, &rows); err != nil {
		return 0, err
	}
	defer rows.Close()
	var n int64
	if rows.Next() {
		if err := rows.Scan(&n); err != nil {
			return 0, err
		}
	}
	return n, rows.Err()
}

// queryUpgradeStrings 执行只返回一列字符串的查询。
func queryUpgradeStrings(ctx context.Context, drv dialect.Driver, query string, args ...any) ([]string, error) {
	var rows entsql.Rows
	if err := drv.Query(ctx, query, args, &rows); err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
