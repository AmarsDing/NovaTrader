package backtest

import (
	"math"
	"math/rand"
	"sort"
)

// MonteCarloResult 是 Politis-Romano 平稳循环分块重采样（Stationary Circular Block Bootstrap）的分位数与尾部风险。
// 保持纯值类型字段（无切片/指针），以保证结构体可比较（同种子确定性比对）。
type MonteCarloResult struct {
	Runs           int     `json:"runs"`
	Block          int     `json:"block"`
	Method         string  `json:"method,omitempty"`
	ReturnP2_5     float64 `json:"return_p2_5"`
	ReturnP5       float64 `json:"return_p5"`
	ReturnP50      float64 `json:"return_p50"`
	ReturnP95      float64 `json:"return_p95"`
	ReturnP97_5    float64 `json:"return_p97_5"`
	DrawdownP2_5   float64 `json:"drawdown_p2_5"`
	DrawdownP5     float64 `json:"drawdown_p5"`
	DrawdownP50    float64 `json:"drawdown_p50"`
	DrawdownP95    float64 `json:"drawdown_p95"`
	DrawdownP97_5  float64 `json:"drawdown_p97_5"`
	DrawdownP99    float64 `json:"drawdown_p99"`
	DrawdownCVaR95 float64 `json:"drawdown_cvar95"`
	LossProb       float64 `json:"loss_prob"`
	DDThreshold    float64 `json:"dd_threshold"`
	DDBreach       float64 `json:"dd_breach"`
}

// MonteCarlo 采用 Politis-Romano (1994) 平稳循环分块重采样：
// 块长服从几何分布 Geom(p = 1/block)，块内按循环下标 (idx+1)%n 推进以消除边界偏差；
// 分位数采用线性插值，并输出 95% CI [P2.5, P97.5]、P99 极端回撤与回撤 CVaR95（Expected Shortfall）。
func MonteCarlo(initial float64, equity []EquityPoint, runs, block int, seed int64, ddThreshold float64) *MonteCarloResult {
	rets := dailyReturns(initial, equity)
	n := len(rets)
	if n == 0 || runs <= 0 {
		return nil
	}
	if block <= 0 {
		block = 5
	}
	if block > n {
		block = n
	}
	pRestart := 1.0 / float64(block)
	rng := rand.New(rand.NewSource(seed))
	totals := make([]float64, runs)
	dds := make([]float64, runs)
	loss, breach := 0, 0
	for r := 0; r < runs; r++ {
		eq, peak, dd := 1.0, 1.0, 0.0
		idx := rng.Intn(n)
		for step := 0; step < n; step++ {
			if step > 0 {
				if rng.Float64() < pRestart {
					idx = rng.Intn(n)
				} else {
					idx = (idx + 1) % n
				}
			}
			eq *= 1 + rets[idx]
			if eq > peak {
				peak = eq
			}
			if peak > 0 {
				if d := (peak - eq) / peak; d > dd {
					dd = d
				}
			}
		}
		totals[r], dds[r] = eq-1, dd
		if eq < 1 {
			loss++
		}
		if ddThreshold > 0 && dd > ddThreshold {
			breach++
		}
	}
	sort.Float64s(totals)
	sort.Float64s(dds)
	return &MonteCarloResult{
		Runs:           runs,
		Block:          block,
		Method:         "stationary_circular",
		ReturnP2_5:     interpQuantile(totals, 0.025),
		ReturnP5:       interpQuantile(totals, 0.05),
		ReturnP50:      interpQuantile(totals, 0.50),
		ReturnP95:      interpQuantile(totals, 0.95),
		ReturnP97_5:    interpQuantile(totals, 0.975),
		DrawdownP2_5:   interpQuantile(dds, 0.025),
		DrawdownP5:     interpQuantile(dds, 0.05),
		DrawdownP50:    interpQuantile(dds, 0.50),
		DrawdownP95:    interpQuantile(dds, 0.95),
		DrawdownP97_5:  interpQuantile(dds, 0.975),
		DrawdownP99:    interpQuantile(dds, 0.99),
		DrawdownCVaR95: upperTailMean(dds, 0.05),
		LossProb:       float64(loss) / float64(runs),
		DDThreshold:    ddThreshold,
		DDBreach:       float64(breach) / float64(runs),
	}
}

// interpQuantile 对已升序排列的样本计算线性插值分位数（Type 7，与 NumPy / R 默认一致）。
func interpQuantile(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n == 1 || p <= 0 {
		return sorted[0]
	}
	if p >= 1 {
		return sorted[n-1]
	}
	pos := p * float64(n-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	frac := pos - float64(lo)
	return sorted[lo]*(1-frac) + sorted[hi]*frac
}

// upperTailMean 计算升序样本最差 alpha 上尾均值（Acerbi-Tasche Expected Shortfall，适用于正向回撤）。
func upperTailMean(sorted []float64, alpha float64) float64 {
	n := len(sorted)
	if n == 0 || alpha <= 0 {
		return 0
	}
	if alpha >= 1 {
		sum := 0.0
		for _, v := range sorted {
			sum += v
		}
		return sum / float64(n)
	}
	aN := alpha * float64(n)
	k := int(math.Floor(aN))
	frac := aN - float64(k)
	sum := 0.0
	for i := 0; i < k; i++ {
		sum += sorted[n-1-i]
	}
	if frac > 0 && k < n {
		sum += frac * sorted[n-1-k]
	}
	return sum / aN
}
