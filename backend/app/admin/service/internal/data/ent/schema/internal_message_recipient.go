package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"

	"go-wind-admin/third_party/go-crud/entgo/mixin"
)

// InternalMessageRecipient holds the schema definition for the InternalMessageRecipient entity.
type InternalMessageRecipient struct {
	ent.Schema
}

func (InternalMessageRecipient) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{
			Table:     "internal_message_recipients",
			Charset:   "utf8mb4",
			Collation: "utf8mb4_bin",
		},
		entsql.WithComments(true),
		schema.Comment("站内信消息用户接收信息表"),
	}
}

// Fields of the InternalMessageRecipient.
func (InternalMessageRecipient) Fields() []ent.Field {
	return []ent.Field{
		field.Uint32("message_id").
			Comment("站内信内容ID").
			Optional().
			Nillable(),

		field.Uint32("recipient_user_id").
			Comment("接收者用户ID").
			Optional().
			Nillable(),

		field.Enum("status").
			Comment("消息状态").
			NamedValues(
				"Sent", "SENT",
				"Received", "RECEIVED",
				"Read", "READ",
				"Revoked", "REVOKED",
				"Deleted", "DELETED",
			).
			Optional().
			Nillable(),

		field.Time("received_at").
			Comment("消息到达用户收件箱的时间").
			Optional().
			Nillable(),

		field.Time("read_at").
			Comment("用户阅读消息的时间").
			Optional().
			Nillable(),
	}
}

// Mixin of the InternalMessageRecipient.
func (InternalMessageRecipient) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixin.AutoIncrementId{},
		mixin.TimeAt{},
	}
}

func (InternalMessageRecipient) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("created_at").
			StorageKey("idx_internal_msg_recipient_created_at"),

		index.Fields("message_id").
			StorageKey("idx_internal_msg_recipient_message"),

		index.Fields("recipient_user_id", "created_at").
			StorageKey("idx_internal_msg_recipient_recipient_created_at"),

		index.Fields("status", "created_at").
			StorageKey("idx_internal_msg_recipient_status_created_at"),

		index.Fields("recipient_user_id", "status", "created_at").
			StorageKey("idx_internal_msg_recipient_recipient_status_created_at"),

		// 按消息 + 接收者，唯一约束：广播任务经 asynq 重试时保证 (message_id, recipient_user_id)
		// 不重复落库（配合 ent OnConflict+ResolveWithIgnore 做幂等 upsert）。
		index.Fields("message_id", "recipient_user_id").
			Unique().
			StorageKey("uq_internal_msg_recipient_message_recipient"),
	}
}
