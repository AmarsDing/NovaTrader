package rules

import (
	"context"
	"fmt"
)

const NameLeaderRelay = "leader_relay"

// LeaderRelayParams 是模板三「龙头连板接力」的参数。
type LeaderRelayParams struct {
	MinStreak   int     // 昨日最少连板数（默认 2 板起）
	MaxStreak   int     // 最高连板上限（避免极端高位接盘）
	GapMin      float64 // 今日开盘涨幅下限（允许温和低开分歧）
	GapMax      float64 // 今日开盘涨幅上限（避免一字买不到）
	StrengthMin float64 // 当前涨幅下限（确认分歧转一致）
	AmountRatio float64 // 昨日成交额 / 前 5 日均额 下限
	HoldDays    int     // 最长持有交易日
}

func DefaultLeaderRelay() LeaderRelayParams {
	return LeaderRelayParams{
		MinStreak:   2,
		MaxStreak:   6,
		GapMin:      -0.02,
		GapMax:      0.07,
		StrengthMin: 0.03,
		AmountRatio: 1.2,
		HoldDays:    2,
	}
}

func LoadLeaderRelay(get Lookup) LeaderRelayParams {
	d := DefaultLeaderRelay()
	return LeaderRelayParams{
		MinStreak:   int(pick(get, "m06.lr.min_streak", float64(d.MinStreak))),
		MaxStreak:   int(pick(get, "m06.lr.max_streak", float64(d.MaxStreak))),
		GapMin:      pick(get, "m06.lr.gap_min", d.GapMin),
		GapMax:      pick(get, "m06.lr.gap_max", d.GapMax),
		StrengthMin: pick(get, "m06.lr.strength_min", d.StrengthMin),
		AmountRatio: pick(get, "m06.lr.amount_ratio", d.AmountRatio),
		HoldDays:    int(pick(get, "m06.lr.hold_days", float64(d.HoldDays))),
	}
}

// LeaderRelay 是模板三：连板龙头在非冰点/退潮阶段出现健康分歧承接与转强时接力。
type LeaderRelay struct {
	P     LeaderRelayParams
	Price PriceParams
}

func NewLeaderRelay(p LeaderRelayParams, price PriceParams) *LeaderRelay {
	return &LeaderRelay{P: p, Price: price}
}

func (l *LeaderRelay) Name() string { return NameLeaderRelay }

func (l *LeaderRelay) setup(s Snapshot) (streak int, ratio float64, ok bool) {
	// 严守 fail-closed：连板接力仅在明确回暖/温和/亢奋情绪下参与，冰点/退潮/情绪缺失均禁入
	if s.Stage != StageRecover && s.Stage != StageWarm && s.Stage != StageHot {
		return 0, 0, false
	}
	if len(s.Bars) < avgWindow+2 {
		return 0, 0, false
	}
	st, valid := LimitStreak(s)
	if !valid || st < l.P.MinStreak || st > l.P.MaxStreak {
		return 0, 0, false
	}
	y := len(s.Bars) - 1
	base, okAvg := avg(s.Bars, y-avgWindow, y, amountOf)
	if !okAvg || base <= 0 {
		return 0, 0, false
	}
	r := s.Bars[y].Amount / base
	if r < l.P.AmountRatio-eps {
		return 0, 0, false
	}
	return st, r, true
}

func (l *LeaderRelay) trigger(s Snapshot) bool {
	prev := s.PrevClose()
	if s.Today == nil || prev <= 0 || s.Today.Open <= 0 {
		return false
	}
	gap := s.Today.Open/prev - 1
	if gap < l.P.GapMin-eps || gap > l.P.GapMax+eps {
		return false
	}
	last := s.Last()
	return last >= s.Today.Open-eps && last/prev-1 >= l.P.StrengthMin-eps
}

func (l *LeaderRelay) Filter(_ context.Context, s Snapshot) bool {
	if _, _, ok := l.setup(s); !ok {
		return false
	}
	return s.Today == nil || l.trigger(s)
}

func (l *LeaderRelay) Score(_ context.Context, s Snapshot) float64 {
	streak, ratio, ok := l.setup(s)
	if !ok {
		return 0
	}
	score := 48.0
	score += clamp(float64(streak-1)*8, 0, 24)
	score += clamp((ratio-1)/2, 0, 1) * 12
	if s.Stage == StageHot || s.Stage == StageWarm {
		score += 6
	}
	if s.Today != nil && s.Today.Open > 0 && s.PrevClose() > 0 {
		intraday := (s.Last() - s.Today.Open) / s.PrevClose()
		score += clamp(intraday/0.05, 0, 1) * 10
	}
	return clamp(score, 0, 100)
}

func (l *LeaderRelay) EntryPlan(ctx context.Context, s Snapshot) (Plan, bool) {
	if s.Today == nil || !l.Filter(ctx, s) {
		return Plan{}, false
	}
	streak, ratio, _ := l.setup(s)
	prev := s.PrevClose()
	reason := fmt.Sprintf("龙头 %d 连板（放量 %.1f 倍），今日开盘 %.1f%% 后转强至 %.1f%%",
		streak, ratio, (s.Today.Open/prev-1)*100, (s.Last()/prev-1)*100)
	return Plan{Side: SideBuy, Price: s.Last(), Reason: reason, HoldDays: l.P.HoldDays}, true
}

func (l *LeaderRelay) ExitPlan(_ context.Context, s Snapshot, pos Position) (Plan, bool) {
	return Exit(s, pos, l.P.HoldDays, l.Price)
}
