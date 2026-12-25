package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// CompanyExposure 公司对宏观变量的暴露（对美收入占比、原油成本占比等），把关税、油价这类事件落到个股。
// available_at 是市场最早能看到这个数的时刻（通常为年报公告日），查询一律按它过滤，避免提前用到。
type CompanyExposure struct {
	ent.Schema
}

func (CompanyExposure) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "company_exposure"}}
}

func (CompanyExposure) Fields() []ent.Field {
	return []ent.Field{
		field.String("symbol").MaxLen(16).NotEmpty(),
		field.String("exposure_type").MaxLen(32).NotEmpty().Comment("us_revenue / overseas_revenue / crude_cost / gold_revenue / copper_cost …"),
		field.Float("value").Comment("占收入或成本的比例，小数；反向暴露为负"),
		field.Time("period").SchemaType(pgDate).Comment("报告期"),
		field.String("source").MaxLen(64).NotEmpty().Comment("出处，如 2025 年报"),
		field.Time("available_at").SchemaType(pgTimestamptz),
		field.Time("updated_at").Default(time.Now).UpdateDefault(time.Now).SchemaType(pgTimestamptz),
	}
}

func (CompanyExposure) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("symbol", "exposure_type", "period").Unique(),
		index.Fields("exposure_type", "available_at"),
	}
}
