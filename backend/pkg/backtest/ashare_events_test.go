package backtest

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"server/pkg/brokerif/sim"
	"server/pkg/rules"
	"server/pkg/tradecal"
)

// planned 是测试策略：在 on 指定的日期（决策日）买入，带止损止盈；跌破止损、触及止盈或 hold 天后卖出。
type planned struct {
	on     map[string]string // 代码 → 决策日
	score  map[string]float64
	shares int
	stop   float64
	take   float64
	limit  float64
	hold   int
	seen   []rules.Position
	stages []rules.Stage
	stage  bool // 为真时只在 HOT 阶段买入
}

var plan = &planned{}

func init() {
	rules.Register(rules.Spec{Name: "t_planned", New: func(map[string]float64) (rules.Strategy, error) { return plan, nil }})
}

func (p *planned) Name() string { return "t_planned" }
func (p *planned) Filter(_ context.Context, s rules.Snapshot) bool {
	return p.on[s.Symbol] == dayKey(s.AsOf) || p.on[s.Symbol] == "*"
}
func (p *planned) Score(_ context.Context, s rules.Snapshot) float64 { return p.score[s.Symbol] }
func (p *planned) EntryPlan(_ context.Context, s rules.Snapshot) (rules.Plan, bool) {
	p.stages = append(p.stages, s.Stage)
	if p.stage && s.Stage != rules.StageHot {
		return rules.Plan{}, false
	}
	return rules.Plan{Side: rules.SideBuy, Shares: p.shares, Reason: "买"}, true
}
func (p *planned) BuyLevels(rules.Snapshot, float64) (limit, stop, take float64, err error) {
	return p.limit, p.stop, p.take, nil
}
func (p *planned) ExitPlan(_ context.Context, s rules.Snapshot, pos rules.Position) (rules.Plan, bool) {
	p.seen = append(p.seen, pos)
	switch {
	case pos.StopLoss > 0 && s.Last() <= pos.StopLoss:
		return rules.Plan{Side: rules.SideSell, Reason: "止损"}, true
	case pos.TakeProfit > 0 && s.Last() >= pos.TakeProfit:
		return rules.Plan{Side: rules.SideSell, Reason: "止盈"}, true
	case p.hold > 0 && pos.HoldDays >= p.hold:
		return rules.Plan{Side: rules.SideSell, Reason: "到期"}, true
	}
	return rules.Plan{}, false
}

func weekdays(from string, n int) []time.Time {
	var out []time.Time
	for d := day(from); len(out) < n; d = d.AddDate(0, 0, 1) {
		if w := d.Weekday(); w != time.Saturday && w != time.Sunday {
			out = append(out, d)
		}
	}
	return out
}

func flatBars(days []time.Time, px float64) []DayBar {
	out := make([]DayBar, len(days))
	for i, d := range days {
		out[i] = DayBar{Day: d, Open: px, High: px + 0.01, Low: px - 0.01, Close: px, PreClose: px, Volume: 1e8, Amount: 1e8 * px, Adj: 1}
	}
	return out
}

func plannedCfg(days []time.Time) Config {
	c := DefaultConfig()
	c.Strategy, c.Freq, c.Start, c.End = "t_planned", Freq1d, dayKey(days[0]), dayKey(days[len(days)-1])
	return c
}

func mustRun(t *testing.T, c Config, src Source) *Result {
	t.Helper()
	r, err := Run(context.Background(), c, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// 10 送 10：20.50 买入、止损 19、止盈 25，除权后股价 10.25。止损应折到 9.50，不能当天按“跌破 19”卖出。
func TestExRightRebasesStopTakeAndCost(t *testing.T) {
	days := weekdays("2026-04-13", 8)
	bars := flatBars(days, 20.5)
	for i := 4; i < len(bars); i++ {
		b := flatBars(days[i:i+1], 10.25)[0]
		b.Adj = 2
		bars[i] = b
	}
	m := &Memory{Days: days, Daily: map[string][]DayBar{sym: bars}}
	plan = &planned{on: map[string]string{sym: dayKey(days[1])}, shares: 1000, stop: 19, take: 25}
	r := mustRun(t, plannedCfg(days), m)
	if len(r.Rounds) != 0 || len(r.Open) != 1 {
		t.Fatalf("除权误触发离场: rounds=%+v", r.Rounds)
	}
	last := plan.seen[len(plan.seen)-1]
	if last.StopLoss != 9.5 || last.TakeProfit != 12.5 || !near(last.AvgCost, 20.51/2) {
		t.Fatalf("除权后价位 = %+v，应为止损 9.50 止盈 12.50 成本 10.255", last)
	}
	// 权益只少了买入费用和 1 跳滑点。
	if got := r.Equity[len(r.Equity)-1].Equity; math.Abs(got-(1e6-10-5.33)) > 0.01 {
		t.Fatalf("除权前后权益应连续: %v", got)
	}

	// 决策在除权前一日：隔夜委托的限价、止损止盈也要折算。限价 20.60 → 10.30，止损 19 → 9.50。
	plan = &planned{on: map[string]string{sym: dayKey(days[3])}, shares: 1000, limit: 20.6, stop: 19, take: 25}
	r = mustRun(t, plannedCfg(days), m)
	if len(r.Rounds) != 0 || len(r.Open) != 1 {
		t.Fatalf("隔夜委托的止损没有折算: rounds=%+v rejects=%v", r.Rounds, r.RejectWhy)
	}
	if got := plan.seen[0].StopLoss; got != 9.5 {
		t.Fatalf("stop = %v", got)
	}
}

// sealed 从第 from 天起连续 n 天按 ratio 开盘即封死。
func sealed(days []time.Time, px, ratio float64, from, n int) []DayBar {
	out := flatBars(days, px)
	for i := from; i < len(out); i++ {
		pre := out[i-1].Close
		p := pre
		if i < from+n {
			p = math.Round(pre*(1+ratio)*100) / 100
		}
		out[i] = DayBar{Day: days[i], Open: p, High: p, Low: p, Close: p, PreClose: pre, Volume: 1e6, Amount: 1e6 * p, Adj: 1}
	}
	return out
}

func TestSealedBoardsUseRuleOfTheDay(t *testing.T) {
	other := "600900.SH"
	cases := []struct {
		name, code, from string
		ratio            float64
		listed           int // 上市日在第几天，0 表示老股
		buyable          bool
	}{
		{"创业板 2019 年 10% 一字板", "300001.SZ", "2019-07-15", 0.10, 0, false},
		{"创业板 2021 年涨 10% 未到涨停", "300001.SZ", "2021-07-12", 0.10, 0, true},
		{"北交所上市第 3 日 30% 一字板", "920001.BJ", "2026-04-13", 0.30, 1, false},
		{"主板核准制新股第 3 日 10% 一字板", "600001.SH", "2021-07-12", 0.10, 1, false},
		{"主板注册制新股第 3 日不设限", "600001.SH", "2024-07-15", 0.10, 1, true},
		{"科创板新股第 3 日不设限", "688001.SH", "2024-07-15", 0.20, 1, true},
		{"主板老股 10% 一字板", "600001.SH", "2024-07-15", 0.10, 0, false},
	}
	for _, c := range cases {
		days := weekdays(c.from, 8)
		signal := c.listed + 1 // 决策日，次日开盘撮合
		bars := sealed(days, 10, c.ratio, signal+1, 3)
		m := &Memory{Days: days, Daily: map[string][]DayBar{other: flatBars(days, 5)}, Lists: map[string]time.Time{}}
		if c.listed > 0 {
			bars = bars[c.listed:]
			m.Lists[c.code] = days[c.listed]
		}
		m.Daily[c.code] = bars
		plan = &planned{on: map[string]string{c.code: dayKey(days[signal])}, shares: 1000}
		r := mustRun(t, plannedCfg(days), m)
		if got := len(r.Trades) > 0; got != c.buyable {
			t.Errorf("%s: 成交=%v want %v rejects=%v", c.name, got, c.buyable, r.RejectWhy)
		}
		if !c.buyable && r.RejectWhy["涨停封板"] != 1 {
			t.Errorf("%s: rejects=%v", c.name, r.RejectWhy)
		}
	}
}

// 退市整理期首日不设涨跌幅：开盘 −40% 仍可卖出；次日起恢复 10%。
func TestDelistingPeriodFirstDayHasNoLimit(t *testing.T) {
	days := weekdays("2026-04-13", 6)
	bars := flatBars(days, 2)
	bars[3] = DayBar{Day: days[3], Open: 1.2, High: 1.2, Low: 1.2, Close: 1.2, PreClose: 2, Volume: 1e8, Amount: 1.2e8, Adj: 1}
	bars[4], bars[5] = flatBars(days[4:5], 1.2)[0], flatBars(days[5:], 1.2)[0]
	m := &Memory{Days: days, Daily: map[string][]DayBar{sym: bars}, NameMap: map[string][]NameSpan{sym: {
		{Name: "*ST测试", Start: days[0].AddDate(-1, 0, 0), End: days[2]}, {Name: "退市测试", Start: days[3]},
	}}}
	plan = &planned{on: map[string]string{sym: dayKey(days[1])}, shares: 1000, stop: 5}
	r := mustRun(t, plannedCfg(days), m)
	if len(r.Rounds) != 1 || !r.Rounds[0].CloseTime.Equal(at(days[3], 9, 30)) {
		t.Fatalf("rounds=%+v rejects=%v", r.Rounds, r.RejectWhy)
	}
}

// 持仓中摘牌：按 delist_recovery 结清，释放仓位名额，不再按最后价永久计入权益。
func TestDelistedPositionIsWrittenOff(t *testing.T) {
	days := weekdays("2026-03-23", 20)
	run := func(recovery float64, mut func(*Memory)) *Result {
		m := &Memory{Days: days, Daily: map[string][]DayBar{"600001.SH": flatBars(days[:5], 2), "600900.SH": flatBars(days, 5)}}
		mut(m)
		plan = &planned{on: map[string]string{"600001.SH": dayKey(days[1])}, shares: 100000}
		c := plannedCfg(days)
		c.DelistRecovery = recovery
		return mustRun(t, c, m)
	}
	byDate := func(m *Memory) { m.Delists = map[string]time.Time{"600001.SH": days[7]} }
	r := run(0, byDate)
	if len(r.Open) != 0 || len(r.Rounds) != 1 {
		t.Fatalf("open=%+v rounds=%+v", r.Open, r.Rounds)
	}
	rd, tr := r.Rounds[0], r.Trades[len(r.Trades)-1]
	if rd.ExitReason != ReasonDelisted || !rd.CloseTime.Equal(at(days[7], 9, 15)) || tr.Side != SideDelist || tr.Amount != 0 {
		t.Fatalf("round=%+v trade=%+v", rd, tr)
	}
	// 买入 2.01×100000 + 佣金 50.25 + 过户费 2.01。
	if got := r.Equity[len(r.Equity)-1].Equity; !near(got, 1e6-201000-52.26) || !near(rd.PnL, -201052.26) {
		t.Fatalf("equity=%v pnl=%v", got, rd.PnL)
	}
	if m := Compute(1e6, 0, r.Equity, r.Rounds, r.Trades); m.Fills != 1 {
		t.Fatalf("摘牌结清不是场内成交: fills=%d", m.Fills)
	}
	if r = run(0.3, byDate); !near(r.Equity[len(r.Equity)-1].Equity, 1e6-201000-52.26+60000) {
		t.Fatalf("recovery 30%%: %v", r.Equity[len(r.Equity)-1].Equity)
	}
	// 没有摘牌日，但名称已进入退市整理期且之后无行情。
	r = run(0, func(m *Memory) {
		m.NameMap = map[string][]NameSpan{"600001.SH": {{Name: "测试退", Start: days[0]}}}
	})
	if len(r.Open) != 0 || len(r.Rounds) != 1 {
		t.Fatalf("按名称推断退市: open=%+v", r.Open)
	}
	// 没有任何退市证据时不猜，但要披露是旧价。
	r = run(0, func(*Memory) {})
	if len(r.Open) != 1 || r.Open[0].StaleDays != 15 || !strings.Contains(strings.Join(r.Warnings, "\n"), "15 个交易日无行情") {
		t.Fatalf("open=%+v warnings=%v", r.Open, r.Warnings)
	}
}

// 资金只够一只半时，先满足分数高的 600999，而不是代码靠前的 000001。
func TestCashGoesToHigherScoreFirst(t *testing.T) {
	days := weekdays("2026-03-09", 4)
	m := &Memory{Days: days, Daily: map[string][]DayBar{"000001.SZ": flatBars(days, 10), "600999.SH": flatBars(days, 10)}}
	d := dayKey(days[0])
	plan = &planned{on: map[string]string{"000001.SZ": d, "600999.SH": d}, score: map[string]float64{"000001.SZ": 1, "600999.SH": 9}, shares: 60000}
	// 首日需要前一交易日行情，从第二天开始回测。
	plan.on = map[string]string{"000001.SZ": dayKey(days[1]), "600999.SH": dayKey(days[1])}
	r := mustRun(t, plannedCfg(days), m)
	if len(r.Trades) != 2 || r.Trades[0].Symbol != "600999.SH" || r.Trades[0].Qty != 60000 || r.Trades[1].Qty >= 60000 {
		t.Fatalf("trades=%+v", r.Trades)
	}
}

// 排队概率 5% 的涨停打开板，整天每分钟重新下单。按日只抽一次签，多只股票的成交比例应接近 5%，不能趋近 1。
func TestQueueDrawsOncePerDay(t *testing.T) {
	d0, d1 := day("2026-03-02"), day("2026-03-03")
	filled := 0
	const n = 200
	for seed := int64(1); seed <= n; seed++ {
		var mins []MinBar
		for i := 0; i < 60; i++ {
			mins = append(mins, minute(d1, 9, 30, 11, 11, 10.9, 11, 1e6))
			mins[i].Time = mins[0].Time.Add(time.Duration(i) * time.Minute)
		}
		m := &Memory{Days: []time.Time{d0, d1}, Daily: map[string][]DayBar{sym: append(flatBars([]time.Time{d0}, 10),
			DayBar{Day: d1, Open: 11, High: 11, Low: 10.9, Close: 11, PreClose: 10, Volume: 1e8, Amount: 1e9, Adj: 1})},
			Minute: map[string]map[string][]MinBar{dayKey(d1): {sym: mins}}}
		cur = &script{buy: map[string]bool{sym: true}, shares: 1000, buys: 1000}
		c := scriptCfg(dayKey(d1), dayKey(d1))
		c.Seed = seed
		c.QueueFill = &sim.QueueFillModel{SealToFloatMV: 10}
		if r := mustRun(t, c, m); len(r.Trades) > 0 {
			filled++
		}
	}
	if filled > n/8 {
		t.Fatalf("%d/%d 成交，单日排队概率 5%% 被逐分钟重抽放大", filled, n)
	}
}

// 日历以 UTC 存储时，成交时间、权益日期和自检结论必须与上海时区日历完全相同。
func TestUTCCalendarSameResult(t *testing.T) {
	m := market(3, 60, 9, false)
	cur = &script{buy: map[string]bool{sym: true}, shares: 1000, buys: 100}
	c := scriptOptimizeCfg(m)
	a := mustRun(t, c, m)
	u := *m
	u.Days = nil
	for _, d := range m.Days {
		u.Days = append(u.Days, d.UTC())
	}
	cur = &script{buy: map[string]bool{sym: true}, shares: 1000, buys: 100}
	b := mustRun(t, c, &u)
	if len(a.Trades) == 0 || a.FillsHash != b.FillsHash || !a.Equity[0].Day.Equal(b.Equity[0].Day) || b.Equity[0].Day.Location() != tradecal.Shanghai() {
		t.Fatalf("UTC 日历改变了结果: %v vs %v", a.Trades[0].Time, b.Trades[0].Time)
	}
}

// 只有日期的情绪阶段由全天行情算出，到收盘才可见。分钟回测当天盘中只能看到前一日的阶段。
func TestDateOnlyPhaseVisibleAfterClose(t *testing.T) {
	m := twoDays()
	m.Phase = []PhasePoint{{AsOf: day("2026-03-02"), Phase: "ICE"}, {AsOf: day("2026-03-03"), Phase: "HOT"}}
	plan = &planned{on: map[string]string{sym: "*"}, shares: 1000}
	c := scriptCfg("2026-03-03", "2026-03-03")
	c.Strategy = "t_planned"
	mustRun(t, c, m)
	if len(plan.stages) == 0 || plan.stages[0] != rules.StageIce {
		t.Fatalf("盘中看到了当天的阶段: %v", plan.stages)
	}
}

// 自检要打乱切点之后的全部输入，不只是价格和成交量。
func TestLookaheadPerturbsPhasesNamesAndFactors(t *testing.T) {
	days := weekdays("2026-03-02", 20)
	cut := days[10]
	m := &Memory{Days: days, Daily: map[string][]DayBar{sym: flatBars(days, 10)},
		NameMap: map[string][]NameSpan{sym: {{Name: "甲", Start: days[0], End: days[14]}, {Name: "*ST甲", Start: days[15]}}}}
	for _, d := range days {
		m.Phase = append(m.Phase, PhasePoint{AsOf: at(d, 9, 0), Phase: "HOT"})
	}
	p := &perturbed{Source: m, cut: cut, moment: cut, seed: 1}
	ps, _ := p.Phases(context.Background(), days[0], days[19].AddDate(0, 0, 1))
	for i, x := range ps {
		if changed := x.Phase != "HOT"; changed != (i >= 10) {
			t.Fatalf("phase %d = %s", i, x.Phase)
		}
	}
	if n, _ := p.Names(context.Background()); n[sym][0].Name != "甲" || n[sym][1].Name != "扰动" {
		t.Fatalf("names = %+v", n[sym])
	}
	bars, _ := p.DailyBars(context.Background(), days[0], days[19])
	if bars[sym][9].Adj != 1 || bars[sym][10].Adj == 1 {
		t.Fatal("复权因子没有打乱")
	}
	// 依赖情绪阶段、但只用可见数据的策略必须通过。
	plan = &planned{on: map[string]string{sym: "*"}, shares: 1000, hold: 1, stage: true}
	c := plannedCfg(days)
	la, err := LookaheadCheck(context.Background(), c, m, mustRun(t, c, m))
	if err != nil || !la.Pass || la.TradesCompared == 0 {
		t.Fatalf("误报: %+v err=%v", la, err)
	}
}

// 分钟回测的切点在 13:00：上午已知的数据不动，下午的分钟线和当日日线的高低收都要打乱，
// 这样引擎若在上午用到当日收盘价，自检会报出来。
func TestIntradayCutPerturbsAfternoonAndDailyClose(t *testing.T) {
	m := market(1, 40, 11, true)
	cut := m.Days[35]
	p := &perturbed{Source: m, cut: cut, moment: at(cut, 13, 0), seed: 1}
	mins, _ := p.MinuteBars(context.Background(), cut, []string{sym})
	raw := m.Minute[dayKey(cut)][sym]
	if mins[sym][119] != raw[119] || mins[sym][120].Close == raw[120].Close {
		t.Fatal("切点应在 13:00")
	}
	bars, _ := p.DailyBars(context.Background(), m.Days[0], m.Days[39])
	if a, b := bars[sym][35], m.Daily[sym][35]; a.Open != b.Open || a.PreClose != b.PreClose || a.Adj != b.Adj || a.Close == b.Close {
		t.Fatalf("切点日日线: %+v vs %+v", a, b)
	}
	c := scriptCfg(dayKey(m.Days[30]), dayKey(m.Days[39]))
	c.Strategy = "t_planned"
	plan = &planned{on: map[string]string{sym: "*"}, shares: 1000, hold: 1}
	la, err := LookaheadCheck(context.Background(), c, m, mustRun(t, c, m))
	if err != nil || !la.Pass || la.OrdersCompared == 0 {
		t.Fatalf("误报: %+v err=%v", la, err)
	}
}

// 复权因子漏采（停在默认值 1）而交易所前收等于昨收：不能当成除权入账。
func TestBogusFactorJumpIsNotExRight(t *testing.T) {
	days := weekdays("2026-04-13", 8)
	bars := flatBars(days, 20)
	for i := range bars {
		if bars[i].Adj = 5.3; i >= 5 {
			bars[i].Adj = 1
		}
	}
	plan = &planned{on: map[string]string{sym: dayKey(days[1])}, shares: 1000, stop: 19}
	r := mustRun(t, plannedCfg(days), &Memory{Days: days, Daily: map[string][]DayBar{sym: bars}})
	if len(r.Open) != 1 || len(r.Trades) != 1 || math.Abs(r.Equity[7].Equity-1e6) > 20 {
		t.Fatalf("trades=%+v equity=%v", r.Trades, r.Equity[7].Equity)
	}
	if !strings.Contains(strings.Join(r.Warnings, "\n"), "复权因子跳变") {
		t.Fatalf("warnings = %v", r.Warnings)
	}
}
