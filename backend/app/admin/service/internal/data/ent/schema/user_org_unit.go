package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"

	"go-wind-admin/third_party/go-crud/entgo/mixin"
)

// UserOrgUnit 用户与组织单元关联表
type UserOrgUnit struct {
	ent.Schema
}

func (UserOrgUnit) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{
			Table:     "sys_user_org_units",
			Charset:   "utf8mb4",
			Collation: "utf8mb4_bin",
		},
		entsql.WithComments(true),
		schema.Comment("成员与组织单元关联表"),
	}
}

func (UserOrgUnit) Fields() []ent.Field {
	return []ent.Field{
		// 关联到 user（必填）
		field.Uint32("user_id").
			Comment("用户ID").
			Nillable(),

		// 关联到组织单元（必填）
		field.Uint32("org_unit_id").
			Comment("组织单元 ID").
			Nillable(),

		// 可选：在该组织内的岗位/角色引用（冗余）
		field.Uint32("position_id").
			Optional().
			Nillable().
			Comment("岗位 ID（可选，冗余）"),

		// 可选：该关联的生效/结束时间
		field.Time("start_at").
			Optional().
			Nillable().
			Comment("生效时间（UTC）"),
		field.Time("end_at").
			Optional().
			Nillable().
			Comment("结束时间（UTC）"),

		// 分配审计字段（记录分配时刻与分配者）
		field.Time("assigned_at").
			Optional().
			Nillable().
			Comment("分配时间（UTC）"),
		field.Uint32("assigned_by").
			Optional().
			Nillable().
			Comment("分配者用户 ID"),

		// 标记当前是否为主要所属（用于单一场景）
		field.Bool("is_primary").
			Default(false).
			Nillable().
			Comment("是否为主所属"),

		field.Enum("status").
			Comment("关联状态").
			Optional().
			Nillable().
			Default("ACTIVE").
			NamedValues(
				"Active", "ACTIVE",
				"Pending", "PENDING",
				"Inactive", "INACTIVE",
				"Suspended", "SUSPENDED",
				"Expired", "EXPIRED",
			),
	}
}

func (UserOrgUnit) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixin.AutoIncrementId{},
		mixin.TimeAt{},
		mixin.OperatorID{},
		mixin.Remark{},
	}
}

func (UserOrgUnit) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_id", "org_unit_id", "position_id").
			Unique().
			StorageKey("uix_uou_user_org_pos"),

		// 注意：如果希望只允许 is_primary = true 唯一（Postgres），需在迁移脚本使用 partial unique index（例如 WHERE is_primary = true）
		index.Fields("user_id", "is_primary").
			Unique().
			StorageKey("uix_uou_user_primary"),

		// 单列索引，便于按 user/org_unit/position/role 快速过滤
		index.Fields("user_id").
			StorageKey("idx_uou_user_id"),
		index.Fields("org_unit_id").
			StorageKey("idx_uou_org_unit_id"),
		index.Fields("position_id").
			StorageKey("idx_uou_position_id"),

		// 分配者索引，用于查询由谁分配
		index.Fields("assigned_by").
			StorageKey("idx_uou_assigned_by"),

		// 主标志与状态索引
		index.Fields("is_primary").
			StorageKey("idx_uou_is_primary"),
		index.Fields("status").
			StorageKey("idx_uou_status"),

		// 时间范围查询索引（生效/结束/分配时间）
		index.Fields("start_at").
			StorageKey("idx_uou_start_at"),
		index.Fields("end_at").
			StorageKey("idx_uou_end_at"),
		index.Fields("assigned_at").
			StorageKey("idx_uou_assigned_at"),

		// 审计与分页索引（时间列放末尾便于范围扫描）
		index.Fields("created_by", "created_at").
			StorageKey("idx_uou_created_by_created_at"),
		index.Fields("created_at").
			StorageKey("idx_uou_created_at"),
	}
}
