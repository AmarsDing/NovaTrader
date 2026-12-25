package backtest

import (
	"math"
	"math/rand"
	"testing"
	"time"
)

func nearTol(a, b, tol float64) bool {
	return math.Abs(a-b) <= tol
}

// ---------------------------------------------------------------------------
// 1. Deflated Sharpe Ratio (DSR) Tests
// ---------------------------------------------------------------------------

func TestComputeDSRAccountsForTrialsSkewnessAndKurtosis(t *testing.T) {
	// Zero-mean symmetric returns: ObservedSR = 0, N = 1 -> DSR must be exactly 0.50.
	zeroMean := make([]float64, 40)
	for i := range zeroMean {
		if i%2 == 0 {
			zeroMean[i] = 0.01
		} else {
			zeroMean[i] = -0.01
		}
	}
	r0 := ComputeDSR(DSRInput{Returns: zeroMean, RiskFree: 0, Trials: 1})
	if r0.DSR == nil || !nearTol(*r0.DSR, 0.5, 1e-6) {
		t.Fatalf("zero-SR N=1 DSR = %v, want 0.5", r0.DSR)
	}

	// Positive-drift return series: increasing trial count N must strictly deflate DSR.
	pos := make([]float64, 120)
	for i := range pos {
		switch i % 4 {
		case 0:
			pos[i] = 0.012
		case 1:
			pos[i] = 0.008
		case 2:
			pos[i] = -0.004
		case 3:
			pos[i] = 0.004
		}
	}
	d1 := ComputeDSR(DSRInput{Returns: pos, RiskFree: 0.02, Trials: 1})
	d10 := ComputeDSR(DSRInput{Returns: pos, RiskFree: 0.02, Trials: 10})
	d200 := ComputeDSR(DSRInput{Returns: pos, RiskFree: 0.02, Trials: 200})
	if d1.DSR == nil || d10.DSR == nil || d200.DSR == nil {
		t.Fatalf("expected non-nil DSRs: %+v %+v %+v", d1, d10, d200)
	}
	if !(*d1.DSR > *d10.DSR && *d10.DSR > *d200.DSR) {
		t.Fatalf("DSR must strictly decrease as Trials increase: N1=%.6f N10=%.6f N200=%.6f", *d1.DSR, *d10.DSR, *d200.DSR)
	}
	if *d200.BenchmarkSR <= *d10.BenchmarkSR || *d10.BenchmarkSR <= 0 {
		t.Fatalf("BenchmarkSR must increase with Trials: N10=%v N200=%v", d10.BenchmarkSR, d200.BenchmarkSR)
	}

	// Negative skewness & fat left tail reduces DSR relative to symmetric positive series.
	// Build two series with matching mean & std, one negatively skewed (left crash) vs positive skew.
	negSkew := make([]float64, 60)
	posSkew := make([]float64, 60)
	for i := range negSkew {
		negSkew[i] = 0.004
		posSkew[i] = -0.001
	}
	negSkew[0] = -0.08 // sharp crash -> strong negative skew & high kurtosis
	posSkew[0] = 0.215 // sharp upside -> strong positive skew
	rn := ComputeDSR(DSRInput{Returns: negSkew, Trials: 1})
	rp := ComputeDSR(DSRInput{Returns: posSkew, Trials: 1})
	if rn.Skewness == nil || *rn.Skewness >= 0 {
		t.Fatalf("expected negative skewness, got %v", rn.Skewness)
	}
	if rp.Skewness == nil || *rp.Skewness <= 0 {
		t.Fatalf("expected positive skewness, got %v", rp.Skewness)
	}
	if rn.ExcessKurtosis == nil || *rn.ExcessKurtosis <= 10 {
		t.Fatalf("expected leptokurtic excess kurtosis > 10, got %v", rn.ExcessKurtosis)
	}

	// Missing-not-zero safety: < 4 samples, constant returns, or all NaN -> nil DSR.
	for _, bad := range [][]float64{
		nil,
		{0.01, -0.01, 0.02},
		{0.01, 0.01, 0.01, 0.01, 0.01},
		{math.NaN(), math.Inf(1), math.NaN(), math.Inf(-1)},
	} {
		rb := ComputeDSR(DSRInput{Returns: bad, Trials: 5})
		if rb.DSR != nil {
			t.Fatalf("expected nil DSR for degenerate input %v, got %v", bad, *rb.DSR)
		}
	}
}

// ---------------------------------------------------------------------------
// 2. Sortino, Nullable Calmar, and Time Under Water (TUW) Tests
// ---------------------------------------------------------------------------

func TestSortinoCalmarAndTUW(t *testing.T) {
	// Hand-calculated Sortino with MAR = 0:
	// returns = {0.04, -0.02, 0.02, -0.04} -> mean = 0, downSq/4 = (0.0004+0.0016)/4 = 0.0005.
	rets := []float64{0.04, -0.02, 0.02, -0.04}
	s := ComputeSortino(rets, 0)
	if s == nil || !nearTol(*s, 0, 1e-12) {
		t.Fatalf("zero-mean Sortino = %v, want 0", s)
	}

	// Positive mean with known downside deviation:
	// returns = {0.06, -0.02, 0.04, -0.02} -> mean = 0.015, downSD = sqrt((0.0004+0.0004)/4) = sqrt(0.0002).
	retsPos := []float64{0.06, -0.02, 0.04, -0.02}
	sPos := ComputeSortino(retsPos, 0)
	wantSortino := 0.015 / math.Sqrt(0.0002) * math.Sqrt(252)
	if sPos == nil || !nearTol(*sPos, wantSortino, 1e-9) {
		t.Fatalf("Sortino = %v, want %v", sPos, wantSortino)
	}

	// All positive returns (no downside) -> Sortino MUST be nil (never 0 or +Inf).
	if sUp := ComputeSortino([]float64{0.01, 0.02, 0.03}, 0); sUp != nil {
		t.Fatalf("zero-downside Sortino must be nil, got %v", *sUp)
	}
	if sEmpty := ComputeSortino(nil, 0); sEmpty != nil {
		t.Fatalf("empty Sortino must be nil, got %v", *sEmpty)
	}

	// Nullable Calmar: nil on 0 drawdown or NaN, exact ratio otherwise.
	if c := ComputeCalmar(0.25, 0); c != nil {
		t.Fatalf("zero-drawdown ComputeCalmar must be nil, got %v", *c)
	}
	if c := ComputeCalmar(0.25, 0.10); c == nil || !nearTol(*c, 2.5, 1e-9) {
		t.Fatalf("ComputeCalmar(0.25, 0.10) = %v, want 2.5", c)
	}

	// Time Under Water (TUW):
	// Day 1: 110 (peak)
	// Day 2: 105 (under 1)
	// Day 3: 108 (under 2)
	// Day 4: 115 (recovered! episode 1 len=2)
	// Day 5: 110 (under 1)
	// Day 6: 100 (under 2)
	// Day 7: 105 (under 3, still under at end -> episode 2 len=3, unrecovered)
	eq := []EquityPoint{
		{Day: day("2026-01-05"), Equity: 110},
		{Day: day("2026-01-06"), Equity: 105},
		{Day: day("2026-01-07"), Equity: 108},
		{Day: day("2026-01-08"), Equity: 115},
		{Day: day("2026-01-09"), Equity: 110},
		{Day: day("2026-01-12"), Equity: 100},
		{Day: day("2026-01-13"), Equity: 105},
	}
	tuw := ComputeTUW(100, eq)
	if tuw == nil {
		t.Fatalf("expected non-nil TUW")
	}
	if tuw.MaxDays != 3 || tuw.CurrentDays != 3 || tuw.Episodes != 2 || tuw.Recovered {
		t.Fatalf("unexpected TUW stats: %+v", tuw)
	}
	if tuw.AvgDays == nil || !nearTol(*tuw.AvgDays, 2.5, 1e-9) {
		t.Fatalf("AvgDays = %v, want 2.5", tuw.AvgDays)
	}
	if tuw.PctUnderWater == nil || !nearTol(*tuw.PctUnderWater, 5.0/7.0, 1e-9) {
		t.Fatalf("PctUnderWater = %v, want 5/7", tuw.PctUnderWater)
	}
	if !tuw.LongestStart.Equal(day("2026-01-09")) || !tuw.LongestEnd.Equal(day("2026-01-13")) {
		t.Fatalf("longest range = [%s, %s]", tuw.LongestStart, tuw.LongestEnd)
	}

	// Compute() integration populates Sortino & TUW without breaking comparability.
	m := Compute(100, 0, eq, nil, nil)
	if m.Sortino == nil || m.TUW == nil || m.TUW.MaxDays != 3 {
		t.Fatalf("Compute() should populate Sortino & TUW: %+v", m)
	}
	if m.CVaR5 != nil || m.CVaR1 != nil {
		t.Fatalf("7-day equity must leave CVaR5/CVaR1 nil (insufficient tail sample), got %v/%v", m.CVaR5, m.CVaR1)
	}
	if ComputeTUW(100, nil) != nil {
		t.Fatalf("empty equity TUW must be nil")
	}
}

// ---------------------------------------------------------------------------
// 3. CVaR (5% / 1%) Tests
// ---------------------------------------------------------------------------

func TestComputeCVaR5And1AccuracyAndSampleGuards(t *testing.T) {
	// 100 returns: {-0.10, -0.05, -0.04, -0.03, -0.02} followed by 95 zeros/positives.
	rets := make([]float64, 100)
	rets[0] = -0.10
	rets[1] = -0.05
	rets[2] = -0.04
	rets[3] = -0.03
	rets[4] = -0.02
	for i := 5; i < 100; i++ {
		rets[i] = 0.005
	}
	tr := ComputeTailRisk(rets)
	if tr.SampleDays != 100 {
		t.Fatalf("SampleDays = %d, want 100", tr.SampleDays)
	}
	// Exact 5% CVaR = mean of worst 5 returns = (-0.10-0.05-0.04-0.03-0.02)/5 = -0.048.
	if tr.CVaR5 == nil || !nearTol(*tr.CVaR5, -0.048, 1e-12) {
		t.Fatalf("CVaR5 = %v, want -0.048", tr.CVaR5)
	}
	// Exact 1% CVaR = worst 1 return = -0.10.
	if tr.CVaR1 == nil || !nearTol(*tr.CVaR1, -0.10, 1e-12) {
		t.Fatalf("CVaR1 = %v, want -0.10", tr.CVaR1)
	}
	if !(*tr.CVaR1 <= *tr.CVaR5 && *tr.CVaR5 <= *tr.VaR5) {
		t.Fatalf("tail ordering violated: CVaR1=%v CVaR5=%v VaR5=%v", *tr.CVaR1, *tr.CVaR5, *tr.VaR5)
	}

	// 25 returns: enough for CVaR5 (>=20) with fractional interpolation (0.05*25 = 1.25),
	// NOT enough for CVaR1 (<100) -> CVaR1 must be nil!
	rets25 := make([]float64, 25)
	rets25[0] = -0.08
	rets25[1] = -0.04
	for i := 2; i < 25; i++ {
		rets25[i] = 0.01
	}
	tr25 := ComputeTailRisk(rets25)
	// Acerbi-Tasche: (1 * -0.08 + 0.25 * -0.04) / 1.25 = -0.09 / 1.25 = -0.072.
	// VaR5 empirical lower quantile at ceil(1.25)-1 = idx 1 -> -0.04; coherence CVaR5 <= VaR5 must hold!
	if tr25.CVaR5 == nil || !nearTol(*tr25.CVaR5, -0.072, 1e-12) {
		t.Fatalf("interpolated CVaR5 = %v, want -0.072", tr25.CVaR5)
	}
	if tr25.VaR5 == nil || !nearTol(*tr25.VaR5, -0.04, 1e-12) {
		t.Fatalf("non-integer VaR5 = %v, want -0.04", tr25.VaR5)
	}
	if *tr25.CVaR5 > *tr25.VaR5 {
		t.Fatalf("coherence inequality violated: CVaR5=%v > VaR5=%v", *tr25.CVaR5, *tr25.VaR5)
	}
	if tr25.CVaR1 != nil {
		t.Fatalf("25-day CVaR1 must be nil, got %v", *tr25.CVaR1)
	}

	// NaN values are filtered before sample check (so 19 valid + 5 NaN -> CVaR5 nil).
	withNaN := append(make([]float64, 19), math.NaN(), math.NaN(), math.NaN(), math.NaN(), math.NaN())
	if ComputeCVaR(withNaN, 0.05) != nil {
		t.Fatalf("19 finite + 5 NaN must return nil for CVaR5")
	}
}

// ---------------------------------------------------------------------------
// 4. RankIC / ICIR / IC Half-Life Tests
// ---------------------------------------------------------------------------

// padSlices 把每期复制到 MinRankICSample 只以上。整份复制只产生同值并列，秩相关不变。
func padSlices(in []CrossSectionSlice) []CrossSectionSlice {
	out := make([]CrossSectionSlice, len(in))
	for i, s := range in {
		out[i].AsOf = s.AsOf
		for len(out[i].Points) < MinRankICSample*2 {
			out[i].Points = append(out[i].Points, s.Points...)
		}
	}
	return out
}

// 小截面的 IC 是噪声：保留在序列里并标明，但不进均值、ICIR 和 t 值。
func TestRankICSmallCrossSectionIsInsufficient(t *testing.T) {
	small := CrossSectionSlice{AsOf: day("2026-01-05")}
	for i := 0; i < 3; i++ {
		small.Points = append(small.Points, FactorPoint{Factor: float64(i), ForwardReturn: float64(i)})
	}
	r := ComputeRankIC([]CrossSectionSlice{small}, nil, 1)
	if r.MeanRankIC != nil || r.ICIR != nil || r.ValidPeriods != 0 || r.InsufficientPeriods != 1 {
		t.Fatalf("3 stocks must not produce an IC conclusion: %+v", r)
	}
	if !r.Series[0].Insufficient || r.Series[0].RankIC == nil || r.SmallSampleMeanIC == nil || *r.SmallSampleMeanIC != 1 {
		t.Fatalf("small sample must stay visible: %+v", r)
	}
}

// 5 日标签每日滚动：相邻 IC 重叠，年化 ICIR 不能再是 日频×√252。
func TestICIRAnnualizationCorrectsOverlap(t *testing.T) {
	rng := rand.New(rand.NewSource(5))
	const n, hold = 250, 5
	noise := make([]float64, n+hold)
	for i := range noise {
		noise[i] = rng.NormFloat64()
	}
	var slices []CrossSectionSlice
	for i := 0; i < n; i++ {
		avg := 0.0
		for _, v := range noise[i : i+hold] {
			avg += v / hold
		}
		s := CrossSectionSlice{AsOf: day("2026-01-05").AddDate(0, 0, i)}
		for k := 0; k < 60; k++ {
			x := float64(k)
			s.Points = append(s.Points, FactorPoint{Factor: x, ForwardReturn: (0.1+avg)*x + 20*math.Sin(float64(k*k+i))})
		}
		slices = append(slices, s)
	}
	one, five := ComputeRankIC(slices, nil, 1), ComputeRankIC(slices, nil, hold)
	if *one.ICIR != *five.ICIR || !nearTol(*one.ICIRAnnualized, *one.ICIR*math.Sqrt(252)*math.Sqrt(250.0/249), 0.02**one.ICIRAnnualized) {
		t.Fatalf("daily non-overlapping case changed: %v %v", *one.ICIR, *one.ICIRAnnualized)
	}
	if *five.ICIRAnnualized > 0.7**one.ICIRAnnualized || *five.NWT > 0.7**one.NWT {
		t.Fatalf("overlap not corrected: %v vs %v", *five.ICIRAnnualized, *one.ICIRAnnualized)
	}
}

func TestRankICICIRAndHalfLife(t *testing.T) {
	// Period 1: perfect monotonic positive correlation -> RankIC = +1.0
	// Period 2: imperfect positive correlation
	// Period 3: degenerate (all tied factor values) -> skipped, NOT fabricated as 0!
	slices := []CrossSectionSlice{
		{
			AsOf: day("2026-01-05"),
			Points: []FactorPoint{
				{Symbol: "A", Factor: 1, ForwardReturn: 0.01},
				{Symbol: "B", Factor: 2, ForwardReturn: 0.02},
				{Symbol: "C", Factor: 3, ForwardReturn: 0.05},
				{Symbol: "D", Factor: 4, ForwardReturn: 0.09},
				{Symbol: "BAD", Factor: math.NaN(), ForwardReturn: 0.03}, // filtered out
			},
		},
		{
			AsOf: day("2026-01-06"),
			Points: []FactorPoint{
				{Symbol: "A", Factor: 1, ForwardReturn: 0.02},
				{Symbol: "B", Factor: 2, ForwardReturn: 0.01},
				{Symbol: "C", Factor: 3, ForwardReturn: 0.03},
				{Symbol: "D", Factor: 4, ForwardReturn: 0.04},
			},
		},
		{
			AsOf: day("2026-01-07"),
			Points: []FactorPoint{
				{Symbol: "A", Factor: 5, ForwardReturn: 0.01},
				{Symbol: "B", Factor: 5, ForwardReturn: 0.02},
				{Symbol: "C", Factor: 5, ForwardReturn: 0.03},
			},
		},
	}

	// Exact exponential decay curve with half-life = 5.0 days: IC(h) = 0.08 * 2^(-h/5).
	curve := []HorizonIC{
		{HorizonDays: 1, MeanRankIC: 0.08 * math.Pow(2, -1.0/5.0)},
		{HorizonDays: 5, MeanRankIC: 0.04},
		{HorizonDays: 10, MeanRankIC: 0.02},
		{HorizonDays: 15, MeanRankIC: 0.01},
	}

	res := ComputeRankIC(padSlices(slices), curve, 1)
	if res.ValidPeriods != 2 || res.SkippedPeriods != 1 {
		t.Fatalf("periods valid=%d skipped=%d, want 2/1", res.ValidPeriods, res.SkippedPeriods)
	}
	if res.Series[0].RankIC == nil || !nearTol(*res.Series[0].RankIC, 1.0, 1e-12) {
		t.Fatalf("period 0 RankIC = %v, want 1.0", res.Series[0].RankIC)
	}
	// Period 1 ranks: x=[1,2,3,4], y=[2,1,3,4] -> Spearman = 1 - 6*2/(4*15) = 0.8.
	if res.Series[1].RankIC == nil || !nearTol(*res.Series[1].RankIC, 0.8, 1e-12) {
		t.Fatalf("period 1 RankIC = %v, want 0.8", res.Series[1].RankIC)
	}
	if res.Series[2].RankIC != nil {
		t.Fatalf("all-tied period must produce nil RankIC, got %v", *res.Series[2].RankIC)
	}
	if res.MeanRankIC == nil || !nearTol(*res.MeanRankIC, 0.9, 1e-12) {
		t.Fatalf("MeanRankIC = %v, want 0.9", res.MeanRankIC)
	}
	// Sample std of {1.0, 0.8} = sqrt(0.02) = 0.141421356... -> ICIR = 0.9 / sqrt(0.02).
	wantICIR := 0.9 / math.Sqrt(0.02)
	if res.ICIR == nil || !nearTol(*res.ICIR, wantICIR, 1e-9) {
		t.Fatalf("ICIR = %v, want %v", res.ICIR, wantICIR)
	}
	if res.HalfLifeDays == nil || !nearTol(*res.HalfLifeDays, 5.0, 1e-9) {
		t.Fatalf("HalfLifeDays = %v, want 5.0", res.HalfLifeDays)
	}

	// Non-decaying IC curve must return nil half-life (not negative or zero).
	if hl := EstimateICHalfLife([]HorizonIC{{1, 0.02}, {5, 0.04}, {10, 0.06}}); hl != nil {
		t.Fatalf("increasing IC curve must return nil half-life, got %v", *hl)
	}
}

// ---------------------------------------------------------------------------
// 5. Implementation Shortfall (TCA 4-Way Decomposition) Tests
// ---------------------------------------------------------------------------

func TestImplementationShortfallFourWayIdentity(t *testing.T) {
	// Buy order:
	//   Target=1000, Filled=800, P_d=10.00, P_a=10.05, P_e=10.12, P_c=10.30, Fees=25.0
	//   Paper notional = 10,000
	//   Delay       = +1 * 800 * (10.05 - 10.00) = +40.00 (40 bps)
	//   Slippage    = +1 * 800 * (10.12 - 10.05) = +56.00 (56 bps)
	//   Opportunity = +1 * 200 * (10.30 - 10.00) = +60.00 (60 bps)
	//   Explicit    = +25.00                             (25 bps)
	//   Total IS    = +181.00                            (181 bps)
	// Verify PaperPnL - ActualPnL identity:
	//   PaperPnL  = 1000 * (10.30 - 10.00) = 300
	//   ActualPnL = 800 * (10.30 - 10.12) - 25 = 144 - 25 = 119
	//   PaperPnL - ActualPnL = 300 - 119 = 181.00 (EXACT!)
	orders := []TCAOrder{
		{
			Symbol:        "600519.SH",
			Side:          "buy",
			TargetQty:     1000,
			FilledQty:     800,
			DecisionPrice: 10.00,
			ArrivalPrice:  10.05,
			AvgExecPrice:  10.12,
			ClosePrice:    10.30,
			ExplicitFees:  25.0,
		},
		// Sell order with price improvement on slippage:
		//   Target=1000, Filled=1000, P_d=20.00, P_a=19.90, P_e=19.95, Fees=30.0
		//   Paper notional = 20,000
		//   Delay       = -1 * 1000 * (19.90 - 20.00) = +100.00
		//   Slippage    = -1 * 1000 * (19.95 - 19.90) = -50.00 (price improvement)
		//   Opportunity = 0
		//   Explicit    = +30.00
		//   Total IS    = +80.00
		{
			Symbol:        "000001.SZ",
			Side:          "sell",
			TargetQty:     1000,
			FilledQty:     1000,
			DecisionPrice: 20.00,
			ArrivalPrice:  19.90,
			AvgExecPrice:  19.95,
			ClosePrice:    19.80,
			ExplicitFees:  30.0,
		},
		// Invalid order (missing decision price) -> skipped, never fabricated as 0.
		{
			Symbol:        "300750.SZ",
			Side:          "buy",
			TargetQty:     500,
			FilledQty:     500,
			DecisionPrice: 0,
		},
	}

	res := ComputeImplementationShortfall(orders)
	if res.ValidOrders != 2 || res.SkippedOrders != 1 {
		t.Fatalf("valid=%d skipped=%d, want 2/1", res.ValidOrders, res.SkippedOrders)
	}
	if !nearTol(res.DelayCost, 140.0, 1e-9) ||
		!nearTol(res.SlippageCost, 6.0, 1e-9) ||
		!nearTol(res.OpportunityCost, 60.0, 1e-9) ||
		!nearTol(res.ExplicitFees, 55.0, 1e-9) ||
		!nearTol(res.TotalISCost, 261.0, 1e-9) {
		t.Fatalf("unexpected 4-way cost totals: %+v", res)
	}
	// Exact sum of bps == TotalISBps = 261 / 30000 * 10000 = 87.0 bps.
	sumBps := *res.DelayBps + *res.SlippageBps + *res.OpportunityBps + *res.ExplicitFeeBps
	if !nearTol(*res.TotalISBps, 87.0, 1e-9) || !nearTol(sumBps, *res.TotalISBps, 1e-9) {
		t.Fatalf("TotalISBps=%v sumBps=%v want 87.0", *res.TotalISBps, sumBps)
	}
	if res.FillRate == nil || !nearTol(*res.FillRate, 1800.0/2000.0, 1e-9) {
		t.Fatalf("FillRate = %v, want 0.9", res.FillRate)
	}

	// Empty orders -> nil bps pointers (missing-not-zero).
	empty := ComputeImplementationShortfall(nil)
	if empty.TotalISBps != nil || empty.FillRate != nil {
		t.Fatalf("empty TCA must return nil bps/fill_rate: %+v", empty)
	}
}

// ---------------------------------------------------------------------------
// 6. MFE / MAE & Exit Efficiency Tests
// ---------------------------------------------------------------------------

func TestExcursionMFEMAEAndExitEfficiency(t *testing.T) {
	trades := []TradeExcursion{
		{
			RoundID:    1,
			Symbol:     "600519.SH",
			EntryPrice: 100,
			ExitPrice:  108, // +8% realized
			MaxHigh:    110, // +10% MFE -> ExitEfficiency = 0.80
			MinLow:     98,  // -2% MAE
		},
		{
			RoundID:         2,
			Symbol:          "000001.SZ",
			EntryPrice:      10,
			ExitPrice:       10.6, // +6% realized
			MaxHigh:         12.0, // +20% total MFE (entry day spike)
			SellableMaxHigh: 11.0, // +10% T+1 sellable MFE -> ExitEfficiency = 0.60
			MinLow:          9.6,  // -4% MAE
		},
		{
			// Never went into profit (MaxHigh <= Entry) -> ExitEfficiency must be nil!
			RoundID:    3,
			Symbol:     "300750.SZ",
			EntryPrice: 50,
			ExitPrice:  47,
			MaxHigh:    50, // 0% MFE
			MinLow:     47, // -6% MAE
		},
		{
			// Invalid (EntryPrice == 0) -> skipped.
			RoundID:    4,
			Symbol:     "BAD",
			EntryPrice: 0,
			MaxHigh:    10,
			MinLow:     9,
		},
	}

	res := ComputeExcursion(trades)
	if res.SampleCount != 3 || res.SkippedCount != 1 {
		t.Fatalf("sample=%d skipped=%d, want 3/1", res.SampleCount, res.SkippedCount)
	}
	if res.PerTrade[0].ExitEfficiency == nil || !nearTol(*res.PerTrade[0].ExitEfficiency, 0.80, 1e-9) {
		t.Fatalf("trade 1 ExitEfficiency = %v, want 0.80", res.PerTrade[0].ExitEfficiency)
	}
	if res.PerTrade[1].ExitEfficiency == nil || !nearTol(*res.PerTrade[1].ExitEfficiency, 0.60, 1e-9) {
		t.Fatalf("trade 2 T+1 ExitEfficiency = %v, want 0.60", res.PerTrade[1].ExitEfficiency)
	}
	if res.PerTrade[2].ExitEfficiency != nil {
		t.Fatalf("trade 3 with 0 MFE must have nil ExitEfficiency, got %v", *res.PerTrade[2].ExitEfficiency)
	}
	if res.AvgExitEfficiency == nil || !nearTol(*res.AvgExitEfficiency, 0.70, 1e-9) {
		t.Fatalf("AvgExitEfficiency = %v, want 0.70", res.AvgExitEfficiency)
	}
	// AvgMFE = (0.10 + 0.20 + 0.00)/3 = 0.10, AvgMAE = (-0.02 - 0.04 - 0.06)/3 = -0.04 -> EdgeRatio = 2.5.
	if res.EdgeRatio == nil || !nearTol(*res.EdgeRatio, 2.5, 1e-9) {
		t.Fatalf("EdgeRatio = %v, want 2.5", res.EdgeRatio)
	}

	// Empty input -> all pointers nil.
	empty := ComputeExcursion(nil)
	if empty.AvgMFE != nil || empty.AvgMAE != nil || empty.EdgeRatio != nil {
		t.Fatalf("empty excursion must have nil aggregates: %+v", empty)
	}
}

// ---------------------------------------------------------------------------
// 7. Regime-Split Performance Matrix Tests
// ---------------------------------------------------------------------------

func TestRegimeSplitPerformanceMatrix(t *testing.T) {
	base := day("2026-03-02")
	mkDay := func(offset int) time.Time { return base.AddDate(0, 0, offset) }

	// 5 trading days:
	// Day 0: +10% (110) — stage="hot",  overlay="normal"
	// Day 1: +10% (121) — stage="hot",  overlay="normal"
	// Day 2: -10% (108.9) — stage="fade", overlay="risk_off"
	// Day 3: -10% (98.01) — stage="fade", overlay="risk_off"
	// Day 4: +5%  (102.9105) — unlabelled!
	eq := []EquityPoint{
		{Day: mkDay(0), Equity: 110},
		{Day: mkDay(1), Equity: 121},
		{Day: mkDay(2), Equity: 108.9},
		{Day: mkDay(3), Equity: 98.01},
		{Day: mkDay(4), Equity: 102.9105},
	}
	tags := []RegimeTag{
		{Day: mkDay(0), Stage: "hot", Overlay: "normal"},
		{Day: mkDay(1), Stage: "hot", Overlay: "normal"},
		{Day: mkDay(2), Stage: "fade", Overlay: "risk_off"},
		{Day: mkDay(3), Stage: "fade", Overlay: "risk_off"},
	}
	rounds := []Round{
		{ID: 1, OpenTime: mkDay(0), PnL: 10, Return: 0.10},
		{ID: 2, OpenTime: mkDay(2), PnL: -8, Return: -0.08},
	}

	mat := ComputeRegimeMatrix(100, 0, eq, rounds, tags)
	if mat.UnlabelledDays != 1 {
		t.Fatalf("UnlabelledDays = %d, want 1", mat.UnlabelledDays)
	}
	if len(mat.ByStage) != 2 || len(mat.ByOverlay) != 2 || len(mat.ByCell) != 2 {
		t.Fatalf("unexpected regime matrix dimensions: stage=%d overlay=%d cell=%d", len(mat.ByStage), len(mat.ByOverlay), len(mat.ByCell))
	}

	// Sorted alphabetically: "fade" first, "hot" second.
	fade := mat.ByStage[0]
	hot := mat.ByStage[1]
	if fade.Regime != "fade" || hot.Regime != "hot" {
		t.Fatalf("unexpected stage order: %+v", mat.ByStage)
	}
	// hot: (1.1 * 1.1) - 1 = +0.21, 0 drawdown -> Calmar nil, Sortino nil (no negative days), WinRate = 1.0.
	if hot.Days != 2 || hot.CumulativeReturn == nil || !nearTol(*hot.CumulativeReturn, 0.21, 1e-9) {
		t.Fatalf("hot cumulative return = %+v, want 0.21", hot)
	}
	if hot.Calmar != nil || hot.Sortino != nil || hot.CVaR5 != nil {
		t.Fatalf("hot with 0 drawdown / 0 downside / 2 days must keep Calmar/Sortino/CVaR5 nil: %+v", hot)
	}
	if hot.WinRate == nil || !nearTol(*hot.WinRate, 1.0, 1e-9) {
		t.Fatalf("hot WinRate = %v, want 1.0", hot.WinRate)
	}

	// fade: (0.9 * 0.9) - 1 = -0.19, drawdown = 0.19, Sortino negative & non-nil, WinRate = 0.
	if fade.Days != 2 || fade.CumulativeReturn == nil || !nearTol(*fade.CumulativeReturn, -0.19, 1e-9) {
		t.Fatalf("fade cumulative return = %+v, want -0.19", fade)
	}
	if fade.MaxDrawdown == nil || !nearTol(*fade.MaxDrawdown, 0.19, 1e-9) {
		t.Fatalf("fade MaxDrawdown = %v, want 0.19", fade.MaxDrawdown)
	}
	if fade.Sortino == nil || *fade.Sortino >= 0 {
		t.Fatalf("fade Sortino must be negative, got %v", fade.Sortino)
	}
	if fade.WinRate == nil || !nearTol(*fade.WinRate, 0.0, 1e-9) {
		t.Fatalf("fade WinRate = %v, want 0.0", fade.WinRate)
	}

	// 2D cell check: "fade|risk_off" & "hot|normal".
	if mat.ByCell[0].Regime != "fade|risk_off" || mat.ByCell[1].Regime != "hot|normal" {
		t.Fatalf("unexpected 2D cells: %+v", mat.ByCell)
	}

	// Regression: NaN equity on one day must NOT leak NaN into the following day's regime bucket.
	eqNaN := []EquityPoint{
		{Day: mkDay(0), Equity: 110},       // +10% (hot)
		{Day: mkDay(1), Equity: math.NaN()}, // NaN day skipped
		{Day: mkDay(2), Equity: 120},       // prev was NaN -> must also be skipped, NOT NaN return!
		{Day: mkDay(3), Equity: 132},       // +10% (hot)
	}
	tagsNaN := []RegimeTag{
		{Day: mkDay(0), Stage: "hot", Overlay: "normal"},
		{Day: mkDay(1), Stage: "hot", Overlay: "normal"},
		{Day: mkDay(2), Stage: "hot", Overlay: "normal"},
		{Day: mkDay(3), Stage: "hot", Overlay: "normal"},
	}
	matNaN := ComputeRegimeMatrix(100, 0, eqNaN, nil, tagsNaN)
	if len(matNaN.ByStage) != 1 {
		t.Fatalf("expected 1 hot stage, got %+v", matNaN.ByStage)
	}
	hNaN := matNaN.ByStage[0]
	if hNaN.Days != 2 || hNaN.CumulativeReturn == nil || !nearTol(*hNaN.CumulativeReturn, 0.21, 1e-9) {
		t.Fatalf("NaN day corrupted subsequent regime return: %+v", hNaN)
	}
	if hNaN.MaxDrawdown == nil || math.IsNaN(*hNaN.MaxDrawdown) {
		t.Fatalf("NaN leaked into MaxDrawdown: %+v", hNaN)
	}
}

// ---------------------------------------------------------------------------
// 8. Brinson-Fachler Sector Attribution Tests
// ---------------------------------------------------------------------------

func TestComputeBrinsonAttributionExactIdentityAndMissingGuard(t *testing.T) {
	// Hand-worked 3-sector Brinson-Fachler example:
	//   Tech:     w_p=0.50 (split across 2 holdings 0.30 @ 12% + 0.20 @ 8% => r_p=10.4%), w_b=0.30, r_b=8.0%
	//   Finance:  w_p=0.30, r_p=2.0%,  w_b=0.40, r_b=4.0%
	//   Consumer: w_p=0.20, r_p=10.0%, w_b=0.30, r_b=6.0%
	//   R_b = 0.30*0.08 + 0.40*0.04 + 0.30*0.06 = 0.024 + 0.016 + 0.018 = 0.058
	//   R_p = 0.50*0.104 + 0.30*0.02 + 0.20*0.10 = 0.052 + 0.006 + 0.020 = 0.078
	//   Excess = 0.078 - 0.058 = 0.020
	//   Allocation:
	//     Tech:     (0.50-0.30)*(0.08-0.058) = +0.0044
	//     Finance:  (0.30-0.40)*(0.04-0.058) = +0.0018
	//     Consumer: (0.20-0.30)*(0.06-0.058) = -0.0002
	//     Sum A = +0.0060
	//   Selection:
	//     Tech:     0.30*(0.104-0.08) = +0.0072
	//     Finance:  0.40*(0.02-0.04)  = -0.0080
	//     Consumer: 0.30*(0.10-0.06)  = +0.0120
	//     Sum S = +0.0112
	//   Interaction:
	//     Tech:     (0.50-0.30)*(0.104-0.08) = +0.0048
	//     Finance:  (0.30-0.40)*(0.02-0.04)  = +0.0020
	//     Consumer: (0.20-0.30)*(0.10-0.06)  = -0.0040
	//     Sum I = +0.0028
	//   Sum A+S+I = 0.0060 + 0.0112 + 0.0028 = 0.0200 == Excess!
	holdings := []BrinsonHolding{
		{Sector: "Tech", Weight: 0.30, Return: 0.12},
		{Sector: "Tech", Weight: 0.20, Return: 0.08},
		{Sector: "Finance", Weight: 0.30, Return: 0.02},
		{Sector: "Consumer", Weight: 0.20, Return: 0.10},
	}
	benchW := map[string]float64{"Tech": 0.30, "Finance": 0.40, "Consumer": 0.30}
	secRet := map[string]float64{"Tech": 0.08, "Finance": 0.04, "Consumer": 0.06}

	got := ComputeBrinsonAttribution(holdings, benchW, secRet)
	if got == nil {
		t.Fatal("expected non-nil BrinsonAttribution")
	}
	if !nearTol(got.PortfolioReturn, 0.078, 1e-12) || !nearTol(got.BenchmarkReturn, 0.058, 1e-12) || !nearTol(got.ExcessReturn, 0.020, 1e-12) {
		t.Fatalf("returns mismatch: %+v", got)
	}
	if !nearTol(got.Allocation, 0.0060, 1e-12) {
		t.Fatalf("Allocation = %.6f, want 0.0060", got.Allocation)
	}
	if !nearTol(got.Selection, 0.0112, 1e-12) {
		t.Fatalf("Selection = %.6f, want 0.0112", got.Selection)
	}
	if !nearTol(got.Interaction, 0.0028, 1e-12) {
		t.Fatalf("Interaction = %.6f, want 0.0028", got.Interaction)
	}
	if math.Abs(got.Residual) > 1e-12 {
		t.Fatalf("exact identity violated: residual = %v", got.Residual)
	}

	// Unheld benchmark sector (w_p = 0) & off-benchmark portfolio sector (w_b = 0) still satisfy exact identity!
	h2 := []BrinsonHolding{
		{Sector: "Tech", Weight: 0.60, Return: 0.10},
		{Sector: "OffBench", Weight: 0.40, Return: 0.15},
	}
	bw2 := map[string]float64{"Tech": 0.50, "Finance": 0.50}
	sr2 := map[string]float64{"Tech": 0.06, "Finance": 0.02}
	got2 := ComputeBrinsonAttribution(h2, bw2, sr2)
	if got2 == nil {
		t.Fatal("expected non-nil BrinsonAttribution with unheld & off-benchmark sectors")
	}
	if math.Abs(got2.Residual) > 1e-12 {
		t.Fatalf("identity violated with unheld/off-bench sectors: residual = %v", got2.Residual)
	}
	for _, s := range got2.Sectors {
		if s.Sector == "Finance" {
			if s.Selection != 0 || s.Interaction != 0 || !nearTol(s.Allocation, -0.50*(0.02-0.04), 1e-12) {
				t.Fatalf("unheld Finance sector should have pure allocation: %+v", s)
			}
		}
	}

	// Strict "没取到 != 0" guards: missing benchmark weights or missing benchmark sector return -> nil
	if ComputeBrinsonAttribution(holdings, nil, secRet) != nil {
		t.Fatal("nil benchmarkWeights must return nil")
	}
	if ComputeBrinsonAttribution(holdings, map[string]float64{}, secRet) != nil {
		t.Fatal("empty benchmarkWeights must return nil")
	}
	if ComputeBrinsonAttribution(nil, benchW, secRet) != nil {
		t.Fatal("empty portfolioHoldings must return nil")
	}
	if ComputeBrinsonAttribution(holdings, benchW, map[string]float64{"Tech": 0.08, "Finance": 0.04}) != nil {
		t.Fatal("missing positive-weight benchmark sector return must return nil (never fabricate 0)")
	}
	if ComputeBrinsonAttribution(holdings, benchW, map[string]float64{"Tech": math.NaN(), "Finance": 0.04, "Consumer": 0.06}) != nil {
		t.Fatal("NaN benchmark sector return must return nil")
	}
}

func TestICHalfLifeRejectsSignFlip(t *testing.T) {
	if got := EstimateICHalfLife([]HorizonIC{{1, 0.05}, {5, -0.03}}); got != nil {
		t.Fatalf("IC 由正转负不是衰减，得到半衰期 %v", *got)
	}
	// 反转因子全程为负，按绝对值衰减：|IC| 5 日减半。
	if got := EstimateICHalfLife([]HorizonIC{{1, -0.08}, {6, -0.04}, {11, -0.02}}); got == nil || !near(*got, 5) {
		t.Fatalf("half life = %v", got)
	}
}
