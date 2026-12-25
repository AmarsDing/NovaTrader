package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// EventImpactForecast 发出时冻结的预测，与 pkg/impact.Forecast 一一对应。只插入不修改；digest 用于核对有没有被改过。
type EventImpactForecast struct {
	ent.Schema
}

func (EventImpactForecast) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "event_impact_forecast"}}
}

func (EventImpactForecast) Fields() []ent.Field {
	return []ent.Field{
		field.String("forecast_id").MaxLen(96).NotEmpty().Unique().Immutable(),
		field.String("event_id").MaxLen(48).NotEmpty().Immutable().Comment("画像编号；外围预测为 overseas:日期"),
		field.String("symbol").MaxLen(64).NotEmpty().Immutable(),
		field.String("type_path").MaxLen(192).NotEmpty().Immutable(),
		field.String("coef_version").MaxLen(32).Default("").Immutable(),
		field.Time("issued_at").SchemaType(pgTimestamptz).Immutable(),
		field.Int("horizon").Immutable(),
		field.Time("due_at").SchemaType(pgTimestamptz).Immutable(),
		field.Int8("side").Default(1).Immutable().Comment("事件方向，对账时决定可成交口径"),
		field.Float("point_bp").Immutable(),
		field.Float("lo80_bp").Immutable().Comment("单次走势的 80% 区间，含个股自身波动"),
		field.Float("hi80_bp").Immutable(),
		field.Float("prob_positive").Immutable(),
		field.String("action").MaxLen(16).Default("notify").Immutable(),
		field.String("grade").MaxLen(2).Default("D").Immutable(),
		field.String("title").MaxLen(256).Default("").Immutable(),
		field.String("digest").MaxLen(64).NotEmpty().Immutable(),
		field.Time("created_at").Default(time.Now).Immutable().SchemaType(pgTimestamptz),
	}
}

func (EventImpactForecast) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("due_at"),
		index.Fields("event_id", "symbol"),
		index.Fields("type_path", "issued_at"),
	}
}

// EventImpactSettlement 预测的到期对账，另存一行，不回写预测。
type EventImpactSettlement struct {
	ent.Schema
}

func (EventImpactSettlement) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "event_impact_settlement"}}
}

func (EventImpactSettlement) Fields() []ent.Field {
	return []ent.Field{
		field.String("forecast_id").MaxLen(96).NotEmpty().Unique().Immutable(),
		field.String("status").MaxLen(16).NotEmpty().Immutable().Comment("ok 已对账；其余为作废原因：limit_up / limit_down / suspended / no_bars / tampered"),
		field.Float("realized_bp").Optional().Nillable().Immutable().Comment("实际超额收益，作废时为 NULL"),
		field.Time("settled_at").SchemaType(pgTimestamptz).Immutable(),
	}
}

func (EventImpactSettlement) Indexes() []ent.Index {
	return []ent.Index{index.Fields("settled_at")}
}
