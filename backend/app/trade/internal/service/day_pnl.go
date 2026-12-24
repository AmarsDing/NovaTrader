package service

import (
	"context"
	"time"

	v1 "server/api/trade/v1"
)

// GetDayPnl 是业务深度方案 E-05：当日盈亏拆分与持仓今昨拆分。
func (s *TradeService) GetDayPnl(ctx context.Context, req *v1.GetDayPnlRequest) (*v1.DayPnlReply, error) {
	res, err := s.e.DayPnl(ctx, req.GetAccount(), time.Now())
	if err != nil {
		return nil, mapErr(err)
	}
	out := &v1.DayPnlReply{
		TradeDate: res.TradeDate, DayStartKnown: res.DayStartKnown, DayStartEquity: res.DayStartEquity,
		Equity: res.Equity, Total: res.Total, Realized: res.Realized, Floating: res.Floating,
		Fees: res.Fees, BuyFills: int32(res.BuyFills), SellFills: int32(res.SellFills),
	}
	for _, p := range res.Positions {
		out.Positions = append(out.Positions, &v1.DayPnlPosition{
			Symbol: p.Symbol, Quantity: int32(p.Quantity), TodayQty: int32(p.TodayQty), YesterdayQty: int32(p.YesterdayQty),
			SoldToday: int32(p.SoldToday), AvgCost: p.AvgCost, LastPrice: p.LastPrice, Realized: p.Realized, Fees: p.Fees,
		})
	}
	return out, nil
}
