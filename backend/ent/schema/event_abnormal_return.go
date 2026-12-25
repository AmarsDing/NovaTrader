package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// EventAbnormalReturn 事件研究明细：每个「事件 × 标的 × 窗口」一行，由 intel 收盘后任务写入。
// 收益为小数；算不出时留 NULL 并在状态列写原因，不写 0。重算覆盖同一行。
type EventAbnormalReturn struct {
	ent.Schema
}

func (EventAbnormalReturn) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "event_abnormal_return"}}
}

func (EventAbnormalReturn) Fields() []ent.Field {
	return []ent.Field{
		field.Int("profile_id").Comment("event_impact_profile.id"),
		field.String("symbol").MaxLen(64).NotEmpty().Comment("个股代码；行业事件为图谱节点键，如 sw2:semiconductor"),
		field.Int("horizon").Comment("窗口长度，交易日，含事件当日"),
		field.String("taxonomy_code").MaxLen(64).Default(""),
		field.String("event_type").MaxLen(32).Default(""),
		field.Int8("direction").Comment("事件对该标的的预期方向：+1 / -1"),
		field.Time("available_at").SchemaType(pgTimestamptz).Comment("市场最早能知道的时刻"),
		field.Time("day0").SchemaType(pgDate).Comment("价格第一次能反应的交易日"),
		field.Time("entry_date").Optional().Nillable().SchemaType(pgDate).Comment("可成交口径的买入日"),
		field.Float("car_event").Optional().Nillable().Comment("含跳空的累计超额收益，用于解释"),
		field.Float("car_tradable").Optional().Nillable().Comment("可成交口径，用于决策；未扣成本"),
		field.String("event_status").MaxLen(16).Default(""),
		field.String("tradable_status").MaxLen(16).Default(""),
		field.String("benchmark").MaxLen(24).Default(""),
		field.Bool("degraded").Default(false).Comment("估计窗不足，beta 按 1 计"),
		field.Float("beta").Default(0),
		field.Float("sigma").Default(0).Comment("日特质波动，小数"),
		field.Int("est_days").Default(0),
		field.Time("computed_at").Default(time.Now).UpdateDefault(time.Now).SchemaType(pgTimestamptz),
	}
}

func (EventAbnormalReturn) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("profile_id", "symbol", "horizon").Unique(),
		index.Fields("taxonomy_code", "day0"),
	}
}
