package calib

import (
	"math"
	"math/rand"
	"strings"
	"testing"
	"time"
)

func dayStr(i int) string {
	return time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC).AddDate(0, 0, i).Format("2006-01-02")
}

// gen 造 days 天、每天 per 只的样本，胜率由 truth(score) 决定；shock 是同日共同冲击的强度。
func gen(seed int64, days, per int, shock float64, truth func(float64) float64) []Sample {
	r := rand.New(rand.NewSource(seed))
	var out []Sample
	for d := 0; d < days; d++ {
		z := r.NormFloat64() * shock
		for k := 0; k < per; k++ {
			sc := 30 + r.Float64()*60
			p := math.Min(0.98, math.Max(0.02, truth(sc)+z))
			w := r.Float64() < p
			ret := -0.02
			if w {
				ret = 0.03
			}
			out = append(out, Sample{Score: sc, Win: w, Ret: ret, Day: dayStr(d)})
		}
	}
	return out
}

func TestIsotonicPAV(t *testing.T) {
	// 经典违序：0,1,0,1 → 台阶 0 | 1/2 | 1（平滑后）
	s := []Sample{{Score: 10}, {Score: 20, Win: true}, {Score: 30}, {Score: 40, Win: true}}
	m := FitIsotonic(s)
	if len(m.Knots) != 3 || m.Knots[1].Lo != 20 || m.Knots[1].Hi != 30 || m.Knots[1].P != 0.5 {
		t.Fatalf("knots = %+v", m.Knots)
	}
	prev := -1.0
	for x := 0.0; x <= 100; x++ {
		p := m.Prob(x)
		if p < prev || p <= 0 || p >= 1 {
			t.Fatalf("Prob(%v)=%v 应单调且不出 0/1", x, p)
		}
		prev = p
	}
	// 同分合并：顺序不影响结果
	a := FitIsotonic([]Sample{{Score: 50, Win: true}, {Score: 50}, {Score: 50}})
	b := FitIsotonic([]Sample{{Score: 50}, {Score: 50}, {Score: 50, Win: true}})
	if len(a.Knots) != 1 || a.Knots[0] != b.Knots[0] {
		t.Fatalf("同分应合并: %+v %+v", a, b)
	}
}

func TestPlattRecoversLogit(t *testing.T) {
	truth := func(x float64) float64 { return 1 / (1 + math.Exp(-(4*x/100 - 2.4))) }
	m := FitPlatt(gen(1, 400, 25, 0, truth))
	if math.Abs(m.A+4) > 0.4 || math.Abs(m.B-2.4) > 0.3 {
		t.Fatalf("A=%.3f B=%.3f，应接近 -4 / 2.4", m.A, m.B)
	}
	for _, x := range []float64{35, 60, 85} {
		if math.Abs(m.Prob(x)-truth(x)) > 0.03 {
			t.Fatalf("Prob(%v)=%.3f truth=%.3f", x, m.Prob(x), truth(x))
		}
	}
}

func TestEvaluateRefusesWithoutEvidence(t *testing.T) {
	p := DefaultParams()
	good := func(x float64) float64 { return 0.1 + 0.8*(x-30)/60 }

	r := Evaluate(gen(2, 20, 5, 0, good), p)
	if r.Status != StatusInsufficient || !strings.Contains(r.Reason, "100/200") {
		t.Fatalf("样本不足: %+v", r)
	}
	// 样本多但只有几天：同日股票同涨同跌，不算够
	if r = Evaluate(gen(3, 10, 100, 0, good), p); r.Status != StatusInsufficient {
		t.Fatalf("交易日不足: %+v", r)
	}
	if _, ok := r.Estimate(80); ok {
		t.Fatal("样本不足时不能给概率")
	}
	// 分数是噪声
	if r = Evaluate(gen(4, 120, 10, 0.1, func(float64) float64 { return 0.45 }), p); r.Status != StatusNoSkill {
		t.Fatalf("噪声分数应判无区分度: %+v", r)
	}
	if _, ok := r.Estimate(80); ok {
		t.Fatal("无区分度时不能给概率")
	}
	// 分数是反的
	if r = Evaluate(gen(5, 120, 10, 0, func(x float64) float64 { return 0.9 - 0.8*(x-30)/60 }), p); r.Status != StatusNoSkill {
		t.Fatalf("反向分数: %+v", r)
	}
}

// 噪声分数被误判成「有区分度」的比例应在名义水平附近。
func TestNoSkillFalsePositiveRate(t *testing.T) {
	p := DefaultParams()
	p.Bootstrap = 300
	fp := 0
	const runs = 100
	for i := int64(0); i < runs; i++ {
		if Evaluate(gen(1000+i, 80, 8, 0.15, func(float64) float64 { return 0.45 }), p).Status == StatusOK {
			fp++
		}
	}
	t.Logf("误报 %d/%d", fp, runs)
	if fp > 10 {
		t.Fatalf("误报率过高: %d/%d", fp, runs)
	}
}

func TestEvaluateCalibratedAndHonest(t *testing.T) {
	truth := func(x float64) float64 { return 0.2 + 0.5*(x-30)/60 }
	s := gen(6, 250, 12, 0.05, truth)
	r := Evaluate(s, DefaultParams())
	if r.Status != StatusOK || r.Skill <= 0 || r.SkillLow <= 0 || r.ECE > 0.08 || r.TestN == 0 || len(r.Bins) < 5 {
		t.Fatalf("report = %+v", r)
	}
	for _, x := range []float64{40, 60, 80} {
		e, ok := r.Estimate(x)
		if !ok || math.Abs(e.Prob-truth(x)) > 0.06 || e.Low > truth(x) || e.High < truth(x) || e.N == 0 {
			t.Fatalf("Estimate(%v) = %+v ok=%v truth=%.3f", x, e, ok, truth(x))
		}
	}
	for _, x := range []float64{5, 99, math.NaN()} {
		if _, ok := r.Estimate(x); ok {
			t.Fatalf("分数 %v 没见过，不能给概率", x)
		}
	}
	if again := Evaluate(s, DefaultParams()); again.SkillLow != r.SkillLow || again.Brier != r.Brier {
		t.Fatal("同样的样本结论应一致")
	}
}

// 检验区间的结果不能影响训练：把样本外标签全部翻转，拟合方法与切分不变，指标必须变差。
func TestTestPeriodIsOutOfSample(t *testing.T) {
	truth := func(x float64) float64 { return 0.1 + 0.8*(x-30)/60 }
	s := gen(7, 150, 10, 0, truth)
	r := Evaluate(s, DefaultParams())
	for i := range s {
		if s[i].Day >= r.TestFrom {
			s[i].Win = !s[i].Win
		}
	}
	bad := Evaluate(s, DefaultParams())
	if bad.TestFrom != r.TestFrom || bad.Status != StatusNoSkill || bad.Brier <= bad.BrierBase {
		t.Fatalf("样本外规律反转后应判无区分度: %+v", bad)
	}
}

func TestDesignEffectWidensInterval(t *testing.T) {
	flat := func(float64) float64 { return 0.5 }
	m := Model{Method: MethodPlatt}
	a := designEffect(gen(8, 100, 20, 0, flat), m)
	b := designEffect(gen(8, 100, 20, 0.3, flat), m)
	if a > 1.6 || b < 4 {
		t.Fatalf("独立样本 deff=%.2f，同日共振 deff=%.2f", a, b)
	}
	lo1, hi1 := Wilson(0.5, 400)
	lo2, hi2 := Wilson(0.5, 400/b)
	if hi2-lo2 <= hi1-lo1 {
		t.Fatal("有效样本变少，区间应变宽")
	}
}
