package rules

import (
	"context"
	"fmt"
	"math"
)

const NameVolumeBreakout = "volume_breakout"

// VolumeBreakoutParams 是模板五「放量突破平台」的参数。
type VolumeBreakoutParams struct {
	Lookback    int     // 平台高点回看日数（默认 20 日）
	AmountRatio float64 // 突破量能相对前 5 日均额倍数
	MinGain     float64 // 当日涨幅下限
	MaxGain     float64 // 当日涨幅上限（避免涨停追高）
	HoldDays    int
}

func DefaultVolumeBreakout() VolumeBreakoutParams {
	return VolumeBreakoutParams{
		Lookback:    20,
		AmountRatio: 1.8,
		MinGain:     0.03,
		MaxGain:     0.085,
		HoldDays:    5,
	}
}

func LoadVolumeBreakout(get Lookup) VolumeBreakoutParams {
	d := DefaultVolumeBreakout()
	return VolumeBreakoutParams{
		Lookback:    int(pick(get, "m06.vb.lookback", float64(d.Lookback))),
		AmountRatio: pick(get, "m06.vb.amount_ratio", d.AmountRatio),
		MinGain:     pick(get, "m06.vb.min_gain", d.MinGain),
		MaxGain:     pick(get, "m06.vb.max_gain", d.MaxGain),
		HoldDays:    int(pick(get, "m06.vb.hold_days", float64(d.HoldDays))),
	}
}

// VolumeBreakout 捕捉均线多头、放量有效突破近 N 日震荡平台的主升启动机会。
type VolumeBreakout struct {
	P     VolumeBreakoutParams
	Price PriceParams
}

func NewVolumeBreakout(p VolumeBreakoutParams, price PriceParams) *VolumeBreakout {
	return &VolumeBreakout{P: p, Price: price}
}

func (v *VolumeBreakout) Name() string { return NameVolumeBreakout }

func (v *VolumeBreakout) platform(s Snapshot) (peak, avgAmt float64, ok bool) {
	n := len(s.Bars)
	if v.P.Lookback < 5 || n < v.P.Lookback || n < 20 {
		return 0, 0, false
	}
	ma5, ok5 := MA(s.Bars, 5)
	ma20, ok20 := MA(s.Bars, 20)
	if !ok5 || !ok20 || ma5 < ma20 {
		return 0, 0, false
	}
	for _, b := range s.Bars[n-v.P.Lookback:] {
		peak = math.Max(peak, b.High)
	}
	avgAmt, okAvg := avg(s.Bars, n-avgWindow, n, amountOf)
	if !okAvg || peak <= 0 || avgAmt <= 0 {
		return 0, 0, false
	}
	return peak, avgAmt, true
}

func (v *VolumeBreakout) Filter(_ context.Context, s Snapshot) bool {
	peak, avgAmt, ok := v.platform(s)
	if !ok {
		return false
	}
	if s.Today == nil {
		// 盘前筛出距平台高点 3% 以内的蓄势标的
		return s.PrevClose() >= peak*0.97-eps
	}
	prev := s.PrevClose()
	if prev <= 0 {
		return false
	}
	gain := s.Last()/prev - 1
	if gain < v.P.MinGain-eps || gain > v.P.MaxGain+eps {
		return false
	}
	return s.Last() > peak+eps && s.Today.Amount >= avgAmt*v.P.AmountRatio-eps
}

func (v *VolumeBreakout) Score(_ context.Context, s Snapshot) float64 {
	peak, avgAmt, ok := v.platform(s)
	if !ok {
		return 0
	}
	score := 45.0
	if s.Today != nil && peak > 0 {
		breakPct := s.Last()/peak - 1
		score += clamp(breakPct/0.04, 0, 1) * 20
		score += clamp((s.Today.Amount/avgAmt-1)/2.5, 0, 1) * 25
		if s.Last() > s.Today.Open {
			score += 10
		}
	} else if peak > 0 {
		score += clamp(1-(peak-s.PrevClose())/peak/0.05, 0, 1) * 20
	}
	return clamp(score, 0, 100)
}

func (v *VolumeBreakout) EntryPlan(ctx context.Context, s Snapshot) (Plan, bool) {
	if s.Today == nil || !v.Filter(ctx, s) {
		return Plan{}, false
	}
	peak, avgAmt, _ := v.platform(s)
	reason := fmt.Sprintf("放量 %.1f 倍突破 %d 日平台高点 %.2f，均线多头",
		s.Today.Amount/avgAmt, v.P.Lookback, peak)
	return Plan{Side: SideBuy, Price: s.Last(), Reason: reason, HoldDays: v.P.HoldDays}, true
}

func (v *VolumeBreakout) ExitPlan(_ context.Context, s Snapshot, pos Position) (Plan, bool) {
	return Exit(s, pos, v.P.HoldDays, v.Price)
}
