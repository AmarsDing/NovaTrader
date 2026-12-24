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

// CausalGraphNode 双时态因果图谱节点（综合升级总方案 §3.1.2）。
// 唯一写权限归属 intel 服务。涵盖宏观、地缘咽喉、政策、大宗商品、申万行业、风格与个股节点，
// 支持 PostgreSQL 递归 CTE 1-3 跳因果传导及双时态有效区间防未来函数。
type CausalGraphNode struct {
	ent.Schema
}

func (CausalGraphNode) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "causal_graph_node"}}
}

func (CausalGraphNode) Fields() []ent.Field {
	return []ent.Field{
		field.String("node_key").MaxLen(128).NotEmpty().Unique().Comment("图谱节点全局唯一键"),
		field.String("node_type").MaxLen(24).NotEmpty().Comment("节点类型：macro/geo/chokepoint/policy/commodity/sector/style/stock"),
		field.String("name").MaxLen(128).NotEmpty().Comment("节点标准名称"),
		field.JSON("aliases", []string{}).Optional().Comment("节点别名与同义词表"),
		field.Other("embedding", pgext.Vector{}).Optional().Nillable().
			SchemaType(map[string]string{dialect.Postgres: "vector(1024)"}).
			Comment("节点语义向量（1024 维）"),
		field.Time("valid_from").SchemaType(pgTimestamptz).Comment("双时态：业务生效起始时间"),
		field.Time("valid_to").Optional().Nillable().SchemaType(pgTimestamptz).Comment("双时态：业务失效时间，NULL=当前有效"),
		field.Time("created_at").Default(time.Now).Immutable().SchemaType(pgTimestamptz),
		field.Time("updated_at").Default(time.Now).UpdateDefault(time.Now).SchemaType(pgTimestamptz),
	}
}

func (CausalGraphNode) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("node_type", "valid_from"),
		index.Fields("name"),
		index.Fields("embedding").
			Annotations(entsql.IndexType("hnsw"), entsql.OpClass("vector_cosine_ops")),
	}
}
