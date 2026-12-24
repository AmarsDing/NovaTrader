package biz

import (
	"context"
	"testing"
	"time"

	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

// signals_verify_test.go：M13-T08 source=signal 信号级对账。partial（缺行情）路径必测。
// 交易日历取 2026-09 普通周：checkDay=2026-09-11(周五)，D1=09-10、D3=09-08、D5=09-04。

var signalCheckDay = time.Date(2026, 9, 11, 0, 0, 0, 0, tradecal.Shanghai())

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, tradecal.Shanghai()) }

func bar(d time.Time, lo, hi, close float64) Bar {
	return Bar{Time: d, Open: close, High: hi, Low: lo, Close: close, Volume: 1e6, Amount: 1e7, AdjFactor: 1}
}

func newSignalEnv(signals []SignalRow, bars []Bar) (*Usecase, *fakeReviews) {
	rv := &fakeReviews{signals: signals}
	mk := &fakeMarket{bars: bars}
	uc := NewUsecase(NewSettings(nil), nil, mk, nil, nil, rv, stubLlmCalls{}, nil, nil, nil, log.DefaultLogger)
	return uc, rv
}

func TestVerifySignalsHappyAndStopFirst(t *testing.T) {
	d1 := day(2026, 9, 10)
	signals := []SignalRow{
		// 止盈先触发：low≥stop、high≥tp、触及入场带 → Hit=true，pct=+5
		{ID: 1, StockCode: "600519.SH", StockName: "贵州茅台", Strategy: "first_board", TradeDate: &d1,
			EntryPrice: 10, StopLoss: 9.5, TakeProfit: 10.6, Status: "done"},
		// 同根 bar 止损止盈双触发 → 按止损优先，Hit=false，pct 仍计
		{ID: 2, StockCode: "600519.SH", StockName: "贵州茅台", Strategy: "first_board", TradeDate: &d1,
			EntryPrice: 10, StopLoss: 9.9, TakeProfit: 10.6, Status: "closed"},
	}
	bars := []Bar{bar(d1, 9.95, 10.20, 10.10), bar(day(2026, 9, 11), 9.85, 10.70, 10.50)}
	uc, rv := newSignalEnv(signals, bars)

	c, err := uc.VerifySignals(context.Background(), signalCheckDay)
	if err != nil {
		t.Fatal(err)
	}
	if c.Source != "signal" || c.Partial || len(c.Missing) != 0 {
		t.Fatalf("check = %+v", c)
	}
	if c.CandidateCount == nil || *c.CandidateCount != 2 || len(c.Results) != 2 {
		t.Fatalf("candidates = %+v results = %d", c.CandidateCount, len(c.Results))
	}
	if len(rv.checks) != 1 {
		t.Fatalf("upsert 次数 = %d（应幂等一次）", len(rv.checks))
	}
	win, loss := c.Results[0], c.Results[1]
	if win.Pct == nil || *win.Pct != 5 || !win.Hit || win.Filled == nil || !*win.Filled || *win.StopHit || !*win.TpHit {
		t.Fatalf("止盈先中 result = %+v", win)
	}
	if loss.Pct == nil || *loss.Pct != 5 || loss.Hit || !*loss.Filled || !*loss.StopHit || !*loss.TpHit {
		t.Fatalf("止损优先 result = %+v", loss)
	}
	if c.HitCount == nil || *c.HitCount != 1 || c.HitRate == nil || *c.HitRate != 50 {
		t.Fatalf("聚合 = hit %v rate %v", c.HitCount, c.HitRate)
	}
	if c.RelimitCount != nil {
		t.Fatalf("信号源不适用 relimit，应显式缺失: %v", *c.RelimitCount)
	}
	if win.Horizon == nil || *win.Horizon != 1 || win.TradeDate == nil || *win.TradeDate != "2026-09-10" {
		t.Fatalf("horizon/trade_date = %+v", win)
	}
}

func TestVerifySignalsPartialWhenBarsMissing(t *testing.T) {
	d3 := day(2026, 9, 8)
	signals := []SignalRow{
		{ID: 3, StockCode: "000858.SZ", StockName: "五粮液", Strategy: "breakout", TradeDate: &d3,
			EntryPrice: 10, StopLoss: 9.5, TakeProfit: 10.6, Status: "done"},
	}
	// T+3 需要 3 根（09-09/10/11），只取到 1 根 → partial，Pct 不落不进分母。
	bars := []Bar{bar(day(2026, 9, 11), 9.85, 10.70, 10.50)}
	uc, rv := newSignalEnv(signals, bars)

	c, err := uc.VerifySignals(context.Background(), signalCheckDay)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Partial || !contains(c.Missing, "bars") {
		t.Fatalf("缺行情必须 partial + missing bars: %+v", c)
	}
	if len(c.Results) != 1 || c.Results[0].Pct != nil {
		t.Fatalf("缺行情条 Pct 应缺失: %+v", c.Results)
	}
	if c.HitCount != nil || c.HitRate != nil || c.AvgPct != nil || c.MaxPct != nil {
		t.Fatalf("无有效样本时聚合应整组缺失: %+v", c)
	}
	if len(rv.checks) != 1 {
		t.Fatalf("partial 也要幂等 upsert, 次数 = %d", len(rv.checks))
	}
}

func TestVerifySignalsTradeDateFallback(t *testing.T) {
	// trade_date 为 NULL：按 signal_time 的上海日期回退到 D1。
	signals := []SignalRow{
		{ID: 4, StockCode: "600519.SH", StockName: "贵州茅台", SignalTime: day(2026, 9, 10).Add(14*time.Hour+30*time.Minute),
			EntryPrice: 10, StopLoss: 9.5, TakeProfit: 10.6, Status: "done"},
	}
	bars := []Bar{bar(day(2026, 9, 10), 9.95, 10.20, 10.10), bar(day(2026, 9, 11), 9.98, 10.70, 10.50)}
	uc, _ := newSignalEnv(signals, bars)

	c, err := uc.VerifySignals(context.Background(), signalCheckDay)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Results) != 1 || c.Results[0].Horizon == nil || *c.Results[0].Horizon != 1 {
		t.Fatalf("回退后应按 D1 到期: %+v", c.Results)
	}
	if c.Results[0].Pct == nil || c.Partial {
		t.Fatalf("回退后窗口应完整: %+v", c.Results[0])
	}
}

func TestVerifySignalsNoMaturedSignals(t *testing.T) {
	uc, rv := newSignalEnv(nil, nil)
	c, err := uc.VerifySignals(context.Background(), signalCheckDay)
	if err != nil {
		t.Fatal(err)
	}
	if c == nil || len(c.Candidates) != 0 || c.CandidateCount != nil {
		t.Fatalf("无到期信号应返回空 Check: %+v", c)
	}
	if len(rv.checks) != 0 {
		t.Fatalf("无到期信号属正常态，不落空对账行: %d", len(rv.checks))
	}
}

// 信号日当天已成交、次日高开直奔止盈：是最好的一类结果，不能因为次日没回到入场带就记成未成交。
func TestEvalWindowEntryDayFillAndTPlusOne(t *testing.T) {
	d0 := Bar{Low: 9.9, High: 10.3, Close: 10.2}
	f, stop, tp := evalWindow(d0, []Bar{{Low: 10.6, High: 11.6, Close: 11.5}}, 9.9, 10.1, 9.5, 11.5)
	if !f || stop != -1 || tp != 0 {
		t.Fatalf("filled=%v stop=%d tp=%d", f, stop, tp)
	}
	// 信号日没触及；次日先冲过止盈（还没进场），第三天才回落成交：不能算止盈。
	miss := Bar{Low: 10.5, High: 10.9, Close: 10.8}
	f, stop, tp = evalWindow(miss, []Bar{{Low: 10.8, High: 11.6, Close: 11.5}, {Low: 9.9, High: 11.0, Close: 10.0}}, 9.9, 10.1, 9.5, 11.5)
	if !f || stop != -1 || tp != -1 {
		t.Fatalf("成交前的冲高不算止盈: filled=%v stop=%d tp=%d", f, stop, tp)
	}
	// 成交当天即触及止损，T+1 不能卖，从次日起算。
	f, stop, _ = evalWindow(Bar{Low: 9.3, High: 10.1, Close: 9.9}, []Bar{{Low: 9.8, High: 10.2, Close: 10}}, 9.9, 10.1, 9.5, 11.5)
	if !f || stop != -1 {
		t.Fatalf("T+1: filled=%v stop=%d", f, stop)
	}
}

func TestVerifySignalsUnfilledAndExDividend(t *testing.T) {
	d1 := day(2026, 9, 10)
	signals := []SignalRow{
		{ID: 1, StockCode: "600519.SH", TradeDate: &d1, EntryPrice: 9, StopLoss: 8.5, TakeProfit: 9.9, Status: "done"},
		{ID: 2, StockCode: "600519.SH", TradeDate: &d1, EntryPrice: 10, StopLoss: 9.5, TakeProfit: 10.9, Status: "done"},
	}
	// 次日 10 送 10：原始价腰斩，折回信号日口径是 10.0，不是止损。
	ex := Bar{Time: day(2026, 9, 11), Open: 5, High: 5.1, Low: 4.9, Close: 5, AdjFactor: 2}
	uc, _ := newSignalEnv(signals, []Bar{bar(d1, 9.95, 10.20, 10.10), ex})
	c, err := uc.VerifySignals(context.Background(), signalCheckDay)
	if err != nil {
		t.Fatal(err)
	}
	un, ok := c.Results[0], c.Results[1]
	if un.Filled == nil || *un.Filled || un.Pct != nil {
		t.Fatalf("未成交不出盈亏: %+v", un)
	}
	if ok.Pct == nil || *ok.Pct != 0 || *ok.StopHit {
		t.Fatalf("除权不是止损: %+v pct=%v", ok, ok.Pct)
	}
	if c.HitRate == nil || *c.HitRate != 0 || c.AvgPct == nil || *c.AvgPct != 0 {
		t.Fatalf("分母只含成交样本: %+v", c)
	}
}

func TestVerifyPredictionsAllDown(t *testing.T) {
	e := newEnv(nil)
	e.briefings.saved = []*Briefing{{Watchlist: []WatchItem{{Symbol: "600519.SH"}, {Symbol: "000001.SZ"}}}}
	e.uc.reviews = &fakeReviews{pool: []PoolRow{{Symbol: "x", Pool: "up"}},
		bars: map[string]TierBar{"600519.SH": {Close: 9.7, PreClose: 10}, "000001.SZ": {Close: 9.5, PreClose: 10}}}
	c, err := e.uc.VerifyPredictions(context.Background(), signalCheckDay)
	if err != nil {
		t.Fatal(err)
	}
	if *c.MaxPct != -3 || *c.AvgPct != -4 {
		t.Fatalf("max=%v avg=%v", *c.MaxPct, *c.AvgPct)
	}
}

func TestCapitalFactsUseRecentWindow(t *testing.T) {
	e := newEnv(nil)
	am := make([]float64, 60) // 升序：前 40 天 0.8 万亿，最近 20 天 2 万亿
	for i := range am {
		am[i] = 0.8e12
		if i >= 40 {
			am[i] = 2e12
		}
	}
	get := func(xs []float64) (map[string]float64, []string) {
		e.uc.reviews = &fakeReviews{amounts: xs, senti: &SentimentRow{Amount: 2e12, Advance: 1, Decline: 1}}
		facts, missing := e.uc.segCapitalFacts(context.Background(), signalCheckDay)
		out := map[string]float64{}
		for _, f := range facts {
			out[f.ID] = f.Value
		}
		return out, missing
	}
	got, _ := get(am)
	if got["F:review.capital.amount_r20"] != 1 || got["F:review.capital.amount_r60"] != 1.67 {
		t.Fatalf("均值取了最旧的窗口: %v", got)
	}
	got, missing := get(am[59:])
	if _, ok := got["F:review.capital.amount_r20"]; ok || !contains(missing, "amount_avg20") {
		t.Fatalf("1 天样本不能冒充 20 日均值: %v %v", got, missing)
	}
}

func TestFrozenMedianAndShanghaiClock(t *testing.T) {
	if m := median([]float64{-4, -2, 6, 10}); m != 2 {
		t.Fatalf("median = %v", m)
	}
	at := time.Date(2026, 11, 3, 5, 30, 0, 0, time.UTC) // 上海 13:30
	q := buildSealQuality([]PoolRow{{FirstSealAt: &at}})
	if q.EarlySeal != 0 || fmtHM(&at) != "13:30" {
		t.Fatalf("封板时刻要按上海时间: early=%d hm=%s", q.EarlySeal, fmtHM(&at))
	}
}
