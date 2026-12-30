package biz

import (
	"context"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"server/pkg/brokerif"
	"server/pkg/brokerif/qmt"
	"server/pkg/brokerif/remote"
	"server/pkg/ems"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

type captureQMTSubmitter struct {
	mu     sync.Mutex
	orders []brokerif.Order
}

func (c *captureQMTSubmitter) ChannelName() string { return ChannelQMT }
func (c *captureQMTSubmitter) SubmitOrder(_ context.Context, o brokerif.Order) (qmt.OrderReceipt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.orders = append(c.orders, o)
	return qmt.OrderReceipt{ClientID: o.ClientID, BrokerOrder: "qmt-cap-1", State: "ACKNOWLEDGED", BrokerACK: true}, nil
}
func (c *captureQMTSubmitter) CancelOrder(_ context.Context, cid string) (qmt.CancelReceipt, error) {
	return qmt.CancelReceipt{ClientID: cid, Cancelled: true, State: "CANCELLED"}, nil
}

func TestFallbackLiveBroker_FailClosedWhenBothNotReady(t *testing.T) {
	qmtMock := &captureQMTSubmitter{}
	emMock := &fakeFileBroker{receipt: remote.Receipt{State: "FILE_PUBLISHED"}}
	fb := &FallbackLiveBroker{
		Primary:       NewQMTLiveBroker(qmtMock),
		PrimaryReady:  func() bool { return false },
		Fallback:      NewEMFileLiveBroker(emMock),
		FallbackReady: func() bool { return false },
	}
	if fb.active() != nil {
		t.Fatalf("expected active()==nil when both primary & fallback not ready")
	}
	if fb.ChannelName() != "" {
		t.Fatalf("expected empty ChannelName when both not ready, got %q", fb.ChannelName())
	}
	_, err := fb.SubmitLive(context.Background(), Order{
		ClientOrderID: "fc-1", Symbol: "600519.SH", Side: "buy", Price: 10.00, Volume: 100,
	})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected fail-closed ErrInvalid, got %v", err)
	}
	if len(qmtMock.orders) != 0 || emMock.submitCount() != 0 {
		t.Fatalf("dead channels must never be invoked: qmt=%d em=%d", len(qmtMock.orders), emMock.submitCount())
	}
}

func TestQMTLiveBroker_ForwardsPriceTypeAndETFTick(t *testing.T) {
	cap := &captureQMTSubmitter{}
	b := NewQMTLiveBroker(cap)

	// 1. Forward PriceBest5Cancel with 0.001 tick on ETF 510300.SH
	_, err := b.SubmitLive(context.Background(), Order{
		ClientOrderID: "etf-1", Symbol: "510300.SH", Side: "buy",
		Price: 3.851, Volume: 1000, PriceType: string(brokerif.PriceBest5Cancel),
	})
	if err != nil {
		t.Fatalf("ETF 0.001 tick + best5_cancel must succeed: %v", err)
	}
	// 2. Forward PriceMarket with price=0 on equity
	_, err = b.SubmitLive(context.Background(), Order{
		ClientOrderID: "mkt-1", Symbol: "600519.SH", Side: "sell",
		Price: 0, Volume: 100, PriceType: string(brokerif.PriceMarket),
	})
	if err != nil {
		t.Fatalf("PriceMarket with price=0 must succeed: %v", err)
	}
	// 3. Forward PriceOpponent on CB 113050.SH with 0.001 tick
	_, err = b.SubmitLive(context.Background(), Order{
		ClientOrderID: "cb-1", Symbol: "113050.SH", Side: "buy",
		Price: 115.125, Volume: 100, PriceType: string(brokerif.PriceOpponent),
	})
	if err != nil {
		t.Fatalf("CB 0.001 tick + opponent must succeed: %v", err)
	}
	// 4. Stock 600519.SH with off-0.01 tick MUST fail
	if _, err := b.SubmitLive(context.Background(), Order{
		ClientOrderID: "bad-tick", Symbol: "600519.SH", Side: "buy",
		Price: 10.005, Volume: 100, PriceType: string(brokerif.PriceLimit),
	}); err == nil {
		t.Fatalf("stock 0.005 off-tick must fail")
	}

	if len(cap.orders) != 3 {
		t.Fatalf("expected 3 captured submits, got %d", len(cap.orders))
	}
	if cap.orders[0].PriceType != brokerif.PriceBest5Cancel || cap.orders[1].PriceType != brokerif.PriceMarket || cap.orders[2].PriceType != brokerif.PriceOpponent {
		t.Fatalf("PriceTypes not forwarded: %+v", cap.orders)
	}
}

func TestChaseAndExitPrice_RespectSTARCageAndLimits(t *testing.T) {
	// STAR 688981.SH has FloorTicks=0: 10.01 * 0.98 = 9.8098 -> legal sell cage floor is 9.81, NOT 9.80!
	starExit := exitPriceForSymbol("688981.SH", Quote{
		Close: 10.01, LimitUp: 12.01, LimitDown: 8.01,
	})
	if math.Abs(starExit-9.81) > 1e-9 {
		t.Fatalf("STAR exitPriceForSymbol(10.01) = %.4f, want 9.81 (strict -2%% cage)", starExit)
	}

	// Bid1 benchmark supersedes Close for sell cage clamping
	bidBenchExit := exitPriceForSymbol("600519.SH", Quote{
		Close: 9.80, Bid1: 10.00, LimitUp: 11.00, LimitDown: 9.00,
	})
	if math.Abs(bidBenchExit-9.80) > 1e-9 {
		t.Fatalf("Bid1=10.00 sell cage floor should clamp 9.80*0.98=9.60 up to 9.80, got %.4f", bidBenchExit)
	}

	// ETF 510300.SH uses 0.001 tick
	etfExit := exitPriceForSymbol("510300.SH", Quote{
		Close: 3.851, LimitUp: 4.236, LimitDown: 3.466,
	})
	// 3.851 * 0.98 = 3.77398 -> ceil to 0.001 = 3.774
	if math.Abs(etfExit-3.774) > 1e-9 {
		t.Fatalf("ETF exitPriceForSymbol(3.851) = %.4f, want 3.774", etfExit)
	}

	// chasePriceInCage on STAR with large chaseCap=0.05 must NOT breach +2% cage (10.00 -> max 10.20)
	next, ok := chasePriceInCage("688981.SH", "buy", 10.20, 10.00, 0.05, &ems.Quote{
		Symbol: "688981.SH", Ask1: 10.00, Last: 10.00, LimitUp: 12.00, LimitDown: 8.00,
	})
	if ok {
		t.Fatalf("STAR buy chase from 10.20 (already at +2%% cage) must stop, got %.4f", next)
	}
	// ETF chase steps by 0.001 tick
	nextETF, ok := chasePriceInCage("510300.SH", "buy", 3.850, 3.850, 0.005, &ems.Quote{
		Symbol: "510300.SH", Ask1: 3.850, Last: 3.850, LimitUp: 4.235, LimitDown: 3.465,
	})
	if !ok || math.Abs(nextETF-3.851) > 1e-9 {
		t.Fatalf("ETF buy chase from 3.850 want 3.851, got %.4f ok=%v", nextETF, ok)
	}
}

func TestEngine_BaseLockedQtyProtectsFromRegularSellAllowsForceAndT0(t *testing.T) {
	mem := NewMemStore()
	e := NewEngine(mem, allow{}, Settings{InitialCash: 1_000_000}, log.DefaultLogger)
	ctx := context.Background()

	// Seed 1000-share available position and lock 600 shares as T+0 base
	if err := mem.Commit(ctx, Batch{Positions: []Position{{
		Book: BookPaper, Symbol: "600519.SH", Quantity: 1000, Available: 1000, AvgCost: 10.0, LastPrice: 12.0,
	}}}); err != nil {
		t.Fatal(err)
	}
	pos, err := e.SetPositionBaseLock(ctx, "SIM", "600519.SH", 600, 400)
	if err != nil || pos.BaseLockedQty != 600 || pos.T0ReservedQty != 400 {
		t.Fatalf("SetPositionBaseLock: %+v err=%v", pos, err)
	}

	// Regular strategy sell of 500 leaves 500 < BaseLockedQty(600) -> MUST BE REJECTED!
	rej, err := e.Place(ctx, PlaceRequest{
		ClientOrderID: "reg-breach", Account: "SIM", Symbol: "600519.SH", Side: "sell",
		Price: 12.0, Volume: 500, Source: "auto",
	})
	if err != nil || rej.Status != StatusRejected {
		t.Fatalf("regular sell breaching BaseLockedQty must be rejected, got %+v err=%v", rej, err)
	}

	// Regular sell of 400 leaves exactly 600 >= BaseLockedQty(600) -> ALLOWED!
	okOrd, err := e.Place(ctx, PlaceRequest{
		ClientOrderID: "reg-ok", Account: "SIM", Symbol: "600519.SH", Side: "sell",
		Price: 12.0, Volume: 400, Source: "auto",
	})
	if err != nil || okOrd.Status != StatusSubmitted {
		t.Fatalf("regular sell respecting BaseLockedQty must succeed, got %+v err=%v", okOrd, err)
	}

	// T+0 sell of 300 (source="t0") -> ALLOWED to use T+0 base shares!
	t0Ord, err := e.Place(ctx, PlaceRequest{
		ClientOrderID: "t0-sell", Account: "SIM", Symbol: "600519.SH", Side: "sell",
		Price: 12.0, Volume: 300, Source: "t0",
	})
	if err != nil || t0Ord.Status != StatusSubmitted {
		t.Fatalf("t0 sell must be allowed on BaseLockedQty, got %+v err=%v", t0Ord, err)
	}

	// ForceExit sell of remaining 300 -> ALLOWED!
	forceOrd, err := e.Place(ctx, PlaceRequest{
		ClientOrderID: "force-sell", Account: "SIM", Symbol: "600519.SH", Side: "sell",
		Price: 12.0, Volume: 300, Source: "auto", ForceExit: true,
	})
	if err != nil || forceOrd.Status != StatusSubmitted {
		t.Fatalf("ForceExit sell must bypass BaseLockedQty, got %+v err=%v", forceOrd, err)
	}
}

func TestSplitDay_ReverseTSpreadSeparatedFromOvernightBaseCost(t *testing.T) {
	// Overnight base: 2000 shares @ ¥10.00.
	// Reverse-T: sell 2000 @ ¥12.10, buyback 2000 @ ¥11.90.
	// Ending position: 2000 shares @ avgCost=11.90 (after sell to 0 and buyback @ 11.90).
	s := SplitDay(
		[]Position{{Symbol: "600519.SH", Quantity: 2000, Available: 0, AvgCost: 11.90, LastPrice: 12.00}},
		[]Fill{
			dayFill("600519.SH", "sell", 2000, 12.10, 18.0, 10),
			dayFill("600519.SH", "buy", 2000, 11.90, 6.0, 35),
		},
	)
	if s.IntradayT0Qty != 2000 {
		t.Fatalf("IntradayT0Qty = %d, want 2000", s.IntradayT0Qty)
	}
	near(t, s.IntradayT0Spread, 400.0, "IntradayT0Spread")
	p := s.Positions[0]
	if p.IntradayT0Spread == nil {
		t.Fatalf("position IntradayT0Spread missing")
	}
	near(t, *p.IntradayT0Spread, 400.0, "pos IntradayT0Spread")

	// Partial base sell + Reverse-T mix:
	// Overnight base 1000 @ 10.00; today sell 600 @ 12.00, buyback 200 @ 11.50.
	// After sell 600: 400 @ 10.00. After buy 200 @ 11.50: 600 @ (4000+2300)/600 = 10.50.
	s2 := SplitDay(
		[]Position{{Symbol: "000858.SZ", Quantity: 600, Available: 400, AvgCost: 10.50, LastPrice: 11.80}},
		[]Fill{
			dayFill("000858.SZ", "sell", 600, 12.00, 10.0, 10),
			dayFill("000858.SZ", "buy", 200, 11.50, 5.0, 30),
		},
	)
	if !s2.RealizedKnown || s2.IntradayT0Qty != 200 {
		t.Fatalf("unexpected mix split: %+v", s2)
	}
	// Paired 200 shares: (12.00 - 11.50)*200 = +100 T+0 spread
	// Unmatched 400 base sell: (12.00 - 10.00)*400 = +800 base realized
	near(t, s2.IntradayT0Spread, 100.0, "mix T+0 spread")
	near(t, s2.BaseRealized, 800.0, "mix BaseRealized")
}

func TestAlgoExecutor_IcebergLimitSweepTWAPAndPOV(t *testing.T) {
	mem := NewMemStore()
	e := NewEngine(mem, allow{}, Settings{InitialCash: 5_000_000}, log.DefaultLogger)
	baseTime := time.Date(2026, 12, 24, 10, 0, 0, 0, tradecal.Shanghai())
	curTime := baseTime
	e.now = func() time.Time { return curTime }
	ctx := context.Background()

	q := ems.Quote{
		Symbol: "600519.SH", Bid1: 99.90, Ask1: 100.00, Last: 100.00,
		LimitUp: 110.00, LimitDown: 90.00, MinuteVol: 20_000, At: baseTime,
	}
	qFn := func(_ context.Context, _ string) (ems.Quote, error) {
		qc := q
		qc.At = curTime
		return qc, nil
	}

	// 1. Iceberg: 600 total, 200 display -> 3 slices replenished on fill
	iceParent, err := e.Algo().SubmitParent(ctx, AlgoPlanRequest{
		ParentID: "ice-test", Account: "SIM", Symbol: "600519.SH", Side: "buy",
		Algo: AlgoIceberg, TotalVolume: 600, DisplayQty: 200, DecisionPrice: 99.95,
	}, q)
	if err != nil || iceParent.Status != AlgoActive {
		t.Fatalf("SubmitParent iceberg: %+v err=%v", iceParent, err)
	}
	for round := 0; round < 3; round++ {
		curTime = baseTime.Add(time.Duration(round*2) * time.Minute)
		if round > 0 {
			if _, err := e.ApplyBar(ctx, "SIM", "600519.SH", Quote{Time: curTime, Open: 100, High: 100, Low: 100, Close: 100, Volume: 0, LimitUp: 110, LimitDown: 90}); err != nil {
				t.Fatal(err)
			}
		}
		dispatched, err := e.Algo().Tick(ctx, curTime, qFn)
		if err != nil || len(dispatched) != 1 || dispatched[0].Volume != 200 {
			t.Fatalf("iceberg round %d dispatch: %+v err=%v", round, dispatched, err)
		}
		if dispatched[0].ParentOrderID != "ice-test" || dispatched[0].Algo != "ICEBERG" {
			t.Fatalf("missing parent/algo metadata on child: %+v", dispatched[0])
		}
		// Fill the dispatched child via bar
		barT := curTime.Add(time.Minute)
		if _, err := e.ApplyBar(ctx, "SIM", "600519.SH", Quote{
			Time: barT, Open: 99.90, High: 100.10, Low: 99.80, Close: 100.00, Volume: 100_000, LimitUp: 110, LimitDown: 90,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Final sync tick completes parent
	curTime = baseTime.Add(10 * time.Minute)
	_, _ = e.Algo().Tick(ctx, curTime, qFn)
	gotIce, ok := e.Algo().GetParent("ice-test")
	if !ok || gotIce.Status != AlgoCompleted || gotIce.FilledVolume != 600 {
		t.Fatalf("expected completed iceberg filled=600, got %+v", gotIce)
	}

	// 2. Limit-Sweep: emits best5_cancel inside ±2% cage
	swParent, err := e.Algo().SubmitParent(ctx, AlgoPlanRequest{
		ParentID: "sw-test", Account: "SIM", Symbol: "600519.SH", Side: "buy",
		Algo: AlgoLimitSweep, TotalVolume: 300, SweepPriceType: string(brokerif.PriceBest5Cancel),
	}, q)
	if err != nil || swParent.Status != AlgoActive {
		t.Fatalf("SubmitParent sweep: %+v err=%v", swParent, err)
	}
	dispatched, err := e.Algo().Tick(ctx, curTime, qFn)
	if err != nil || len(dispatched) != 1 {
		t.Fatalf("sweep tick: %+v err=%v", dispatched, err)
	}
	if dispatched[0].PriceType != string(brokerif.PriceBest5Cancel) || math.Abs(dispatched[0].Price-102.00) > 1e-9 {
		t.Fatalf("sweep child want best5_cancel @ 102.00 (cage), got %+v", dispatched[0])
	}
}

func TestLiveTCA_Perold4WayAndVWAPSlippageAndMissingBenchmarks(t *testing.T) {
	now := time.Date(2026, 12, 24, 14, 0, 0, 0, tradecal.Shanghai())
	orders := []Order{
		// Buy order: P_d=10.00, P_a=10.10, P_e=10.25, Q_target=1000, Q_fill=600, P_c=10.50, Fee=15
		// Delay = +60, Slippage = +90, Opportunity = +200, Fees = 15, TotalIS = 365 (365 bps on 10,000 notional)
		// VWAP = 10.20 => VWAPSlippageBps = +49.02 bps; Participation = 600/20000 = 0.03
		{
			ClientOrderID: "tca-buy", Book: BookPaper, Symbol: "600519.SH", Side: "buy", Status: StatusPartial,
			Volume: 1000, Filled: 600, DecisionPrice: 10.00, ArrivalPrice: 10.10,
			IntervalVWAP: 10.20, MarketIntervalVol: 20_000, ClosePrice: 10.50, Algo: "TWAP",
		},
		// Sell order: P_d=20.00, P_a=19.90, P_e=20.10 (price improvement!), Q=500 full fill, Fee=10, VWAP=20.00
		// Delay = -1*500*(-0.10) = +50; Slippage = -1*500*(+0.20) = -100; Opp = 0; Fees = 10; TotalIS = -40 (-40 bps)
		// VWAPSlippageBps = -1*(20.10-20.00)/20.00*10000 = -50.00 bps (beat VWAP by 50 bps!)
		{
			ClientOrderID: "tca-sell", Book: BookPaper, Symbol: "000858.SZ", Side: "sell", Status: StatusFilled,
			Volume: 500, Filled: 500, ReferencePrice: 20.00, ArrivalPrice: 19.90,
			IntervalVWAP: 20.00, MarketIntervalVol: 10_000,
		},
		// Unfilled order with missing ClosePrice -> OpportunityCost & TotalISCost MUST be nil (没取到 != 0)
		{
			ClientOrderID: "tca-noclose", Book: BookPaper, Symbol: "300750.SZ", Side: "buy", Status: StatusCancelled,
			Volume: 200, Filled: 0, DecisionPrice: 100.00,
		},
		// Order missing DecisionPrice & ReferencePrice -> MUST be skipped
		{
			ClientOrderID: "tca-skip", Book: BookPaper, Symbol: "000001.SZ", Side: "buy", Status: StatusFilled,
			Volume: 100, Filled: 100,
		},
	}
	fills := []Fill{
		{ClientOrderID: "tca-buy", Symbol: "600519.SH", Side: "buy", Qty: 600, Price: 10.25, Fee: 15.0},
		{ClientOrderID: "tca-sell", Symbol: "000858.SZ", Side: "sell", Qty: 500, Price: 20.10, Fee: 10.0},
	}

	// First test individual buy & sell exact math
	buyRec, ok := ComputeOrderTCA(orders[0], fills[:1], 0, now)
	if !ok {
		t.Fatal("buy TCA failed")
	}
	near(t, *buyRec.DelayCost, 60.0, "buy DelayCost")
	near(t, *buyRec.ArrivalSlippageCost, 90.0, "buy ArrivalSlippageCost")
	near(t, *buyRec.OpportunityCost, 200.0, "buy OpportunityCost")
	near(t, *buyRec.TotalISCost, 365.0, "buy TotalISCost")
	near(t, *buyRec.TotalISBps, 365.0, "buy TotalISBps")
	near(t, *buyRec.VWAPSlippageBps, 49.02, "buy VWAPSlippageBps")
	near(t, *buyRec.ParticipationRate, 0.03, "buy ParticipationRate")

	sellRec, ok := ComputeOrderTCA(orders[1], fills[1:2], 0, now)
	if !ok {
		t.Fatal("sell TCA failed")
	}
	near(t, *sellRec.DelayCost, 50.0, "sell DelayCost")
	near(t, *sellRec.ArrivalSlippageCost, -100.0, "sell ArrivalSlippageCost")
	near(t, *sellRec.TotalISCost, -40.0, "sell TotalISCost")
	near(t, *sellRec.VWAPSlippageBps, -50.0, "sell VWAPSlippageBps")

	noCloseRec, ok := ComputeOrderTCA(orders[2], nil, 0, now)
	if !ok || noCloseRec.OpportunityCost != nil || noCloseRec.TotalISCost != nil {
		t.Fatalf("missing ClosePrice on unfilled order must leave OpportunityCost/TotalISCost nil: %+v", noCloseRec)
	}

	sum := ComputeLiveTCA("SIM", orders, fills, nil, now)
	if sum.ValidOrders != 3 || sum.SkippedOrders != 1 || sum.OpportunityCost != nil || sum.TotalISCost != nil {
		t.Fatalf("summary must preserve nil Opportunity/TotalIS when any unfilled order lacks ClosePrice: %+v", sum)
	}
	// When closePrices provides 300750.SZ close=102.00, summary TotalIS becomes known
	sumComplete := ComputeLiveTCA("SIM", orders, fills, map[string]float64{"300750.SZ": 102.00}, now)
	if sumComplete.OpportunityCost == nil || sumComplete.TotalISCost == nil {
		t.Fatalf("expected complete summary when closePrices provided: %+v", sumComplete)
	}
	// 300750.SZ opp = 200*(102-100) = 400; total opp = 200+0+400 = 600
	near(t, *sumComplete.OpportunityCost, 600.0, "summary OpportunityCost")
	// Total IS = (60+50) + (90-100) + 600 + 25 = 725
	near(t, *sumComplete.TotalISCost, 725.0, "summary TotalISCost")

	// Verify Engine emits trade.execution.tca event on SIM fill
	mem := NewMemStore()
	e := NewEngine(mem, allow{}, Settings{InitialCash: 1_000_000}, log.DefaultLogger)
	q := Quote{Open: 10, High: 10.5, Low: 9.8, Close: 10.1, Volume: 500_000, LimitUp: 11, LimitDown: 9}
	if _, err := e.Place(context.Background(), PlaceRequest{
		ClientOrderID: "ev-tca-1", Account: "SIM", Symbol: "600519.SH", Side: "buy",
		Price: 10.10, Volume: 100, DecisionPrice: 10.00, ArrivalPrice: 10.05, IntervalVWAP: 10.02, Quote: &q,
	}); err != nil {
		t.Fatal(err)
	}
	tcaEvents := 0
	for _, ev := range mem.Events() {
		if ev.Subject == SubjectTradeExecutionTCA {
			tcaEvents++
		}
	}
	if tcaEvents != 1 {
		t.Fatalf("expected 1 %s event on fill, got %d", SubjectTradeExecutionTCA, tcaEvents)
	}
}

func TestPlaybook3_SevereAnomalyHeadroomList(t *testing.T) {
	eng := NewPlaybookEngine(DefaultPlaybookConfig())
	now := time.Date(2026, 12, 24, 14, 35, 0, 0, tradecal.Shanghai())

	posture := eng.Evaluate(PlaybookEvalInput{
		Account: "SIM",
		Now:     now,
		Holdings: []PlaybookHoldingState{
			{Symbol: "000001.SZ", Quantity: 1000, Available: 1000, CumReturn10DPct: f64p(30.0), CumReturn30DPct: f64p(50.0), RegNextUpHeadroomPct: f64p(70.0)},
			{Symbol: "600111.SH", Quantity: 1000, Available: 1000, CumReturn10DPct: f64p(97.5), CumReturn30DPct: f64p(140.0), RegNextUpHeadroomPct: f64p(2.5)},
			{Symbol: "300750.SZ", Quantity: 500, Available: 500},                              // missing anomaly data -> nil headroom, unverified
			{Symbol: "688981.SH", Quantity: 600, Available: 600, CumReturn10DPct: f64p(94.0)}, // derived headroom = 6.0% (armed)
		},
	})
	if len(posture.SevereAnomalyHeadroom) != 4 {
		t.Fatalf("expected 4 per-holding headroom items, got %+v", posture.SevereAnomalyHeadroom)
	}
	// Sorted ascending by headroom: 600111.SH (2.5%, triggered, trim=500) -> 688981.SH (6.0%, armed, trim=0) -> 000001.SZ (70.0%, safe) -> 300750.SZ (nil, unverified)
	h0 := posture.SevereAnomalyHeadroom[0]
	if h0.Symbol != "600111.SH" || h0.TrimShares != 500 || h0.Status != "triggered" ||
		h0.CumReturn10DPct == nil || *h0.CumReturn10DPct != 97.5 ||
		h0.CumReturn30DPct == nil || *h0.CumReturn30DPct != 140.0 ||
		h0.RegNextUpHeadroomPct == nil || *h0.RegNextUpHeadroomPct != 2.5 {
		t.Fatalf("first headroom item wrong: %+v", h0)
	}
	h1 := posture.SevereAnomalyHeadroom[1]
	if h1.Symbol != "688981.SH" || h1.Status != "armed" || h1.TrimShares != 0 || h1.RegNextUpHeadroomPct == nil || *h1.RegNextUpHeadroomPct != 6.0 {
		t.Fatalf("second headroom item wrong: %+v", h1)
	}
	h3 := posture.SevereAnomalyHeadroom[3]
	if h3.Symbol != "300750.SZ" || h3.Status != "unverified" || h3.RegNextUpHeadroomPct != nil {
		t.Fatalf("missing metrics must remain nil/unverified: %+v", h3)
	}
	pb3 := findPlaybook(t, posture, Playbook3_SevereAnomalyTrim)
	if len(pb3.SevereAnomalyHeadroom) != 4 {
		t.Fatalf("PB3 state must also carry severe_anomaly_headroom list: %+v", pb3)
	}
}
