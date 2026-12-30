package biz

import (
	"context"
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	"server/pkg/brokerif/remote"
	"server/pkg/events"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

func decAt(d, h, m int) time.Time {
	return time.Date(2026, 12, d, h, m, 0, 0, tradecal.Shanghai())
}

func acceptingBroker() *fakeFileBroker {
	return &fakeFileBroker{receipt: remote.Receipt{State: "FILE_PUBLISHED"}}
}

func seedHolding(mem *MemStore, sym string, qty, avail int) {
	mem.pos[BookLive+"|"+sym] = Position{Book: BookLive, Symbol: sym, Quantity: qty, Available: avail, AvgCost: 10, LastPrice: 9}
}

func riskExit(id string, volume int) PlaceRequest {
	return PlaceRequest{ClientOrderID: id, Account: "LIVE", Symbol: "600519.SH", Side: "sell", Price: 9, Volume: volume, Source: "watch", Operator: "risk", ForceExit: true}
}

func criticalTitles(mem *MemStore) map[string]int {
	out := map[string]int{}
	for _, ev := range mem.Events() {
		if p, ok := ev.Payload.(map[string]any); ok && ev.Subject == events.SubjectNotifyRequest && p["level"] == "critical" {
			out[fmt.Sprint(p["title"])]++
		}
	}
	return out
}

func TestConfirmRechecksGatesRevokedDuringWindow(t *testing.T) {
	ctx := context.Background()
	cases := map[string]func(*Engine, *MemStore){
		"grant revoked": func(e *Engine, _ *MemStore) { e.SetLiveEnabled(false) },
		"open halted": func(_ *Engine, mem *MemStore) {
			c := mem.cash[BookLive]
			c.OpenHalted = true
			mem.cash[BookLive] = c
		},
		"L0": func(e *Engine, _ *MemStore) {
			a := e.HITL().GetAutonomy()
			a.Level = AutonomyL0
			if _, err := e.HITL().SetAutonomy(ctx, a, "ada", ""); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, revoke := range cases {
		for _, viaSweep := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/sweep=%v", name, viaSweep), func(t *testing.T) {
				b := acceptingBroker()
				e, mem := newLiveEngine(t, b, decAt(24, 10, 0))
				placeLiveManual(t, e, "c1", "600519.SH", 10, 100)
				revoke(e, mem)
				if viaSweep {
					if err := e.ExpireConfirms(ctx); err != nil {
						t.Fatal(err)
					}
				} else if _, err := e.Confirm(ctx, "c1"); !errors.Is(err, ErrInvalid) {
					t.Fatalf("confirm err = %v, want ErrInvalid", err)
				}
				if o := keptOrder(t, mem, "c1"); o.Status != StatusCancelled {
					t.Fatalf("pending order must be voided, got %s", o.Status)
				}
				if b.submitCount() != 0 {
					t.Fatalf("order reached broker after revoke: %d", b.submitCount())
				}
			})
		}
	}
}

func TestOpenHaltDoesNotVoidPendingSell(t *testing.T) {
	b := acceptingBroker()
	e, mem := newLiveEngine(t, b, decAt(24, 10, 0))
	seedHolding(mem, "600519.SH", 1000, 1000)
	ctx := context.Background()
	if _, err := e.Place(ctx, riskExit("x1", 1000)); err != nil {
		t.Fatal(err)
	}
	c := mem.cash[BookLive]
	c.OpenHalted = true
	mem.cash[BookLive] = c
	if o, err := e.Confirm(ctx, "x1"); err != nil || o.Status != StatusSubmitted || b.submitCount() != 1 {
		t.Fatalf("halt only stops opening: %+v %v", o, err)
	}
}

func TestConfirmNeverReroutesToOtherChannel(t *testing.T) {
	q, em := &captureQMTSubmitter{}, acceptingBroker()
	up := true
	e, mem := newLiveEngine(t, nil, decAt(24, 10, 0))
	e.AttachLiveBroker(&FallbackLiveBroker{Primary: NewQMTLiveBroker(q), PrimaryReady: func() bool { return up }, Fallback: NewEMFileLiveBroker(em)})
	verifyTestChannel(t, e)
	placeLiveManual(t, e, "d1", "600519.SH", 10, 100)
	up = false
	if _, err := e.Confirm(context.Background(), "d1"); err == nil {
		t.Fatal("confirm must refuse while the bound channel is down")
	}
	if o := keptOrder(t, mem, "d1"); o.Status != StatusPending || em.submitCount() != 0 {
		t.Fatalf("order leaked to another account: %+v emfile=%d", o, em.submitCount())
	}
	up = true
	verifyTestChannel(t, e)
	if o, err := e.Confirm(context.Background(), "d1"); err != nil || o.Channel != ChannelQMT || len(q.orders) != 1 {
		t.Fatalf("recovered channel must accept the confirm: %+v %v", o, err)
	}
}

// persistentStore 让人机协同审计像生产库一样跨引擎实例保留。
type persistentStore struct {
	*MemStore
	*MemOverrideStore
}

func TestAutonomySurvivesRestart(t *testing.T) {
	ctx := context.Background()
	store := persistentStore{NewMemStore(), NewMemOverrideStore()}
	e := NewEngine(store, allow{}, Settings{}, log.DefaultLogger)
	c := e.HITL().GetAutonomy()
	c.Level, c.MacroMaxPos, c.BannedSectors, c.LargeOrderNotional = AutonomyL0, 0, []string{"地产"}, 50_000
	if _, err := e.HITL().SetAutonomy(ctx, c, "ada", "stop"); err != nil {
		t.Fatal(err)
	}
	got := NewEngine(store, allow{}, Settings{}, log.DefaultLogger).HITL().GetAutonomy()
	if got.Level != AutonomyL0 || got.MacroMaxPos != 0 || len(got.BannedSectors) != 1 || got.LargeOrderNotional != 50_000 || got.UpdatedBy != "ada" {
		t.Fatalf("autonomy lost on restart: %+v", got)
	}
}

type brokenOverrideStore struct {
	*MemStore
	*MemOverrideStore
	fail bool
}

func (s *brokenOverrideStore) ListOverrides(ctx context.Context, f OverrideAlphaFilter) ([]OverrideLogEntry, error) {
	if s.fail {
		return nil, errors.New("db down")
	}
	return s.MemOverrideStore.ListOverrides(ctx, f)
}

func TestUnreadableAutonomyFailsClosedThenRecovers(t *testing.T) {
	s := &brokenOverrideStore{MemStore: NewMemStore(), MemOverrideStore: NewMemOverrideStore(), fail: true}
	e := NewEngine(s, allow{}, Settings{}, log.DefaultLogger)
	if got := e.HITL().GetAutonomy().Level; got != AutonomyL0 {
		t.Fatalf("unknown autonomy must stop orders, got %s", got)
	}
	s.fail = false
	if err := e.ExpireConfirms(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := e.HITL().GetAutonomy().Level; got != AutonomyL1 {
		t.Fatalf("default level not restored: %s", got)
	}
}

func liveFrame(at time.Time, orders []BrokerOrderReport, execs []BrokerExecution) BrokerReport {
	rep := BrokerReport{Account: "A1", AsOf: at}
	rep.Orders.Ready, rep.Executions.Ready = true, true
	rep.Orders.Records, rep.Executions.Records = orders, execs
	return rep
}

func TestLiveStopLossChaseInheritsConfirmAndWaitsForFills(t *testing.T) {
	b := acceptingBroker()
	now := decAt(24, 10, 0)
	e, mem := newLiveEngine(t, b, now)
	e.now = func() time.Time { return now }
	ctx := context.Background()
	seedHolding(mem, "600519.SH", 2000, 2000)
	if _, err := e.Place(ctx, riskExit("x1", 1000)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Confirm(ctx, "x1"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(61 * time.Second)
	verifyTestChannel(t, e)
	if err := e.SweepWorking(ctx); err != nil {
		t.Fatal(err)
	}
	cancelled := []BrokerOrderReport{{SID: "x1", Symbol: "600519.SH", Side: "sell", State: "CANCELLED", Price: 9, Volume: 1000, Filled: 400}}
	// 柜台已撤、已成 400，但成交明细还没到：不能按 0 成交追 1000 股。
	out, err := e.ApplyBrokerReport(ctx, liveFrame(now, cancelled, nil))
	if err != nil || out.FillsLagging != 1 {
		t.Fatalf("lagging frame: %+v %v", out, err)
	}
	if _, ok, _ := mem.LoadOrder(ctx, "x1#1"); ok || keptOrder(t, mem, "x1").Status != StatusCancelling {
		t.Fatal("chased before fills were known")
	}
	fills := []BrokerExecution{{SID: "x1", ExecID: "7", Symbol: "600519.SH", Side: "sell", Kind: "FILL", Qty: 400, Price: 9}}
	if _, err := e.ApplyBrokerReport(ctx, liveFrame(now, cancelled, fills)); err != nil {
		t.Fatal(err)
	}
	child := keptOrder(t, mem, "x1#1")
	if child.Status != StatusSubmitted || child.Volume != 600 || child.Price != 8.99 {
		t.Fatalf("child = %+v, want submitted 600@8.99", child)
	}
	if b.submitCount() != 2 {
		t.Fatalf("child not sent to broker: %d", b.submitCount())
	}
}

func TestLiveBuyChaseStillNeedsConfirm(t *testing.T) {
	b := acceptingBroker()
	now := decAt(24, 10, 0)
	e, mem := newLiveEngine(t, b, now)
	e.now = func() time.Time { return now }
	mem.orders["w1"] = Order{ClientOrderID: "w1", Book: BookLive, Channel: ChannelEMFile, Symbol: "600519.SH", Side: "buy", Status: StatusCancelled, Volume: 100, Price: 10, Source: "watch", CreatedAt: now}
	child, created, err := e.OnChaseCancelConfirmed(context.Background(), "w1")
	if err != nil || !created || child.Status != StatusPending || b.submitCount() != 0 {
		t.Fatalf("buy chase must wait for a human: %+v %v %v", child, created, err)
	}
}

func TestLiveCancelBacksOffAndRecoversFromBrokerRejection(t *testing.T) {
	b := acceptingBroker()
	base := decAt(24, 10, 0)
	now := base
	e, mem := newLiveEngine(t, b, base)
	e.now = func() time.Time { return now }
	ctx := context.Background()
	mem.orders["w1"] = Order{ClientOrderID: "w1", Book: BookLive, Channel: ChannelEMFile, Symbol: "600519.SH", Side: "sell", Status: StatusSubmitted, Volume: 100, Price: 9, Source: "watch", Operator: "risk", CreatedAt: base}
	b.err = errors.New("broker remote: CANCEL_REQUIRES_CURRENT_ORDER_EVIDENCE (HTTP 409)")
	now = base.Add(61 * time.Second)
	for i := 0; i < 20; i++ { // 10 秒内 20 拍
		if err := e.SweepWorking(ctx); err != nil {
			t.Fatal(err)
		}
		now = now.Add(500 * time.Millisecond)
	}
	if n := b.cancelCount(); n != 2 {
		t.Fatalf("cancels in 10s = %d, want 2 (t=0, t=5s)", n)
	}
	b.err = nil
	now = now.Add(time.Minute)
	if err := e.SweepWorking(ctx); err != nil {
		t.Fatal(err)
	}
	if keptOrder(t, mem, "w1").Status != StatusCancelling {
		t.Fatal("cancel not accepted")
	}
	working := []BrokerOrderReport{{SID: "w1", Symbol: "600519.SH", Side: "sell", State: "ACKNOWLEDGED", Volume: 100, Price: 9}}
	rejected := []BrokerExecution{{SID: "w1", Kind: "CANCEL_REJECTED"}}
	for i := 0; i < 2; i++ { // 同一条拒撤回报重放不得重复处理
		if _, err := e.ApplyBrokerReport(ctx, liveFrame(now, working, rejected)); err != nil {
			t.Fatal(err)
		}
	}
	if o := keptOrder(t, mem, "w1"); o.Status != StatusSubmitted {
		t.Fatalf("rejected cancel must return to working: %+v", o)
	}
	first := b.cancels[len(b.cancels)-1][0]
	now = now.Add(time.Minute)
	if err := e.SweepWorking(ctx); err != nil {
		t.Fatal(err)
	}
	if last := b.cancels[len(b.cancels)-1][0]; last == first {
		t.Fatalf("retry reused transport id %q; the gateway would dedupe it and never cancel", last)
	}
	// 撤单石沉大海：30 秒后柜台仍报有效，也要恢复。
	now = now.Add(31 * time.Second)
	if _, err := e.ApplyBrokerReport(ctx, liveFrame(now, working, rejected)); err != nil {
		t.Fatal(err)
	}
	if o := keptOrder(t, mem, "w1"); o.Status != StatusSubmitted {
		t.Fatalf("stalled cancel stuck: %+v", o)
	}
}

func TestManualCancelIsNotChased(t *testing.T) {
	b := acceptingBroker()
	now := decAt(24, 10, 0)
	e, mem := newLiveEngine(t, b, now)
	e.now = func() time.Time { return now }
	ctx := context.Background()
	mem.orders["w1"] = Order{ClientOrderID: "w1", Book: BookLive, Channel: ChannelEMFile, Symbol: "600519.SH", Side: "sell", Status: StatusCancelling, Volume: 100, Price: 9, Source: "watch", Operator: "risk", CreatedAt: now}
	if _, err := e.Cancel(ctx, "w1"); err != nil {
		t.Fatalf("operator must be able to re-cancel a stuck order: %v", err)
	}
	rows := []BrokerOrderReport{{SID: "w1", Symbol: "600519.SH", Side: "sell", State: "CANCELLED", Volume: 100, Price: 9}}
	if _, err := e.ApplyBrokerReport(ctx, liveFrame(now, rows, nil)); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := mem.LoadOrder(ctx, "w1#1"); ok || keptOrder(t, mem, "w1").Status != StatusCancelled {
		t.Fatal("system re-submitted an order the operator cancelled")
	}
}

func TestSameExecIDOnTwoOrdersBothBooked(t *testing.T) {
	e, mem := newLiveEngine(t, &fakeFileBroker{}, decAt(24, 10, 0))
	ctx := context.Background()
	for id, sym := range map[string]string{"a": "600519.SH", "b": "000001.SZ"} {
		mem.orders[id] = Order{ClientOrderID: id, Book: BookLive, Symbol: sym, Side: "buy", Status: StatusSubmitted, Volume: 100, Price: 10, CreatedAt: decAt(24, 9, 59)}
	}
	fill := func(sid, sym string) BrokerExecution {
		return BrokerExecution{SID: sid, ExecID: "10000123", Symbol: sym, Side: "buy", Kind: "FILL", Qty: 100, Price: 10}
	}
	a, b := fill("a", "600519.SH"), fill("b", "000001.SZ")
	out, err := e.ApplyBrokerReport(ctx, liveFrame(decAt(24, 10, 0), nil, []BrokerExecution{a, a, b}))
	if err != nil || out.FillsApplied != 2 || out.FillsReplayed != 1 {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	if mem.pos[BookLive+"|000001.SZ"].Quantity != 100 {
		t.Fatal("second market's fill was dropped as a replay")
	}
}

func TestFeeMinimumPerOrderAndPnLIdentity(t *testing.T) {
	e, mem := newLiveEngine(t, &fakeFileBroker{}, decAt(24, 10, 0))
	ctx := context.Background()
	mem.orders["a"] = Order{ClientOrderID: "a", Book: BookLive, Symbol: "600519.SH", Side: "buy", Status: StatusSubmitted, Volume: 1000, Price: 10, CreatedAt: decAt(24, 9, 59)}
	var execs []BrokerExecution
	for i := 0; i < 10; i++ {
		execs = append(execs, BrokerExecution{SID: "a", ExecID: fmt.Sprint(i), Symbol: "600519.SH", Side: "buy", Kind: "FILL", Qty: 100, Price: 10})
		if _, err := e.ApplyBrokerReport(ctx, liveFrame(decAt(24, 10, 0), nil, execs)); err != nil {
			t.Fatal(err)
		}
	}
	fees := 0.0
	for _, f := range mem.fills {
		fees += f.Fee
	}
	if math.Abs(fees-5.10) > 1e-9 {
		t.Fatalf("10 fills of one order charged %.2f, want 5.10", fees)
	}
	mem.orders["s"] = Order{ClientOrderID: "s", Book: BookLive, Symbol: "600519.SH", Side: "sell", Status: StatusSubmitted, Volume: 1000, Price: 10.01, CreatedAt: decAt(24, 9, 59)}
	if _, err := e.ApplyBrokerReport(ctx, liveFrame(decAt(24, 10, 0), nil, []BrokerExecution{{SID: "s", ExecID: "9", Symbol: "600519.SH", Side: "sell", Kind: "FILL", Qty: 1000, Price: 10.01}})); err != nil {
		t.Fatal(err)
	}
	c := mem.cash[BookLive]
	if math.Abs((c.Cash-1_000_000)-c.RealizedPnL) > 1e-6 {
		t.Fatalf("flat book: equity change %.2f != realized %.2f", c.Cash-1_000_000, c.RealizedPnL)
	}
}

func TestReconcileExplainsNormalMarketState(t *testing.T) {
	ctx := context.Background()
	run := func(t *testing.T, e *Engine, in ThreeWayReconcileInput) ThreeWayReconcileResult {
		t.Helper()
		in.Account = "LIVE"
		in.Channel = e.LiveChannelName()
		if in.AsOf.IsZero() {
			in.AsOf = e.clock()
		}
		if in.AsOf.After(e.clock()) {
			e.now = func() time.Time { return in.AsOf }
		}
		if !in.CashReady {
			cash, err := e.cash(ctx, BookLive)
			if err != nil {
				t.Fatal(err)
			}
			in.Cash.Available = cash.Cash
		}
		in.CashReady, in.PositionsReady, in.OrdersReady, in.TradesReady = true, true, true, true
		r, err := e.ReconcileThreeWay(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	at := decAt(24, 9, 31)
	t.Run("T+1 unlock next morning", func(t *testing.T) {
		e, mem := newLiveEngine(t, acceptingBroker(), at)
		seedHolding(mem, "600519.SH", 1000, 0)
		c := mem.cash[BookLive]
		c.DayStartDate = "2026-12-23"
		mem.cash[BookLive] = c
		if r := run(t, e, ThreeWayReconcileInput{PositionsReady: true, Positions: []RemotePosition{{"600519.SH", 1000, 1000}}}); !r.Matched {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("resting sell frozen at broker", func(t *testing.T) {
		e, mem := newLiveEngine(t, acceptingBroker(), at)
		seedHolding(mem, "600519.SH", 1000, 1000)
		mem.orders["s1"] = Order{ClientOrderID: "s1", Book: BookLive, Symbol: "600519.SH", Side: "sell", Status: StatusSubmitted, Volume: 600, Price: 11, CreatedAt: at}
		in := ThreeWayReconcileInput{PositionsReady: true, Positions: []RemotePosition{{"600519.SH", 1000, 400}}, OrdersReady: true,
			Orders: []BrokerOrderReport{{SID: "s1", Symbol: "600519.SH", Side: "sell", State: "ACKNOWLEDGED", Volume: 600, Price: 11}}}
		if r := run(t, e, in); !r.Matched {
			t.Fatalf("%+v", r)
		}
		in.Positions[0].Available = 300 // 多冻结 100 股就是真差异
		if r := run(t, e, in); r.Matched {
			t.Fatal("over-frozen position must not match")
		}
	})
	t.Run("snapshot older than the order", func(t *testing.T) {
		e, _ := newLiveEngine(t, acceptingBroker(), at)
		placeLiveManual(t, e, "r1", "600519.SH", 10, 100)
		if _, err := e.Confirm(ctx, "r1"); err != nil {
			t.Fatal(err)
		}
		r := run(t, e, ThreeWayReconcileInput{OrdersReady: true, AsOf: at.Add(-time.Second)})
		if r.Matched || !r.Settling || r.OpenHalted {
			t.Fatalf("fresh order must settle, not halt: %+v", r)
		}
		r = run(t, e, ThreeWayReconcileInput{OrdersReady: true, AsOf: at.Add(16 * time.Second)})
		if !r.OpenHalted || r.Settling {
			t.Fatalf("order still missing after the window must halt: %+v", r)
		}
	})
	t.Run("client commission rate differs", func(t *testing.T) {
		e, mem := newLiveEngine(t, acceptingBroker(), at)
		mem.orders["b1"] = Order{ClientOrderID: "b1", Book: BookLive, Symbol: "600519.SH", Side: "buy", Status: StatusSubmitted, Volume: 10000, Price: 10, CreatedAt: at}
		if _, err := e.ApplyBrokerReport(ctx, liveFrame(at, nil, []BrokerExecution{{SID: "b1", ExecID: "1", Symbol: "600519.SH", Side: "buy", Kind: "FILL", Qty: 10000, Price: 10}})); err != nil {
			t.Fatal(err)
		}
		// 本地万 2.5 = 26 元，柜台万 1 = 11 元。
		in := ThreeWayReconcileInput{PositionsReady: true, Positions: []RemotePosition{{"600519.SH", 10000, 0}}, OrdersReady: true, TradesReady: true, CashReady: true, Cash: BrokerCash{Available: 1_000_000 - 100_000 - 11}}
		r := run(t, e, in)
		if !r.Matched || math.Abs(r.FeeAdjustment-15) > 1e-6 || math.Abs(mem.cash[BookLive].Cash-in.Cash.Available) > 1e-6 {
			t.Fatalf("fee drift: %+v", r)
		}
		// 超过已计费用总额的差额不是费率问题：刚成交时先观察，过了时差仍在就停机。
		in.Cash.Available -= 20
		if r := run(t, e, in); r.Matched || !r.Settling {
			t.Fatalf("just after a fill the cash gap may be lag: %+v", r)
		}
		later := at.Add(20 * time.Second)
		e.now = func() time.Time { return later }
		if r := run(t, e, in); r.Matched || !r.OpenHalted {
			t.Fatalf("missing cash must halt: %+v", r)
		}
	})
}

func TestProtectiveExitNotBlockedByOneMissingAdmissionSample(t *testing.T) {
	e, mem := newLiveEngine(t, acceptingBroker(), time.Now())
	seedHolding(mem, "600519.SH", 1000, 1000)
	st := e.store.(*syntheticAdmissionStore)
	st.samples = st.samples[1:]
	ctx := context.Background()
	if o, err := e.Place(ctx, riskExit("stop", 1000)); err != nil || o.Status != StatusPending {
		t.Fatalf("stop loss blocked: %+v %v", o, err)
	}
	if o, err := e.Place(ctx, PlaceRequest{ClientOrderID: "open", Account: "LIVE", Symbol: "600519.SH", Side: "buy", Price: 10, Volume: 100}); err != nil || o.Status != StatusRejected {
		t.Fatalf("opening must still require evidence: %+v %v", o, err)
	}
	e.SetLiveEnabled(false)
	if o, _ := e.Place(ctx, riskExit("stop2", 1000)); o.Status != StatusRejected {
		t.Fatalf("revoked channel must refuse: %+v", o)
	}
	if criticalTitles(mem)["保护性卖出未执行"] != 1 {
		t.Fatalf("blocked stop loss must alert: %v", criticalTitles(mem))
	}
}

func TestSimDayOrderDoesNotFillNextMorning(t *testing.T) {
	now := decAt(23, 14, 50)
	e, mem := newEngine(t, allow{})
	e.now = func() time.Time { return now }
	mem.cash[BookPaper] = Cash{Book: BookPaper, Cash: 1e6, DayStartDate: "2026-12-23", DayStartEquity: 1e6}
	ctx := context.Background()
	if _, err := e.Place(ctx, PlaceRequest{ClientOrderID: "n1", Account: "SIM", Symbol: "600519.SH", Side: "buy", Price: 10, Volume: 100}); err != nil {
		t.Fatal(err)
	}
	now = decAt(23, 15, 6)
	if err := e.SweepWorking(ctx); err != nil {
		t.Fatal(err)
	}
	if o := keptOrder(t, mem, "n1"); o.Status != StatusCancelled {
		t.Fatalf("day order still open after close: %+v", o)
	}
	now = decAt(24, 9, 31)
	if out, err := e.ApplyBar(ctx, "SIM", "600519.SH", Quote{Time: decAt(24, 9, 30), Open: 9.5, High: 9.6, Low: 9.4, Close: 9.5, Volume: 100000, LimitUp: 11, LimitDown: 9}); err != nil || len(out) != 0 {
		t.Fatalf("overnight fill: %+v %v", out, err)
	}
}

func TestTCAEmittedOncePerOrderAndKeepsUnknownsNil(t *testing.T) {
	e, mem := newEngine(t, allow{})
	ctx := context.Background()
	q := bar()
	q.Volume = 6000
	if _, err := e.Place(ctx, PlaceRequest{ClientOrderID: "tca1", Account: "SIM", Symbol: "600519.SH", Side: "buy", Price: 10.5, Volume: 1000, Quote: &q, DecisionPrice: 10}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4 && keptOrder(t, mem, "tca1").Status != StatusFilled; i++ {
		if _, err := e.ApplyBar(ctx, "SIM", "600519.SH", q); err != nil {
			t.Fatal(err)
		}
	}
	var got []LiveTCAOrder
	for _, ev := range mem.Events() {
		if ev.Subject == SubjectTradeExecutionTCA {
			got = append(got, ev.Payload.(LiveTCAOrder))
		}
	}
	if len(got) != 1 || got[0].FilledQty != 1000 || *got[0].OpportunityCost != 0 {
		t.Fatalf("TCA events = %+v, want one whole-order record", got)
	}
	if got[0].ArrivalPrice != nil || got[0].DelayBps != nil || got[0].TotalISCost == nil {
		t.Fatalf("missing arrival must stay unknown while total stays computable: %+v", got[0])
	}
	o := keptOrder(t, mem, "tca1")
	if s := ComputeLiveTCA("SIM", []Order{o}, mem.fills[:1], nil, time.Now()); s.ValidOrders != 0 || s.SkippedOrders != 1 {
		t.Fatalf("truncated fills must not be scored: %+v", s)
	}
}
