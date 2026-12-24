package service

import (
	"context"
	"time"

	v1 "server/api/market/v1"
)

// GetRegRisk 是业务深度方案 N-06：监管风险。
func (s *MarketService) GetRegRisk(ctx context.Context, req *v1.GetRegRiskRequest) (*v1.RegRiskReply, error) {
	sym, err := parseSymbol(req.GetSymbol())
	if err != nil {
		return nil, err
	}
	r, err := s.uc.RegRisk(ctx, sym, time.Now())
	if err != nil {
		return nil, internal(err)
	}
	out := &v1.RegRiskReply{
		Symbol: r.Symbol, Board: r.Board, St: r.ST, Threshold: r.Threshold,
		Dev3: r.Dev3, Dev10: r.Dev10, NextUp: r.NextUp, NextDown: r.NextDown,
		Status: r.Status, Benchmark: r.Benchmark, BenchmarkCode: r.BenchmarkCode,
	}
	for _, d := range r.Days {
		out.Days = append(out.Days, &v1.RegRiskDay{
			TradeDate: fmtDay(d.Day), Pct: d.Pct, BenchPct: d.BenchPct, Dev: d.Dev, Proxy: d.Proxy,
		})
	}
	return out, nil
}
