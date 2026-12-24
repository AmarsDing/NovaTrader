package biz

import (
	"context"
	"fmt"
	"sort"
	"time"

	"server/pkg/tradecal"
)

// 当日盈亏拆分（业务深度方案 E-05）。读时计算，不落表。
//
// 口径：
//   - 合计 = 权益 − 日初权益。日初权益由 prepareDay 在换日时锁定，未锁定时合计缺失。
//   - 费用 = 今天全部成交的费用（买卖都算）。
//   - 已实现 = 今天卖出按「卖出那一刻的均价成本」算的毛收益，不扣费用，和 Engine 记账的均价法一致。
//     均价成本由当前持仓沿今天的成交倒推回日初，再顺推得到；倒推不出（例如持仓被对账改过）时缺失。
//   - 浮动 = 合计 − 已实现 + 费用，即持仓从日初标价（今仓从成本）到现价的变化。

// DayPnl 是一个账本今天的盈亏拆分。指针为 nil 表示缺失，不是 0。
type DayPnl struct {
	TradeDate        string
	DayStartKnown    bool
	DayStartEquity   float64
	Equity           float64
	Total            *float64
	Realized         *float64
	BaseRealized     *float64 // 剔除当日 T+0 回转后，净减仓隔夜底仓的已实现毛收益
	IntradayT0Spread *float64 // 当日成对 T+0（正 T / 反 T）回转价差毛收益，与底仓成本解耦
	IntradayT0Qty    int      // 当日配对完成的 T+0 回转股数
	Floating         *float64
	Fees             float64
	BuyFills         int
	SellFills        int
	Positions        []DayPnlPosition
}

// DayPnlPosition 是一个标的今天的拆分。
type DayPnlPosition struct {
	Symbol           string
	Quantity         int
	TodayQty         int
	YesterdayQty     int
	SoldToday        int
	AvgCost          float64
	LastPrice        float64
	Realized         *float64
	BaseRealized     *float64
	IntradayT0Spread *float64
	IntradayT0Qty    int
	Fees             float64
}

// DayPnl 读当前持仓、今天的成交与日初权益并做拆分。三样在同一把锁下读，避免中途插进一笔成交。
func (e *Engine) DayPnl(ctx context.Context, account string, now time.Time) (DayPnl, error) {
	book, err := bookOf(account)
	if err != nil {
		return DayPnl{}, fmt.Errorf("%w: 账户只能是 SIM 或 LIVE", ErrInvalid)
	}
	src, ok := e.store.(JournalSource)
	if !ok {
		return DayPnl{}, fmt.Errorf("%w: 当前存储不支持成交查询", ErrInvalid)
	}
	sh := now.In(tradecal.Shanghai())
	dayStart := time.Date(sh.Year(), sh.Month(), sh.Day(), 0, 0, 0, 0, tradecal.Shanghai())
	day := dayStart.Format("2006-01-02")

	e.mu.Lock()
	cash, err := e.cash(ctx, book)
	var positions []Position
	var fills []Fill
	if err == nil {
		positions, err = e.store.ListPositions(ctx, book)
	}
	if err == nil {
		fills, err = src.JournalFills(ctx, book, dayStart, dayStart.Add(24*time.Hour))
	}
	e.mu.Unlock()
	if err != nil {
		return DayPnl{}, err
	}

	out := DayPnl{TradeDate: day}
	out.Equity = cash.Cash
	for _, p := range positions {
		if p.Quantity <= 0 {
			continue
		}
		px := p.LastPrice
		if px <= 0 {
			px = p.AvgCost
		}
		out.Equity += px * float64(p.Quantity)
	}
	out.DayStartKnown = cash.DayStartDate == day && cash.DayStartEquity > 0
	if out.DayStartKnown {
		out.DayStartEquity = cash.DayStartEquity
		total := out.Equity - cash.DayStartEquity
		out.Total = &total
	}
	split := SplitDay(positions, fills)
	out.Positions, out.Fees, out.BuyFills, out.SellFills = split.Positions, split.Fees, split.BuyFills, split.SellFills
	out.IntradayT0Qty = split.IntradayT0Qty
	if split.IntradayT0Qty > 0 {
		t0 := split.IntradayT0Spread
		out.IntradayT0Spread = &t0
	}
	if split.RealizedKnown {
		r := split.Realized
		out.Realized = &r
		br := split.BaseRealized
		out.BaseRealized = &br
		if out.Total != nil {
			f := *out.Total - r + split.Fees
			out.Floating = &f
		}
	}
	return out, nil
}

// DaySplit 是 SplitDay 的结果。
type DaySplit struct {
	Positions        []DayPnlPosition
	Realized         float64
	BaseRealized     float64
	IntradayT0Spread float64
	IntradayT0Qty    int
	RealizedKnown    bool
	Fees             float64
	BuyFills         int
	SellFills        int
}

// SplitDay 用当前持仓和今天按时间正序的成交，算每个标的的今昨仓、今天的已实现毛收益与费用。
// 纯函数，便于单测。
func SplitDay(positions []Position, fills []Fill) DaySplit {
	type acc struct {
		pos      DayPnlPosition
		buyQty   int
		realized float64
		known    bool
		fills    []Fill
	}
	bySym := map[string]*acc{}
	get := func(sym string) *acc {
		a := bySym[sym]
		if a == nil {
			a = &acc{pos: DayPnlPosition{Symbol: sym}, known: true}
			bySym[sym] = a
		}
		return a
	}
	for _, p := range positions {
		a := get(p.Symbol)
		a.pos.Quantity, a.pos.AvgCost, a.pos.LastPrice = p.Quantity, p.AvgCost, p.LastPrice
	}
	out := DaySplit{RealizedKnown: true}
	for _, f := range fills {
		if f.Qty <= 0 {
			continue
		}
		a := get(f.Symbol)
		a.fills = append(a.fills, f)
		a.pos.Fees += f.Fee
		out.Fees += f.Fee
		if f.Side == "buy" {
			a.buyQty += f.Qty
			out.BuyFills++
		} else {
			a.pos.SoldToday += f.Qty
			out.SellFills++
		}
	}
	syms := make([]string, 0, len(bySym))
	for s, a := range bySym {
		if a.pos.Quantity <= 0 && len(a.fills) == 0 {
			continue
		}
		syms = append(syms, s)
	}
	sort.Strings(syms)
	for _, s := range syms {
		a := bySym[s]
		if a.pos.Quantity < 0 {
			a.pos.Quantity = 0
		}
		a.pos.TodayQty = min(a.buyQty, a.pos.Quantity)
		a.pos.YesterdayQty = a.pos.Quantity - a.pos.TodayQty

		// 日内 T+0 回转价差与隔夜底仓成本分离计算（同时支持反 T 先卖后买与正 T 先买后卖）。
		t0Spread, t0Qty, unmatchedSells := pairIntradayT0(a.fills)
		a.pos.IntradayT0Qty = t0Qty
		if t0Qty > 0 {
			sp := t0Spread
			a.pos.IntradayT0Spread = &sp
			out.IntradayT0Spread += t0Spread
			out.IntradayT0Qty += t0Qty
		}

		if a.pos.SoldToday > 0 {
			if r, openAvg, ok := realizedAndOpenAvgOf(a.pos.Quantity, a.pos.AvgCost, a.fills); ok {
				a.pos.Realized = &r
				out.Realized += r
				baseR := 0.0
				for _, u := range unmatchedSells {
					baseR += (u.price - openAvg) * float64(u.qty)
				}
				a.pos.BaseRealized = &baseR
				out.BaseRealized += baseR
			} else {
				out.RealizedKnown = false
			}
		}
		out.Positions = append(out.Positions, a.pos)
	}
	return out
}

type intradayLot struct {
	qty   int
	price float64
}

// pairIntradayT0 对单只标的当日成交按 FIFO 配对日内买卖回转（支持正 T 先买后卖与反 T 先卖后买），
// 返回：日内 T+0 配对价差毛收益、配对股数、以及未在当日买回的净卖出队列（真正减少隔夜底仓的部分）。
func pairIntradayT0(fills []Fill) (spread float64, pairedQty int, unmatchedSells []intradayLot) {
	var buyLots []intradayLot
	var sellLots []intradayLot
	for _, f := range fills {
		if f.Qty <= 0 {
			continue
		}
		rem := f.Qty
		if f.Side == "buy" {
			// 先与当日已先卖出的反 T 腿配对：价差 = 卖价 - 买回价
			for rem > 0 && len(sellLots) > 0 {
				take := min(rem, sellLots[0].qty)
				spread += (sellLots[0].price - f.Price) * float64(take)
				pairedQty += take
				sellLots[0].qty -= take
				rem -= take
				if sellLots[0].qty == 0 {
					sellLots = sellLots[1:]
				}
			}
			if rem > 0 {
				buyLots = append(buyLots, intradayLot{qty: rem, price: f.Price})
			}
		} else {
			// 先与当日已先买入的正 T 腿配对：价差 = 卖价 - 买入价
			for rem > 0 && len(buyLots) > 0 {
				take := min(rem, buyLots[0].qty)
				spread += (f.Price - buyLots[0].price) * float64(take)
				pairedQty += take
				buyLots[0].qty -= take
				rem -= take
				if buyLots[0].qty == 0 {
					buyLots = buyLots[1:]
				}
			}
			if rem > 0 {
				sellLots = append(sellLots, intradayLot{qty: rem, price: f.Price})
			}
		}
	}
	return spread, pairedQty, sellLots
}

// realizedOf 先从收盘后的数量与均价沿成交倒推回日初，再顺推一遍，按卖出时的均价算毛收益。
// 均价法下卖出不改均价，买入按数量加权。倒推出负数量或负成本说明账和成交对不上，返回 false。
func realizedOf(qty int, avg float64, fills []Fill) (float64, bool) {
	r, _, ok := realizedAndOpenAvgOf(qty, avg, fills)
	return r, ok
}

func realizedAndOpenAvgOf(qty int, avg float64, fills []Fill) (realized, openAvg float64, ok bool) {
	// 今天清仓且持仓行的均价不可信（为 0）时，只有倒推途中遇到「买入前数量为 0」才能确定成本。
	known := qty > 0 || avg > 0
	for i := len(fills) - 1; i >= 0; i-- {
		f := fills[i]
		if f.Side != "buy" {
			qty += f.Qty
			continue
		}
		prev := qty - f.Qty
		switch {
		case prev < 0:
			return 0, 0, false
		case prev == 0:
			avg, known = 0, true
		case known:
			avg = (avg*float64(qty) - f.Price*float64(f.Qty)) / float64(prev)
			if avg < 0 {
				return 0, 0, false
			}
		}
		qty = prev
	}
	if qty > 0 && !known {
		return 0, 0, false
	}
	openAvg = avg
	for _, f := range fills {
		if f.Side == "buy" {
			avg = (avg*float64(qty) + f.Price*float64(f.Qty)) / float64(qty+f.Qty)
			qty += f.Qty
			continue
		}
		realized += (f.Price - avg) * float64(f.Qty)
		qty -= f.Qty
	}
	return realized, openAvg, true
}
