package schema

import (
	"time"

	"server/pkg/pgext"

	"entgo.io/ent"
	"entgo.io/ent/dialect"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// EventImpactProfile 事件 9 维冲击画像（综合升级总方案 §3.1.2）。
// 唯一写权限归属 intel 服务。与 intel_cluster 1:1 关联，刻画实锤/威胁（ACT/THREAT）、
// 信源可信等级（T1-T4）、新颖度/预期差、传导机制、四档周期与衰减半衰期、提前计价比例，
// 并持有 pgvector 向量供历史相似事件 Event Study（CAR）召回。
type EventImpactProfile struct {
	ent.Schema
}

func (EventImpactProfile) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "event_impact_profile"}}
}

func (EventImpactProfile) Fields() []ent.Field {
	return []ent.Field{
		field.Int("cluster_id").Unique().Comment("1:1 关联 intel_cluster.id"),
		field.Int("thread_id").Optional().Nillable().Comment("关联 narrative_thread.id"),
		field.String("taxonomy_code").MaxLen(64).Default("").Comment("事件分类码"),
		field.String("act_or_threat").MaxLen(16).Default("").Comment("实锤或威胁：ACT / THREAT"),
		field.String("credibility_tier").MaxLen(8).Default("T3").Comment("信源信誉分层：T1 / T2 / T3 / T4"),
		field.Float("novelty_score").Optional().Nillable().SchemaType(numericRatio).Comment("新颖度得分（100/sqrt(k) 衰减），NULL=未评"),
		field.Float("surprise_score").Optional().Nillable().SchemaType(numericRatio).Comment("预期差得分，NULL=未评"),
		field.JSON("mechanisms", []string{}).Optional().Comment("传导通道列表（cashflow/erp/chokepoint/localization/safe_haven/reflexivity）"),
		field.String("scope").MaxLen(24).Default("").Comment("影响范围分级：stock / subsector / sector / market / global"),
		field.String("horizon_type").MaxLen(24).Default("").Comment("四档周期：PULSE / SWING / CYCLE / STRUCTURAL"),
		field.String("decay_model").MaxLen(24).Default("exponential").Comment("衰减模型：exponential / power_law"),
		field.Float("half_life_hours").Optional().Nillable().SchemaType(numericRatio).Comment("衰减半衰期（小时），NULL=未定"),
		field.Float("initial_magnitude").Optional().Nillable().SchemaType(numericRatio).Comment("初始冲击幅值 M0，NULL=未定"),
		field.Float("pre_event_car").Optional().Nillable().SchemaType(numericRatio).Comment("事件前 [-3d, 0) 累计超额收益（泄密检测），NULL=没取到"),
		field.Float("priced_in_ratio").Optional().Nillable().SchemaType(numericRatio).Comment("市场已计价比例，NULL=没取到"),
		field.String("regime_at_event").MaxLen(32).Default("").Comment("事件发生时的市场双轴状态"),
		field.Other("embedding", pgext.Vector{}).Optional().Nillable().
			SchemaType(map[string]string{dialect.Postgres: "vector(1024)"}).
			Comment("事件语义向量（1024 维），供 pgvector Event Study 相似召回"),
		field.Bool("human_verified").Default(false).Comment("是否经人工复核校准"),
		field.Time("created_at").Default(time.Now).Immutable().SchemaType(pgTimestamptz),
		field.Time("updated_at").Default(time.Now).UpdateDefault(time.Now).SchemaType(pgTimestamptz),
	}
}

func (EventImpactProfile) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("thread_id"),
		index.Fields("taxonomy_code", "created_at"),
		index.Fields("horizon_type", "credibility_tier"),
		index.Fields("embedding").
			Annotations(entsql.IndexType("hnsw"), entsql.OpClass("vector_cosine_ops")),
	}
}
