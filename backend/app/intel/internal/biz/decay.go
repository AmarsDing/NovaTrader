package biz

import (
	"math"
	"time"

	"server/pkg/tradecal"
)

// Effective 是衰减到 now 的情感：情感 × exp(-ln2 × 经过时间 / 半衰期)。
func Effective(sentiment float64, halfLifeMinutes int, published, now time.Time) float64 {
	return sentiment * decay(halfLifeMinutes, published, now)
}

func decay(halfLifeMinutes int, published, now time.Time) float64 {
	if halfLifeMinutes <= 0 {
		return 1
	}
	elapsed := MarketElapsed(published, now).Minutes()
	if elapsed <= 0 {
		return 1
	}
	return math.Exp(-math.Ln2 * elapsed / float64(halfLifeMinutes))
}

// isTradingDay 用内置日历；日历没覆盖的年份退回「周一到周五」，宁可多算一天也不报错中断。
func isTradingDay(t time.Time) bool {
	open, err := tradecal.Default.Open(t)
	if err != nil {
		wd := t.In(tradecal.Shanghai()).Weekday()
		return wd != time.Saturday && wd != time.Sunday
	}
	return open
}

func dayStart(t time.Time) time.Time {
	d := t.In(tradecal.Shanghai())
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, d.Location())
}

const (
	sessionOpen  = 9*time.Hour + 30*time.Minute
	sessionClose = 15 * time.Hour
	maxClockDays = 800
)

// digestStart 是市场最早能对这条消息作出反应的时刻：盘中为发布时刻，盘前、盘后和休市日为下一个开盘。
func digestStart(t time.Time) time.Time {
	d := dayStart(t)
	if isTradingDay(t) {
		if t.Before(d.Add(sessionOpen)) {
			return d.Add(sessionOpen)
		}
		if t.Before(d.Add(sessionClose)) {
			return t
		}
	}
	for i := 0; i < 30; i++ {
		d = dayStart(d.Add(36 * time.Hour))
		if isTradingDay(d) {
			return d.Add(sessionOpen)
		}
	}
	return t
}

// MarketElapsed 是市场已经消化这条消息多久。
//   - 收盘后发布的消息，到下一次开盘前没有任何成交，不算已消化；
//   - 休市日整天不计时，周五的外围大跌到周一开盘仍是全新的；
//   - 交易日按自然时间计，因此半衰期表（小时、分钟）的含义不变，只是跳过休市日。
//
// 旧口径按自然小时：周五 15:00 到周一 09:30 算 66.5 小时，18 小时半衰期只剩 7.7%。
func MarketElapsed(from, to time.Time) time.Duration {
	if !to.After(from) {
		return 0
	}
	start := digestStart(from)
	if !to.After(start) {
		return 0
	}
	total := time.Duration(0)
	cur := start
	for i := 0; i < maxClockDays; i++ {
		next := dayStart(dayStart(cur).Add(36 * time.Hour))
		end := next
		if to.Before(end) {
			end = to
		}
		if isTradingDay(cur) {
			total += end.Sub(cur)
		}
		if !to.After(next) {
			return total
		}
		cur = next
	}
	return total + to.Sub(cur)
}

// lookbackStart 从 now 往回数 window，休市日不计入，返回起点。
func lookbackStart(now time.Time, window time.Duration) time.Time {
	cur := now
	for i := 0; i < maxClockDays && window > 0; i++ {
		d := dayStart(cur)
		if !cur.After(d) {
			d = dayStart(cur.Add(-12 * time.Hour))
		}
		span := cur.Sub(d)
		if isTradingDay(d) {
			if span >= window {
				return cur.Add(-window)
			}
			window -= span
		}
		cur = d
	}
	return cur
}

// Composite 是个股综合情感：tanh(Σ 情感 × 重要度/5 × 衰减 × 关联置信度)，落在 [-1, 1]。
func Composite(inputs []SentimentInput, now time.Time) float64 {
	sum := 0.0
	for _, in := range inputs {
		sum += in.Sentiment * float64(in.Importance) / 5 * decay(in.HalfLifeMinutes, in.PublishTime, now) * in.Confidence
	}
	return round4(math.Tanh(sum))
}
