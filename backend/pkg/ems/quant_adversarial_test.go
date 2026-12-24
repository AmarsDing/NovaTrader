package ems

import (
	"math"
	"testing"
	"time"

	"server/pkg/ashare"
	"server/pkg/brokerif"
)

func TestAdversarialCageParityWithAShare(t *testing.T) {
	// Every A-share equity board in ems.CageBound MUST exactly match ashare.Cage (used by risk R04),
	// preventing EMS from emitting orders that risk/exchange reject (notably ChiNext 0 floor-ticks!).
	syms := []string{
		"600519.SH", // SH Main: ±2% or ±10 ticks
		"000001.SZ", // SZ Main: ±2% or ±10 ticks
		"300750.SZ", // ChiNext 300: strictly ±2%, 0 floor ticks
		"301001.SZ", // ChiNext 301: strictly ±2%, 0 floor ticks
		"688981.SH", // STAR 688: strictly ±2%, 0 floor ticks
		"689009.SH", // STAR 689: strictly ±2%, 0 floor ticks
		"830001.BJ", // BJ 830: ±5% or ±10 ticks
		"920001.BJ", // BJ 920: ±5% or ±10 ticks
	}
	benchmarks := []float64{0.50, 1.00, 3.00, 4.99, 5.00, 10.00, 10.01, 10.50, 50.00}
	for _, sym := range syms {
		for _, bench := range benchmarks {
			for _, side := range []brokerif.Side{brokerif.Buy, brokerif.Sell} {
				want, err := ashare.Cage(sym, side == brokerif.Sell, bench)
				if err != nil {
					t.Fatalf("ashare.Cage(%s) err: %v", sym, err)
				}
				got, rule, err := CageBound(sym, side, bench, 0)
				if err != nil {
					t.Fatalf("ems.CageBound(%s, %s, %.2f) err: %v", sym, side, bench, err)
				}
				if !near(got, want, 1e-9) {
					t.Fatalf("CAGE PARITY VIOLATION %s (%s) side=%s bench=%.2f: ems=%.4f != ashare=%.4f (rule=%+v)",
						sym, rule.Board, side, bench, got, want, rule)
				}
			}
		}
	}
}

func TestAdversarialIcebergLotRoundingAndZeroNegativeRemaining(t *testing.T) {
	// 1. STAR sell with DisplayQty < 200 (150) must auto-raise tip to 200 and complete cleanly!
	starSched, err := NewIcebergScheduler(150, 0)
	if err != nil {
		t.Fatalf("NewIcebergScheduler: %v", err)
	}
	qSTAR := Quote{Symbol: "688981.SH", Bid1: 50.00, Ask1: 50.02, Last: 50.00, LimitUp: 60.00, LimitDown: 40.00}
	starSlices, err := starSched.Plan(ParentOrder{
		ID:              "ice-star-sell",
		Symbol:          "688981.SH",
		Side:            brokerif.Sell,
		TotalVolume:     550,
		AvailableVolume: 550,
		StartTime:       shTime(10, 0, 0),
	}, qSTAR)
	if err != nil {
		t.Fatalf("STAR iceberg sell plan failed: %v", err)
	}
	remAvail := 550
	sum := 0
	for _, s := range starSlices {
		ok, err := ashare.CanSell("688981.SH", remAvail, s.Volume)
		if err != nil || !ok {
			t.Fatalf("illegal STAR sell slice %d with remAvail=%d", s.Volume, remAvail)
		}
		remAvail -= s.Volume
		sum += s.Volume
	}
	if sum != 550 {
		t.Fatalf("STAR sell total=%d want 550 (slices=%+v)", sum, starSlices)
	}

	// 2. Main board sell with odd-lot tail (350 shares) and DisplayQty < 100 (50) -> 100-share tips + legal tail
	mainSched, _ := NewIcebergScheduler(50, 0)
	qMain := Quote{Symbol: "600519.SH", Bid1: 100.00, Ask1: 100.05, Last: 100.00, LimitUp: 110.00, LimitDown: 90.00}
	mainSlices, err := mainSched.Plan(ParentOrder{
		Symbol:          "600519.SH",
		Side:            brokerif.Sell,
		TotalVolume:     350,
		AvailableVolume: 350,
		StartTime:       shTime(10, 0, 0),
	}, qMain)
	if err != nil {
		t.Fatalf("main odd-lot iceberg sell failed: %v", err)
	}
	if len(mainSlices) < 2 {
		t.Fatalf("expected multi-slice iceberg sell, got %+v", mainSlices)
	}
	remAvail = 350
	for _, s := range mainSlices {
		if ok, _ := ashare.CanSell("600519.SH", remAvail, s.Volume); !ok {
			t.Fatalf("illegal main sell slice %d with avail %d", s.Volume, remAvail)
		}
		remAvail -= s.Volume
	}
	if remAvail != 0 {
		t.Fatalf("main odd-lot sell did not finish: rem=%d", remAvail)
	}

	// 3. ETF 0.001 tick precision & 100-share lot rounding
	etfSched, _ := NewIcebergScheduler(250, 1) // 250 rounds down to 200; +1 tick = +0.001
	qETF := Quote{Symbol: "510300.SH", Bid1: 3.850, Ask1: 3.851, Last: 3.850, LimitUp: 4.235, LimitDown: 3.465}
	etfSlices, err := etfSched.Plan(ParentOrder{
		Symbol:      "510300.SH",
		Side:        brokerif.Buy,
		TotalVolume: 550, // rounds down to 500
		StartTime:   shTime(10, 0, 0),
	}, qETF)
	if err != nil {
		t.Fatalf("ETF iceberg buy failed: %v", err)
	}
	etfSum := 0
	for _, s := range etfSlices {
		if s.Volume%100 != 0 || !OnTick(s.Price, 0.001) || !near(s.Price, 3.852, 1e-9) {
			t.Fatalf("ETF slice lot/tick invalid: %+v", s)
		}
		etfSum += s.Volume
	}
	if etfSum != 500 {
		t.Fatalf("ETF total=%d want 500", etfSum)
	}

	// 4. Zero negative remaining qty under overfill / negative fill / repeated cancels
	st, err := mainSched.Init(ParentOrder{
		Symbol:      "600519.SH",
		Side:        brokerif.Buy,
		TotalVolume: 500,
		StartTime:   shTime(10, 0, 0),
	})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	_, _, _ = mainSched.NextSlice(st, qMain, shTime(10, 0, 1))
	mainSched.OnChildFill(st, -200) // negative fill ignored
	if st.RemainingQty != 500 || st.FilledQty != 0 {
		t.Fatalf("negative fill mutated state: %+v", st)
	}
	mainSched.OnChildFill(st, 999_999) // massive overfill clamped strictly to 500
	if st.RemainingQty != 0 || st.ReserveQty != 0 || st.ActiveChildQty != 0 || st.FilledQty != 500 || !st.Completed {
		t.Fatalf("overfill violated non-negative invariant: %+v", st)
	}
	mainSched.OnChildCancel(st)
	if st.RemainingQty < 0 || st.ReserveQty < 0 || st.ActiveChildQty < 0 {
		t.Fatalf("post-completion cancel created negative qty: %+v", st)
	}
}

func TestAdversarialLimitSweepLotRoundingAndZeroNegativeRemaining(t *testing.T) {
	sched, err := NewLimitSweepScheduler(brokerif.PriceBest5Cancel, 0, 2, 10*time.Second)
	if err != nil {
		t.Fatalf("NewLimitSweepScheduler: %v", err)
	}

	// 1. STAR partial fill leaving sub-200 residual (150 shares) MUST NOT submit an illegal 150-share STAR buy!
	st, err := sched.Init(ParentOrder{
		Symbol:      "688981.SH",
		Side:        brokerif.Buy,
		TotalVolume: 1000,
		StartTime:   shTime(10, 0, 0),
	})
	if err != nil {
		t.Fatalf("STAR Init: %v", err)
	}
	qSTAR := Quote{Symbol: "688981.SH", Bid1: 49.95, Ask1: 50.00, Last: 50.00, LimitUp: 60.00, LimitDown: 40.00}
	act1, err := sched.NextAction(st, qSTAR, shTime(10, 0, 0))
	if err != nil || act1.Kind != "submit" || act1.Child.Volume != 1000 {
		t.Fatalf("STAR wave 1 mismatch: %+v err=%v", act1, err)
	}
	sched.OnChildTerminal(st, 850) // leaves 150 < 200 STAR min buy lot
	act2, err := sched.NextAction(st, qSTAR, shTime(10, 0, 1))
	if err != nil || act2.Kind != "done" || act2.Child != nil {
		t.Fatalf("STAR sub-200 residual MUST NOT submit illegal buy order, got %+v err=%v", act2, err)
	}

	// 2. ChiNext low-price stock (3.00) sweep MUST strictly respect 0 floor-ticks (3.06 buy, 2.94 sell)!
	qChi := Quote{Symbol: "300750.SZ", Bid1: 3.00, Ask1: 3.00, Last: 3.00, LimitUp: 3.60, LimitDown: 2.40}
	chiBuy, err := sched.Plan(ParentOrder{Symbol: "300750.SZ", Side: brokerif.Buy, TotalVolume: 300, StartTime: shTime(10, 0, 0)}, qChi)
	if err != nil || len(chiBuy) != 1 || !near(chiBuy[0].Price, 3.06, 1e-9) {
		t.Fatalf("ChiNext low-price buy sweep must clamp to 3.06 (0 floor ticks), got %+v err=%v", chiBuy, err)
	}
	chiSell, err := sched.Plan(ParentOrder{Symbol: "300750.SZ", Side: brokerif.Sell, TotalVolume: 300, AvailableVolume: 300, StartTime: shTime(10, 0, 0)}, qChi)
	if err != nil || len(chiSell) != 1 || !near(chiSell[0].Price, 2.94, 1e-9) {
		t.Fatalf("ChiNext low-price sell sweep must clamp to 2.94 (0 floor ticks), got %+v err=%v", chiSell, err)
	}

	// 3. ETF 0.001 tick precision in LimitSweep
	qETF := Quote{Symbol: "510300.SH", Bid1: 3.849, Ask1: 3.850, Last: 3.850, LimitUp: 4.235, LimitDown: 3.465}
	etfSweep, err := sched.Plan(ParentOrder{Symbol: "510300.SH", Side: brokerif.Buy, TotalVolume: 450, StartTime: shTime(10, 0, 0)}, qETF)
	if err != nil || len(etfSweep) != 1 || etfSweep[0].Volume != 400 || !OnTick(etfSweep[0].Price, 0.001) || !near(etfSweep[0].Price, 3.927, 1e-9) {
		t.Fatalf("ETF sweep lot/tick mismatch: %+v err=%v", etfSweep, err)
	}

	// 4. Zero negative remaining qty under overfill & negative terminal fill
	st2, _ := sched.Init(ParentOrder{Symbol: "600519.SH", Side: brokerif.Buy, TotalVolume: 400, StartTime: shTime(10, 0, 0)})
	sched.OnChildTerminal(st2, -50)
	if st2.RemainingQty != 400 || st2.FilledQty != 0 {
		t.Fatalf("negative terminal fill corrupted state: %+v", st2)
	}
	sched.OnChildTerminal(st2, math.MaxInt32)
	if st2.RemainingQty != 0 || st2.FilledQty != 400 || st2.Phase != SweepPhaseDone {
		t.Fatalf("overfill terminal violated non-negative invariant: %+v", st2)
	}
}
