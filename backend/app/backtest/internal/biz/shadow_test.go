package biz

import (
	"context"
	"io"
	"testing"
	"time"

	"server/pkg/backtest"

	"github.com/go-kratos/kratos/v2/log"
)

type shadowBarsRepo struct {
	Repo
	bars []backtest.DayBar
}

func (r *shadowBarsRepo) DayBars(_ context.Context, _ string, from, to time.Time) (out []backtest.DayBar, _ error) {
	for _, b := range r.bars {
		if !b.Day.Before(from) && !b.Day.After(to) {
			out = append(out, b)
		}
	}
	return out, nil
}

// 研判当日开盘 10 买入，当日收 11，次日收 10.5。T+1 下只能拿到次日的 +5%，不是当日的 +10%。
func TestShadowT1UsesNextDayClose(t *testing.T) {
	var days []time.Time
	for _, s := range []string{"2026-03-02", "2026-03-03", "2026-03-04", "2026-03-05", "2026-03-06"} {
		d, _ := backtest.ParseDay(s)
		days = append(days, d)
	}
	closes := []float64{11, 10.5, 10.2, 10.1, 9}
	repo := &shadowBarsRepo{}
	for i, d := range days {
		repo.bars = append(repo.bars, backtest.DayBar{Day: d, Open: 10, High: 11, Low: 9, Close: closes[i], Adj: 1})
	}
	uc := NewUsecase(repo, &backtest.Memory{Days: days}, nil, Settings{}, nil, log.NewStdLogger(io.Discard))
	ctx := context.Background()
	fill := func(s Shadow, upto int) Shadow {
		if _, err := uc.fillShadow(ctx, &s, days[upto]); err != nil {
			t.Fatal(err)
		}
		return s
	}
	fresh := Shadow{Symbol: "600519.SH", DecidedAt: days[0].Add(8 * time.Hour), Status: "pending"}

	if s := fill(fresh, 0); s.RetT1 != nil || s.Status != "pending" || s.RefPrice == nil {
		t.Fatalf("买入当日不应有 ret_t1: %+v", s)
	}
	if s := fill(fresh, 1); s.RetT1 == nil || *s.RetT1 != 0.05 || s.RetBasis != ShadowRetBasis || s.Status != "partial" {
		t.Fatalf("ret_t1 = %+v", s)
	}
	if s := fill(fresh, 4); *s.RetT1 != 0.05 || *s.RetT3 != 0.02 || *s.RetT5 != -0.1 || s.Status != "done" {
		t.Fatalf("done = %+v", s)
	}

	// 旧口径的已完成行：重算成次日收盘，其余两档不变
	old, t3, t5, px := 0.10, 0.02, -0.1, 10.0
	legacy := fresh
	legacy.RetT1, legacy.RetT3, legacy.RetT5, legacy.RefPrice, legacy.RefDate, legacy.Status = &old, &t3, &t5, &px, &days[0], "done"
	if s := fill(legacy, 4); *s.RetT1 != 0.05 || *s.RetT3 != t3 || *s.RetT5 != t5 || s.RetBasis != ShadowRetBasis || s.Status != "done" {
		t.Fatalf("legacy = %+v", s)
	}

	// 次日停牌：顺延到复牌当天，不能退回买入当日的收盘
	repo.bars = append(repo.bars[:1:1], repo.bars[2:]...)
	if s := fill(fresh, 1); s.RetT1 != nil {
		t.Fatalf("停牌日给出了 ret_t1: %+v", s)
	}
	if s := fill(fresh, 2); s.RetT1 == nil || *s.RetT1 != 0.02 {
		t.Fatalf("suspended = %+v", s)
	}
}
