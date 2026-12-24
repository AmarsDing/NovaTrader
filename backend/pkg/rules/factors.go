package rules

import "math"

// OverlayState 是外盘与系统性冲击双轴状态机的 Overlay 轴（总方案 §1.2）。
// 缺失（空值）按 Normal 处理，触发 CrisisShock 时强制覆盖开仓乘数为 0。
type OverlayState string

const (
	OverlayNormal      OverlayState = "NORMAL"
	OverlayRiskOff     OverlayState = "RISK_OFF"
	OverlayCrisisShock OverlayState = "CRISIS_SHOCK"
)

// 14 组 / 25 项高价值 A 股短线核心因子键名（与 Snapshot.Factors 及 pkg/rules/decl 共用）。
// 严格遵守「没取到 ≠ 0」：键缺失表示未取到，严禁用 0 填充。
const (
	// 情绪梯队与晋级率
	FactorPromo12         = "promo_12"          // 一进二晋级率 [0, 1]
	FactorPromo23         = "promo_23"          // 二进三晋级率 [0, 1]
	FactorPromoHigh       = "promo_high"        // 高位连板晋级率 [0, 1]
	FactorPrevTierRedRate = "prev_tier_red_rate" // 昨日涨停今日红盘率 [0, 1]
	FactorPrevTierAvgRet  = "prev_tier_avg_ret" // 昨日涨停今日平均溢价（比例）
	FactorLadderHasGap    = "ladder_has_gap"    // 连板梯队断层标志（>0.5 为 true）

	// 题材位阶与涨停质量
	FactorSectorLimitCount = "sector_limit_count" // 所属题材当日涨停家数
	FactorIsSectorLeader   = "is_sector_leader"   // 是否板块龙头（>0.5 为 true）
	FactorFirstSealMinute  = "first_seal_minute"  // 昨日首封时间（距 09:30 开盘分钟数）
	FactorPrevOpenCount    = "prev_open_count"    // 昨日炸板/开板次数
	FactorSealToFloatMV    = "seal_to_float_mv"   // 封单额 / 流通市值（如 0.015 = 1.5%）

	// 筹码与龙虎榜席位画像
	FactorChipProfitRatio    = "chip_profit_ratio"    // 筹码获利盘比例 [0, 1]
	FactorChipResistanceDist = "chip_resistance_dist" // 距上方密集套牢筹码阻力距离（比例）
	FactorLHBQuantRatio      = "lhb_quant_ratio"      // 龙虎榜量化席位占比 [0, 1]
	FactorLHBLasaRatio       = "lhb_lasa_ratio"       // 龙虎榜拉萨系占比 [0, 1]

	// 监管异动停牌空间
	FactorRegNextUpHeadroom = "reg_next_up_headroom" // 距严重异动停牌线剩余涨幅空间（比例）

	// 集合竞价微结构与预期差
	FactorAuctionWithdrawRatio  = "auction_withdraw_ratio"   // 09:15-09:20 撤单诱多率 [0, 1]
	FactorAuctionToPrevAmt      = "auction_to_prev_amt"      // 竞价成交额 / 昨日总成交额
	FactorAuctionUnmatchedBuyMV = "auction_unmatched_buy_mv" // 09:25 未匹配买单占流通市值比
	FactorGapSurprise           = "gap_surprise"             // 开盘预期差 = 实际开盘涨幅 - 预期开盘涨幅

	// Kronos 时序基础模型先验
	FactorKronosUpProb = "kronos_up_prob" // Kronos 预测上涨概率 [0, 1]
	FactorKronosVolAmp = "kronos_vol_amp" // Kronos 预测波动率放大倍数

	// 高频微结构与拥挤度
	FactorOFIZ              = "ofi_z"               // 订单流失衡 Z-Score
	FactorVPINPct           = "vpin_pct"            // VPIN 历史分位（0..1，兼容 0..100）
	FactorSectorCrowdingPct = "sector_crowding_pct" // 板块成交拥挤度分位（0..1，兼容 0..100）

	// 存量基础扩展因子与 Veto/Exit 辅助键
	FactorTurnoverRate       = "turnover_rate"
	FactorLockupRatio        = "lockup_ratio"
	FactorDelistRisk         = "delist_risk"
	FactorUnderInvestigation = "under_investigation"
	FactorLeaderBroken       = "leader_broken"
	FactorPrevOneWord        = "prev_one_word"
	FactorNoveltyScore       = "novelty_score"
	FactorVWAP               = "vwap"
	FactorLogicInvalidated   = "logic_invalidated"

	// 缠论 / 波浪结构因子（供策略与 pkg/rules/decl 使用）
	FactorChanBiDir       = "chan_bi_dir"       // 当前笔方向（+1 向上 / -1 向下）
	FactorChanPivotPos    = "chan_pivot_pos"    // 相对最近中枢位置（+1 上 / 0 内 / -1 下）
	FactorChanBeichiScore = "chan_beichi_score" // 背驰强度分（[-1, 1]，正底背驰/负顶背驰）
	FactorChanBuyPoint    = "chan_buy_point"    // 缠论买点类别（1/2/3，0 表示无买点）
	FactorWaveStage       = "wave_stage"        // 波浪阶段（1..5 推动浪，-1..-3 调整浪）
	FactorWaveRetRatio    = "wave_ret_ratio"    // 浪型回撤/延伸比值
)

// ShortlineFactors 是 A 股超短线 14 组核心因子的强类型容器。
// 所有字段均采用指针以严格表达「没取到 ≠ 0」：nil 代表缺失，绝不以 0 冒充。
type ShortlineFactors struct {
	Promo12         *float64
	Promo23         *float64
	PromoHigh       *float64
	PrevTierRedRate *float64
	PrevTierAvgRet  *float64
	LadderHasGap    *bool

	SectorLimitCount *float64
	IsSectorLeader   *bool
	FirstSealMinute  *float64
	PrevOpenCount    *float64
	SealToFloatMV    *float64

	ChipProfitRatio    *float64
	ChipResistanceDist *float64
	LHBQuantRatio      *float64
	LHBLasaRatio       *float64

	RegNextUpHeadroom *float64

	AuctionWithdrawRatio  *float64
	AuctionToPrevAmt      *float64
	AuctionUnmatchedBuyMV *float64
	GapSurprise           *float64

	KronosUpProb *float64
	KronosVolAmp *float64

	OFIZ              *float64
	VPINPct           *float64
	SectorCrowdingPct *float64

	LockupRatio  *float64
	LeaderBroken *bool
	PrevOneWord  *bool
	NoveltyScore *float64
	VWAP         *float64
}

// Float64Ptr 返回指向数值的指针，便于构造 ShortlineFactors 与测试夹具。
func Float64Ptr(v float64) *float64 { return &v }

// BoolPtr 返回指向布尔值的指针，便于构造 ShortlineFactors 与测试夹具。
func BoolPtr(v bool) *bool { return &v }

// Factor 读取快照的命名因子值。优先查 Snapshot.Factors 字典，其次查 Snapshot.Shortline。
// 严格遵守「没取到 ≠ 0」：缺失、nil、NaN 或 Inf 一律返回 (0, false)。
func (s Snapshot) Factor(key string) (float64, bool) {
	if s.Factors != nil {
		if v, ok := s.Factors[key]; ok {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return 0, false
			}
			return v, true
		}
	}
	if s.Shortline == nil {
		return 0, false
	}
	return s.Shortline.getFloat(key)
}

// FactorBool 读取布尔语义因子。字典中 >0.5 为 true，<=0.5 为 false；缺失返回 (false, false)。
func (s Snapshot) FactorBool(key string) (bool, bool) {
	if s.Factors != nil {
		if v, ok := s.Factors[key]; ok {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return false, false
			}
			return v > 0.5, true
		}
	}
	if s.Shortline == nil {
		return false, false
	}
	return s.Shortline.getBool(key)
}

func (f *ShortlineFactors) getFloat(key string) (float64, bool) {
	var p *float64
	switch key {
	case FactorPromo12:
		p = f.Promo12
	case FactorPromo23:
		p = f.Promo23
	case FactorPromoHigh:
		p = f.PromoHigh
	case FactorPrevTierRedRate:
		p = f.PrevTierRedRate
	case FactorPrevTierAvgRet:
		p = f.PrevTierAvgRet
	case FactorLadderHasGap:
		return boolPtrToFloat(f.LadderHasGap)
	case FactorSectorLimitCount:
		p = f.SectorLimitCount
	case FactorIsSectorLeader:
		return boolPtrToFloat(f.IsSectorLeader)
	case FactorFirstSealMinute:
		p = f.FirstSealMinute
	case FactorPrevOpenCount:
		p = f.PrevOpenCount
	case FactorSealToFloatMV:
		p = f.SealToFloatMV
	case FactorChipProfitRatio:
		p = f.ChipProfitRatio
	case FactorChipResistanceDist:
		p = f.ChipResistanceDist
	case FactorLHBQuantRatio:
		p = f.LHBQuantRatio
	case FactorLHBLasaRatio:
		p = f.LHBLasaRatio
	case FactorRegNextUpHeadroom:
		p = f.RegNextUpHeadroom
	case FactorAuctionWithdrawRatio:
		p = f.AuctionWithdrawRatio
	case FactorAuctionToPrevAmt:
		p = f.AuctionToPrevAmt
	case FactorAuctionUnmatchedBuyMV:
		p = f.AuctionUnmatchedBuyMV
	case FactorGapSurprise:
		p = f.GapSurprise
	case FactorKronosUpProb:
		p = f.KronosUpProb
	case FactorKronosVolAmp:
		p = f.KronosVolAmp
	case FactorOFIZ:
		p = f.OFIZ
	case FactorVPINPct:
		p = f.VPINPct
	case FactorSectorCrowdingPct:
		p = f.SectorCrowdingPct
	case FactorLockupRatio:
		p = f.LockupRatio
	case FactorLeaderBroken:
		return boolPtrToFloat(f.LeaderBroken)
	case FactorPrevOneWord:
		return boolPtrToFloat(f.PrevOneWord)
	case FactorNoveltyScore:
		p = f.NoveltyScore
	case FactorVWAP:
		p = f.VWAP
	default:
		return 0, false
	}
	if p == nil || math.IsNaN(*p) || math.IsInf(*p, 0) {
		return 0, false
	}
	return *p, true
}

func (f *ShortlineFactors) getBool(key string) (bool, bool) {
	var p *bool
	switch key {
	case FactorLadderHasGap:
		p = f.LadderHasGap
	case FactorIsSectorLeader:
		p = f.IsSectorLeader
	case FactorLeaderBroken:
		p = f.LeaderBroken
	case FactorPrevOneWord:
		p = f.PrevOneWord
	default:
		if v, ok := f.getFloat(key); ok {
			return v > 0.5, true
		}
		return false, false
	}
	if p == nil {
		return false, false
	}
	return *p, true
}

func boolPtrToFloat(p *bool) (float64, bool) {
	if p == nil {
		return 0, false
	}
	if *p {
		return 1, true
	}
	return 0, true
}

// normPercentile 把分位数统一规整到 [0, 1]（支持调用方传 0.95 或 95）。
func normPercentile(v float64) float64 {
	if v > 1.0 && v <= 100.0 {
		return v / 100.0
	}
	return v
}

// RoleTag 表达题材内个股 4 位阶角色（空间龙 / 换手人气龙 / 趋势中军 / 跟风杂毛）。
type RoleTag string

const (
	RoleUnknown        RoleTag = "unknown"
	RoleSpaceLeader    RoleTag = "space_leader"
	RoleTurnoverLeader RoleTag = "turnover_leader"
	RoleCore           RoleTag = "core"
	RoleFollower       RoleTag = "follower"
)

// ClassifyRole 根据快照连板、龙头标记与量能特征识别题材 4 位阶。信息不足返回 RoleUnknown。
func ClassifyRole(s Snapshot) RoleTag {
	isLeader, hasLeader := s.FactorBool(FactorIsSectorLeader)
	streak, hasStreak := LimitStreak(s)
	turnover, hasTurnover := s.Factor(FactorTurnoverRate)

	if hasLeader && isLeader {
		if hasStreak && streak >= 3 {
			return RoleSpaceLeader
		}
		if hasTurnover && turnover >= 0.12 {
			return RoleTurnoverLeader
		}
		return RoleSpaceLeader
	}
	if len(s.Bars) > 0 && s.Bars[len(s.Bars)-1].Amount >= 1.5e9 && hasStreak && streak <= 1 {
		return RoleCore
	}
	if hasLeader && !isLeader {
		return RoleFollower
	}
	return RoleUnknown
}
