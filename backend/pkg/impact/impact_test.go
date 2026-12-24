package impact

import (
	"fmt"
	"math"
	"math/rand"
	"testing"
	"time"
)

var sh = time.FixedZone("CST", 8*3600)

// tradingDays 生成连续的工作日。
func tradingDays(n int) []time.Time {
	out := make([]time.Time, 0, n)
	d := time.Date(2020, 1, 6, 0, 0, 0, 0, sh)
	for len(out) < n {
		if wd := d.Weekday(); wd != time.Saturday && wd != time.Sunday {
			out = append(out, d)
		}
		d = d.AddDate(0, 0, 1)
	}
	return out
}

type sim struct {
	market []MarketDay
	rng    *rand.Rand
}

func newSim(seed int64, days int) *sim {
	s := &sim{rng: rand.New(rand.NewSource(seed))}
	for _, d := range tradingDays(days) {
		s.market = append(s.market, MarketDay{Date: d, Return: 0.01 * s.rng.NormFloat64()})
	}
	return s
}

// noise 是厚尾（t4）特质波动，标准差为 sd。
func (s *sim) noise(sd float64) float64 {
	z := s.rng.NormFloat64()
	c := 0.0
	for i := 0; i < 4; i++ {
		x := s.rng.NormFloat64()
		c += x * x
	}
	return sd * z / math.Sqrt(c/4) / math.Sqrt2
}

// bars 生成 beta 已知、从 day0 起逐日注入 effect 的行情。
func (s *sim) bars(beta, sd float64, day0 int, effect func(k int) float64) []Bar {
	out := make([]Bar, 0, len(s.market))
	px := 10.0
	for i, m := range s.market {
		r := beta*m.Return + s.noise(sd)
		if i >= day0 {
			r += effect(i - day0)
		}
		c := px * (1 + r)
		out = append(out, Bar{Date: m.Date, Open: px, High: math.Max(px, c), Low: math.Min(px, c), Close: c, PreClose: px, Volume: 1e6})
		px = c
	}
	return out
}

func at(d time.Time, h, m int) time.Time {
	return time.Date(d.Year(), d.Month(), d.Day(), h, m, 0, 0, sh)
}

func near(t *testing.T, name string, got, want, tol float64) {
	t.Helper()
	if math.IsNaN(got) || math.Abs(got-want) > tol {
		t.Errorf("%s = %.6f, want %.6f ± %.6f", name, got, want, tol)
	}
}

func TestDistributions(t *testing.T) {
	near(t, "t(0.975, 5)", tQuantile(0.975, 5), 2.570582, 1e-5)
	near(t, "t(0.9, 10)", tQuantile(0.9, 10), 1.372184, 1e-5)
	near(t, "t(0.975, 1)", tQuantile(0.975, 1), 12.7062, 1e-3)
	near(t, "z(0.9)", tQuantile(0.9, 1e6), 1.281552, 1e-5)
	near(t, "tCDF(0)", tCDF(0, 7), 0.5, 1e-12)
}

func TestStudyMarketModel(t *testing.T) {
	s := newSim(1, 320)
	const day0 = 290
	bars := s.bars(1.4, 0.002, day0, func(k int) float64 {
		if k < 3 {
			return 0.02
		}
		return 0
	})
	r := Study(EventInput{AvailableAt: at(s.market[day0].Date, 8, 0), Side: 1}, bars, s.market, DefaultStudyConfig())
	if r.Status != StatusOK || r.Degraded || !r.Day0.Equal(s.market[day0].Date) {
		t.Fatalf("%+v", r)
	}
	near(t, "beta", r.Beta, 1.4, 0.05)
	w1, _ := r.Window(1)
	w5, _ := r.Window(5)
	near(t, "CAR1", *w1.Event, 0.02, 0.01)
	near(t, "CAR5", *w5.Event, 0.06, 0.02)
	near(t, "tradable5", *w5.Tradable, *w5.Event-0.002, 0.007) // 连乘与逐日相加的差别
	// T+1：当天买入不能当天卖，1 日窗口顺延到次日收盘。
	near(t, "tradable1", *w1.Tradable, 0.04-0.002, 0.012)

	// 收盘后公布：第一个能反应的是下一交易日。
	r = Study(EventInput{AvailableAt: at(s.market[day0-1].Date, 19, 42), Side: 1}, bars, s.market, DefaultStudyConfig())
	if !r.Day0.Equal(s.market[day0].Date) {
		t.Errorf("after-close event reacts on %v", r.Day0)
	}
	// 窗口没走完就是空，不是 0。
	late := Study(EventInput{AvailableAt: at(s.market[317].Date, 8, 0), Side: 1}, bars, s.market, DefaultStudyConfig())
	if w, _ := late.Window(5); w.Event != nil || w.EventStatus != StatusNotMature {
		t.Errorf("immature window = %+v", w)
	}
	// 上市不久：估计窗不够，退回减大盘并标降级。
	young := Study(EventInput{AvailableAt: at(s.market[day0].Date, 8, 0)}, bars[240:], s.market, DefaultStudyConfig())
	if !young.Degraded || young.Beta != 1 || young.Benchmark != BenchmarkFallback {
		t.Errorf("young stock: %+v", young)
	}
}

func TestStudySuspensionAndLimits(t *testing.T) {
	s := newSim(2, 320)
	const day0 = 290
	calm := func(int) float64 { return 0 }
	cfg := DefaultStudyConfig()
	ev := EventInput{AvailableAt: at(s.market[day0].Date, 8, 0), Side: 1}

	// 停牌 3 天，期间大盘跌 6%，复牌当天个股平盘：超额应约为 +6%×beta，而不是 0。
	for i := 0; i < 3; i++ {
		s.market[day0+i].Return = -0.02
	}
	s.market[day0+3].Return = 0
	bars := s.bars(1, 0.0005, day0, calm)
	px := bars[day0-1].Close
	bars[day0+3].PreClose, bars[day0+3].Open, bars[day0+3].Close = px, px, px
	halted := append(append([]Bar(nil), bars[:day0]...), bars[day0+3:]...)
	r := Study(ev, halted, s.market, cfg)
	if w, _ := r.Window(3); w.Event != nil || w.EventStatus != StatusSuspended {
		t.Errorf("still halted at T+3 must be nil: %+v", w)
	}
	w5, _ := r.Window(5)
	near(t, "CAR5 after halt", *w5.Event, 0.06, 0.01)
	if !r.EntryDate.Equal(s.market[day0+3].Date) {
		t.Errorf("entry = %v", r.EntryDate)
	}

	// 连续一字涨停：解释口径有收益，可成交口径没有。
	s = newSim(3, 320)
	bars = s.bars(1, 0.0005, day0, calm)
	px = bars[day0-1].Close
	for i := day0; i < day0+6; i++ {
		up := px * 1.1
		bars[i] = Bar{Date: s.market[i].Date, Open: up, High: up, Low: up, Close: up, PreClose: px, Volume: 100, LimitUp: up}
		px = up
	}
	r = Study(ev, bars[:day0+6], s.market[:day0+6], cfg)
	w5, _ = r.Window(5)
	if w5.Event == nil || *w5.Event < 0.45 {
		t.Errorf("explain CAR = %v", w5.Event)
	}
	if w5.Tradable != nil || w5.TradableStatus != StatusLimitUp {
		t.Errorf("sealed limit-up is not tradable: %+v", w5)
	}

	// 持有者避险：第一天跌停封死卖不出，第二天才能走，之后又跌 3%。
	s = newSim(4, 320)
	bars = s.bars(1, 0.0005, day0, func(k int) float64 {
		if k == 2 {
			return -0.03
		}
		return 0
	})
	pre := bars[day0-1].Close
	dn := pre * 0.9
	bars[day0] = Bar{Date: s.market[day0].Date, Open: dn, High: dn, Low: dn, Close: dn, PreClose: pre, Volume: 100, LimitDown: dn}
	r = Study(EventInput{AvailableAt: ev.AvailableAt, Side: -1}, bars, s.market, cfg)
	if !r.EntryDate.Equal(s.market[day0+1].Date) {
		t.Errorf("first sellable day = %v", r.EntryDate)
	}
	w5, _ = r.Window(5)
	near(t, "avoidable loss", *w5.Tradable, -0.03, 0.01)

	if got := Study(ev, nil, s.market, cfg); got.Status != StatusNoBars || len(got.Windows) != 0 {
		t.Errorf("no bars = %+v", got)
	}
}

type group struct {
	path   []string
	theta  float64
	dates  int
	perDay int
}

// drawObs 按已知系数造样本：同日事件共享一个冲击，相关系数约 0.1。
func drawObs(rng *rand.Rand, groups []group, sd float64) []Obs {
	var out []Obs
	for gi, g := range groups {
		for d := 0; d < g.dates; d++ {
			common := rng.NormFloat64()
			for k := 0; k < g.perDay; k++ {
				s := 1.0
				if rng.Float64() < 0.5 {
					s = -1
				}
				e := sd * (math.Sqrt(0.1)*common + math.Sqrt(0.9)*rng.NormFloat64())
				out = append(out, Obs{EventID: fmt.Sprintf("%d-%d-%d", gi, d, k), Date: fmt.Sprintf("d%d", d), Path: g.path, Surprise: s, Return: g.theta*s + e, Sigma: sd})
			}
		}
	}
	return out
}

func TestTreeRecoversKnownCoefficients(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	groups := []group{
		{[]string{"CORP", "earnings"}, 0.030, 150, 2},
		{[]string{"CORP", "buyback"}, 0.010, 150, 2},
		{[]string{"CORP", "contract"}, 0.000, 150, 2},
		{[]string{"CORP", "rare"}, 0.012, 3, 1},
	}
	tr := EstimateTree(drawObs(rng, groups, 0.05), DefaultTreeConfig(5))
	for _, g := range groups[:3] {
		c, borrowed, ok := tr.Lookup(g.path)
		if !ok || borrowed {
			t.Fatalf("%v: %+v", g.path, c)
		}
		near(t, g.path[1], c.Post, g.theta, 0.008)
		if c.NEff > float64(c.Dates) || c.Dates != 150 || c.N != 300 {
			t.Errorf("%v: n=%d dates=%d neff=%.1f", g.path, c.N, c.Dates, c.NEff)
		}
	}
	if c, _, _ := tr.Lookup(groups[0].path); c.Grade != GradeA || !c.Discovered {
		t.Errorf("strong effect not discovered: %+v", c)
	}
	if c, _, _ := tr.Lookup(groups[2].path); c.Discovered {
		t.Errorf("zero effect reported: %+v", c)
	}
	// 3 个样本的类：借上级，等级封顶 C，区间比上级宽。
	rare, borrowed, ok := tr.Lookup(groups[3].path)
	parent, _, _ := tr.Lookup([]string{"CORP"})
	if !ok || !borrowed || rare.Grade != GradeC || rare.PostSE <= parent.PostSE {
		t.Errorf("rare: %+v borrowed=%v", rare, borrowed)
	}
	// 完全没样本的大类：没有幅度。
	if c, _, ok := tr.Lookup([]string{"GEO", "war"}); ok || c.Grade != GradeD {
		t.Errorf("unknown class must have no magnitude: %+v", c)
	}
	var none *Tree
	if _, _, ok := none.Lookup([]string{"CORP"}); ok {
		t.Error("nil tree must be usable and empty")
	}
}

// 收缩应同时做到：平均误差比原始均值小；80% 区间覆盖约 80%。
func TestShrinkageErrorAndCoverage(t *testing.T) {
	rng := rand.New(rand.NewSource(12))
	const sd, tau, reps = 0.06, 0.01, 150
	var rawErr, postErr, covered, total float64
	for r := 0; r < reps; r++ {
		mean := 0.008 * rng.NormFloat64()
		var gs []group
		for g := 0; g < 12; g++ {
			gs = append(gs, group{[]string{"CORP", fmt.Sprintf("g%d", g)}, mean + tau*rng.NormFloat64(), 12 + rng.Intn(60), 1 + rng.Intn(3)})
		}
		tr := EstimateTree(drawObs(rng, gs, sd), DefaultTreeConfig(5))
		for _, g := range gs {
			c := tr.nodes[pathKey(g.path)].coef
			rawErr += (c.Raw - g.theta) * (c.Raw - g.theta)
			postErr += (c.Post - g.theta) * (c.Post - g.theta)
			if lo, hi := c.Interval(0.8); lo <= g.theta && g.theta <= hi {
				covered++
			}
			total++
		}
	}
	t.Logf("RMSE raw %.4f post %.4f coverage %.3f", math.Sqrt(rawErr/total), math.Sqrt(postErr/total), covered/total)
	if postErr >= 0.7*rawErr {
		t.Errorf("shrinkage did not help: %.4f vs %.4f", math.Sqrt(postErr/total), math.Sqrt(rawErr/total))
	}
	near(t, "coverage", covered/total, 0.80, 0.05)
}

func TestNoEffectRarelyReported(t *testing.T) {
	rng := rand.New(rand.NewSource(13))
	const reps = 200
	any, actions := 0, 0
	for r := 0; r < reps; r++ {
		var gs []group
		for g := 0; g < 10; g++ {
			gs = append(gs, group{[]string{"CORP", fmt.Sprintf("g%d", g)}, 0, 70, 3})
		}
		tr := EstimateTree(drawObs(rng, gs, 0.05), DefaultTreeConfig(5))
		hit := false
		for _, c := range tr.Nodes() {
			hit = hit || c.Discovered
		}
		if hit {
			any++
		}
		dir := int8(1)
		q := 1.0
		a := Assess(AssessInput{EventID: "e", Path: gs[0].path, Direction: &dir, Quality: q, Official: true, Novelty: 1, Act: tr, CostBP: 20, Tradable: true, Holding: true, DailyVol: 0.022})
		if a.Decision.Action != ActionNotify {
			actions++
		}
	}
	t.Logf("any discovery in %d/%d, actions %d/%d", any, reps, actions, reps)
	if float64(any)/reps > 0.13 {
		t.Errorf("false discoveries in %d of %d runs", any, reps)
	}
	if float64(actions)/reps > 0.10 {
		t.Errorf("acted on nothing in %d of %d runs", actions, reps)
	}
}

func decayDays(rng *rand.Rand, a, h, se float64, n int) []DayEffect {
	out := make([]DayEffect, n)
	for i := range out {
		out[i] = DayEffect{Day: i + 1, Mean: a*share(i+1, h) + se*rng.NormFloat64(), SE: se}
	}
	return out
}

func TestFitDecay(t *testing.T) {
	rng := rand.New(rand.NewSource(14))
	var est []float64
	covered := 0
	const reps = 200
	for r := 0; r < reps; r++ {
		f := FitDecay(decayDays(rng, 0.05, 3, 0.0015, 20), 50)
		if f.HalfLife == nil {
			t.Fatalf("clear signal rejected: %+v", f)
		}
		est = append(est, *f.HalfLife)
		if *f.Lo <= 3 && 3 <= *f.Hi {
			covered++
		}
	}
	near(t, "median half-life", Median(est), 3, 0.25)
	near(t, "half-life coverage", float64(covered)/reps, 0.80, 0.08)

	// 没有影响就没有半衰期。
	reported := 0
	for r := 0; r < reps; r++ {
		if f := FitDecay(decayDays(rng, 0, 3, 0.0015, 20), 50); f.HalfLife != nil {
			reported++
		}
	}
	if reported > reps/8 {
		t.Errorf("half-life invented for a null effect %d/%d", reported, reps)
	}
	// 先冲高后回吐。
	pts := make([]DayEffect, 20)
	for i := range pts {
		pts[i] = DayEffect{Day: i + 1, Mean: 0.08*share(i+1, 1) - 0.06*share(i+1, 6) + 0.0004*rng.NormFloat64(), SE: 0.0005}
	}
	if f := FitDecay(pts, 100); !f.Reversal || f.B <= 0 {
		t.Errorf("reversal missed: %+v", f)
	}
	if f := FitDecay(pts, 100); f.RemainingShare(0, 20) != 1 || f.RemainingShare(3, 20) >= 0 {
		t.Errorf("remaining before = %.2f, after the spike = %.2f", f.RemainingShare(0, 20), f.RemainingShare(3, 20))
	}
	if f := FitDecay(pts, 30); f.Reversal {
		t.Error("reversal term must stay off with few dates")
	}
	near(t, "remaining at one half-life", RemainingShare(3, 3, 1e6), 0.5, 1e-9)
	if RemainingShare(0, 3, 10) != 1 || RemainingShare(10, 3, 10) != 0 {
		t.Error("remaining share must go from 1 to 0")
	}
}

func TestNoveltyAndCombine(t *testing.T) {
	t0 := time.Date(2026, 12, 21, 9, 0, 0, 0, sh)
	items := []Story{
		{ID: "a", Type: "rrr", Subject: "cn_rrr", Title: "央行宣布降准0.5个百分点", At: t0, Quality: 0.65, Direction: 1},
		{ID: "b", Type: "rrr", Subject: "cn_rrr", Title: "重磅！央行宣布降准50个基点", At: t0.Add(time.Hour), Quality: 0.65, Direction: 1},
		{ID: "c", Type: "rrr", Subject: "cn_rrr", Title: "中国人民银行宣布降准0.5个百分点", At: t0.Add(2 * time.Hour), Quality: 1, Direction: 1},
		{ID: "d", Type: "buyback", Subject: "600000.SH", Title: "关于回购公司股份的公告", At: t0, Quality: 1, Direction: 1},
		{ID: "e", Type: "buyback", Subject: "600001.SH", Title: "关于回购公司股份的公告", At: t0.Add(time.Hour), Quality: 1, Direction: 1},
	}
	nv := Novelty(items, DefaultNoveltyConfig())
	if nv[0].Novelty != 1 || nv[1].Novelty > 0.35 || nv[1].Cluster != nv[0].Cluster || nv[2].Cluster != "c" || !nv[2].Canonical || nv[0].Canonical {
		t.Errorf("reprints: %+v", nv[:3])
	}
	// 从快讯到官方公告：可信度的提升算新信息。
	if nv[2].Novelty < 0.3 {
		t.Errorf("official confirmation novelty = %.2f", nv[2].Novelty)
	}
	// 另一家公司套同一模板，新颖度不受影响。
	if nv[4].Novelty != 1 || nv[4].Cluster != "e" {
		t.Errorf("other company: %+v", nv[4])
	}

	one := Effect{ID: "1", Cluster: "x", Type: "rrr", Subject: "s", Theta: 120, SE: 60, Quality: 0.85, Novelty: 1, Exposure: 1}
	base := Combine([]Effect{one}, 300, 20, nil)
	near(t, "single", base.MeanBP, 102, 1e-9)
	same := make([]Effect, 20)
	for i := range same {
		same[i] = one
		same[i].ID = fmt.Sprint(i)
	}
	if got := Combine(same, 300, 20, nil); got.MeanBP != base.MeanBP || got.SEBP != base.SEBP {
		t.Errorf("20 reprints: %.1f ± %.1f", got.MeanBP, got.SEBP)
	}
	// 20 条相关但不同簇：有上限，且不会因为条数多就更确定。
	for i := range same {
		same[i].Cluster = ""
	}
	got := Combine(same, 300, 20, nil)
	if got.MeanBP > base.MeanBP/0.7*1.001 || got.SEBP < base.SEBP {
		t.Errorf("related events: %.1f ± %.1f", got.MeanBP, got.SEBP)
	}
	// 不相关的两条正常相加，误差按平方和。
	other := one
	other.Cluster, other.Type, other.Subject = "y", "buyback", "z"
	sum := Combine([]Effect{one, other}, 300, 20, nil)
	near(t, "independent mean", sum.MeanBP, 204, 1e-9)
	near(t, "independent se", sum.SEBP, base.SEBP*math.Sqrt2, 1e-9)
	if p := sum.Parts; len(p) != 2 || p[0].Weight != 1 || p[1].Weight != 1 {
		t.Errorf("parts = %+v", p)
	}
	if empty := Combine(nil, 0, 0, nil); empty.MeanBP != 0 || empty.ProbPositive != 0.5 {
		t.Errorf("empty = %+v", empty)
	}
}

func TestAssessWorkedExample(t *testing.T) {
	// S4 §4.8 算例：θ=120bp，来源 0.85，已兑现 60% → 剩约 41bp。
	path := []string{"CORP", "x"}
	tr := &Tree{Config: DefaultTreeConfig(5), nodes: map[string]*node{pathKey(path): {coef: Coef{Path: path, N: 90, Dates: 70, NEff: 70, Post: 0.012, PostSE: 0.0206, Grade: GradeA, EventSD: 0.05}}}}
	dir, done := int8(1), 0.6*0.85*120
	in := AssessInput{EventID: "e", Path: path, Direction: &dir, Quality: 0.85, Novelty: 1, Act: tr, RealizedBP: &done, CostBP: 20, Tradable: true, DailyVol: 0.02}
	a := Assess(in)
	near(t, "remaining", a.Remaining.MeanBP, 40.8, 0.1)
	if a.Decision.Action != ActionNotify || a.Remaining.Lo80 >= 0 || a.Remaining.Hi80 <= 0 {
		t.Errorf("interval crosses 0, must only notify: %+v", a.Decision)
	}
	// 方向不明：没有幅度、没有动作。
	in.Direction = nil
	if a = Assess(in); a.Remaining != nil || a.MagnitudeBP != nil || a.Direction != nil || a.Decision.Action != ActionNotify {
		t.Errorf("unknown direction: %+v", a)
	}
	// 没有样本：先验、无幅度，但机制和影响范围仍要说清楚。
	neg := int8(-1)
	a = Assess(AssessInput{EventID: "e", Path: []string{"CORP", "CORP_COMPLIANCE_RISK", "penalty"}, Scope: "stock", Direction: &neg, Quality: 1, Official: true, Novelty: 1, HardRisk: true})
	if a.Grade != GradeD || a.Remaining != nil || a.MagnitudeBP != nil || a.Note != NoMagnitudeNote || a.Mechanism == "" || a.Affects == "" || a.HalfLifeSource != "prior" {
		t.Errorf("prior only: %+v", a)
	}
	if a.Decision.Action != ActionBlock {
		t.Errorf("confirmed hard risk must block: %+v", a.Decision)
	}
}

func TestDecide(t *testing.T) {
	good := &Estimate{MeanBP: 150, Lo80: 80, Hi80: 220}
	bad := &Estimate{MeanBP: -150, Lo80: -220, Hi80: -80}
	weak := &Estimate{MeanBP: 40, Lo80: -30, Hi80: 110}
	share, half := 0.1, 0.6
	pass := &Calibration{Passed: true}
	boost := DecisionInput{Remaining: good, Grade: GradeA, Dates: 80, CostBP: 20, Quality: 1, Official: true, RealizedShare: &share, Tradable: true, Calibration: pass}
	with := func(f func(*DecisionInput)) DecisionInput { c := boost; f(&c); return c }
	unlock := 0.08
	cases := []struct {
		name string
		in   DecisionInput
		want Action
	}{
		{"全部条件满足", boost, ActionBoost},
		{"未通过校准", with(func(d *DecisionInput) { d.Calibration = nil }), ActionNotify},
		{"日期不够", with(func(d *DecisionInput) { d.Dates = 40 }), ActionNotify},
		{"已兑现过半", with(func(d *DecisionInput) { d.RealizedShare = &half }), ActionNotify},
		{"不知道兑现多少", with(func(d *DecisionInput) { d.RealizedShare = nil }), ActionNotify},
		{"开盘买不进", with(func(d *DecisionInput) { d.Tradable = false }), ActionNotify},
		{"传闻", with(func(d *DecisionInput) { d.Rumor = true }), ActionNotify},
		{"区间跨 0", with(func(d *DecisionInput) { d.Remaining = weak }), ActionNotify},
		{"利好不能解除硬风险", with(func(d *DecisionInput) { d.HardRisk = true }), ActionBlock},
		{"硬风险且持有", with(func(d *DecisionInput) { d.HardRisk, d.Holding = true, true }), ActionReduce},
		{"硬风险未经官方确认", with(func(d *DecisionInput) { d.HardRisk, d.Official = true, false }), ActionNotify},
		{"大比例解禁", with(func(d *DecisionInput) { d.UnlockRatio = &unlock }), ActionBlock},
		{"利空且持有", with(func(d *DecisionInput) { d.Remaining, d.Holding = bad, true }), ActionReduce},
		{"利空未持有", with(func(d *DecisionInput) { d.Remaining = bad }), ActionBlock},
		{"证据 C", with(func(d *DecisionInput) { d.Remaining, d.Grade, d.Holding = bad, GradeC, true }), ActionNotify},
		{"没有幅度", with(func(d *DecisionInput) { d.Remaining = nil }), ActionNotify},
	}
	for _, c := range cases {
		got := Decide(c.in)
		if got.Action != c.want || len(got.Reasons) == 0 || got.Label == "" {
			t.Errorf("%s: %+v, want %s", c.name, got, c.want)
		}
		if got.PositionScale > 1+MaxBoost || got.PositionScale < 0 {
			t.Errorf("%s: scale %.2f", c.name, got.PositionScale)
		}
	}
}

func TestForecastIsFrozen(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, sh)
	f, err := Freeze(Forecast{ID: "f1", EventID: "e", Symbol: "600000.SH", IssuedAt: now, Horizon: 5, DueAt: now.AddDate(0, 0, 7), PointBP: 50, Lo80: -100, Hi80: 200, ProbPositive: 0.6})
	if err != nil || !f.Verify() {
		t.Fatal(err)
	}
	real := 80.0
	if _, err := Settle(f, &real, now.AddDate(0, 0, 3)); err == nil {
		t.Error("settled before due")
	}
	if _, err := Settle(f, nil, now.AddDate(0, 0, 8)); err == nil {
		t.Error("missing return settled as 0")
	}
	g := f
	g.PointBP = 80
	if _, err := Settle(g, &real, now.AddDate(0, 0, 8)); err == nil {
		t.Error("tampered forecast accepted")
	}
	if s, err := Settle(f, &real, now.AddDate(0, 0, 8)); err != nil || s.RealizedBP != 80 {
		t.Error(err)
	}
	if _, err := Freeze(Forecast{ID: "f", EventID: "e", Symbol: "s", IssuedAt: now, Horizon: 5, DueAt: now.AddDate(0, 0, 7), PointBP: 50, Lo80: 60, Hi80: 70}); err == nil {
		t.Error("point outside interval accepted")
	}
}

func settleMany(t *testing.T, rng *rand.Rand, days int, point, width, truth, sd, prob float64) []Settlement {
	t.Helper()
	d0 := time.Date(2025, 1, 1, 9, 0, 0, 0, sh)
	var out []Settlement
	for i := 0; i < days; i++ {
		at := d0.AddDate(0, 0, i)
		f, err := Freeze(Forecast{ID: fmt.Sprint(i), EventID: "e", Symbol: "s", IssuedAt: at, Horizon: 5, DueAt: at.AddDate(0, 0, 7), PointBP: point, Lo80: point - width, Hi80: point + width, ProbPositive: prob})
		if err != nil {
			t.Fatal(err)
		}
		r := truth + sd*rng.NormFloat64()
		s, err := Settle(f, &r, at.AddDate(0, 0, 8))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func TestCalibrateDemotesBadForecasts(t *testing.T) {
	rng := rand.New(rand.NewSource(15))
	ok := Calibrate(settleMany(t, rng, 300, 200, 1.2816*400, 200, 400, 0.69))
	if !ok.Passed || ok.Demote || ok.BrierSkill <= 0 {
		t.Errorf("good forecasts: %s", ok)
	}
	near(t, "coverage", ok.Coverage80, 0.8, 0.05)
	if c := Calibrate(settleMany(t, rng, 300, 200, 150, 200, 400, 0.69)); !c.Demote || c.Passed {
		t.Errorf("narrow intervals: %s", c)
	}
	if c := Calibrate(settleMany(t, rng, 300, 200, 1.2816*400, -200, 400, 0.69)); !c.Demote {
		t.Errorf("wrong direction: %s", c)
	}
	if c := Calibrate(settleMany(t, rng, 12, 200, 500, 200, 400, 0.69)); c.Ready || c.Passed || c.Demote {
		t.Errorf("12 days must not be judged: %s", c)
	}
	if c := Calibrate(nil); c.Ready || c.Passed {
		t.Errorf("empty = %+v", c)
	}
}

// 端到端：造行情 → 事件研究 → 估系数 → 只用历史对新事件发预测 → 到期对账。
func TestEndToEndCoverage(t *testing.T) {
	covered, n := 0.0, 0.0
	for seed := int64(16); seed < 22; seed++ {
		cal := endToEnd(t, seed)
		if cal.Demote {
			t.Errorf("seed %d: %s", seed, cal)
		}
		covered += cal.Coverage80 * float64(cal.N)
		n += float64(cal.N)
	}
	t.Logf("样本外覆盖率 %.3f（n=%.0f）", covered/n, n)
	near(t, "out-of-sample coverage", covered/n, 0.80, 0.04)
}

func endToEnd(t *testing.T, seed int64) Calibration {
	t.Helper()
	const h, truth = 5, 0.03
	cfg := DefaultStudyConfig()
	cfg.Horizons, cfg.RoundTripCost = []int{h}, 0
	type done struct {
		res StudyResult
		dir float64
		vol float64
	}
	s := newSim(seed, 1400)
	var all []done
	for d := 200; d < 1380; d += 4 {
		dir := 1.0
		if s.rng.Float64() < 0.4 {
			dir = -1
		}
		sub := &sim{market: s.market[max(0, d-260) : d+10], rng: s.rng}
		day0 := d - max(0, d-260)
		vol := 0.015 + 0.015*s.rng.Float64()
		bars := sub.bars(0.8+0.6*s.rng.Float64(), vol, day0, func(k int) float64 { return dir * truth * share(k+1, 1.5) })
		r := Study(EventInput{AvailableAt: at(sub.market[day0].Date, 8, 0), Side: int8(dir)}, bars, sub.market, cfg)
		if r.Status != StatusOK {
			t.Fatal(r.Status)
		}
		all = append(all, done{r, dir, r.Sigma})
	}
	split := len(all) / 2
	var obs []Obs
	var results []StudyResult
	var dirs []float64
	for i, e := range all[:split] {
		w, _ := e.res.Window(h)
		obs = append(obs, Obs{EventID: fmt.Sprint(i), Date: e.res.Day0.Format("2006-01-02"), Path: []string{"CORP", "x"}, Surprise: e.dir, Return: *w.Event, Sigma: e.vol * math.Sqrt(h)})
		results, dirs = append(results, e.res), append(dirs, e.dir)
	}
	tr := EstimateTree(obs, DefaultTreeConfig(h))
	c, _, _ := tr.Lookup([]string{"CORP", "x"})
	want := truth * (1 - math.Exp2(-float64(h)/1.5))
	near(t, "theta", c.Post, want, 0.012)
	if len(MeanDaily(results, dirs, 5)) != 5 {
		t.Error("daily curve incomplete")
	}
	var rows []Settlement
	for i, e := range all[split:] {
		dir := int8(e.dir)
		a := Assess(AssessInput{EventID: fmt.Sprint(i), Path: []string{"CORP", "x"}, Direction: &dir, Quality: 1, Official: true, Novelty: 1, Horizon: h, Act: tr, DailyVol: e.vol, CostBP: 20})
		f, err := Freeze(Forecast{ID: fmt.Sprint(i), EventID: fmt.Sprint(i), Symbol: "s", IssuedAt: e.res.Day0, Horizon: h, DueAt: e.res.Day0.AddDate(0, 0, 7),
			PointBP: a.Remaining.MeanBP, Lo80: a.Remaining.PredLo80, Hi80: a.Remaining.PredHi80, ProbPositive: a.Remaining.ProbPositive})
		if err != nil {
			t.Fatal(err)
		}
		w, _ := e.res.Window(h)
		real := *w.Event * 1e4
		st, err := Settle(f, &real, f.DueAt)
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, st)
	}
	return Calibrate(rows)
}

func TestOvernightMorning(t *testing.T) {
	e := OvernightMorning(-0.016, 60)
	near(t, "morning", e.MeanBP, -40.5, 0.1)
	if e.PredHi80 < 0 {
		t.Error("a 6.6% R² must leave the outcome open")
	}
}
