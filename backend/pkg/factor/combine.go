package factor

import (
	"fmt"
	"math"
)

// UniverseRule 是选股池规则，只看 t 日收盘为止的数据。
type UniverseRule struct {
	MinBars   int     // 至少多少根有效 K 线，过滤次新股
	MinAmount float64 // 近 20 日日均成交额下限，元
	MinPrice  float64 // 收盘价下限，元。没有 ST 名称史时用来避开面值退市风险
}

// Universe 返回 [股票][日] 的可选标记和近 20 日日均成交额。
// 当天没有成交的不选：停牌股的因子是旧值。涨停股照样保留，能否买进到撮合时才知道。
func Universe(p *Panel, r UniverseRule) ([][]bool, Matrix) {
	N, T := len(p.Symbols), len(p.Days)
	in := make([][]bool, N)
	adv := NewMatrix(N, T)
	parallel(N, func(n int) {
		in[n] = make([]bool, T)
		amt := nans(T)
		for t := range amt {
			if p.Traded(n, t) {
				amt[t] = p.Amount[n][t]
			}
		}
		copy(adv[n], roll(win, minWin, amt, mean))
		bars := 0
		for t := 0; t < T; t++ {
			if !p.Traded(n, t) {
				continue
			}
			bars++
			in[n][t] = bars >= r.MinBars && adv[n][t] >= r.MinAmount && p.Close[n][t] >= r.MinPrice
		}
	})
	return in, adv
}

// Standardize 对每个截面做 秩标准化 → 中性化 → 再标准化。group 为空且 xs 为空时只做秩标准化。
// 中性化用到的变量缺失的股票没有分，不拿 0 顶替。
func Standardize(f Matrix, in [][]bool, group []string, xs ...Matrix) Matrix {
	if len(f) == 0 {
		return nil
	}
	T := len(f[0])
	out := NewMatrix(len(f), T)
	parallel(T, func(t int) {
		z := RankZ(f.column(t, in))
		if group != nil || len(xs) > 0 {
			cols := make([][]float64, len(xs))
			for i, x := range xs {
				cols[i] = RankZ(x.column(t, in))
			}
			z = RankZ(Neutralize(z, group, cols...))
		}
		for n, v := range z {
			out[n][t] = v
		}
	})
	return out
}

// GroupEqual 是组内先平均、组间再平均的权重。同类因子只算一票，避免三个反转因子把反转计三次。
func GroupEqual(keys []string) (map[string]float64, error) {
	size := map[string]int{}
	group := map[string]string{}
	for _, k := range keys {
		d, found := Lookup(k)
		if !found {
			return nil, fmt.Errorf("factor: unknown factor %q", k)
		}
		if _, dup := group[k]; dup {
			return nil, fmt.Errorf("factor: duplicate factor %q", k)
		}
		group[k] = d.Group
		size[d.Group]++
	}
	out := make(map[string]float64, len(keys))
	for _, k := range keys {
		out[k] = 1 / float64(len(size)*size[group[k]])
	}
	return out, nil
}

// ICIRRule 是收缩 ICIR 加权的参数。
type ICIRRule struct {
	Window  int     // 使用最近多少个已到期的 IC
	MinObs  int     // 少于这么多个时只用等权
	Shrink  float64 // 等权所占比例
	Cap     float64 // 单因子上限
	MaxStep float64 // 每次更新单因子权重最多变动
	Every   int     // 更新间隔，交易日
}

// DefaultICIR 是研究稿给出的初值，没有在 A 股样本上调过。
func DefaultICIR() ICIRRule {
	return ICIRRule{Window: 252, MinObs: 60, Shrink: 0.5, Cap: 0.30, MaxStep: 0.20, Every: 20}
}

// ICIRWeights 逐日给出权重。s 日收盘后只使用 mature[t] ≤ s 的 IC，即标签已经全部兑现的信号日；
// 直接用到 s 日的 IC 会把还没发生的收益算进权重。
func ICIRWeights(keys []string, ics map[string][]float64, mature []int, r ICIRRule) ([]map[string]float64, error) {
	base, err := GroupEqual(keys)
	if err != nil {
		return nil, err
	}
	if r.Every < 1 || r.Window < 2 {
		return nil, fmt.Errorf("factor: bad ICIR rule %+v", r)
	}
	T := len(mature)
	out := make([]map[string]float64, T)
	cur := base
	for s := 0; s < T; s++ {
		if s%r.Every == 0 {
			ir, sum, enough := map[string]float64{}, 0.0, true
			for _, k := range keys {
				var x []float64
				for t := s; t >= 0 && len(x) < r.Window; t-- {
					if mature[t] <= s && ok(ics[k][t]) {
						x = append(x, ics[k][t])
					}
				}
				if len(x) < r.MinObs {
					enough = false
					break
				}
				if sd := std(x); sd > 0 {
					ir[k] = math.Max(mean(x)/sd, 0)
					sum += ir[k]
				}
			}
			next := base
			if enough && sum > 0 {
				next = map[string]float64{}
				for _, k := range keys {
					next[k] = r.Shrink*base[k] + (1-r.Shrink)*ir[k]/sum
				}
				next = capWeights(keys, next, r.Cap)
			}
			step := map[string]float64{}
			total := 0.0
			for _, k := range keys {
				d := math.Max(-r.MaxStep, math.Min(r.MaxStep, next[k]-cur[k]))
				step[k] = cur[k] + d
				total += step[k]
			}
			for _, k := range keys {
				step[k] /= total
			}
			cur = step
		}
		out[s] = cur
	}
	return out, nil
}

// capWeights 把超过上限的部分按比例分给没到上限的因子。上限低于平均数时放宽到平均数，否则无解。
func capWeights(keys []string, w map[string]float64, limit float64) map[string]float64 {
	limit = math.Max(limit, 1/float64(len(keys)))
	out := map[string]float64{}
	for k, v := range w {
		out[k] = v
	}
	fixed := map[string]bool{}
	for range keys {
		over, free := 0.0, 0.0
		for _, k := range keys {
			if !fixed[k] && out[k] > limit+1e-12 {
				over += out[k] - limit
				out[k], fixed[k] = limit, true
			}
		}
		for _, k := range keys {
			if !fixed[k] {
				free += out[k]
			}
		}
		if over <= 0 || free <= 0 {
			break
		}
		for _, k := range keys {
			if !fixed[k] {
				out[k] *= 1 + over/free
			}
		}
	}
	return out
}

// MinCoverage 是一只股票出分所需的最低因子权重覆盖率。
const MinCoverage = 0.5

// Composite 把标准化后的因子按权重合成。缺失因子不计入分母；覆盖率不足 MinCoverage 的股票不出分。
func Composite(z map[string]Matrix, keys []string, weights func(t int) map[string]float64) Matrix {
	if len(keys) == 0 {
		return nil
	}
	first := z[keys[0]]
	N, T := len(first), len(first[0])
	out := NewMatrix(N, T)
	parallel(T, func(t int) {
		w := weights(t)
		total := 0.0
		for _, k := range keys {
			total += math.Abs(w[k])
		}
		if total <= 0 {
			return
		}
		for n := 0; n < N; n++ {
			num, den := 0.0, 0.0
			for _, k := range keys {
				if v := z[k][n][t]; ok(v) {
					num += w[k] * v
					den += math.Abs(w[k])
				}
			}
			if den >= MinCoverage*total-1e-12 {
				out[n][t] = num / den
			}
		}
	})
	return out
}

// Fixed 让每天都用同一组权重。
func Fixed(w map[string]float64) func(int) map[string]float64 {
	return func(int) map[string]float64 { return w }
}
