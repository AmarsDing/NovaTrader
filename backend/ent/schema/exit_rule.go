package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// ExitRule 是持仓的卖出条件（业务深度方案第二期 E-08）：移动止损、炸板即卖、定时卖出，
// 以及固定止损、分批止盈、开盘不及预期卖（第二期补齐）。
// 只用于模拟盘。trade 在每根模拟盘分钟线到达时求值，触发后按普通卖单下单，照样过风控。
// 一条规则只触发一次；状态 active → triggered / failed / cancelled / expired。
type ExitRule struct {
	ent.Schema
}

func (ExitRule) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "exit_rule"}}
}

func (ExitRule) Fields() []ent.Field {
	return []ent.Field{
		field.String("book").MaxLen(16).Default("paper").Comment("只允许 paper"),
		field.String("symbol").MaxLen(16).NotEmpty(),
		field.String("kind").MaxLen(16).NotEmpty().Comment("trailing_stop / limit_break / time_exit / stop_loss / take_profit / open_weak"),
		field.Float("trail_pct").Default(0).Comment("移动止损回撤比例，0.05 表示从最高价回落 5%"),
		field.String("at_time").MaxLen(5).Default("").Comment("定时卖出的时刻 HH:MM（上海时间）"),
		field.Float("price").Default(0).Comment("固定止损价或止盈价"),
		field.Float("sell_ratio").Default(1).Comment("触发时卖出可卖数量的比例，分批止盈用，1 为全部"),
		field.Float("open_min_pct").Default(0).Comment("开盘不及预期：开盘涨幅低于这个百分点就卖，2 表示 +2%"),
		field.Float("high_water").Optional().Nillable().Comment("移动止损记下的最高收盘价"),
		field.Bool("sealed_seen").Default(false).Comment("炸板即卖：今天是否见过封住涨停"),
		field.String("status").MaxLen(16).Default("active"),
		field.String("reason").MaxLen(1024).Default("").Comment("触发、失败或撤销的说明；按字符最多 300"),
		field.String("client_order_id").MaxLen(64).Default("").Comment("触发后下的卖单"),
		field.String("operator").MaxLen(64).Default(""),
		field.Time("valid_until").SchemaType(pgTimestamptz),
		field.Time("triggered_at").Optional().Nillable().SchemaType(pgTimestamptz),
		field.Time("created_at").Default(time.Now).SchemaType(pgTimestamptz),
		field.Time("updated_at").Default(time.Now).UpdateDefault(time.Now).SchemaType(pgTimestamptz),
	}
}

func (ExitRule) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("book", "status", "symbol"),
		index.Fields("book", "created_at"),
	}
}
