package market

import (
	"math"
	"math/rand"
	"reflect"
	"testing"
	"time"

	"server/pkg/tradecal"
)

type simPoint struct {
	latent float64
	s      Sentiment
}

var simClock = []struct {
	h, m int
	frac float64 // 累计量到此刻占全天的比例
}{{9, 35, 0.12}, {10, 0, 0.27}, {10, 30, 0.40}, {11, 31, 0.57}, {13, 30, 0.70}, {14, 30, 0.86}, {15, 0, 1}}

// simMarket 造一段行情：隐含热度 AR(1)，截面读数由它加噪声产生，涨停家数和成交额随时间累积。
func simMarket(days int, seed int64) []simPoint {
	r := rand.New(rand.NewSource(seed))
	var out []simPoint
	z := 0.0
	d := time.Date(2025, 1, 6, 0, 0, 0, 0, tradecal.Shanghai())
	for n := 0; n < days; d = d.AddDate(0, 0, 1) {
		if wd := d.Weekday(); wd == time.Saturday || wd == time.Sunday {
			continue
		}
		n++
		z = 0.85*z + 0.53*r.NormFloat64()
		up := math.Max(3, 65+30*z+6*r.NormFloat64())
		amt := 1.8e12 * math.Exp(0.25*z+0.05*r.NormFloat64())
		for _, c := range simClock {
			adv := clamp(0.5+0.2*z+0.05*r.NormFloat64(), 0.02, 0.98)
			s := Sentiment{
				TradeDate: d, AsOf: d.Add(time.Duration(c.h)*time.Hour + time.Duration(c.m)*time.Minute),
				UpCount: int(up * (0.3 + 0.7*c.frac)), DownCount: int(math.Max(0, 12-10*z) * c.frac),
				Advance: int(5000 * adv), Decline: int(5000 * (1 - adv)), Flat: 100,
				Amount: amt * c.frac, MaxHeight: int(clamp(5+2*z, 1, 12)),
				ProfitEffect: 1.5 + 2.5*z + 0.7*r.NormFloat64(), ProfitSample: 50,
			}
			s.BrokenRate = clamp(0.28-0.08*z+0.04*r.NormFloat64(), 0, 1)
			s.BrokenCount = int(float64(s.UpCount) * s.BrokenRate / (1 - s.BrokenRate + 1e-9))
			out = append(out, simPoint{z, s})
		}
	}
	return out
}

func simObs(pts []simPoint) []TemperatureObs {
	var out []TemperatureObs
	for _, p := range pts {
		if o, ok := ObsFromSentiment(p.s); ok {
			out = append(out, o)
		}
	}
	return out
}

// 追加未来数据不得改变任何已经给出的读数：没有前视。
func TestTemperaturePrefixInvariant(t *testing.T) {
	obs := simObs(simMarket(90, 1))
	full := ComputeTemperature(obs, TemperatureConfig{})
	for _, cut := range []int{150, 333, 500} {
		part := ComputeTemperature(obs[:cut], TemperatureConfig{})
		if !reflect.DeepEqual(part, full[:cut]) {
			t.Fatalf("cut=%d 的结果被未来数据改变", cut)
		}
	}
	// 同一天稍后的检查点改成极端值，也不能影响更早的时点。
	mut := append([]TemperatureObs(nil), obs...)
	x := -1.0
	for i := 501; i < len(mut); i++ {
		mut[i].Breadth = &x
	}
	if !reflect.DeepEqual(ComputeTemperature(mut, TemperatureConfig{})[:501], full[:501]) {
		t.Fatal("改动后续时点影响了历史读数")
	}
}

// 早盘涨停家数天然少。温度只和同一时刻比，固定阈值的口径则会系统性偏冷。
func TestTemperatureComparableAcrossTimeOfDay(t *testing.T) {
	pts := simMarket(250, 2)
	out := ComputeTemperature(simObs(pts), TemperatureConfig{})
	var open, last, nO, nC, hotOpen, hotClose float64
	r := DefaultRules()
	for i, p := range out {
		if !p.Available {
			continue
		}
		ph := r.Classify(pts[i].s, "").Phase
		good := 0.0
		if ph == PhaseHot || ph == PhaseWarm {
			good = 1
		}
		switch i % len(simClock) {
		case 0:
			open, nO, hotOpen = open+*p.Raw, nO+1, hotOpen+good
		case len(simClock) - 1:
			last, nC, hotClose = last+*p.Raw, nC+1, hotClose+good
		}
	}
	t.Logf("温度均值 09:35=%.1f 15:00=%.1f；固定阈值判暖/热占比 09:35=%.2f 15:00=%.2f", open/nO, last/nC, hotOpen/nO, hotClose/nC)
	if math.Abs(open/nO-last/nC) > 3 {
		t.Fatalf("同一批交易日，早盘与收盘的平均温度应当接近：%.1f vs %.1f", open/nO, last/nC)
	}
	if hotOpen/nO > 0.5*hotClose/nC {
		t.Fatal("模拟数据没有体现固定阈值的早盘偏冷，用例失去意义")
	}
}

func rankCorr(a, b []float64) float64 {
	rk := func(v []float64) []float64 {
		o := make([]float64, len(v))
		for i := range v {
			o[i] = percentileRank(v, v[i])
		}
		return o
	}
	x, y := rk(a), rk(b)
	var sx, sy, sxy, sxx, syy float64
	n := float64(len(x))
	for i := range x {
		sx, sy, sxy, sxx, syy = sx+x[i], sy+y[i], sxy+x[i]*y[i], sxx+x[i]*x[i], syy+y[i]*y[i]
	}
	return (n*sxy - sx*sy) / math.Sqrt((n*sxx-sx*sx)*(n*syy-sy*sy))
}

// 与固定阈值阶段比：更贴近真实热度，切换次数更少。
func TestTemperatureTracksLatentWithFewerSwitches(t *testing.T) {
	pts := simMarket(300, 3)
	out := ComputeTemperature(simObs(pts), TemperatureConfig{})
	r := DefaultRules()
	order := map[Phase]float64{PhaseIce: 0, PhaseFade: 1, PhaseRecover: 2, PhaseWarm: 3, PhaseHot: 4}
	var temp, phase, latent []float64
	swT, swP, swRaw := 0, 0, 0
	var lastL TemperatureLevel
	var lastP Phase
	lastRaw := -1
	prevClose := Phase("")
	bucket := func(v float64) int { return int(clamp(v/20, 0, 4)) }
	for i, p := range out {
		ph := r.Classify(pts[i].s, prevClose).Phase
		if i%len(simClock) == len(simClock)-1 {
			prevClose = ph
		}
		if !p.Available {
			continue
		}
		temp, phase, latent = append(temp, *p.Temperature), append(phase, order[ph]), append(latent, pts[i].latent)
		if lastL != "" && p.Level != lastL {
			swT++
		}
		if lastP != "" && ph != lastP {
			swP++
		}
		if lastRaw >= 0 && bucket(*p.Raw) != lastRaw {
			swRaw++
		}
		lastL, lastP, lastRaw = p.Level, ph, bucket(*p.Raw)
	}
	ct, cp := rankCorr(temp, latent), rankCorr(phase, latent)
	t.Logf("秩相关 温度=%.3f 固定阈值=%.3f；切换次数 温度=%d 固定阈值=%d 未平滑分档=%d（%d 个时点）", ct, cp, swT, swP, swRaw, len(temp))
	if ct < cp+0.05 || ct < 0.85 {
		t.Fatalf("温度与隐含热度的秩相关 %.3f，固定阈值 %.3f", ct, cp)
	}
	if swT*2 > swP || swT*2 > swRaw {
		t.Fatalf("切换过于频繁：%d vs %d / %d", swT, swP, swRaw)
	}
}

func TestTemperatureHysteresisAndShock(t *testing.T) {
	day := time.Date(2026, 3, 2, 10, 0, 0, 0, tradecal.Shanghai())
	cfg := TemperatureConfig{}.withDefaults()
	st := temperatureState{level: -1}
	feed := func(i int, raw float64) TemperaturePoint {
		p := TemperaturePoint{AsOf: day.AddDate(0, 0, i), Raw: &raw, Confidence: 1}
		st.apply(&p, cfg)
		return p
	}
	feed(0, 58)
	for i := 1; i < 40; i++ { // 在 60 上下来回
		if p := feed(i, 58+4*float64(i%2)); p.Level != LevelNeutral {
			t.Fatalf("边界附近抖动不该切档：%d %+v", i, p.Level)
		}
	}
	if p := feed(40, 72); p.Level != LevelNeutral || p.PendingLevel != LevelWarm {
		t.Fatalf("第一次越界只进入待确认：%+v", p)
	}
	if p := feed(41, 73); p.Level != LevelWarm || p.LevelSince != p.AsOf {
		t.Fatalf("第二次确认应切换：%+v", p)
	}
	if p := feed(42, 8); p.Level != LevelFreezing && p.Level != LevelCool {
		t.Fatalf("急跌应立即切换：%+v", p)
	}
	// 低置信度不切档。
	raw := 95.0
	for i := 43; i < 47; i++ {
		p := TemperaturePoint{AsOf: day.AddDate(0, 0, i), Raw: &raw, Confidence: 0.1}
		before := st.level
		st.apply(&p, cfg)
		if st.level != before {
			t.Fatal("低置信度不该切档")
		}
	}
}

func TestTemperatureContributionsAndMissing(t *testing.T) {
	obs := simObs(simMarket(100, 4))
	vol, os := 1.0, 0.5
	for i := range obs {
		v, w := vol+0.3*math.Sin(float64(i)), os*math.Cos(float64(i)/3)
		obs[i].Volatility, obs[i].Overseas = &v, &w
	}
	full := ComputeTemperature(obs, TemperatureConfig{})
	p := full[len(full)-1]
	sum := 50.0
	for _, c := range p.Components {
		if c.Contribution == nil {
			t.Fatalf("%+v", c)
		}
		sum += *c.Contribution
	}
	if math.Abs(sum-*p.Raw) > 0.05 {
		t.Fatalf("贡献之和 %.2f != %.2f", sum, *p.Raw)
	}
	obs[len(obs)-1].Overseas = nil
	miss := ComputeTemperature(obs, TemperatureConfig{})
	q := miss[len(miss)-1]
	if q.Components[4].Percentile != nil || q.Components[4].Contribution != nil || q.Confidence >= p.Confidence {
		t.Fatalf("缺外围应剔除该项并降低置信度：%+v %v", q.Components[4], q.Confidence)
	}
}

func TestTemperatureNeedsHistory(t *testing.T) {
	out := ComputeTemperature(simObs(simMarket(21, 5)), TemperatureConfig{})
	if p := out[19*7]; p.Available || p.Temperature != nil || p.Level != "" || p.Reason == "" {
		t.Fatalf("历史不足时不给读数：%+v", p)
	}
	if p := out[20*7+6]; !p.Available || p.Confidence > 0.6 {
		t.Fatalf("刚够历史时可用但置信度偏低：%+v", p)
	}
	if _, ok := ObsFromSentiment(Sentiment{Advance: 100, Decline: 50}); ok {
		t.Fatal("截面只有 150 只股票，不该参与比较")
	}
}

// 放量下跌是恐慌，量能分项不能给温度加分。
func TestTemperaturePanicVolumeIsNotHeat(t *testing.T) {
	obs := simObs(simMarket(80, 6))
	last := &obs[len(obs)-1]
	b, a := -0.95, 9e12
	last.Breadth, last.Amount = &b, &a
	out := ComputeTemperature(obs, TemperatureConfig{})
	for _, c := range out[len(out)-1].Components {
		if c.Key == TempVolume && *c.Contribution >= 0 {
			t.Fatalf("%+v", *c.Contribution)
		}
	}
}
