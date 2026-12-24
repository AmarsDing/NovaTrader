package biz

import (
	"context"
	"sort"
	"time"

	"server/pkg/market"
)

// 市场温度的取数与编排。算法在 pkg/market/temperature.go；状态由历史截面重放得到，不新增表。

const (
	// 120 个交易日的滚动窗口，外加状态机预热，约合 300 个自然日。
	temperatureLookback = 300 * 24 * time.Hour
	temperatureCacheTTL = 30 * time.Second
	temperatureVolDays  = 10
	// 涨跌停家数按同刻折算所需的最少天数。
	countScaleMinDays = 10
)

// SentimentHistorySource 读一段时间内的情绪截面（as_of 升序）。data.Repo 实现它。
type SentimentHistorySource interface {
	SentimentHistory(ctx context.Context, from, to time.Time) ([]market.Sentiment, error)
}

// TemperatureSeries 返回截至 now 的温度序列（升序）。没有历史时返回空。
func (u *Usecase) TemperatureSeries(ctx context.Context, now time.Time) ([]market.TemperaturePoint, error) {
	src, ok := u.repo.(SentimentHistorySource)
	if !ok {
		return nil, nil
	}
	u.tempMu.Lock()
	defer u.tempMu.Unlock()
	if u.temp != nil && !now.Before(u.tempAt) && now.Sub(u.tempAt) < temperatureCacheTTL {
		return u.temp, nil
	}
	hist, err := src.SentimentHistory(ctx, now.Add(-temperatureLookback), now)
	if err != nil {
		return nil, err
	}
	// 盘中用实时截面补上最后一个时点。
	if eng := u.Engine(); eng != nil && sameDate(eng.Day(), now) {
		live := eng.Sentiment(now)
		if t := eng.DataTime(); !t.IsZero() && t.Before(now) {
			live.AsOf = t
		}
		if n := len(hist); n == 0 || live.AsOf.After(hist[n-1].AsOf) {
			hist = append(hist, live)
		}
	}
	obs := make([]market.TemperatureObs, 0, len(hist))
	for _, s := range hist {
		if o, ok := market.ObsFromSentiment(s); ok {
			obs = append(obs, o)
		}
	}
	u.fillVolatility(ctx, obs, now)
	u.fillOverseas(ctx, obs, now)
	u.temp, u.tempAt = market.ComputeTemperature(obs, market.TemperatureConfig{}), now
	return u.temp, nil
}

// LatestTemperature 返回最新的温度，取不到时为 nil。
func (u *Usecase) LatestTemperature(ctx context.Context, now time.Time) *market.TemperaturePoint {
	pts, err := u.TemperatureSeries(ctx, now)
	if err != nil {
		u.log.Warnf("temperature: %v", err)
		return nil
	}
	if len(pts) == 0 {
		return nil
	}
	p := pts[len(pts)-1]
	return &p
}

// fillVolatility 用上证指数日线算已实现波动。盘中只用到前一交易日的收盘，15:00 起才计入当天。
func (u *Usecase) fillVolatility(ctx context.Context, obs []market.TemperatureObs, now time.Time) {
	if len(obs) == 0 {
		return
	}
	bars, err := u.repo.Bars(ctx, market.DefaultRules().IndexSymbol, "1d", obs[0].AsOf.AddDate(0, 0, -30), now, 400)
	if err != nil {
		u.log.Warnf("temperature: index bars: %v", err)
		return
	}
	closes := make([]float64, len(bars))
	for i, b := range bars {
		closes[i] = b.Close
	}
	for i := range obs {
		n := sort.Search(len(bars), func(k int) bool {
			return market.CloseTime(bars[k].Time).After(obs[i].AsOf)
		})
		obs[i].Volatility = market.RealizedVol(closes[:n], temperatureVolDays)
	}
}

// fillOverseas 取每个时点当时已落库的外围风险偏好。只认同一交易日内、as_of 不晚于该时点的快照。
func (u *Usecase) fillOverseas(ctx context.Context, obs []market.TemperatureObs, now time.Time) {
	if len(obs) == 0 {
		return
	}
	snaps, err := u.repo.RegimeHistory(ctx, obs[0].AsOf.AddDate(0, 0, -1), now, 3000)
	if err != nil {
		u.log.Warnf("temperature: overseas history: %v", err)
		return
	}
	sort.Slice(snaps, func(i, j int) bool { return snaps[i].AsOf.Before(snaps[j].AsOf) })
	for i := range obs {
		n := sort.Search(len(snaps), func(k int) bool { return snaps[k].AsOf.After(obs[i].AsOf) })
		if n > 0 && sameDate(snaps[n-1].AsOf, obs[i].AsOf) {
			obs[i].Overseas = snaps[n-1].GraiZscore
		}
	}
}

// limitCountScale 估计涨停家数在此刻通常已走完全天的比例：过去各交易日「同刻家数 ÷ 收盘家数」的中位数。
// 历史不足时返回 skip=true，让家数不参与五态判断；14:30 以后与收盘口径接近，直接使用。
func (u *Usecase) limitCountScale(ctx context.Context, now time.Time) (scale float64, skip bool) {
	m := elapsedMinutes(now)
	if m >= 210 {
		return 1, false
	}
	src, ok := u.repo.(SentimentHistorySource)
	if !ok {
		return 0, true
	}
	day := market.DateOf(now)
	hist, err := src.SentimentHistory(ctx, day.AddDate(0, 0, -45), day.Add(-time.Nanosecond))
	if err != nil {
		u.log.Warnf("regime: limit count history: %v", err)
		return 0, true
	}
	var ratios []float64
	for lo := 0; lo < len(hist); {
		hi := lo
		for hi < len(hist) && sameDate(hist[hi].AsOf, hist[lo].AsOf) {
			hi++
		}
		last := hist[hi-1]
		best, dist := -1, 11
		for k := lo; k < hi; k++ {
			d := elapsedMinutes(hist[k].AsOf) - m
			if d < 0 {
				d = -d
			}
			if d < dist {
				best, dist = k, d
			}
		}
		if best >= 0 && elapsedMinutes(last.AsOf) >= market.BarsPerDay && last.UpCount >= 10 {
			ratios = append(ratios, float64(hist[best].UpCount)/float64(last.UpCount))
		}
		lo = hi
	}
	if len(ratios) < countScaleMinDays {
		return 0, true
	}
	sort.Float64s(ratios)
	r := ratios[len(ratios)/2]
	if r <= 0.05 {
		return 0, true
	}
	if r > 1 {
		r = 1
	}
	return r, false
}
