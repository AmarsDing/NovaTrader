package rules

import (
	"context"
	"fmt"
	"math"
	"strings"
)

const NameLeaderRelay = "leader_relay"

// LeaderRelayParams 是模板三「龙头连板接力」的参数。
type LeaderRelayParams struct {
	MinStreak            int     // 昨日最少连板数（默认 2 板起）
	MaxStreak            int     // 最高连板上限（避免极端高位接盘）
	GapMin               float64 // 今日开盘涨幅下限（允许温和低开分歧）
	GapMax               float64 // 今日开盘涨幅上限（避免一字买不到）
	StrengthMin          float64 // 当前涨幅下限（确认分歧转一致）
	AmountRatio          float64 // 昨日成交额 / 前 5 日均额 下限
	MinRegHeadroom       float64 // 距严重异动停牌线最低空间（默认 0.04 = 4%）
	MaxQuantRatio        float64 // 龙虎榜量化席位硬拦截上限（默认 0.55）
	MaxLasaRatio         float64 // 龙虎榜拉萨席位硬拦截上限（默认 0.55）
	SeatPenaltyThreshold float64 // 席位毒性惩罚起点（默认 0.35）
	HoldDays             int     // 最长持有交易日
}

func DefaultLeaderRelay() LeaderRelayParams {
	return LeaderRelayParams{
		MinStreak:            2,
		MaxStreak:            6,
		GapMin:               -0.02,
		GapMax:               0.07,
		StrengthMin:          0.03,
		AmountRatio:          1.2,
		MinRegHeadroom:       0.04,
		MaxQuantRatio:        0.55,
		MaxLasaRatio:         0.55,
		SeatPenaltyThreshold: 0.35,
		HoldDays:             2,
	}
}

func LoadLeaderRelay(get Lookup) LeaderRelayParams {
	d := DefaultLeaderRelay()
	return LeaderRelayParams{
		MinStreak:            int(pick(get, "m06.lr.min_streak", float64(d.MinStreak))),
		MaxStreak:            int(pick(get, "m06.lr.max_streak", float64(d.MaxStreak))),
		GapMin:               pick(get, "m06.lr.gap_min", d.GapMin),
		GapMax:               pick(get, "m06.lr.gap_max", d.GapMax),
		StrengthMin:          pick(get, "m06.lr.strength_min", d.StrengthMin),
		AmountRatio:          pick(get, "m06.lr.amount_ratio", d.AmountRatio),
		MinRegHeadroom:       pick(get, "m06.lr.min_reg_headroom", d.MinRegHeadroom),
		MaxQuantRatio:        pick(get, "m06.lr.max_quant_ratio", d.MaxQuantRatio),
		MaxLasaRatio:         pick(get, "m06.lr.max_lasa_ratio", d.MaxLasaRatio),
		SeatPenaltyThreshold: pick(get, "m06.lr.seat_penalty_threshold", d.SeatPenaltyThreshold),
		HoldDays:             int(pick(get, "m06.lr.hold_days", float64(d.HoldDays))),
	}
}

// LeaderRelay 是模板三：连板龙头在非冰点/退潮阶段出现健康分歧承接与转强时接力。
// 强化题材龙头位阶、严重异动空间（reg_next_up_headroom >= 0.04）与龙虎榜席位毒性拦截/惩罚。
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

	// 严重异动停牌空间硬检查（缺失不误判）
	if hr, hasHR := s.Factor(FactorRegNextUpHeadroom); hasHR && hr < l.P.MinRegHeadroom-eps {
		return 0, 0, false
	}
	// 席位毒性硬拦截（纯量化/拉萨霸榜禁接力）
	if q, hasQ := s.Factor(FactorLHBQuantRatio); hasQ && q > l.P.MaxQuantRatio+eps {
		return 0, 0, false
	}
	if la, hasL := s.Factor(FactorLHBLasaRatio); hasL && la > l.P.MaxLasaRatio+eps {
		return 0, 0, false
	}
	// 非板块龙头在高拥挤或龙头炸板时禁接力跟风杂毛
	if isLeader, hasLeader := s.FactorBool(FactorIsSectorLeader); hasLeader && !isLeader {
		if broken, hasBroken := s.FactorBool(FactorLeaderBroken); hasBroken && broken {
			return 0, 0, false
		}
		if crowd, hasCrowd := s.Factor(FactorSectorCrowdingPct); hasCrowd && normPercentile(crowd) > 0.90+eps {
			return 0, 0, false
		}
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

	// 题材位阶 / 板块龙头加减分（缺失不调整）
	if isLeader, hasLeader := s.FactorBool(FactorIsSectorLeader); hasLeader {
		if isLeader {
			score += 10
		} else {
			score -= 12
		}
	}
	if cnt, hasCnt := s.Factor(FactorSectorLimitCount); hasCnt {
		switch {
		case cnt >= 4:
			score += 6
		case cnt >= 2:
			score += 3
		case cnt < 1:
			score -= 6
		}
	}
	if hasGap, okGap := s.FactorBool(FactorLadderHasGap); okGap && hasGap {
		score -= 8
	}
	if p23, okP23 := s.Factor(FactorPromo23); okP23 && p23 >= 0.35-eps {
		score += 5
	}

	// 龙虎榜席位毒性渐进惩罚（阈值 35%..55% 扣分，>55% 已在 setup 硬拦截）
	toxic := 0.0
	if q, okQ := s.Factor(FactorLHBQuantRatio); okQ && q > l.P.SeatPenaltyThreshold {
		span := math.Max(l.P.MaxQuantRatio-l.P.SeatPenaltyThreshold, 0.05)
		toxic = math.Max(toxic, clamp((q-l.P.SeatPenaltyThreshold)/span, 0, 1))
	}
	if la, okL := s.Factor(FactorLHBLasaRatio); okL && la > l.P.SeatPenaltyThreshold {
		span := math.Max(l.P.MaxLasaRatio-l.P.SeatPenaltyThreshold, 0.05)
		toxic = math.Max(toxic, clamp((la-l.P.SeatPenaltyThreshold)/span, 0, 1))
	}
	score -= toxic * 15

	return clamp(score, 0, 100)
}

func (l *LeaderRelay) EntryPlan(ctx context.Context, s Snapshot) (Plan, bool) {
	if s.Today == nil || !l.Filter(ctx, s) {
		return Plan{}, false
	}
	streak, ratio, _ := l.setup(s)
	prev := s.PrevClose()
	parts := []string{
		fmt.Sprintf("龙头 %d 连板（放量 %.1f 倍），今日开盘 %.1f%% 后转强至 %.1f%%",
			streak, ratio, (s.Today.Open/prev-1)*100, (s.Last()/prev-1)*100),
	}
	if role := ClassifyRole(s); role != RoleUnknown {
		parts = append(parts, fmt.Sprintf("角色=%s", role))
	}
	if hr, ok := s.Factor(FactorRegNextUpHeadroom); ok {
		parts = append(parts, fmt.Sprintf("异动空间 %.1f%%", hr*100))
	}
	return Plan{Side: SideBuy, Price: s.Last(), Reason: strings.Join(parts, "，"), HoldDays: l.P.HoldDays}, true
}

func (l *LeaderRelay) ExitPlan(_ context.Context, s Snapshot, pos Position) (Plan, bool) {
	return Exit(s, pos, l.P.HoldDays, l.Price)
}
