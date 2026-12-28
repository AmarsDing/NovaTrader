package data

import (
	"context"
	"time"

	"server/app/risk/internal/biz"
	"server/ent/ledgeradjustment"
	"server/ent/marketdata"
	"server/ent/tradefill"
	"server/pkg/risk"
	"server/pkg/tradecal"
)

// HoldingHistory 读持仓的成交和首笔成交以来的不复权日线。
func (r *Repo) HoldingHistory(ctx context.Context, account risk.AccountType, symbols []string) (map[string]biz.HoldingHistory, error) {
	out := map[string]biz.HoldingHistory{}
	if len(symbols) == 0 {
		return out, nil
	}
	book := "paper"
	if account == risk.LIVE {
		book = "live"
	}
	fills, err := r.client.TradeFill.Query().
		Where(tradefill.BookEQ(book), tradefill.SymbolIn(symbols...)).
		Order(tradefill.ByCreatedAt(), tradefill.ByID()).
		Select(tradefill.FieldSymbol, tradefill.FieldSide, tradefill.FieldQty, tradefill.FieldPrice, tradefill.FieldCreatedAt).
		All(ctx)
	if err != nil {
		return nil, err
	}
	// 账本登记过的送转也要重放，否则除权后卖出的股数会超过买入，持仓锚被误清。
	bonus, err := r.client.LedgerAdjustment.Query().
		Where(ledgeradjustment.Book(book), ledgeradjustment.SymbolIn(symbols...), ledgeradjustment.Status("applied"), ledgeradjustment.ShareDeltaGT(0)).
		Order(ledgeradjustment.ByExDate(), ledgeradjustment.ByID()).All(ctx)
	if err != nil {
		return nil, err
	}
	held := map[string]int{}
	since := map[string]time.Time{}
	next := 0
	credit := func(until time.Time) {
		for ; next < len(bonus); next++ {
			b := bonus[next]
			at, err := time.ParseInLocation("2006-01-02", b.ExDate, tradecal.Shanghai())
			if err != nil {
				continue
			}
			if !until.IsZero() && at.After(until) {
				return
			}
			if held[b.Symbol] <= 0 {
				continue
			}
			held[b.Symbol] += b.ShareDelta
			h := out[b.Symbol]
			h.Fills = append(h.Fills, biz.HoldingFill{At: at, Qty: b.ShareDelta, Bonus: true})
			out[b.Symbol] = h
		}
	}
	for _, f := range fills {
		credit(f.CreatedAt)
		h := out[f.Symbol]
		if held[f.Symbol] <= 0 { // 清仓后重新买入，之前的历史无关
			h.Fills, since[f.Symbol] = nil, f.CreatedAt
		}
		side := risk.Side(f.Side)
		if side == risk.Sell {
			held[f.Symbol] -= f.Qty
		} else {
			held[f.Symbol] += f.Qty
		}
		h.Fills = append(h.Fills, biz.HoldingFill{At: f.CreatedAt, Side: side, Qty: f.Qty, Price: f.Price})
		out[f.Symbol] = h
	}
	credit(time.Time{})
	for sym, at := range since {
		if held[sym] <= 0 {
			delete(out, sym)
			continue
		}
		d := at.In(tradecal.Shanghai())
		bars, err := r.client.MarketData.Query().
			Where(marketdata.SymbolEQ(sym), marketdata.FreqEQ("1d"),
				marketdata.BarTimeGTE(time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, tradecal.Shanghai()))).
			Order(marketdata.ByBarTime()).
			Select(marketdata.FieldBarTime, marketdata.FieldHigh, marketdata.FieldClose, marketdata.FieldPreClose).
			All(ctx)
		if err != nil {
			return nil, err
		}
		h := out[sym]
		for _, b := range bars {
			h.Bars = append(h.Bars, biz.HoldingBar{Day: b.BarTime, High: num(b.High), Close: num(b.Close), PreClose: num(b.PreClose)})
		}
		out[sym] = h
	}
	return out, nil
}

// num 把缺失的价格变成 0；0 在 biz 里表示未知，不参与计算。
func num(v *float64) float64 {
	if v == nil {
		return 0
	}
	return *v
}
