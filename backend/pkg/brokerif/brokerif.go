// Package brokerif 是模拟撮合、东方财富文件单与 MiniQMT 等多券商通道共用的下单接口。
package brokerif

import "context"

type Side string

const (
	Buy  Side = "buy"
	Sell Side = "sell"
)

// PriceType 是委托报价类型；空值等价于 PriceLimit（向后兼容）。
type PriceType string

const (
	PriceLimit       PriceType = "limit"        // 限价单
	PriceOpponent    PriceType = "opponent"     // 对手方最优价（超短线扫单常用）
	PriceBest5Cancel PriceType = "best5_cancel" // 最优五档即时成交剩余撤销
	PriceMarket      PriceType = "market"       // 市价委托（由适配器按交易所规则映射）
)

type Order struct {
	ClientID  string
	Symbol    string
	Side      Side
	Price     float64
	Volume    int
	PriceType PriceType // 缺省为限价单
}

type Position struct {
	Symbol    string
	Quantity  int
	Available int
	AvgCost   float64
}

// Adapter 提交委托、撤单和读取持仓。模拟盘与文件单各自实现。
type Adapter interface {
	Submit(ctx context.Context, order Order) (string, error)
	Cancel(ctx context.Context, clientID string) error
	Positions(ctx context.Context) ([]Position, error)
}
