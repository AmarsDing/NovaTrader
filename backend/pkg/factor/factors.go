package factor

import (
	"fmt"
	"math"
	"slices"
	"sort"
)

// 因子键。取值方向统一为“越大越看多”。
const (
	Rev5     = "rev5"
	Rev20    = "rev20"
	TwRev20  = "twrev20"
	AbTurn   = "abturn"
	TurnVol  = "turnvol"
	AbAmt    = "abamt"
	AmtCV    = "amtcv"
	Vol20    = "vol20"
	Max5     = "max5"
	Ov20     = "ov20"
	Oc20     = "oc20"
	Illiq    = "illiq"
	PvCorr   = "pvcorr"
	Mom12020 = "mom120_20"
)

// Def 是一个因子的说明。
type Def struct {
	Key     string
	Label   string
	Formula string
	Group   string
	Warmup  int  // 至少需要的有效日数
	Turn    bool // 必须有真实换手率，不接受代理
	calc    func(s *series) []float64
}

// series 是一只股票的派生序列。
type series struct {
	r, oc, ov, amt, turn, w []float64
	adjClose                []float64
}

// Defs 是全部因子，顺序固定。
func Defs() []Def { return slices.Clone(defs) }

// Lookup 按键取因子说明。
func Lookup(key string) (Def, bool) {
	for _, d := range defs {
		if d.Key == key {
			return d, true
		}
	}
	return Def{}, false
}

const (
	win    = 20
	minWin = 15
	// 异常成交额的基准窗口。
	longWin    = 250
	minLongWin = 120
)

var defs = []Def{
	{Key: Rev5, Label: "5 日反转", Formula: "−Σ ln(1+r)，5 日", Group: "reversal", Warmup: 4,
		calc: func(s *series) []float64 { return roll(5, 4, s.r, func(v []float64) float64 { return -sumLog(v) }) }},
	{Key: Rev20, Label: "20 日反转", Formula: "−Σ ln(1+r)，20 日", Group: "reversal", Warmup: minWin,
		calc: func(s *series) []float64 {
			return roll(win, minWin, s.r, func(v []float64) float64 { return -sumLog(v) })
		}},
	{Key: TwRev20, Label: "换手加权反转", Formula: "−Σ(r·turn)/Σturn，20 日", Group: "reversal", Warmup: minWin,
		calc: func(s *series) []float64 { return twrev(s.r, s.w) }},
	{Key: AbTurn, Label: "异常换手", Formula: "−mean20(turn)/mean250(turn)", Group: "activity", Warmup: minLongWin, Turn: true,
		calc: func(s *series) []float64 { return abnormal(s.turn) }},
	{Key: TurnVol, Label: "换手波动", Formula: "−std20(turn)", Group: "activity", Warmup: minWin, Turn: true,
		calc: func(s *series) []float64 { return neg(roll(win, minWin, s.turn, std)) }},
	{Key: AbAmt, Label: "异常成交额", Formula: "−mean20(amount)/mean250(amount)", Group: "activity", Warmup: minLongWin,
		calc: func(s *series) []float64 { return abnormal(s.amt) }},
	{Key: AmtCV, Label: "成交额波动", Formula: "−std20(amount)/mean20(amount)", Group: "activity", Warmup: minWin,
		calc: func(s *series) []float64 {
			return roll(win, minWin, s.amt, func(v []float64) float64 { return -std(v) / mean(v) })
		}},
	{Key: Vol20, Label: "低波动", Formula: "−std20(r)", Group: "risk", Warmup: minWin,
		calc: func(s *series) []float64 { return neg(roll(win, minWin, s.r, std)) }},
	{Key: Max5, Label: "避开彩票股", Formula: "−20 日内最大 5 日收益均值", Group: "risk", Warmup: minWin,
		calc: func(s *series) []float64 { return roll(win, minWin, s.r, top5) }},
	{Key: Ov20, Label: "隔夜累计", Formula: "Σ ln(1+隔夜)，20 日", Group: "session", Warmup: minWin,
		calc: func(s *series) []float64 { return roll(win, minWin, s.ov, sumLog) }},
	{Key: Oc20, Label: "日内累计", Formula: "Σ ln(1+日内)，20 日", Group: "session", Warmup: minWin,
		calc: func(s *series) []float64 { return roll(win, minWin, s.oc, sumLog) }},
	{Key: Illiq, Label: "非流动性", Formula: "ln mean20(|r|/amount)", Group: "liquidity", Warmup: minWin,
		calc: func(s *series) []float64 {
			x := make([]float64, len(s.r))
			for i := range x {
				x[i] = math.NaN()
				if s.amt[i] > 0 {
					x[i] = math.Abs(s.r[i]) / s.amt[i]
				}
			}
			return roll(win, minWin, x, func(v []float64) float64 { return math.Log(mean(v)) })
		}},
	{Key: PvCorr, Label: "量价背离", Formula: "−corr20(r, ln turn)", Group: "price_volume", Warmup: minWin,
		calc: func(s *series) []float64 { return pvcorr(s.r, s.w) }},
	{Key: Mom12020, Label: "120 日动量（剔最近 20 日）", Formula: "ln(P[t−20]/P[t−120])", Group: "momentum", Warmup: 121,
		calc: func(s *series) []float64 {
			out := nans(len(s.r))
			for t := 120; t < len(out); t++ {
				if a, b := s.adjClose[t-120], s.adjClose[t-20]; a > 0 && b > 0 {
					out[t] = math.Log(b / a)
				}
			}
			return out
		}},
}

// Values 是因子计算结果。
type Values struct {
	M map[string]Matrix
	// Proxy 说明哪些因子用了代理输入，键为因子键，值为原因。界面和报告必须带出。
	Proxy map[string]string
	// Missing 说明哪些因子因输入缺失没有产出。
	Missing map[string]string
}

// Compute 计算因子。keys 为空时计算全部；未知键报错。
// 没有换手率时，换手加权反转与量价相关改用成交额作权重并记入 Proxy：窗口只有 20 日，流通股本基本不变，
// 成交额 ≈ 换手 × 流通股本 × 价格，与换手只差价格变化。异常换手和换手波动不用代理，对应的成交额因子单独列键。
func Compute(p *Panel, keys []string) (*Values, error) {
	if err := p.Check(); err != nil {
		return nil, err
	}
	var want []Def
	if len(keys) == 0 {
		want = Defs()
	}
	for _, k := range keys {
		d, found := Lookup(k)
		if !found {
			return nil, fmt.Errorf("factor: unknown factor %q", k)
		}
		want = append(want, d)
	}
	v := &Values{M: map[string]Matrix{}, Proxy: map[string]string{}, Missing: map[string]string{}}
	var run []Def
	for _, d := range want {
		if d.Turn && p.Turnover == nil {
			v.Missing[d.Key] = "没有换手率"
			continue
		}
		if p.Turnover == nil && (d.Key == TwRev20 || d.Key == PvCorr) {
			v.Proxy[d.Key] = "没有换手率，用成交额代替"
		}
		v.M[d.Key] = NewMatrix(len(p.Symbols), len(p.Days))
		run = append(run, d)
	}
	parallel(len(p.Symbols), func(n int) {
		s := p.series(n)
		for _, d := range run {
			copy(v.M[d.Key][n], d.calc(s))
		}
	})
	return v, nil
}

func (p *Panel) series(n int) *series {
	T := len(p.Days)
	s := &series{r: nans(T), oc: nans(T), ov: nans(T), amt: nans(T), adjClose: nans(T)}
	adj := p.adjFactor(n)
	for t := 0; t < T; t++ {
		s.r[t], s.oc[t], s.ov[t] = p.Ret(n, t), p.Intraday(n, t), p.Overnight(n, t)
		if a := p.Amount[n][t]; ok(a) && p.Traded(n, t) {
			s.amt[t] = a
		}
		if c := p.Close[n][t]; c > 0 {
			s.adjClose[t] = c * adj[t]
		}
	}
	s.w = s.amt
	if p.Turnover != nil {
		s.turn = p.Turnover[n]
		s.w = s.turn
	}
	return s
}

func nans(n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = math.NaN()
	}
	return out
}

// roll 对每个 t 取 [t−w+1, t] 内的有效值算一次 fn，有效值少于 least 时缺失。
// 逐窗重算而不是增量更新，避免长序列上的浮点漂移。
func roll(w, least int, x []float64, fn func([]float64) float64) []float64 {
	out := nans(len(x))
	buf := make([]float64, 0, w)
	for t := range x {
		buf = buf[:0]
		for i := max(0, t-w+1); i <= t; i++ {
			if ok(x[i]) {
				buf = append(buf, x[i])
			}
		}
		if len(buf) >= least {
			if v := fn(buf); ok(v) {
				out[t] = v
			}
		}
	}
	return out
}

func neg(v []float64) []float64 {
	for i := range v {
		v[i] = -v[i]
	}
	return v
}

func sumLog(v []float64) float64 {
	s := 0.0
	for _, x := range v {
		s += math.Log1p(x)
	}
	return s
}

func mean(v []float64) float64 {
	s := 0.0
	for _, x := range v {
		s += x
	}
	return s / float64(len(v))
}

func std(v []float64) float64 {
	if len(v) < 2 {
		return math.NaN()
	}
	m, s := mean(v), 0.0
	for _, x := range v {
		s += (x - m) * (x - m)
	}
	return math.Sqrt(s / float64(len(v)-1))
}

func top5(v []float64) float64 {
	c := slices.Clone(v)
	sort.Float64s(c)
	return -mean(c[len(c)-5:])
}

func abnormal(x []float64) []float64 {
	a, b := roll(win, minWin, x, mean), roll(longWin, minLongWin, x, mean)
	for i := range a {
		if b[i] > 0 {
			a[i] = -a[i] / b[i]
		} else {
			a[i] = math.NaN()
		}
	}
	return a
}

// pairs 对两列都有效的格子滚动取值。
func pairs(x, y []float64, fn func(a, b []float64) float64) []float64 {
	out := nans(len(x))
	a, b := make([]float64, 0, win), make([]float64, 0, win)
	for t := range x {
		a, b = a[:0], b[:0]
		for i := max(0, t-win+1); i <= t; i++ {
			if ok(x[i]) && ok(y[i]) {
				a, b = append(a, x[i]), append(b, y[i])
			}
		}
		if len(a) >= minWin {
			if v := fn(a, b); ok(v) {
				out[t] = v
			}
		}
	}
	return out
}

func twrev(r, w []float64) []float64 {
	return pairs(r, w, func(a, b []float64) float64 {
		num, den := 0.0, 0.0
		for i := range a {
			num += a[i] * b[i]
			den += b[i]
		}
		if den <= 0 {
			return math.NaN()
		}
		return -num / den
	})
}

func pvcorr(r, w []float64) []float64 {
	lw := nans(len(w))
	for i, v := range w {
		if v > 0 {
			lw[i] = math.Log(v)
		}
	}
	return neg(pairs(r, lw, corr))
}

func corr(a, b []float64) float64 {
	ma, mb := mean(a), mean(b)
	var ab, aa, bb float64
	for i := range a {
		x, y := a[i]-ma, b[i]-mb
		ab += x * y
		aa += x * x
		bb += y * y
	}
	if aa <= 0 || bb <= 0 {
		return math.NaN()
	}
	return ab / math.Sqrt(aa*bb)
}
