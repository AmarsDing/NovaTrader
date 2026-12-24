package biz

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"server/pkg/journal"
)

// JournalSource 是交易日志要读的数据（成交、信号要点、K 线）。data.Repo 实现它；
// 内存 Store 不实现时 Journal 返回 ErrInvalid，不伪造空日志。
type JournalSource interface {
	JournalFills(ctx context.Context, book string, from, to time.Time) ([]Fill, error)
	JournalSignals(ctx context.Context, ids []int) (map[string]journal.Signal, error)
	JournalBars(ctx context.Context, symbol, freq string, from, to time.Time) ([]journal.Bar, error)
}

// JournalResult 是交易日志的结果。
type JournalResult struct {
	Start, End time.Time
	Trips      []journal.Trip
	Groups     []journal.Group
	Execution  journal.Execution
}

// 分钟线只给持有不超过 5 个自然日的交易取，再长用日线近似，避免一次读出几万根分钟线。
const journalMinuteMaxDays = 5

// Journal 把 [start, end] 内开仓或平仓的交易配对出来并算复盘指标。
// 为了让窗口开始前已开仓、窗口内平仓的交易也能配对，成交向前多取 30 天。
func (e *Engine) Journal(ctx context.Context, account string, start, end time.Time, now time.Time) (JournalResult, error) {
	book, err := bookOf(account)
	if err != nil {
		return JournalResult{}, fmt.Errorf("%w: 账户只能是 SIM 或 LIVE", ErrInvalid)
	}
	src, ok := e.store.(JournalSource)
	if !ok {
		return JournalResult{}, fmt.Errorf("%w: 当前存储不支持交易日志", ErrInvalid)
	}
	if end.Before(start) {
		return JournalResult{}, fmt.Errorf("%w: 结束日期早于开始日期", ErrInvalid)
	}
	fills, err := src.JournalFills(ctx, book, start.AddDate(0, 0, -30), end.Add(24*time.Hour))
	if err != nil {
		return JournalResult{}, err
	}
	in := make([]journal.Fill, 0, len(fills))
	idSet := map[int]bool{}
	for _, f := range fills {
		in = append(in, journal.Fill{Symbol: f.Symbol, Side: f.Side, Qty: f.Qty, Price: f.Price, Fee: f.Fee, SignalID: f.SignalID, At: f.CreatedAt})
		if id, err := strconv.Atoi(f.SignalID); err == nil && id > 0 {
			idSet[id] = true
		}
	}
	ids := make([]int, 0, len(idSet))
	for id := range idSet {
		ids = append(ids, id)
	}
	sigs, err := src.JournalSignals(ctx, ids)
	if err != nil {
		return JournalResult{}, err
	}
	all := journal.BuildTrips(in, sigs)
	endDay := end.Add(24 * time.Hour)
	trips := make([]journal.Trip, 0, len(all))
	for _, t := range all {
		inWindow := (!t.OpenAt.Before(start) && t.OpenAt.Before(endDay)) ||
			(t.Status == "closed" && !t.CloseAt.Before(start) && t.CloseAt.Before(endDay)) ||
			t.Status == "open"
		if inWindow {
			trips = append(trips, t)
		}
	}
	// 日线按标的一次取全窗口；分钟线按交易取
	daily := map[string][]journal.Bar{}
	for i := range trips {
		t := &trips[i]
		to := t.CloseAt
		if t.Status == "open" || to.IsZero() {
			to = now
		}
		if _, ok := daily[t.Symbol]; !ok {
			bars, err := src.JournalBars(ctx, t.Symbol, "1d", start.AddDate(0, 0, -30), now.Add(24*time.Hour))
			if err != nil {
				return JournalResult{}, err
			}
			daily[t.Symbol] = bars
		}
		var minute []journal.Bar
		if to.Sub(t.OpenAt) <= journalMinuteMaxDays*24*time.Hour {
			minute, err = src.JournalBars(ctx, t.Symbol, "1m", t.OpenAt, to)
			if err != nil {
				return JournalResult{}, err
			}
		}
		journal.ApplyBars(t, minute, daily[t.Symbol], now)
	}
	if err := e.attachTradeTags(ctx, book, trips); err != nil {
		return JournalResult{}, err
	}
	return JournalResult{
		Start: start, End: end, Trips: trips,
		Groups:    journal.Summarize(trips),
		Execution: journal.SummarizeExecution(trips),
	}, nil
}
