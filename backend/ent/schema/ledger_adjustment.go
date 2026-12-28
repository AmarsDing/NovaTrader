package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// LedgerAdjustment 是一次除权除息对交易账本的处理结果，和持仓、资金在同一事务里写入。
// (book, symbol, ex_date) 唯一：重启、重跑都不会重复入账。
type LedgerAdjustment struct {
	ent.Schema
}

func (LedgerAdjustment) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "ledger_adjustment"}}
}

func (LedgerAdjustment) Fields() []ent.Field {
	return []ent.Field{
		field.String("book").MaxLen(16).NotEmpty().Immutable(),
		field.String("symbol").MaxLen(16).NotEmpty().Immutable(),
		field.String("ex_date").MaxLen(10).NotEmpty().Immutable(),
		field.String("status").MaxLen(16).NotEmpty().Immutable().Comment("applied 已入账 / notice 实盘只提示 / manual 含配股需人工核对"),
		field.Int("base_quantity").Immutable().Comment("股权登记日收盘持股"),
		field.Int("share_delta").Default(0).Immutable().Comment("送转股数，不足一股舍去"),
		field.Float("cash_delta").Default(0).SchemaType(numericMoney).Immutable().Comment("现金红利，税前"),
		field.Float("price_factor").Default(1).Immutable().Comment("除权参考价 / 前收盘；计划止损止盈按它折算"),
		field.String("note").MaxLen(400).Default("").Immutable(),
		field.Time("created_at").Default(time.Now).SchemaType(pgTimestamptz).Immutable(),
	}
}

func (LedgerAdjustment) Indexes() []ent.Index {
	return []ent.Index{index.Fields("book", "symbol", "ex_date").Unique(), index.Fields("book", "created_at")}
}
