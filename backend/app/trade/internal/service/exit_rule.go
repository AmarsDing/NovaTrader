package service

import (
	"context"
	"time"

	v1 "server/api/trade/v1"
	"server/app/trade/internal/biz"
)

// 业务深度方案 E-08：卖出条件。

func (s *TradeService) CreateExitRule(ctx context.Context, req *v1.CreateExitRuleRequest) (*v1.ExitRule, error) {
	r, err := s.e.CreateExitRule(ctx, biz.ExitRuleInput{
		Account: req.GetAccount(), Symbol: req.GetSymbol(), Kind: req.GetKind(),
		TrailPct: req.GetTrailPct(), AtTime: req.GetAtTime(), Operator: req.GetOperator(),
		Price: req.GetPrice(), SellRatio: req.GetSellRatio(), OpenMinPct: req.GetOpenMinPct(),
	}, time.Now())
	if err != nil {
		return nil, mapErr(err)
	}
	return exitRuleOf(r), nil
}

func (s *TradeService) ListExitRules(ctx context.Context, req *v1.ListExitRulesRequest) (*v1.ListExitRulesReply, error) {
	rows, err := s.e.ListExitRules(ctx, req.GetAccount())
	if err != nil {
		return nil, mapErr(err)
	}
	out := &v1.ListExitRulesReply{Rules: make([]*v1.ExitRule, 0, len(rows))}
	for _, r := range rows {
		out.Rules = append(out.Rules, exitRuleOf(r))
	}
	return out, nil
}

func (s *TradeService) CancelExitRule(ctx context.Context, req *v1.CancelExitRuleRequest) (*v1.ExitRule, error) {
	r, err := s.e.CancelExitRule(ctx, int(req.GetId()), req.GetOperator())
	if err != nil {
		return nil, mapErr(err)
	}
	return exitRuleOf(r), nil
}

func exitRuleOf(r biz.ExitRule) *v1.ExitRule {
	out := &v1.ExitRule{
		Id: int64(r.ID), Symbol: r.Symbol, Kind: r.Kind, TrailPct: r.TrailPct, AtTime: r.AtTime,
		Price: r.Price, SellRatio: r.SellRatio, OpenMinPct: r.OpenMinPct,
		HighWater: r.HighWater, SealedSeen: r.SealedSeen, Status: r.Status, Reason: r.Reason,
		ClientOrderId: r.ClientOrderID, Operator: r.Operator,
		ValidUntil: r.ValidUntil.In(shanghaiLoc).Format(time.RFC3339),
		CreatedAt:  r.CreatedAt.In(shanghaiLoc).Format(time.RFC3339),
	}
	if r.TriggeredAt != nil {
		out.TriggeredAt = r.TriggeredAt.In(shanghaiLoc).Format(time.RFC3339)
	}
	return out
}
