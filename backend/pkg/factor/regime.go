package factor

import (
	"math"
	"sort"
)

// Market 是用面板自算的市场状态，t 日的值只用 ≤t 的数据。
type Market struct {
	Ret     []float64 // 可选股票等权日收益
	Vol     []float64 // 近 20 日年化波动
	Breadth []float64 // 收盘价在自身 60 日均线之上的股票占比
}

// MarketState 计算市场状态。当日收益按前一日的可选名单计算，
// 否则“今天能进池”本身就含有今天的涨跌。
func MarketState(p *Panel, in [][]bool) Market {
	N, T := len(p.Symbols), len(p.Days)
	above := NewMatrix(N, T)
	parallel(N, func(n int) {
		adj := p.adjFactor(n)
		c := nans(T)
		for t := range c {
			if p.Close[n][t] > 0 {
				c[t] = p.Close[n][t] * adj[t]
			}
		}
		ma := roll(60, 40, c, mean)
		for t := range c {
			if ok(ma[t]) && ok(c[t]) {
				above[n][t] = 0
				if c[t] > ma[t] {
					above[n][t] = 1
				}
			}
		}
	})
	m := Market{Ret: nans(T), Breadth: nans(T)}
	for t := 0; t < T; t++ {
		sum, cnt, up, tot := 0.0, 0, 0.0, 0
		for n := 0; n < N; n++ {
			if t > 0 && in[n][t-1] {
				if r := p.Ret(n, t); ok(r) {
					sum += r
					cnt++
				}
			}
			if in[n][t] && ok(above[n][t]) {
				up += above[n][t]
				tot++
			}
		}
		if cnt >= MinCross {
			m.Ret[t] = sum / float64(cnt)
		}
		if tot >= MinCross {
			m.Breadth[t] = up / float64(tot)
		}
	}
	m.Vol = roll(win, minWin, m.Ret, std)
	for t := range m.Vol {
		m.Vol[t] *= math.Sqrt(AnnualDays)
	}
	return m
}

// GateVol 按波动目标给总仓位：波动高于 target 时等比例降仓，不加杠杆。
func (m Market) GateVol(target float64) []float64 {
	out := make([]float64, len(m.Vol))
	for t, v := range m.Vol {
		out[t] = 1
		if v > target {
			out[t] = target / v
		}
	}
	return out
}

// GateBreadth 在 60 日均线之上的股票占比低于 low 时降到 cut，回到 high 以上才恢复。
// 两条线之间保持原状，避免来回切换。
func (m Market) GateBreadth(low, high, cut float64) []float64 {
	out := make([]float64, len(m.Breadth))
	cur := 1.0
	for t, b := range m.Breadth {
		if ok(b) {
			if b < low {
				cur = cut
			} else if b > high {
				cur = 1
			}
		}
		out[t] = cur
	}
	return out
}

// GateVolRank 在当前波动处于过去 window 日的 hi 分位以上时降到 cut。历史不足半个窗口时不动。
func (m Market) GateVolRank(window int, hi, cut float64) []float64 {
	out := make([]float64, len(m.Vol))
	for t := range out {
		out[t] = 1
		v := finite(m.Vol[max(0, t-window+1) : t+1])
		if len(v) < window/2 || !ok(m.Vol[t]) {
			continue
		}
		sort.Float64s(v)
		if float64(sort.SearchFloat64s(v, m.Vol[t]))/float64(len(v)) >= hi {
			out[t] = cut
		}
	}
	return out
}

// MinGate 逐日取各闸门的最小值。
func MinGate(gates ...[]float64) []float64 {
	out := append([]float64(nil), gates[0]...)
	for _, g := range gates[1:] {
		for t := range out {
			out[t] = math.Min(out[t], g[t])
		}
	}
	return out
}
