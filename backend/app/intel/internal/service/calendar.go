package service

import (
	"context"
	"time"

	v1 "server/api/intel/v1"
	"server/app/intel/internal/biz"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

// 业务深度方案 N-07：事件日历。

var calendarLoc = time.FixedZone("Asia/Shanghai", 8*3600)

func parseCalendarDay(s string, def time.Time) (time.Time, error) {
	if s == "" {
		return def, nil
	}
	t, err := time.ParseInLocation("2006-01-02", s, calendarLoc)
	if err != nil {
		return time.Time{}, kerrors.BadRequest("INTEL_INVALID", "日期应为 YYYY-MM-DD")
	}
	return t, nil
}

func (s *IntelService) ListCalendar(ctx context.Context, req *v1.ListCalendarRequest) (*v1.ListCalendarReply, error) {
	now := time.Now().In(calendarLoc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, calendarLoc)
	start, err := parseCalendarDay(req.GetStart(), today)
	if err != nil {
		return nil, err
	}
	end, err := parseCalendarDay(req.GetEnd(), start.AddDate(0, 0, 30))
	if err != nil {
		return nil, err
	}
	rows, err := s.uc.ListCalendar(ctx, start, end, req.GetSymbol())
	if err != nil {
		return nil, mapErr(err)
	}
	out := &v1.ListCalendarReply{Events: make([]*v1.CalendarEvent, 0, len(rows))}
	for _, e := range rows {
		out.Events = append(out.Events, calendarOf(e))
	}
	return out, nil
}

func (s *IntelService) CreateCalendar(ctx context.Context, req *v1.CreateCalendarRequest) (*v1.CalendarEvent, error) {
	day, err := parseCalendarDay(req.GetEventDate(), time.Time{})
	if err != nil {
		return nil, err
	}
	e := biz.CalendarEvent{Date: day, Symbol: req.GetSymbol(), Kind: req.GetKind(), Title: req.GetTitle(), Operator: req.GetOperator()}
	if id := int(req.GetNewsId()); id > 0 {
		e.NewsID = &id
	}
	out, err := s.uc.CreateCalendar(ctx, e)
	if err != nil {
		return nil, mapErr(err)
	}
	return calendarOf(out), nil
}

func (s *IntelService) DeleteCalendar(ctx context.Context, req *v1.DeleteCalendarRequest) (*v1.DeleteCalendarReply, error) {
	if err := s.uc.DeleteCalendar(ctx, int(req.GetId())); err != nil {
		return nil, mapErr(err)
	}
	return &v1.DeleteCalendarReply{}, nil
}

func calendarOf(e biz.CalendarEvent) *v1.CalendarEvent {
	out := &v1.CalendarEvent{
		Id: int64(e.ID), EventDate: e.Date.Format("2006-01-02"), Symbol: e.Symbol, Kind: e.Kind, Title: e.Title,
		Origin: e.Origin, Operator: e.Operator, CreatedAt: e.CreatedAt.In(calendarLoc).Format(time.RFC3339),
	}
	if e.NewsID != nil {
		out.NewsId = int64(*e.NewsID)
	}
	return out
}
