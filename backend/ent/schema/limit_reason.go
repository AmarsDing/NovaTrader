package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// LimitReason 涨停原因的人工修正（业务深度方案第二期 N-05）：机器按「所属板块里当日热度最高的一个」归题材，
// 归错时由人改成真正的题材。一只票一个交易日一行，保存即覆盖；题材写空表示撤销修正、回到机器归类。
type LimitReason struct {
	ent.Schema
}

func (LimitReason) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "limit_reason"}}
}

func (LimitReason) Fields() []ent.Field {
	return []ent.Field{
		field.Time("trade_date").SchemaType(pgDate),
		field.String("symbol").MaxLen(16).NotEmpty(),
		field.String("theme").MaxLen(96).NotEmpty().Comment("人工认定的题材名"),
		field.String("note").MaxLen(512).Default("").Comment("涨停原因说明"),
		field.String("operator").MaxLen(64).Default(""),
		field.Time("updated_at").Default(time.Now).UpdateDefault(time.Now).SchemaType(pgTimestamptz),
	}
}

func (LimitReason) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("trade_date", "symbol").Unique(),
		index.Fields("theme", "trade_date"),
	}
}
