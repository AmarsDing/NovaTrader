package factor

import (
	"math"
	"math/rand"
	"testing"
)

// shadowPanel 造 n 只股票 t 天的随机面板，成交额足够进选股池。
func shadowPanel(n, t int) *Panel {
	rng := rand.New(rand.NewSource(7))
	p := blank(n, t)
	for i := 0; i < n; i++ {
		p.Symbols[i] = string(rune('A'+i/26)) + string(rune('A'+i%26)) + "x"
		c := 10 + 5*rng.Float64()
		for d := 0; d < t; d++ {
			o := c * (1 + 0.02*(rng.Float64()-0.5))
			x := o * (1 + 0.06*(rng.Float64()-0.5))
			p.PreClose[i][d], p.Open[i][d], p.Close[i][d] = c, o, x
			p.High[i][d], p.Low[i][d] = math.Max(o, x)*1.001, math.Min(o, x)*0.999
			p.Amount[i][d] = 1e8 * (0.6 + rng.Float64()) * float64(1+i%7)
			c = x
		}
	}
	return p
}

func cut(p *Panel, from, to int) *Panel {
	q := *p
	q.Days = p.Days[from:to]
	for _, m := range []*Matrix{&q.Open, &q.High, &q.Low, &q.Close, &q.PreClose, &q.Amount} {
		c := make(Matrix, len(*m))
		for i := range c {
			c[i] = (*m)[i][from:to]
		}
		*m = c
	}
	return &q
}

func daily(t *testing.T) *WeightTable {
	t.Helper()
	w, err := LoadWeights(DailyComposite)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// 影子分必须与历史评测的合成分逐值相同，否则收集到的是另一个算法的成绩。
func TestShadowScoreMatchesEvaluatedComposite(t *testing.T) {
	p, table := shadowPanel(80, 330), daily(t)
	const day = 300
	got, err := ShadowScore(cut(p, 0, day+1), table, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, f := range table.Factors {
		keys = append(keys, f.Key)
	}
	v, _ := Compute(p, keys) // 含未来数据的整段面板
	in, _ := Universe(p, ShadowUniverse())
	z := map[string]Matrix{}
	for _, k := range keys {
		z[k] = Standardize(v.M[k], in, nil)
	}
	want := Composite(z, keys, Fixed(table.Map()))
	if len(got.Rows) != 80 || got.Universe != 80 || len(got.Notes) != 2 {
		t.Fatalf("rows=%d universe=%d notes=%v", len(got.Rows), got.Universe, got.Notes)
	}
	counts := map[int]int{}
	for i, r := range got.Rows {
		if math.Abs(r.Score-want[i][day]) > 1e-9 {
			t.Fatalf("%s %v want %v", r.Symbol, r.Score, want[i][day])
		}
		sum := 0.0
		for _, c := range r.Contrib {
			sum += c
		}
		if math.Abs(sum-r.Score) > 1e-9 {
			t.Fatalf("contributions %v != %v", sum, r.Score)
		}
		counts[r.Bucket]++
	}
	for b := 1; b <= ShadowBuckets; b++ {
		if counts[b] != 8 {
			t.Fatalf("buckets %v", counts)
		}
	}
	// 线上只读最近一段日线，结果要与从头读一致。
	short, err := ShadowScore(cut(p, day+1-260, day+1), table, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range short.Rows {
		if math.Abs(short.Rows[i].Score-got.Rows[i].Score) > 1e-9 || short.Rows[i].Bucket != got.Rows[i].Bucket {
			t.Fatalf("window start changes the score: %+v %+v", short.Rows[i], got.Rows[i])
		}
	}
}

func TestShadowNeutralDropsStocksWithoutSizeOrGroup(t *testing.T) {
	p := shadowPanel(80, 280)
	group, size := make([]string, 80), make([]float64, 80)
	for i := range group {
		group[i], size[i] = string(rune('a'+i%4)), 1e9*float64(1+i)
	}
	group[3], size[5] = "", math.NaN()
	got, err := ShadowScore(p, daily(t), group, size)
	if err != nil {
		t.Fatal(err)
	}
	if got.Universe != 80 || len(got.Rows) != 78 {
		t.Fatalf("%d of %d", len(got.Rows), got.Universe)
	}
	for _, r := range got.Rows {
		if r.Symbol == p.Symbols[3] || r.Symbol == p.Symbols[5] {
			t.Fatal("missing size or industry must not be scored")
		}
	}
	if _, err := ShadowScore(shadowPanel(30, 280), daily(t), nil, nil); err == nil {
		t.Fatal("thin cross-section must be refused")
	}
}

func TestShadowSettleWaitsAndCountsBlocked(t *testing.T) {
	p := shadowPanel(100, 40)
	const day = 10
	rows := make([]ShadowRow, 100)
	for i := range rows {
		rows[i] = ShadowRow{Symbol: p.Symbols[i], Score: float64(i)}
	}
	rankShadow(rows)
	// 0 号买入日停牌，1 号到期后一直停牌。
	p.Open[0][day+1], p.Close[0][day+1] = math.NaN(), math.NaN()
	for d := day + 1 + ShadowHold; d < 40; d++ {
		p.Open[1][d], p.Close[1][d] = math.NaN(), math.NaN()
	}
	last := day + ShadowHold + ShadowRoll // 标签最晚兑现日的下标
	early := cut(p, 0, last)
	if _, done := ShadowSettle(early, OpenToOpen(early, ShadowHold, ShadowRoll), day, rows); done {
		t.Fatal("settled before every label matured")
	}
	full := cut(p, 0, last+1)
	l := OpenToOpen(full, ShadowHold, ShadowRoll)
	o, done := ShadowSettle(full, l, day, rows)
	if !done || o.Samples != 98 || o.Blocked != 2 {
		t.Fatalf("%v %+v", done, o)
	}
	low := 0.0
	for i := 2; i < 10; i++ {
		low += p.Open[i][day+6]/p.Open[i][day+1] - 1
	}
	if math.Abs(o.LowRet-low/8) > 1e-9 {
		t.Fatalf("low %v want %v", o.LowRet, low/8)
	}
	// 分数与收益完全同序时 IC 为 1。
	for i := range rows {
		if y := l.Y[i][day]; ok(y) {
			rows[i].Score = y
		}
	}
	if o, _ = ShadowSettle(full, l, day, rows); math.Abs(o.IC-1) > 1e-9 {
		t.Fatalf("ic %v", o.IC)
	}
}

func TestShadowRollingNeedsSixtyDays(t *testing.T) {
	day := func(i int) ShadowOutcome {
		return ShadowOutcome{Samples: 100, IC: 0.05 + 0.01*float64(i%3), PoolRet: 0.01, LowRet: -0.01}
	}
	var outs []ShadowOutcome
	outs = append(outs, ShadowOutcome{Samples: 100, IC: -1, PoolRet: 0, LowRet: 1}) // 60 日之外的不算
	for i := 0; i < 59; i++ {
		outs = append(outs, day(i))
	}
	outs = append(outs, ShadowOutcome{Samples: 10, IC: math.NaN(), PoolRet: math.NaN(), LowRet: math.NaN()})
	if r := ShadowRolling(outs[1:]); r.Enough || r.Days != 59 {
		t.Fatalf("%+v", r)
	}
	outs = append(outs, day(0))
	r := ShadowRolling(outs)
	if !r.Enough || r.Days != 60 || math.Abs(r.LowExcess+0.02) > 1e-12 || r.IC.Mean < 0.05 || r.AvgSamples != 100 {
		t.Fatalf("%+v", r)
	}
	if e := ShadowRolling(nil); e.Enough || e.Days != 0 || !math.IsNaN(e.LowExcess) || !math.IsNaN(e.IC.Mean) {
		t.Fatalf("%+v", e)
	}
}
