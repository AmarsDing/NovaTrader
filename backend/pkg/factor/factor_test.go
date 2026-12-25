package factor

import (
	"encoding/json"
	"math"
	"math/rand"
	"os"
	"testing"
	"time"
)

// refPanel 用与 testdata/reference.py 相同的发生器造面板。
func refPanel() *Panel {
	const T, N = 300, 80
	x := int64(20261225)
	u := func() float64 {
		x = (x*1103515245 + 12345) % 2147483648
		return float64(x) / 2147483648
	}
	p := blank(N, T)
	p.Turnover, p.FloatMV = NewMatrix(N, T), NewMatrix(N, T)
	for j := 0; j < N; j++ {
		p.Group = append(p.Group, string(rune('0'+j%5)))
		c0 := 10 + 5*u()
		for t := 0; t < T; t++ {
			skip := u() < 0.02
			o := c0 * (1 + 0.02*(u()-0.5))
			c := o * (1 + 0.06*(u()-0.5))
			w := 0.005 + 0.05*u()
			if skip {
				continue
			}
			mv := 1e9 * float64(1+j)
			p.Open[j][t], p.Close[j][t], p.PreClose[j][t] = o, c, c0
			p.High[j][t], p.Low[j][t] = math.Max(o, c), math.Min(o, c)
			p.Turnover[j][t], p.FloatMV[j][t], p.Amount[j][t] = w, mv, w*mv
			c0 = c
			if u() < 0.01 {
				c0 = c / 1.5
			}
		}
	}
	return p
}

func blank(n, t int) *Panel {
	p := &Panel{}
	for i := 0; i < t; i++ {
		p.Days = append(p.Days, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, i))
	}
	for i := 0; i < n; i++ {
		p.Symbols = append(p.Symbols, string(rune('A'+i/26))+string(rune('A'+i%26)))
	}
	for _, m := range []*Matrix{&p.Open, &p.High, &p.Low, &p.Close, &p.PreClose, &p.Amount} {
		*m = NewMatrix(n, t)
	}
	return p
}

// flat 是每天 open=close=px、前收=昨收的面板，便于手算。
func flat(px [][]float64) *Panel {
	p := blank(len(px), len(px[0]))
	for n := range px {
		last := px[n][0]
		for t, v := range px[n] {
			if math.IsNaN(v) {
				continue
			}
			p.Open[n][t], p.High[n][t], p.Low[n][t], p.Close[n][t] = v, v+0.5, v-0.5, v
			p.PreClose[n][t], p.Amount[n][t] = last, 1e9
			last = v
		}
	}
	return p
}

func near(t *testing.T, what string, got, want, tol float64) {
	t.Helper()
	if math.IsNaN(want) != math.IsNaN(got) || math.Abs(got-want) > tol {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}

func TestMatchesPandasReference(t *testing.T) {
	var ref struct {
		Factors map[string]map[string][]*float64
		Neutral []*float64
		IC      []*float64
		NW      float64 `json:"nw_t4"`
	}
	b, err := os.ReadFile("testdata/reference.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &ref); err != nil {
		t.Fatal(err)
	}
	val := func(p *float64) float64 {
		if p == nil {
			return math.NaN()
		}
		return *p
	}
	p := refPanel()
	v, err := Compute(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for key, days := range ref.Factors {
		for d, col := range days {
			var ti int
			if err := json.Unmarshal([]byte(d), &ti); err != nil {
				t.Fatal(err)
			}
			for n, want := range col {
				near(t, key+"@"+d+" "+p.Symbols[n], v.M[key][n][ti], val(want), 1e-9)
				if want != nil {
					seen++
				}
			}
		}
	}
	if seen < 1500 {
		t.Fatalf("only %d reference values compared", seen)
	}
	mv := p.FloatMV.column(299, nil)
	for i := range mv {
		mv[i] = math.Log(mv[i])
	}
	e := Neutralize(RankZ(v.M[Vol20].column(299, nil)), p.Group, mv)
	for n, want := range ref.Neutral {
		near(t, "neutral", e[n], val(want), 1e-9)
	}
	next := NewMatrix(len(p.Symbols), len(p.Days))
	for n := range next {
		for i := 0; i+1 < len(p.Days); i++ {
			next[n][i] = p.Ret(n, i+1)
		}
	}
	ic := IC(v.M[Vol20], next, nil, MinCross)
	for i, want := range ref.IC {
		near(t, "ic", ic[40+i], val(want), 1e-9)
	}
	near(t, "nw", NeweyWestT(ic[40:299], 4), ref.NW, 1e-9)
}

// 改动 t 之后的数据，≤t 的因子、可选名单、市场状态、合成分都不得变化。
func TestNoLookahead(t *testing.T) {
	const cut = 200
	keys := []string{Rev20, Vol20, Max5, AbAmt, PvCorr}
	build := func(p *Panel) (*Values, [][]bool, Market, Matrix) {
		v, err := Compute(p, nil)
		if err != nil {
			t.Fatal(err)
		}
		in, _ := Universe(p, UniverseRule{MinBars: 20})
		z, ics := map[string]Matrix{}, map[string][]float64{}
		lab := OpenToOpen(p, 5, 10)
		for _, k := range keys {
			z[k] = Standardize(v.M[k], in, p.Group)
			ics[k] = IC(z[k], lab.Y, nil, MinCross)
		}
		r := DefaultICIR()
		r.Every, r.MinObs = 5, 30
		w, err := ICIRWeights(keys, ics, lab.Mature, r)
		if err != nil {
			t.Fatal(err)
		}
		return v, in, MarketState(p, in), Composite(z, keys, func(t int) map[string]float64 { return w[t] })
	}
	a := refPanel()
	v1, in1, m1, s1 := build(a)
	b := refPanel()
	rng := rand.New(rand.NewSource(7))
	for n := range b.Symbols {
		for i := cut + 1; i < len(b.Days); i++ {
			k := 0.3 + 2*rng.Float64()
			b.Open[n][i] *= k
			b.Close[n][i] *= k * (0.9 + 0.2*rng.Float64())
			b.High[n][i], b.Low[n][i] = 1e6, 0.01
			b.PreClose[n][i] *= 0.5 + rng.Float64()
			b.Amount[n][i] *= 10 * rng.Float64()
			b.Turnover[n][i] *= 10 * rng.Float64()
		}
	}
	v2, in2, m2, s2 := build(b)
	same := func(what string, x, y float64) {
		t.Helper()
		if x != y && !(math.IsNaN(x) && math.IsNaN(y)) {
			t.Fatalf("%s changed with future data: %v → %v", what, x, y)
		}
	}
	scored := 0
	for n := range a.Symbols {
		for i := 0; i <= cut; i++ {
			for k := range v1.M {
				same(k, v1.M[k][n][i], v2.M[k][n][i])
			}
			same("score", s1[n][i], s2[n][i])
			if ok(s1[n][i]) {
				scored++
			}
			if in1[n][i] != in2[n][i] {
				t.Fatal("universe changed with future data")
			}
		}
	}
	for i := 0; i <= cut; i++ {
		same("market ret", m1.Ret[i], m2.Ret[i])
		same("market vol", m1.Vol[i], m2.Vol[i])
		same("breadth", m1.Breadth[i], m2.Breadth[i])
	}
	if scored == 0 {
		t.Fatal("no scores compared")
	}
}

func TestICIRUsesOnlyMaturedLabels(t *testing.T) {
	const T = 120
	keys := []string{Rev20, Vol20}
	ics := map[string][]float64{Rev20: make([]float64, T), Vol20: make([]float64, T)}
	mature := make([]int, T)
	for i := range mature {
		mature[i] = i + 15
		ics[Rev20][i] = 0.05 + 0.01*float64(i%3)
		ics[Vol20][i] = -0.05 + 0.01*float64(i%3)
	}
	r := ICIRRule{Window: 60, MinObs: 40, Shrink: 0, Cap: 1, MaxStep: 1, Every: 1}
	w, err := ICIRWeights(keys, ics, mature, r)
	if err != nil {
		t.Fatal(err)
	}
	// 第 40 个 IC 在下标 39，15 天后（下标 54）才到期。
	near(t, "before maturity", w[53][Rev20], 0.5, 1e-12)
	near(t, "after maturity", w[54][Rev20], 1, 1e-12)
	r.Shrink, r.Cap, r.MaxStep = 0.5, 0.6, 0.05
	w, _ = ICIRWeights(keys, ics, mature, r)
	near(t, "step limit", w[54][Rev20], 0.55, 1e-12)
	near(t, "cap", w[70][Rev20], 0.6, 1e-12)
}

func TestLabelBlockedBuyAndDeferredSell(t *testing.T) {
	// A：t+1 开盘涨停买不进。B：t+2 跌停顺延到 t+3。C：t+2 停牌顺延。D：10 送 10 不产生假收益。
	nan := math.NaN()
	p := flat([][]float64{{10, 11, 11, 11, 11}, {10, 10, 9, 8, 8}, {10, 10, nan, 12, 12}, {10, 10, 5, 5, 5}})
	p.PreClose[3][2] = 5
	p.UpLimit, p.DnLimit = NewMatrix(4, 5), NewMatrix(4, 5)
	p.UpLimit[0][1] = 11
	p.DnLimit[1][2] = 9
	l := OpenToOpen(p, 1, 3)
	if l.Status[0][0] != LabelNoBuy || !math.IsNaN(l.Y[0][0]) {
		t.Fatalf("limit-up open must not fill: %v %v", l.Status[0][0], l.Y[0][0])
	}
	near(t, "deferred limit-down", l.Y[1][0], 8.0/10-1, 1e-12)
	near(t, "deferred suspension", l.Y[2][0], 12.0/10-1, 1e-12)
	near(t, "ex-right", l.Y[3][0], 0, 1e-12)
	if l.Deferred != 2 { // B、C 在 t=0 各一次；C 在 t=1 是买不进，不算顺延
		t.Fatalf("deferred = %d", l.Deferred)
	}
	// 一字板没有涨停价也要拦住。
	q := flat([][]float64{{10, 10.5, 10.5}})
	q.High[0][1], q.Low[0][1] = 10.5, 10.5
	if q.CanBuyOpen(0, 1) {
		t.Fatal("one-word board with unknown limit treated as buyable")
	}
}

func TestMissingIsNotZero(t *testing.T) {
	p := refPanel()
	p.Turnover = nil
	v, err := Compute(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	if v.Missing[AbTurn] == "" || v.Missing[TurnVol] == "" || v.M[AbTurn] != nil {
		t.Fatalf("missing = %v", v.Missing)
	}
	if v.Proxy[TwRev20] == "" || v.Proxy[PvCorr] == "" || v.Proxy[Rev20] != "" {
		t.Fatalf("proxy = %v", v.Proxy)
	}
	if _, err := Compute(p, []string{"nope"}); err == nil {
		t.Fatal("unknown factor accepted")
	}
	// 覆盖率不足一半权重的股票不出分。
	one := func(v float64) Matrix { return Matrix{{v}} }
	z := map[string]Matrix{Rev20: one(1), Vol20: one(math.NaN()), Max5: one(math.NaN())}
	w := Fixed(map[string]float64{Rev20: 0.4, Vol20: 0.3, Max5: 0.3})
	if s := Composite(z, []string{Rev20, Vol20, Max5}, w); ok(s[0][0]) {
		t.Fatalf("score from 40%% coverage: %v", s[0][0])
	}
	z[Vol20] = one(-1)
	near(t, "coverage", Composite(z, []string{Rev20, Vol20, Max5}, w)[0][0], 0.1/0.7, 1e-12)
}

func TestGroupEqualCountsSimilarFactorsOnce(t *testing.T) {
	w, err := GroupEqual([]string{TwRev20, Rev20, Vol20, PvCorr})
	if err != nil {
		t.Fatal(err)
	}
	near(t, "reversal member", w[Rev20], 1.0/6, 1e-12)
	near(t, "single member", w[PvCorr], 1.0/3, 1e-12)
}

func rule() PortfolioRule {
	return PortfolioRule{N: 1, Buffer: 1, Every: 1, Band: 0.4, Capital: 1e6, CostRound: 0.01}
}

func all(n, t int) [][]bool {
	in := make([][]bool, n)
	for i := range in {
		in[i] = make([]bool, t)
		for j := range in[i] {
			in[i][j] = true
		}
	}
	return in
}

func constant(n, t int, v ...float64) Matrix {
	m := NewMatrix(n, t)
	for i := range m {
		for j := range m[i] {
			m[i][j] = v[i%len(v)]
		}
	}
	return m
}

func TestSimulateCostsAndTiming(t *testing.T) {
	p := flat([][]float64{{10, 10, 11, 11}, {10, 10, 10, 10}})
	sc := constant(2, 4, 1, 0)
	s, err := Simulate(p, sc, all(2, 4), constant(2, 4, 1e9), nil, 0, 3, rule())
	if err != nil {
		t.Fatal(err)
	}
	// 0 日出信号，1 日开盘买，付 0.5% 单边；2 日涨 10%（隔夜）。
	near(t, "entry day", s.Ret[0], 1/1.005-1, 1e-9)
	near(t, "gain", s.Ret[1], 0.1, 1e-9)
	// 分数换成另一只：1 日收盘出信号，2 日开盘换仓，两边各扣一次。
	sc[0][1], sc[0][2], sc[1][1], sc[1][2] = 0, 0, 1, 1
	s, _ = Simulate(p, sc, all(2, 4), constant(2, 4, 1e9), nil, 0, 3, rule())
	near(t, "switch", s.Ret[1], 1.1*0.995/1.005-1, 1e-9)
}

func TestSimulateBlockedOrdersDelistAndCap(t *testing.T) {
	nan := math.NaN()
	// 持有后连续跌停两天才卖掉，亏损要计入。
	p := flat([][]float64{{10, 10, 9, 8.1, 8.1}, {5, 5, 5, 5, 5}})
	p.DnLimit = NewMatrix(2, 5)
	p.DnLimit[0][2] = 9
	sc := constant(2, 5, 1, 0)
	for i := 1; i < 5; i++ {
		sc[0][i] = -1
	}
	r := rule()
	r.CostRound = 0
	s, _ := Simulate(p, sc, all(2, 5), constant(2, 5, 1e9), nil, 0, 4, r)
	if s.SellBlocked[1] != 1 {
		t.Fatalf("sell blocked = %v", s.SellBlocked)
	}
	near(t, "loss kept", (1+s.Ret[1])*(1+s.Ret[2]), 0.81, 1e-9)
	// 涨停买不进：现金留着，收益 0。
	q := flat([][]float64{{10, 11, 12, 12}})
	q.UpLimit = NewMatrix(1, 4)
	q.UpLimit[0][1] = 11
	r.Every = 10
	s, _ = Simulate(q, constant(1, 4, 1), all(1, 4), constant(1, 4, 1e9), nil, 0, 3, r)
	if s.BuyBlocked[0] != 1 || s.Ret[1] != 0 {
		t.Fatalf("blocked buy: %v %v", s.BuyBlocked, s.Ret)
	}
	// 退市按 0 收回。
	d := flat([][]float64{{10, 10, nan, nan}, {1, 1, 1, 1}})
	d.EndIdx = []int{1, -1}
	s, _ = Simulate(d, constant(2, 4, 1, 0), all(2, 4), constant(2, 4, 1e9), nil, 0, 3, r)
	near(t, "delisted", s.Ret[1], -1, 1e-9)
	// 单票不超过日均成交额 5%：100 万资金、日均 400 万，只能买 20 万。
	r.MaxADV = 0.05
	s, _ = Simulate(flat([][]float64{{10, 10, 10}}), constant(1, 3, 1), all(1, 3), constant(1, 3, 4e6), nil, 0, 2, r)
	near(t, "capped exposure", s.Exposure[0], 0.2, 1e-9)
}

func TestSimulateExposureGate(t *testing.T) {
	p := flat([][]float64{{10, 10, 10, 10, 10, 10}})
	r := rule()
	r.CostRound, r.Every = 0, 4
	s, _ := Simulate(p, constant(1, 6, 1), all(1, 6), constant(1, 6, 1e9), []float64{1, 0.5, 0.5, 1, 1, 1}, 0, 5, r)
	// 1 日收盘降仓，2 日开盘执行，不等第 4 日的调仓日；恢复要等到调仓日。
	for i, want := range []float64{1, 0.5, 0.5, 0.5, 1} {
		near(t, "exposure", s.Exposure[i], want, 1e-9)
	}
}

func TestBufferCutsTurnover(t *testing.T) {
	col := []float64{5, 4, 3, 2, 1}
	hold := map[int]*position{2: {}, 4: {}}
	got := pick(col, hold, PortfolioRule{N: 2, Buffer: 1.5}, 1)
	if len(got) != 2 || got[2] == 0 || got[0] == 0 {
		t.Fatalf("pick = %v", got)
	}
}

func TestShuffledLabelsHaveNoIC(t *testing.T) {
	p := refPanel()
	v, _ := Compute(p, []string{Vol20})
	y := OpenToOpen(p, 1, 5).Y
	rng := rand.New(rand.NewSource(3))
	for d := range p.Days {
		rng.Shuffle(len(y), func(i, j int) { y[i][d], y[j][d] = y[j][d], y[i][d] })
	}
	if s := Summarize(IC(v.M[Vol20], y, nil, MinCross), 2); math.Abs(s.T) > 3 || s.Days < 200 {
		t.Fatalf("shuffled labels: %+v", s)
	}
}

func TestNeweyWestWidensOverlap(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	e := make([]float64, 1010)
	for i := range e {
		e[i] = rng.NormFloat64() + 0.1
	}
	x := roll(5, 5, e, mean)[4:]
	if a, b := NeweyWestT(x, 0), NeweyWestT(x, 9); !(b < 0.65*a) {
		t.Fatalf("overlap not corrected: lag0 %.2f lag9 %.2f", a, b)
	}
}

func TestWorkersDoNotChangeResults(t *testing.T) {
	defer func(w int) { Workers = w }(Workers)
	p := refPanel()
	Workers = 1
	a, _ := Compute(p, nil)
	la := OpenToOpen(p, 5, 10)
	Workers = 4
	b, _ := Compute(p, nil)
	lb := OpenToOpen(p, 5, 10)
	if la.Deferred != lb.Deferred {
		t.Fatal("deferred differs")
	}
	for k := range a.M {
		for n := range a.M[k] {
			for i := range a.M[k][n] {
				if x, y := a.M[k][n][i], b.M[k][n][i]; x != y && !(math.IsNaN(x) && math.IsNaN(y)) {
					t.Fatalf("%s differs", k)
				}
			}
		}
	}
}
