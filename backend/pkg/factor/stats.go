package factor

import (
	"math"
	"math/rand"
	"sort"
	"time"
)

// AnnualDays 是年化用的交易日数。
const AnnualDays = 244

// NeweyWestT 是均值的 t 值，方差按 lag 阶自相关修正（Bartlett 权）。
// h 日标签每天滚动取样时相邻样本重叠 h−1 天，lag 至少取 h−1，否则 t 值会虚高。
func NeweyWestT(x []float64, lag int) float64 {
	v := finite(x)
	n := len(v)
	if n < 10 || lag < 0 || lag >= n {
		return math.NaN()
	}
	m := mean(v)
	for i := range v {
		v[i] -= m
	}
	s := dot(v, v) / float64(n)
	for l := 1; l <= lag; l++ {
		s += 2 * (1 - float64(l)/float64(lag+1)) * dot(v[l:], v[:n-l]) / float64(n)
	}
	if s <= 0 {
		return math.NaN()
	}
	return m / math.Sqrt(s/float64(n))
}

func finite(x []float64) []float64 {
	out := make([]float64, 0, len(x))
	for _, v := range x {
		if ok(v) {
			out = append(out, v)
		}
	}
	return out
}

// ICStat 是一段 IC 的摘要。
type ICStat struct {
	Mean float64 `json:"mean"`
	Std  float64 `json:"std"`
	// IR 是日频 均值/标准差，不年化。
	IR       float64 `json:"ir"`
	T        float64 `json:"nw_t"`
	Positive float64 `json:"positive"`
	Days     int     `json:"days"`
}

// Summarize 汇总 IC 序列。
func Summarize(ic []float64, lag int) ICStat {
	v := finite(ic)
	s := ICStat{Days: len(v), Mean: math.NaN(), Std: math.NaN(), IR: math.NaN(), T: NeweyWestT(ic, lag), Positive: math.NaN()}
	if len(v) == 0 {
		return s
	}
	pos := 0
	for _, x := range v {
		if x > 0 {
			pos++
		}
	}
	s.Mean, s.Std, s.Positive = mean(v), std(v), float64(pos)/float64(len(v))
	if s.Std > 0 {
		s.IR = s.Mean / s.Std
	}
	return s
}

// Perf 是一段日收益的摘要。没有扣无风险利率。
type Perf struct {
	Annual float64 `json:"annual"` // 几何年化
	Vol    float64 `json:"vol"`
	Sharpe float64 `json:"sharpe"`
	MaxDD  float64 `json:"max_dd"` // 正数
	Total  float64 `json:"total"`
	Days   int     `json:"days"`
}

// Performance 由日收益计算绩效，回撤把起点算作峰值。
func Performance(r []float64) Perf {
	p := Perf{Days: len(r), Sharpe: math.NaN(), Vol: math.NaN(), Annual: math.NaN()}
	if len(r) < 2 {
		return p
	}
	eq, peak := 1.0, 1.0
	for _, x := range r {
		eq *= 1 + x
		peak = math.Max(peak, eq)
		p.MaxDD = math.Max(p.MaxDD, 1-eq/peak)
	}
	p.Total = eq - 1
	p.Annual = math.Pow(math.Max(eq, 0), AnnualDays/float64(len(r))) - 1
	sd := std(r)
	p.Vol = sd * math.Sqrt(AnnualDays)
	if sd > 0 {
		p.Sharpe = mean(r) / sd * math.Sqrt(AnnualDays)
	}
	return p
}

// Yearly 按自然年给出累计收益。
func Yearly(days []time.Time, r []float64) map[int]float64 {
	out := map[int]float64{}
	for i, d := range days {
		y := d.Year()
		out[y] = (1+out[y])*(1+r[i]) - 1
	}
	return out
}

// Interval 是自助法区间。
type Interval struct {
	Lo, Mid, Hi float64
}

// BlockBootstrap 用环形区块自助给出统计量的 95% 区间。多列必须等长，抽样时各列取同一批日期，
// 因此可以直接用于两条净值之差。同一 seed 结果固定。
func BlockBootstrap(cols [][]float64, block, runs int, seed int64, stat func(cols [][]float64) float64) Interval {
	nan := Interval{math.NaN(), math.NaN(), math.NaN()}
	if len(cols) == 0 || len(cols[0]) < 2*block || block < 1 || runs < 100 {
		return nan
	}
	n := len(cols[0])
	rng := rand.New(rand.NewSource(seed))
	buf := make([][]float64, len(cols))
	for i := range buf {
		buf[i] = make([]float64, n)
	}
	var got []float64
	for k := 0; k < runs; k++ {
		for i := 0; i < n; i += block {
			s := rng.Intn(n)
			for j := 0; j < block && i+j < n; j++ {
				for c := range cols {
					buf[c][i+j] = cols[c][(s+j)%n]
				}
			}
		}
		if v := stat(buf); ok(v) {
			got = append(got, v)
		}
	}
	if len(got) < runs/2 {
		return nan
	}
	sort.Float64s(got)
	q := func(p float64) float64 { return got[int(math.Round(p*float64(len(got)-1)))] }
	return Interval{q(0.025), q(0.5), q(0.975)}
}
