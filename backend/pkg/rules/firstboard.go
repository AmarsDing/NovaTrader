package rules

import (
	"context"
	"fmt"
	"strings"
)

const NameFirstBoard = "first_board_weak2strong"

// FirstBoardParams 是模板一「首板 / 弱转强」的阈值，见 M06 设计文档 4.1。
type FirstBoardParams struct {
	NoLimitDays       int     // 昨日之前多少个交易日内不能有收盘涨停
	AmountRatio       float64 // 昨日成交额 / 前 5 日均额 的下限
	GapMin            float64 // 今日开盘涨幅下限
	GapMax            float64 // 今日开盘涨幅上限
	StrengthMin       float64 // 当前涨幅下限
	BigAmount         float64 // 昨日成交额达到即加分，元
	MinResistanceDist float64 // 距上方套牢筹码阻力区最低空间（默认 0.03 = 3%，仅因子存在时校验）
	MaxPrevOpenCount  float64 // 昨日炸板开板次数上限（默认 4，仅因子存在时校验）
	HoldDays          int     // 最长持有交易日
}

func DefaultFirstBoard() FirstBoardParams {
	return FirstBoardParams{
		NoLimitDays:       5,
		AmountRatio:       1.5,
		GapMin:            0,
		GapMax:            0.06,
		StrengthMin:       0.02,
		BigAmount:         3e8,
		MinResistanceDist: 0.03,
		MaxPrevOpenCount:  4,
		HoldDays:          2,
	}
}

func LoadFirstBoard(get Lookup) FirstBoardParams {
	d := DefaultFirstBoard()
	return FirstBoardParams{
		NoLimitDays:       int(pick(get, "m06.fb.no_limit_days", float64(d.NoLimitDays))),
		AmountRatio:       pick(get, "m06.fb.amount_ratio", d.AmountRatio),
		GapMin:            pick(get, "m06.fb.gap_min", d.GapMin),
		GapMax:            pick(get, "m06.fb.gap_max", d.GapMax),
		StrengthMin:       pick(get, "m06.fb.strength_min", d.StrengthMin),
		BigAmount:         pick(get, "m06.fb.big_amount", d.BigAmount),
		MinResistanceDist: pick(get, "m06.fb.min_resistance_dist", d.MinResistanceDist),
		MaxPrevOpenCount:  pick(get, "m06.fb.max_prev_open_count", d.MaxPrevOpenCount),
		HoldDays:          int(pick(get, "m06.fb.hold_days", float64(d.HoldDays))),
	}
}

const avgWindow = 5

// FirstBoard 是模板一：昨日首次触板，今日高开高走。
// 强化首封时间质量（早盘封板优、尾盘偷袭扣分）、上方筹码阻力距离与题材新颖度加权。
type FirstBoard struct {
	P     FirstBoardParams
	Price PriceParams
}

func NewFirstBoard(p FirstBoardParams, price PriceParams) *FirstBoard {
	return &FirstBoard{P: p, Price: price}
}

func (f *FirstBoard) Name() string { return NameFirstBoard }

type fbSetup struct {
	sealed bool
	ratio  float64
	amount float64
}

func (f *FirstBoard) setup(s Snapshot) (fbSetup, bool) {
	n := len(s.Bars)
	y := n - 1
	need := f.P.NoLimitDays
	if need < avgWindow {
		need = avgWindow
	}
	if y-need < 1 {
		return fbSetup{}, false
	}
	touched, sealed := dayLimit(s.Symbol, s.ST, s.Bars, y, s.AsOf)
	if !touched {
		return fbSetup{}, false
	}
	if sealedCount(s, y-f.P.NoLimitDays, y) > 0 {
		return fbSetup{}, false
	}
	base, ok := avg(s.Bars, y-avgWindow, y, amountOf)
	if !ok || base <= 0 {
		return fbSetup{}, false
	}
	ratio := s.Bars[y].Amount / base
	if ratio < f.P.AmountRatio {
		return fbSetup{}, false
	}
	// 上方筹码密集阻力过滤与昨日烂板开板次数上限（严格缺失不误判）
	if dist, okDist := s.Factor(FactorChipResistanceDist); okDist && f.P.MinResistanceDist > 0 {
		if dist < f.P.MinResistanceDist-eps {
			return fbSetup{}, false
		}
	}
	if opens, okOpens := s.Factor(FactorPrevOpenCount); okOpens && f.P.MaxPrevOpenCount > 0 {
		if opens > f.P.MaxPrevOpenCount+eps {
			return fbSetup{}, false
		}
	}
	return fbSetup{sealed: sealed, ratio: ratio, amount: s.Bars[y].Amount}, true
}

func (f *FirstBoard) trigger(s Snapshot) bool {
	prev := s.PrevClose()
	if s.Today == nil || prev <= 0 || s.Today.Open <= 0 {
		return false
	}
	gap := s.Today.Open/prev - 1
	if gap < f.P.GapMin-eps || gap > f.P.GapMax+eps {
		return false
	}
	last := s.Last()
	return last >= s.Today.Open-eps && last/prev-1 >= f.P.StrengthMin-eps
}

// Filter 盘前只看昨日形态；盘中还要满足高开高走。
func (f *FirstBoard) Filter(_ context.Context, s Snapshot) bool {
	if _, ok := f.setup(s); !ok {
		return false
	}
	return s.Today == nil || f.trigger(s)
}

func (f *FirstBoard) Score(_ context.Context, s Snapshot) float64 {
	st, ok := f.setup(s)
	if !ok {
		return 0
	}
	score := 40.0
	if st.sealed {
		score += 15
	} else {
		score += 10
	}
	score += clamp(st.ratio/3, 0, 1) * 15
	if st.amount >= f.P.BigAmount {
		score += 5
	}
	prev := s.PrevClose()
	if s.Today != nil && prev > 0 && s.Today.Open > 0 {
		gap := s.Today.Open/prev - 1
		switch {
		case gap >= 0.01-eps && gap <= 0.04+eps:
			score += 15
		case gap >= f.P.GapMin-eps && gap <= f.P.GapMax+eps:
			score += 8
		}
		score += clamp((s.Last()-s.Today.Open)/prev, 0, 0.05) / 0.05 * 10
	}

	// 1. 首封时间质量（距 09:30 开盘分钟数，缺失不调整）
	if sealMin, okMin := s.Factor(FactorFirstSealMinute); okMin {
		switch {
		case sealMin <= 30+eps: // 09:30-10:00 黄金早盘封板
			score += 10
		case sealMin <= 90+eps: // 11:00 前封板
			score += 5
		case sealMin > 210+eps: // 14:30 后尾盘偷袭板扣分
			score -= 10
		}
	}
	// 2. 上方筹码阻力空间 & 获利盘结构（缺失不调整）
	if dist, okDist := s.Factor(FactorChipResistanceDist); okDist {
		if dist >= 0.10-eps {
			score += 8
		} else if dist >= 0.05-eps {
			score += 4
		}
	}
	if profit, okProfit := s.Factor(FactorChipProfitRatio); okProfit && profit >= 0.85-eps {
		score += 4
	}
	// 3. 题材新颖度、板块共振与封板干净度（缺失不调整）
	if nov, okNov := s.Factor(FactorNoveltyScore); okNov {
		nv := normPercentile(nov)
		if nv >= 0.70-eps {
			score += clamp((nv-0.50)/0.50, 0, 1) * 8
		} else if nv < 0.30-eps {
			score -= 6
		}
	}
	if cnt, okCnt := s.Factor(FactorSectorLimitCount); okCnt && cnt >= 3 {
		score += 5
	}
	if opens, okOpens := s.Factor(FactorPrevOpenCount); okOpens {
		if opens <= eps {
			score += 3
		} else if opens >= 3-eps {
			score -= 5
		}
	}

	return clamp(score, 0, 100)
}

func (f *FirstBoard) EntryPlan(ctx context.Context, s Snapshot) (Plan, bool) {
	if s.Today == nil || !f.Filter(ctx, s) {
		return Plan{}, false
	}
	st, _ := f.setup(s)
	kind := "炸板"
	if st.sealed {
		kind = "封板"
	}
	prev := s.PrevClose()
	parts := []string{
		fmt.Sprintf("昨日首板%s，放量 %.1f 倍；今日高开 %.1f%%，现涨 %.1f%%",
			kind, st.ratio, (s.Today.Open/prev-1)*100, (s.Last()/prev-1)*100),
	}
	if m, ok := s.Factor(FactorFirstSealMinute); ok {
		parts = append(parts, fmt.Sprintf("首封 %.0f 分钟", m))
	}
	if d, ok := s.Factor(FactorChipResistanceDist); ok {
		parts = append(parts, fmt.Sprintf("阻力空间 %.1f%%", d*100))
	}
	return Plan{Side: SideBuy, Price: s.Last(), Reason: strings.Join(parts, "，"), HoldDays: f.P.HoldDays}, true
}

func (f *FirstBoard) ExitPlan(_ context.Context, s Snapshot, pos Position) (Plan, bool) {
	return Exit(s, pos, f.P.HoldDays, f.Price)
}
