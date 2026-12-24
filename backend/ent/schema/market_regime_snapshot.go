package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// MarketRegimeSnapshot 双轴市场状态机权威快照（综合升级总方案 §3.1.2）。
// 唯一写权限归属 market 服务。融合内盘五态情绪周期（HMM 后验 + 涨停/炸板/溢价/高度/拥挤度）
// 与外盘/系统性冲击 Overlay 轴（GRAI Z-Score、离岸中国、风格剪刀差与跨资产背离告警）。
// 遵守「没取到 ≠ 0」数据纪律：所有可能缺失的读数均允许 NULL。
type MarketRegimeSnapshot struct {
	ent.Schema
}

func (MarketRegimeSnapshot) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "market_regime_snapshot"}}
}

func (MarketRegimeSnapshot) Fields() []ent.Field {
	return []ent.Field{
		field.Time("as_of").SchemaType(pgTimestamptz).Comment("状态快照时间戳"),
		field.String("stage").MaxLen(16).NotEmpty().Comment("内盘情绪 5 态：ice / recover / warm / hot / fade"),
		field.JSON("hmm_probs", map[string]float64{}).Optional().Comment("HMM 五态隐马尔可夫后验概率分布"),
		field.Int("limit_up_cnt").Optional().Nillable().Comment("涨停家数，NULL=没取到"),
		field.Float("broken_rate").Optional().Nillable().SchemaType(numericRatio).Comment("炸板率（0-1），NULL=没取到"),
		field.Float("prev_limit_premium").Optional().Nillable().SchemaType(numericRatio).Comment("昨日涨停今日平均溢价率，NULL=没取到"),
		field.Int("max_streak").Optional().Nillable().Comment("全市场最高连板高度，NULL=没取到"),
		field.Float("turnover_crowd_p90").Optional().Nillable().SchemaType(numericRatio).Comment("成交拥挤度 P90 分位，NULL=没取到"),
		field.String("overlay_state").MaxLen(24).Default("normal").Comment("外盘/系统性冲击 Overlay 轴：normal / risk_off / crisis_shock"),
		field.Float("grai_zscore").Optional().Nillable().SchemaType(numericRatio).Comment("全球风险偏好指数 GRAI Z-Score，NULL=没取到"),
		field.Float("cn_offshore_zscore").Optional().Nillable().SchemaType(numericRatio).Comment("离岸中国资产（CNH/A50/HXC/恒科）Z-Score，NULL=没取到"),
		field.Float("style_scissors").Optional().Nillable().SchemaType(numericRatio).Comment("大小盘风格剪刀差（沪深300 - 中证2000），NULL=没取到"),
		field.JSON("cross_asset_alerts", []map[string]any{}).Optional().Comment("6 大跨资产相关性断裂告警明细"),
		field.Float("suggested_max_pos").Optional().Nillable().SchemaType(numericRatio).Comment("双轴状态机建议总仓位上限（0-1），NULL=未产出"),
		field.Time("created_at").Default(time.Now).Immutable().SchemaType(pgTimestamptz),
	}
}

func (MarketRegimeSnapshot) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("as_of").Unique(),
		index.Fields("stage", "as_of"),
		index.Fields("overlay_state", "as_of"),
	}
}
