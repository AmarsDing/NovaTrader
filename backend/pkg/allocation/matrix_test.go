package allocation

import (
	"math"
	"testing"
	"time"
)

func TestComputeLayerBudget_DefaultsAndBands(t *testing.T) {
	eq := 1_000_000.0
	cash := 150_000.0
	base := 400_000.0
	res, err := ComputeLayerBudget(BudgetInput{
		TotalEquity:       &eq,
		IdleCash:          &cash,
		BaseHoldingsValue: &base,
		AsOf:              time.Date(2026, 12, 24, 2, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.DataComplete {
		t.Fatalf("expected DataComplete=true")
	}
	if res.LayerDOvernightBeta != 0 {
		t.Fatalf("Layer D overnight beta must be strictly 0, got %v", res.LayerDOvernightBeta)
	}
	if len(res.Layers) != 4 {
		t.Fatalf("want 4 layers, got %d", len(res.Layers))
	}

	byID := map[LayerID]LayerBudgetRow{}
	sumEff := 0.0
	for _, row := range res.Layers {
		byID[row.ID] = row
		sumEff += row.EffectiveWeight
	}
	if math.Abs(sumEff-1.0) > 1e-6 {
		t.Fatalf("effective weights must sum to 1.0, got %.6f", sumEff)
	}
	if byID[LayerCoreMultiFactor].EffectiveWeight != 0.50 || *byID[LayerCoreMultiFactor].EffectiveCNY != 500_000 {
		t.Fatalf("unexpected core layer: %+v", byID[LayerCoreMultiFactor])
	}
	if byID[LayerSatelliteShort].EffectiveWeight != 0.25 || *byID[LayerSatelliteShort].EffectiveCNY != 250_000 {
		t.Fatalf("unexpected satellite layer: %+v", byID[LayerSatelliteShort])
	}
	if byID[LayerETFRotation].EffectiveWeight != 0.20 || *byID[LayerETFRotation].EffectiveCNY != 200_000 {
		t.Fatalf("unexpected etf layer: %+v", byID[LayerETFRotation])
	}
	if byID[LayerIntradayT0CashRepo].AddedOvernightBeta != 0 || byID[LayerIntradayT0CashRepo].AddsOvernightBeta {
		t.Fatalf("layer D must not add overnight beta: %+v", byID[LayerIntradayT0CashRepo])
	}
	if res.T0OverlayCapCNY == nil || *res.T0OverlayCapCNY != 120_000 {
		t.Fatalf("expected T0OverlayCapCNY=120000 (30%% of 400k), got %v", res.T0OverlayCapCNY)
	}
	if res.CashRepoDeployableCNY == nil || *res.CashRepoDeployableCNY != 150_000 {
		t.Fatalf("expected CashRepoDeployableCNY=150000, got %v", res.CashRepoDeployableCNY)
	}
}

func TestComputeLayerBudget_MissingEquityNeverZero(t *testing.T) {
	res, err := ComputeLayerBudget(BudgetInput{RegimeStage: "hot"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.DataComplete {
		t.Fatalf("expected DataComplete=false when TotalEquity is nil")
	}
	if res.TotalEquity != nil || res.CashReserveCNY != nil || res.T0OverlayCapCNY != nil || res.CashRepoDeployableCNY != nil {
		t.Fatalf("missing equity must keep CNY pointers nil (没取到 != 0): %+v", res)
	}
	for _, row := range res.Layers {
		if row.EffectiveCNY != nil {
			t.Fatalf("layer %s EffectiveCNY must be nil when equity missing", row.ID)
		}
	}
}

func TestComputeLayerBudget_CrisisAndMacroCompression(t *testing.T) {
	eq := 2_000_000.0
	macro := 0.50
	res, err := ComputeLayerBudget(BudgetInput{
		TotalEquity: &eq,
		MacroMaxPos: &macro,
		CrisisTier:  2, // Lv2 caps at 40% (stricter than 50% macro)
		RegimeStage: "fade",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.EffectiveRiskCap != 0.40 {
		t.Fatalf("want effective risk cap 0.40, got %.4f", res.EffectiveRiskCap)
	}
	byID := map[LayerID]LayerBudgetRow{}
	for _, r := range res.Layers {
		byID[r.ID] = r
	}
	// Lv2 must zero out SatelliteShort first, then trim Core to fit 40%, keeping ETF 25% + Core 15% = 40%, Cash/Repo 60%
	if byID[LayerSatelliteShort].EffectiveWeight != 0 {
		t.Fatalf("Lv2 must zero SatelliteShort, got %.4f", byID[LayerSatelliteShort].EffectiveWeight)
	}
	if math.Abs(byID[LayerCoreMultiFactor].EffectiveWeight-0.15) > 1e-6 {
		t.Fatalf("want Core=0.15 under Lv2 cap 0.40, got %.4f", byID[LayerCoreMultiFactor].EffectiveWeight)
	}
	if math.Abs(byID[LayerETFRotation].EffectiveWeight-0.25) > 1e-6 {
		t.Fatalf("want ETF=0.25 preserved under Lv2, got %.4f", byID[LayerETFRotation].EffectiveWeight)
	}
	if math.Abs(byID[LayerIntradayT0CashRepo].EffectiveWeight-0.60) > 1e-6 {
		t.Fatalf("want Layer D Cash/Repo=0.60, got %.4f", byID[LayerIntradayT0CashRepo].EffectiveWeight)
	}
}

func TestComputeLayerBudget_BandValidationErrors(t *testing.T) {
	if _, err := ComputeLayerBudget(BudgetInput{
		CustomTargets: map[LayerID]float64{LayerCoreMultiFactor: 0.60}, // > 0.55
	}); err == nil {
		t.Fatalf("expected error for CoreMultiFactor > 0.55")
	}
	if _, err := ComputeLayerBudget(BudgetInput{
		CustomTargets: map[LayerID]float64{LayerSatelliteShort: 0.10}, // < 0.20
	}); err == nil {
		t.Fatalf("expected error for SatelliteShort < 0.20")
	}
	if _, err := ComputeLayerBudget(BudgetInput{
		CustomTargets: map[LayerID]float64{
			LayerCoreMultiFactor: 0.55,
			LayerSatelliteShort:  0.30,
			LayerETFRotation:     0.25, // sum = 1.10 > 1.0
		},
	}); err == nil {
		t.Fatalf("expected error when layer targets sum > 1.0")
	}
}

func TestRebalanceWeeklyWeights_ExactFormulaAnd35PctCap(t *testing.T) {
	// 4 active strategies where Strategy A has very low vol and high Calmar so its uncapped weight exceeds 35%
	// Verify exact raw formula:
	//   raw_k = (1/sigma_k) * clip(Calmar_60d / mean_Calmar, 0.5, 1.5) * (1 - mean_rho_k) * CrowdingDiscount
	// mean_Calmar = (3.0 + 1.5 + 1.0 + 0.5) / 4 = 1.5
	// A: sigma=0.05 -> inv=20; calmar=3.0/1.5=2.0 -> clip=1.5; rho=0.1 -> corr=0.9; crowd=1.0 -> raw=27.0
	// B: sigma=0.10 -> inv=10; calmar=1.5/1.5=1.0 -> clip=1.0; rho=0.2 -> corr=0.8; crowd=1.0 -> raw=8.0
	// C: sigma=0.20 -> inv=5;  calmar=1.0/1.5=0.6667 -> clip=0.666667; rho=0.2 -> corr=0.8; crowd=0.5 -> raw=1.333333
	// D: sigma=0.10 -> inv=10; calmar=0.5/1.5=0.3333 -> clip=0.5; rho=0.0 -> corr=1.0; crowd=1.0 -> raw=5.0
	// Uncapped A = 27 / 41.3333 = 65.32% -> capped to 0.35!
	// Remaining 0.65 distributed across B(8.0), C(1.333333), D(5.0); sum_BCD = 14.333333
	// Proposed B = 0.65 * 8 / 14.333333 = 0.36279 > 0.35 -> B also capped to 0.35!
	// Remaining 0.30 distributed across C(1.333333) and D(5.0); sum_CD = 6.333333
	// C = 0.30 * 1.333333 / 6.333333 = 0.063158
	// D = 0.30 * 5.0 / 6.333333 = 0.236842
	res, err := RebalanceWeeklyWeights(RebalanceInput{
		MaxSingleWeight: 0.60, // attempt > 0.35 must be clamped to hard cap 0.35!
		Strategies: []StrategyMetrics{
			{StrategyID: "A", Layer: LayerCoreMultiFactor, Active: true, AnnualizedVol: fptr(0.05), Calmar60D: fptr(3.0), MeanPairwiseCorr: fptr(0.10), CrowdingDiscount: fptr(1.0)},
			{StrategyID: "B", Layer: LayerETFRotation, Active: true, AnnualizedVol: fptr(0.10), Calmar60D: fptr(1.5), MeanPairwiseCorr: fptr(0.20), CrowdingDiscount: fptr(1.0)},
			{StrategyID: "C", Layer: LayerSatelliteShort, Active: true, AnnualizedVol: fptr(0.20), Calmar60D: fptr(1.0), MeanPairwiseCorr: fptr(0.20), CrowdingDiscount: fptr(0.5)},
			{StrategyID: "D", Layer: LayerCoreMultiFactor, Active: true, AnnualizedVol: fptr(0.10), Calmar60D: fptr(0.5), MeanPairwiseCorr: fptr(0.00), CrowdingDiscount: fptr(1.0)},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.MaxSingleWeight != 0.35 {
		t.Fatalf("expected hard single-strategy cap clamped to 0.35, got %v", res.MaxSingleWeight)
	}
	if res.MeanCalmar60D == nil || math.Abs(*res.MeanCalmar60D-1.5) > 1e-6 {
		t.Fatalf("want mean_calmar=1.5, got %v", res.MeanCalmar60D)
	}
	if math.Abs(res.TotalAllocatedWeight-1.0) > 1e-5 {
		t.Fatalf("expected normalized total weight 1.0, got %.6f", res.TotalAllocatedWeight)
	}

	byID := map[string]StrategyWeightResult{}
	for _, w := range res.Weights {
		byID[w.StrategyID] = w
		if w.FinalWeight > 0.35+1e-9 {
			t.Fatalf("strategy %s violated 35%% cap: %.6f", w.StrategyID, w.FinalWeight)
		}
	}

	if !byID["A"].Capped || math.Abs(byID["A"].FinalWeight-0.35) > 1e-6 {
		t.Fatalf("A expected capped 0.35, got %+v", byID["A"])
	}
	if math.Abs(*byID["A"].CalmarMultiplier-1.5) > 1e-6 || math.Abs(*byID["A"].RawScore-27.0) > 1e-5 {
		t.Fatalf("A intermediate terms wrong: %+v", byID["A"])
	}
	if !byID["B"].Capped || math.Abs(byID["B"].FinalWeight-0.35) > 1e-6 {
		t.Fatalf("B expected second-pass capped 0.35, got %+v", byID["B"])
	}
	if byID["C"].Capped || math.Abs(byID["C"].FinalWeight-0.063158) > 1e-4 {
		t.Fatalf("C expected 0.063158, got %+v", byID["C"])
	}
	if byID["D"].Capped || math.Abs(byID["D"].FinalWeight-0.236842) > 1e-4 {
		t.Fatalf("D expected 0.236842, got %+v", byID["D"])
	}
	if math.Abs(*byID["D"].CalmarMultiplier-0.5) > 1e-6 {
		t.Fatalf("D calmar ratio 0.333 must clip to 0.5, got %v", *byID["D"].CalmarMultiplier)
	}
}

func TestRebalanceWeeklyWeights_CorrMatrixCrowdingAndUnder3Cap(t *testing.T) {
	// Only 2 eligible strategies -> hard 35% cap means max total allocated = 0.70, unallocated cash = 0.30!
	// Also test CorrMatrix auto-calculation, crowding percentile derivation, and excluded unverified strategies.
	res, err := RebalanceWeeklyWeights(RebalanceInput{
		CorrMatrix: map[string]map[string]float64{
			"S1": {"S2": 0.40},
			"S2": {"S1": 0.40},
		},
		Strategies: []StrategyMetrics{
			{StrategyID: "S1", Active: true, AnnualizedVol: fptr(0.12), Calmar60D: fptr(1.2), CrowdingPercentile: fptr(50)},  // discount=1.0
			{StrategyID: "S2", Active: true, AnnualizedVol: fptr(0.15), Calmar60D: fptr(1.0), CrowdingPercentile: fptr(96)},  // discount=0.10
			{StrategyID: "S3", Active: true, AnnualizedVol: nil, Calmar60D: fptr(2.0), MeanPairwiseCorr: fptr(0.1)},          // excluded: missing vol
			{StrategyID: "S4", Active: false, AnnualizedVol: fptr(0.10), Calmar60D: fptr(2.0), MeanPairwiseCorr: fptr(0.1)},  // excluded: inactive
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.EligibleCount != 2 {
		t.Fatalf("want 2 eligible strategies, got %d", res.EligibleCount)
	}
	if math.Abs(res.TotalAllocatedWeight-0.70) > 1e-5 || math.Abs(res.UnallocatedCashWeight-0.30) > 1e-5 {
		t.Fatalf("with 2 strategies capped at 0.35 each, expected 0.70 allocated / 0.30 cash, got %.4f / %.4f", res.TotalAllocatedWeight, res.UnallocatedCashWeight)
	}
	if res.Weights[1].CrowdingDiscount == nil || math.Abs(*res.Weights[1].CrowdingDiscount-0.10) > 1e-6 {
		t.Fatalf("expected S2 crowding percentile 96 -> 0.10 discount, got %v", res.Weights[1].CrowdingDiscount)
	}
	if res.Weights[2].ExcludedReason != "unverified_or_nonpositive_vol" {
		t.Fatalf("expected S3 excluded for missing vol, got %q", res.Weights[2].ExcludedReason)
	}
	if res.Weights[3].ExcludedReason != "inactive" {
		t.Fatalf("expected S4 excluded for inactive, got %q", res.Weights[3].ExcludedReason)
	}
}

func TestRebalanceWeeklyWeights_NegativeMeanCalmarMonotonic(t *testing.T) {
	// All strategies in drawdown (negative Calmar): better (less negative) Calmar must still receive higher multiplier
	res, err := RebalanceWeeklyWeights(RebalanceInput{
		Strategies: []StrategyMetrics{
			{StrategyID: "Best", Active: true, AnnualizedVol: fptr(0.15), Calmar60D: fptr(-0.2), MeanPairwiseCorr: fptr(0.1)},
			{StrategyID: "Mid", Active: true, AnnualizedVol: fptr(0.15), Calmar60D: fptr(-1.0), MeanPairwiseCorr: fptr(0.1)},
			{StrategyID: "Worst", Active: true, AnnualizedVol: fptr(0.15), Calmar60D: fptr(-2.5), MeanPairwiseCorr: fptr(0.1)},
			{StrategyID: "Fourth", Active: true, AnnualizedVol: fptr(0.15), Calmar60D: fptr(-1.1), MeanPairwiseCorr: fptr(0.1)},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Weights[0].FinalWeight <= res.Weights[2].FinalWeight {
		t.Fatalf("less negative Calmar must beat worse negative Calmar: best=%.4f worst=%.4f", res.Weights[0].FinalWeight, res.Weights[2].FinalWeight)
	}
}

func TestRebalanceKeepsCashWhenEveryStrategyIsLosing(t *testing.T) {
	mk := func(id string, layer LayerID, calmar float64) StrategyMetrics {
		return StrategyMetrics{StrategyID: id, Layer: layer, Active: true, AnnualizedVol: fptr(0.2), Calmar60D: fptr(calmar), MeanPairwiseCorr: fptr(0.1)}
	}
	res, err := RebalanceWeeklyWeights(RebalanceInput{Strategies: []StrategyMetrics{
		mk("a", LayerSatelliteShort, -2), mk("b", LayerSatelliteShort, -3), mk("c", LayerCoreMultiFactor, -4),
	}})
	if err != nil {
		t.Fatal(err)
	}
	// 0.35×0.5 + 0.35×0.25 + 0.30×0
	if math.Abs(res.TotalAllocatedWeight-0.2625) > 1e-6 || math.Abs(res.UnallocatedCashWeight-0.7375) > 1e-6 {
		t.Fatalf("allocated=%v cash=%v", res.TotalAllocatedWeight, res.UnallocatedCashWeight)
	}
	res, _ = RebalanceWeeklyWeights(RebalanceInput{Strategies: []StrategyMetrics{
		mk("a", LayerSatelliteShort, 2), mk("b", LayerSatelliteShort, 2), mk("c", LayerCoreMultiFactor, 2),
	}})
	if math.Abs(res.TotalAllocatedWeight-1) > 1e-6 || len(res.LayerBandBreaches) != 1 {
		t.Fatalf("profitable set must stay fully allocated and flag the satellite band: %+v", res)
	}
}
