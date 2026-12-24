package biz

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/go-kratos/kratos/v2/log"
)

type calRepo struct {
	*memRepo
	rows []CalendarEvent
}

func (r *calRepo) ListCalendar(_ context.Context, from, to time.Time, symbol string, _ int) ([]CalendarEvent, error) {
	var out []CalendarEvent
	for _, e := range r.rows {
		if !e.Date.Before(from) && !e.Date.After(to) && (symbol == "" || e.Symbol == symbol || e.Symbol == "") {
			out = append(out, e)
		}
	}
	return out, nil
}

func (r *calRepo) CreateCalendar(_ context.Context, e CalendarEvent) (CalendarEvent, error) {
	e.ID = len(r.rows) + 1
	r.rows = append(r.rows, e)
	return e, nil
}

func (r *calRepo) DeleteCalendar(context.Context, int) error { return nil }

// 业务深度方案 N-07：事件日历的校验与归一。
func TestCalendarCreateAndList(t *testing.T) {
	repo := &calRepo{memRepo: newMemRepo()}
	u := NewUsecase(repo, nil, nil, log.DefaultLogger)
	ctx := context.Background()
	day := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	bad := []CalendarEvent{
		{Date: day, Kind: "unlock", Title: "  "},
		{Date: day, Kind: "gossip", Title: "传闻"},
		{Kind: "unlock", Title: "解禁"},
		{Date: day, Kind: "unlock", Title: "解禁", Symbol: "not-a-code"},
	}
	for i, e := range bad {
		if _, err := u.CreateCalendar(ctx, e); !errors.Is(err, ErrInvalid) {
			t.Fatalf("第 %d 个非法事件应返回 ErrInvalid，得到 %v", i, err)
		}
	}
	zero := 0
	e, err := u.CreateCalendar(ctx, CalendarEvent{Date: day, Kind: "unlock", Title: " 限售股解禁 ", Symbol: "600519", NewsID: &zero})
	if err != nil || e.Symbol != "600519.SH" || e.Title != "限售股解禁" || e.Origin != "manual" || e.NewsID != nil {
		t.Fatalf("人工登记应归一代码与标题: %+v %v", e, err)
	}
	id := 42
	e, _ = u.CreateCalendar(ctx, CalendarEvent{Date: day, Kind: "earnings", Title: "年报披露", NewsID: &id})
	if e.Origin != "intel" {
		t.Fatalf("带情报编号的登记来源应为 intel: %+v", e)
	}
	rows, err := u.ListCalendar(ctx, day.AddDate(0, 0, -1), day.AddDate(0, 0, 1), "600519.SH")
	if err != nil || len(rows) != 2 {
		t.Fatalf("按票查应含这只票和全市场事件: %d %v", len(rows), err)
	}
	if _, err := u.ListCalendar(ctx, day, day.AddDate(2, 0, 0), ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("超过一年应拒绝，得到 %v", err)
	}
}
