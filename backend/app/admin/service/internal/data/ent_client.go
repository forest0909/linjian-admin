package data

import (
	"context"
	"fmt"

	"entgo.io/ent/dialect/sql"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "github.com/lib/pq"

	entCrud "go-wind-admin/third_party/go-crud/entgo"

	"go-wind-admin/third_party/kratos-bootstrap/bootstrap"
	entBootstrap "go-wind-admin/third_party/kratos-bootstrap/database/ent"

	"go-wind-admin/app/admin/service/internal/data/ent"
	"go-wind-admin/app/admin/service/internal/data/ent/migrate"
	_ "go-wind-admin/app/admin/service/internal/data/ent/runtime"
)

// NewEntClient 创建Ent ORM数据库客户端
func NewEntClient(ctx *bootstrap.Context) (*entCrud.EntClient[*ent.Client], func(), error) {
	l := ctx.NewLoggerHelper("ent/data/admin-service")

	cfg := ctx.GetConfig()
	if cfg == nil || cfg.Data == nil {
		l.Errorf(context.Background(), "[ENT] failed getting config")
		panic("[ENT] failed getting config")
	}

	cli, err := entBootstrap.NewEntClient(cfg, func(drv *sql.Driver) *ent.Client {
		client := ent.NewClient(
			ent.Driver(drv),
			ent.Log(func(a ...any) {
				l.Debug(context.Background(), fmt.Sprint(a...))
			}),
		)
		if client == nil {
			l.Errorf(context.Background(), "[ENT] failed creating ent client")
			panic("[ENT] failed creating ent client")
		}

		// run the auto migration tool
		if cfg.Data.Database.GetMigrate() {
			// 必须先于自动迁移的升级步骤（删列删索引），在启动锁内执行（见 schema_upgrade.go）。
			if err := RunPreMigrateSchemaUpgrades(ctx.Context(), drv, l); err != nil {
				l.Errorf(context.Background(), "[UPGRADE] pre-migrate schema upgrade failed: %v", err)
				panic("[UPGRADE] pre-migrate schema upgrade failed")
			}
			if err := client.Schema.Create(ctx.Context(), migrate.WithForeignKeys(true)); err != nil {
				l.Errorf(context.Background(), "[ENT] failed creating schema resources: %v", err)
				panic("[ENT] failed creating schema resources")
			}
		}

		return client
	})
	if err != nil {
		l.Errorf(context.Background(), "[ENT] failed creating ent client: %v", err)
		panic("[ENT] failed creating ent client")
	}

	// 版本化升级步骤：Schema.Create 之后、默认数据播种之前，在启动锁内执行（见 schema_upgrade.go）。
	// migrate 关闭时表结构由运维手工管理，升级步骤同样不执行。
	if cfg.Data.Database.GetMigrate() {
		if err = RunSchemaUpgrades(ctx.Context(), cli.Driver(), cfg.GetOss().GetMinio().GetDownloadHost(), l); err != nil {
			l.Errorf(context.Background(), "[UPGRADE] schema upgrade failed: %v", err)
			if cleanErr := cli.Close(); cleanErr != nil {
				l.Errorf(context.Background(), "[ENT] failed closing ent client: %v", cleanErr)
			}
			return nil, nil, fmt.Errorf("schema upgrade: %w", err)
		}
	}

	return cli, func() {
		if cleanErr := cli.Close(); cleanErr != nil {
			l.Errorf(context.Background(), "[ENT] failed closing ent client: %v", cleanErr)
		}
	}, nil
}
