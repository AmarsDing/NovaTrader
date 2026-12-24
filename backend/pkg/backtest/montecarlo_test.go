package backtest

import (
	"math"
	"testing"
)

func TestMonteCarloStationaryBootstrapQuantilesAndCVaR(t *testing.T) {
	// Empty or non-positive runs -> nil
	if MonteCarlo(100, nil, 100, 5, 1, 0.1) != nil {
		t.Fatal("empty equity must return nil")
	}
	var eq []EquityPoint
	v := 1_000_000.0
	for i := 0; i < 120; i++ {
		r := 0.002 + 0.015*math.Sin(float64(i)*0.6)
		if i%13 == 0 {
			r = -0.032
		}
		v *= 1 + r
		eq = append(eq, EquityPoint{Equity: v})
	}
	if MonteCarlo(1_000_000, eq, 0, 5, 1, 0.1) != nil {
		t.Fatal("runs<=0 must return nil")
	}

	a := MonteCarlo(1_000_000, eq, 1000, 5, 42, 0.10)
	b := MonteCarlo(1_000_000, eq, 1000, 5, 42, 0.10)
	if a == nil || b == nil {
		t.Fatal("expected non-nil MonteCarloResult")
	}
	if *a != *b {
		t.Fatalf("same seed must produce identical result:\n a=%+v\n b=%+v", a, b)
	}
	if a.Method != "stationary_circular" {
		t.Fatalf("method = %q, want stationary_circular", a.Method)
	}
	// Monotonicity across all return quantiles
	if !(a.ReturnP2_5 <= a.ReturnP5 && a.ReturnP5 <= a.ReturnP50 && a.ReturnP50 <= a.ReturnP95 && a.ReturnP95 <= a.ReturnP97_5) {
		t.Fatalf("return quantiles not monotonic: %+v", a)
	}
	// Monotonicity across all drawdown quantiles
	if !(a.DrawdownP2_5 <= a.DrawdownP5 && a.DrawdownP5 <= a.DrawdownP50 &&
		a.DrawdownP50 <= a.DrawdownP95 && a.DrawdownP95 <= a.DrawdownP97_5 && a.DrawdownP97_5 <= a.DrawdownP99) {
		t.Fatalf("drawdown quantiles not monotonic: %+v", a)
	}
	// Coherent tail risk: CVaR95 (upper 5% tail mean of drawdown) >= P95 drawdown
	if a.DrawdownCVaR95 < a.DrawdownP95-1e-12 {
		t.Fatalf("DrawdownCVaR95 (%.6f) must be >= DrawdownP95 (%.6f)", a.DrawdownCVaR95, a.DrawdownP95)
	}
	if a.DrawdownP99 <= 0 || a.DrawdownCVaR95 <= 0 {
		t.Fatalf("expected positive tail drawdowns on volatile series: %+v", a)
	}
	if a.LossProb < 0 || a.LossProb > 1 || a.DDBreach < 0 || a.DDBreach > 1 {
		t.Fatalf("probabilities out of [0,1]: %+v", a)
	}
}

func TestInterpQuantileAndUpperTailMean(t *testing.T) {
	xs := []float64{1, 2, 3, 4}
	if got := interpQuantile(xs, 0.25); math.Abs(got-1.75) > 1e-12 {
		t.Fatalf("q(0.25) = %v, want 1.75", got)
	}
	if got := interpQuantile(xs, 0.50); math.Abs(got-2.5) > 1e-12 {
		t.Fatalf("q(0.50) = %v, want 2.5", got)
	}
	if got := interpQuantile(xs, 0.75); math.Abs(got-3.25) > 1e-12 {
		t.Fatalf("q(0.75) = %v, want 3.25", got)
	}
	// Upper 25% of [1,2,3,4] -> aN=1 -> exact top element 4.0
	if got := upperTailMean(xs, 0.25); math.Abs(got-4.0) > 1e-12 {
		t.Fatalf("upperTailMean(0.25) = %v, want 4.0", got)
	}
	// Upper 50% of [1,2,3,4] -> aN=2 -> (4+3)/2 = 3.5
	if got := upperTailMean(xs, 0.50); math.Abs(got-3.5) > 1e-12 {
		t.Fatalf("upperTailMean(0.50) = %v, want 3.5", got)
	}
	// Fractional aN = 0.375 * 4 = 1.5 -> (1*4 + 0.5*3) / 1.5 = 5.5 / 1.5
	if got := upperTailMean(xs, 0.375); math.Abs(got-5.5/1.5) > 1e-12 {
		t.Fatalf("upperTailMean(0.375) = %v, want %v", got, 5.5/1.5)
	}
}
