package rules

import (
	"math"
	"time"

	"server/pkg/ashare"
)

const eps = 1e-9

// MA 是最近 n 根收盘价的简单平均。根数不足时 ok 为假。
func MA(bars []Bar, n int) (float64, bool) {
	if n <= 0 || len(bars) < n {
		return 0, false
	}
	sum := 0.0
	for _, b := range bars[len(bars)-n:] {
		sum += b.Close
	}
	return sum / float64(n), true
}

// ATR 是最近 n 根真实波幅的简单平均，与通达信 ATR 同口径。需要 n+1 根日线。
func ATR(bars []Bar, n int) (float64, bool) {
	if n <= 0 || len(bars) < n+1 {
		return 0, false
	}
	sum := 0.0
	for i := len(bars) - n; i < len(bars); i++ {
		prev := bars[i-1].Close
		b := bars[i]
		tr := math.Max(b.High-b.Low, math.Max(math.Abs(b.High-prev), math.Abs(b.Low-prev)))
		sum += tr
	}
	return sum / float64(n), true
}

// avg 对 bars[from:to] 取平均。区间越界或为空时 ok 为假。
func avg(bars []Bar, from, to int, f func(Bar) float64) (float64, bool) {
	if from < 0 || to > len(bars) || from >= to {
		return 0, false
	}
	sum := 0.0
	for _, b := range bars[from:to] {
		sum += f(b)
	}
	return sum / float64(to-from), true
}

func amountOf(b Bar) float64 { return b.Amount }

// volumeOf 按复权系数折算股数，送转前后的量才可比（10 送 10 前的 1 股 = 之后的 2 股）。
func volumeOf(b Bar) float64 { return float64(b.Volume) / b.adj() }

// limits 返回 day 当天以 prev 为基准的涨停价和跌停价。幅度按当天的交易规则取，回测不会用到今天的规则。
func limits(symbol string, st bool, prev float64, day time.Time) (up, down float64, err error) {
	ratio, err := ashare.RatioOn(symbol, st, day)
	if err != nil {
		return 0, 0, err
	}
	up, down = ashare.Limit(prev, ratio)
	return up, down, nil
}

// todayLimits 是快照决策日的涨跌停价。
func todayLimits(s Snapshot) (up, down float64, err error) {
	return limits(s.Symbol, s.ST, s.PrevClose(), s.AsOf)
}

// dayLimit 判断 bars[i] 是否触及或收在涨停。i 必须 ≥ 1，用前一根收盘做基准。
// K 线没有时间时按 asOf 的规则算。
func dayLimit(symbol string, st bool, bars []Bar, i int, asOf time.Time) (touched, sealed bool) {
	if i < 1 || i >= len(bars) {
		return false, false
	}
	up, ok := barLimitUp(symbol, st, bars, i, asOf)
	if !ok {
		return false, false
	}
	b := bars[i]
	return b.px(b.High) >= up-eps, b.px(b.Close) >= up-eps
}

// barLimitUp 返回 bars[i] 当天原始价口径的涨停价。前收先换到当天口径并取整到分，
// 等同交易所的除权参考价；直接拿复权后的浮点价比较会有约一半的真涨停差一分判不出来。
func barLimitUp(symbol string, st bool, bars []Bar, i int, asOf time.Time) (float64, bool) {
	if i < 1 || i >= len(bars) {
		return 0, false
	}
	day := bars[i].Time
	if day.IsZero() {
		day = asOf
	}
	ref := roundCent(bars[i-1].Close / bars[i].adj())
	up, _, err := limits(symbol, st, ref, day)
	return up, err == nil && up > 0
}

// sealedCount 数 s.Bars[from:to] 里收盘涨停的根数。
func sealedCount(s Snapshot, from, to int) int {
	if from < 1 {
		from = 1
	}
	if to > len(s.Bars) {
		to = len(s.Bars)
	}
	n := 0
	for i := from; i < to; i++ {
		if _, sealed := dayLimit(s.Symbol, s.ST, s.Bars, i, s.AsOf); sealed {
			n++
		}
	}
	return n
}

// EMA 返回最近收盘序列的 n 周期指数移动平均。根数不足 n 时 ok 为假。
func EMA(bars []Bar, n int) (float64, bool) {
	if n <= 0 || len(bars) < n {
		return 0, false
	}
	k := 2.0 / float64(n+1)
	ema := 0.0
	for i := 0; i < n; i++ {
		ema += bars[i].Close
	}
	ema /= float64(n)
	for i := n; i < len(bars); i++ {
		ema = bars[i].Close*k + ema*(1-k)
	}
	return ema, true
}

// RSI 返回 Wilder 平滑口径的 n 周期相对强弱指标（0..100）。至少需要 n+1 根日线。
func RSI(bars []Bar, n int) (float64, bool) {
	if n <= 0 || len(bars) < n+1 {
		return 0, false
	}
	avgGain, avgLoss := 0.0, 0.0
	for i := 1; i <= n; i++ {
		diff := bars[i].Close - bars[i-1].Close
		if diff > 0 {
			avgGain += diff
		} else if diff < 0 {
			avgLoss -= diff
		}
	}
	avgGain /= float64(n)
	avgLoss /= float64(n)
	for i := n + 1; i < len(bars); i++ {
		diff := bars[i].Close - bars[i-1].Close
		var g, l float64
		if diff > 0 {
			g = diff
		} else if diff < 0 {
			l = -diff
		}
		avgGain = (avgGain*float64(n-1) + g) / float64(n)
		avgLoss = (avgLoss*float64(n-1) + l) / float64(n)
	}
	if avgGain == 0 && avgLoss == 0 {
		return 50, true
	}
	if avgLoss == 0 {
		return 100, true
	}
	rs := avgGain / avgLoss
	return 100 - 100/(1+rs), true
}

// LimitUpCount 返回最近 n 根已收盘日线中收盘涨停的次数。数据不足 n+1 根时返回 false（「没取到≠0」）。
func LimitUpCount(s Snapshot, n int) (int, bool) {
	if n <= 0 || len(s.Bars) < n+1 {
		return 0, false
	}
	from := len(s.Bars) - n
	return sealedCount(s, from, len(s.Bars)), true
}

// LimitStreak 返回截至昨日的连续收盘涨停天数（0 表示昨日未封涨停）。数据不足 2 根返回 false。
func LimitStreak(s Snapshot) (int, bool) {
	if len(s.Bars) < 2 {
		return 0, false
	}
	streak := 0
	for i := len(s.Bars) - 1; i >= 1; i-- {
		_, sealed := dayLimit(s.Symbol, s.ST, s.Bars, i, s.AsOf)
		if !sealed {
			break
		}
		streak++
	}
	return streak, true
}
