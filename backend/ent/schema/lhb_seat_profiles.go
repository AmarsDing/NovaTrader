package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// LhbSeatProfile 龙虎榜四维席位画像（综合升级总方案 §3.1.2）。
// 唯一写权限归属 market 服务。汇总各营业部/席位的资金属性标签（机构/游资/量化/拉萨）
// 与滚动 T+1 胜率及溢价率，供策略 Veto 闸门与超短线上下文使用。
// 遵守「没取到 ≠ 0」：样本不足时 win_rate_t1 / avg_premium_t1 留 NULL。
type LhbSeatProfile struct {
	ent.Schema
}

func (LhbSeatProfile) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "lhb_seat_profiles"}}
}

func (LhbSeatProfile) Fields() []ent.Field {
	return []ent.Field{
		field.String("seat_name").MaxLen(128).NotEmpty().Unique().Comment("营业部/席位标准全称"),
		field.String("seat_tag").MaxLen(32).Default("").Comment("四维席位标签：institution / hot_money / quant / lasa"),
		field.Float("win_rate_t1").Optional().Nillable().SchemaType(numericRatio).Comment("T+1 胜率（0-1），NULL=样本不足"),
		field.Float("avg_premium_t1").Optional().Nillable().SchemaType(numericRatio).Comment("T+1 平均溢价率，NULL=样本不足"),
		field.Int("sample_cnt").Default(0).Comment("有效统计样本数"),
		field.Time("updated_at").Default(time.Now).UpdateDefault(time.Now).SchemaType(pgTimestamptz),
	}
}

func (LhbSeatProfile) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("seat_tag"),
		index.Fields("updated_at"),
	}
}
