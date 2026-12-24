package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// StockDriverAttribution 单票信号实时归因与 Veto 详情（综合升级总方案 §3.1.2）。
// 唯一写权限归属 strategy 服务。记录快轨评分「∏Veto × M(Strategy,Regime) × Meta-Labeling(TreeSHAP)」
// 的完整归因快照、板块位阶角色及逻辑证伪条件，供前端 NtAttributionWaterfall 展示与盘后归因。
type StockDriverAttribution struct {
	ent.Schema
}

func (StockDriverAttribution) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "stock_driver_attributions"}}
}

func (StockDriverAttribution) Fields() []ent.Field {
	return []ent.Field{
		field.String("symbol").MaxLen(16).NotEmpty().Comment("股票代码，如 600519.SH"),
		field.Time("ts").SchemaType(pgTimestamptz).Comment("信号计算时间戳"),
		field.String("strategy").MaxLen(64).NotEmpty().Comment("触发策略名称"),
		field.String("regime_stage").MaxLen(24).Default("").Comment("计算时刻市场内盘情绪状态"),
		field.Bool("veto_passed").Default(false).Comment("硬排雷一票否决闸门是否通过"),
		field.JSON("veto_reasons", []string{}).Optional().Comment("命中一票否决的原因清单"),
		field.Float("base_prob").Optional().Nillable().SchemaType(numericRatio).Comment("基础先验盈利概率（0-1），NULL=未产出"),
		field.Float("final_prob").Optional().Nillable().SchemaType(numericRatio).Comment("Meta-Labeling 校准后最终盈利概率（0-1），NULL=未产出"),
		field.JSON("shap_drivers", []map[string]any{}).Optional().Comment("TreeSHAP 正负推力因子贡献明细"),
		field.String("role_tag").MaxLen(32).Default("").Comment("板块角色位阶：space_leader / turnover_leader / core / follower"),
		field.Text("invalidation_cond").Default("").Comment("交易逻辑证伪红线条件"),
		field.Time("created_at").Default(time.Now).Immutable().SchemaType(pgTimestamptz),
	}
}

func (StockDriverAttribution) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("symbol", "ts", "strategy").Unique(),
		index.Fields("ts"),
		index.Fields("strategy", "ts"),
	}
}
