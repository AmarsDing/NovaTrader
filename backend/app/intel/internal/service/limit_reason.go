package service

import (
	"context"
	"time"

	v1 "server/api/intel/v1"
	"server/app/intel/internal/biz"
)

// 业务深度方案 N-05：涨停原因人工修正。

func (s *IntelService) ListLimitReasons(ctx context.Context, req *v1.ListLimitReasonsRequest) (*v1.ListLimitReasonsReply, error) {
	now := time.Now().In(calendarLoc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, calendarLoc)
	start, err := parseCalendarDay(req.GetStart(), today)
	if err != nil {
		return nil, err
	}
	end, err := parseCalendarDay(req.GetEnd(), start)
	if err != nil {
		return nil, err
	}
	rows, err := s.uc.ListLimitReasons(ctx, start, end)
	if err != nil {
		return nil, mapErr(err)
	}
	out := &v1.ListLimitReasonsReply{Reasons: make([]*v1.LimitReason, 0, len(rows))}
	for _, r := range rows {
		out.Reasons = append(out.Reasons, &v1.LimitReason{
			TradeDate: r.Date.Format("2006-01-02"), Symbol: r.Symbol, Theme: r.Theme, Note: r.Note, Operator: r.Operator,
		})
	}
	return out, nil
}

func (s *IntelService) SaveLimitReason(ctx context.Context, req *v1.SaveLimitReasonRequest) (*v1.SaveLimitReasonReply, error) {
	day, err := parseCalendarDay(req.GetTradeDate(), time.Time{})
	if err != nil {
		return nil, err
	}
	if err := s.uc.SaveLimitReason(ctx, biz.LimitReason{
		Date: day, Symbol: req.GetSymbol(), Theme: req.GetTheme(), Note: req.GetNote(), Operator: req.GetOperator(),
	}); err != nil {
		return nil, mapErr(err)
	}
	return &v1.SaveLimitReasonReply{}, nil
}
