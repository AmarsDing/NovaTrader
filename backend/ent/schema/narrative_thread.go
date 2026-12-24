package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// NarrativeThread 叙事线程追踪表（综合升级总方案 §3.1.2）。
// 唯一写权限归属 intel 服务。将连续演化的关联事件串成生命周期叙事线程，
// 并以贝叶斯后验概率平滑更新落地信念，防止单条噪音引发观点剧烈摇摆。
type NarrativeThread struct {
	ent.Schema
}

func (NarrativeThread) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "narrative_thread"}}
}

func (NarrativeThread) Fields() []ent.Field {
	return []ent.Field{
		field.String("thread_key").MaxLen(128).NotEmpty().Unique().Comment("叙事线程全局唯一键"),
		field.String("title").MaxLen(256).NotEmpty().Comment("叙事主题标题"),
		field.String("taxonomy_code").MaxLen(64).Default("").Comment("7 大主类 × 36 子类事件分类码"),
		field.String("lifecycle_stage").MaxLen(24).Default("emerging").Comment("生命周期：emerging / accelerating / consensus / crowded / fading"),
		field.Float("viral_velocity").Optional().Nillable().SchemaType(numericRatio).Comment("叙事传播加速度，NULL=样本不足"),
		field.Float("posterior_prob").Optional().Nillable().SchemaType(numericRatio).Comment("贝叶斯信念更新后验概率（0-1），NULL=未估计"),
		field.Time("active_until").Optional().Nillable().SchemaType(pgTimestamptz).Comment("叙事预计活跃截止时刻"),
		field.Time("created_at").Default(time.Now).Immutable().SchemaType(pgTimestamptz),
		field.Time("updated_at").Default(time.Now).UpdateDefault(time.Now).SchemaType(pgTimestamptz),
	}
}

func (NarrativeThread) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("taxonomy_code", "lifecycle_stage"),
		index.Fields("active_until"),
	}
}
