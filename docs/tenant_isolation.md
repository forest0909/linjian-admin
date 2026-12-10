# 租户层删除说明和旧库升级

2026-12 起，本仓库没有租户概念：表上没有 `tenant_id` 列，ent 没有租户隐私规则，令牌没有 `tid` 声明，
Casbin 不分域，接口里没有 `tenantId` 字段，角色类型和角色作用域也没有 `TENANT` 取值。新模块照常写，
不需要考虑租户。

这一页只给已有数据库升级用。全新的库不用看。

## 启动时自动做的事

服务启动时，在 `Schema.Create`（ent 自动迁移）之前执行升级步骤 v4 `drop_tenant_id_columns`
（`backend/app/admin/service/internal/data/schema_upgrade.go`）。它和其他升级步骤一样在启动锁里运行，
执行记录写进 `sys_schema_upgrades`，只执行一次。

PostgreSQL 和 MySQL 上，删列之前先做两件事：

1. **检查遗留租户行。** 对每张还带 `tenant_id` 列的表统计 `tenant_id` 非空且非 0 的行。只要有一张表有，
   这一步就报错退出，错误里列出每张这样的表和行数（例如 `sys_users=3, sys_roles=1`）。什么都不删、
   不改、不记录，服务启动失败，下次启动重新检查。处理办法见下面「升级前要手工处理的数据」。
2. **转换角色的 `TENANT` 取值。** `sys_roles.type` 从 `TENANT` 改成 `SYSTEM`，`sys_role_metadata.scope`
   从 `TENANT` 改成 `PLATFORM`。表或列不存在时跳过。以前在管理页新建角色不传类型，落库就是 `TENANT`；
   现在只有 `SYSTEM` 角色能分配给用户。这一步放在自动迁移之前，MySQL 收窄这两个 ENUM 列时就不会碰到旧值。

然后删列：

| 数据库 | 做法 |
|---|---|
| PostgreSQL | 对每张原来带租户列的表执行 `ALTER TABLE IF EXISTS … DROP COLUMN IF EXISTS tenant_id`。含这一列的索引和约束由 PostgreSQL 一并删除 |
| MySQL | 先从 `information_schema.STATISTICS` 找出所有含 `tenant_id` 的索引并删除，再在列存在时删列 |
| SQLite | 只用于全新的测试库。列不存在时什么都不做；列存在就报错，提示重建库 |

删完列以后，`Schema.Create` 按新 schema 建索引。原来的 `(tenant_id, code)` 这类联合唯一索引变成单列
唯一索引，例如 `sys_positions.code`、`sys_roles.code`、`sys_users.email`。

## 升级前要手工处理的数据

**`tenant_id` 非 0 的行。** 这些行属于已删除的租户：登录不了的账号、它们的凭据、角色和业务数据。
旧版密码登录按 `tenant_id = 0` 查凭据和用户，所以这些账号进不来；列一删，凭据还有效、账号状态正常的人
就能重新登录，它们的角色和数据也会混进列表。所以升级步骤不替你决定，发现这类行就停下。

先备份，然后逐表查看（错误信息里已经列出了有遗留行的表）：

```sql
-- 先看有哪些（每张表各查一次）
SELECT tenant_id, count(*) FROM sys_users WHERE tenant_id <> 0 GROUP BY tenant_id;
```

确实要保留并继续生效的行，把 `tenant_id` 改成 0（注意和现有数据的 code、用户名等是否重复，
去掉 `tenant_id` 以后它们要全局唯一）：

```sql
UPDATE sys_users SET tenant_id = 0 WHERE id IN (...);
```

不要的行删掉。每张带 `tenant_id` 的表各删一次（PostgreSQL 写法，MySQL 同理）：

```sql
DELETE FROM sys_user_credentials WHERE tenant_id <> 0;
DELETE FROM sys_user_roles WHERE tenant_id <> 0;
DELETE FROM sys_user_org_units WHERE tenant_id <> 0;
DELETE FROM sys_user_positions WHERE tenant_id <> 0;
DELETE FROM sys_users WHERE tenant_id <> 0;
DELETE FROM sys_role_permissions WHERE tenant_id <> 0;
DELETE FROM sys_role_org_units WHERE tenant_id <> 0;
DELETE FROM sys_role_field_permissions WHERE tenant_id <> 0;
DELETE FROM sys_role_metadata WHERE tenant_id <> 0;
DELETE FROM sys_roles WHERE tenant_id <> 0;
-- 其余带 tenant_id 的表：sys_org_units、sys_positions、sys_memberships、sys_membership_org_units、
-- sys_membership_positions、sys_membership_roles、sys_dict_types、sys_dict_entries、sys_dict_entry_i18n、
-- files、internal_messages、internal_message_categories、internal_message_recipients、
-- sys_login_audit_logs、sys_operation_audit_logs、sys_tasks
```

处理完重新启动，升级步骤会再检查一遍。

**只靠 tenant_id 区分的重复行。** 如果旧库里有两行除了 `tenant_id` 其他唯一键都相同（例如两个租户下
code 相同的岗位或角色），建新唯一索引会失败，服务启动报数据库自己的唯一约束错误。上面把遗留行改成 0
时最容易碰到。升级前先查出这类行，删掉或改掉其中一行。可以用这样的语句检查每个带唯一索引的表：

```sql
SELECT code, COUNT(*) FROM sys_roles GROUP BY code HAVING COUNT(*) > 1;
```

## 升级前写入的审计日志

登录日志和操作日志里保存的签名照常能验证：校验用的是库里存的哈希。但旧版本算哈希时，消息里带着
`tenant_id` 字段（值为 0），现在的消息结构没有这个字段，所以按新结构从这类旧行重新计算内容哈希，
得到的值和库里存的不同。要对旧记录做内容重算的校验方需要知道这一点。

## 升级前签发的令牌和缓存

- 升级前签发、带 `tid` 声明的 access token 照常可用，`tid` 被忽略。用户不需要重新登录。
- Redis 里的令牌、吊销版本、在线会话索引的 key 里没有租户段，原样可用。会话元数据里多出的 `tenantId`
  解码时忽略。
- 升级前入队、payload 带 `tenant_id` 的广播任务照常执行，多出的字段被忽略。

## 还在发 tenantId 的客户端

- 请求体里的 `tenantId` 被丢弃（HTTP 层的 JSON 解码忽略未知字段），请求照常处理。
- 更新掩码里写了 `tenant_id` 的请求返回 400（reason `BAD_REQUEST`），不改数据；带 `allow_missing` 且目标不存在时也一样，不会新建。
