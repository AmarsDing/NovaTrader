package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// HumanOverrideLog 人机协同干预审计与 Override Alpha 归因日志（综合升级总方案 §3.1.2）。
// 唯一写权限归属 trade 服务。记录每次人工对事件、因果边、交易信号或宏观仓位旋钮的干预，
// 并由后台回填机器原决策影子收益（shadow_pnl）与人工实际收益（actual_pnl），产出 Override Alpha。
// 遵守「没取到 ≠ 0」：尚未到达 T+1/T+5/T+20 评估窗口或无法归因时所有 PnL 字段必须留 NULL。
type HumanOverrideLog struct {
	ent.Schema
}

func (HumanOverrideLog) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "human_override_log"}}
}

func (HumanOverrideLog) Fields() []ent.Field {
	return []ent.Field{
		field.String("target_type").MaxLen(24).NotEmpty().Comment("干预对象类型：event / edge / signal / knob"),
		field.String("target_id").MaxLen(128).NotEmpty().Comment("干预对象标识"),
		field.String("actor").MaxLen(64).NotEmpty().Comment("操作人"),
		field.String("action").MaxLen(32).NotEmpty().Comment("干预动作：approve / halve / veto / calibrate / disable"),
		field.String("reason_code").MaxLen(64).Default("").Comment("结构化归因标签码"),
		field.JSON("before_json", map[string]any{}).Optional().Comment("干预前机器原态快照"),
		field.JSON("after_json", map[string]any{}).Optional().Comment("干预后人工设定快照"),
		field.Float("shadow_pnl_t1").Optional().Nillable().SchemaType(numericRatio).Comment("机器原决策影子收益率 T+1，NULL=未到期"),
		field.Float("shadow_pnl_t5").Optional().Nillable().SchemaType(numericRatio).Comment("机器原决策影子收益率 T+5，NULL=未到期"),
		field.Float("shadow_pnl_t20").Optional().Nillable().SchemaType(numericRatio).Comment("机器原决策影子收益率 T+20，NULL=未到期"),
		field.Float("actual_pnl_t1").Optional().Nillable().SchemaType(numericRatio).Comment("人工干预后实际收益率 T+1，NULL=未到期"),
		field.Float("actual_pnl_t5").Optional().Nillable().SchemaType(numericRatio).Comment("人工干预后实际收益率 T+5，NULL=未到期"),
		field.Float("actual_pnl_t20").Optional().Nillable().SchemaType(numericRatio).Comment("人工干预后实际收益率 T+20，NULL=未到期"),
		field.Float("override_alpha_t5").Optional().Nillable().SchemaType(numericRatio).Comment("T+5 人机干预超额收益（actual_pnl_t5 - shadow_pnl_t5），NULL=未到期"),
		field.JSON("ledger_json", map[string]any{}).Optional().Comment("干预成绩：照机器 / 实际 / 不做 三条线的结算结果，NULL=未结算"),
		field.Time("ledger_settled_at").Optional().Nillable().SchemaType(pgTimestamptz).Comment("三条线结算时刻；结算后不再改写"),
		field.Time("created_at").Default(time.Now).Immutable().SchemaType(pgTimestamptz),
	}
}

func (HumanOverrideLog) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("target_type", "target_id", "created_at"),
		index.Fields("actor", "created_at"),
		index.Fields("reason_code", "created_at"),
	}
}
