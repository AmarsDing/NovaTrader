package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// CorporateAction 是持仓股票的除权除息方案（通达信 xdxr，category=1），每股口径、税前。
// 只收持仓标的；没有行不等于没有除权，只说明没取到。
type CorporateAction struct {
	ent.Schema
}

func (CorporateAction) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "corporate_action"}}
}

func (CorporateAction) Fields() []ent.Field {
	return []ent.Field{
		field.String("symbol").MaxLen(16).NotEmpty(),
		field.String("ex_date").MaxLen(10).NotEmpty().Comment("除权除息日 YYYY-MM-DD"),
		field.Float("cash_per_share").Default(0).SchemaType(numericRatio).Comment("每股现金红利，税前"),
		field.Float("bonus_per_share").Default(0).SchemaType(numericRatio).Comment("每股送转股数"),
		field.Float("rights_per_share").Default(0).SchemaType(numericRatio).Comment("每股可配股数；是否认购由持有人决定"),
		field.Float("rights_price").Default(0).SchemaType(numericPrice),
		field.Float("prev_close").SchemaType(numericPrice).Comment("除权前一交易日不复权收盘价"),
		field.String("source").MaxLen(16).Default(""),
		field.Time("created_at").Default(time.Now).SchemaType(pgTimestamptz),
	}
}

func (CorporateAction) Indexes() []ent.Index {
	return []ent.Index{index.Fields("symbol", "ex_date").Unique(), index.Fields("ex_date")}
}
