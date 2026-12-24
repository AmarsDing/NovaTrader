package allocation

import (
	"math"
	"testing"
	"time"
)

func genTrendSeries(start, dailyLogReturn, noiseAmp float64, n int) []float64 {
	out := make([]float64, n)
	p := start
	for i := 0; i < n; i++ {
		if i > 0 {
			wave := 0.0
			if noiseAmp > 0 {
				if i%2 == 0 {
					wave = noiseAmp
				} else {
					wave = -noiseAmp
				}
			}
			p = p * math.Exp(dailyLogReturn+wave)
		}
		out[i] = p
	}
	return out
}

func TestDefaultETFRotationUniverse_9CoreTaxFree(t *testing.T) {
	u := DefaultETFRotationUniverse()
	if len(u) != 9 {
		t.Fatalf("expected 9 default core ETFs, got %d", len(u))
	}
	want := map[string]bool{
		"510300.SH": true,
		"510500.SH": true,
		"512100.SH": true,
		"159915.SZ": true,
		"512890.SH": true,
		"513100.SH": true,
		"513180.SH": true,
		"518880.SH": true,
		"511090.SH": true,
	}
	for _, spec := range u {
		if !want[spec.Symbol] {
			t.Fatalf("unexpected symbol in default universe: %s", spec.Symbol)
		}
		if !spec.StampDutyFree {
			t.Fatalf("ETF %s must be StampDutyFree=true", spec.Symbol)
		}
		delete(want, spec.Symbol)
	}
	if len(want) != 0 {
		t.Fatalf("missing default ETFs: %v", want)
	}
}

func TestComputeLogPriceOLS_Exactness(t *testing.T) {
	// Pure exponential growth at +0.002/day -> dailySlope=0.002, annSlope=0.504, R^2=1.0
	smooth := genTrendSeries(10.0, 0.002, 0.0, 20)
	daily, ann, r2, err := ComputeLogPriceOLS(smooth, 252)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if math.Abs(daily-0.002) > 1e-9 || math.Abs(ann-0.504) > 1e-6 || math.Abs(r2-1.0) > 1e-9 {
		t.Fatalf("smooth OLS mismatch: daily=%.6f ann=%.6f r2=%.6f", daily, ann, r2)
	}

	// Choppy series with same drift must have strictly lower R^2 and lower trend score
	choppy := genTrendSeries(10.0, 0.002, 0.03, 20)
	_, annChop, r2Chop, err := ComputeLogPriceOLS(choppy, 252)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if r2Chop >= 0.85 {
		t.Fatalf("expected choppy series R^2 < 0.85, got %.4f", r2Chop)
	}
	if annChop*r2Chop >= ann*r2 {
		t.Fatalf("choppy trend score %.4f must be < smooth trend score %.4f", annChop*r2Chop, ann*r2)
	}
}

func TestEvaluateETFRotation_OffenseFiltersAndRiskParity(t *testing.T) {
	market := map[string]ETFMarketInput{
		// Strong smooth uptrends
		"510300.SH": {Symbol: "510300.SH", Closes: genTrendSeries(4.0, 0.003, 0.004, 21), CrowdingPercentile: fptr(60)},
		"510500.SH": {Symbol: "510500.SH", Closes: genTrendSeries(5.5, 0.004, 0.008, 21), CrowdingPercentile: fptr(70)},
		"512100.SH": {Symbol: "512100.SH", Closes: genTrendSeries(2.5, 0.005, 0.012, 21), CrowdingPercentile: fptr(96.5)}, // FILTERED: crowding > 95
		"159915.SZ": {Symbol: "159915.SZ", Closes: genTrendSeries(2.0, -0.003, 0.005, 21), CrowdingPercentile: fptr(40)}, // downtrend
		"512890.SH": {Symbol: "512890.SH", Closes: genTrendSeries(1.1, 0.0025, 0.002, 21), CrowdingPercentile: fptr(55)}, // low vol uptrend
		"513100.SH": {Symbol: "513100.SH", Closes: genTrendSeries(1.5, 0.006, 0.005, 21), PremiumPct: fptr(2.1), CrowdingPercentile: fptr(75)}, // FILTERED: cross-border premium > 1.5%
		"513180.SH": {Symbol: "513180.SH", Closes: genTrendSeries(0.6, 0.0035, 0.010, 21), PremiumPct: fptr(1.2), CrowdingPercentile: fptr(80)}, // passes premium (1.2 <= 1.5)
		"518880.SH": {Symbol: "518880.SH", Closes: genTrendSeries(5.8, 0.0015, 0.003, 21), CrowdingPercentile: fptr(50)},
		"511090.SH": {Symbol: "511090.SH", Closes: genTrendSeries(110.0, 0.0005, 0.001, 21), CrowdingPercentile: fptr(30)},
	}

	res := EvaluateETFRotation(ETFRotationInput{
		Market: market,
		AsOf:   time.Date(2026, 12, 24, 7, 0, 0, 0, time.UTC),
	})

	if res.DefenseMode || res.Mode != "offense_risk_parity" {
		t.Fatalf("expected offense_risk_parity, got mode=%s defense=%v", res.Mode, res.DefenseMode)
	}
	if len(res.SelectedSymbols) != 4 {
		t.Fatalf("expected Top 4 selected ETFs, got %d (%v)", len(res.SelectedSymbols), res.SelectedSymbols)
	}
	// Verify filtered symbols were excluded
	if _, ok := res.TargetWeights["513100.SH"]; ok {
		t.Fatalf("513100.SH with +2.1%% premium must be filtered out")
	}
	if _, ok := res.TargetWeights["512100.SH"]; ok {
		t.Fatalf("512100.SH with 96.5th crowding must be filtered out")
	}
	// Verify Risk Parity: weights sum to 1.0 and lower-vol ETF (512890.SH) gets strictly larger weight than higher-vol ETF (513180.SH)
	totalW := 0.0
	for _, w := range res.TargetWeights {
		totalW += w
	}
	if math.Abs(totalW-1.0) > 1e-5 {
		t.Fatalf("expected weights sum=1.0, got %.6f", totalW)
	}
	if res.TargetWeights["512890.SH"] <= res.TargetWeights["513180.SH"] {
		t.Fatalf("inverse-vol Risk Parity violated: DividendLowVol(%.4f) should exceed HSTECH(%.4f)",
			res.TargetWeights["512890.SH"], res.TargetWeights["513180.SH"])
	}
}

func TestEvaluateETFRotation_AllEquityBelowMA20AutoDefense(t *testing.T) {
	// All 7 equity ETFs break below MA20; Gold & 30Y-Bond are in uptrend -> 100% Bond/Gold defense via Risk Parity
	market := map[string]ETFMarketInput{
		"510300.SH": {Symbol: "510300.SH", Closes: genTrendSeries(4.0, -0.004, 0.002, 21)},
		"510500.SH": {Symbol: "510500.SH", Closes: genTrendSeries(5.5, -0.005, 0.002, 21)},
		"512100.SH": {Symbol: "512100.SH", Closes: genTrendSeries(2.5, -0.006, 0.002, 21)},
		"159915.SZ": {Symbol: "159915.SZ", Closes: genTrendSeries(2.0, -0.007, 0.002, 21)},
		"512890.SH": {Symbol: "512890.SH", Closes: genTrendSeries(1.1, -0.002, 0.001, 21)},
		"513100.SH": {Symbol: "513100.SH", Closes: genTrendSeries(1.5, -0.003, 0.002, 21)},
		"513180.SH": {Symbol: "513180.SH", Closes: genTrendSeries(0.6, -0.005, 0.003, 21)},
		"518880.SH": {Symbol: "518880.SH", Closes: genTrendSeries(5.8, 0.002, 0.006, 21)},   // Gold uptrend
		"511090.SH": {Symbol: "511090.SH", Closes: genTrendSeries(110.0, 0.001, 0.002, 21)}, // 30Y Bond uptrend (lower vol)
	}

	res := EvaluateETFRotation(ETFRotationInput{Market: market})
	if !res.DefenseMode || res.Mode != "defense_all_equity_below_ma20" {
		t.Fatalf("expected defense_all_equity_below_ma20, got mode=%s defense=%v", res.Mode, res.DefenseMode)
	}
	if res.EquityAboveMA20Count != 0 {
		t.Fatalf("expected 0 equity ETFs above MA20, got %d", res.EquityAboveMA20Count)
	}
	sumDef := res.TargetWeights["518880.SH"] + res.TargetWeights["511090.SH"]
	if math.Abs(sumDef-1.0) > 1e-5 {
		t.Fatalf("expected 100%% allocation into Bond+Gold defense, got %.6f (%v)", sumDef, res.TargetWeights)
	}
	if res.TargetWeights["511090.SH"] <= res.TargetWeights["518880.SH"] {
		t.Fatalf("expected lower-vol 30Y Bond to have larger Risk Parity weight than Gold: %v", res.TargetWeights)
	}

	// If Bond & Gold ALSO break below MA20 with negative trend -> 100% Money-ETF defense (511880.SH)
	market["518880.SH"] = ETFMarketInput{Symbol: "518880.SH", Closes: genTrendSeries(5.8, -0.003, 0.002, 21)}
	market["511090.SH"] = ETFMarketInput{Symbol: "511090.SH", Closes: genTrendSeries(110.0, -0.002, 0.001, 21)}
	resMoney := EvaluateETFRotation(ETFRotationInput{Market: market})
	if !resMoney.DefenseMode || resMoney.MoneyETFWeight != 1.0 || resMoney.TargetWeights[DefaultMoneyETFSymbol] != 1.0 {
		t.Fatalf("expected 100%% Money-ETF defense fallback, got %+v", resMoney)
	}
}

func TestEvaluateETFRotation_MissingDataNeverZero(t *testing.T) {
	res := EvaluateETFRotation(ETFRotationInput{Market: map[string]ETFMarketInput{}})
	if res.Mode != "unverified_missing_data" {
		t.Fatalf("expected unverified_missing_data, got %s", res.Mode)
	}
	if len(res.TargetWeights) != 0 {
		t.Fatalf("missing data must not fabricate weights: %v", res.TargetWeights)
	}
	for _, r := range res.Rows {
		if r.TrendScore != nil || r.AnnualizedSlope != nil || r.RSquared != nil {
			t.Fatalf("missing bars must keep score/slope/r2 nil (没取到 != 0): %+v", r)
		}
	}
}

func TestEvaluateETFRotation_FailClosedCrossBorderMissingPremiumAndMissingEquities(t *testing.T) {
	// 1) Cross-border ETFs (513100.SH, 513180.SH) with PremiumPct == nil MUST be filtered Fail-Closed
	market := map[string]ETFMarketInput{
		"510300.SH": {Symbol: "510300.SH", Closes: genTrendSeries(4.0, 0.003, 0.002, 21)},
		"510500.SH": {Symbol: "510500.SH", Closes: genTrendSeries(5.5, 0.002, 0.002, 21)},
		"512890.SH": {Symbol: "512890.SH", Closes: genTrendSeries(1.1, 0.001, 0.001, 21)},
		"513100.SH": {Symbol: "513100.SH", Closes: genTrendSeries(1.5, 0.008, 0.002, 21), PremiumPct: nil}, // nil premium -> MUST be filtered!
		"513180.SH": {Symbol: "513180.SH", Closes: genTrendSeries(0.6, 0.007, 0.002, 21), PremiumPct: nil}, // nil premium -> MUST be filtered!
	}
	res := EvaluateETFRotation(ETFRotationInput{Market: market})
	if _, ok := res.TargetWeights["513100.SH"]; ok {
		t.Fatalf("cross-border 513100.SH with nil PremiumPct must be filtered Fail-Closed")
	}
	if _, ok := res.TargetWeights["513180.SH"]; ok {
		t.Fatalf("cross-border 513180.SH with nil PremiumPct must be filtered Fail-Closed")
	}
	foundReason := false
	for _, r := range res.Rows {
		if r.Symbol == "513100.SH" && r.Filtered {
			for _, reason := range r.FilterReasons {
				if reason == "unverified_cross_border_premium" {
					foundReason = true
				}
			}
		}
	}
	if !foundReason {
		t.Fatalf("expected unverified_cross_border_premium filter reason on 513100.SH")
	}

	// 2) Only defensive Bond/Gold bars present, all 7 equity ETFs missing -> defense_unverified_equity_regime
	onlyDef := map[string]ETFMarketInput{
		"518880.SH": {Symbol: "518880.SH", Closes: genTrendSeries(5.8, 0.002, 0.003, 21)},
		"511090.SH": {Symbol: "511090.SH", Closes: genTrendSeries(110.0, 0.001, 0.001, 21)},
	}
	resDef := EvaluateETFRotation(ETFRotationInput{Market: onlyDef})
	if !resDef.DefenseMode || resDef.Mode != "defense_unverified_equity_regime" || resDef.DefenseReason != "all_equity_etfs_missing_data" {
		t.Fatalf("missing all equity bars must Fail-Closed into defense_unverified_equity_regime, got %+v", resDef)
	}
	sumDef := resDef.TargetWeights["518880.SH"] + resDef.TargetWeights["511090.SH"]
	if math.Abs(sumDef-1.0) > 1e-5 {
		t.Fatalf("defense_unverified_equity_regime must allocate 100%% to Bond/Gold, got %.6f", sumDef)
	}
}

func TestEvaluateETFRotation_MinHoldingsPreventsSingleETFConcentration(t *testing.T) {
	// Only 1 equity ETF qualifies while MinHoldings=3 -> must cap it at <= 1/3 (0.333333)
	// and route remaining 2/3 into defensive Bond/Gold (or Money ETF when Bond/Gold weak).
	market := map[string]ETFMarketInput{
		"510300.SH": {Symbol: "510300.SH", Closes: genTrendSeries(4.0, 0.004, 0.003, 21)},  // sole qualifying offense ETF
		"510500.SH": {Symbol: "510500.SH", Closes: genTrendSeries(5.5, -0.003, 0.003, 21)}, // downtrend
		"512100.SH": {Symbol: "512100.SH", Closes: genTrendSeries(2.5, -0.004, 0.003, 21)}, // downtrend
		"518880.SH": {Symbol: "518880.SH", Closes: genTrendSeries(5.8, -0.002, 0.003, 21)}, // gold weak
		"511090.SH": {Symbol: "511090.SH", Closes: genTrendSeries(110.0, -0.001, 0.001, 21)},
	}
	res := EvaluateETFRotation(ETFRotationInput{Market: market})
	if res.Mode != "offense_risk_parity" {
		t.Fatalf("expected offense_risk_parity, got %s", res.Mode)
	}
	w300 := res.TargetWeights["510300.SH"]
	if w300 > (1.0/3.0)+1e-5 || w300 < 0.33 {
		t.Fatalf("single qualifying ETF must be capped at 1/MinHoldings (0.333333), got %.6f", w300)
	}
	if math.Abs(res.MoneyETFWeight-(1.0-w300)) > 1e-4 {
		t.Fatalf("excess weight must route to Money ETF defense: w300=%.6f money=%.6f", w300, res.MoneyETFWeight)
	}
	totalW := 0.0
	for _, w := range res.TargetWeights {
		totalW += w
	}
	if math.Abs(totalW-1.0) > 1e-5 {
		t.Fatalf("weights must sum to 1.0, got %.6f (%v)", totalW, res.TargetWeights)
	}
}

func trendCloses(n int, start, daily float64) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = start * math.Pow(1+daily, float64(i))
	}
	return out
}

func TestETFDefenseCapsSingleAsset(t *testing.T) {
	res := EvaluateETFRotation(ETFRotationInput{Market: map[string]ETFMarketInput{
		"510300.SH": {Closes: trendCloses(30, 4, -0.01)},
		"518880.SH": {Closes: trendCloses(30, 5, 0.003)},
		"511090.SH": {Closes: trendCloses(30, 120, -0.002)},
	}})
	if !res.DefenseMode || res.TargetWeights["518880.SH"] > 0.6+1e-9 || math.Abs(res.TargetWeights["518880.SH"]+res.MoneyETFWeight-1) > 1e-6 {
		t.Fatalf("mode=%s weights=%v", res.Mode, res.TargetWeights)
	}
}

func TestETFUnadjustedSplitIsNotATrend(t *testing.T) {
	closes := trendCloses(30, 4, 0.004)
	for i := 20; i < len(closes); i++ {
		closes[i] /= 2 // 1 拆 2，行情源未复权
	}
	res := EvaluateETFRotation(ETFRotationInput{Market: map[string]ETFMarketInput{"510300.SH": {Closes: closes}}})
	for _, r := range res.Rows {
		if r.Symbol == "510300.SH" && (r.DataReady || r.TrendScore != nil || len(r.FilterReasons) == 0) {
			t.Fatalf("split scored as a crash: %+v", r)
		}
	}
	if res.EquityReadyCount != 0 {
		t.Fatal("corrupted series must not vote in the equity regime")
	}
}
