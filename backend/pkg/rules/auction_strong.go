package rules

import (
	"context"
	"fmt"
	"strings"
)

const NameAuctionStrong = "auction_strong"

// AuctionStrongParams 是模板四「竞价抢筹弱转强」的参数。
type AuctionStrongParams struct {
	PrevGainMin         float64 // 昨日涨幅下限（或昨日触板炸板）
	GapMin              float64 // 今日高开下限
	GapMax              float64 // 今日高开上限
	VolRatioMin         float64 // 昨日成交额相对 5 日均额倍数
	MaxWithdrawRatio    float64 // 09:15-09:20 撤单诱多率上限（默认 0.35）
	MinAuctionToPrevAmt float64 // 竞价成交额 / 昨日总成交额下限（默认 0.05）
	MinGapSurprise      float64 // 预期差下限（默认 0.0，要求不低于预期）
	HoldDays            int
}

func DefaultAuctionStrong() AuctionStrongParams {
	return AuctionStrongParams{
		PrevGainMin:         0.04,
		GapMin:              0.015,
		GapMax:              0.065,
		VolRatioMin:         1.4,
		MaxWithdrawRatio:    0.35,
		MinAuctionToPrevAmt: 0.05,
		MinGapSurprise:      0.0,
		HoldDays:            2,
	}
}

func LoadAuctionStrong(get Lookup) AuctionStrongParams {
	d := DefaultAuctionStrong()
	return AuctionStrongParams{
		PrevGainMin:         pick(get, "m06.as.prev_gain_min", d.PrevGainMin),
		GapMin:              pick(get, "m06.as.gap_min", d.GapMin),
		GapMax:              pick(get, "m06.as.gap_max", d.GapMax),
		VolRatioMin:         pick(get, "m06.as.vol_ratio_min", d.VolRatioMin),
		MaxWithdrawRatio:    pick(get, "m06.as.max_withdraw_ratio", d.MaxWithdrawRatio),
		MinAuctionToPrevAmt: pick(get, "m06.as.min_auction_to_prev_amt", d.MinAuctionToPrevAmt),
		MinGapSurprise:      pick(get, "m06.as.min_gap_surprise", d.MinGapSurprise),
		HoldDays:            int(pick(get, "m06.as.hold_days", float64(d.HoldDays))),
	}
}

// AuctionStrong 捕捉昨日放量强势/烂板分歧后，今日集合竞价高开抢筹并站稳走强的弱转强机会。
// 结合预期差 gap_surprise、09:15-09:20 撤单诱多率 <= 0.35 与竞价爆量比 >= 0.05 做微结构验真。
type AuctionStrong struct {
	P     AuctionStrongParams
	Price PriceParams
}

func NewAuctionStrong(p AuctionStrongParams, price PriceParams) *AuctionStrong {
	return &AuctionStrong{P: p, Price: price}
}

func (a *AuctionStrong) Name() string { return NameAuctionStrong }

func (a *AuctionStrong) setup(s Snapshot) (prevGain, volRatio float64, touched bool, ok bool) {
	n := len(s.Bars)
	if n < avgWindow+2 {
		return 0, 0, false, false
	}
	y := n - 1
	prev2 := s.Bars[y-1].Close
	if prev2 <= 0 {
		return 0, 0, false, false
	}
	prevGain = s.Bars[y].Close/prev2 - 1
	touched, _ = dayLimit(s.Symbol, s.ST, s.Bars, y, s.AsOf)
	if !touched && prevGain < a.P.PrevGainMin-eps {
		return 0, 0, false, false
	}
	base, okAvg := avg(s.Bars, y-avgWindow, y, amountOf)
	if !okAvg || base <= 0 {
		return 0, 0, false, false
	}
	volRatio = s.Bars[y].Amount / base
	if volRatio < a.P.VolRatioMin-eps {
		return 0, 0, false, false
	}
	return prevGain, volRatio, touched, true
}

func (a *AuctionStrong) trigger(s Snapshot) bool {
	prev := s.PrevClose()
	if s.Today == nil || prev <= 0 || s.Today.Open <= 0 {
		return false
	}
	gap := s.Today.Open/prev - 1
	if gap < a.P.GapMin-eps || gap > a.P.GapMax+eps {
		return false
	}
	if s.Last() < s.Today.Open-eps {
		return false
	}
	// 微结构验真：严格遵守「没取到 ≠ 0」，仅在因子显式存在时执行硬过滤。
	if withdraw, ok := s.Factor(FactorAuctionWithdrawRatio); ok {
		if withdraw > a.P.MaxWithdrawRatio+eps {
			return false
		}
	}
	if amtRatio, ok := s.Factor(FactorAuctionToPrevAmt); ok {
		if amtRatio < a.P.MinAuctionToPrevAmt-eps {
			return false
		}
	}
	if gs, ok := s.Factor(FactorGapSurprise); ok {
		if gs < a.P.MinGapSurprise-eps {
			return false
		}
	}
	return true
}

func (a *AuctionStrong) Filter(_ context.Context, s Snapshot) bool {
	if _, _, _, ok := a.setup(s); !ok {
		return false
	}
	return s.Today == nil || a.trigger(s)
}

func (a *AuctionStrong) Score(_ context.Context, s Snapshot) float64 {
	prevGain, volRatio, touched, ok := a.setup(s)
	if !ok {
		return 0
	}
	score := 42.0
	if touched {
		score += 12
	}
	score += clamp(prevGain/0.10, 0, 1) * 10
	score += clamp((volRatio-1)/2.5, 0, 1) * 14
	if s.Today != nil && s.Today.Open > 0 && s.PrevClose() > 0 {
		gap := s.Today.Open/s.PrevClose() - 1
		if gap >= 0.02 && gap <= 0.05 {
			score += 12
		} else {
			score += 6
		}
		score += clamp((s.Last()-s.Today.Open)/s.PrevClose()/0.04, 0, 1) * 10
	}

	// 竞价微结构与预期差加减分（缺失项跳过，绝不填 0）
	if gs, ok := s.Factor(FactorGapSurprise); ok {
		if gs > 0 {
			score += clamp(gs/0.04, 0, 1) * 12
		} else {
			score -= clamp((-gs)/0.03, 0, 1) * 12
		}
	}
	if withdraw, ok := s.Factor(FactorAuctionWithdrawRatio); ok {
		switch {
		case withdraw <= 0.15+eps:
			score += 5
		case withdraw > 0.25+eps:
			score -= 4
		}
	}
	if amtRatio, ok := s.Factor(FactorAuctionToPrevAmt); ok && amtRatio >= a.P.MinAuctionToPrevAmt-eps {
		score += clamp((amtRatio-a.P.MinAuctionToPrevAmt)/0.10, 0, 1) * 8
	}
	if unmatched, ok := s.Factor(FactorAuctionUnmatchedBuyMV); ok && unmatched > 0 {
		score += clamp(unmatched/0.01, 0, 1) * 5
	}

	return clamp(score, 0, 100)
}

func (a *AuctionStrong) EntryPlan(ctx context.Context, s Snapshot) (Plan, bool) {
	if s.Today == nil || !a.Filter(ctx, s) {
		return Plan{}, false
	}
	_, volRatio, _, _ := a.setup(s)
	prev := s.PrevClose()
	parts := []string{
		fmt.Sprintf("竞价高开 %.1f%% 弱转强，昨量能 %.1f 倍，盘中站稳 %.1f%%",
			(s.Today.Open/prev-1)*100, volRatio, (s.Last()/prev-1)*100),
	}
	if gs, ok := s.Factor(FactorGapSurprise); ok {
		parts = append(parts, fmt.Sprintf("预期差 %+.1f%%", gs*100))
	}
	if w, ok := s.Factor(FactorAuctionWithdrawRatio); ok {
		parts = append(parts, fmt.Sprintf("撤单率 %.0f%%", w*100))
	}
	if r, ok := s.Factor(FactorAuctionToPrevAmt); ok {
		parts = append(parts, fmt.Sprintf("竞价量比 %.1f%%", r*100))
	}
	return Plan{Side: SideBuy, Price: s.Last(), Reason: strings.Join(parts, "，"), HoldDays: a.P.HoldDays}, true
}

func (a *AuctionStrong) ExitPlan(_ context.Context, s Snapshot, pos Position) (Plan, bool) {
	return Exit(s, pos, a.P.HoldDays, a.Price)
}
