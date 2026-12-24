package market

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

// SectorWeights 是板块热度的权重，存 strategy_config 的 market.sector.weights。
type SectorWeights struct {
	Pct             float64 `json:"pct"`
	Limit           float64 `json:"limit"`
	LimitRatio      float64 `json:"limit_ratio,omitempty"` // 涨停密度权重（UpLimitRatio*100），消除大盘概念股数量偏置
	Breadth         float64 `json:"breadth"`
	Overseas        float64 `json:"overseas"`
	MinMembers      int     `json:"min_members"`
	LeaderMinAmount float64 `json:"leader_min_amount"`
}

const SectorWeightsKey = "market.sector.weights"

func DefaultSectorWeights() SectorWeights {
	return SectorWeights{Pct: 1, Limit: 1, Breadth: 5, Overseas: 0.5, MinMembers: 5, LeaderMinAmount: 1e8}
}

// ParseSectorWeights 解析配置，缺的字段沿用默认值。
func ParseSectorWeights(raw string) (SectorWeights, error) {
	w := DefaultSectorWeights()
	if raw == "" {
		return w, nil
	}
	if err := json.Unmarshal([]byte(raw), &w); err != nil {
		return DefaultSectorWeights(), fmt.Errorf("market: sector weights: %w", err)
	}
	return w, nil
}

// MemberDay 是板块成分股当天的状态。
type MemberDay struct {
	Symbol      string
	PctChg      float64
	Amount      float64
	Suspended   bool
	UpStatus    string
	Consecutive int
	FirstSealAt time.Time
	SealAmount  float64
}

// SectorHeat 是一个板块的热度与轮动加速度截面。
type SectorHeat struct {
	SectorCode      string  `json:"sector_code"`
	Rank            int     `json:"rank"`
	Heat            float64 `json:"heat"`
	AvgPct          float64 `json:"avg_pct"`
	UpLimitCount    int     `json:"up_limit_count"`
	UpLimitRatio    float64 `json:"up_limit_ratio"`
	AdvanceRatio    float64 `json:"advance_ratio"`
	Amount          float64 `json:"amount"`
	AmountShare     float64 `json:"amount_share"`
	MemberCount     int     `json:"member_count"`
	LeaderSymbol    string  `json:"leader_symbol"`
	LeaderReason    string  `json:"leader_reason"`
	// CoreSymbol 是中军：上涨成员里成交额最大、且不是龙头的一只。没有就为空。
	CoreSymbol      string  `json:"core_symbol"`
	OverseasImpulse float64 `json:"overseas_impulse"`
	// 轮动速度与二阶加速度（相对前一检查点/前一日；无历史基线保持 nil，「没取到 ≠ 0」）：
	HeatDelta         *float64 `json:"heat_delta,omitempty"`
	RankDelta         *int     `json:"rank_delta,omitempty"`          // 正值表示排名上升（prevRank - currRank）
	AmountShareDelta  *float64 `json:"amount_share_delta,omitempty"`  // 成交额占比变动
	UpLimitRatioDelta *float64 `json:"up_limit_ratio_delta,omitempty"` // 涨停密度变动
	RotationAccel     *float64 `json:"rotation_accel,omitempty"`      // 二阶热度加速度 = HeatDelta - PrevHeatDelta
}

// RankSectors 计算热度并排名。members 为板块代码 → 成分股代码，impulse 为外围冲击（可为空）。
// 有效成员不足 MinMembers 的板块不排名。
func RankSectors(members map[string][]string, day map[string]MemberDay, impulse map[string]float64, w SectorWeights) []SectorHeat {
	// 计算全市场有效成交额，用于各板块 AmountShare（成交占比）归一化
	var totalMarketAmount float64
	for _, m := range day {
		if !m.Suspended && m.Amount > 0 {
			totalMarketAmount += m.Amount
		}
	}
	var out []SectorHeat
	for code, syms := range members {
		h := SectorHeat{SectorCode: code, OverseasImpulse: impulse[code]}
		var sumPct float64
		var adv int
		var limits []MemberDay
		var best *MemberDay
		var rising []MemberDay
		for _, sym := range syms {
			m, ok := day[sym]
			if !ok || m.Suspended {
				continue
			}
			h.MemberCount++
			sumPct += m.PctChg
			h.Amount += m.Amount
			if m.PctChg > 0 {
				adv++
				rising = append(rising, m)
			}
			if m.UpStatus == StatusSealed {
				h.UpLimitCount++
				limits = append(limits, m)
			}
			if m.Amount >= w.LeaderMinAmount && (best == nil || m.PctChg > best.PctChg) {
				mm := m
				best = &mm
			}
		}
		if h.MemberCount < w.MinMembers {
			continue
		}
		h.AvgPct = sumPct / float64(h.MemberCount)
		h.AdvanceRatio = float64(adv) / float64(h.MemberCount)
		h.UpLimitRatio = float64(h.UpLimitCount) / float64(h.MemberCount)
		if totalMarketAmount > 0 {
			h.AmountShare = h.Amount / totalMarketAmount
		}
		h.Heat = w.Pct*h.AvgPct + w.Limit*float64(h.UpLimitCount) + w.LimitRatio*h.UpLimitRatio*100 + w.Breadth*h.AdvanceRatio + w.Overseas*h.OverseasImpulse
		if len(limits) > 0 {
			sort.Slice(limits, func(i, j int) bool { return leaderLess(limits[i], limits[j]) })
			h.LeaderSymbol = limits[0].Symbol
			h.LeaderReason = fmt.Sprintf("%d连板", limits[0].Consecutive)
		} else if best != nil {
			h.LeaderSymbol = best.Symbol
			h.LeaderReason = "涨幅最高"
		}
		h.CoreSymbol = coreOf(rising, h.LeaderSymbol)
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Heat != out[j].Heat {
			return out[i].Heat > out[j].Heat
		}
		return out[i].SectorCode < out[j].SectorCode
	})
	for i := range out {
		out[i].Rank = i + 1
	}
	return out
}

// ApplySectorRotationDelta 计算板块相对前一检查点（prev）的一阶速度（HeatDelta/RankDelta/AmountShareDelta/UpLimitRatioDelta）
// 与相对前两检查点（prev2）的二阶热度加速度（RotationAccel = (H_t - H_{t-1}) - (H_{t-1} - H_{t-2})）。
// 无历史基线的字段保持 nil，严格遵守「没取到 ≠ 0」。
func ApplySectorRotationDelta(curr, prev, prev2 []SectorHeat) []SectorHeat {
	if len(curr) == 0 {
		return curr
	}
	out := make([]SectorHeat, len(curr))
	copy(out, curr)
	if len(prev) == 0 {
		return out
	}
	prevMap := make(map[string]SectorHeat, len(prev))
	for _, h := range prev {
		prevMap[h.SectorCode] = h
	}
	prev2Map := make(map[string]SectorHeat, len(prev2))
	for _, h := range prev2 {
		prev2Map[h.SectorCode] = h
	}
	for i := range out {
		p, ok := prevMap[out[i].SectorCode]
		if !ok {
			continue
		}
		hd := roundMicro(out[i].Heat-p.Heat, 4)
		out[i].HeatDelta = &hd
		if p.Rank > 0 && out[i].Rank > 0 {
			rd := p.Rank - out[i].Rank
			out[i].RankDelta = &rd
		}
		asd := roundMicro(out[i].AmountShare-p.AmountShare, 6)
		out[i].AmountShareDelta = &asd
		ulrd := roundMicro(out[i].UpLimitRatio-p.UpLimitRatio, 6)
		out[i].UpLimitRatioDelta = &ulrd

		if p2, ok2 := prev2Map[out[i].SectorCode]; ok2 {
			prevHD := p.Heat - p2.Heat
			accel := roundMicro((out[i].Heat-p.Heat)-prevHD, 4)
			out[i].RotationAccel = &accel
		} else if p.HeatDelta != nil {
			accel := roundMicro((out[i].Heat-p.Heat)-*p.HeatDelta, 4)
			out[i].RotationAccel = &accel
		}
	}
	return out
}

// ComputeJaccardChurn 计算连续两个截面 Top-K 板块集合的 Jaccard 换手/轮动速度指数：
// Churn = 1 - |A ∩ B| / |A ∪ B| ∈ [0, 1]。
// 0 表示主线高度持续（零轮动），1 表示 Top-K 彻底洗牌（剧烈电风扇行情）；任一集合为空返回 nil。
func ComputeJaccardChurn(prevTop, currTop []string) *float64 {
	if len(prevTop) == 0 || len(currTop) == 0 {
		return nil
	}
	setA := make(map[string]struct{}, len(prevTop))
	for _, c := range prevTop {
		if c != "" {
			setA[c] = struct{}{}
		}
	}
	setB := make(map[string]struct{}, len(currTop))
	for _, c := range currTop {
		if c != "" {
			setB[c] = struct{}{}
		}
	}
	if len(setA) == 0 || len(setB) == 0 {
		return nil
	}
	inter := 0
	union := len(setA)
	for c := range setB {
		if _, ok := setA[c]; ok {
			inter++
		} else {
			union++
		}
	}
	if union == 0 {
		return nil
	}
	churn := 1.0 - float64(inter)/float64(union)
	return floatPtr(clamp(churn, 0, 1), 4)
}

// coreOf 选中军：上涨成员里成交额最大的一只，排除龙头；成交额相同按代码排，保证结果稳定。
func coreOf(rising []MemberDay, leader string) string {
	var core *MemberDay
	for i := range rising {
		m := &rising[i]
		if m.Symbol == leader || m.Amount <= 0 {
			continue
		}
		if core == nil || m.Amount > core.Amount || (m.Amount == core.Amount && m.Symbol < core.Symbol) {
			core = m
		}
	}
	if core == nil {
		return ""
	}
	return core.Symbol
}

// leaderLess：连板高者优先；同高首次封板早者优先；再比封单额。
func leaderLess(a, b MemberDay) bool {
	if a.Consecutive != b.Consecutive {
		return a.Consecutive > b.Consecutive
	}
	if !a.FirstSealAt.Equal(b.FirstSealAt) {
		if a.FirstSealAt.IsZero() {
			return false
		}
		if b.FirstSealAt.IsZero() {
			return true
		}
		return a.FirstSealAt.Before(b.FirstSealAt)
	}
	if a.SealAmount != b.SealAmount {
		return a.SealAmount > b.SealAmount
	}
	return a.Symbol < b.Symbol
}
