package factor

import "math"

// 标签取不到的原因。
const (
	LabelOK       = iota
	LabelNoBuy    // 买入日停牌或开盘涨停，买不进
	LabelNoExit   // 顺延用尽或数据结束仍卖不出
	LabelNoSignal // 数据末尾，没有买入日
)

// Label 是可成交收益标签：t 日收盘出信号，t+1 开盘买，t+1+H 开盘卖，卖不出就顺延。
type Label struct {
	H int
	// Y 是扣费前收益，买不进或卖不出为 NaN。买不进只能在撮合时发现，不得提前用来筛候选。
	Y      Matrix
	Status [][]uint8
	// Mature[t] 是 t 日信号的全部标签都已兑现的下标。s 日收盘后只能使用 Mature[t] ≤ s 的 IC。
	Mature []int
	// Deferred 是因跌停或停牌顺延过的笔数。
	Deferred int
}

// OpenToOpen 建标签。h 为计划持有的交易日数（1 即 t+1 买、t+2 卖），maxRoll 为卖出最多尝试的天数。
func OpenToOpen(p *Panel, h, maxRoll int) *Label {
	N, T := len(p.Symbols), len(p.Days)
	l := &Label{H: h, Y: NewMatrix(N, T), Status: make([][]uint8, N), Mature: make([]int, T)}
	def := make([]int, N)
	for t := range l.Mature {
		l.Mature[t] = t + h + maxRoll // 最晚的可能卖出日，用上界可免去逐日追踪
	}
	parallel(N, func(n int) {
		l.Status[n] = make([]uint8, T)
		adj := p.adjFactor(n)
		for t := 0; t < T; t++ {
			b := t + 1
			if b+h >= T {
				l.Status[n][t] = LabelNoSignal
				continue
			}
			if !p.CanBuyOpen(n, b) {
				l.Status[n][t] = LabelNoBuy
				continue
			}
			l.Status[n][t] = LabelNoExit
			for k := b + h; k < min(T, b+h+maxRoll); k++ {
				if p.CanSellOpen(n, k) {
					l.Y[n][t] = p.Open[n][k]*adj[k]/(p.Open[n][b]*adj[b]) - 1
					l.Status[n][t] = LabelOK
					if k > b+h {
						def[n]++
					}
					break
				}
			}
		}
	})
	for _, d := range def {
		l.Deferred += d
	}
	return l
}

// Segments 把下一持有段拆开：day 是 t+1 日内（开→收），night 是 t+1 收盘到 t+2 开盘。
// 只算买得进的股票，与主标签同一批样本。
func Segments(p *Panel) (day, night Matrix) {
	N, T := len(p.Symbols), len(p.Days)
	day, night = NewMatrix(N, T), NewMatrix(N, T)
	parallel(N, func(n int) {
		for t := 0; t+1 < T; t++ {
			if !p.CanBuyOpen(n, t+1) {
				continue
			}
			day[n][t] = p.Intraday(n, t+1)
			if t+2 < T {
				night[n][t] = p.Overnight(n, t+2)
			}
		}
	})
	return day, night
}

// IC 是每日秩相关序列。截面有效股票少于 minN 的日子缺失。
func IC(f, y Matrix, mask [][]bool, minN int) []float64 {
	if len(f) == 0 {
		return nil
	}
	T := len(f[0])
	out := nans(T)
	parallel(T, func(t int) {
		a, b := f.column(t, mask), y.column(t, nil)
		n := 0
		for i := range a {
			if ok(a[i]) && ok(b[i]) {
				n++
			} else {
				a[i], b[i] = math.NaN(), math.NaN()
			}
		}
		if n < minN {
			return
		}
		ra, _ := ranks(a)
		rb, _ := ranks(b)
		x, z := make([]float64, 0, n), make([]float64, 0, n)
		for i := range ra {
			if ok(ra[i]) {
				x, z = append(x, ra[i]), append(z, rb[i])
			}
		}
		out[t] = corr(x, z)
	})
	return out
}
