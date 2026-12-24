package ems

import (
	"context"
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	"server/pkg/ashare"
	"server/pkg/brokerif"
	"server/pkg/tradecal"
)

func shTime(hour, min, sec int) time.Time {
	return time.Date(2026, 12, 24, hour, min, sec, 0, tradecal.Shanghai())
}

func near(a, b, tol float64) bool {
	return math.Abs(a-b) <= tol
}

// ---------------------------------------------------------------------------
// 1. Price Cage & Tick Rounding Tests
// ---------------------------------------------------------------------------

func TestCageRulesAllBoardsAndTicks(t *testing.T) {
	cases := []struct {
		name      string
		sym       string
		side      brokerif.Side
		bench     float64
		wantBound float64
		wantBoard BoardType
		wantTick  float64
	}{
		{"SHMain_Buy_2pct", "600519.SH", brokerif.Buy, 10.00, 10.20, BoardSHMain, 0.01},
		{"SHMain_Buy_10tick", "600519.SH", brokerif.Buy, 3.00, 3.10, BoardSHMain, 0.01},
		{"SHMain_Sell_2pct", "600519.SH", brokerif.Sell, 10.00, 9.80, BoardSHMain, 0.01},
		{"SHMain_Sell_10tick", "600519.SH", brokerif.Sell, 3.00, 2.90, BoardSHMain, 0.01},
		{"SHMain_Buy_Floor", "600519.SH", brokerif.Buy, 10.01, 10.21, BoardSHMain, 0.01},   // 10.2102 -> 10.21
		{"SHMain_Sell_Ceil", "600519.SH", brokerif.Sell, 10.01, 9.81, BoardSHMain, 0.01},   // 9.8098 -> 9.81
		{"SZMain_Buy_10tick", "000001.SZ", brokerif.Buy, 4.00, 4.10, BoardSZMain, 0.01},    // 2%=0.08 < 0.10
		{"ChiNext_Buy_NoFloor", "300750.SZ", brokerif.Buy, 3.00, 3.06, BoardChiNext, 0.01}, // strictly 2%, no 10-tick floor
		{"ChiNext_Sell_NoFloor", "300750.SZ", brokerif.Sell, 3.00, 2.94, BoardChiNext, 0.01},
		{"ChiNext_301_Buy_NoFloor", "301001.SZ", brokerif.Buy, 3.00, 3.06, BoardChiNext, 0.01},
		{"STAR_Buy_NoFloor", "688981.SH", brokerif.Buy, 3.00, 3.06, BoardSTAR, 0.01},       // strictly 2%, no 10-tick floor
		{"STAR_Sell_NoFloor", "688981.SH", brokerif.Sell, 3.00, 2.94, BoardSTAR, 0.01},     // strictly 2%, no 10-tick floor
		{"BJ_Buy_5pct_Floor", "830001.BJ", brokerif.Buy, 10.50, 11.02, BoardBJ, 0.01},      // 11.025 -> 11.02
		{"BJ_Sell_5pct_Ceil", "830001.BJ", brokerif.Sell, 9.50, 9.03, BoardBJ, 0.01},       // 9.025 -> 9.03
		{"BJ_92_Buy_10tick", "920001.BJ", brokerif.Buy, 1.00, 1.10, BoardBJ, 0.01},         // 10-tick floor > 5%
		{"SH_ETF_Buy_001", "510300.SH", brokerif.Buy, 3.850, 3.927, BoardETF, 0.001},       // 3.850 * 1.02 = 3.927
		{"SH_ETF_Buy_10tick", "510300.SH", brokerif.Buy, 0.400, 0.410, BoardETF, 0.001},    // 10 ticks = 0.010 > 0.008
		{"SZ_ETF_Sell_001", "159915.SZ", brokerif.Sell, 2.123, 2.081, BoardETF, 0.001},     // 2.123*0.98=2.08054 -> ceil 2.081
		{"SH_CB_Sell_001", "113050.SH", brokerif.Sell, 115.125, 112.823, BoardCB, 0.001},   // 115.125*0.98=112.8225 -> ceil 112.823
		{"SZ_CB_Buy_001", "123118.SZ", brokerif.Buy, 120.005, 122.405, BoardCB, 0.001},     // 120.005*1.02=122.4051 -> floor 122.405
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bound, rule, err := CageBound(tc.sym, tc.side, tc.bench, 0)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if rule.Board != tc.wantBoard {
				t.Fatalf("board = %s, want %s", rule.Board, tc.wantBoard)
			}
			if !near(rule.TickSize, tc.wantTick, 1e-9) {
				t.Fatalf("tick = %v, want %v", rule.TickSize, tc.wantTick)
			}
			if !near(bound, tc.wantBound, 1e-9) {
				t.Fatalf("bound = %.4f, want %.4f", bound, tc.wantBound)
			}
			if !OnTick(bound, rule.TickSize) {
				t.Fatalf("bound %.6f is not on tick %.4f", bound, rule.TickSize)
			}
		})
	}
}

func TestClampPriceLimitsAndMissingBenchmark(t *testing.T) {
	// Cage upper (10.20) exceeds LimitUp (10.15) -> must clamp to LimitUp 10.15.
	q := Quote{
		Symbol:    "600519.SH",
		Bid1:      9.99,
		Ask1:      10.00,
		Last:      10.00,
		PrevClose: 9.23,
		LimitUp:   10.15,
		LimitDown: 8.31,
	}
	res, err := ClampPrice("600519.SH", brokerif.Buy, 10.50, q)
	if err != nil {
		t.Fatalf("ClampPrice failed: %v", err)
	}
	if !near(res.ClampedPrice, 10.15, 1e-9) || !res.Clamped || res.Reason != "limit_up_clamped" {
		t.Fatalf("unexpected limit-up clamp: %+v", res)
	}

	// Cage lower (9.79 on Bid1=9.99) is above LimitDown (8.31) -> must clamp to cage lower 9.80.
	// Note: 9.99 * 0.98 = 9.7902 -> ceil = 9.80.
	resSell, err := ClampPrice("600519.SH", brokerif.Sell, 8.50, q)
	if err != nil {
		t.Fatalf("ClampPrice sell failed: %v", err)
	}
	if !near(resSell.ClampedPrice, 9.80, 1e-9) || !resSell.Clamped || resSell.Reason != "cage_lower_clamped" {
		t.Fatalf("unexpected sell cage clamp: %+v", resSell)
	}

	// IsInsideCage checks both range and tick alignment.
	ok, err := IsInsideCage("600519.SH", brokerif.Sell, 9.80, q)
	if err != nil || !ok {
		t.Fatalf("expected 9.80 inside cage, got ok=%v err=%v", ok, err)
	}
	okOffTick, err := IsInsideCage("600519.SH", brokerif.Sell, 9.805, q)
	if err != nil || okOffTick {
		t.Fatalf("off-tick 9.805 must not be inside cage")
	}

	// Missing benchmark (没取到 != 0): must fail with ErrMissingBenchmark.
	_, err = ClampPrice("600519.SH", brokerif.Buy, 10.00, Quote{Symbol: "600519.SH"})
	if !errors.Is(err, ErrMissingBenchmark) {
		t.Fatalf("expected ErrMissingBenchmark, got %v", err)
	}

	// NaN / non-positive desired price must fail with ErrInvalidPrice.
	_, err = ClampPrice("600519.SH", brokerif.Buy, math.NaN(), q)
	if !errors.Is(err, ErrInvalidPrice) {
		t.Fatalf("expected ErrInvalidPrice for NaN, got %v", err)
	}

	// RuleForSymbol must reject NaN, Inf, and negative tick overrides (not silently ignore them).
	for _, badTick := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -0.01} {
		if _, err := RuleForSymbol("600519.SH", badTick); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("RuleForSymbol(tick=%v) expected ErrInvalidConfig, got %v", badTick, err)
		}
	}

	// CageBound must reject invalid sides.
	if _, _, err := CageBound("600519.SH", brokerif.Side("invalid"), 10.00, 0); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("CageBound invalid side expected ErrInvalidConfig, got %v", err)
	}
}

func TestRoundTickModes(t *testing.T) {
	if got := RoundTick(10.2102, 0.01, RoundFloor); !near(got, 10.21, 1e-9) {
		t.Fatalf("floor 10.2102 = %v", got)
	}
	if got := RoundTick(9.8098, 0.01, RoundCeil); !near(got, 9.81, 1e-9) {
		t.Fatalf("ceil 9.8098 = %v", got)
	}
	if got := RoundTick(3.1234, 0.001, RoundNearest); !near(got, 3.123, 1e-9) {
		t.Fatalf("nearest 3.1234 = %v", got)
	}
	if got := RoundTick(3.1234, 0.001, RoundCeil); !near(got, 3.124, 1e-9) {
		t.Fatalf("ceil 3.1234 = %v", got)
	}
	// Exact multiple must not drift under floor/ceil.
	if got := RoundTick(10.21, 0.01, RoundFloor); !near(got, 10.21, 1e-9) {
		t.Fatalf("exact floor 10.21 drifted to %v", got)
	}
	if got := RoundTick(9.81, 0.01, RoundCeil); !near(got, 9.81, 1e-9) {
		t.Fatalf("exact ceil 9.81 drifted to %v", got)
	}
}

// ---------------------------------------------------------------------------
// 2. TWAP Scheduler Tests
// ---------------------------------------------------------------------------

func TestTWAPSchedulerLunchBreakAndLotLegality(t *testing.T) {
	twap := NewTWAPScheduler(5*time.Minute, 1)
	q := Quote{Symbol: "600519.SH", Bid1: 100.00, Ask1: 100.01, Last: 100.00, LimitUp: 110.00, LimitDown: 90.00}

	// Window spans lunch break 11:30-13:00 -> exactly 4 slots: 11:20, 11:25, 13:00, 13:05.
	parent := ParentOrder{
		ID:          "twap-1",
		Symbol:      "600519.SH",
		Side:        brokerif.Buy,
		TotalVolume: 1000,
		StartTime:   shTime(11, 20, 0),
		EndTime:     shTime(13, 10, 0),
	}
	slices, err := twap.Plan(parent, q)
	if err != nil {
		t.Fatalf("TWAP Plan failed: %v", err)
	}
	if len(slices) != 4 {
		t.Fatalf("expected 4 slices skipping lunch, got %d: %+v", len(slices), slices)
	}
	totalVol := 0
	for _, s := range slices {
		h, m, _ := s.ScheduledAt.In(tradecal.Shanghai()).Clock()
		minOfDay := h*60 + m
		if minOfDay >= 11*60+30 && minOfDay < 13*60 {
			t.Fatalf("slice scheduled during lunch break: %v", s.ScheduledAt)
		}
		if s.Volume%100 != 0 || s.Volume <= 0 {
			t.Fatalf("buy slice volume %d violates 100-lot rule", s.Volume)
		}
		if !near(s.Price, 100.02, 1e-9) { // Ask1 + 1 tick
			t.Fatalf("slice price = %v, want 100.02", s.Price)
		}
		totalVol += s.Volume
	}
	if totalVol != 1000 {
		t.Fatalf("total TWAP buy volume = %d, want 1000", totalVol)
	}

	// Odd-lot sell: 250 shares available across 3 slots -> must remain legal sequentially.
	oddSell := ParentOrder{
		Symbol:          "000001.SZ",
		Side:            brokerif.Sell,
		TotalVolume:     250,
		AvailableVolume: 250,
		StartTime:       shTime(10, 0, 0),
		EndTime:         shTime(10, 15, 0),
	}
	qSZ := Quote{Symbol: "000001.SZ", Bid1: 12.00, Ask1: 12.01, Last: 12.00, LimitUp: 13.20, LimitDown: 10.80}
	sellSlices, err := twap.Plan(oddSell, qSZ)
	if err != nil {
		t.Fatalf("odd-lot TWAP sell failed: %v", err)
	}
	remAvail := 250
	sold := 0
	for _, s := range sellSlices {
		legal, err := ashare.CanSell("000001.SZ", remAvail, s.Volume)
		if err != nil || !legal {
			t.Fatalf("illegal sequential sell slice %d with avail %d", s.Volume, remAvail)
		}
		remAvail -= s.Volume
		sold += s.Volume
	}
	if sold != 250 {
		t.Fatalf("sold = %d, want 250", sold)
	}

	// STAR board min-lot (200) and MaxOrderVolume (100,000) splitting.
	starParent := ParentOrder{
		Symbol:      "688981.SH",
		Side:        brokerif.Buy,
		TotalVolume: 250_000,
		StartTime:   shTime(9, 30, 0),
		EndTime:     shTime(9, 35, 0),
	}
	qSTAR := Quote{Symbol: "688981.SH", Bid1: 50.00, Ask1: 50.05, Last: 50.02, LimitUp: 60.00, LimitDown: 40.00}
	starSlices, err := twap.Plan(starParent, qSTAR)
	if err != nil {
		t.Fatalf("STAR TWAP failed: %v", err)
	}
	starTotal := 0
	for _, s := range starSlices {
		if s.Volume < 200 || s.Volume > 100_000 {
			t.Fatalf("STAR slice volume %d outside [200, 100000]", s.Volume)
		}
		starTotal += s.Volume
	}
	if starTotal != 250_000 {
		t.Fatalf("STAR total = %d, want 250000", starTotal)
	}
}

// ---------------------------------------------------------------------------
// 3. A-share U-Shaped VWAP (UVWAP) Tests
// ---------------------------------------------------------------------------

func TestUVWAPSchedulerOpenCloseWeighting(t *testing.T) {
	prof := DefaultAShareUProfile()
	if len(prof) != 240 {
		t.Fatalf("profile len = %d, want 240", len(prof))
	}
	pSum := 0.0
	for _, w := range prof {
		pSum += w
	}
	if !near(pSum, 1.0, 1e-9) {
		t.Fatalf("profile sum = %v, want 1.0", pSum)
	}

	uvwap := NewUVWAPScheduler(30*time.Minute, nil, 0)
	parent := ParentOrder{
		ID:          "uvwap-1",
		Symbol:      "600519.SH",
		Side:        brokerif.Buy,
		TotalVolume: 100_000,
		StartTime:   shTime(9, 30, 0),
		EndTime:     shTime(15, 0, 0),
	}
	q := Quote{Symbol: "600519.SH", Bid1: 1500.00, Ask1: 1500.10, Last: 1500.00, LimitUp: 1650.00, LimitDown: 1350.00}
	slices, err := uvwap.Plan(parent, q)
	if err != nil {
		t.Fatalf("UVWAP Plan failed: %v", err)
	}
	if len(slices) != 8 {
		t.Fatalf("expected 8 thirty-minute buckets across 4h trading day, got %d", len(slices))
	}

	openVol := slices[0].Volume   // 09:30-10:00
	midAMVol := slices[2].Volume  // 10:30-11:00
	midPMVol := slices[4].Volume  // 13:00-13:30
	closeVol := slices[7].Volume  // 14:30-15:00

	if openVol <= midAMVol*2 || openVol <= midPMVol*2 {
		t.Fatalf("expected open 30m vol (%d) > 2x midday vols (AM=%d, PM=%d)", openVol, midAMVol, midPMVol)
	}
	if closeVol <= midAMVol*2 || closeVol <= midPMVol*2 {
		t.Fatalf("expected close 30m vol (%d) > 2x midday vols (AM=%d, PM=%d)", closeVol, midAMVol, midPMVol)
	}

	total := 0
	for _, s := range slices {
		if s.Algo != "UVWAP" {
			t.Fatalf("algo = %s, want UVWAP", s.Algo)
		}
		if s.Volume%100 != 0 {
			t.Fatalf("slice volume %d not multiple of 100", s.Volume)
		}
		total += s.Volume
	}
	if total != 100_000 {
		t.Fatalf("total UVWAP volume = %d, want 100000", total)
	}
}

// ---------------------------------------------------------------------------
// 4. POV Scheduler (3%-5% Compliance Cap) Tests
// ---------------------------------------------------------------------------

func TestPOVSchedulerComplianceCap(t *testing.T) {
	// Exceeding 5% regulatory hard cap or passing NaN/Inf/negative params must be rejected.
	if _, err := NewPOVScheduler(0.06, 0.03, 0.08, 0); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig when maxCap > 0.05, got %v", err)
	}
	for _, tc := range [][3]float64{
		{math.NaN(), 0.03, 0.05},
		{0.04, math.NaN(), 0.05},
		{0.04, 0.03, math.NaN()},
		{0.04, 0.03, math.Inf(1)},
		{-0.01, 0.03, 0.05},
		{0.04, -0.01, 0.05},
		{0.04, 0.03, -0.01},
	} {
		if _, err := NewPOVScheduler(tc[0], tc[1], tc[2], 0); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("NewPOVScheduler(%v) expected ErrInvalidConfig, got %v", tc, err)
		}
	}

	pov, err := NewPOVScheduler(0.04, 0.03, 0.05, 0)
	if err != nil {
		t.Fatalf("NewPOVScheduler failed: %v", err)
	}
	q := Quote{Symbol: "600519.SH", Bid1: 100.00, Ask1: 100.05, Last: 100.02, LimitUp: 110.00, LimitDown: 90.00, At: shTime(10, 5, 0)}

	// High urgency (1.0) -> 5% cap on 10,000 market volume = 500 shares.
	parentHigh := ParentOrder{Symbol: "600519.SH", Side: brokerif.Buy, TotalVolume: 5000, Urgency: 1.0}
	child, skip, err := pov.NextSlice(parentHigh, 5000, 10_000, q, 0)
	if err != nil || skip != "" || child == nil {
		t.Fatalf("POV high urgency failed: child=%+v skip=%q err=%v", child, skip, err)
	}
	if child.Volume != 500 {
		t.Fatalf("POV volume = %d, want 500 (5%% of 10000)", child.Volume)
	}

	// Default target (Urgency=0 -> 4% of 10,000 = 400 shares).
	parentMid := ParentOrder{Symbol: "600519.SH", Side: brokerif.Buy, TotalVolume: 5000, Urgency: 0}
	childMid, skip, err := pov.NextSlice(parentMid, 5000, 10_000, q, 1)
	if err != nil || skip != "" || childMid == nil || childMid.Volume != 400 {
		t.Fatalf("POV target failed: child=%+v skip=%q err=%v", childMid, skip, err)
	}

	// Zero market volume -> skipped cleanly (no fabricated volume).
	childZero, skip, err := pov.NextSlice(parentHigh, 5000, 0, q, 2)
	if err != nil || childZero != nil || skip != "no_market_volume" {
		t.Fatalf("expected no_market_volume skip, got child=%+v skip=%q err=%v", childZero, skip, err)
	}

	// Tiny market volume (1,500 * 5% = 75 < 100 min lot) -> skipped (never rounds up past 5%).
	childTiny, skip, err := pov.NextSlice(parentHigh, 5000, 1500, q, 3)
	if err != nil || childTiny != nil || skip != "below_min_lot" {
		t.Fatalf("expected below_min_lot skip, got child=%+v skip=%q err=%v", childTiny, skip, err)
	}

	// Multi-slice POV Sell with odd lot (250 shares) keeping ParentOrder immutable:
	// Slice 1: remaining=250, mktVol=2000 (5%=100) -> sells 100, remaining becomes 150.
	// Slice 2: remaining=150, mktVol=2000 (5%=100) -> sells 100, remaining becomes 50.
	// Slice 3: remaining=50,  mktVol=2000 (5%=100) -> sells final odd-lot 50 cleanly!
	sellParent := ParentOrder{
		Symbol:          "000001.SZ",
		Side:            brokerif.Sell,
		TotalVolume:     250,
		AvailableVolume: 250,
		Urgency:         1.0,
	}
	qSell := Quote{Symbol: "000001.SZ", Bid1: 12.00, Ask1: 12.01, Last: 12.00, LimitUp: 13.20, LimitDown: 10.80, At: shTime(10, 10, 0)}
	rem := 250
	var soldSlices []int
	for i := 0; i < 3; i++ {
		ch, sk, err := pov.NextSlice(sellParent, rem, 2000, qSell, i)
		if err != nil || sk != "" || ch == nil {
			t.Fatalf("POV odd-lot sell slice %d failed: rem=%d ch=%+v skip=%q err=%v", i, rem, ch, sk, err)
		}
		legal, err := ashare.CanSell("000001.SZ", rem, ch.Volume)
		if err != nil || !legal {
			t.Fatalf("slice %d volume %d illegal for rem %d", i, ch.Volume, rem)
		}
		soldSlices = append(soldSlices, ch.Volume)
		rem -= ch.Volume
	}
	if rem != 0 || len(soldSlices) != 3 || soldSlices[0] != 100 || soldSlices[1] != 100 || soldSlices[2] != 50 {
		t.Fatalf("expected [100 100 50] with rem=0, got slices=%v rem=%d", soldSlices, rem)
	}
}

// ---------------------------------------------------------------------------
// 5. CallAuctionRouter Tests (09:20-09:25 & 14:57-15:00)
// ---------------------------------------------------------------------------

func TestCallAuctionRouterWindowsAndOffsets(t *testing.T) {
	router := NewCallAuctionRouter(5, 0) // +5 ticks buy, -5 ticks sell
	q := Quote{
		Symbol:    "000001.SZ",
		Last:      10.00,
		PrevClose: 9.80,
		LimitUp:   10.78,
		LimitDown: 8.82,
	}

	// Morning non-cancellable call auction (09:22:00) buy -> 10.00 + 0.05 = 10.05.
	buyParent := ParentOrder{Symbol: "000001.SZ", Side: brokerif.Buy, TotalVolume: 500}
	orders, err := router.Route(buyParent, q, shTime(9, 22, 0))
	if err != nil || len(orders) != 1 {
		t.Fatalf("morning auction buy failed: %+v err=%v", orders, err)
	}
	if !near(orders[0].Price, 10.05, 1e-9) || orders[0].PriceType != brokerif.PriceLimit {
		t.Fatalf("unexpected morning auction order: %+v", orders[0])
	}

	// Closing call auction (14:58:30) sell with aggressive offset clamped at LimitDown.
	aggRouter := NewCallAuctionRouter(0, 1500) // 15% offset -> hits LimitDown 8.82
	sellParent := ParentOrder{Symbol: "000001.SZ", Side: brokerif.Sell, TotalVolume: 500, AvailableVolume: 500}
	closeOrders, err := aggRouter.Route(sellParent, q, shTime(14, 58, 30))
	if err != nil || len(closeOrders) != 1 {
		t.Fatalf("closing auction sell failed: %+v err=%v", closeOrders, err)
	}
	if !near(closeOrders[0].Price, 8.82, 1e-9) || !closeOrders[0].CageClamped {
		t.Fatalf("expected LimitDown clamp 8.82, got %+v", closeOrders[0])
	}

	// Outside call auction windows (09:19:59, 09:25:00, 10:30:00, 14:56:59, 15:00:00) -> ErrInvalidWindow.
	for _, badTime := range []time.Time{
		shTime(9, 19, 59),
		shTime(9, 25, 0),
		shTime(10, 30, 0),
		shTime(14, 56, 59),
		shTime(15, 0, 0),
	} {
		if _, err := router.Route(buyParent, q, badTime); !errors.Is(err, ErrInvalidWindow) {
			t.Fatalf("expected ErrInvalidWindow at %v, got %v", badTime, err)
		}
	}

	// ETF 0.001 tick offset in closing auction.
	etfRouter := NewCallAuctionRouter(3, 0) // +0.003
	qETF := Quote{Symbol: "510300.SH", Last: 3.850, LimitUp: 4.235, LimitDown: 3.465}
	etfOrders, err := etfRouter.Route(ParentOrder{Symbol: "510300.SH", Side: brokerif.Buy, TotalVolume: 1000}, qETF, shTime(14, 58, 0))
	if err != nil || len(etfOrders) != 1 || !near(etfOrders[0].Price, 3.853, 1e-9) {
		t.Fatalf("ETF closing auction failed: %+v err=%v", etfOrders, err)
	}

	// Regression: fail closed when daily [LimitDown, LimitUp] clamping would breach parent.LimitPrice.
	buyBelowDown := ParentOrder{Symbol: "000001.SZ", Side: brokerif.Buy, TotalVolume: 500, LimitPrice: 8.50} // < LimitDown 8.82
	if _, err := router.Route(buyBelowDown, q, shTime(9, 22, 0)); !errors.Is(err, ErrInvalidPrice) {
		t.Fatalf("buy LimitPrice < LimitDown must fail closed with ErrInvalidPrice, got %v", err)
	}
	sellAboveUp := ParentOrder{Symbol: "000001.SZ", Side: brokerif.Sell, TotalVolume: 500, AvailableVolume: 500, LimitPrice: 11.00} // > LimitUp 10.78
	if _, err := router.Route(sellAboveUp, q, shTime(14, 58, 0)); !errors.Is(err, ErrInvalidPrice) {
		t.Fatalf("sell LimitPrice > LimitUp must fail closed with ErrInvalidPrice, got %v", err)
	}
	// Regression: invalid side and non-finite OffsetBps must be rejected.
	if _, err := router.Route(ParentOrder{Symbol: "000001.SZ", Side: "hold", TotalVolume: 500}, q, shTime(9, 22, 0)); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("invalid side expected ErrInvalidConfig, got %v", err)
	}
	nanRouter := NewCallAuctionRouter(0, math.NaN())
	if _, err := nanRouter.Route(buyParent, q, shTime(9, 22, 0)); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("NaN OffsetBps expected ErrInvalidConfig, got %v", err)
	}
}

// ---------------------------------------------------------------------------
// 6. ProtectiveExit Tests (best5_cancel inside cage)
// ---------------------------------------------------------------------------

func TestProtectiveExitBest5CancelInsideCage(t *testing.T) {
	pe := NewProtectiveExit()

	// Continuous auction on SH Main -> best5_cancel at exact sell cage floor (9.80).
	qMain := Quote{Symbol: "600519.SH", Bid1: 10.00, Ask1: 10.01, Last: 10.00, LimitUp: 11.00, LimitDown: 9.00}
	orders, err := pe.PlanExit("600519.SH", 1200, qMain, shTime(10, 15, 0))
	if err != nil || len(orders) != 1 {
		t.Fatalf("ProtectiveExit main failed: %+v err=%v", orders, err)
	}
	if orders[0].PriceType != brokerif.PriceBest5Cancel {
		t.Fatalf("expected PriceBest5Cancel, got %s", orders[0].PriceType)
	}
	if !near(orders[0].Price, 9.80, 1e-9) {
		t.Fatalf("expected sell cage floor 9.80, got %v", orders[0].Price)
	}
	inside, err := IsInsideCage("600519.SH", brokerif.Sell, orders[0].Price, qMain)
	if err != nil || !inside {
		t.Fatalf("protective exit price %v must be strictly inside cage", orders[0].Price)
	}

	// STAR stock at low price 3.00 -> strict -2% (2.94, no 10-tick floor) + volume split > 100k.
	qSTAR := Quote{Symbol: "688981.SH", Bid1: 3.00, Ask1: 3.01, Last: 3.00, LimitUp: 3.60, LimitDown: 2.40}
	starOrders, err := pe.PlanExit("688981.SH", 250_000, qSTAR, shTime(13, 30, 0))
	if err != nil || len(starOrders) != 3 {
		t.Fatalf("ProtectiveExit STAR split failed: len=%d err=%v", len(starOrders), err)
	}
	sumQty := 0
	for _, o := range starOrders {
		if o.PriceType != brokerif.PriceBest5Cancel || !near(o.Price, 2.94, 1e-9) {
			t.Fatalf("unexpected STAR exit order: %+v", o)
		}
		sumQty += o.Volume
	}
	if sumQty != 250_000 {
		t.Fatalf("STAR exit sum = %d, want 250000", sumQty)
	}

	// Call auction fallback -> PriceLimit at LimitDown across BOTH 09:15-09:20 and 09:20-09:25.
	for _, aucTime := range []time.Time{shTime(9, 17, 0), shTime(9, 23, 0), shTime(14, 58, 0)} {
		aucOrders, err := pe.PlanExit("600519.SH", 500, qMain, aucTime)
		if err != nil || len(aucOrders) != 1 || aucOrders[0].PriceType != brokerif.PriceLimit || !near(aucOrders[0].Price, 9.00, 1e-9) {
			t.Fatalf("expected call auction limit fallback at 9.00 for %v, got %+v err=%v", aucTime, aucOrders, err)
		}
	}
	// Call auction fallback with NaN Last/LimitDown must not produce NaN price.
	qNaN := Quote{Symbol: "600519.SH", Last: math.NaN(), LimitDown: math.NaN(), Bid1: 10.00}
	nanOrders, err := pe.PlanExit("600519.SH", 500, qNaN, shTime(9, 17, 0))
	if err != nil || len(nanOrders) != 1 || math.IsNaN(nanOrders[0].Price) || !near(nanOrders[0].Price, 9.80, 1e-9) {
		t.Fatalf("call auction NaN guard failed: %+v err=%v", nanOrders, err)
	}

	// BJ exchange fallback -> PriceLimit inside ±5% cage.
	qBJ := Quote{Symbol: "830001.BJ", Bid1: 10.00, Ask1: 10.02, Last: 10.00, LimitUp: 13.00, LimitDown: 7.00}
	bjOrders, err := pe.PlanExit("830001.BJ", 500, qBJ, shTime(10, 30, 0))
	if err != nil || len(bjOrders) != 1 || bjOrders[0].PriceType != brokerif.PriceLimit || !near(bjOrders[0].Price, 9.50, 1e-9) {
		t.Fatalf("expected BJ limit fallback at 9.50, got %+v err=%v", bjOrders, err)
	}
}

// ---------------------------------------------------------------------------
// 7. SellFirstWaveRebalancer Tests (Wave 1 -> Wave 2 -> Wave 3 & Cash Invariant)
// ---------------------------------------------------------------------------

type mockDispatcher struct {
	events       *[]string
	fillRatio    map[string]float64 // Optional partial fill ratio per symbol
	fee          ashare.Fee
	orderCounter int
}

func (m *mockDispatcher) Submit(_ context.Context, order ChildOrder) (FillReport, error) {
	m.orderCounter++
	*m.events = append(*m.events, fmt.Sprintf("%s:%s:%s:%d", order.Algo, order.Side, order.Symbol, order.Volume))
	ratio := 1.0
	if r, ok := m.fillRatio[order.Symbol]; ok {
		ratio = r
	}
	filled := int(math.Floor(float64(order.Volume) * ratio))
	gross := float64(filled) * order.Price
	fee := 0.0
	if filled > 0 {
		fee = m.fee.Cost(gross, order.Side == brokerif.Sell)
	}
	delta := gross - fee
	if order.Side == brokerif.Buy {
		delta = -(gross + fee)
	}
	return FillReport{
		OrderID:      fmt.Sprintf("ord-%d", m.orderCounter),
		Symbol:       order.Symbol,
		Side:         order.Side,
		RequestedQty: order.Volume,
		FilledQty:    filled,
		AvgPrice:     order.Price,
		Fee:          fee,
		NetCashDelta: delta,
	}, nil
}

type mockVerifier struct {
	events       *[]string
	verifiedCash float64
	useExpected  bool
	err          error
}

func (v *mockVerifier) VerifyAvailableCash(_ context.Context, expected float64) (float64, error) {
	*v.events = append(*v.events, "Wave2:VerifyCash")
	if v.err != nil {
		return 0, v.err
	}
	if v.useExpected {
		return expected, nil
	}
	return v.verifiedCash, nil
}

func TestSellFirstWaveRebalancerCashInvariantAndSkips(t *testing.T) {
	var events []string
	fee := ashare.DefaultFee()
	disp := &mockDispatcher{
		events: &events,
		fee:    fee,
		// Simulate partial fill (50%) on 600000.SH sell so verified cash is less than ideal.
		fillRatio: map[string]float64{"600000.SH": 0.5},
	}
	verifier := &mockVerifier{
		events:      &events,
		useExpected: true, // Returns actual settled cash from Wave 1 partial fill
	}

	reb, err := NewSellFirstWaveRebalancer(disp, verifier)
	if err != nil {
		t.Fatalf("NewSellFirstWaveRebalancer failed: %v", err)
	}

	req := RebalanceRequest{
		InitialCash: 1000.0,
		Holdings: []Holding{
			{Symbol: "600000.SH", TotalQty: 1000, BoughtToday: 400}, // 600 sellable, 400 T+1 locked
			{Symbol: "600001.SH", TotalQty: 500, BoughtToday: 500},  // Fully T+1 locked
			{Symbol: "600002.SH", TotalQty: 500, BoughtToday: 0},    // Limit-down sealed
		},
		Targets: []TargetAllocation{
			{Symbol: "600000.SH", TargetQty: 0},    // Want to sell 1000 -> cap to 600
			{Symbol: "600001.SH", TargetQty: 0},    // Fully skipped (t1_locked)
			{Symbol: "600002.SH", TargetQty: 0},    // Fully skipped (limit_down_sealed)
			{Symbol: "000001.SZ", TargetQty: 1000}, // Want to buy 1000 @ 10.00 (~10,005 CNY)
			{Symbol: "300750.SZ", TargetQty: 500},  // Want to buy 500 @ 10.00 (~5,005 CNY)
			{Symbol: "600519.SH", TargetQty: 100},  // Limit-up sealed -> skipped
		},
		Quotes: map[string]Quote{
			"600000.SH": {Symbol: "600000.SH", Bid1: 10.00, Ask1: 10.01, Bid1Vol: 5000, Ask1Vol: 5000, Last: 10.00, LimitUp: 11.00, LimitDown: 9.00},
			"600001.SH": {Symbol: "600001.SH", Bid1: 10.00, Ask1: 10.01, Bid1Vol: 5000, Ask1Vol: 5000, Last: 10.00, LimitUp: 11.00, LimitDown: 9.00},
			"600002.SH": {Symbol: "600002.SH", Bid1: 0, Ask1: 9.00, Bid1Vol: 0, Ask1Vol: 99999, Last: 9.00, LimitUp: 11.00, LimitDown: 9.00},
			"000001.SZ": {Symbol: "000001.SZ", Bid1: 9.99, Ask1: 10.00, Bid1Vol: 5000, Ask1Vol: 5000, Last: 10.00, LimitUp: 11.00, LimitDown: 9.00},
			"300750.SZ": {Symbol: "300750.SZ", Bid1: 9.99, Ask1: 10.00, Bid1Vol: 5000, Ask1Vol: 5000, Last: 10.00, LimitUp: 12.00, LimitDown: 8.00},
			"600519.SH": {Symbol: "600519.SH", Bid1: 110.00, Ask1: 0, Bid1Vol: 99999, Ask1Vol: 0, Last: 110.00, LimitUp: 110.00, LimitDown: 90.00},
		},
		Fee:            fee,
		MinCashReserve: 100.0,
		At:             shTime(10, 30, 0),
	}

	rep, err := reb.Rebalance(context.Background(), req)
	if err != nil {
		t.Fatalf("Rebalance failed: %v", err)
	}

	// Verify strict wave ordering: Wave 1 sell -> Wave 2 VerifyCash -> Wave 3 buys.
	if len(events) < 3 {
		t.Fatalf("expected >= 3 wave events, got %v", events)
	}
	if events[0] != "SellFirstWave1:sell:600000.SH:600" {
		t.Fatalf("first event must be Wave 1 sell of 600 sellable shares, got %s", events[0])
	}
	if events[1] != "Wave2:VerifyCash" {
		t.Fatalf("second event must be Wave 2 cash verification, got %s", events[1])
	}
	for _, ev := range events[2:] {
		if ev[:14] != "SellFirstWave3" {
			t.Fatalf("expected Wave 3 buy after verification, got %s", ev)
		}
	}

	// Verify Wave 1 skip reasons (t1_partial_lock, t1_locked, limit_down_sealed).
	skipReasons := map[string]string{}
	for _, sk := range rep.SkippedSells {
		skipReasons[sk.Symbol] = sk.Reason
	}
	if skipReasons["600000.SH"] != "t1_partial_lock" {
		t.Fatalf("expected t1_partial_lock for 600000.SH, got %+v", rep.SkippedSells)
	}
	if skipReasons["600001.SH"] != "t1_locked" {
		t.Fatalf("expected t1_locked for 600001.SH, got %+v", rep.SkippedSells)
	}
	if skipReasons["600002.SH"] != "limit_down_sealed" {
		t.Fatalf("expected limit_down_sealed for 600002.SH, got %+v", rep.SkippedSells)
	}

	// Verify limit-up sealed buy skipped.
	buySkipReasons := map[string]string{}
	for _, sk := range rep.SkippedBuys {
		buySkipReasons[sk.Symbol] = sk.Reason
	}
	if buySkipReasons["600519.SH"] != "limit_up_sealed" {
		t.Fatalf("expected limit_up_sealed for 600519.SH, got %+v", rep.SkippedBuys)
	}

	// Verify scaling occurred (300 filled @ 10 = ~2993.47 + 1000 initial = ~3993.47 verified -> ~3893.47 usable << 15,010 wanted).
	if rep.ScaleFactor <= 0 || rep.ScaleFactor >= 1 {
		t.Fatalf("expected scaled down ScaleFactor in (0,1), got %v", rep.ScaleFactor)
	}

	// HARD CASH INVARIANT: TotalBuyOutlay <= UsableCash <= VerifiedAvailableCash.
	if rep.TotalBuyOutlay > rep.UsableCash+1e-9 {
		t.Fatalf("CASH INVARIANT VIOLATED: TotalBuyOutlay %.2f > UsableCash %.2f", rep.TotalBuyOutlay, rep.UsableCash)
	}
	if rep.UsableCash > rep.VerifiedAvailableCash+1e-9 {
		t.Fatalf("UsableCash %.2f > VerifiedAvailableCash %.2f", rep.UsableCash, rep.VerifiedAvailableCash)
	}
	if rep.TotalBuyOutlay <= 0 {
		t.Fatalf("expected non-zero Wave 3 buys within usable cash %.2f", rep.UsableCash)
	}
}

func TestSellFirstWaveRebalancerFeeBudgetTrimAndFailClosed(t *testing.T) {
	// Edge case: verified cash is exactly 2002.00; buying 2 stocks × 100 shares @ 10.00
	// costs 1005.10 + 1005.10 = 2010.20 (MinCommission = 5 each) -> must trim 1 order
	// so TotalBuyOutlay strictly stays <= 2002.00!
	var events []string
	fee := ashare.DefaultFee()
	disp := &mockDispatcher{events: &events, fee: fee}
	verifier := &mockVerifier{events: &events, verifiedCash: 2002.00}

	reb, _ := NewSellFirstWaveRebalancer(disp, verifier)
	rep, err := reb.Rebalance(context.Background(), RebalanceRequest{
		InitialCash: 2002.00,
		Targets: []TargetAllocation{
			{Symbol: "000001.SZ", TargetQty: 100},
			{Symbol: "600000.SH", TargetQty: 100},
		},
		Quotes: map[string]Quote{
			"000001.SZ": {Symbol: "000001.SZ", Ask1: 10.00, Bid1: 9.99, Ask1Vol: 1000, Bid1Vol: 1000, Last: 10.00},
			"600000.SH": {Symbol: "600000.SH", Ask1: 10.00, Bid1: 9.99, Ask1Vol: 1000, Bid1Vol: 1000, Last: 10.00},
		},
		Fee: fee,
		At:  shTime(10, 0, 0),
	})
	if err != nil {
		t.Fatalf("Rebalance tight-fee failed: %v", err)
	}
	if rep.TotalBuyOutlay > rep.UsableCash+1e-9 {
		t.Fatalf("fee-tight cash invariant violated: outlay %.2f > usable %.2f", rep.TotalBuyOutlay, rep.UsableCash)
	}
	if len(rep.Wave3Fills) != 1 {
		t.Fatalf("expected exactly 1 buy after fee trimming, got %d", len(rep.Wave3Fills))
	}

	// Fail-closed Wave 2 settlement verification failure -> zero Wave 3 orders submitted.
	events = nil
	failVerifier := &mockVerifier{events: &events, err: errors.New("broker timeout")}
	rebFail, _ := NewSellFirstWaveRebalancer(disp, failVerifier)
	repFail, err := rebFail.Rebalance(context.Background(), RebalanceRequest{
		InitialCash: 50000,
		Targets:     []TargetAllocation{{Symbol: "000001.SZ", TargetQty: 1000}},
		Quotes: map[string]Quote{
			"000001.SZ": {Symbol: "000001.SZ", Ask1: 10.00, Bid1: 9.99, Ask1Vol: 1000, Bid1Vol: 1000, Last: 10.00},
		},
		Fee: fee,
	})
	if !errors.Is(err, ErrSettlementFailed) {
		t.Fatalf("expected ErrSettlementFailed, got %v", err)
	}
	if len(repFail.Wave3Fills) != 0 || len(repFail.Wave3Planned) != 0 {
		t.Fatalf("fail-closed violation: Wave 3 orders must be empty on settlement failure")
	}
}
