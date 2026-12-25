package factor

import (
	"fmt"
	"math"
	"sort"
)

// PortfolioRule 是净多头组合的规则。t 日收盘出分，t+1 开盘成交。
type PortfolioRule struct {
	N         int     // 持仓只数；0 表示持有全部可选股票（等权市场基准）
	Buffer    float64 // 换手缓冲：原持仓排名在 N×Buffer 以内就继续拿，≥1
	Every     int     // 调仓间隔，交易日
	Offset    int     // 首个调仓日的相位，用来检验结果是否依赖起始日
	Band      float64 // 单只市值偏离目标超过这个比例才再平衡
	Capital   float64
	MaxADV    float64 // 单笔成交额上限占近 20 日日均成交额的比例，0 表示不限
	Lot       int     // 每手股数，0 表示不取整
	CostRound float64 // 往返成本，小数；买卖各扣一半
	Recovery  float64 // 退市时按最后收盘价收回的比例
}

// expStep 是触发总仓位调整的最小变化。
const expStep = 0.1

// DefaultPortfolio 是评测前写死的默认规则。
func DefaultPortfolio() PortfolioRule {
	return PortfolioRule{N: 30, Buffer: 2, Every: 5, Band: 0.4, Capital: 1e7, MaxADV: 0.05, Lot: 100, CostRound: 0.004}
}

// Sim 是组合模拟结果，日期下标与面板一致，从 From 日开始。
type Sim struct {
	From int
	Ret  []float64 // 扣费后的日收益，下标 0 对应 Days[From]
	// Turnover 是当日 (买入额+卖出额)/2 ÷ 前一日净值。
	Turnover []float64
	Exposure []float64 // 收盘时股票市值占净值
	Holdings []int
	// 逐日笔数：计划买入、买不进（涨停、停牌、一字板）、计划卖出、因跌停或停牌没卖出。
	BuyPlanned, BuyBlocked, SellPlanned, SellBlocked []int
	// Capped 是因单票成交额上限被削减的买单数。
	Capped int
	// Delisted 是持有到退市、按 Recovery 结清的只数。
	Delisted int
}

type position struct {
	val  float64 // 市值
	last float64 // 最近收盘价，用于前收缺失时
	sell bool    // 已决定卖出但还没卖掉
}

// Simulate 模拟组合。score 是 [股票][日] 的分数，exposure 可为 nil（满仓），取值 0..1，
// 用的是 t 日收盘后已知的值，在 t+1 开盘生效。from 是第一个可以出信号的下标，收益从 from+1 开始计。
func Simulate(p *Panel, score Matrix, in [][]bool, adv Matrix, exposure []float64, from, to int, r PortfolioRule) (*Sim, error) {
	T := len(p.Days)
	if from < 0 || to >= T || from+1 > to {
		return nil, fmt.Errorf("factor: bad range %d..%d of %d days", from, to, T)
	}
	if r.Every < 1 || r.Buffer < 1 || r.Capital <= 0 || r.N < 0 {
		return nil, fmt.Errorf("factor: bad portfolio rule %+v", r)
	}
	s := &Sim{From: from + 1}
	cash, nav := r.Capital, r.Capital
	hold := map[int]*position{}
	var target map[int]float64 // 待执行的目标权重，nil 表示今天没有新目标
	lastExp, exact := 1.0, false
	side := r.CostRound / 2

	for t := from; t <= to; t++ {
		if t > from {
			prev := nav
			for _, c := range []*[]int{&s.BuyPlanned, &s.BuyBlocked, &s.SellPlanned, &s.SellBlocked} {
				*c = append(*c, 0)
			}
			today := t - from - 1
			traded := 0.0
			order := sortedKeys(hold)
			// 开盘估值。
			for _, n := range order {
				h := hold[n]
				if p.EndIdx != nil && p.EndIdx[n] >= 0 && t > p.EndIdx[n] {
					cash += h.val * r.Recovery
					s.Delisted++
					delete(hold, n)
					continue
				}
				if o := p.Open[n][t]; o > 0 {
					ref := p.PreClose[n][t]
					if !(ref > 0) {
						ref = h.last
					}
					h.val *= o / ref
				}
			}
			order = sortedKeys(hold)
			equity := cash
			for _, n := range order {
				equity += hold[n].val
			}
			band := r.Band
			if exact {
				band, exact = 0, false
			}
			// 先卖后买。
			sellOne := func(h *position, amount float64) {
				h.val -= amount
				cash += amount * (1 - side)
				traded += amount
			}
			for _, n := range order {
				h := hold[n]
				if target != nil {
					h.sell = target[n] <= 0
				}
				if h.sell {
					s.SellPlanned[today]++
					if !p.CanSellOpen(n, t) {
						s.SellBlocked[today]++
						continue
					}
					sellOne(h, h.val)
					delete(hold, n)
					continue
				}
				if target != nil && h.val > equity*target[n]*(1+band) && p.CanSellOpen(n, t) {
					sellOne(h, h.val-equity*target[n])
				}
			}
			if target != nil {
				type buy struct {
					n      int
					amount float64
				}
				var buys []buy
				need := 0.0
				for _, n := range sortedKeys(target) {
					want, have := equity*target[n], 0.0
					if h := hold[n]; h != nil {
						have = h.val
					}
					if want <= 0 || have > want*(1-band) {
						continue
					}
					s.BuyPlanned[today]++
					// 涨停买不进的钱留作现金，等下次调仓；不换成别的股票，免得用到开盘后的信息挑票。
					if !p.CanBuyOpen(n, t) {
						s.BuyBlocked[today]++
						continue
					}
					amt := want - have
					if r.MaxADV > 0 {
						if lim := r.MaxADV * adv[n][t-1]; !(amt <= lim) {
							amt = lim
							s.Capped++
						}
					}
					if !(amt > 0) {
						continue
					}
					buys = append(buys, buy{n, amt})
					need += amt * (1 + side)
				}
				k := 1.0
				if need > cash {
					k = math.Max(0, cash/need)
				}
				for _, b := range buys {
					amt := b.amount * k
					if r.Lot > 0 {
						lot := float64(r.Lot) * p.Open[b.n][t]
						amt = math.Floor(amt/lot) * lot
					}
					if amt <= 0 {
						continue
					}
					cash -= amt * (1 + side)
					traded += amt
					h := hold[b.n]
					if h == nil {
						h = &position{}
						hold[b.n] = h
					}
					h.val += amt
				}
				target = nil
			}
			// 收盘估值。
			nav = cash
			gross := 0.0
			for _, n := range sortedKeys(hold) {
				h := hold[n]
				if p.Traded(n, t) {
					h.val *= p.Close[n][t] / p.Open[n][t]
					h.last = p.Close[n][t]
				}
				gross += h.val
			}
			nav += gross
			s.Ret = append(s.Ret, nav/prev-1)
			s.Turnover = append(s.Turnover, traded/2/prev)
			s.Exposure = append(s.Exposure, gross/nav)
			s.Holdings = append(s.Holdings, len(hold))
		}
		if t == to {
			break
		}
		e := 1.0
		if exposure != nil && ok(exposure[t]) {
			e = math.Max(0, math.Min(1, exposure[t]))
		}
		if (t-from-r.Offset)%r.Every != 0 || t-from < r.Offset {
			// 仓位闸门收紧时不等下次调仓：只按比例缩放现有持仓，不换票。放松等到下次调仓。
			if e < lastExp-expStep && len(hold) > 0 {
				target, exact = map[int]float64{}, true
				for n, h := range hold {
					if !h.sell {
						target[n] = h.val / nav * e / lastExp
					}
				}
				lastExp = e
			}
			continue
		}
		// 总仓位变了就把每只都调到目标，否则缩小的那点仓位会被 Band 吞掉。
		exact = math.Abs(e-lastExp) > expStep
		lastExp = e
		target = pick(score.column(t, in), hold, r, e)
	}
	return s, nil
}

// pick 选出目标权重：原持仓排名在缓冲带内的留下，空位按排名补足。
func pick(col []float64, hold map[int]*position, r PortfolioRule, exposure float64) map[int]float64 {
	idx := make([]int, 0, len(col))
	for n, v := range col {
		if ok(v) {
			idx = append(idx, n)
		}
	}
	sort.Slice(idx, func(i, j int) bool {
		if col[idx[i]] != col[idx[j]] {
			return col[idx[i]] > col[idx[j]]
		}
		return idx[i] < idx[j]
	})
	out := map[int]float64{}
	size := r.N
	if size == 0 {
		size = len(idx)
	}
	if len(idx) == 0 || size == 0 {
		return out
	}
	w := exposure / float64(size)
	if w <= 0 {
		return out
	}
	keep := int(float64(size) * r.Buffer)
	for i := 0; i < len(idx) && i < keep && len(out) < size; i++ {
		if hold[idx[i]] != nil {
			out[idx[i]] = w
		}
	}
	for i := 0; i < len(idx) && len(out) < size; i++ {
		out[idx[i]] = w
	}
	return out
}

func sortedKeys[V any](m map[int]V) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Ints(out)
	return out
}
