package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// CausalGraphEdge 双时态因果传导有向边（综合升级总方案 §3.1.2）。
// 唯一写权限归属 intel 服务。同时记录业务有效区间（valid_from/valid_to）与认知入库时刻（recorded_at），
// 供 PostgreSQL WITH RECURSIVE 1-3 跳衰减扩散查询并严防回测未来函数。
type CausalGraphEdge struct {
	ent.Schema
}

func (CausalGraphEdge) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "causal_graph_edge"}}
}

func (CausalGraphEdge) Fields() []ent.Field {
	return []ent.Field{
		field.Int("src_node_id").Comment("源节点 causal_graph_node.id"),
		field.Int("dst_node_id").Comment("目标节点 causal_graph_node.id"),
		field.String("relation_type").MaxLen(32).NotEmpty().Comment("因果关系类型，如 supply_shock / cost_pass_through / substitute"),
		field.Int8("polarity").Comment("传导极性：+1 利好 / -1 利空"),
		field.Float("weight").SchemaType(numericRatio).Comment("传导强度权重（0-1）"),
		field.Int("lag_days").Optional().Nillable().Comment("传导滞后交易日数，NULL=即时或未知"),
		field.String("source").MaxLen(16).Default("seed").Comment("边来源：seed / llm / human"),
		field.Float("confidence").Optional().Nillable().SchemaType(numericRatio).Comment("传导边置信度（0-1），NULL=未标定"),
		field.Time("valid_from").SchemaType(pgTimestamptz).Comment("双时态：业务生效起始时间"),
		field.Time("valid_to").Optional().Nillable().SchemaType(pgTimestamptz).Comment("双时态：业务失效时间，NULL=当前有效"),
		field.Time("recorded_at").Default(time.Now).SchemaType(pgTimestamptz).Comment("双时态：入库认知时间，回测按此时点截断"),
	}
}

func (CausalGraphEdge) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("src_node_id", "dst_node_id", "relation_type", "valid_from").Unique(),
		index.Fields("src_node_id", "valid_from", "valid_to"),
		index.Fields("dst_node_id", "valid_from", "valid_to"),
		index.Fields("recorded_at"),
	}
}
