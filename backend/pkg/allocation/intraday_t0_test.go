package allocation

import (
	"math"
	"sync"
	"testing"
	"time"

	"server/pkg/tradecal"
)

func shanghaiTime(hour, min int) time.Time {
	return time.Date(2026, 12, 24, hour, min, 0, 0, tradecal.Shanghai())
}

func TestCheckT0Eligibility_AllFourHardGates(t *testing.T) {
	cfg := DefaultIntradayT0Config()
	base := T0EligibilityInput{
		Symbol:          "600519.SH",
		AvailableShares: 2000,
		AvgAmp20D:       fptr(0.042), // 4.2% >= 3.5%
		ADV20D:          fptr(5e8),   // 5e8 >= 3e8
		LastPrice:       fptr(100.0),
		LimitUp:         fptr(110.0), // +10% > 3%
		LimitDown:       fptr(90.0),  // -10% > 3%
	}
	if res := CheckT0Eligibility(base, cfg); !res.Eligible {
		t.Fatalf("expected eligible, got reasons=%v", res.Reasons)
	}

	// Gate 1: available_shares < 1000
	bad1 := base
	bad1.AvailableShares = 900
	if res := CheckT0Eligibility(bad1, cfg); res.Eligible {
		t.Fatalf("expected ineligible for available_shares=900")
	}

	// Gate 2: 20d_avg_amp < 3.5%
	bad2 := base
	bad2.AvgAmp20D = fptr(0.034)
	if res := CheckT0Eligibility(bad2, cfg); res.Eligible {
		t.Fatalf("expected ineligible for 20d_avg_amp=3.4%%")
	}

	// Gate 3: 20d_adv < 3e8
	bad3 := base
	bad3.ADV20D = fptr(2.9e8)
	if res := CheckT0Eligibility(bad3, cfg); res.Eligible {
		t.Fatalf("expected ineligible for 20d_adv=2.9e8")
	}

	// Gate 4: distance to limit <= 3%
	bad4 := base
	bad4.LastPrice = fptr(107.0) // (110 - 107)/107 = 2.80% <= 3%
	if res := CheckT0Eligibility(bad4, cfg); res.Eligible {
		t.Fatalf("expected ineligible when within 3%% of limit-up")
	}
	bad4Down := base
	bad4Down.LastPrice = fptr(92.5) // (92.5 - 90)/92.5 = 2.70% <= 3%
	if res := CheckT0Eligibility(bad4Down, cfg); res.Eligible {
		t.Fatalf("expected ineligible when within 3%% of limit-down")
	}

	// Fail-Closed on missing metrics (没取到 != 0)
	badMissing := base
	badMissing.ADV20D = nil
	if res := CheckT0Eligibility(badMissing, cfg); res.Eligible {
		t.Fatalf("expected fail-closed ineligible when ADV20D is nil")
	}
}

func TestComputeWOBI(t *testing.T) {
	// Bid heavier than Ask -> positive WOBI
	w, ok := ComputeWOBI([]float64{500, 300, 200, 100, 100}, []float64{100, 100, 100, 100, 100})
	if !ok || w <= 0.4 {
		t.Fatalf("expected strong positive WOBI, got %.4f ok=%v", w, ok)
	}
	// Empty order book -> false (never fake 0)
	if _, ok := ComputeWOBI(nil, nil); ok {
		t.Fatalf("empty orderbook must return ok=false")
	}
}

func TestIntradayT0Engine_SignalsSpreadGateAndMaxRoundTrips(t *testing.T) {
	eng := NewIntradayT0Engine(DefaultIntradayT0Config())

	// Base tick helper
	makeTick := func(at time.Time, last, vwap, sigma, wobi float64) T0MarketTick {
		return T0MarketTick{
			Symbol:          "000858.SZ",
			Now:             at,
			AvailableShares: 2000,
			AvailableCash:   fptr(500_000),
			AvgAmp20D:       fptr(0.045),
			ADV20D:          fptr(6e8),
			LastPrice:       fptr(last),
			LimitUp:         fptr(110.0),
			LimitDown:       fptr(90.0),
			VWAP:            fptr(vwap),
			IntradaySigma:   fptr(sigma),
			WOBI:            fptr(wobi),
		}
	}

	// 1. Spread Gate Failure: z = +1.5, wobi = -0.35, but gross spread = (100.35 - 100.00)/100.35 = 34.88bps -> net = 19.88bps < 25bps
	sigReject := eng.Evaluate(makeTick(shanghaiTime(10, 15), 100.35, 100.00, 0.20, -0.35))
	if sigReject.Action != T0ActionNone || sigReject.SpreadGatePassed {
		t.Fatalf("expected spread gate rejection (<25bps net), got %+v", sigReject)
	}

	// 2. Valid Reverse-T (sell-first): last=100.60, vwap=100.00, sigma=0.40 -> z=+1.5 >= 1.2, wobi=-0.35 <= -0.20
	// gross = (100.60 - 100.00)/100.60 * 10000 = 59.64 bps, net = 44.64 bps >= 25 bps
	sigRev := eng.Evaluate(makeTick(shanghaiTime(10, 20), 100.60, 100.00, 0.40, -0.35))
	if sigRev.Action != T0ActionReverseTSell || !sigRev.SpreadGatePassed || sigRev.Shares != 800 {
		t.Fatalf("expected reverse_t_sell 800 shares (40%% of 2000), got %+v", sigRev)
	}
	if _, err := eng.RecordExecution("000858.SZ", T0ActionReverseTSell, sigRev.Shares, 100.60, 100.00, shanghaiTime(10, 21)); err != nil {
		t.Fatalf("record reverse sell: %v", err)
	}

	// Reversion to VWAP -> emits reverse_t_buyback
	sigBuyback := eng.Evaluate(makeTick(shanghaiTime(10, 45), 99.98, 100.00, 0.40, 0.10))
	if sigBuyback.Action != T0ActionReverseTBuyback || sigBuyback.Shares != 800 {
		t.Fatalf("expected reverse_t_buyback 800 shares, got %+v", sigBuyback)
	}
	st1, err := eng.RecordExecution("000858.SZ", T0ActionReverseTBuyback, 800, 99.98, 0, shanghaiTime(10, 46))
	if err != nil {
		t.Fatalf("record buyback: %v", err)
	}
	if st1.CompletedRoundTrips != 1 || st1.NetIntradayDelta != 0 || st1.RealizedSpreadCNY <= 0 {
		t.Fatalf("expected 1 completed round trip with positive realized spread, got %+v", st1)
	}

	// 3. Valid Forward-T (buy-first): last=99.40, vwap=100.00, sigma=0.40 -> z=-1.5 <= -1.2, wobi=+0.40 >= 0.20
	sigFwd := eng.Evaluate(makeTick(shanghaiTime(11, 10), 99.40, 100.00, 0.40, 0.40))
	if sigFwd.Action != T0ActionForwardTBuy || !sigFwd.SpreadGatePassed || sigFwd.Shares != 800 {
		t.Fatalf("expected forward_t_buy 800 shares, got %+v", sigFwd)
	}
	if _, err := eng.RecordExecution("000858.SZ", T0ActionForwardTBuy, 800, 99.40, 100.00, shanghaiTime(11, 11)); err != nil {
		t.Fatalf("record forward buy: %v", err)
	}
	sigFwdSell := eng.Evaluate(makeTick(shanghaiTime(13, 15), 100.05, 100.00, 0.40, -0.10))
	if sigFwdSell.Action != T0ActionForwardTSell || sigFwdSell.Shares != 800 {
		t.Fatalf("expected forward_t_sell 800 shares, got %+v", sigFwdSell)
	}
	st2, err := eng.RecordExecution("000858.SZ", T0ActionForwardTSell, 800, 100.05, 0, shanghaiTime(13, 16))
	if err != nil {
		t.Fatalf("record forward sell: %v", err)
	}
	if st2.CompletedRoundTrips != 2 {
		t.Fatalf("expected 2 completed round trips, got %d", st2.CompletedRoundTrips)
	}

	// 4. Max 2 round-trips/stock/day reached -> 3rd signal MUST be blocked
	sigThird := eng.Evaluate(makeTick(shanghaiTime(13, 30), 100.70, 100.00, 0.40, -0.45))
	if sigThird.Action != T0ActionNone || sigThird.RemainingRoundTrips != 0 {
		t.Fatalf("expected 3rd round-trip blocked by max=2 limit, got %+v", sigThird)
	}
}

func TestIntradayT0Engine_Mandatory1440FlatClose(t *testing.T) {
	eng := NewIntradayT0Engine(DefaultIntradayT0Config())

	// Open a Reverse-T on A and a Forward-T on B
	if _, err := eng.RecordExecution("600036.SH", T0ActionReverseTSell, 600, 35.50, 35.00, shanghaiTime(13, 20)); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.RecordExecution("601318.SH", T0ActionForwardTBuy, 500, 48.00, 48.60, shanghaiTime(13, 25)); err != nil {
		t.Fatal(err)
	}

	// At 14:39 -> not yet force flat
	if eng.IsForceFlatWindow(shanghaiTime(14, 39)) {
		t.Fatalf("14:39 must not trigger 14:40 force flat")
	}
	if sigs := eng.ForceFlatSignals(shanghaiTime(14, 39)); len(sigs) != 0 {
		t.Fatalf("expected 0 force flat signals at 14:39, got %d", len(sigs))
	}

	// At 14:40 -> MANDATORY flat-close for both open legs + block all new entries
	at1440 := shanghaiTime(14, 40)
	if !eng.IsForceFlatWindow(at1440) {
		t.Fatalf("14:40 must activate force flat window")
	}
	sigs := eng.ForceFlatSignals(at1440)
	if len(sigs) != 2 {
		t.Fatalf("expected 2 mandatory flat signals at 14:40, got %+v", sigs)
	}
	if sigs[0].Symbol != "600036.SH" || sigs[0].Action != T0ActionForceFlatBuy || !sigs[0].Mandatory || sigs[0].Shares != 600 {
		t.Fatalf("unexpected force flat for 600036.SH: %+v", sigs[0])
	}
	if sigs[1].Symbol != "601318.SH" || sigs[1].Action != T0ActionForceFlatSell || !sigs[1].Mandatory || sigs[1].Shares != 500 {
		t.Fatalf("unexpected force flat for 601318.SH: %+v", sigs[1])
	}

	// Evaluate on a fresh symbol at 14:40 must NOT open new T+0
	newSig := eng.Evaluate(T0MarketTick{
		Symbol:          "300750.SZ",
		Now:             at1440,
		AvailableShares: 2000,
		AvgAmp20D:       fptr(0.05),
		ADV20D:          fptr(2e9),
		LastPrice:       fptr(202.0),
		LimitUp:         fptr(240.0),
		LimitDown:       fptr(160.0),
		VWAP:            fptr(200.0),
		IntradaySigma:   fptr(1.0),
		WOBI:            fptr(-0.5),
	})
	if newSig.Action != T0ActionNone || !newSig.ForceFlatActive {
		t.Fatalf("must block new entries at 14:40, got %+v", newSig)
	}

	// Concurrent -race check
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			_ = eng.ForceFlatSignals(at1440)
			_ = eng.SnapshotStates(at1440)
			_ = eng.Evaluate(T0MarketTick{
				Symbol:          "600036.SH",
				Now:             at1440,
				AvailableShares: 2000,
				LastPrice:       fptr(35.20 + float64(id)*0.01),
			})
		}(i)
	}
	wg.Wait()
	if math.IsNaN(sigs[0].EstimatedCostBps) {
		t.Fatalf("unexpected NaN")
	}
}

func TestIntradayT0Engine_ForwardTFailClosedOnUnverifiedCash(t *testing.T) {
	eng := NewIntradayT0Engine(DefaultIntradayT0Config())
	tick := T0MarketTick{
		Symbol:          "000858.SZ",
		Now:             shanghaiTime(10, 30),
		AvailableShares: 2000,
		AvailableCash:   nil, // missing cash!
		AvgAmp20D:       fptr(0.045),
		ADV20D:          fptr(6e8),
		LastPrice:       fptr(99.40),
		LimitUp:         fptr(110.0),
		LimitDown:       fptr(90.0),
		VWAP:            fptr(100.00),
		IntradaySigma:   fptr(0.40),
		WOBI:            fptr(0.40),
	}
	sigNil := eng.Evaluate(tick)
	if sigNil.Action != T0ActionNone || sigNil.Reason != "unverified_available_cash_for_forward_t" {
		t.Fatalf("Forward-T with nil AvailableCash must Fail-Closed, got %+v", sigNil)
	}

	nan := math.NaN()
	tick.AvailableCash = &nan
	sigNaN := eng.Evaluate(tick)
	if sigNaN.Action != T0ActionNone || sigNaN.Reason != "unverified_available_cash_for_forward_t" {
		t.Fatalf("Forward-T with NaN AvailableCash must Fail-Closed, got %+v", sigNaN)
	}

	zero := 0.0
	tick.AvailableCash = &zero
	sigZero := eng.Evaluate(tick)
	if sigZero.Action != T0ActionNone || sigZero.Reason != "unverified_available_cash_for_forward_t" {
		t.Fatalf("Forward-T with 0 AvailableCash must Fail-Closed, got %+v", sigZero)
	}
}

func TestIntradayT0_RealAShareFeeCostMinCommissionAndStampTax(t *testing.T) {
	cfg := DefaultIntradayT0Config()
	cfg.MinAvailableShares = 100
	cfg.MaxSliceRatio = 1.0
	eng := NewIntradayT0Engine(cfg)

	// Small 100-share ticket at ¥10.00 (notional ¥1,000):
	// Gross spread = (10.08 - 10.00)/10.08 = 79.37 bps (would pass naive 15bps cost -> 64.4bps net!).
	// Real ashare.DefaultFee().Cost:
	//   Sell leg: max(5, 0.252) + 0.504 + 0.01 = 5.51 CNY
	//   Buy leg:  max(5, 0.25)  + 0     + 0.01 = 5.01 CNY
	//   Total real fee = 10.52 CNY => 104.37 bps! Net = -25 bps -> MUST BE REJECTED!
	smallTick := T0MarketTick{
		Symbol:          "600000.SH",
		Now:             shanghaiTime(10, 30),
		AvailableShares: 100,
		AvgAmp20D:       fptr(0.05),
		ADV20D:          fptr(5e8),
		LastPrice:       fptr(10.08),
		LimitUp:         fptr(11.00),
		LimitDown:       fptr(9.00),
		VWAP:            fptr(10.00),
		IntradaySigma:   fptr(0.04),
		WOBI:            fptr(-0.40),
	}
	sig := eng.Evaluate(smallTick)
	if sig.Action != T0ActionNone || sig.SpreadGatePassed {
		t.Fatalf("small ticket must fail real min-5-CNY fee gate, got %+v", sig)
	}
	if sig.EstimatedCostBps < 100.0 {
		t.Fatalf("expected real min-5-CNY fee > 100 bps on 1000 CNY ticket, got %.2f bps", sig.EstimatedCostBps)
	}

	// Verify RecordExecution uses exact ashare.Fee.Cost (not hardcoded 15 bps)
	if _, err := eng.RecordExecution("600000.SH", T0ActionReverseTSell, 1000, 12.10, 11.90, shanghaiTime(10, 40)); err != nil {
		t.Fatal(err)
	}
	st, err := eng.RecordExecution("600000.SH", T0ActionReverseTBuyback, 1000, 11.90, 0, shanghaiTime(11, 0))
	if err != nil {
		t.Fatal(err)
	}
	wantFee := RoundTripFeeCNY(cfg.Fee, 11900, 12100)
	wantNet := cents((12.10-11.90)*1000 - wantFee)
	if math.Abs(st.RealizedSpreadCNY-wantNet) > 1e-6 {
		t.Fatalf("RealizedSpreadCNY = %.4f, want %.4f (real fee=%.2f)", st.RealizedSpreadCNY, wantNet, wantFee)
	}
}

func TestT0CarriesUnflattenedLegToNextDay(t *testing.T) {
	e := NewIntradayT0Engine(DefaultIntradayT0Config())
	day1 := time.Date(2026, 12, 23, 14, 0, 0, 0, tradecal.Shanghai())
	if _, err := e.RecordExecution("600000.SH", T0ActionReverseTSell, 1000, 10, 9.9, day1); err != nil {
		t.Fatal(err)
	}
	day2 := time.Date(2026, 12, 24, 14, 41, 0, 0, tradecal.Shanghai())
	if got := e.ForceFlatSignals(day2); len(got) != 1 || got[0].Shares != 1000 || got[0].Action != T0ActionForceFlatBuy {
		t.Fatalf("yesterday's open short leg was forgotten: %+v", got)
	}
	if st := e.SnapshotStates(day2); len(st) != 1 || st[0].NetIntradayDelta != -1000 {
		t.Fatalf("snapshot hides the exposure: %+v", st)
	}
	if sig := e.Evaluate(T0MarketTick{Symbol: "600000.SH", Now: day2}); sig.Action != T0ActionForceFlatBuy {
		t.Fatalf("evaluate reset the leg on a new date: %+v", sig)
	}
}

func TestT0SilentOutsideContinuousSession(t *testing.T) {
	e := NewIntradayT0Engine(DefaultIntradayT0Config())
	for _, hm := range [][2]int{{3, 0}, {9, 20}, {12, 10}} {
		at := time.Date(2026, 12, 24, hm[0], hm[1], 0, 0, tradecal.Shanghai())
		if sig := e.Evaluate(T0MarketTick{Symbol: "600000.SH", Now: at}); sig.Action != T0ActionNone || sig.Reason != "outside_continuous_session" {
			t.Fatalf("%02d:%02d => %+v", hm[0], hm[1], sig)
		}
	}
}
