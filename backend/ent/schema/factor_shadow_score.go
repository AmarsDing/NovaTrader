package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// FactorShadowScore 是影子打分的个股明细，与 factor_shadow_run 同一事务写入，写入后不可改。
type FactorShadowScore struct {
	ent.Schema
}

func (FactorShadowScore) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "factor_shadow_score"}}
}

func (FactorShadowScore) Fields() []ent.Field {
	return []ent.Field{
		field.Int("run_id").Immutable().Comment("factor_shadow_run.id"),
		field.String("symbol").MaxLen(16).NotEmpty().Immutable(),
		field.Float("score").Immutable().SchemaType(numericRatio).Comment("标准化因子的加权平均，越大越好"),
		field.Float("pct").Immutable().SchemaType(numericRatio).Comment("分数在当日有分股票里的位置，0 最低、1 最高"),
		field.Int("bucket").Immutable().Comment("十档，1 为最低一档"),
		field.JSON("contrib", map[string]float64{}).Immutable().Comment("各因子对分数的贡献，相加等于 score；缺失的因子不列"),
	}
}

func (FactorShadowScore) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("run_id", "symbol").Unique(),
		index.Fields("symbol", "run_id"),
	}
}
