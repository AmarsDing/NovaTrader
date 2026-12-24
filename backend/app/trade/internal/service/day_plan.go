package service

import (
	"context"
	"time"

	v1 "server/api/trade/v1"
	"server/app/trade/internal/biz"
)

// GetDayPlan 读日计划与当日对账（业务深度方案第二期 N-04）。
func (s *TradeService) GetDayPlan(ctx context.Context, req *v1.GetDayPlanRequest) (*v1.DayPlanReply, error) {
	now := time.Now().In(shanghaiLoc)
	day, err := parseJournalDay(req.GetDate(), time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, shanghaiLoc))
	if err != nil {
		return nil, err
	}
	p, found, check, err := s.e.GetDayPlan(ctx, req.GetAccount(), day)
	if err != nil {
		return nil, mapErr(err)
	}
	return dayPlanReply(day, p, found, check), nil
}

// SaveDayPlan 整份覆盖保存日计划。
func (s *TradeService) SaveDayPlan(ctx context.Context, req *v1.SaveDayPlanRequest) (*v1.DayPlanReply, error) {
	now := time.Now().In(shanghaiLoc)
	day, err := parseJournalDay(req.GetDate(), time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, shanghaiLoc))
	if err != nil {
		return nil, err
	}
	in := biz.DayPlan{Day: day, Outlook: req.GetOutlook(), PositionCap: req.GetPositionCap(), Operator: req.GetOperator()}
	for _, it := range req.GetItems() {
		in.Items = append(in.Items, biz.PlanItem{Symbol: it.GetSymbol(), Trigger: it.GetTrigger(), MaxPct: it.GetMaxPct(), Note: it.GetNote()})
	}
	if _, err := s.e.SaveDayPlan(ctx, req.GetAccount(), in); err != nil {
		return nil, mapErr(err)
	}
	p, found, check, err := s.e.GetDayPlan(ctx, req.GetAccount(), day)
	if err != nil {
		return nil, mapErr(err)
	}
	return dayPlanReply(day, p, found, check), nil
}

func dayPlanReply(day time.Time, p biz.DayPlan, found bool, check biz.PlanCheck) *v1.DayPlanReply {
	out := &v1.DayPlanReply{
		Date: day.Format("2006-01-02"), Found: found, Outlook: p.Outlook, PositionCap: p.PositionCap,
		Operator: p.Operator,
		Check:    &v1.DayPlanCheck{Planned: int32(check.Planned), TradedPlanned: int32(check.TradedPlanned), OffPlan: check.OffPlan},
	}
	if !p.UpdatedAt.IsZero() {
		out.UpdatedAt = p.UpdatedAt.Format(time.RFC3339)
	}
	for _, it := range p.Items {
		out.Items = append(out.Items, &v1.DayPlanItem{Symbol: it.Symbol, Trigger: it.Trigger, MaxPct: it.MaxPct, Note: it.Note})
	}
	for _, c := range check.Items {
		out.Check.Items = append(out.Check.Items, &v1.DayPlanItemCheck{Symbol: c.Symbol, Traded: c.Traded, BuyQty: int32(c.BuyQty), BuyAvg: c.BuyAvg, SellQty: int32(c.SellQty)})
	}
	return out
}
