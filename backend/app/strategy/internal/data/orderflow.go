package data

import (
	"math"
	"time"

	"server/pkg/market"
	"server/pkg/tradecal"
)

const (
	ofiMinObs = 12               // 少于这么多个增量时不给 Z 值
	ofiMaxObs = 60               // 滚动窗口长度
	ofiRecent = 5                // 当前流向取最近几个增量
	ofiMaxGap = 90 * time.Second // 两张盘口相隔更久就不算连续
	ofiClip   = 5.0
)

// bookState 是订单流失衡的滚动状态：上一张盘口的最优档，加上归一化增量窗口。
type bookState struct {
	at             time.Time
	bp, bq, ap, aq float64
	e              []float64
}

// ComputeOrderbookImbalance 由单张五档盘口算加权挂单失衡 OBI ∈ [-1, 1]。
// OBI 是存量，不是流量：一张静态盘口算不出 OFI。缺少有效深度时 ok=false。
func ComputeOrderbookImbalance(bid, ask [][2]float64) (obi float64, ok bool) {
	weights := [5]float64{1.0, 0.8, 0.6, 0.4, 0.2}
	side := func(lv [][2]float64) (sum float64) {
		for i := 0; i < len(lv) && i < len(weights); i++ {
			if lv[i][0] > 0 && lv[i][1] > 0 {
				sum += lv[i][1] * weights[i]
			}
		}
		return sum
	}
	b, a := side(bid), side(ask)
	if b+a <= 0 {
		return 0, false
	}
	return (b - a) / (b + a), true
}

// ObserveBook 按 Cont–Kukanov–Stoikov (2014) 的最优档口径累计订单流失衡：
//
//	e = 1{Pb↑=}·qb − 1{Pb↓=}·qb₋₁ − 1{Pa↓=}·qa + 1{Pa↑=}·qa₋₁
//
// 每个增量除以两张盘口的平均最优档深度，再把最近 5 个的均值除以窗口均方根的标准误得到 z；
// 以 0 为中心，符号即净流向。至少要 12 个相隔不超过 90 秒的增量才返回 ok。
// 单边盘口（封死涨跌停）没有意义，跳过并清空窗口。
func (t *IntradayMicroTracker) ObserveBook(symbol string, at time.Time, bid, ask [][2]float64) (z float64, ok bool) {
	if t == nil || symbol == "" || at.IsZero() {
		return 0, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	bk := &t.state(symbol, at).book
	if len(bid) == 0 || len(ask) == 0 || bid[0][0] <= 0 || ask[0][0] <= 0 || bid[0][1] <= 0 || ask[0][1] <= 0 {
		*bk = bookState{}
		return 0, false
	}
	next := bookState{at: at, bp: bid[0][0], bq: bid[0][1], ap: ask[0][0], aq: ask[0][1], e: bk.e}
	if gap := at.Sub(bk.at); bk.at.IsZero() || gap > ofiMaxGap {
		next.e = nil
	} else if gap <= 0 {
		return bk.z() // 同一张盘口被重复读到，不产生新增量
	} else {
		e := 0.0
		if next.bp >= bk.bp {
			e += next.bq
		}
		if next.bp <= bk.bp {
			e -= bk.bq
		}
		if next.ap <= bk.ap {
			e -= next.aq
		}
		if next.ap >= bk.ap {
			e += bk.aq
		}
		e /= (next.bq + next.aq + bk.bq + bk.aq) / 2
		next.e = append(next.e, e)
		if n := len(next.e); n > ofiMaxObs {
			next.e = append([]float64(nil), next.e[n-ofiMaxObs:]...)
		}
	}
	*bk = next
	return bk.z()
}

func (b *bookState) z() (float64, bool) {
	n := len(b.e)
	if n < ofiMinObs {
		return 0, false
	}
	var sq, recent float64
	for i, v := range b.e {
		sq += v * v
		if i >= n-ofiRecent {
			recent += v
		}
	}
	rms := math.Sqrt(sq / float64(n))
	if rms <= 1e-12 {
		return 0, true // 观测充足且盘口纹丝不动：净流量就是 0
	}
	z := recent / ofiRecent / (rms / math.Sqrt(ofiRecent))
	return math.Max(-ofiClip, math.Min(ofiClip, z)), true
}

// SetLimitUp 记下当日涨停价，供不查库的高频采样判断封板。
func (t *IntradayMicroTracker) SetLimitUp(symbol string, at time.Time, up float64) {
	if t == nil || symbol == "" || at.IsZero() {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.state(symbol, at).limitUp = up
}

// ObserveQuote 只用行情快照推进微结构窗口。当日涨停价还没由完整扫描给出时不判封板，只跳过。
func (t *IntradayMicroTracker) ObserveQuote(symbol string, q market.Snapshot) {
	if t == nil || q.Time.IsZero() || q.Last <= 0 {
		return
	}
	t.mu.Lock()
	up := t.state(symbol, q.Time).limitUp
	t.mu.Unlock()
	if up <= 0 {
		return
	}
	amt, sealed, touched := sealState(q, up)
	t.Observe(symbol, q.Time, q.Last, amt, sealed, touched)
	t.ObserveBook(symbol, q.Time, q.Bid, q.Ask)
}

// state 取当日状态，跨日重置。调用方持锁。
func (t *IntradayMicroTracker) state(symbol string, at time.Time) *symMicroState {
	day := at.In(tradecal.Shanghai()).Format("2006-01-02")
	st := t.bySym[symbol]
	if st == nil || st.day != day {
		st = &symMicroState{day: day}
		t.bySym[symbol] = st
	}
	return st
}

// sealState 由盘口判断是否封死涨停：买一在涨停价且卖盘为空。
func sealState(q market.Snapshot, up float64) (sealAmt float64, sealed, touched bool) {
	touched = q.High >= up-1e-4
	noAsk := len(q.Ask) == 0 || q.Ask[0][1] <= 0
	if len(q.Bid) > 0 && q.Bid[0][0] >= up-1e-4 && q.Bid[0][1] > 0 && noAsk {
		return q.Bid[0][0] * q.Bid[0][1], true, touched
	}
	return 0, false, touched
}

func quoteTime(q market.Snapshot, asOf time.Time) time.Time {
	if q.Time.IsZero() {
		return asOf
	}
	return q.Time
}
