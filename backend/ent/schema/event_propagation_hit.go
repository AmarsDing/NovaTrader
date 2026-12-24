package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// EventPropagationHit 事件 1-3 跳因果扩散落地与历史 CAR 统计（综合升级总方案 §3.1.2）。
// 唯一写权限归属 intel 服务。遵守「没取到 ≠ 0」：历史相似样本不足（hist_sample_n < 3）时
// hist_car_t1/t5/t20 与 hist_win_rate 必须留 NULL，前端显式标注样本不足。
type EventPropagationHit struct {
	ent.Schema
}

func (EventPropagationHit) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "event_propagation_hit"}}
}

func (EventPropagationHit) Fields() []ent.Field {
	return []ent.Field{
		field.Int("profile_id").Comment("关联 event_impact_profile.id"),
		field.Int("target_node_id").Comment("传导落地目标 causal_graph_node.id"),
		field.Int("hop_count").Comment("扩散跳数：1 / 2 / 3"),
		field.Int8("direction").Comment("净传导方向：+1 受益 / -1 受损"),
		field.Float("propagated_score").SchemaType(numericRatio).Comment("经跳数衰减后的扩散冲击得分"),
		field.JSON("causal_path", []map[string]any{}).Optional().Comment("完整因果传导路径节点与边明细"),
		field.Float("hist_car_t1").Optional().Nillable().SchemaType(numericRatio).Comment("历史相似事件 T+1 CAR 中位数，样本不足为 NULL"),
		field.Float("hist_car_t5").Optional().Nillable().SchemaType(numericRatio).Comment("历史相似事件 T+5 CAR 中位数，样本不足为 NULL"),
		field.Float("hist_car_t20").Optional().Nillable().SchemaType(numericRatio).Comment("历史相似事件 T+20 CAR 中位数，样本不足为 NULL"),
		field.Float("hist_win_rate").Optional().Nillable().SchemaType(numericRatio).Comment("历史相似事件胜率（0-1），样本不足为 NULL"),
		field.Int("hist_sample_n").Default(0).Comment("历史相似事件有效样本数"),
		field.Time("created_at").Default(time.Now).Immutable().SchemaType(pgTimestamptz),
	}
}

func (EventPropagationHit) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("profile_id", "target_node_id", "hop_count").Unique(),
		index.Fields("target_node_id", "created_at"),
		index.Fields("profile_id", "propagated_score"),
	}
}
