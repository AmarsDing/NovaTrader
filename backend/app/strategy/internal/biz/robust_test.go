package biz

import (
	"context"
	"errors"
	"math"
	"math/rand"
	"testing"
	"time"

	"server/pkg/rules"
)

func doneBuy(stop, take float64) Signal {
	at := asOf.AddDate(0, 0, -1)
	return Signal{
		Book: "paper", Symbol: "600000.SH", Side: rules.SideBuy, Status: StatusDone, Strategy: rules.NameFirstBoard,
		StopLoss: stop, TakeProfit: take, Entry: 11, TradeDate: tradeDay(at), Time: at, HoldDaysMax: 5, CreatedAt: at,
	}
}

// datedBars 给样本日线补上日期（末根为 asOf 前一自然日）和复权系数。
func datedBars(s *rules.Snapshot, k float64) {
	n := len(s.Bars)
	bars := append([]rules.Bar(nil), s.Bars...)
	for i := range bars {
		b := &bars[i]
		b.Time = tradeDay(asOf).AddDate(0, 0, i-n)
		b.Open, b.High, b.Low, b.Close, b.Adj = b.Open*k, b.High*k, b.Low*k, b.Close*k, k
	}
	s.Bars = bars
}

// 模型打分有噪声时，一只均值 50 的票不能靠一天重复打分抽到高分入选。
func TestScanDoesNotRerollModelScore(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	const trials, scans = 200, 230
	hit, calls := 0, 0
	for k := 0; k < trials; k++ {
		ai := &fakeAnalyzer{fn: func(AnalyzeInput) (AnalyzeOutput, error) {
			return AnalyzeOutput{Score: math.Max(0, math.Min(100, 50+rng.NormFloat64()*4)), Dims: map[string]float64{}}, nil
		}}
		e := newEnv(t, ai, modelHeavy(), firstBoard("600000.SH"))
		for i := 0; i < scans; i++ {
			if rep := scan(t, e, ScanRequest{Pool: PoolIntraday, Full: true, AsOf: asOf.Add(time.Duration(i) * time.Minute)}); len(rep.Signals) > 0 {
				hit++
				break
			}
		}
		calls += ai.calls
	}
	if rate := float64(hit) / trials; rate > 0.03 || calls > trials {
		t.Fatalf("入选率 %.1f%%，平均调用 %.1f 次", 100*rate, float64(calls)/trials)
	}
}

func TestJudgeReasksOnlyOnMaterialChange(t *testing.T) {
	ai := scoreAI(20)
	params := modelHeavy()
	params["m06.ai_max_daily_per_symbol"] = "2"
	e := newEnv(t, ai, params, firstBoard("600000.SH"))
	step := func(min int, last float64) *ScanReport {
		b := *e.market.snaps[0].Today
		b.Close, b.High = last, math.Max(b.High, last)
		e.market.snaps[0].Today = &b
		return scan(t, e, ScanRequest{Full: true, AsOf: asOf.Add(time.Duration(min) * time.Minute)})
	}
	step(0, 11.45)
	if rep := step(20, 11.46); rep.AICalls != 0 || rep.AIReused != 1 {
		t.Fatalf("事实没变却重问：%+v", rep)
	}
	if rep := step(5, 11.75); rep.AICalls != 0 {
		t.Fatalf("间隔不足却重问：%+v", rep)
	}
	if rep := step(20, 11.75); rep.AICalls != 1 {
		t.Fatalf("价格变动 2.6%% 应重问：%+v", rep)
	}
	if rep := step(60, 11.40); rep.AICalls != 0 {
		t.Fatalf("超过当日上限仍重问：%+v", rep)
	}
	if rep := scan(t, e, ScanRequest{Full: true, AsOf: asOf.AddDate(0, 0, 3)}); rep.AICalls != 1 {
		t.Fatalf("换日应重新研判：%+v", rep)
	}
}

func TestClosedGateSkipsModel(t *testing.T) {
	ai := scoreAI(100)
	s := firstBoard("600000.SH")
	s.Overlay = rules.OverlayRiskOff
	e := newEnv(t, ai, nil, s)
	rep := scan(t, e, ScanRequest{Full: true})
	if ai.calls != 0 || rep.Misses[MissOverlayBlocked] != 1 || rep.Misses[MissBelow] != 0 || rep.Degraded != 0 {
		t.Fatalf("calls=%d rep=%+v", ai.calls, rep)
	}
}

// 半仓信号还挂着时跌破硬止损：立即撤旧出新，不等 30 分钟过期。
func TestHardStopPreemptsPartialExit(t *testing.T) {
	setup := func(t *testing.T) (*env, int) {
		s := firstBoard("600000.SH")
		s.Today = &rules.Bar{Open: 11.5, High: 12.1, Low: 11.4, Close: 11.6, Volume: 5e6, Amount: 5e6 * 11.9}
		s.Factors = map[string]float64{FactorBrokenMinutes: 4, rules.FactorVWAP: 11.9}
		datedBars(&s, 1)
		e := newEnv(t, nil, nil, s)
		e.pos.list = []Holding{{Symbol: "600000.SH", Quantity: 2000, Available: 2000, AvgCost: 11.5}}
		e.signals.put(doneBuy(10.5, 14))
		ids, err := e.uc.ScanExits(ctx, asOf)
		if err != nil || len(ids) != 1 {
			t.Fatalf("partial: %v %v", ids, err)
		}
		e.market.snaps[0].Today = &rules.Bar{Open: 11.5, High: 12.1, Low: 10.2, Close: 10.3, Volume: 6e6, Amount: 6e6 * 11.5}
		return e, ids[0]
	}
	expectStop := func(t *testing.T, e *env, at time.Time) *Signal {
		t.Helper()
		ids, err := e.uc.ScanExits(ctx, at)
		if err != nil || len(ids) != 1 {
			t.Fatalf("stop: %v %v", ids, err)
		}
		sig, _ := e.signals.Get(ctx, ids[0])
		if sig.ExitKind != rules.ExitStopLoss || sig.PositionPct != 1 {
			t.Fatalf("got %s %.2f", sig.ExitKind, sig.PositionPct)
		}
		return sig
	}

	t.Run("pending partial is cancelled", func(t *testing.T) {
		e, id := setup(t)
		expectStop(t, e, asOf.Add(time.Minute))
		if old, _ := e.signals.Get(ctx, id); old.Status != StatusCancelled {
			t.Fatalf("old partial status=%s", old.Status)
		}
		if ids, _ := e.uc.ScanExits(ctx, asOf.Add(time.Minute+5*time.Second)); len(ids) != 0 {
			t.Fatalf("重复止损 %v", ids)
		}
	})
	t.Run("executing partial does not block the rest", func(t *testing.T) {
		e, id := setup(t)
		for _, st := range []struct {
			to    Status
			actor string
		}{{StatusRiskChecking, ActorRisk}, {StatusApproved, ActorRisk}, {StatusExecuting, ActorTrade}} {
			if _, err := e.uc.Transition(ctx, id, st.to, "ok", st.actor, nil); err != nil {
				t.Fatal(err)
			}
		}
		e.pos.list[0].Available = 1000
		expectStop(t, e, asOf.Add(time.Minute))
		if old, _ := e.signals.Get(ctx, id); old.Status != StatusExecuting {
			t.Fatalf("在途委托的信号不该被改：%s", old.Status)
		}
	})
	t.Run("stop limit above market is repriced", func(t *testing.T) {
		e, _ := setup(t)
		first := expectStop(t, e, asOf.Add(time.Minute))
		e.market.snaps[0].Today = &rules.Bar{Open: 11.5, High: 12.1, Low: 10.0, Close: 10.05, Volume: 7e6, Amount: 7e6 * 11.3}
		next := expectStop(t, e, time.Now().Add(2*time.Minute))
		if next.Entry >= first.Entry {
			t.Fatalf("重报价 %.2f 未低于原限价 %.2f", next.Entry, first.Entry)
		}
	})
}

// 除权日不得把价格下移当成跌破止损；真跌破折算后的止损仍要走。
func TestStopLossFollowsExRights(t *testing.T) {
	for _, c := range []struct {
		name      string
		k, stop   float64
		last      float64
		avg       float64
		wantSells bool
	}{
		{"10 送 10 平盘", 0.5, 10.3, 5.55, 11, false},
		{"派息 5% 平盘", 0.95, 10.6, 10.45, 11, false},
		{"10 送 10 后真跌破", 0.5, 10.3, 5.10, 11, true},
		{"柜台已调成本", 0.5, 10.3, 5.55, 5.5, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := firstBoard("600000.SH")
			datedBars(&s, c.k)
			s.PreClose = math.Round(s.Bars[len(s.Bars)-1].Close*100) / 100
			s.Today = &rules.Bar{Open: s.PreClose, High: math.Max(c.last, s.PreClose), Low: c.last, Close: c.last}
			e := newEnv(t, nil, nil, s)
			e.pos.list = []Holding{{Symbol: "600000.SH", Quantity: 1000, Available: 1000, AvgCost: c.avg}}
			e.signals.put(doneBuy(c.stop, 13))
			ids, err := e.uc.ScanExits(ctx, asOf)
			if err != nil || (len(ids) > 0) != c.wantSells {
				t.Fatalf("ids=%v err=%v", ids, err)
			}
			if c.wantSells {
				if sig, _ := e.signals.Get(ctx, ids[0]); sig.ExitKind != rules.ExitStopLoss || math.Abs(sig.StopLoss-c.stop*c.k) > 0.006 {
					t.Fatalf("%s stop=%.2f", sig.ExitKind, sig.StopLoss)
				}
			}
		})
	}
}

// 快照上挂着旧新闻不等于这笔仓位因它买入。
func TestEventHalfLifeIgnoresUnrelatedHolding(t *testing.T) {
	s := firstBoard("600000.SH")
	s.Today = &rules.Bar{Open: 11.1, High: 11.2, Low: 11.05, Close: 11.12, Volume: 5e6, Amount: 5.56e7}
	s.Factors = map[string]float64{FactorEventElapsedHours: 60, FactorEventHalfLifeHours: 6}
	datedBars(&s, 1)
	e := newEnv(t, nil, nil, s)
	e.pos.list = []Holding{{Symbol: "600000.SH", Quantity: 1000, Available: 1000, AvgCost: 11}}
	e.signals.put(doneBuy(10.3, 13))
	if ids, err := e.uc.ScanExits(ctx, asOf); err != nil || len(ids) != 0 {
		t.Fatalf("ids=%v err=%v", ids, err)
	}
}

func TestSellSignalUsableInClosingAuction(t *testing.T) {
	at := tradeDay(asOf).Add(14*time.Hour + 58*time.Minute)
	if v := validSellUntil(at, 30*time.Minute); !v.After(at) || v.After(tradeDay(asOf).Add(15*time.Hour)) {
		t.Fatalf("valid until %s", v)
	}
}

// 买入扫描卡在模型研判时，止损照样要能出。
func TestExitScanNotBlockedByModel(t *testing.T) {
	gate, entered := make(chan struct{}), make(chan struct{})
	ai := &fakeAnalyzer{fn: func(AnalyzeInput) (AnalyzeOutput, error) {
		close(entered)
		<-gate
		return AnalyzeOutput{Score: 1}, nil
	}}
	held := firstBoard("600001.SH")
	held.Today = &rules.Bar{Open: 11, High: 11, Low: 10, Close: 10.1}
	e := newEnv(t, ai, nil, firstBoard("600000.SH"), held)
	e.pos.list = []Holding{{Symbol: "600001.SH", Quantity: 1000, Available: 1000, AvgCost: 11}}
	b := doneBuy(10.5, 14)
	b.Symbol = "600001.SH"
	e.signals.put(b)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = e.uc.Scan(ctx, ScanRequest{Full: true, AsOf: asOf})
	}()
	<-entered
	out := make(chan int, 1)
	go func() {
		ids, _ := e.uc.ScanExits(ctx, asOf)
		out <- len(ids)
	}()
	select {
	case n := <-out:
		if n != 1 {
			t.Errorf("sells=%d", n)
		}
	case <-time.After(3 * time.Second):
		t.Error("止损扫描被模型调用阻塞")
	}
	close(gate)
	<-done
}

func TestScanSkipsBadNews(t *testing.T) {
	ai := scoreAI(95)
	e := newEnv(t, ai, nil, firstBoard("600000.SH"))
	e.news.fn = func([]string, time.Time) (map[string]bool, map[string]bool, error) {
		return map[string]bool{"600000.SH": true}, nil, nil
	}
	if rep := scan(t, e, ScanRequest{Full: true}); len(rep.Signals) != 0 || rep.Misses[MissBadNews] != 1 || ai.calls != 0 {
		t.Fatalf("calls=%d rep=%+v", ai.calls, rep)
	}
	// 没查成不等于有利空：照常放行，但要显式标缺。
	e.news.fn = func([]string, time.Time) (map[string]bool, map[string]bool, error) {
		return nil, map[string]bool{"600000.SH": true}, nil
	}
	if rep := scan(t, e, ScanRequest{Full: true}); len(rep.Signals) != 1 || len(rep.Missing) != 1 || rep.Missing[0] != MissNegativeNews {
		t.Fatalf("rep=%+v", rep)
	}
}

type flakyCloses struct {
	*fakeMarket
	bad string
}

func (m flakyCloses) DailyCloses(ctx context.Context, symbol string, from, to time.Time) (map[string]float64, error) {
	if symbol == m.bad {
		return nil, errors.New("upstream 500")
	}
	return m.fakeMarket.DailyCloses(ctx, symbol, from, to)
}

func TestFillOutcomesContinuesPastFailure(t *testing.T) {
	e := newEnv(t, nil, nil)
	e.uc.market = flakyCloses{e.market, "600000.SH"}
	day := tradeDay(asOf).AddDate(0, 0, -18)
	next, err := e.uc.nextOpenDays(day, 1)
	if err != nil {
		t.Fatal(err)
	}
	e.market.closes["600001.SH"] = map[string]float64{next[0].Format("2006-01-02"): 11}
	if err := e.cands.Save(ctx, []Candidate{
		{TradeDate: day, Strategy: "s", Symbol: "600000.SH", RefPrice: 10}, {TradeDate: day, Strategy: "s", Symbol: "600001.SH", RefPrice: 10},
	}); err != nil {
		t.Fatal(err)
	}
	n, err := e.uc.FillOutcomes(ctx, asOf)
	if n != 1 || err == nil || e.cands.get("600001.SH").RetT1 == nil {
		t.Fatalf("n=%d err=%v", n, err)
	}
}
