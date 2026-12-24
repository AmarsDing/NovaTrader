package biz

import (
	"math"
	"testing"
	"time"
)

func dayFill(sym, side string, qty int, price, fee float64, min int) Fill {
	return Fill{Symbol: sym, Side: side, Qty: qty, Price: price, Fee: fee, CreatedAt: time.Date(2026, 12, 7, 10, min, 0, 0, time.UTC)}
}

func near(t *testing.T, got, want float64, what string) {
	t.Helper()
	if math.Abs(got-want) > 1e-6 {
		t.Fatalf("%s = %v，期望 %v", what, got, want)
	}
}

// 昨仓 1000 股成本 10，今天先买 500 股 @12，再卖 600 股 @13。
// 均价法：买入后均价 (10*1000+12*500)/1500 = 10.6667，卖出毛收益 (13-10.6667)*600 = 1400。
func TestSplitDayRealizedFollowsAverageCost(t *testing.T) {
	avgAfter := (10.0*1000 + 12*500) / 1500
	s := SplitDay(
		[]Position{{Symbol: "A", Quantity: 900, Available: 400, AvgCost: avgAfter, LastPrice: 13}},
		[]Fill{dayFill("A", "buy", 500, 12, 5, 1), dayFill("A", "sell", 600, 13, 8, 2)},
	)
	if !s.RealizedKnown || len(s.Positions) != 1 {
		t.Fatalf("应能回推成本: %+v", s)
	}
	p := s.Positions[0]
	near(t, *p.Realized, (13-avgAfter)*600, "已实现")
	near(t, s.Fees, 13, "费用")
	if p.TodayQty != 500 || p.YesterdayQty != 400 || p.SoldToday != 600 {
		t.Fatalf("今昨拆分不对: %+v", p)
	}
	if s.BuyFills != 1 || s.SellFills != 1 {
		t.Fatalf("成交笔数不对: %+v", s)
	}
}

// 今天清仓：持仓行数量为 0 但均价还在，照样能算。
func TestSplitDayClosedToday(t *testing.T) {
	s := SplitDay(
		[]Position{{Symbol: "B", Quantity: 0, AvgCost: 20, LastPrice: 21}},
		[]Fill{dayFill("B", "sell", 300, 22, 3, 1)},
	)
	near(t, s.Realized, 600, "已实现")
	if s.Positions[0].Quantity != 0 || s.Positions[0].TodayQty != 0 {
		t.Fatalf("清仓标的数量应为 0: %+v", s.Positions[0])
	}
}

// 没有持仓行、只有卖出：成本回推不出，已实现缺失而不是 0。
func TestSplitDayUnknownCost(t *testing.T) {
	s := SplitDay(nil, []Fill{dayFill("C", "sell", 100, 10, 1, 1)})
	if s.RealizedKnown || s.Positions[0].Realized != nil {
		t.Fatalf("成本未知时已实现应缺失: %+v", s)
	}
	near(t, s.Fees, 1, "费用")
}

// 今天先买后全部卖掉不可能（T+1），但对账改过持仓会让倒推出负数，应判缺失。
func TestSplitDayInconsistentLedger(t *testing.T) {
	s := SplitDay(
		[]Position{{Symbol: "D", Quantity: 100, AvgCost: 10, LastPrice: 10}},
		[]Fill{dayFill("D", "buy", 300, 10, 1, 1), dayFill("D", "sell", 100, 11, 1, 2)},
	)
	if s.RealizedKnown {
		t.Fatalf("账与成交对不上时已实现应缺失: %+v", s)
	}
}

// 只有今天买入、没有卖出：已实现为 0 且已知，今仓等于买入量。
func TestSplitDayBuyOnly(t *testing.T) {
	s := SplitDay(
		[]Position{{Symbol: "E", Quantity: 200, AvgCost: 5, LastPrice: 5.2}, {Symbol: "F", Quantity: 100, AvgCost: 3, LastPrice: 3}},
		[]Fill{dayFill("E", "buy", 200, 5, 2, 1)},
	)
	if !s.RealizedKnown || s.Realized != 0 || len(s.Positions) != 2 {
		t.Fatalf("只买入时已实现应为已知的 0: %+v", s)
	}
	if s.Positions[0].Symbol != "E" || s.Positions[0].TodayQty != 200 || s.Positions[1].YesterdayQty != 100 {
		t.Fatalf("今昨拆分不对: %+v", s.Positions)
	}
}
