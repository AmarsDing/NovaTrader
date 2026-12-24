package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// AlertIncident P0/P1/P2 同源告警聚合与反疲劳冷却表（综合升级总方案 §3.1.2）。
// 唯一写权限归属 notify 服务。将盘中个股/板块/市场/跨资产异常按根因归并，
// 记录 BOCPD/CUSUM/综合风险度 R 与冷却截止时刻，并回收用户信噪比反馈。
type AlertIncident struct {
	ent.Schema
}

func (AlertIncident) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "alert_incidents"}}
}

func (AlertIncident) Fields() []ent.Field {
	return []ent.Field{
		field.String("incident_id").MaxLen(64).NotEmpty().Unique().Comment("同源告警事件全局唯一 ID"),
		field.String("severity").MaxLen(8).NotEmpty().Default("P2").Comment("告警级别：P0 / P1 / P2"),
		field.String("root_cause_type").MaxLen(32).NotEmpty().Comment("根因类型：stock / sector_cluster / market_regime / cross_asset"),
		field.String("sector_code").MaxLen(32).Default("").Comment("归属板块编码（sector_cluster 场景必填）"),
		field.JSON("affected_symbols", []string{}).Optional().Comment("受影响标的列表"),
		field.Float("bocpd_prob").Optional().Nillable().SchemaType(numericRatio).Comment("BOCPD 在线变点检测概率（0-1），NULL=未计算"),
		field.Float("cusum_z").Optional().Nillable().SchemaType(numericRatio).Comment("CUSUM 累积和偏移 Z 分数，NULL=未计算"),
		field.Float("composite_r").Optional().Nillable().SchemaType(numericRatio).Comment("综合风险冲击度 R，NULL=未计算"),
		field.Time("cooldown_until").Optional().Nillable().SchemaType(pgTimestamptz).Comment("反疲劳冷却截止时刻"),
		field.String("user_feedback").MaxLen(32).Default("").Comment("用户信噪比反馈：useful / noise / snoozed"),
		field.Time("created_at").Default(time.Now).Immutable().SchemaType(pgTimestamptz),
		field.Time("updated_at").Default(time.Now).UpdateDefault(time.Now).SchemaType(pgTimestamptz),
	}
}

func (AlertIncident) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("severity", "created_at"),
		index.Fields("root_cause_type", "sector_code", "cooldown_until"),
	}
}
