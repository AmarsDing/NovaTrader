package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// EventCalendar 事件日历（业务深度方案第二期 N-07）：解禁、业绩披露、减持窗口、股东大会、分红等
// 有明确日期的事件。人工登记或从一条情报登记（news_id 指向那条情报）；symbol 为空表示全市场事件。
type EventCalendar struct {
	ent.Schema
}

func (EventCalendar) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "event_calendar"}}
}

func (EventCalendar) Fields() []ent.Field {
	return []ent.Field{
		field.Time("event_date").SchemaType(pgDate),
		field.String("symbol").MaxLen(16).Default("").Comment("证券代码，空为全市场事件"),
		field.String("kind").MaxLen(24).NotEmpty().Comment("unlock / earnings / holding_decrease / meeting / dividend / policy / other"),
		field.String("title").MaxLen(512).NotEmpty(),
		field.String("origin").MaxLen(16).Default("manual").Comment("manual 人工 / intel 从情报登记"),
		field.Int("news_id").Optional().Nillable().Comment("来源情报编号"),
		field.String("operator").MaxLen(64).Default(""),
		field.Time("created_at").Default(time.Now).SchemaType(pgTimestamptz),
	}
}

func (EventCalendar) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("event_date", "symbol"),
		index.Fields("symbol", "event_date", "kind", "title").Unique(),
	}
}
