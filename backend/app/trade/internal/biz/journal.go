package biz

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"server/pkg/journal"
	"server/pkg/tradecal"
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

// exBasis 把除权日之前的成交、信号价和 K 线折到最新口径。账本已经加了送转股、减了成本，
// 按原始成交配对会出现「卖出多于买入」和假的腰斩亏损。
type exBasis []LedgerAdjustment

func (b exBasis) factor(symbol string, at time.Time) float64 { return planFactors(b)(symbol, at) }

// fills 只折算到除权日仍未卖出的买入（从最近的买入往回数到登记日持仓数），已在除权前了结的交易保持原样。
func (b exBasis) fills(in []journal.Fill) []journal.Fill {
	out := append([]journal.Fill(nil), in...)
	for _, d := range b {
		if d.Status != AdjustApplied || d.BaseQuantity <= 0 {
			continue
		}
		before := func(f journal.Fill) bool {
			return f.Symbol == d.Symbol && f.Side == "buy" && f.At.In(tradecal.Shanghai()).Format("2006-01-02") < d.ExDate
		}
		left, shares, cash := d.BaseQuantity, d.ShareDelta, d.CashDelta
		var split []journal.Fill
		for i := len(out) - 1; i >= 0; i-- {
			f := out[i]
			if !before(f) || left <= 0 {
				split = append(split, f)
				continue
			}
			held, part := min(f.Qty, left), f
			part.Qty -= held // 一笔买入可能只剩一部分留到除权日
			part.Fee = f.Fee * float64(part.Qty) / float64(f.Qty)
			f.Fee -= part.Fee
			addShares, addCash := shares*held/left, cash*float64(held)/float64(left)
			f.Price = (f.Price*float64(held) - addCash) / float64(held+addShares)
			f.Qty = held + addShares
			left, shares, cash = left-held, shares-addShares, cash-addCash
			split = append(split, f)
			if part.Qty > 0 { // 倒序累积，翻转后先卖掉的部分排在前面，与先进先出一致
				split = append(split, part)
			}
		}
		for i, j := 0, len(split)-1; i < j; i, j = i+1, j-1 {
			split[i], split[j] = split[j], split[i]
		}
		out = split
	}
	return out
}

func (b exBasis) bars(symbol string, in []journal.Bar) []journal.Bar {
	for i := range in {
		k := b.factor(symbol, in[i].At)
		in[i].High, in[i].Low = in[i].High*k, in[i].Low*k
	}
	return in
}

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
	basis := exBasis(e.adjustments(ctx, book))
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
	in = basis.fills(in)
	for id, s := range sigs {
		for _, f := range in { // 信号价随首笔成交所在标的折算
			if f.SignalID == id {
				k := basis.factor(f.Symbol, s.At)
				s.Entry, s.Stop, s.Take = s.Entry*k, s.Stop*k, s.Take*k
				sigs[id] = s
				break
			}
		}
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
			daily[t.Symbol] = basis.bars(t.Symbol, bars)
		}
		var minute []journal.Bar
		if to.Sub(t.OpenAt) <= journalMinuteMaxDays*24*time.Hour {
			minute, err = src.JournalBars(ctx, t.Symbol, "1m", t.OpenAt, to)
			if err != nil {
				return JournalResult{}, err
			}
			minute = basis.bars(t.Symbol, minute)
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
