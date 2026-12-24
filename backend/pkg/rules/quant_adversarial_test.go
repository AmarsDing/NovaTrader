package rules

import (
	"math"
	"sync"
	"testing"
)

func TestAdversarialExitV2MissingVWAPAndNonFinitePositionGuards(t *testing.T) {
	price := DefaultPrice()

	// 1. P4b trailing profit lock: Peak >= AvgCost*(1+minLock), price still above trailing drawdown,
	//    VWAP is nil / NaN / +Inf / -Inf / 0 / -5 -> MUST NOT falsely trigger VWAP exit!
	trailSnap := firstBoardSnap()
	trailSnap.Stage = StageWarm
	// AvgCost=10.00, Peak=10.80 (+8% >= 6%), Close=10.65 (only -1.39% off peak, well above trailing DD).
	trailSnap.Today = &Bar{Open: 10.50, High: 10.80, Low: 10.45, Close: 10.65}
	pos := Position{Symbol: "600000.SH", Quantity: 1000, Available: 1000, AvgCost: 10.00, HoldDays: 1}

	for _, vwap := range []*float64{
		nil,
		Float64Ptr(math.NaN()),
		Float64Ptr(math.Inf(1)),
		Float64Ptr(math.Inf(-1)),
		Float64Ptr(0),
		Float64Ptr(-5.0),
	} {
		dec := ExitV2(trailSnap, pos, ExitContext{
			PeakPrice: Float64Ptr(10.80),
			VWAP:      vwap,
		}, price)
		if dec.Triggered {
			t.Fatalf("missing/invalid VWAP=%v must NOT trigger P4b VWAP exit: %+v", vwap, dec)
		}
	}

	// Valid VWAP above current price (10.72 > 10.65 > AvgCost 10.00) DOES trigger P4b VWAP lock!
	decValid := ExitV2(trailSnap, pos, ExitContext{
		PeakPrice: Float64Ptr(10.80),
		VWAP:      Float64Ptr(10.72),
	}, price)
	if !decValid.Triggered || decValid.Tier != ExitTierP4 || decValid.Plan.ExitKind != ExitTrailingVWAP {
		t.Fatalf("valid VWAP breach in profit must trigger P4b: %+v", decValid)
	}

	// 2. Non-finite StopLoss (+Inf / NaN) or TakeProfit (+Inf / NaN) must NEVER falsely fire P0/P4.
	posBad := Position{
		Symbol: "600000.SH", Quantity: 1000, Available: 1000,
		AvgCost:    math.NaN(),
		StopLoss:   math.Inf(1),
		TakeProfit: math.Inf(-1),
		HoldDays:   1,
	}
	if dec := ExitV2(trailSnap, posBad, ExitContext{PeakPrice: Float64Ptr(10.80)}, price); dec.Triggered {
		t.Fatalf("+Inf StopLoss / -Inf TakeProfit must NOT trigger exit: %+v", dec)
	}
}

func TestAdversarialWinsorizeMADAndZScoreEdgeCases(t *testing.T) {
	// Empty / nil maps
	if out := WinsorizeMAD(nil, 3.0); out == nil || len(out) != 0 {
		t.Fatalf("WinsorizeMAD(nil) = %v, want empty non-nil map", out)
	}
	if out := WinsorizeMAD(map[string]float64{}, 3.0); len(out) != 0 {
		t.Fatalf("WinsorizeMAD(empty) = %v", out)
	}
	if out := ZScore(nil); out == nil || len(out) != 0 {
		t.Fatalf("ZScore(nil) = %v, want empty non-nil map", out)
	}
	if out := ZScore(map[string]float64{}); len(out) != 0 {
		t.Fatalf("ZScore(empty) = %v", out)
	}

	// All NaN/Inf -> empty output (no fabricated zeros)
	allBad := map[string]float64{"A": math.NaN(), "B": math.Inf(1), "C": math.Inf(-1)}
	if out := WinsorizeMAD(allBad, 3.0); len(out) != 0 {
		t.Fatalf("WinsorizeMAD(all non-finite) must be empty, got %v", out)
	}
	if out := ZScore(allBad); len(out) != 0 {
		t.Fatalf("ZScore(all non-finite) must be empty, got %v", out)
	}

	// Single finite element (plus NaN noise)
	single := map[string]float64{"ONLY": 42.5, "BAD": math.NaN()}
	wSingle := WinsorizeMAD(single, 3.0)
	if len(wSingle) != 1 || wSingle["ONLY"] != 42.5 {
		t.Fatalf("WinsorizeMAD(single) = %v", wSingle)
	}
	zSingle := ZScore(single)
	if len(zSingle) != 1 || zSingle["ONLY"] != 0 {
		t.Fatalf("ZScore(single) = %v", zSingle)
	}

	// Constant slice & majority-constant with 1 outlier (MAD == 0): must never produce NaN/Inf
	constMap := map[string]float64{"A": -7.5, "B": -7.5, "C": -7.5, "D": -7.5}
	wConst := WinsorizeMAD(constMap, 3.0)
	zConst := ZScore(constMap)
	for k := range constMap {
		if !isFinite(wConst[k]) || wConst[k] != -7.5 {
			t.Fatalf("WinsorizeMAD(const)[%s] = %v", k, wConst[k])
		}
		if !isFinite(zConst[k]) || zConst[k] != 0 {
			t.Fatalf("ZScore(const)[%s] = %v", k, zConst[k])
		}
	}

	majConst := map[string]float64{"A": 1, "B": 1, "C": 1, "D": 1, "OUT": 999}
	wMaj := WinsorizeMAD(majConst, 3.0)
	zMaj := ZScore(wMaj)
	for k, v := range zMaj {
		if !isFinite(v) {
			t.Fatalf("ZScore(majConst)[%s] non-finite: %v", k, v)
		}
	}

	// Non-finite or non-positive k falls back to default 3.0 cleanly
	baseMap := map[string]float64{"A": 1, "B": 2, "C": 3, "D": 4, "E": 5, "OUT": 500}
	wantDef := WinsorizeMAD(baseMap, 3.0)
	for _, badK := range []float64{0, -2, math.NaN(), math.Inf(1), math.Inf(-1)} {
		got := WinsorizeMAD(baseMap, badK)
		if math.Abs(got["OUT"]-wantDef["OUT"]) > 1e-12 {
			t.Fatalf("WinsorizeMAD(k=%v) = %v, want default %v", badK, got["OUT"], wantDef["OUT"])
		}
	}

	// Extreme finite overflow values (1e308 / -1e308) must never emit NaN/Inf
	huge := map[string]float64{"HI": 1e308, "LO": -1e308}
	wHuge := WinsorizeMAD(huge, 3.0)
	zHuge := ZScore(huge)
	for k, v := range wHuge {
		if !isFinite(v) {
			t.Fatalf("WinsorizeMAD(huge)[%s] = %v", k, v)
		}
	}
	for k, v := range zHuge {
		if !isFinite(v) {
			t.Fatalf("ZScore(huge)[%s] = %v", k, v)
		}
	}

	// Concurrency safety check under -race
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := WinsorizeMAD(baseMap, 3.0)
			z := ZScore(w)
			if len(z) != len(baseMap) {
				t.Errorf("concurrent ZScore len=%d", len(z))
			}
		}()
	}
	wg.Wait()
}
