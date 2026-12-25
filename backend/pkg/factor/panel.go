// Package factor 是日线截面因子的纯计算包：因子、截面标准化与中性化、可成交标签、分段 IC、
// 收缩 ICIR 合成、版本化权重表和带约束的组合模拟。只用标准库，不连数据库、不读时钟。
//
// 两条纪律：
//   - 没取到 ≠ 0：缺失一律是 NaN，不参与统计；整列输入缺失时因子不产出，用代理时在 Values.Proxy 注明。
//   - 不看未来：t 日的因子只用 ≤t 的数据，t 日的合成权重只用在 t 日收盘前已经兑现的标签。
package factor

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"time"
)

// Matrix 是 [股票][交易日] 的取值，缺失为 NaN。
type Matrix [][]float64

// NewMatrix 建一张全缺失的表。
func NewMatrix(n, t int) Matrix {
	buf := make([]float64, n*t)
	for i := range buf {
		buf[i] = math.NaN()
	}
	m := make(Matrix, n)
	for i := range m {
		m[i] = buf[i*t : (i+1)*t : (i+1)*t]
	}
	return m
}

// Panel 是一段日线面板。价格均为不复权价，复权靠 PreClose（交易所除权参考价）完成。
// 停牌、未上市、未取到的格子全部是 NaN。
type Panel struct {
	Days    []time.Time
	Symbols []string

	Open, High, Low, Close Matrix
	PreClose               Matrix // 除权后的前收；缺失时当日收益按缺失处理
	Amount                 Matrix // 成交额，元

	// 以下可选，没有就留 nil。
	Turnover Matrix // 换手率，小数
	FloatMV  Matrix // 流通市值，元
	UpLimit  Matrix // 当日涨停价；NaN 表示不设或未知
	DnLimit  Matrix

	// Group 是中性化用的分组（行业最好；没有行业时可放板块），GroupKind 说明放的是什么。
	Group     []string
	GroupKind string
	// AmountEstimated 为真表示成交额由 量×收盘价 估算，不是交易所口径。
	AmountEstimated bool
	// EndIdx 是已退市股票最后一根 K 线的下标，仍在交易的为 -1。只用于持仓结清，不参与选股。
	EndIdx []int
}

var errShape = errors.New("factor: panel shape mismatch")

// Check 校验形状。
func (p *Panel) Check() error {
	n, t := len(p.Symbols), len(p.Days)
	if n == 0 || t == 0 {
		return fmt.Errorf("%w: empty panel", errShape)
	}
	for i := 1; i < t; i++ {
		if !p.Days[i].After(p.Days[i-1]) {
			return fmt.Errorf("factor: days must be strictly increasing at %d", i)
		}
	}
	for name, m := range map[string]Matrix{"open": p.Open, "high": p.High, "low": p.Low, "close": p.Close, "preclose": p.PreClose, "amount": p.Amount} {
		if len(m) != n {
			return fmt.Errorf("%w: %s", errShape, name)
		}
	}
	for name, m := range map[string]Matrix{"open": p.Open, "high": p.High, "low": p.Low, "close": p.Close, "preclose": p.PreClose, "amount": p.Amount,
		"turnover": p.Turnover, "float_mv": p.FloatMV, "up": p.UpLimit, "dn": p.DnLimit} {
		if m == nil {
			continue
		}
		if len(m) != n {
			return fmt.Errorf("%w: %s", errShape, name)
		}
		for i := range m {
			if len(m[i]) != t {
				return fmt.Errorf("%w: %s[%d]", errShape, name, i)
			}
		}
	}
	if p.Group != nil && len(p.Group) != n {
		return fmt.Errorf("%w: group", errShape)
	}
	if p.EndIdx != nil && len(p.EndIdx) != n {
		return fmt.Errorf("%w: end", errShape)
	}
	return nil
}

func ok(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// Traded 表示当天有成交。
func (p *Panel) Traded(n, t int) bool { return p.Open[n][t] > 0 && p.Close[n][t] > 0 }

// Ret 是含除权的当日收益 收盘/前收−1。
func (p *Panel) Ret(n, t int) float64 {
	if pc := p.PreClose[n][t]; pc > 0 && p.Close[n][t] > 0 {
		return p.Close[n][t]/pc - 1
	}
	return math.NaN()
}

// Intraday 是 收盘/开盘−1，Overnight 是 开盘/前收−1。两者复利等于 Ret。
func (p *Panel) Intraday(n, t int) float64 {
	if p.Traded(n, t) {
		return p.Close[n][t]/p.Open[n][t] - 1
	}
	return math.NaN()
}

func (p *Panel) Overnight(n, t int) float64 {
	if pc := p.PreClose[n][t]; pc > 0 && p.Open[n][t] > 0 {
		return p.Open[n][t]/pc - 1
	}
	return math.NaN()
}

const (
	halfTick = 0.005
	// 名称史缺失时识别不出 ST，普通涨跌停价会把 5% 的一字板当成可成交。
	// 全天一个价且涨跌幅不小于 4.5% 的，一律按封死处理。
	oneWordMin = 0.045
)

func (p *Panel) oneWord(n, t int, sign float64) bool {
	return p.High[n][t]-p.Low[n][t] < halfTick/10 && sign*p.Ret(n, t) >= oneWordMin
}

// CanBuyOpen 判断开盘能否买进：停牌、开盘即涨停、一字板都不行。
func (p *Panel) CanBuyOpen(n, t int) bool {
	if !p.Traded(n, t) || p.oneWord(n, t, 1) {
		return false
	}
	return p.UpLimit == nil || !(p.Open[n][t] >= p.UpLimit[n][t]-halfTick)
}

// CanSellOpen 判断开盘能否卖出。
func (p *Panel) CanSellOpen(n, t int) bool {
	if !p.Traded(n, t) || p.oneWord(n, t, -1) {
		return false
	}
	return p.DnLimit == nil || !(p.Open[n][t] <= p.DnLimit[n][t]+halfTick)
}

// adjFactor 是累计后复权因子：同一只股票内 价格×因子 可直接相除得到含分红的收益。
// 前收缺失处沿用上一值，等价于假定那天没有除权。
func (p *Panel) adjFactor(n int) []float64 {
	out := make([]float64, len(p.Days))
	f, last := 1.0, math.NaN()
	for t := range out {
		if c := p.Close[n][t]; c > 0 {
			if pc := p.PreClose[n][t]; last > 0 && pc > 0 {
				f *= last / pc
			}
			last = c
		}
		out[t] = f
	}
	return out
}

// parallel 把 0..n-1 分给 Workers 个协程。各下标互不写同一处，结果与并发数无关。
func parallel(n int, fn func(i int)) {
	w := Workers
	if w < 1 {
		w = 1
	}
	var wg sync.WaitGroup
	for k := 0; k < w; k++ {
		wg.Add(1)
		go func(k int) {
			defer wg.Done()
			for i := k; i < n; i += w {
				fn(i)
			}
		}(k)
	}
	wg.Wait()
}

// Workers 是计算并发数。
var Workers = 2
