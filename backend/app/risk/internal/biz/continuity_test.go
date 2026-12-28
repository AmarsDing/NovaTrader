package biz

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"server/pkg/accountstate"
	"server/pkg/alert"
	"server/pkg/params"
	"server/pkg/risk"
	"server/pkg/tradecal"
)

var ctxb = context.Background()

func at(day, hour, min, sec int) time.Time {
	return time.Date(2026, 10, day, hour, min, sec, 0, tradecal.Shanghai())
}

func holding(qty int, cost float64) risk.Holding {
	return risk.Holding{Symbol: "000001.SZ", Quantity: qty, Available: qty, AvgCost: cost}
}

func sellOrder(id string, src risk.Source, vol int) risk.Order {
	o := buy(id, vol)
	o.Side, o.Source = risk.Sell, src
	if src == risk.Manual {
		o.Operator = "owner"
	}
	return o
}

// bookState 装一份带在途委托的完整快照，冻结资金与冻结股份按契约配平。
func (r *rig) bookState(t *testing.T, book risk.AccountType, equity float64, open []risk.OpenOrder, hs ...risk.Holding) {
	t.Helper()
	r.generation++
	s := accountstate.Snapshot{
		Version: 1, Kind: "full", AccountID: "default", AccountType: book,
		SnapshotID: "gen-" + time.Duration(r.generation).String(), Generation: r.generation, AsOf: r.clock,
		TradingDay: r.clock.In(tradecal.Shanghai()).Format("2006-01-02"),
		Cash:       equity, Equity: equity, DayStartEquity: equity, DayStartKnown: true,
		Holdings: append([]risk.Holding{}, hs...), OpenOrders: append([]risk.OpenOrder{}, open...), ObservedOrders: []string{},
		Reconciliation: accountstate.Reconciliation{Status: "matched", AsOf: r.clock},
	}
	for _, o := range open {
		s.ObservedOrders = append(s.ObservedOrders, o.ClientID)
		if o.Side == risk.Buy {
			amt := o.Price * float64(o.Volume)
			s.FrozenCash += amt + risk.Defaults().Fee.Cost(amt, false)
		}
	}
	for i := range s.Holdings {
		h := &s.Holdings[i]
		h.MarketValue = float64(h.Quantity) * h.AvgCost
		s.Cash -= h.MarketValue
		for _, o := range open {
			if o.Side == risk.Sell && o.Symbol == h.Symbol {
				h.FrozenSell += o.Volume
			}
		}
	}
	s.Available = s.Cash - s.FrozenCash
	if err := r.e.OnAccount(ctxb, s); err != nil {
		t.Fatal(err)
	}
}

func liveRig(t *testing.T) *rig {
	return newRig(t, &fakeRepo{mode: risk.L2, haveMode: true, params: map[string]string{"risk.live_admitted": "true"}})
}

func (r *rig) exits() []ExitPayload {
	out := []ExitPayload{}
	for _, m := range r.pub.msgs {
		out = append(out, m.(ExitPayload))
	}
	return out
}

func TestYesterdayIndexPlungeDoesNotLiquidateToday(t *testing.T) {
	r := newRig(t, nil)
	r.clock = at(9, 14, 59, 0)
	r.e.OnMarketState(ctxb, StatePayload{AsOf: r.clock, Phase: "WARM", Index5m: -1.6, IndexPct: -1})
	r.clock = at(12, 9, 30, 5)
	r.e.OnMarketState(ctxb, StatePayload{AsOf: r.clock, Stale: true})
	r.account(1_000_000, 500_000, holding(1000, 10))
	r.q.m["000001.SZ"] = r.snap(10.3)
	r.e.OnSnapshot(ctxb, SnapshotMetaPayload{})
	if n := len(r.exits()); n != 0 {
		t.Fatalf("stale index plunge sold %d holdings", n)
	}
	// 当日断流超过两分钟的急跌同样不能再用；新鲜的必须照常触发。
	r.e.OnMarketState(ctxb, StatePayload{AsOf: r.clock, Phase: "WARM", Index5m: -1.6})
	stale := r.clock.Add(3 * time.Minute)
	if m := r.e.marketView(stale); m.Index5mChange != 0 || !m.Stale {
		t.Fatalf("%+v", m)
	}
	r.e.OnSnapshot(ctxb, SnapshotMetaPayload{})
	if ex := r.exits(); len(ex) != 1 || ex[0].Trigger != risk.ExitIndexPlunge {
		t.Fatalf("fresh plunge must exit: %+v", ex)
	}
}

func TestStaleMarketStateStopsAutoBuysOnly(t *testing.T) {
	r := newRig(t, nil)
	r.clock = t0.Add(4 * time.Hour)
	r.account(1_000_000, 900_000, holding(1000, 10))
	r.q.m["000001.SZ"] = r.snap(10)
	if d, _ := r.e.Check(ctxb, buy("auto", 100)); d.Approved || d.Rule != "R15" {
		t.Fatalf("%+v", d)
	}
	if d, _ := r.e.Check(ctxb, sellOrder("stop", risk.Watch, 1000)); !d.Approved {
		t.Fatal("stop must pass", d.Reason)
	}
	r = newRig(t, nil)
	r.clock = t0.Add(4 * time.Hour)
	r.account(1_000_000, 900_000)
	r.q.m["000001.SZ"] = r.snap(10)
	manual := buy("manual", 5000)
	manual.Source, manual.Operator = risk.Manual, "owner"
	// 人工单放行但按缺失系数 0.5 降仓：单票 5% × 0.5 × 100 万 = 2.5 万。
	if d, _ := r.e.Check(ctxb, manual); !d.Approved || d.Volume != 2500 {
		t.Fatalf("%+v", d)
	}
}

func TestMarketAgeSkipsNoonBreak(t *testing.T) {
	if a := marketAge(at(9, 11, 29, 30), at(9, 13, 0, 30)); a != time.Minute {
		t.Fatal(a)
	}
	if a := marketAge(at(9, 10, 0, 0), at(9, 10, 3, 0)); a != 3*time.Minute {
		t.Fatal(a)
	}
}

func TestLiveConfirmDoesNotCountItself(t *testing.T) {
	r := liveRig(t)
	r.bookState(t, risk.LIVE, 1_000_000, nil, holding(1000, 10))
	s := sellOrder("live-sell", risk.Watch, 1000)
	s.Account = risk.LIVE
	if d, _ := r.e.Check(ctxb, s); !d.Approved {
		t.Fatal(d.Reason)
	}
	r.clock = r.clock.Add(10 * time.Second)
	r.q.m["000001.SZ"] = r.snap(10)
	pendingSell := risk.OpenOrder{ClientID: "live-sell", Symbol: "000001.SZ", Side: risk.Sell, Price: 10, Volume: 1000}
	r.bookState(t, risk.LIVE, 1_000_000, []risk.OpenOrder{pendingSell}, holding(1000, 10))
	if d, _ := r.e.Check(ctxb, s); !d.Approved || d.Volume != 1000 {
		t.Fatalf("own pending sell counted against itself: %s", d.Reason)
	}
	other := s
	other.ClientID = "another-sell"
	if d, _ := r.e.Check(ctxb, other); d.Approved || d.Rule != "R06" {
		t.Fatalf("another order must still see the frozen shares: %+v", d)
	}

	r = liveRig(t)
	r.bookState(t, risk.LIVE, 1_000_000, nil)
	b := buy("live-buy", 4000)
	b.Account = risk.LIVE
	if d, _ := r.e.Check(ctxb, b); !d.Approved || d.Volume != 4000 {
		t.Fatalf("%+v", d)
	}
	r.clock = r.clock.Add(10 * time.Second)
	r.q.m["000001.SZ"] = r.snap(10)
	r.bookState(t, risk.LIVE, 1_000_000, []risk.OpenOrder{{ClientID: "live-buy", Symbol: "000001.SZ", Side: risk.Buy, Price: 10, Volume: 4000}})
	if d, _ := r.e.Check(ctxb, b); !d.Approved || d.Volume != 4000 {
		t.Fatalf("confirm shrank the order by its own reserve: %+v", d)
	}
	if n := r.e.State().BuysToday; n != 1 {
		t.Fatal("one order counted twice", n)
	}
	if _, _, orders, _ := r.e.rates[risk.LIVE].ComplianceCounts(r.clock); orders != 1 {
		t.Fatal("one order counted twice in R14", orders)
	}
}

func TestClientIDCannotBeReusedForAnotherOrder(t *testing.T) {
	r := newRig(t, nil)
	r.account(1_000_000, 900_000)
	if d, _ := r.e.Check(ctxb, buy("same", 2000)); !d.Approved {
		t.Fatal(d.Reason)
	}
	if d, _ := r.e.Check(ctxb, buy("same", 100)); d.Approved || d.Rule != risk.RuleInvalid {
		t.Fatalf("%+v", d)
	}
	// 超时重试：同参数再来一次，仍放行且只占一份。
	if d, _ := r.e.Check(ctxb, buy("same", 2000)); !d.Approved || d.Volume != 2000 {
		t.Fatalf("%+v", d)
	}
	if got := r.e.reservations["same"].Amount; got != 20_000 || r.e.State().BuysToday != 1 {
		t.Fatal(got, r.e.State().BuysToday)
	}
}

func TestTradeCancelReportsReachCancelRatio(t *testing.T) {
	r := newRig(t, nil)
	report := func(id, status, reason string) {
		var p OrderActionPayload
		raw := `{"client_order_id":"` + id + `","book":"paper","symbol":"000001.SZ","side":"buy","status":"` + status + `","price":10,"volume":100,"filled":0,"reason":"` + reason + `"}`
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			t.Fatal(err)
		}
		r.e.OnOrderAction(p)
	}
	report("a", "submitted", "")
	report("a", "cancelled", "已撤")
	report("a", "cancelled", "已撤") // 重投
	report("b", "cancelled", "确认超时作废")
	report("c", "filled", "")
	if _, _, _, n := r.e.rates[risk.SIM].ComplianceCounts(r.clock); n != 1 {
		t.Fatal("want one real cancel, got", n)
	}
}

func TestCancelRatioAndSpeedCapNeverBlockStops(t *testing.T) {
	r := newRig(t, nil)
	r.e.rates[risk.SIM].Restore(r.clock, 20, 9)
	for i := 0; i < 8; i++ { // 同一秒已有 8 笔，超过内部上限 5
		r.e.rates[risk.SIM].RecordResubmit(r.clock)
	}
	r.account(1_000_000, 500_000, holding(1000, 10))
	if d, _ := r.e.Check(ctxb, buy("open", 100)); d.Approved || d.Rule != "R14" {
		t.Fatalf("%+v", d)
	}
	if d, _ := r.e.Check(ctxb, sellOrder("stop", risk.Watch, 1000)); !d.Approved {
		t.Fatal(d.Reason)
	}
	// 高频认定线仍是硬约束。
	r.e.rates[risk.SIM].Restore(r.clock, risk.HFTPerDay, 0)
	if d, _ := r.e.Check(ctxb, sellOrder("stop-2", risk.Watch, 100)); d.Approved {
		t.Fatal("HFT threshold must hold")
	}
}

func TestApprovedSellsReserveShares(t *testing.T) {
	r := newRig(t, nil)
	r.account(1_000_000, 500_000, holding(1000, 10))
	if d, _ := r.e.Check(ctxb, sellOrder("s1", risk.Watch, 1000)); !d.Approved {
		t.Fatal(d.Reason)
	}
	if d, _ := r.e.Check(ctxb, sellOrder("s2", risk.Auto, 1000)); d.Approved || d.Rule != "R06" {
		t.Fatalf("oversold: %+v", d)
	}
	// 丢失的卖单预留过了 TTL 就不能再挡止损。
	r.clock = r.clock.Add(61 * time.Second)
	r.q.m["000001.SZ"] = r.snap(10)
	r.account(1_000_000, 500_000, holding(1000, 10))
	if d, _ := r.e.Check(ctxb, sellOrder("s3", risk.Watch, 1000)); !d.Approved {
		t.Fatal(d.Reason)
	}
	r = newRig(t, nil)
	r.account(1_000_000, 500_000, holding(1000, 10))
	if d, _ := r.e.Check(ctxb, buy("b1", 1000)); !d.Approved {
		t.Fatal(d.Reason)
	}
	if d, _ := r.e.Check(ctxb, sellOrder("s4", risk.Auto, 1000)); d.Approved || d.Rule != "R13" {
		t.Fatalf("self trade against an approved buy: %+v", d)
	}
}

func TestTrailingHighSurvivesNightAndRestart(t *testing.T) {
	r := newRig(t, nil)
	r.account(1_000_000, 500_000, holding(1000, 10))
	r.q.m["000001.SZ"] = r.snap(10.95)
	r.e.OnSnapshot(ctxb, SnapshotMetaPayload{})
	r.clock = at(12, 10, 0, 0)
	r.account(1_000_000, 500_000, holding(1000, 10))
	r.q.m["000001.SZ"] = r.snap(10.40)
	r.e.OnSnapshot(ctxb, SnapshotMetaPayload{})
	if ex := r.exits(); len(ex) != 1 || ex[0].Trigger != risk.ExitTrailing {
		t.Fatalf("10.95 → 10.40 is a 5%% drawdown: %+v", ex)
	}

	// 重启：由成交和日线还原 8 日买入、9 日冲高 10.95。
	repo := &fakeRepo{mode: risk.L1, haveMode: true, history: map[string]HoldingHistory{"000001.SZ": {
		Fills: []HoldingFill{{At: at(8, 10, 0, 0), Side: risk.Buy, Qty: 1000, Price: 10}},
		Bars: []HoldingBar{
			{Day: at(8, 0, 0, 0), High: 12, Close: 10.1, PreClose: 9.9}, // 买入当日的高点可能在买入之前，不计
			{Day: at(9, 0, 0, 0), High: 10.95, Close: 10.8, PreClose: 10.1},
		},
	}}}
	r = newRig(t, repo)
	r.clock = at(12, 10, 0, 0)
	r.account(1_000_000, 500_000, holding(1000, 10))
	r.e.refreshAnchors(ctxb)
	r.q.m["000001.SZ"] = r.snap(10.40)
	r.e.OnSnapshot(ctxb, SnapshotMetaPayload{})
	if ex := r.exits(); len(ex) != 1 || ex[0].Trigger != risk.ExitTrailing || !strings.Contains(ex[0].Note, "10.95") {
		t.Fatalf("%+v", ex)
	}
}

func TestRestartKeepsReservationsAndCounters(t *testing.T) {
	r := newRig(t, nil)
	r.account(1_000_000, 50_100)
	if d, _ := r.e.Check(ctxb, buy("a", 5000)); !d.Approved || d.Volume != 5000 {
		t.Fatalf("%+v", d)
	}
	o := buy("a", 5000)
	r.repo.snapshots = []accountstate.Snapshot{r.e.accountStates[risk.SIM]}
	r.repo.day = DayState{
		Buys:    map[risk.AccountType]int{risk.SIM: 1},
		Orders:  []ApprovedOrder{{Order: o, Volume: 5000, At: r.clock}, {Order: o, Volume: 5000, At: r.clock}},
		Cancels: map[risk.AccountType]int{risk.SIM: 3},
	}
	restarted := newRig(t, r.repo)
	if d, _ := restarted.e.Check(ctxb, buy("b", 5000)); d.Approved {
		t.Fatalf("cash 50100 already reserved for a, single cap 50000: %+v", d)
	}
	_, today, orders, cancels := restarted.e.rates[risk.SIM].ComplianceCounts(r.clock)
	if today != 4 || orders != 1 || cancels != 3 {
		t.Fatal(today, orders, cancels)
	}
}

func TestAbandonedBuyReservationNeedsLedgerEvidence(t *testing.T) {
	r := newRig(t, nil)
	r.account(1_000_000, 900_000)
	if d, _ := r.e.Check(ctxb, buy("lost", 100)); !d.Approved {
		t.Fatal(d.Reason)
	}
	r.clock = r.clock.Add(6 * time.Minute)
	r.e.Tick(ctxb) // 只有时间流逝，没有新快照
	if _, ok := r.e.reservations["lost"]; !ok {
		t.Fatal("elapsed time alone is not evidence")
	}
	r.account(1_000_000, 900_000)
	r.e.Tick(ctxb)
	if _, ok := r.e.reservations["lost"]; ok {
		t.Fatal("ledger formed 6 minutes later still lacks the order")
	}
	if len(r.repo.alerts) != 1 || !strings.Contains(r.repo.alerts[0], "lost") {
		t.Fatal(r.repo.alerts)
	}
}

func TestBlacklistAcceptsCommonSpellings(t *testing.T) {
	for _, v := range []string{"000001.SZ", "000001", "sz000001", "SZSE.000001", "600519.SH，000001.sz", "600519、000001", "600519\n000001"} {
		r := newRig(t, &fakeRepo{mode: risk.L1, haveMode: true, params: map[string]string{"risk.blacklist": v}})
		r.account(1_000_000, 500_000)
		if d, _ := r.e.Check(ctxb, buy("b", 100)); d.Approved || d.Rule != "R03" {
			t.Errorf("blacklist %q ignored", v)
		}
	}
	r := newRig(t, nil)
	if _, err := r.e.UpdateParam(ctxb, "risk.blacklist", "000001,平安银行", "owner"); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "平安银行") {
		t.Fatal(err)
	}
}

func TestStopsResumeAfterQuoteGapButNotAfterOtherKills(t *testing.T) {
	r := newRig(t, nil)
	r.account(1_000_000, 500_000, holding(1000, 10))
	r.e.Tick(ctxb)
	r.clock = r.clock.Add(32 * time.Second)
	r.e.Tick(ctxb)
	if st := r.e.State(); !st.Kill.Active || st.Kill.Source != risk.KillFromMarket {
		t.Fatalf("%+v", st.Kill)
	}
	stop := sellOrder("stop", risk.Watch, 1000)
	stop.Price = 9.29
	if d, _ := r.e.Check(ctxb, stop); d.Approved || d.Rule != "R02" {
		t.Fatalf("no price, no stop: %+v", d)
	}
	r.q.m["000001.SZ"] = r.snap(9.3)
	r.account(1_000_000, 500_000, holding(1000, 10))
	r.clock = r.clock.Add(time.Second)
	if d, _ := r.e.Check(ctxb, stop); !d.Approved {
		t.Fatal(d.Reason)
	}
	open := buy("open", 100)
	if d, _ := r.e.Check(ctxb, open); d.Approved || d.Rule != "R01" {
		t.Fatalf("%+v", d)
	}
	for _, src := range []string{risk.KillFromClient, risk.KillFromReconcile, risk.KillFromTerminal} {
		r := newRig(t, nil)
		r.account(1_000_000, 500_000, holding(1000, 10))
		if _, err := r.e.TriggerKill(ctxb, src, "x", "owner"); err != nil {
			t.Fatal(err)
		}
		if d, _ := r.e.Check(ctxb, sellOrder("stop", risk.Watch, 1000)); d.Approved {
			t.Fatal(src, "must stop automatic orders")
		}
		r.e.Tick(ctxb)
		if len(r.repo.alerts) != 1 || !strings.Contains(r.repo.alerts[0], "保护性卖单") {
			t.Fatal("a blocked stop must alert", r.repo.alerts)
		}
	}
	// L1 不授权实盘，急停来自行情也不例外。
	r = newRig(t, nil)
	r.bookState(t, risk.LIVE, 1_000_000, nil, holding(1000, 10))
	if _, err := r.e.TriggerKill(ctxb, risk.KillFromMarket, "x", ""); err != nil {
		t.Fatal(err)
	}
	live := sellOrder("live", risk.Watch, 1000)
	live.Account = risk.LIVE
	if d, _ := r.e.Check(ctxb, live); d.Approved {
		t.Fatal("live was not authorized before the kill")
	}
}

// 10 送 10：昨收 10.00，今天前收盘 5.00，账本仍是 5000 股成本 10 元。
func exRightsRig(t *testing.T) *rig {
	r := newRig(t, nil)
	r.e.ref["000001.SZ"] = RefInfo{PrevAmount: 3e8, PrevClose: 10, PrevDay: at(8, 0, 0, 0)}
	return r
}

func exQuote(r *rig, last float64) Snapshot {
	return Snapshot{Symbol: "000001.SZ", Time: r.clock, AsOf: r.clock, PreClose: 5, Last: last, Bid1: last - 0.01, Ask1: last, Amount: 3e8}
}

func TestExRightsIsNeitherLossNorStop(t *testing.T) {
	r := exRightsRig(t)
	h := holding(5000, 10)
	h.MarketValue = 25_000
	r.q.m["000001.SZ"] = exQuote(r, 5)
	r.account(975_000, 900_000, h) // 日初 100 万，市值少掉的 2.5 万全部来自除权
	r.e.OnSnapshot(ctxb, SnapshotMetaPayload{})
	if why := r.e.State().Breakers["SIM"]; why != "" {
		t.Fatal("ex-rights latched the loss breaker", why)
	}
	if ex := r.exits(); len(ex) != 0 {
		t.Fatalf("ex-rights sold the holding: %+v", ex)
	}
	r.e.Tick(ctxb)
	if len(r.repo.alerts) != 1 || !strings.Contains(r.repo.alerts[0], "已除权") {
		t.Fatal(r.repo.alerts)
	}
	// 折算后的止损仍在：成本 5.00，-5% 即 4.75。
	r.q.m["000001.SZ"] = exQuote(r, 4.7)
	r.e.OnSnapshot(ctxb, SnapshotMetaPayload{})
	if ex := r.exits(); len(ex) != 1 || ex[0].Trigger != risk.ExitStopLoss {
		t.Fatalf("%+v", ex)
	}

	// 真实亏损照常熔断：同一天另亏 2.1%。
	r = exRightsRig(t)
	r.q.m["000001.SZ"] = exQuote(r, 5)
	h.MarketValue = 25_000
	r.account(954_000, 900_000, h)
	if r.e.State().Breakers["SIM"] == "" {
		t.Fatal("real loss on top of ex-rights must latch")
	}
}

func TestLedgerAdjustedForExRightsIsNotScaledTwice(t *testing.T) {
	r := exRightsRig(t)
	r.repo.history = map[string]HoldingHistory{"000001.SZ": {
		Fills: []HoldingFill{{At: at(8, 10, 0, 0), Side: risk.Buy, Qty: 5000, Price: 10}},
		Bars:  []HoldingBar{{Day: at(8, 0, 0, 0), High: 10.2, Close: 10, PreClose: 10}},
	}}
	r.account(1_000_000, 900_000, holding(10_000, 5)) // 账本已调成 1 万股、成本 5 元
	r.e.refreshAnchors(ctxb)
	r.q.m["000001.SZ"] = exQuote(r, 4.7)
	r.e.OnSnapshot(ctxb, SnapshotMetaPayload{})
	if ex := r.exits(); len(ex) != 1 || ex[0].Trigger != risk.ExitStopLoss {
		t.Fatalf("real 6%% loss must stop: %+v", ex)
	}
}

func TestReplayHoldingRestatesAcrossExDates(t *testing.T) {
	h := HoldingHistory{
		Fills: []HoldingFill{
			{At: at(8, 10, 0, 0), Side: risk.Buy, Qty: 1000, Price: 10},
			{At: at(12, 10, 0, 0), Side: risk.Buy, Qty: 1000, Price: 5.2},
			{At: at(13, 10, 0, 0), Side: risk.Sell, Qty: 500, Price: 5.4},
		},
		Bars: []HoldingBar{
			{Day: at(8, 0, 0, 0), High: 10.5, Close: 10, PreClose: 9.8},
			{Day: at(9, 0, 0, 0), High: 11, Close: 10.4, PreClose: 10},
			{Day: at(12, 0, 0, 0), High: 5.6, Close: 5.3, PreClose: 5.2}, // 除权 10.4 → 5.2
		},
	}
	a, ok := replayHolding(h, tradecal.Default.PrevOpen)
	if !ok || math.Abs(a.raw-7.6) > 1e-9 || math.Abs(a.adj-5.1) > 1e-9 || math.Abs(a.high-5.6) > 1e-9 {
		t.Fatalf("%+v %v", a, ok)
	}
	// 缺一根日线时前收与上一根收盘不可比，不判除权。
	h.Bars = append(h.Bars[:1:1], h.Bars[2])
	if a, _ := replayHolding(h, tradecal.Default.PrevOpen); math.Abs(a.adj-a.raw) > 1e-9 {
		t.Fatalf("gap mistaken for ex-rights: %+v", a)
	}
}

func TestUnknownSecurityCannotBeBought(t *testing.T) {
	r := newRig(t, nil)
	r.e.ref = map[string]RefInfo{}
	r.account(1_000_000, 500_000, holding(1000, 10))
	if d, _ := r.e.Check(ctxb, buy("a", 100)); d.Approved || d.Rule != "R03" {
		t.Fatalf("%+v", d)
	}
	if d, _ := r.e.Check(ctxb, sellOrder("s", risk.Watch, 1000)); !d.Approved {
		t.Fatal(d.Reason)
	}
}

func TestConfigReadFailureKeepsStops(t *testing.T) {
	r := newRig(t, nil)
	r.account(1_000_000, 500_000, holding(1000, 10))
	r.e.repo = &configRepoFixture{fakeRepo: r.repo, snapshot: params.Snapshot{}, loadErr: errors.New("db down")}
	if r.e.ReloadConfig(ctxb) == nil {
		t.Fatal("must report")
	}
	if d, _ := r.e.Check(ctxb, buy("b", 100)); d.Approved {
		t.Fatal("no config, no new risk")
	}
	if d, _ := r.e.Check(ctxb, sellOrder("s", risk.Watch, 1000)); !d.Approved {
		t.Fatal("a database hiccup must not disable stops", d.Reason)
	}
}

func TestLimitsPanelFollowsManualRiskLevel(t *testing.T) {
	r := newRig(t, &fakeRepo{mode: risk.L1, haveMode: true, params: map[string]string{"risk.risk_level": "2"}})
	r.account(1_000_000, 900_000)
	if it := findLimit(r.e.Limits("SIM"), "risk.max_total_pct"); math.Abs(it.Limit-320_000) > 0.01 {
		t.Fatal(it.Limit)
	}
}

func TestAlertIgnoresStaleQuote(t *testing.T) {
	now := t0
	store := newFakeAlertStore(seedRule(t, "a1", "000001.SZ", alert.Below, 9.5))
	q := &fakeQuotes{m: map[string]Snapshot{"000001.SZ": {Symbol: "000001.SZ", Last: 9.4, Time: now.Add(-72 * time.Hour), AsOf: now}}}
	newAlertCenter(store, q, &now).Tick(ctxb)
	if len(store.fires) != 0 {
		t.Fatal("fired on a three-day-old price")
	}
}

// 账本今天已按除权调过，即使没有持仓锚（例如历史没读到）也不能再折一遍，否则止损线会从 4.75 掉到 2.38。
func TestAdjustedFlagStopsSecondRestatement(t *testing.T) {
	r := exRightsRig(t)
	h := holding(10_000, 5)
	h.ExAdjusted = true
	r.account(1_000_000, 900_000, h)
	r.q.m["000001.SZ"] = exQuote(r, 4.7)
	r.e.OnSnapshot(ctxb, SnapshotMetaPayload{})
	if ex := r.exits(); len(ex) != 1 || ex[0].Trigger != risk.ExitStopLoss {
		t.Fatalf("%+v", ex)
	}
	if len(r.repo.alerts) != 0 {
		t.Fatalf("账本已调整就不该再提示未调整：%v", r.repo.alerts)
	}
}

func TestReplayHoldingCountsBookedBonusShares(t *testing.T) {
	h := HoldingHistory{
		Fills: []HoldingFill{
			{At: at(8, 10, 0, 0), Side: risk.Buy, Qty: 1000, Price: 10},
			{At: at(12, 0, 0, 0), Qty: 1000, Bonus: true},
			{At: at(12, 10, 0, 0), Side: risk.Sell, Qty: 1500, Price: 5.4},
		},
		Bars: []HoldingBar{
			{Day: at(8, 0, 0, 0), High: 10.5, Close: 10, PreClose: 9.8},
			{Day: at(9, 0, 0, 0), High: 11, Close: 10.4, PreClose: 10},
			{Day: at(12, 0, 0, 0), High: 5.6, Close: 5.3, PreClose: 5.2},
		},
	}
	if a, ok := replayHolding(h, tradecal.Default.PrevOpen); !ok || math.Abs(a.adj-5) > 1e-9 {
		t.Fatalf("还剩 500 股，持仓锚不能被清掉：%+v %v", a, ok)
	}
}
