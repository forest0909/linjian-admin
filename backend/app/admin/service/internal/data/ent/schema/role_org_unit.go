package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"

	"go-wind-admin/third_party/go-crud/entgo/mixin"
)

// RoleOrgUnit 角色与组织单元多对多关联表。
// 仅承载 Role.data_scope = SELECTED_UNITS 档位下的自定义授权单元集
// （对应若依 sys_role_dept）。
type RoleOrgUnit struct {
	ent.Schema
}

func (RoleOrgUnit) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{
			Table:     "sys_role_org_units",
			Charset:   "utf8mb4",
			Collation: "utf8mb4_bin",
		},
		entsql.WithComments(true),
		schema.Comment("角色与组织单元关联表"),
	}
}

// Fields of the RoleOrgUnit.
func (RoleOrgUnit) Fields() []ent.Field {
	return []ent.Field{

		field.Uint32("role_id").
			Comment("角色ID（关联sys_roles.id）").
			Nillable(),

		field.Uint32("org_unit_id").
			Comment("组织单元ID（关联org_units.id）").
			Nillable(),
	}
}

// Mixin of the RoleOrgUnit.
func (RoleOrgUnit) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixin.AutoIncrementId{},
		mixin.TimeAt{},
		mixin.OperatorID{},
	}
}

// Indexes of the RoleOrgUnit.
func (RoleOrgUnit) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("role_id", "org_unit_id").
			Unique().
			StorageKey("uix_rou_role_org_unit"),

		index.Fields("role_id").
			StorageKey("idx_rou_role"),
	}
}
