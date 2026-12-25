package impact

import (
	"fmt"
	"math"
	"math/rand"
	"testing"
)

func overnightRows(n int, beta float64, seed int64) []OvernightRow {
	rng := rand.New(rand.NewSource(seed))
	rows := make([]OvernightRow, n)
	for i := range rows {
		spx := 0.011 * rng.NormFloat64()
		ixic := 1.2*spx + 0.004*rng.NormFloat64()
		rows[i] = OvernightRow{Date: fmt.Sprintf("%05d", i), X: []float64{spx, ixic}, Y: beta*spx + 0.004*rng.NormFloat64()}
	}
	return rows
}

func TestOvernightNeedsSamples(t *testing.T) {
	m := FitOvernight(overnightRows(OvernightMinDays-1, 0.3, 1), []string{"SPX", "IXIC"})
	if m.Grade != GradeD || m.N != OvernightMinDays-1 {
		t.Fatalf("model = %+v", m)
	}
	if _, ok := m.Predict([]float64{-0.02, -0.02}); ok {
		t.Fatal("too few samples must not yield a magnitude")
	}
}

func TestOvernightRecoversEffectAndCoverage(t *testing.T) {
	rows := overnightRows(900, 0.30, 7)
	m := FitOvernight(rows[:600], []string{"SPX", "IXIC"})
	if m.Grade != GradeA || m.R2OOS < 0.2 {
		t.Fatalf("grade=%s r2=%.2f", m.Grade, m.R2OOS)
	}
	est, ok := m.Predict([]float64{-0.02, -0.024})
	if !ok || math.Abs(est.MeanBP+60) > 12 || est.PredHi80 >= 0 {
		t.Fatalf("prediction = %+v, want about -60 bp", est)
	}
	covered := 0
	for _, r := range rows[600:] {
		e, _ := m.Predict(r.X)
		if y := r.Y * 1e4; y >= e.PredLo80 && y <= e.PredHi80 {
			covered++
		}
	}
	if c := float64(covered) / 300; c < 0.73 || c > 0.87 {
		t.Fatalf("80%% interval covers %.0f%% out of sample", c*100)
	}
}

func TestOvernightNoEffectIsNotGradedA(t *testing.T) {
	bad := 0
	for s := int64(0); s < 40; s++ {
		if m := FitOvernight(overnightRows(400, 0, s), []string{"SPX", "IXIC"}); m.Grade == GradeA {
			bad++
		}
	}
	if bad > 1 {
		t.Fatalf("%d of 40 pure-noise samples were graded A", bad)
	}
}

func TestOvernightMissingInputIsNotZero(t *testing.T) {
	m := FitOvernight(overnightRows(400, 0.3, 3), []string{"SPX", "IXIC"})
	if _, ok := m.Predict([]float64{math.NaN(), 0.01}); ok {
		t.Fatal("a missing close must not be treated as unchanged")
	}
}
