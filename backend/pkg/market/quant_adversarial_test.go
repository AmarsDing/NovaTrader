package market

import (
	"encoding/json"
	"math"
	"sync"
	"testing"
	"time"

	"server/pkg/tradecal"
)

func TestAdversarialCallAuctionGapScalingAndWeakToStrongBounds(t *testing.T) {
	seals := []string{
		SealTypeOneWord, SealTypeTBoard, SealTypeEarlySeal,
		SealTypeRotationalSeal, SealTypeTailSeal, SealTypeBrokenSeal, SealTypeNone,
	}
	phases := []Phase{"", PhaseIce, PhaseRecover, PhaseWarm, PhaseHot, PhaseFade}
	ratios := []float64{0.05, 0.10, 0.20, 0.30}
	nan := math.NaN()
	posInf := math.Inf(1)
	negInf := math.Inf(-1)
	trLow := 1.0
	trHigh := 30.0
	turnovers := []*float64{nil, &trLow, &trHigh, &nan, &posInf, &negInf}

	for _, seal := range seals {
		for _, ph := range phases {
			for _, lr := range ratios {
				for _, tr := range turnovers {
					for _, consec := range []int{-1, 0, 1, 2, 5, 10} {
						gap, ok := ExpectedCallAuctionGapBoard(seal, tr, consec, lr, ph)
						if !ok || !isFinite(gap) {
							t.Fatalf("ExpectedCallAuctionGapBoard(%s, %v, %d, %.2f, %s) = (%v, %v)", seal, tr, consec, lr, ph, gap, ok)
						}
						maxPct := lr * 100.0
						if gap < -maxPct-1e-9 || gap > maxPct+1e-9 {
							t.Fatalf("gap %.4f out of board limit [%.2f, %.2f]", gap, -maxPct, maxPct)
						}
					}
				}
			}
		}
	}

	// Verify exact 10% / 20% / 30% linear scaling (unclamped cases) and default wrapper parity.
	for _, seal := range []string{SealTypeEarlySeal, SealTypeRotationalSeal, SealTypeTBoard, SealTypeBrokenSeal} {
		g10, ok10 := ExpectedCallAuctionGapBoard(seal, nil, 1, 0.10, "")
		gDef, okDef := ExpectedCallAuctionGap(seal, nil, 1)
		g20, ok20 := ExpectedCallAuctionGapBoard(seal, nil, 1, 0.20, "")
		g30, ok30 := ExpectedCallAuctionGapBoard(seal, nil, 1, 0.30, "")
		if !ok10 || !okDef || !ok20 || !ok30 {
			t.Fatalf("unexpected !ok for seal %s", seal)
		}
		if math.Abs(g10-gDef) > 1e-9 {
			t.Fatalf("default wrapper mismatch for %s: %.4f vs %.4f", seal, g10, gDef)
		}
		if math.Abs(g20-2*g10) > 1e-6 || math.Abs(g30-3*g10) > 1e-6 {
			t.Fatalf("10%%/20%%/30%% scaling broken for %s: g10=%.2f g20=%.2f g30=%.2f", seal, g10, g20, g30)
		}
	}

	// WeakToStrongScore must remain strictly in [0, 100] even under extreme gaps, slopes,
	// penalties, and NaN/Inf optional inputs; result must also be 100% JSON-marshalable.
	extremeCases := []struct {
		name     string
		seal     string
		pct      float64
		volRatio *float64
		withdraw *float64
		gapDrop  *float64
		slope    *float64
	}{
		{"max_bullish", SealTypeBrokenSeal, 30.0, floatPtr(999, 2), floatPtr(0, 2), floatPtr(0, 2), floatPtr(5.0, 2)},
		{"max_bearish", SealTypeOneWord, -30.0, floatPtr(0, 2), floatPtr(1.0, 2), floatPtr(30.0, 2), floatPtr(-5.0, 2)},
		{"nan_vol_ratio", SealTypeBrokenSeal, 5.0, &nan, floatPtr(0.1, 2), floatPtr(0, 2), floatPtr(0.3, 2)},
		{"inf_vol_ratio", SealTypeBrokenSeal, 5.0, &posInf, &nan, &negInf, floatPtr(0.3, 2)},
	}
	for _, tc := range extremeCases {
		t.Run(tc.name, func(t *testing.T) {
			pct := tc.pct
			amt := 5e8
			res := AnalyzeCallAuction(CallAuctionMicroInput{
				Symbol:                     "300750.SZ",
				PreClose:                   10.0,
				LimitRatio:                 0.20,
				PrevAmount:                 1e8,
				PrevSealType:               tc.seal,
				PrevTurnover:               &nan,
				AuctionPct:                 &pct,
				AuctionAmount:              &amt,
				AuctionTurnover:            &posInf,
				AuctionVolRatio:            tc.volRatio,
				AuctionUnmatched:           &negInf,
				PersistedWithdrawTrapRatio: tc.withdraw,
				PersistedIndicativeGapDrop: tc.gapDrop,
				PersistedRampSlope:         tc.slope,
			})
			if res.WeakToStrongScore == nil {
				t.Fatalf("expected non-nil WeakToStrongScore (NaN optional fields must not poison score): %+v", res)
			}
			if !isFinite(*res.WeakToStrongScore) || *res.WeakToStrongScore < 0 || *res.WeakToStrongScore > 100 {
				t.Fatalf("WeakToStrongScore out of [0,100]: %v", *res.WeakToStrongScore)
			}
			if _, err := json.Marshal(res); err != nil {
				t.Fatalf("CallAuctionAnalysis must remain JSON-marshalable (no NaN/Inf leak): %v", err)
			}
		})
	}
}

func TestAdversarialIntradayCapitalDivergenceNaNAndConcurrency(t *testing.T) {
	sh := tradecal.Shanghai()
	t0 := time.Date(2026, 9, 15, 9, 30, 0, 0, sh)

	// Bullish divergence: price drops -3%, but every bar rebounds near High (positive CLV) + NaN bar injected.
	bars := make([]Bar, 0, 12)
	px := 10.0
	for i := 0; i < 10; i++ {
		o := px
		px -= 0.03
		bars = append(bars, Bar{
			Time:   t0.Add(time.Duration(i) * time.Minute),
			Open:   o,
			High:   px + 0.01,
			Low:    px - 0.12,
			Close:  px, // CLV strongly positive (rebounded off deep low)
			Volume: 20_000,
			Amount: 20_000 * px,
		})
	}
	// Inject corrupted NaN/Inf bars — must be skipped cleanly without poisoning VWAP or DivergenceScore.
	bars = append(bars,
		Bar{Time: t0.Add(11 * time.Minute), Open: math.NaN(), High: 10, Low: 9, Close: 9.5, Volume: 10_000, Amount: math.NaN()},
		Bar{Time: t0.Add(12 * time.Minute), Open: 9.5, High: math.Inf(1), Low: 9, Close: 9.5, Volume: 10_000, Amount: 95_000},
	)

	// 100% bid cancellation on limit-up (currSeal = 0) -> ImminentBreakWarn = true.
	snaps := []Snapshot{
		{Symbol: "600000.SH", Time: t0.Add(20 * time.Minute), Last: 11.0, Bid: [][2]float64{{11.0, 1_000_000}}},
		{Symbol: "600000.SH", Time: t0.Add(21 * time.Minute), Last: 11.0, Bid: [][2]float64{{11.0, 0}}},
	}

	in := IntradayCapitalDivergenceInput{Bars: bars, Snapshots: snaps, UpLimit: 11.0, LookbackN: 20}
	res := ComputeIntradayCapitalDivergence(in)
	if !res.Available || !res.BullishDivergence {
		t.Fatalf("expected BullishDivergence after filtering NaN/Inf bars, got %+v", res)
	}
	if res.VWAP == nil || !isFinite(*res.VWAP) || res.DivergenceScore == nil || *res.DivergenceScore < -1 || *res.DivergenceScore > 1 {
		t.Fatalf("invalid VWAP/DivergenceScore: %+v", res)
	}
	if !res.AtLimitUp || !res.ImminentBreakWarn || res.SealDecayRate == nil || *res.SealDecayRate < 99.0 {
		t.Fatalf("100%% bid pull at limit-up must trigger ImminentBreakWarn: %+v", res)
	}
	if _, err := json.Marshal(res); err != nil {
		t.Fatalf("result must be JSON-marshalable: %v", err)
	}

	// Growing seal (not decaying) must NOT trigger ImminentBreakWarn.
	growSnaps := []Snapshot{
		{Symbol: "600000.SH", Time: t0.Add(20 * time.Minute), Last: 11.0, Bid: [][2]float64{{11.0, 500_000}}},
		{Symbol: "600000.SH", Time: t0.Add(21 * time.Minute), Last: 11.0, Bid: [][2]float64{{11.0, 1_500_000}}},
	}
	grow := ComputeIntradayCapitalDivergence(IntradayCapitalDivergenceInput{Snapshots: growSnaps, UpLimit: 11.0})
	if !grow.AtLimitUp || grow.ImminentBreakWarn || grow.SealDecayRate != nil {
		t.Fatalf("growing seal must not warn decay: %+v", grow)
	}

	// Concurrency safety check under -race.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := ComputeIntradayCapitalDivergence(in)
			if !r.BullishDivergence || !r.ImminentBreakWarn {
				t.Errorf("concurrent divergence mismatch: %+v", r)
			}
		}()
	}
	wg.Wait()
}
