package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// EventImpactCoef 影响系数的历史版本，与 pkg/impact.Coef 一一对应。每次重估写新版本，旧版本保留以便追溯预测依据。
type EventImpactCoef struct {
	ent.Schema
}

func (EventImpactCoef) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "event_impact_coef"}}
}

func (EventImpactCoef) Fields() []ent.Field {
	return []ent.Field{
		field.String("version").MaxLen(32).NotEmpty().Comment("local-YYYYMMDD，日期为数据截止日的次日零点"),
		field.String("category").MaxLen(16).NotEmpty().Comment("事件大类；外围模型为 OVERSEAS"),
		field.String("path").MaxLen(192).NotEmpty().Comment("类型路径，用 | 连接"),
		field.Int("horizon").Comment("窗口，交易日"),
		field.String("kind").MaxLen(8).NotEmpty().Comment("explain 含跳空 / act 可成交 / beta 外围敏感度"),
		field.Int("n_events").Default(0),
		field.Int("n_dates").Default(0),
		field.Float("n_eff").Default(0),
		field.Float("theta_raw").Default(0).Comment("本组估计，小数"),
		field.Float("raw_se").Default(0),
		field.Float("theta_post").Default(0).Comment("收缩后，小数"),
		field.Float("se_post").Default(0),
		field.Float("shrink_w").Default(0),
		field.Float("event_sd").Default(0),
		field.Float("up_ratio").Default(0),
		field.Float("median").Default(0),
		field.Float("p_value").Default(1),
		field.Bool("discovered").Default(false).Comment("通过多重检验"),
		field.String("grade").MaxLen(2).Default("D"),
		field.Float("half_life").Optional().Nillable().Comment("半衰期，交易日；NULL=拟合不出"),
		field.Float("half_life_lo").Optional().Nillable(),
		field.Float("half_life_hi").Optional().Nillable(),
		field.Time("train_to").SchemaType(pgTimestamptz).Comment("训练数据截止时刻（不含）"),
		field.Time("created_at").Default(time.Now).SchemaType(pgTimestamptz),
	}
}

func (EventImpactCoef) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("version", "category", "path", "horizon", "kind").Unique(),
		index.Fields("category", "train_to"),
	}
}
