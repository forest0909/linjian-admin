# go-crud

收编日期：2026-10-26。来源是本机 Go module cache，不是 GitHub 上的最新提交。

| 模块 | 版本 |
|---|---|
| github.com/tx7do/go-crud/api | v0.0.7 |
| github.com/tx7do/go-crud/audit | v0.0.3 |
| github.com/tx7do/go-crud/cache | v0.0.2 |
| github.com/tx7do/go-crud/entgo | v0.0.57 |
| github.com/tx7do/go-crud/pagination | v0.0.16 |
| github.com/tx7do/go-crud/viewer | v0.0.8 |

本仓修改：import 路径改为 `go-wind-admin/third_party/...`。`pagination.pb.go` 的 `go_package` 描述符长度已按新路径更新。字段说明里的上游 README 链接保持原样。

2026-10-26：`entgo/rule/system.go` 的 `PermissionRule` 去掉 `IsPlatformContext()` 放行，只保留 `IsSystemContext()`。单租户下 `tenant_id == 0` 不是数据范围特权；平台管理员靠令牌里的 `ALL` 在规则内部放行。同文件的 `OwnerOnlyRule`、`SoftDeleteRule`、`DenyFieldsMutationRule`、`LimitFieldAccessRule` 未改。


2026-11-01：`entgo/pagination` 的 Page/Offset/Token 三个分页器不再保存请求级状态。它们挂在 Repository 单例上被并发请求共享，以前 `BuildSelector` 把页码写进共享字段、闭包在执行查询时才读，并发请求会互相改掉对方的 OFFSET/LIMIT（`-race` 报 DATA RACE）。现在每次新建底层分页器算出局部值，闭包只捕获局部值。回归测试：`entgo/pagination/shared_state_test.go`。

2026-11-02：`entgo/client.go` 的 `QueryAllChildrenIds` 给 SQLite 加了分支，和 MySQL 共用同一段递归 CTE（`?` 占位符，SQLite 3.8.3 起支持 `WITH RECURSIVE`）。以前 SQLite 方言下查询串为空，子树收集拿不到后代：菜单和组织单元删除时不会级联，后代成为孤儿行。回归测试：`entgo/client_helpers_test.go` 的 `TestQueryAllChildrenIds_SQLite`，以及 `service/menu_service_sqlite_test.go` 的 `TestMenuServiceSqlite_Delete_CascadesSubtree`。

2026-12-11：删除租户相关设施（本仓已去掉租户层）。
- `viewer`：`Context` 去掉 `TenantID()`、`IsPlatformContext()`、`IsTenantContext()`；`NewUserContext` 去掉 tid 参数；删除 `enforce.go`（`EnforceTenant`、`ScopedModel`、`IsTenantScopedType`、`EnforceOnScopedInstance*`、`ErrMissingViewer`）。
- `entgo`：删除 `mixin/tenant_id.go`、`rule/tenant.go`、`interceptor/tenant.go` 及其测试；`Repository` 的 Update/Delete 不再注入 tenant_id 谓词；缓存 key 去掉 `t:<tid>:` 段（旧 key 不再命中，按 TTL 过期）。
- `entgo/rule/system.go` 整个删除：`OwnerOnlyRule`、`PermissionRule`、`SoftDeleteRule`、`DenyFieldsMutationRule`、`LimitFieldAccessRule`、`DenyIfNoViewer` 在本仓已无调用方。`rule/utils.go` 的 `GetClientFromMutation` 仍被 `mixin/tree_path.go` 使用，保留。
- `audit.Entry` 去掉 `TenantID` 字段；`cache/support.go` 只改注释。
- 测试夹具 `entgo/ent`：`User` 去掉 tenant 字段，按 `generate.go` 重新生成（去掉 `--feature privacy`，夹具已没有隐私策略）。生成物里原本手加的 `CheckColumn` 挪到手写文件 `entgo/ent/check_column.go`，重新生成不会再覆盖。生成出的 `hook/` 目录没有调用方，和收编时一样不保留。

2026-12-11：`entgo/repository.go` 的 Create/Update 系列遇到掩码里有消息上不存在的字段时，返回 400（reason `BAD_REQUEST`），以前原样返回普通错误，HTTP 层落成 500。客户端在掩码里带已删除的字段（例如 `tenant_id`）就会走到这里。回归测试：`app/admin/service/internal/data/position_repo_sqlite_test.go` 的 `TestPositionRepoSqlite_Update_StaleTenantIDField`。`viewer/system_context.go` 同日只改注释。

2026-12-11：`entgo/repository.go` 新增 `ValidateUpdateMask(dto, mask, skipPaths...)`：逐条检查更新掩码的原始路径，取第一个点之前的顶层段对照消息字段（proto 名、JSON 名或转成 snake_case 后的名字任一命中即可），有不存在的顶层字段返回 400；嵌套段不校验，也不先做 `FieldMask.Normalize`（否则 `meta,meta.typo` 里的未知子路径会被父路径合并掉，`meta.title` 整串转 snake_case 会被误拒）。不改 dto 和调用方的掩码。仓储在选 `allow_missing` 的创建分支之前调用它（创建分支不经过 UpdateOne/UpdateX；有的仓储还会把 UpdateOne 的错误包成 500）。`skipPaths` 留给仓储自己剔掉另行处理、又不在消息上的路径（用户 `password`）。回归测试：`app/admin/service/internal/data` 的 `TestValidateUpdateMask`、`TestRoleRepoSqlite_Update_UnknownMaskField`、`TestDictEntryRepoSqlite_Update_UnknownMaskField`、`TestPositionRepoSqlite_Update_AllowMissingUnknownMaskField`、`TestUserRepoSqlite_Update_UnknownMaskField`，`app/admin/service/internal/service` 的 `TestUserProfileServiceSqlite_UpdateUser_UnknownMaskField`。
