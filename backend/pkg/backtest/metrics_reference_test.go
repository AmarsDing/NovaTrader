package backtest

import (
	"math"
	"testing"
)

// 期望值由 testdata/metrics_reference.py 独立算出（numpy，不参照本包实现）。
func refReturns(c, n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = 0.0003*float64(c+1) + 0.012*math.Sin(float64(i+1)*(1.7+0.31*float64(c)))*(float64((i*37+c*5)%11)/7)
		if (i+3*c)%53 == 7 {
			out[i] -= 0.035
		}
	}
	return out
}

func refEquity(rets []float64) []EquityPoint {
	eq, v, d := make([]EquityPoint, len(rets)), 1e6, day("2025-01-02")
	for i, r := range rets {
		v *= 1 + r
		eq[i] = EquityPoint{Day: d.AddDate(0, 0, i), Equity: v}
	}
	return eq
}

func TestMetricsMatchIndependentReference(t *testing.T) {
	r := refReturns(0, 260)
	eq := refEquity(r)
	m := Compute(1e6, 0.02, eq, nil, nil)
	dsr := func(trials int, std float64) float64 {
		return *ComputeDSR(DSRInput{Returns: dailyReturns(1e6, eq), RiskFree: 0.02, Trials: trials, TrialSRStd: std}).DSR
	}
	for _, c := range []struct {
		name      string
		got, want float64
	}{
		{"total", m.TotalReturn, 0.101681816469809},
		{"annual", m.AnnualReturn, 0.09840409920783477},
		{"sharpe", m.Sharpe, 0.6178223371990883},
		{"sortino", *m.Sortino, 0.8378993039321875},
		{"max drawdown", m.MaxDrawdown, 0.08632778780099787},
		{"cvar5", *m.CVaR5, -0.020245176746971343},
		{"psr", *m.DSR, 0.7307335977109184},
		{"dsr 200 trials", dsr(200, 0), 0.01784034296751108},
		{"dsr 200 trials, std 0.5", dsr(200, 0.5), 0.2231833279525438},
	} {
		if math.Abs(c.got-c.want) > 1e-7 {
			t.Errorf("%s = %.12f, want %.12f", c.name, c.got, c.want)
		}
	}
}

func TestPBOMatchesIndependentReference(t *testing.T) {
	var pts []Point
	for c := 0; c < 12; c++ {
		eq := refEquity(refReturns(c, 120))
		pts = append(pts, Point{Valid: true, Segments: segmentSharpe(eq, 1e6, 8, 0), SegMoments: segmentMoments(eq, 1e6, 8, 0)})
	}
	got, err := PointsPBO(pts)
	if err != nil || !near(got.PBO, 9.0/70) || got.Splits != 70 || got.Candidates != 12 {
		t.Fatalf("pbo = %+v err=%v, want 9/70", got, err)
	}
	for i := range pts {
		pts[i].SegMoments = nil // 旧报告
	}
	if got, err = PointsPBO(pts); err != nil || !near(got.PBO, 3.0/70) {
		t.Fatalf("legacy pbo = %+v err=%v, want 3/70", got, err)
	}
}

// 低频策略常有整段空仓。该候选参与了选优，就必须留在 PBO 的候选池里。
func TestPBOKeepsCandidatesWithIdleSegments(t *testing.T) {
	var pts []Point
	for c := 0; c < 4; c++ {
		r := refReturns(c, 120)
		for i := 0; i < 15; i++ {
			r[i] = 0
		}
		eq := refEquity(r)
		pts = append(pts, Point{Valid: true, Segments: finiteOrNil(segmentSharpe(eq, 1e6, 8, 0)), SegMoments: segmentMoments(eq, 1e6, 8, 0)})
	}
	if pts[0].Segments != nil {
		t.Fatal("夹具应触发旧口径的整行剔除")
	}
	if got, err := PointsPBO(pts); err != nil || got.Candidates != 4 {
		t.Fatalf("pbo = %+v err=%v", got, err)
	}
}
