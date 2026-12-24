package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// SourceStateLog 数据源状态变更历史（业务深度方案第二期 N-08）：datahub 每分钟刷新 source_health 时，
// 状态和上一次记下的不同就追加一行。用来算近 7 日、30 日可用率和主源切到备用源的时段。
// 每个「数据域 + 源」第一次出现时记一行 from_state 为空的起点，此前的历史未知。
type SourceStateLog struct {
	ent.Schema
}

func (SourceStateLog) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "source_state_log"}}
}

func (SourceStateLog) Fields() []ent.Field {
	return []ent.Field{
		field.String("domain").MaxLen(32).NotEmpty(),
		field.String("source").MaxLen(16).NotEmpty(),
		field.Int("priority").Default(0).Comment("0 为主源"),
		field.String("from_state").MaxLen(16).Default(""),
		field.String("to_state").MaxLen(16).NotEmpty(),
		field.String("error").MaxLen(512).Default(""),
		field.Time("at").SchemaType(pgTimestamptz),
	}
}

func (SourceStateLog) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("domain", "source", "at"),
		index.Fields("at"),
	}
}
