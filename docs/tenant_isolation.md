# 租户层删除说明和旧库升级

2026-12 起，本仓库没有租户概念：表上没有 `tenant_id` 列，ent 没有租户隐私规则，令牌没有 `tid` 声明，
Casbin 不分域，接口里没有 `tenantId` 字段，角色类型和角色作用域也没有 `TENANT` 取值。新模块照常写，
不需要考虑租户。

这一页只给已有数据库升级用。全新的库不用看。

## 启动时自动做的事

服务启动时，在 `Schema.Create`（ent 自动迁移）之前执行升级步骤 v4 `drop_tenant_id_columns`
（`backend/app/admin/service/internal/data/schema_upgrade.go`）。它和其他升级步骤一样在启动锁里运行，
执行记录写进 `sys_schema_upgrades`，只执行一次。

| 数据库 | 做法 |
|---|---|
| PostgreSQL | 对每张原来带租户列的表执行 `ALTER TABLE IF EXISTS … DROP COLUMN IF EXISTS tenant_id`。含这一列的索引和约束由 PostgreSQL 一并删除 |
| MySQL | 先从 `information_schema.STATISTICS` 找出所有含 `tenant_id` 的索引并删除，再在列存在时删列 |
| SQLite | 只用于全新的测试库。列不存在时什么都不做；列存在就报错，提示重建库 |

删完列以后，`Schema.Create` 按新 schema 建索引。原来的 `(tenant_id, code)` 这类联合唯一索引变成单列
唯一索引，例如 `sys_positions.code`、`sys_roles.code`、`sys_users.email`。

## 升级前要手工处理的数据

**只靠 tenant_id 区分的重复行。** 如果旧库里有两行除了 `tenant_id` 其他唯一键都相同（例如两个租户下
code 相同的岗位或角色），建新唯一索引会失败，服务启动报数据库自己的唯一约束错误。升级前先查出这类行，
删掉或改掉其中一行。可以用这样的语句检查每个带唯一索引的表：

```sql
SELECT code, COUNT(*) FROM sys_roles GROUP BY code HAVING COUNT(*) > 1;
```

**`TENANT` 类型的角色。** 以前在管理页新建角色不传类型，落库为 `TENANT`；现在默认是 `SYSTEM`，
只有 `SYSTEM` 角色能分配给用户。旧行不会自动改：

- PostgreSQL 上这些行还在，接口读出来 `type` 为空，分配给用户时被拒绝。
- MySQL 上 `type` 和 `scope` 是 ENUM 列，自动迁移收窄取值时会因为这些行失败。

升级前执行：

```sql
UPDATE sys_roles SET type = 'SYSTEM' WHERE type = 'TENANT';
UPDATE sys_role_metadata SET scope = 'PLATFORM' WHERE scope = 'TENANT';
```

## 升级前签发的令牌和缓存

- 升级前签发、带 `tid` 声明的 access token 照常可用，`tid` 被忽略。用户不需要重新登录。
- Redis 里的令牌、吊销版本、在线会话索引的 key 里没有租户段，原样可用。会话元数据里多出的 `tenantId`
  解码时忽略。
- 升级前入队、payload 带 `tenant_id` 的广播任务照常执行，多出的字段被忽略。

## 还在发 tenantId 的客户端

- 请求体里的 `tenantId` 被丢弃（HTTP 层的 JSON 解码忽略未知字段），请求照常处理。
- 更新掩码里写了 `tenant_id` 的请求返回 400（reason `BAD_REQUEST`），不改数据。
