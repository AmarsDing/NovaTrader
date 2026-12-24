package ems

import (
	"testing"
	"time"

	"server/pkg/brokerif"
	"server/pkg/tradecal"
)

func TestIcebergScheduler_ReplenishOnFillAndCancel(t *testing.T) {
	sched, err := NewIcebergScheduler(300, 0)
	if err != nil {
		t.Fatalf("NewIcebergScheduler: %v", err)
	}
	parent := ParentOrder{
		ID:          "ice-1",
		Symbol:      "600519.SH",
		Side:        brokerif.Buy,
		TotalVolume: 1000,
		LimitPrice:  100.50,
		StartTime:   shTime(10, 0, 0),
	}
	st, err := sched.Init(parent)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if st.DisplayQty != 300 || st.ReserveQty != 1000 {
		t.Fatalf("unexpected initial state: %+v", st)
	}

	q := Quote{
		Symbol:    "600519.SH",
		Bid1:      99.90,
		Ask1:      100.00,
		Last:      100.00,
		LimitUp:   110.00,
		LimitDown: 90.00,
		At:        shTime(10, 0, 0),
	}

	// 1st visible tip: 300 shares
	c1, skip, err := sched.NextSlice(st, q, shTime(10, 0, 1))
	if err != nil || skip != "" || c1 == nil || c1.Volume != 300 || c1.Price != 100.00 || c1.Algo != "ICEBERG" {
		t.Fatalf("1st tip mismatch: child=%+v skip=%q err=%v", c1, skip, err)
	}
	if st.ReserveQty != 700 || st.ActiveChildQty != 300 {
		t.Fatalf("expected reserve=700 active=300, got %+v", st)
	}

	// While 1st tip is active, NextSlice MUST NOT emit another slice
	cDup, skip, err := sched.NextSlice(st, q, shTime(10, 0, 2))
	if err != nil || cDup != nil || skip != "child_active" {
		t.Fatalf("expected child_active, got child=%+v skip=%q err=%v", cDup, skip, err)
	}

	// Partial fill 100 -> still active (200 left on tip)
	sched.OnChildFill(st, 100)
	if st.ActiveChildQty != 200 || st.FilledQty != 100 || st.RemainingQty != 900 {
		t.Fatalf("after partial fill: %+v", st)
	}
	// Remaining 200 cancelled -> returns to reserve, triggers replenishment
	sched.OnChildCancel(st)
	if st.ActiveChildQty != 0 || st.ReserveQty != 900 || st.ReplenishCount != 1 {
		t.Fatalf("after cancel: %+v", st)
	}

	// Replenished 2nd tip at updated Ask1=100.20
	q.Ask1 = 100.20
	c2, skip, err := sched.NextSlice(st, q, shTime(10, 0, 10))
	if err != nil || skip != "" || c2 == nil || c2.Volume != 300 || c2.Price != 100.20 {
		t.Fatalf("2nd tip mismatch: child=%+v skip=%q err=%v", c2, skip, err)
	}
	sched.OnChildFill(st, 300) // filled=400, rem=600

	c3, _, err := sched.NextSlice(st, q, shTime(10, 0, 20))
	if err != nil || c3 == nil || c3.Volume != 300 {
		t.Fatalf("3rd tip mismatch: %+v %v", c3, err)
	}
	sched.OnChildFill(st, 300) // filled=700, rem=300

	c4, _, err := sched.NextSlice(st, q, shTime(10, 0, 30))
	if err != nil || c4 == nil || c4.Volume != 300 {
		t.Fatalf("4th tip mismatch: %+v %v", c4, err)
	}
	sched.OnChildFill(st, 300) // filled=1000, rem=0
	if !st.Completed || st.RemainingQty != 0 {
		t.Fatalf("expected completed iceberg, got %+v", st)
	}

	// STAR board (minBuy=200, step=1): 550 total with display=200 must NOT strand 150-share buy tail
	starSched, _ := NewIcebergScheduler(200, 0)
	starSlices, err := starSched.Plan(ParentOrder{
		ID:          "ice-star",
		Symbol:      "688981.SH",
		Side:        brokerif.Buy,
		TotalVolume: 550,
		StartTime:   shTime(10, 0, 0),
	}, Quote{Symbol: "688981.SH", Ask1: 50.00, LimitUp: 60.00, LimitDown: 40.00})
	if err != nil {
		t.Fatalf("STAR iceberg plan: %v", err)
	}
	sum := 0
	for _, s := range starSlices {
		if s.Volume < 200 {
			t.Fatalf("STAR buy slice %d below 200-share min lot: %+v", s.SliceIndex, s)
		}
		sum += s.Volume
	}
	if sum != 550 {
		t.Fatalf("STAR iceberg total=%d want 550 (slices=%+v)", sum, starSlices)
	}
}

func TestLimitSweepScheduler_CrossSpreadAndResidualReprice(t *testing.T) {
	sched, err := NewLimitSweepScheduler(brokerif.PriceBest5Cancel, 0, 2, 10*time.Second)
	if err != nil {
		t.Fatalf("NewLimitSweepScheduler: %v", err)
	}
	parent := ParentOrder{
		ID:          "sw-1",
		Symbol:      "688981.SH", // STAR: strictly ±2%, 0 floor ticks
		Side:        brokerif.Buy,
		TotalVolume: 1000,
		LimitPrice:  51.50, // > 50.00*1.02=51.00 so cage caps it to 51.00
		StartTime:   shTime(10, 0, 0),
	}
	st, err := sched.Init(parent)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	q := Quote{
		Symbol:    "688981.SH",
		Bid1:      49.95,
		Ask1:      50.00,
		Last:      50.00,
		LimitUp:   60.00,
		LimitDown: 40.00,
		At:        shTime(10, 0, 0),
	}

	// Wave 1: aggressive cross-spread best5_cancel strictly clamped to STAR +2% cage = 51.00
	act1, err := sched.NextAction(st, q, shTime(10, 0, 0))
	if err != nil || act1.Kind != "submit" || act1.Child == nil {
		t.Fatalf("wave 1 failed: %+v err=%v", act1, err)
	}
	if act1.Child.PriceType != brokerif.PriceBest5Cancel || !near(act1.Child.Price, 51.00, 1e-9) || act1.Child.Volume != 1000 {
		t.Fatalf("wave 1 child mismatch: %+v", act1.Child)
	}

	// Partial fill of 600 shares on IOC/best5_cancel -> 400 residual enters resting phase
	sched.OnChildTerminal(st, 600)
	if st.Phase != SweepPhaseResting || st.RemainingQty != 400 {
		t.Fatalf("expected resting phase with 400 remaining, got %+v", st)
	}

	// Wave 2: post residual 400 as PriceLimit at Ask1=50.00
	act2, err := sched.NextAction(st, q, shTime(10, 0, 1))
	if err != nil || act2.Kind != "submit" || act2.Child == nil {
		t.Fatalf("wave 2 failed: %+v err=%v", act2, err)
	}
	if act2.Child.PriceType != brokerif.PriceLimit || act2.Child.Volume != 400 || !near(act2.Child.Price, 50.00, 1e-9) {
		t.Fatalf("wave 2 child mismatch: %+v", act2.Child)
	}

	// Before cooldown (5s < 10s), must wait even if Ask1 moved up
	qMoved := q
	qMoved.Ask1 = 50.30
	actWait, err := sched.NextAction(st, qMoved, shTime(10, 0, 6))
	if err != nil || actWait.Kind != "wait" {
		t.Fatalf("expected wait before cooldown, got %+v err=%v", actWait, err)
	}

	// After cooldown (12s >= 10s) and Ask1 moved up to 50.30 -> cancel_and_reprice!
	actReprice, err := sched.NextAction(st, qMoved, shTime(10, 0, 13))
	if err != nil || actReprice.Kind != "cancel_and_reprice" {
		t.Fatalf("expected cancel_and_reprice, got %+v err=%v", actReprice, err)
	}

	// Confirm resting child cancelled (0 extra fill), then submit repriced child at 50.30
	sched.OnChildTerminal(st, 0)
	act3, err := sched.NextAction(st, qMoved, shTime(10, 0, 14))
	if err != nil || act3.Kind != "submit" || act3.Child == nil {
		t.Fatalf("reprice submit failed: %+v err=%v", act3, err)
	}
	if !near(act3.Child.Price, 50.30, 1e-9) || st.RepriceCount != 1 {
		t.Fatalf("reprice child mismatch: child=%+v state=%+v", act3.Child, st)
	}

	// Final fill completes state machine
	sched.OnChildTerminal(st, 400)
	actDone, err := sched.NextAction(st, qMoved, shTime(10, 0, 15))
	if err != nil || actDone.Kind != "done" || st.Phase != SweepPhaseDone {
		t.Fatalf("expected done, got %+v state=%+v err=%v", actDone, st, err)
	}

	// During call auction (09:22), LimitSweep must fall back from best5_cancel to PriceLimit
	aucSlices, err := sched.Plan(ParentOrder{
		ID:          "sw-auc",
		Symbol:      "600519.SH",
		Side:        brokerif.Buy,
		TotalVolume: 200,
		StartTime:   shTime(9, 22, 0),
	}, Quote{Symbol: "600519.SH", Ask1: 100.00, LimitUp: 110.00, LimitDown: 90.00})
	if err != nil || len(aucSlices) != 1 || aucSlices[0].PriceType != brokerif.PriceLimit {
		t.Fatalf("call auction sweep must use PriceLimit, got %+v err=%v", aucSlices, err)
	}
}

func TestTWAPSpreadsSparseLotsOverWholeWindow(t *testing.T) {
	start := time.Date(2026, 12, 24, 10, 0, 0, 0, tradecal.Shanghai())
	q := Quote{Symbol: "600519.SH", Bid1: 9.99, Ask1: 10, Last: 10, LimitUp: 11, LimitDown: 9}
	for _, tc := range []struct {
		sym string
		vol int
	}{{"600519.SH", 1000}, {"688981.SH", 1000}} {
		q.Symbol = tc.sym
		got, err := NewTWAPScheduler(time.Minute, 0).Plan(ParentOrder{Symbol: tc.sym, Side: brokerif.Buy, TotalVolume: tc.vol, StartTime: start, EndTime: start.Add(30 * time.Minute)}, q)
		if err != nil {
			t.Fatal(err)
		}
		sum, half := 0, 0
		for _, c := range got {
			sum += c.Volume
			if c.ScheduledAt.Before(start.Add(15 * time.Minute)) {
				half += c.Volume
			}
		}
		if sum != tc.vol || half < tc.vol*4/10 || half > tc.vol*6/10 {
			t.Fatalf("%s: total %d, first half %d; want an even spread", tc.sym, sum, half)
		}
		if last := got[len(got)-1].ScheduledAt; last.Before(start.Add(24 * time.Minute)) {
			t.Fatalf("%s: last slice at %s leaves the window tail unused", tc.sym, last.Format("15:04"))
		}
	}
}
