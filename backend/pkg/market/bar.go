package market

import (
	"math"
	"time"

	"server/pkg/tradecal"
)

// Bar 是一根不复权 K 线。Time 为开始时间。
type Bar struct {
	Symbol string    `json:"symbol"`
	Time   time.Time `json:"time"`
	Open   float64   `json:"open"`
	High   float64   `json:"high"`
	Low    float64   `json:"low"`
	Close  float64   `json:"close"`
	Volume int64     `json:"volume"`
	Amount float64   `json:"amount"`
	// Execution metadata is attached only to live watched bars. Persistence and
	// historical research bars keep their existing independent contracts.
	LimitKnown bool     `json:"limit_known,omitempty"`
	NoLimit    bool     `json:"no_limit,omitempty"`
	LimitUp    *float64 `json:"limit_up,omitempty"`
	LimitDown  *float64 `json:"limit_down,omitempty"`
}

// BarsPerDay 是每个交易日的 1 分钟线根数。
const BarsPerDay = 240

// Slot 返回快照所属 1 分钟线的开始时间。
// 集合竞价（09:30 前）不单独成线，成交并入 09:30；11:30 之后到 13:00 归 11:29；15:00 收盘竞价归 14:59。
func Slot(t time.Time) (time.Time, bool) {
	d := t.In(tradecal.Shanghai())
	m := d.Hour()*60 + d.Minute()
	day := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, tradecal.Shanghai())
	switch {
	case m < 9*60+30:
		return time.Time{}, false
	case m < 11*60+30:
		return day.Add(time.Duration(m) * time.Minute), true
	case m < 13*60:
		return day.Add((11*60 + 29) * time.Minute), true
	case m < 15*60:
		return day.Add(time.Duration(m) * time.Minute), true
	case m < 15*60+30:
		return day.Add((14*60 + 59) * time.Minute), true
	default:
		return time.Time{}, false
	}
}

// NextSlot 返回下一根线的开始时间。14:59 之后没有下一根。
func NextSlot(slot time.Time) (time.Time, bool) {
	d := slot.In(tradecal.Shanghai())
	m := d.Hour()*60 + d.Minute()
	day := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, tradecal.Shanghai())
	switch {
	case m == 11*60+29:
		return day.Add(13 * time.Hour), true
	case m >= 14*60+59:
		return time.Time{}, false
	default:
		return slot.Add(time.Minute), true
	}
}

// SlotIndex 返回这根线是当天第几根（从 1 起）。用于盘中量比的已开盘分钟数。
func SlotIndex(slot time.Time) int {
	d := slot.In(tradecal.Shanghai())
	m := d.Hour()*60 + d.Minute()
	if m < 13*60 {
		return m - (9*60 + 30) + 1
	}
	return 120 + m - 13*60 + 1
}

// sessionEndGrace 是 11:29、14:59 两根线额外等待的时间：午间收盘和收盘集合竞价的成交要几秒后才出现在快照里。
const sessionEndGrace = 25 * time.Second

// slotDue 判断一根线是否可以封口：结束时间再过 grace。
func slotDue(slot, now time.Time, grace time.Duration) bool {
	end := slot.Add(time.Minute).Add(grace)
	d := slot.In(tradecal.Shanghai())
	m := d.Hour()*60 + d.Minute()
	if m == 11*60+29 || m == 14*60+59 {
		end = end.Add(sessionEndGrace)
	}
	return !now.Before(end)
}

func sameDay(a, b time.Time) bool {
	x, y := a.In(tradecal.Shanghai()), b.In(tradecal.Shanghai())
	return x.Year() == y.Year() && x.YearDay() == y.YearDay()
}

// Aggregator 把一只股票的 3 秒快照聚成 1 分钟线。不是并发安全的，每只股票一个。
type Aggregator struct {
	symbol string
	day    time.Time

	cur       *Bar
	last      *Bar // 最近一根已封口的线
	lastTrade *Bar // 最近一根有成交的完整分钟，跨零成交分钟的同额订正仍归入此根
	baseVol   int64
	baseAmt   float64
	dayHigh   float64
	dayLow    float64
	dayOpen   float64
	lastPx    float64
	tradedOK  bool // 当天有过成交，停牌股不补平线
	partial   bool // 当前线从中途开始接收，量额不完整，不输出
	// lastPartial 表示最近封口的线就是那根不完整的线，晚到成交也不能把它发出去。
	lastPartial bool
	partialPx   float64 // 不完整的线封口时的收盘价，等引擎取走
}

func NewAggregator(symbol string) *Aggregator {
	return &Aggregator{symbol: symbol}
}

func (a *Aggregator) reset(day time.Time) {
	*a = Aggregator{symbol: a.symbol, day: day}
}

// 量额必须同时增长。允许成交额四舍五入到元的误差，不能用整手取整或切源后的量纲变化解释异常均价。
func amountInRange(volume int64, amount, low, high float64) bool {
	if volume <= 0 || amount <= 0 || !isFinite(amount) || low <= 0 || !isFinite(low) || !isFinite(high) || high < low {
		return false
	}
	// 日内累计差分、股数乘价格都会产生浮点尾差。常规量级预留 0.00001 元，
	// 大额按相邻浮点数间距取两倍，最多 0.0005 元，不能放过真正多出的一分钱。
	eps := min(0.0005, max(0.00001, 2*(math.Nextafter(amount, math.Inf(1))-amount)))
	return amount >= float64(volume)*low-1-eps && amount <= float64(volume)*high+1+eps
}

// 腾讯整手取整与新浪精确股数可相差半手。只在同一笔累计成交额下允许用精确股数纠正回退。
func exactShareCorrection(prev, next Snapshot) bool {
	return prev.Source == "tencent" && next.Source == "sina" && prev.Volume%100 == 0 &&
		prev.Amount > 0 && math.Abs(next.Amount-prev.Amount) <= 0.5 &&
		next.Volume >= prev.Volume-50 && next.Volume <= prev.Volume+50 &&
		amountInRange(next.Volume, next.Amount, next.Low, next.High)
}

func ignoreQuoteRegression(prev, next Snapshot) bool {
	if !isAfterAuctionLock(prev.Time) {
		return false
	}
	if exactShareCorrection(prev, next) {
		return false
	}
	return next.Volume < prev.Volume || next.Amount < prev.Amount ||
		(prev.Amount > 0 && (next.Volume == prev.Volume) != (next.Amount == prev.Amount))
}

// correctShares 只处理同额切源的精确股数订正。订正属于已有成交，不能把差额带入下一分钟。
// 未封口时原地修改，已封口时返回需要覆盖的分钟。只有不完整基线可用时仅更新基线。
func (a *Aggregator) correctShares(prev, next Snapshot) (Bar, bool) {
	if prev.Volume == next.Volume && prev.Amount == next.Amount {
		return Bar{}, false
	}
	if a.cur != nil && a.cur.Volume > 0 {
		// Push 会按基线重算同一分钟的量额。跨分钟时要在 emit 之前订正。
		a.cur.Volume, a.cur.Amount = next.Volume-a.baseVol, next.Amount-a.baseAmt
		if a.cur.Volume <= 0 || a.cur.Amount <= 0 {
			a.partial = true
			a.cur.Volume, a.cur.Amount = 0, 0
			a.baseVol, a.baseAmt = next.Volume, next.Amount
		}
		return Bar{}, false
	}
	if a.cur == nil && a.last == nil {
		return Bar{}, false
	}
	dv, da := next.Volume-a.baseVol, next.Amount-a.baseAmt
	a.baseVol, a.baseAmt = next.Volume, next.Amount
	b := a.lastTrade
	if b == nil || b.Volume+dv <= 0 || b.Amount+da <= 0 {
		return Bar{}, false
	}
	b.Volume += dv
	b.Amount += da
	return *b, true
}

// 只隔离能由手/股百倍错位解释的快照。换算应由采集端完成，引擎不猜测缺失量额。
func mismatchedShareUnits(s Snapshot) bool {
	if s.Volume <= 0 || s.Amount <= 0 || amountInRange(s.Volume, s.Amount, s.Low, s.High) {
		return false
	}
	return (s.Volume%100 == 0 && amountInRange(s.Volume/100, s.Amount, s.Low, s.High)) ||
		(s.Volume <= math.MaxInt64/100 && amountInRange(s.Volume*100, s.Amount, s.Low, s.High))
}

func validMorning(b Bar) bool {
	return b.Low <= b.Open && b.Open <= b.High && b.Low <= b.Close && b.Close <= b.High &&
		amountInRange(b.Volume, b.Amount, b.Low, b.High)
}

func compatibleAfternoon(b Bar, pm time.Time, s Snapshot) bool {
	if s.Last < s.Low || s.Last > s.High || !amountInRange(s.Volume, s.Amount, s.Low, s.High) {
		return false
	}
	// 已错过 13:00 时只校验当前帧本身，不能因上午数据可疑而阻断整个下午。
	if !s.Time.Before(pm.Add(time.Minute)) {
		return true
	}
	if s.Low > b.Low || s.High < b.High || (s.Open > 0 && s.Open != b.Open) ||
		s.Volume < b.Volume || s.Amount < b.Amount {
		return false
	}
	if s.Volume == b.Volume {
		return s.Amount == b.Amount && s.Last == b.Close
	}
	return amountInRange(s.Volume-b.Volume, s.Amount-b.Amount, s.Low, s.High)
}

func (a *Aggregator) resumeAfternoon(b Bar, slot time.Time, s Snapshot) {
	a.reset(s.Time)
	a.baseVol, a.baseAmt = b.Volume, b.Amount
	a.dayHigh, a.dayLow = b.High, b.Low
	// 在 Push 记录日开盘价之前用午后第一笔可见价格开线。只将新刷出的日内极值并入。
	a.open(slot, s)
}

// StartMidSession 声明从 s 这一帧开始接收（盘中重启）。s 的累计量额发生在此之前，只作基线，
// 否则重启后的第一根线会吞下从开盘到此刻的全部成交量和日内高低点，并覆盖库里的正确数据。
// 起始那一分钟的数据不完整，封口时不输出。只对当天第一帧有效。
func (a *Aggregator) StartMidSession(s Snapshot) {
	if a.cur != nil || a.last != nil || (!a.day.IsZero() && sameDay(a.day, s.Time)) {
		return
	}
	slot, ok := Slot(s.Time)
	if !ok || s.Last <= 0 {
		return
	}
	a.reset(s.Time)
	a.baseVol, a.baseAmt = s.Volume, s.Amount
	a.observe(s)
	a.tradedOK = s.Volume > 0
	a.partial = true
	a.cur = &Bar{Symbol: a.symbol, Time: slot, Open: s.Last, High: s.Last, Low: s.Last, Close: s.Last}
}

// Current 返回尚未封口的线，供盘中预览。
func (a *Aggregator) Current() (Bar, bool) {
	if a.cur == nil {
		return Bar{}, false
	}
	return *a.cur, true
}

// Push 处理一条快照，返回因此封口（或被晚到成交修正）的线。
func (a *Aggregator) Push(s Snapshot) []Bar {
	if a.day.IsZero() || !sameDay(a.day, s.Time) {
		a.reset(s.Time)
	}
	if s.Volume > 0 {
		a.tradedOK = true
	}
	if s.Open > 0 {
		a.dayOpen = s.Open
	}
	slot, ok := Slot(s.Time)
	if !ok {
		a.observe(s)
		return nil
	}
	var out []Bar
	switch {
	case a.cur == nil && a.last != nil && !slot.After(a.last.Time):
		// 已封口的线收到晚到成交：修正后再发一次，由写库 upsert 覆盖。
		if a.lastPartial && slot.Equal(a.last.Time) && s.Volume > a.baseVol && s.Amount >= a.baseAmt {
			a.baseVol, a.baseAmt = s.Volume, s.Amount // 不完整分钟只修正下一根的基线
		}
		if !a.lastPartial && slot.Equal(a.last.Time) && s.Volume > a.baseVol && s.Amount > a.baseAmt {
			fixed := *a.last
			a.apply(&fixed, s, false)
			fixed.Volume += s.Volume - a.baseVol
			fixed.Amount += s.Amount - a.baseAmt
			a.baseVol, a.baseAmt = s.Volume, s.Amount
			a.last, a.lastTrade = &fixed, &fixed
			out = append(out, fixed)
		}
		a.observe(s)
		return out
	case a.cur != nil && slot.Before(a.cur.Time):
		a.observe(s)
		return nil
	case a.cur != nil && slot.After(a.cur.Time):
		out = a.emit(out)
	}
	if a.cur == nil {
		if a.last != nil {
			if next, ok := NextSlot(a.last.Time); ok && slot.After(next) {
				// 只有前后累计与成交价都没变才可确认零成交。断流期间的成交无法分摊，
				// 恢复的第一分钟仅用于重新建立基线。
				if !a.lastPartial && a.tradedOK && s.Volume == a.baseVol && s.Amount == a.baseAmt && s.Last == a.last.Close {
					out = append(out, a.fillUntil(slot)...)
				} else {
					a.partial = true
				}
			}
		}
		a.open(slot, s)
	}
	a.apply(a.cur, s, true)
	a.observe(s)
	return out
}

// Flush 只封口有快照的分钟。仅经过墙钟时间无法确认停更期间是否有成交。
func (a *Aggregator) Flush(now time.Time, grace time.Duration) []Bar {
	if a.cur != nil && (slotDue(a.cur.Time, now, grace) || !sameDay(a.cur.Time, now)) {
		return a.emit(nil)
	}
	return nil
}

func (a *Aggregator) observe(s Snapshot) {
	if s.High > a.dayHigh {
		a.dayHigh = s.High
	}
	if s.Low > 0 && (a.dayLow == 0 || s.Low < a.dayLow) {
		a.dayLow = s.Low
	}
	if s.Last > 0 {
		a.lastPx = s.Last
	}
}

func (a *Aggregator) open(slot time.Time, s Snapshot) {
	px := s.Last
	if a.last == nil && a.dayOpen > 0 {
		px = a.dayOpen
	}
	a.cur = &Bar{Symbol: a.symbol, Time: slot, Open: px, High: px, Low: px, Close: px}
}

// apply 把快照并入线。日内最高 / 最低被刷新时，说明这 3 秒内出现过新极值，用它修正本根高低点。
func (a *Aggregator) apply(b *Bar, s Snapshot, cumulative bool) {
	// 14:59 封口前可能只有上一笔报价。若第一笔成交是已由量额验证的收盘竞价，
	// 上一笔报价不属于该分钟的开高低；晚到覆盖和正常封口都应按竞价价起线。
	if b.Volume == 0 && b.Amount == 0 && s.Volume > a.baseVol && SlotIndex(b.Time) == BarsPerDay &&
		!s.Time.Before(closeTime(s.Time)) && amountInRange(s.Volume-a.baseVol, s.Amount-a.baseAmt, s.Last, s.Last) {
		b.Open, b.High, b.Low, b.Close = s.Last, s.Last, s.Last, s.Last
	}
	if s.Last > 0 {
		if s.Last > b.High {
			b.High = s.Last
		}
		if s.Last < b.Low || b.Low == 0 {
			b.Low = s.Last
		}
		b.Close = s.Last
	}
	if s.High > a.dayHigh && s.High > b.High {
		b.High = s.High
	}
	if s.Low > 0 && (a.dayLow == 0 || s.Low < a.dayLow) && s.Low < b.Low {
		b.Low = s.Low
	}
	if cumulative {
		b.Volume = s.Volume - a.baseVol
		b.Amount = s.Amount - a.baseAmt
		if b.Volume < 0 {
			b.Volume = 0
		}
		if b.Amount < 0 {
			b.Amount = 0
		}
	}
}

// takePartialClose 取走不完整那根线的收盘价。量额不能用，但收盘价是真的，急拉和指数 5 分钟涨跌要用它作基准。
func (a *Aggregator) takePartialClose() (float64, bool) {
	px := a.partialPx
	a.partialPx = 0
	return px, px > 0
}

func (a *Aggregator) emit(out []Bar) []Bar {
	b, partial := a.close(), a.partial
	a.partial = false
	if partial {
		a.partialPx = b.Close
		return out
	}
	return append(out, b)
}

func (a *Aggregator) close() Bar {
	b := *a.cur
	a.baseVol += b.Volume
	a.baseAmt += b.Amount
	a.last, a.lastPartial = &b, a.partial
	if a.partial {
		a.lastTrade = nil
	} else if b.Volume > 0 && b.Amount > 0 {
		a.lastTrade = &b
	}
	a.cur = nil
	return b
}

func (a *Aggregator) fillUntil(slot time.Time) []Bar {
	if a.last == nil || !a.tradedOK || a.lastPartial {
		return nil
	}
	var out []Bar
	for {
		next, ok := NextSlot(a.last.Time)
		if !ok || !next.Before(slot) {
			return out
		}
		out = append(out, a.flat(next))
	}
}

func (a *Aggregator) flat(slot time.Time) Bar {
	px := a.last.Close
	b := Bar{Symbol: a.symbol, Time: slot, Open: px, High: px, Low: px, Close: px}
	a.last, a.lastPartial = &b, false
	return b
}

// DailyFromMinutes 把一天的分钟线合成日线。开盘取第一根开盘，量额求和。
func DailyFromMinutes(bars []Bar) (Bar, bool) {
	if len(bars) == 0 {
		return Bar{}, false
	}
	first := bars[0]
	d := first.Time.In(tradecal.Shanghai())
	out := Bar{
		Symbol: first.Symbol,
		Time:   time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, tradecal.Shanghai()),
		Open:   first.Open,
		High:   first.High,
		Low:    first.Low,
	}
	for _, b := range bars {
		if b.High > out.High {
			out.High = b.High
		}
		if b.Low > 0 && b.Low < out.Low {
			out.Low = b.Low
		}
		out.Close = b.Close
		out.Volume += b.Volume
		out.Amount += b.Amount
	}
	return out, true
}
