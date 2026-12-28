package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// TradeTag 交易日志的人工标签（业务深度方案第二期 N-02）：追高、扛单、计划外等，
// 自动标签（模板、时段、持有期、板块）读时计算不落表。一笔交易一行，按「标的 + 首笔买入时刻」识别，保存即覆盖。
type TradeTag struct {
	ent.Schema
}

func (TradeTag) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "trade_tag"}}
}

func (TradeTag) Fields() []ent.Field {
	return []ent.Field{
		field.String("book").MaxLen(16).Default("paper"),
		field.String("trip_key").MaxLen(64).NotEmpty().Comment("标的@首笔买入时刻（UTC RFC3339）"),
		field.Strings("tags").Optional(),
		field.String("note").MaxLen(4096).Default(""),
		field.String("operator").MaxLen(64).Default(""),
		field.Time("updated_at").Default(time.Now).UpdateDefault(time.Now).SchemaType(pgTimestamptz),
	}
}

func (TradeTag) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("book", "trip_key").Unique(),
	}
}
