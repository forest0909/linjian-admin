package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"

	"go-wind-admin/third_party/go-crud/entgo/mixin"
)

// DictEntry holds the schema definition for the DictEntry entity.
type DictEntry struct {
	ent.Schema
}

func (DictEntry) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{
			Table:     "sys_dict_entries",
			Charset:   "utf8mb4",
			Collation: "utf8mb4_bin",
		},
		entsql.WithComments(true),
		schema.Comment("字典项表"),
	}
}

// Fields of the DictEntry.
func (DictEntry) Fields() []ent.Field {
	return []ent.Field{
		field.String("entry_value").
			Comment("字典项的实际值").
			NotEmpty().
			Nillable(),

		field.Int32("numeric_value").
			Comment("数值型值").
			Optional().
			Nillable(),
	}
}

// Mixin of the DictEntry.
func (DictEntry) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixin.AutoIncrementId{},
		mixin.TimeAt{},
		mixin.OperatorID{},
		mixin.SortOrder{},
		mixin.IsEnabled{},
	}
}

// Edges of the DictEntry.
func (DictEntry) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("dict_type", DictType.Type).
			Ref("entries").
			Unique(),

		// 一对多边不可 Required()：i18n 在条目落库后单独建，
		// Required 会让 Create 在运行时校验 "missing required edge" 而 500。
		edge.To("i18ns", DictEntryI18n.Type).
			Annotations(entsql.Annotation{
				OnDelete: entsql.Cascade,
			}).
			StorageKey(edge.Column("entry_id")),
	}
}

// Indexes of the DictEntry.
func (DictEntry) Indexes() []ent.Index {
	return []ent.Index{
		// 同一字典类型下 entry_value 不能重复（精确比较，表排序规则是 utf8mb4_bin）。
		// 名字被 dict_entry_repo.go 用来识别撞索引的错误，升级步骤 v5 在建索引前查重。
		index.Edges("dict_type").
			Fields("entry_value").
			Unique().
			StorageKey("uix_sys_dict_entries_type_id_entry_value"),

		// 单列索引：按 entry_value 快速查询（全局或模糊搜索）
		index.Fields("entry_value").
			StorageKey("idx_sys_dict_entries_entry_value"),

		// 单列索引：按数值字段快速查询/排序
		index.Fields("numeric_value").
			StorageKey("idx_sys_dict_entries_numeric_value"),
	}
}
