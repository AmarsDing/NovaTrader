package data

import (
	"context"
	"fmt"
	"time"

	"server/app/intel/internal/biz"
	"server/ent"
	"server/ent/eventcalendar"
)

// 事件日历读写（业务深度方案第二期 N-07），全部走 ent。

var _ biz.CalendarStore = (*repo)(nil)

var calendarLoc = time.FixedZone("Asia/Shanghai", 8*3600)

// calendarDay 把上海日期零点换成 UTC 零点写 date 列（PG 会话时区是 UTC，直接写 +08:00 零点会落到前一天）。
func calendarDay(t time.Time) time.Time {
	l := t.In(calendarLoc)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
}

func fromCalendarDay(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, calendarLoc)
}

func (r *repo) ListCalendar(ctx context.Context, from, to time.Time, symbol string, limit int) ([]biz.CalendarEvent, error) {
	q := r.client.EventCalendar.Query().Where(
		eventcalendar.EventDateGTE(calendarDay(from)), eventcalendar.EventDateLTE(calendarDay(to)),
	)
	if symbol != "" {
		q.Where(eventcalendar.SymbolIn(symbol, ""))
	}
	rows, err := q.Order(ent.Asc(eventcalendar.FieldEventDate), ent.Asc(eventcalendar.FieldID)).Limit(limit).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.CalendarEvent, 0, len(rows))
	for _, row := range rows {
		out = append(out, calendarFrom(row))
	}
	return out, nil
}

func (r *repo) CreateCalendar(ctx context.Context, e biz.CalendarEvent) (biz.CalendarEvent, error) {
	c := r.client.EventCalendar.Create().
		SetEventDate(calendarDay(e.Date)).SetSymbol(e.Symbol).SetKind(e.Kind).
		SetTitle(clip(e.Title, 512)).SetOrigin(e.Origin).SetOperator(clip(e.Operator, 64))
	if e.NewsID != nil {
		c.SetNewsID(*e.NewsID)
	}
	row, err := c.Save(ctx)
	if ent.IsConstraintError(err) {
		return biz.CalendarEvent{}, fmt.Errorf("%w: 这条事件已经登记过", biz.ErrInvalid)
	}
	if err != nil {
		return biz.CalendarEvent{}, err
	}
	return calendarFrom(row), nil
}

func (r *repo) DeleteCalendar(ctx context.Context, id int) error {
	err := r.client.EventCalendar.DeleteOneID(id).Exec(ctx)
	if ent.IsNotFound(err) {
		return fmt.Errorf("%w: 事件 #%d 不存在", biz.ErrNotFound, id)
	}
	return err
}

func calendarFrom(row *ent.EventCalendar) biz.CalendarEvent {
	return biz.CalendarEvent{
		ID: row.ID, Date: fromCalendarDay(row.EventDate), Symbol: row.Symbol, Kind: row.Kind, Title: row.Title,
		Origin: row.Origin, NewsID: row.NewsID, Operator: row.Operator, CreatedAt: row.CreatedAt,
	}
}
