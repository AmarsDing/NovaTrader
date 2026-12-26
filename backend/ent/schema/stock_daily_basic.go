package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// StockDailyBasic 每日股本、市值与换手的历史截面。stock_basic 只有今天的值，拿它给历史打分或做市值中性化等于偷看未来。
// 只追加：同源同日再取到相同内容不写，内容变了另写一行，读的人按 available_at 取当时能看到的那一行。
// 源头没给的列是 NULL，不是 0。
type StockDailyBasic struct {
	ent.Schema
}

func (StockDailyBasic) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "stock_daily_basic"}}
}

func (StockDailyBasic) Fields() []ent.Field {
	return []ent.Field{
		field.Time("trade_date").Immutable().SchemaType(pgDate),
		field.String("symbol").MaxLen(16).NotEmpty().Immutable().Comment("600519.SH"),
		field.Float("turnover").Optional().Nillable().Immutable().SchemaType(numericRatio).Comment("换手率，小数，按流通股本"),
		field.Float("turnover_free").Optional().Nillable().Immutable().SchemaType(numericRatio).Comment("换手率，小数，按自由流通股本"),
		field.Int64("total_share").Optional().Nillable().Immutable().Comment("总股本，股"),
		field.Int64("float_share").Optional().Nillable().Immutable().Comment("流通股本，股"),
		field.Int64("free_share").Optional().Nillable().Immutable().Comment("自由流通股本，股"),
		field.Float("total_mv").Optional().Nillable().Immutable().SchemaType(numericAmount).Comment("总市值，元"),
		field.Float("circ_mv").Optional().Nillable().Immutable().SchemaType(numericAmount).Comment("流通市值，元"),
		field.Time("available_at").Immutable().SchemaType(pgTimestamptz).Comment("最早能用到这行的时刻"),
		field.Bool("available_inferred").Default(false).Immutable().Comment("true 表示事后补采，available_at 是按当日 17:00 发布推定的，不是实际收到的时刻"),
		field.Time("collected_at").Immutable().SchemaType(pgTimestamptz),
		field.String("source").MaxLen(16).NotEmpty().Immutable(),
	}
}

func (StockDailyBasic) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("trade_date", "symbol", "source", "available_at").Unique(),
		index.Fields("symbol", "trade_date"),
	}
}
