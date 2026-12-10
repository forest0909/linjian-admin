package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"

	"go-wind-admin/third_party/go-crud/entgo/mixin"
)

// Role holds the schema definition for the Role entity.
type Role struct {
	ent.Schema
}

func (Role) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{
			Table:     "sys_roles",
			Charset:   "utf8mb4",
			Collation: "utf8mb4_bin",
		},
		entsql.WithComments(true),
		schema.Comment("角色表"),
	}
}

// Fields of the Role.
func (Role) Fields() []ent.Field {
	return []ent.Field{
		field.String("name").
			Comment("角色名称").
			NotEmpty().
			Optional().
			Nillable(),

		field.String("code").
			Comment("角色标识").
			NotEmpty().
			Optional().
			Nillable(),

		field.Bool("is_protected").
			Comment("是否受保护的角色").
			Default(false).
			Nillable(),

		field.Enum("type").
			Comment("角色类型").
			NamedValues(
				"System", "SYSTEM",
				"Template", "TEMPLATE",
				"Tenant", "TENANT",
			).
			Default("TENANT").
			Nillable(),

		// 数据权限范围（若依式角色级数据范围）。枚举值字符串必须与
		// identity.service.v1.DataScope 的枚举值逐字一致，否则
		// mapper.EnumTypeConverter 直传值会在两端口径错位引发 500。
		// 默认 ALL：存量角色迁移回填全量，管理员按角色收紧。
		field.Enum("data_scope").
			Comment("数据权限范围").
			NamedValues(
				"All", "ALL",
				"Self", "SELF",
				"UnitOnly", "UNIT_ONLY",
				"UnitAndChild", "UNIT_AND_CHILD",
				"SelectedUnits", "SELECTED_UNITS",
			).
			Default("ALL").
			Nillable(),
	}
}

// Mixin of the Role.
func (Role) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixin.AutoIncrementId{},
		mixin.TimeAt{},
		mixin.OperatorID{},
		mixin.Remark{},
		mixin.Description{},
		mixin.SortOrder{},
		mixin.SwitchStatus{},
	}
}

// Indexes of the Role.
func (Role) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("code").
			Unique().
			StorageKey("uix_sys_roles_code"),
		// 全局 name 索引（模糊/快速搜索）
		index.Fields("name").
			StorageKey("idx_sys_roles_name"),

		// 保护/启用状态查询
		index.Fields("is_protected").
			StorageKey("idx_sys_roles_is_protected"),
		index.Fields("status").
			StorageKey("idx_sys_roles_status"),

		// 排序/范围查询优化
		index.Fields("sort_order").
			StorageKey("idx_sys_roles_sort_order"),
		index.Fields("created_at").
			StorageKey("idx_sys_roles_created_at"),

		// 按操作人查询（audit）
		index.Fields("created_by").
			StorageKey("idx_sys_roles_created_by"),
	}
}
