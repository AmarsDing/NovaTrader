package biz

import (
	"context"
	"fmt"
	"strings"
	"time"

	"server/pkg/symbol"
)

// 事件日历（业务深度方案第二期 N-07）：有明确日期的事件，人工登记或从一条情报登记。

// CalendarKinds 是允许的事件类型。
var CalendarKinds = map[string]bool{
	"unlock": true, "earnings": true, "holding_decrease": true, "meeting": true,
	"dividend": true, "policy": true, "other": true,
}

// CalendarEvent 是日历里的一条事件。
type CalendarEvent struct {
	ID        int
	Date      time.Time // 上海日期零点
	Symbol    string
	Kind      string
	Title     string
	Origin    string
	NewsID    *int
	Operator  string
	CreatedAt time.Time
}

// CalendarStore 是事件日历的存储。data 层实现它；不实现时接口返回 ErrInvalid。
type CalendarStore interface {
	ListCalendar(ctx context.Context, from, to time.Time, symbol string, limit int) ([]CalendarEvent, error)
	CreateCalendar(ctx context.Context, e CalendarEvent) (CalendarEvent, error)
	DeleteCalendar(ctx context.Context, id int) error
}

func (u *Usecase) calendarStore() (CalendarStore, error) {
	s, ok := u.repo.(CalendarStore)
	if !ok {
		return nil, fmt.Errorf("%w: 当前存储不支持事件日历", ErrInvalid)
	}
	return s, nil
}

// maxCalendarSpan 是一次查询的最长跨度。
const maxCalendarSpan = 370 * 24 * time.Hour

// ListCalendar 查 [from, to] 内的事件，symbol 非空时只看这只票（含全市场事件）。
func (u *Usecase) ListCalendar(ctx context.Context, from, to time.Time, code string) ([]CalendarEvent, error) {
	store, err := u.calendarStore()
	if err != nil {
		return nil, err
	}
	if to.Before(from) {
		return nil, fmt.Errorf("%w: 结束日期早于开始日期", ErrInvalid)
	}
	if to.Sub(from) > maxCalendarSpan {
		return nil, fmt.Errorf("%w: 一次最多查一年", ErrInvalid)
	}
	if code != "" {
		sym, err := symbol.ParseAShare(code)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		code = sym.Tongdaxin()
	}
	return store.ListCalendar(ctx, from, to, code, 500)
}

// CreateCalendar 登记一条事件。同一只票同一天同类同标题只登记一次。
func (u *Usecase) CreateCalendar(ctx context.Context, e CalendarEvent) (CalendarEvent, error) {
	store, err := u.calendarStore()
	if err != nil {
		return CalendarEvent{}, err
	}
	e.Title = strings.TrimSpace(e.Title)
	if e.Title == "" || len([]rune(e.Title)) > 160 {
		return CalendarEvent{}, fmt.Errorf("%w: 标题不能为空，最多 160 字", ErrInvalid)
	}
	if !CalendarKinds[e.Kind] {
		return CalendarEvent{}, fmt.Errorf("%w: 不认识的事件类型 %q", ErrInvalid, e.Kind)
	}
	if e.Date.IsZero() {
		return CalendarEvent{}, fmt.Errorf("%w: 事件日期必填", ErrInvalid)
	}
	if e.Symbol != "" {
		sym, err := symbol.ParseAShare(e.Symbol)
		if err != nil {
			return CalendarEvent{}, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		e.Symbol = sym.Tongdaxin()
	}
	e.Origin = "manual"
	if e.NewsID != nil && *e.NewsID > 0 {
		e.Origin = "intel"
	} else {
		e.NewsID = nil
	}
	return store.CreateCalendar(ctx, e)
}

// DeleteCalendar 删除一条事件。
func (u *Usecase) DeleteCalendar(ctx context.Context, id int) error {
	store, err := u.calendarStore()
	if err != nil {
		return err
	}
	if id <= 0 {
		return fmt.Errorf("%w: id 必填", ErrInvalid)
	}
	return store.DeleteCalendar(ctx, id)
}
