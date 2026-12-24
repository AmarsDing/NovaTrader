package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// DayPlanItem 是日计划里的一只关注票。
type DayPlanItem struct {
	Symbol  string  `json:"symbol"`
	Trigger string  `json:"trigger"` // 触发条件，例如「竞价高开 2% 以内且量比 > 3」
	MaxPct  float64 `json:"max_pct"` // 这只票最多占权益的比例，0 为不设
	Note    string  `json:"note,omitempty"`
}

// DayPlan 日计划（业务深度方案第二期 N-04）：收盘后写明日的情绪预判、仓位上限与关注清单，
// 第二天盘前在作战中枢读取，收盘后与当天成交对账（对账读时计算，不落表）。
// 一个账本一个交易日一行，保存即整行覆盖。
type DayPlan struct {
	ent.Schema
}

func (DayPlan) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "day_plan"}}
}

func (DayPlan) Fields() []ent.Field {
	return []ent.Field{
		field.String("book").MaxLen(16).Default("paper").Comment("paper 模拟盘，live 实盘"),
		field.Time("trade_date").SchemaType(pgDate).Comment("计划执行的交易日"),
		field.Text("outlook").Default("").Comment("情绪预判与要点"),
		field.Float("position_cap").Default(0).SchemaType(numericRatio).Comment("当日总仓位上限，0 为不设"),
		field.JSON("items", []DayPlanItem{}).Optional().Comment("关注清单"),
		field.String("operator").MaxLen(64).Default(""),
		field.Time("created_at").Default(time.Now).SchemaType(pgTimestamptz),
		field.Time("updated_at").Default(time.Now).UpdateDefault(time.Now).SchemaType(pgTimestamptz),
	}
}

func (DayPlan) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("book", "trade_date").Unique(),
	}
}
