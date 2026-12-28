package backtest

import (
	"context"
	"strings"
	"testing"
	"time"

	"server/pkg/rules"
)

// exitProbe 买一次，之后离场全走 rules.Exit，与内置模板同一条路径。
type exitProbe struct {
	script
	hold int
}

var probe = &exitProbe{}

func init() {
	rules.Register(rules.Spec{Name: "t_exit_probe", New: func(map[string]float64) (rules.Strategy, error) { return probe, nil }})
}

func (p *exitProbe) Name() string { return "t_exit_probe" }
func (p *exitProbe) ExitPlan(_ context.Context, s rules.Snapshot, pos rules.Position) (rules.Plan, bool) {
	return rules.Exit(s, pos, p.hold, rules.DefaultPrice())
}

// dailyPath 用收盘价序列造日线：开=昨收，高低取开收极值，量额按收盘价自洽。
func dailyPath(closes ...float64) (*Memory, []time.Time) {
	var days []time.Time
	for d := day("2026-03-02"); len(days) < len(closes); d = d.AddDate(0, 0, 1) {
		if wd := d.Weekday(); wd != time.Saturday && wd != time.Sunday {
			days = append(days, d)
		}
	}
	m := &Memory{Days: days, Daily: map[string][]DayBar{}}
	prev := closes[0]
	for i, c := range closes {
		b := DayBar{Day: days[i], Open: prev, High: max(prev, c), Low: min(prev, c), Close: c, Volume: 1e7, Amount: c * 1e7, Adj: 1, PreClose: prev}
		m.Daily[sym] = append(m.Daily[sym], b)
		prev = c
	}
	return m, days
}

func runProbe(t *testing.T, m *Memory, days []time.Time, freq string, hold int) *Result {
	t.Helper()
	*probe = exitProbe{script: script{buy: map[string]bool{sym: true}, shares: 1000, buys: 1}, hold: hold}
	cfg := DefaultConfig()
	cfg.Strategy, cfg.Freq, cfg.LookaheadCheck = "t_exit_probe", freq, false
	cfg.Start, cfg.End = dayKey(days[0]), dayKey(days[len(days)-1])
	cfg.InitialCash, cfg.SlippageTicks = 1e6, 0
	res, err := Run(context.Background(), cfg, m, nil)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func sells(res *Result) (out []Trade) {
	for _, tr := range res.Trades {
		if tr.Side == rules.SideSell {
			out = append(out, tr)
		}
	}
	return out
}

// 买入价 10，涨到 11.5 后回落到 10.9：自高点回撤 5.2%，实盘会移动止盈，旧回测没有最高价只能等到期。
func TestBacktestTrailingStopFires(t *testing.T) {
	m, days := dailyPath(10, 10, 10.6, 11.2, 11.5, 10.9, 10.9, 10.9)
	got := sells(runProbe(t, m, days, Freq1d, 0))
	if len(got) != 1 || !strings.Contains(got[0].Reason, "移动止盈") {
		t.Fatalf("sells = %+v", got)
	}
	if !got[0].Time.Before(at(days[6], 9, 31)) || got[0].Time.Before(days[6]) {
		t.Fatalf("应在回撤次日开盘卖出，实际 %s", got[0].Time)
	}
}

// 买入当日的盘中最高价出现在开盘成交之后还是之前无从得知，不能算进持仓最高价。
func TestBacktestPeakIgnoresEntryDayHigh(t *testing.T) {
	m, days := dailyPath(10, 10, 10, 10)
	m.Daily[sym][1].High = 10.9
	if got := sells(runProbe(t, m, days, Freq1d, 0)); len(got) != 0 {
		t.Fatalf("买入日冲高触发了移动止盈: %+v", got)
	}
}

// 除权日最高价要折到新口径：10 送 10 后 11.5 的高点应为 5.75，否则 5.7 会被当成回撤 50%。
func TestBacktestPeakFollowsExRights(t *testing.T) {
	m, days := dailyPath(10, 10, 10.6, 11.5, 11.5, 11.5)
	for i := 4; i < 6; i++ {
		b := &m.Daily[sym][i]
		b.Open, b.High, b.Low, b.Close, b.PreClose, b.Adj, b.Amount = 5.75, 5.75, 5.75, 5.75, 5.75, 2, 5.75e7
	}
	if got := sells(runProbe(t, m, days, Freq1d, 0)); len(got) != 0 {
		t.Fatalf("除权被当成回撤: %+v", got)
	}
}

// 到期日封死涨停：有封单额且够厚时顺延，没有封单额时照卖并在报告里说明。
func TestBacktestSealedBoardAtExpiry(t *testing.T) {
	path := []float64{10, 10, 10, 10, 11, 11.1, 11.1}
	m, days := dailyPath(path...)
	m.Seals = []SealPoint{{Day: days[4], Symbol: sym, Ratio: 0.03}}
	res := runProbe(t, m, days, Freq1d, 2)
	got := sells(res)
	if len(got) != 1 || dayKey(got[0].Time) != dayKey(days[6]) {
		t.Fatalf("封死涨停应顺延一天，次日收盘未封再卖: %+v", got)
	}

	m, days = dailyPath(path...)
	res = runProbe(t, m, days, Freq1d, 2)
	if got = sells(res); len(got) != 1 || dayKey(got[0].Time) != dayKey(days[5]) {
		t.Fatalf("没有封单额不能当成健康封单: %+v", got)
	}
	if !strings.Contains(strings.Join(res.Warnings, "；"), "没有当时的封单额") {
		t.Fatalf("缺封单额没有披露: %v", res.Warnings)
	}

	m, days = dailyPath(path...)
	m.Seals = []SealPoint{{Day: days[4], Symbol: sym, Ratio: 0.004}}
	if got = sells(runProbe(t, m, days, Freq1d, 2)); len(got) != 1 || dayKey(got[0].Time) != dayKey(days[5]) {
		t.Fatalf("薄封单不应豁免: %+v", got)
	}
}

// 成本 10.5，封板 11 时浮盈不到 6%，不走破均价锁利。分钟回放：封板后炸开满 3 分钟且跌破均价，先减半，同一天只减一次。
func TestBacktestBrokenBoardHalfOnce(t *testing.T) {
	m, days := dailyPath(10, 10, 10.7)
	d1, d2 := days[1], days[2]
	m.Minute = map[string]map[string][]MinBar{
		dayKey(d1): {sym: {minute(d1, 9, 30, 10.5, 10.5, 10.5, 10.5, 1e6), minute(d1, 9, 31, 10.5, 10.5, 10.5, 10.5, 1e6)}},
		dayKey(d2): {sym: {minute(d2, 9, 30, 10.9, 11, 10.9, 11, 1e6), minute(d2, 9, 31, 11, 11, 11, 11, 1e6)}},
	}
	for i := 32; i < 45; i++ {
		m.Minute[dayKey(d2)][sym] = append(m.Minute[dayKey(d2)][sym], minute(d2, 9, i, 10.8, 10.8, 10.7, 10.7, 1e5))
	}
	res := runProbe(t, m, days, Freq1m, 0)
	got := sells(res)
	if len(got) == 0 || got[0].Qty != 500 || !strings.Contains(got[0].Reason, "炸板衰减") {
		t.Fatalf("sells = %+v", got)
	}
	if want := at(d2, 9, 35); !got[0].Time.Equal(want) {
		t.Fatalf("炸板满 3 分钟后的下一分钟成交，want %s got %s", want, got[0].Time)
	}
	halves := 0
	for _, s := range got {
		if strings.Contains(s.Reason, "炸板衰减") {
			halves++
		}
	}
	if halves != 1 {
		t.Fatalf("同一天减半了 %d 次: %+v", halves, got)
	}
}

func TestPanelKeepsSealRatios(t *testing.T) {
	m, days := dailyPath(10, 11)
	m.Seals = []SealPoint{{Day: days[1], Symbol: sym, Ratio: 0.031}}
	p, err := EncodePanel(m)
	if err != nil {
		t.Fatal(err)
	}
	back, err := DecodePanel(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Seals) != 1 || !back.Seals[0].Day.Equal(days[1]) || back.Seals[0].Ratio != 0.031 {
		t.Fatalf("seals = %+v", back.Seals)
	}
}
