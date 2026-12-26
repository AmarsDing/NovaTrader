package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// FactorShadowRun 是日线合成分的一次影子打分（一天、一个版本一行），用来积累样本外证据，不参与选股和下单。
// 打分部分写入后不可改；ic、low_excess 等结算部分在标签全部兑现后写一次，之后也不再改。
type FactorShadowRun struct {
	ent.Schema
}

func (FactorShadowRun) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "factor_shadow_run"}}
}

func (FactorShadowRun) Fields() []ent.Field {
	return []ent.Field{
		field.Time("trade_date").Immutable().SchemaType(pgDate).Comment("信号日：用到这一天收盘为止的数据"),
		field.String("variant").MaxLen(24).NotEmpty().Immutable().Comment("champion 与已评测方案同口径；challenger_neutral 多一步行业与流通市值中性化"),
		field.String("weight_id").MaxLen(64).NotEmpty().Immutable().Comment("pkg/factor/weights 下的权重表文件名"),
		field.String("weight_hash").MaxLen(64).NotEmpty().Immutable().Comment("权重表内容的 SHA-256；同名文件被改过能看出来"),
		field.Time("scored_at").Immutable().SchemaType(pgTimestamptz).Comment("早于次日开盘，才算样本外"),
		field.Int("universe").Immutable().Comment("进入选股池的股票数"),
		field.Int("scored").Immutable().Comment("有分的股票数"),
		field.JSON("notes", []string{}).Optional().Immutable().Comment("代理输入、缺失因子等口径说明"),

		field.Time("settled_at").Optional().Nillable().SchemaType(pgTimestamptz),
		field.Int("samples").Optional().Nillable().Comment("能成交且有收益的股票数"),
		field.Int("blocked").Optional().Nillable().Comment("次日开盘买不进、或到期后一直卖不出的股票数"),
		field.Float("ic").Optional().Nillable().SchemaType(numericRatio).Comment("RankIC；截面不足时为空"),
		field.Float("pool_ret").Optional().Nillable().SchemaType(numericRatio).Comment("全池等权 5 日收益，扣费前"),
		field.Float("low_ret").Optional().Nillable().SchemaType(numericRatio).Comment("最低一档等权 5 日收益，扣费前"),
		field.Float("high_ret").Optional().Nillable().SchemaType(numericRatio).Comment("最高一档等权 5 日收益，扣费前"),
	}
}

func (FactorShadowRun) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("trade_date", "variant", "weight_id").Unique(),
		index.Fields("variant", "settled_at"),
	}
}
