package data

import (
	"context"
	"time"

	"server/app/risk/internal/biz"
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
	held := map[string]int{}
	since := map[string]time.Time{}
	for _, f := range fills {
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
