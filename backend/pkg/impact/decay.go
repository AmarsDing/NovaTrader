package impact

import "math"

// DayEffect 是事件后第 Day 个交易日（从 1 起）的平均超额收益，已按事件方向对齐（利空乘以 −1）。
type DayEffect struct {
	Day  int
	Mean float64
	SE   float64
}

// DecayFit 是反应曲线 CAR(h) = A·(1 − 2^(−h/H)) 的拟合结果；Reversal 为真时另减一项 B·(1 − 2^(−h/H2))。
type DecayFit struct {
	A        float64  `json:"amplitude"`
	HalfLife *float64 `json:"half_life_days"` // 交易日；nil 表示持续时间不确定
	Lo       *float64 `json:"half_life_lo"`
	Hi       *float64 `json:"half_life_hi"`
	Reversal bool     `json:"reversal"`
	B        float64  `json:"reversal_amplitude,omitempty"`
	H2       float64  `json:"reversal_half_life,omitempty"`
	Reason   string   `json:"reason,omitempty"`
}

const (
	minHalfLife = 0.25
	maxHalfLife = 60.0
	// 置信区间上下限之比超过这个数，就不给单一半衰期。
	maxHalfLifeRatio = 4.0
	reversalMinDates = 60
)

func share(day int, h float64) float64 {
	return math.Exp2(-float64(day-1)/h) - math.Exp2(-float64(day)/h)
}

// FitDecay 拟合半衰期。用逐日收益而不是累计收益：累计值的误差前后相关，直接拟合会低估不确定性。
// dates 是独立事件日期数，不足 60 时不拟合反转项。
func FitDecay(days []DayEffect, dates int) DecayFit {
	pts := make([]DayEffect, 0, len(days))
	for _, d := range days {
		if d.Day >= 1 && d.SE > 0 && finite(d.Mean) {
			pts = append(pts, d)
		}
	}
	if len(pts) < 5 {
		return DecayFit{Reason: "逐日收益不足 5 天，无法估计持续时间"}
	}
	type cand struct{ h, a, sse float64 }
	fitOne := func(h float64) cand {
		var xx, xy float64
		for _, p := range pts {
			x := share(p.Day, h)
			w := 1 / (p.SE * p.SE)
			xx += w * x * x
			xy += w * x * p.Mean
		}
		a, sse := xy/xx, 0.0
		for _, p := range pts {
			e := (p.Mean - a*share(p.Day, h)) / p.SE
			sse += e * e
		}
		return cand{h, a, sse}
	}
	const steps = 240
	grid := make([]cand, 0, steps+1)
	best := cand{sse: math.Inf(1)}
	null := 0.0
	for _, p := range pts {
		null += p.Mean * p.Mean / (p.SE * p.SE)
	}
	for i := 0; i <= steps; i++ {
		c := fitOne(minHalfLife * math.Pow(maxHalfLife/minHalfLife, float64(i)/steps))
		grid = append(grid, c)
		if c.sse < best.sse {
			best = c
		}
	}
	out := DecayFit{A: best.a}
	// 相对「没有影响」的改善，2 个参数的 5% 临界值约 6。没有影响就谈不上半衰期。
	if null-best.sse < 6 {
		out.Reason = "影响本身不显著，不估计持续时间"
		return out
	}
	lo, hi := math.Inf(1), 0.0
	for _, c := range grid {
		if c.sse-best.sse <= 1.642 { // χ²(1) 的 80% 分位
			lo, hi = math.Min(lo, c.h), math.Max(hi, c.h)
		}
	}
	out.Lo, out.Hi = ptr(lo), ptr(hi)
	if hi/lo > maxHalfLifeRatio || hi >= maxHalfLife*0.99 {
		out.Reason = "持续时间不确定（区间上下限相差 4 倍以上）"
	} else {
		out.HalfLife = ptr(best.h)
	}
	if dates >= reversalMinDates && len(pts) >= 10 {
		out.fitReversal(pts, best.sse)
	}
	return out
}

func (f *DecayFit) fitReversal(pts []DayEffect, oneSSE float64) {
	bestSSE := oneSSE
	for h1 := minHalfLife; h1 <= 10; h1 *= 1.25 {
		for h2 := h1 * 2; h2 <= maxHalfLife; h2 *= 1.25 {
			var x11, x12, x22, y1, y2 float64
			for _, p := range pts {
				w := 1 / (p.SE * p.SE)
				a, b := share(p.Day, h1), -share(p.Day, h2)
				x11 += w * a * a
				x12 += w * a * b
				x22 += w * b * b
				y1 += w * a * p.Mean
				y2 += w * b * p.Mean
			}
			det := x11*x22 - x12*x12
			if det <= 1e-12*x11*x22 {
				continue
			}
			A, B := (y1*x22-y2*x12)/det, (y2*x11-y1*x12)/det
			if A*B <= 0 {
				continue // 反转项必须与主项方向相反（公式里已带负号）
			}
			sse := 0.0
			for _, p := range pts {
				e := (p.Mean - A*share(p.Day, h1) + B*share(p.Day, h2)) / p.SE
				sse += e * e
			}
			// 多两个参数，另外还在网格上挑过，门槛放到 9。
			if oneSSE-sse > 9 && sse < bestSSE {
				bestSSE = sse
				f.Reversal, f.A, f.B, f.H2 = true, A, B, h2
				f.HalfLife = ptr(h1)
				f.Reason = "先涨后回吐：冲高部分不能当成持续影响"
			}
		}
	}
}

// RemainingShare 返回经过 elapsed 个交易日后，窗口 horizon 内还剩多少比例没有兑现。
func (f DecayFit) RemainingShare(elapsed, horizon float64) float64 {
	if f.HalfLife == nil {
		return linearRemaining(elapsed, horizon)
	}
	if f.Reversal {
		total := f.A*(1-math.Exp2(-horizon / *f.HalfLife)) - f.B*(1-math.Exp2(-horizon/f.H2))
		done := f.A*(1-math.Exp2(-elapsed / *f.HalfLife)) - f.B*(1-math.Exp2(-elapsed/f.H2))
		// 冲高和回吐几乎抵消时比值没有意义，退回按时间线性递减。
		if math.Abs(total) < 0.1*math.Abs(f.A) {
			return linearRemaining(elapsed, horizon)
		}
		// 可以为负：已经冲过头，剩下的是回吐。
		return clamp((total-done)/total, -2, 2)
	}
	return RemainingShare(elapsed, *f.HalfLife, horizon)
}

func linearRemaining(elapsed, horizon float64) float64 {
	if horizon <= 0 {
		return 0
	}
	return clamp(1-elapsed/horizon, 0, 1)
}

// RemainingShare 是单一半衰期下的剩余比例，窗口结束时为 0。
func RemainingShare(elapsed, halfLife, horizon float64) float64 {
	if elapsed <= 0 {
		return 1
	}
	if halfLife <= 0 || elapsed >= horizon {
		return 0
	}
	end := math.Exp2(-horizon / halfLife)
	return clamp((math.Exp2(-elapsed/halfLife)-end)/(1-end), 0, 1)
}

// MeanDaily 把多次事件研究的逐日收益按事件方向对齐后求平均，标准误按日期聚合。
func MeanDaily(results []StudyResult, directions []float64, maxDays int) []DayEffect {
	var out []DayEffect
	for d := 0; d < maxDays; d++ {
		byDate := map[int][]float64{}
		for i, r := range results {
			if d >= len(r.Daily) || !r.DailyOK[d] || i >= len(directions) || directions[i] == 0 {
				continue
			}
			k := dayKey(r.Day0)
			byDate[k] = append(byDate[k], r.Daily[d]*sign(directions[i]))
		}
		if len(byDate) < 5 {
			continue
		}
		means := make([]float64, 0, len(byDate))
		for _, v := range byDate {
			s := 0.0
			for _, x := range v {
				s += x
			}
			means = append(means, s/float64(len(v)))
		}
		m, v := 0.0, 0.0
		for _, x := range means {
			m += x
		}
		m /= float64(len(means))
		for _, x := range means {
			v += (x - m) * (x - m)
		}
		v /= float64(len(means) - 1)
		if v <= 0 {
			continue
		}
		out = append(out, DayEffect{Day: d + 1, Mean: m, SE: math.Sqrt(v / float64(len(means)))})
	}
	return out
}
