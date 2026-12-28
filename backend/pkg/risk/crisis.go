package risk

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

// CrisisTier 表示 R17 极端流动性危机四级降仓档位。
type CrisisTier int

const (
	// CrisisNormal 常态：仓位上限 100%，无额外标的/策略限制。
	CrisisNormal CrisisTier = 0
	// CrisisLv1 一级警戒：总仓上限 60%，暂停短线策略开仓。
	CrisisLv1 CrisisTier = 1
	// CrisisLv2 二级收缩：总仓上限 40%，暂停短线且仅允许大中盘标的（或国债/逆回购）。
	CrisisLv2 CrisisTier = 2
	// CrisisLv3 三级防御：权益总仓上限 <=20%，暂停全部权益买入，仅允许国债/逆回购。
	CrisisLv3 CrisisTier = 3
)

func (t CrisisTier) String() string {
	switch t {
	case CrisisNormal:
		return "NORMAL"
	case CrisisLv1:
		return "LV1"
	case CrisisLv2:
		return "LV2"
	case CrisisLv3:
		return "LV3"
	default:
		return fmt.Sprintf("UNKNOWN(%d)", int(t))
	}
}

// PositionCap 返回该危机档位的默认最大权益仓位比例。
func (t CrisisTier) PositionCap() float64 {
	return t.PositionCapWith(DefaultCrisisConfig())
}

// PositionCapWith 返回按配置计算的最大权益仓位比例。
func (t CrisisTier) PositionCapWith(cfg CrisisConfig) float64 {
	cfg = withCrisisDefaults(cfg)
	switch t {
	case CrisisNormal:
		return 1.0
	case CrisisLv1:
		return cfg.Lv1MaxPos
	case CrisisLv2:
		return cfg.Lv2MaxPos
	case CrisisLv3:
		return cfg.Lv3MaxPos
	default:
		// 未知档位按 Fail-Closed 取最严上限。
		return cfg.Lv3MaxPos
	}
}

// CrisisConfig 定义 R17 危机识别阈值、四级仓位上限与右侧恢复参数。
type CrisisConfig struct {
	// 4 项危机指标触发阈值
	LimitDownThreshold       int     `json:"limit_down_threshold"`        // 跌停家数 >= 50
	MicroExcess3DThreshold   float64 `json:"micro_excess_3d_threshold"`   // 微盘相对沪深300 3日超额 <= -0.06 (-6%)
	FuturesDiscountThreshold float64 `json:"futures_discount_threshold"`  // 股指期货年化贴水 > 0.15 (15%)
	PortfolioDTLThreshold    float64 `json:"portfolio_dtl_threshold"`     // 组合 DTL >= 3.0 天
	PortfolioDTLSpikeRatio   float64 `json:"portfolio_dtl_spike_ratio"`   // 组合 DTL 相对基线突增倍数 >= 2.0 且 DTL > 1.0 天
	PortfolioDTLSpikeMinDays float64 `json:"portfolio_dtl_spike_min_days"` // DTL 突增生效的最小绝对天数（默认 1.0 天）

	// 四级仓位上限
	Lv1MaxPos float64 `json:"lv1_max_pos"` // 默认 0.60
	Lv2MaxPos float64 `json:"lv2_max_pos"` // 默认 0.40
	Lv3MaxPos float64 `json:"lv3_max_pos"` // 默认 0.20

	// 严格右侧恢复参数
	RecoveryLimitDownMax int     `json:"recovery_limit_down_max"` // 跌停家数需严格 < 15
	RecoveryConfirmDays  int     `json:"recovery_confirm_days"`   // 需连续 2 个交易日满足健康条件
	RecoveryStepPct      float64 `json:"recovery_step_pct"`       // 达标后每日阶梯恢复 +20%
}

// DefaultCrisisConfig 返回 R17 危机流动性守卫默认配置。
func DefaultCrisisConfig() CrisisConfig {
	return CrisisConfig{
		LimitDownThreshold:       50,
		MicroExcess3DThreshold:   -0.06,
		FuturesDiscountThreshold: 0.15,
		PortfolioDTLThreshold:    3.0,
		PortfolioDTLSpikeRatio:   2.0,
		PortfolioDTLSpikeMinDays: 1.0,
		Lv1MaxPos:                0.60,
		Lv2MaxPos:                0.40,
		Lv3MaxPos:                0.20,
		RecoveryLimitDownMax:     15,
		RecoveryConfirmDays:      2,
		RecoveryStepPct:          0.20,
	}
}

func withCrisisDefaults(cfg CrisisConfig) CrisisConfig {
	def := DefaultCrisisConfig()
	if cfg.LimitDownThreshold <= 0 {
		cfg.LimitDownThreshold = def.LimitDownThreshold
	}
	if cfg.MicroExcess3DThreshold >= 0 {
		cfg.MicroExcess3DThreshold = def.MicroExcess3DThreshold
	}
	if cfg.FuturesDiscountThreshold <= 0 {
		cfg.FuturesDiscountThreshold = def.FuturesDiscountThreshold
	}
	if cfg.PortfolioDTLThreshold <= 0 {
		cfg.PortfolioDTLThreshold = def.PortfolioDTLThreshold
	}
	if cfg.PortfolioDTLSpikeRatio <= 0 {
		cfg.PortfolioDTLSpikeRatio = def.PortfolioDTLSpikeRatio
	}
	if cfg.PortfolioDTLSpikeMinDays <= 0 {
		cfg.PortfolioDTLSpikeMinDays = def.PortfolioDTLSpikeMinDays
	}
	if cfg.Lv1MaxPos <= 0 || cfg.Lv1MaxPos > 1 {
		cfg.Lv1MaxPos = def.Lv1MaxPos
	}
	if cfg.Lv2MaxPos <= 0 || cfg.Lv2MaxPos > cfg.Lv1MaxPos {
		cfg.Lv2MaxPos = def.Lv2MaxPos
	}
	if cfg.Lv3MaxPos <= 0 || cfg.Lv3MaxPos > cfg.Lv2MaxPos {
		cfg.Lv3MaxPos = def.Lv3MaxPos
	}
	if cfg.RecoveryLimitDownMax <= 0 {
		cfg.RecoveryLimitDownMax = def.RecoveryLimitDownMax
	}
	if cfg.RecoveryConfirmDays <= 0 {
		cfg.RecoveryConfirmDays = def.RecoveryConfirmDays
	}
	if cfg.RecoveryStepPct <= 0 || cfg.RecoveryStepPct > 1 {
		cfg.RecoveryStepPct = def.RecoveryStepPct
	}
	return cfg
}

// CrisisMetrics 是驱动 R17 的 4 项实时危机指标与右侧恢复健康指标。
// 所有数值指标采用指针语义，严守「没取到 != 0」：nil 表示该项缺失，绝不用 0 冒充。
type CrisisMetrics struct {
	// LimitDownCount 全市场非 ST 跌停家数（>= 50 触发危机；右侧恢复要求 < 15）。
	LimitDownCount *int `json:"limit_down_count,omitempty"`
	// MicroVsCSI300Excess3D 微盘股指数相对沪深 300 近 3 日超额收益（如 -0.06 表示 -6%，<= -0.06 触发）。
	MicroVsCSI300Excess3D *float64 `json:"micro_vs_csi300_excess_3d,omitempty"`
	// FuturesAnnualizedDiscount 股指期货年化贴水率（正数表示贴水，如 0.16 表示 16%，> 0.15 触发）。
	FuturesAnnualizedDiscount *float64 `json:"futures_annualized_discount,omitempty"`
	// PortfolioDTL 当前组合变现天数 Days-To-Liquidate（>= 3.0 天或较基线突增触发）。
	PortfolioDTL *float64 `json:"portfolio_dtl,omitempty"`
	// PortfolioDTLBaseline 组合常态 DTL 基线（可选，用于识别相对基线的 DTL 突增）。
	PortfolioDTLBaseline *float64 `json:"portfolio_dtl_baseline,omitempty"`
	// MarketMedianReturn 全市场个股涨跌幅中位数（右侧恢复要求严格 > 0）。
	MarketMedianReturn *float64 `json:"market_median_return,omitempty"`
	// AsOf 采集时刻。
	AsOf time.Time `json:"as_of,omitempty"`
}

// CrisisState 是 CrisisLiquidityGuard 对外暴露的只读快照，可直接传入 Input.Crisis 供 R17 规则执行。
type CrisisState struct {
	Tier                   CrisisTier `json:"tier"`
	EffectiveMaxPos        float64    `json:"effective_max_pos"`
	Triggers               []string   `json:"triggers,omitempty"`
	ConsecutiveHealthyDays int        `json:"consecutive_healthy_days"`
	Recovering             bool       `json:"recovering"`
	LastCloseDay           string     `json:"last_close_day,omitempty"`
	UpdatedAt              time.Time  `json:"updated_at,omitempty"`
	// Observed 表示至少收到过一项真实指标。为 false 时 Normal 只是初始值，不代表市场正常。
	Observed bool `json:"observed"`
}

// observed 判断这组指标里有没有真实读数。
func (m CrisisMetrics) observed() bool {
	return m.LimitDownCount != nil || m.MicroVsCSI300Excess3D != nil || m.FuturesAnnualizedDiscount != nil || m.PortfolioDTL != nil
}

// EvaluateCrisisMetrics 按 4 项危机指标无状态评估当前瞬时危机等级与命中原因。
// 命中 0/1/2/3+ 项分别映射 Normal / Lv1 / Lv2 / Lv3。
func EvaluateCrisisMetrics(m CrisisMetrics, cfg CrisisConfig) (CrisisTier, []string) {
	cfg = withCrisisDefaults(cfg)
	var triggers []string

	if m.LimitDownCount != nil && *m.LimitDownCount >= cfg.LimitDownThreshold {
		triggers = append(triggers, fmt.Sprintf("全市场跌停 %d 家（≥%d）", *m.LimitDownCount, cfg.LimitDownThreshold))
	}
	if m.MicroVsCSI300Excess3D != nil && *m.MicroVsCSI300Excess3D <= cfg.MicroExcess3DThreshold+1e-9 {
		triggers = append(triggers, fmt.Sprintf("微盘3日相对沪深300超额 %.2f%%（≤%.1f%%）", *m.MicroVsCSI300Excess3D*100, cfg.MicroExcess3DThreshold*100))
	}
	if m.FuturesAnnualizedDiscount != nil && *m.FuturesAnnualizedDiscount > cfg.FuturesDiscountThreshold+1e-9 {
		triggers = append(triggers, fmt.Sprintf("股指期货年化贴水 %.2f%%（>%.1f%%）", *m.FuturesAnnualizedDiscount*100, cfg.FuturesDiscountThreshold*100))
	}
	if dtlTriggered, reason := evalDTLSpike(m, cfg); dtlTriggered {
		triggers = append(triggers, reason)
	}

	switch len(triggers) {
	case 0:
		return CrisisNormal, nil
	case 1:
		return CrisisLv1, triggers
	case 2:
		return CrisisLv2, triggers
	default:
		return CrisisLv3, triggers
	}
}

func evalDTLSpike(m CrisisMetrics, cfg CrisisConfig) (bool, string) {
	if m.PortfolioDTL == nil {
		return false, ""
	}
	dtl := *m.PortfolioDTL
	if dtl >= cfg.PortfolioDTLThreshold-1e-9 {
		return true, fmt.Sprintf("组合DTL突增至 %.2f 天（≥%.1f天）", dtl, cfg.PortfolioDTLThreshold)
	}
	if m.PortfolioDTLBaseline != nil && *m.PortfolioDTLBaseline > 0 {
		ratio := dtl / *m.PortfolioDTLBaseline
		if dtl > cfg.PortfolioDTLSpikeMinDays+1e-9 && ratio >= cfg.PortfolioDTLSpikeRatio-1e-9 {
			return true, fmt.Sprintf("组合DTL突增至 %.2f 天（基线 %.2f 天的 %.2f 倍）", dtl, *m.PortfolioDTLBaseline, ratio)
		}
	}
	return false, ""
}

// CrisisLiquidityGuard 是 R17 极端流动性危机四级降仓与右侧恢复状态机。并发安全。
// 铁律：
//   - 降仓快速响应（盘中/收盘均可即时升级到更严档位，立刻锁低仓位上限）；
//   - 恢复严格右侧（盘中永不放松；收盘须连续 2 个交易日满足跌停 < 15 且全市场中位数收红，才按 +20%/日阶梯恢复）。
type CrisisLiquidityGuard struct {
	mu    sync.RWMutex
	cfg   CrisisConfig
	state CrisisState
}

// NewCrisisLiquidityGuard 创建常态初始的 R17 危机流动性守卫。
func NewCrisisLiquidityGuard(cfg CrisisConfig) *CrisisLiquidityGuard {
	cfg = withCrisisDefaults(cfg)
	return &CrisisLiquidityGuard{
		cfg: cfg,
		state: CrisisState{
			Tier:            CrisisNormal,
			EffectiveMaxPos: 1.0,
		},
	}
}

// State 返回当前危机状态的副本。
func (g *CrisisLiquidityGuard) State() CrisisState {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return cloneCrisisState(g.state)
}

// Reset 人工或测试重置到常态（实盘应由合规流程触发）。
func (g *CrisisLiquidityGuard) Reset(now time.Time) CrisisState {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.state = CrisisState{
		Tier:            CrisisNormal,
		EffectiveMaxPos: 1.0,
		UpdatedAt:       now,
	}
	return cloneCrisisState(g.state)
}

// EvaluateIntraday 盘中实时评估 4 项危机指标。
// 盘中只允许向下升级（更严降仓），绝不在盘中放松仓位或递增右侧恢复天数。
func (g *CrisisLiquidityGuard) EvaluateIntraday(m CrisisMetrics, now time.Time) CrisisState {
	g.mu.Lock()
	defer g.mu.Unlock()

	rawTier, triggers := EvaluateCrisisMetrics(m, g.cfg)
	g.state.UpdatedAt = now
	g.state.Observed = g.state.Observed || m.observed()
	if rawTier > g.state.Tier {
		g.escalateLocked(rawTier, triggers)
	} else if rawTier > CrisisNormal {
		// 危机仍未解除：刷新触发原因，严禁累积健康天数，确保仓位不高于当前档位上限。
		capForTier := rawTier.PositionCapWith(g.cfg)
		if capForTier < g.state.EffectiveMaxPos {
			g.state.EffectiveMaxPos = capForTier
		}
		g.state.Triggers = triggers
		g.state.ConsecutiveHealthyDays = 0
		g.state.Recovering = false
	}
	return cloneCrisisState(g.state)
}

// EvaluateDayClose 在每个交易日收盘后更新危机状态与严格右侧恢复进度。
// tradingDay 格式如 "2026-10-09"；同一交易日重复调用时除升级危机外保持幂等。
func (g *CrisisLiquidityGuard) EvaluateDayClose(tradingDay string, m CrisisMetrics, now time.Time) CrisisState {
	g.mu.Lock()
	defer g.mu.Unlock()

	rawTier, triggers := EvaluateCrisisMetrics(m, g.cfg)
	g.state.UpdatedAt = now
	g.state.Observed = g.state.Observed || m.observed()

	// 同一交易日已结算过：仅允许突发恶化升级，不重复递增健康天数或重复提仓。
	if tradingDay != "" && tradingDay == g.state.LastCloseDay {
		if rawTier > g.state.Tier {
			g.escalateLocked(rawTier, triggers)
		}
		return cloneCrisisState(g.state)
	}
	g.state.LastCloseDay = tradingDay

	// 1. 危机恶化或仍处于新触发状态：立即升级并清零恢复计数。
	if rawTier > g.state.Tier {
		g.escalateLocked(rawTier, triggers)
		return cloneCrisisState(g.state)
	}
	if rawTier > CrisisNormal {
		g.state.Triggers = triggers
		g.state.ConsecutiveHealthyDays = 0
		g.state.Recovering = false
		if capForRaw := rawTier.PositionCapWith(g.cfg); capForRaw < g.state.EffectiveMaxPos {
			g.state.EffectiveMaxPos = capForRaw
		}
		return cloneCrisisState(g.state)
	}

	// 2. 已是满仓常态且无危机触发：维持常态。
	if g.state.Tier == CrisisNormal && g.state.EffectiveMaxPos >= 1.0-1e-9 {
		g.state.EffectiveMaxPos = 1.0
		g.state.Triggers = nil
		g.state.ConsecutiveHealthyDays = 0
		g.state.Recovering = false
		return cloneCrisisState(g.state)
	}

	// 3. 处于危机降仓或右侧爬坡阶段，检查严格右侧健康日条件（Fail-Closed：缺任一指标不视为健康）：
	//    跌停家数 < 15 且 全市场涨跌幅中位数 > 0。
	healthy := m.LimitDownCount != nil &&
		*m.LimitDownCount < g.cfg.RecoveryLimitDownMax &&
		m.MarketMedianReturn != nil &&
		*m.MarketMedianReturn > 0

	if !healthy {
		g.state.ConsecutiveHealthyDays = 0
		return cloneCrisisState(g.state)
	}

	g.state.ConsecutiveHealthyDays++
	if g.state.ConsecutiveHealthyDays < g.cfg.RecoveryConfirmDays {
		// 尚未满连续 2 个健康交易日，严格等待，不提仓。
		return cloneCrisisState(g.state)
	}

	// 连续健康日达标：按 +20%/日 阶梯恢复仓位上限，并同步平滑下调档位。
	nextPos := math.Round((g.state.EffectiveMaxPos+g.cfg.RecoveryStepPct)*10000) / 10000
	if nextPos >= 1.0-1e-9 {
		g.state.EffectiveMaxPos = 1.0
		g.state.Tier = CrisisNormal
		g.state.Triggers = nil
		g.state.Recovering = false
		g.state.ConsecutiveHealthyDays = 0
		return cloneCrisisState(g.state)
	}

	g.state.EffectiveMaxPos = nextPos
	g.state.Tier = tierForEffectiveCap(nextPos, g.cfg)
	g.state.Recovering = true
	return cloneCrisisState(g.state)
}

func (g *CrisisLiquidityGuard) escalateLocked(target CrisisTier, triggers []string) {
	g.state.Tier = target
	targetCap := target.PositionCapWith(g.cfg)
	if g.state.EffectiveMaxPos <= 0 || targetCap < g.state.EffectiveMaxPos {
		g.state.EffectiveMaxPos = targetCap
	}
	g.state.Triggers = append([]string(nil), triggers...)
	g.state.ConsecutiveHealthyDays = 0
	g.state.Recovering = false
}

func tierForEffectiveCap(cap float64, cfg CrisisConfig) CrisisTier {
	switch {
	case cap <= cfg.Lv3MaxPos+1e-9:
		return CrisisLv3
	case cap <= cfg.Lv2MaxPos+1e-9:
		return CrisisLv2
	case cap <= cfg.Lv1MaxPos+1e-9:
		return CrisisLv1
	default:
		return CrisisNormal
	}
}

func cloneCrisisState(s CrisisState) CrisisState {
	out := s
	if len(s.Triggers) > 0 {
		out.Triggers = append([]string(nil), s.Triggers...)
	}
	return out
}

// isBondOrRepo 判断标的是否属于国债/国债逆回购/场内货币与利率债 ETF（Lv3 唯一放行资产）。
func isBondOrRepo(o Order) bool {
	tier := strings.ToLower(strings.TrimSpace(o.MarketCapTier))
	if tier == "bond" || tier == "repo" {
		return true
	}
	tag := strings.ToLower(strings.TrimSpace(o.StrategyTag))
	if tag == "bond_repo" || tag == "repo" || tag == "bond" || tag == "cash_management" {
		return true
	}
	sym := strings.ToUpper(strings.TrimSpace(o.Symbol))
	// 沪市国债逆回购 204xxx.SH，深市国债逆回购 1318xx.SZ，常见国债/货币 ETF（511xxx.SH）
	if strings.HasPrefix(sym, "204") && strings.HasSuffix(sym, ".SH") {
		return true
	}
	if strings.HasPrefix(sym, "1318") && strings.HasSuffix(sym, ".SZ") {
		return true
	}
	if strings.HasPrefix(sym, "511") && strings.HasSuffix(sym, ".SH") {
		return true
	}
	return false
}

// isShortTermOrder 判断买单是否属于超短线/短线策略（Lv1/Lv2 停开）。
func isShortTermOrder(o Order) bool {
	tag := strings.ToLower(strings.TrimSpace(o.StrategyTag))
	switch tag {
	case "short_term", "short", "ultra_short", "firstboard", "leader_relay", "auction_strong", "volume_breakout", "pullback":
		return true
	}
	if o.ExpectedHoldDays != nil && *o.ExpectedHoldDays <= 5 {
		return true
	}
	return false
}

// isLargeMidCap 判断标的是否明确为大盘或中盘（Lv2 准入要求，空值按 Fail-Closed 视为不满足）。
func isLargeMidCap(o Order) bool {
	switch strings.ToLower(strings.TrimSpace(o.MarketCapTier)) {
	case "large", "mid", "large_mid":
		return true
	default:
		return false
	}
}

// ruleCrisis 执行 R17 危机流动性四级降仓与右侧恢复门禁。
// 卖出永远放行；买入按当前 CrisisState（或瞬时 CrisisMetrics）执行分级禁买与仓位节流。
func ruleCrisis(in *Input, p *Params, vol int) outcome {
	if in.Order.Side != Buy {
		return pass(vol)
	}
	var st CrisisState
	switch {
	case in.Crisis != nil:
		st = *in.Crisis
	case in.CrisisMetrics != nil:
		tier, triggers := EvaluateCrisisMetrics(*in.CrisisMetrics, p.Crisis)
		st = CrisisState{
			Tier:            tier,
			EffectiveMaxPos: tier.PositionCapWith(p.Crisis),
			Triggers:        triggers,
			Observed:        in.CrisisMetrics.observed(),
		}
	default:
		return passNote(vol, Unchecked+"：危机流动性指标")
	}

	cfg := withCrisisDefaults(p.Crisis)
	tierCap := st.Tier.PositionCapWith(cfg)
	effCap := st.EffectiveMaxPos
	if effCap <= 0 || effCap > tierCap {
		effCap = tierCap
	}
	if st.Tier == CrisisNormal && effCap >= 1.0-1e-9 {
		if !st.Observed {
			return passNote(vol, Unchecked+"：危机流动性指标")
		}
		return pass(vol)
	}

	o := in.Order
	bondOrRepo := isBondOrRepo(o)

	switch st.Tier {
	case CrisisNormal:
		// 常态或右侧恢复爬坡阶段（EffectiveMaxPos < 1.0），无标的/策略禁令，仅走下方仓位节流。
	case CrisisLv1:
		if bondOrRepo {
			return passNote(vol, "危机 Lv1 放行国债/逆回购")
		}
		if isShortTermOrder(o) {
			return reject("危机 Lv1（仓位上限 %.0f%%）：暂停短线策略开仓", effCap*100)
		}
	case CrisisLv2:
		if bondOrRepo {
			return passNote(vol, "危机 Lv2 放行国债/逆回购")
		}
		if isShortTermOrder(o) {
			return reject("危机 Lv2（仓位上限 %.0f%%）：暂停短线策略开仓", effCap*100)
		}
		if !isLargeMidCap(o) {
			return reject("危机 Lv2（仓位上限 %.0f%%）：仅允许大中盘标的，当前市值分档 %q 不满足", effCap*100, o.MarketCapTier)
		}
	case CrisisLv3:
		if !bondOrRepo {
			return reject("危机 Lv3（仓位上限 %.0f%%）：暂停全部权益买入，仅允许国债/逆回购", effCap*100)
		}
		return passNote(vol, "危机 Lv3 放行国债/逆回购")
	default:
		// 未知危机档位按 Fail-Closed 视同 Lv3 处理，与 PositionCapWith 保持一致。
		if !bondOrRepo {
			return reject("危机未知档位 %s（Fail-Closed 按 Lv3，仓位上限 %.0f%%）：暂停全部权益买入，仅允许国债/逆回购", st.Tier, effCap*100)
		}
		return passNote(vol, fmt.Sprintf("危机未知档位 %s（Fail-Closed 按 Lv3）放行国债/逆回购", st.Tier))
	}

	// 国债/逆回购不受权益总仓节流限制。
	if bondOrRepo {
		return pass(vol)
	}

	// 权益总仓节流：取 MaxTotalPct 与危机有效上限的较小值（右侧恢复至 80% 阶段同样受限）。
	maxCap := effCap
	if p.MaxTotalPct > 0 && p.MaxTotalPct < maxCap {
		maxCap = p.MaxTotalPct
	}
	if in.Account.Equity <= 0 {
		return reject("危机 %s 仓位节流需要有效账户权益", st.Tier)
	}
	used := pending(in, nil)
	for _, h := range in.Account.Holdings {
		used += h.MarketValue
	}
	label := fmt.Sprintf("R17危机%s总仓(%.0f%%)", st.Tier, effCap*100)
	return capRule(in, vol, in.Account.Equity*maxCap, used, label)
}

// ---------------------------------------------------------------------------
// R19 实时组合 VaR / CVaR（Expected Shortfall）尾风险预算
// ---------------------------------------------------------------------------

// PortfolioTailInput 是 ComputePortfolioVaRCVaR 的入参。
//   - Weights: 各标的相对账户权益的权重（symbol -> w_i，例如 0.05 表示 5% 仓位）。
//   - Returns: 各标的按时间升序排列的历史日收益率序列（用于历史模拟与样本协方差估计）。
//   - VolatilityOverrides: 缺少历史序列时的单日波动率覆盖（用于参数法兜底）。
//   - Alpha: 尾部概率（默认 0.05 即 95% 置信度，支持 (0, 0.5) 任意置信水平）。
//   - DefaultCorrelation: 仅使用 VolatilityOverrides 兜底时的跨标的默认相关系数（默认 0.35）。
type PortfolioTailInput struct {
	Weights             map[string]float64   `json:"weights"`
	Returns             map[string][]float64 `json:"returns,omitempty"`
	VolatilityOverrides map[string]float64   `json:"volatility_overrides,omitempty"`
	Alpha               float64              `json:"alpha,omitempty"`
	DefaultCorrelation  float64              `json:"default_correlation,omitempty"`
}

// PortfolioTailRisk 是组合单日 VaR / CVaR 预算测算结果（正数表示损失比例，如 0.025 = 2.5%）。
// 严守「没取到 ≠ 0」：参数无效或持仓缺乏收益/波动率数据时指标指针为 nil。
type PortfolioTailRisk struct {
	Alpha            float64  `json:"alpha"`
	Method           string   `json:"method"` // "hybrid" | "parametric" | "empty" | "unavailable"
	SampleDays       int      `json:"sample_days"`
	DailyVolatility  *float64 `json:"daily_volatility,omitempty"`
	VaR              *float64 `json:"var,omitempty"`
	CVaR             *float64 `json:"cvar,omitempty"`
	HistoricalVaR    *float64 `json:"historical_var,omitempty"`
	HistoricalCVaR   *float64 `json:"historical_cvar,omitempty"`
	ParametricVaR    *float64 `json:"parametric_var,omitempty"`
	ParametricCVaR   *float64 `json:"parametric_cvar,omitempty"`
	GrossExposure    float64  `json:"gross_exposure"`
	CoveredExposure  float64  `json:"covered_exposure"`
	UncoveredSymbols []string `json:"uncovered_symbols,omitempty"`
}

// PortfolioCVaRDecision 是 R19 组合事前 CVaR 尾风险预算校验结论。
type PortfolioCVaRDecision struct {
	Allowed  bool              `json:"allowed"`
	Budget   float64           `json:"budget"`
	PreRisk  PortfolioTailRisk `json:"pre_risk"`
	PostRisk PortfolioTailRisk `json:"post_risk"`
	Reason   string            `json:"reason,omitempty"`
}

// ComputePortfolioVaRCVaR 计算组合实时单日 VaR 与 CVaR（Expected Shortfall）。
//   - 当存在对齐历史日收益率序列（T >= 2）时，按组合历史收益 R_t = Σ w_i r_{i,t} 计算
//     样本波动率 σ_p = sqrt(w^T Σ w) 与正态参数法 VaR/CVaR；
//   - 当 T >= ceil(1/alpha)（如 95% 需 >= 20 日）时，同时计算精确 Acerbi-Tasche 历史法 VaR/CVaR，
//     并取保守上包络 max(Historical, Parametric) 作为综合有效 VaR/CVaR（method="hybrid"），
//     兼顾 A 股跌停肥尾风险与低波期估计稳健性；
//   - 对缺少历史序列但提供 VolatilityOverrides 的标的，按相关系数 rho（默认 0.35）合并进参数方差；
//   - 严守「没取到 ≠ 0」：无有效持仓数据覆盖时返回 nil 指针，绝不用 0 冒充。
func ComputePortfolioVaRCVaR(in PortfolioTailInput) PortfolioTailRisk {
	alpha := in.Alpha
	if alpha == 0 {
		alpha = 0.05
	}
	if math.IsNaN(alpha) || math.IsInf(alpha, 0) || alpha <= 0 || alpha >= 0.5 {
		return PortfolioTailRisk{Alpha: alpha, Method: "unavailable"}
	}
	rho := in.DefaultCorrelation
	if rho == 0 {
		rho = 0.35
	}
	if math.IsNaN(rho) || math.IsInf(rho, 0) {
		rho = 0.35
	}
	if rho < 0 {
		rho = 0
	} else if rho > 1 {
		rho = 1
	}

	// 汇总有效正权重标的。
	weights := map[string]float64{}
	var syms []string
	gross := 0.0
	for sym, w := range in.Weights {
		if math.IsNaN(w) || math.IsInf(w, 0) || w <= 0 {
			continue
		}
		weights[sym] = w
		syms = append(syms, sym)
		gross += w
	}
	sort.Strings(syms)

	if gross <= 1e-12 {
		z := 0.0
		return PortfolioTailRisk{
			Alpha:           alpha,
			Method:          "empty",
			DailyVolatility: &z,
			VaR:             &z,
			CVaR:            &z,
		}
	}

	// 划分有历史收益率序列的标的与仅靠波动率兜底的标的。
	var retSyms []string
	var volOnlySyms []string
	var uncovered []string
	minLen := -1
	covered := 0.0

	for _, sym := range syms {
		if series := finiteTrailingReturns(in.Returns[sym]); len(series) >= 2 {
			retSyms = append(retSyms, sym)
			covered += weights[sym]
			if minLen < 0 || len(series) < minLen {
				minLen = len(series)
			}
			continue
		}
		if v, ok := in.VolatilityOverrides[sym]; ok && !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0 {
			volOnlySyms = append(volOnlySyms, sym)
			covered += weights[sym]
			continue
		}
		uncovered = append(uncovered, sym)
	}

	out := PortfolioTailRisk{
		Alpha:            alpha,
		GrossExposure:    gross,
		CoveredExposure:  covered,
		UncoveredSymbols: uncovered,
	}
	if covered <= 1e-12 {
		out.Method = "unavailable"
		return out
	}

	// 1. 历史组合收益率序列与样本波动率（精确等价于 sqrt(w^T Σ w)）。
	var histVar float64
	var histSigma float64
	var portReturns []float64
	if len(retSyms) > 0 && minLen >= 2 {
		out.SampleDays = minLen
		portReturns = make([]float64, minLen)
		for _, sym := range retSyms {
			series := finiteTrailingReturns(in.Returns[sym])
			tail := series[len(series)-minLen:]
			w := weights[sym]
			for t := 0; t < minLen; t++ {
				portReturns[t] += w * tail[t]
			}
		}
		mean := 0.0
		for _, r := range portReturns {
			mean += r
		}
		mean /= float64(minLen)
		ss := 0.0
		for _, r := range portReturns {
			d := r - mean
			ss += d * d
		}
		histVar = ss / float64(minLen-1)
		if histVar < 0 {
			histVar = 0
		}
		histSigma = math.Sqrt(histVar)
	}

	// 2. 合并参数法波动率覆盖（若存在缺历史序列的标的，按 rho 合并成对协方差）。
	var overrideVar float64
	var overrideLinear float64
	for i, s1 := range volOnlySyms {
		c1 := weights[s1] * in.VolatilityOverrides[s1]
		overrideLinear += c1
		overrideVar += c1 * c1
		for j := i + 1; j < len(volOnlySyms); j++ {
			s2 := volOnlySyms[j]
			c2 := weights[s2] * in.VolatilityOverrides[s2]
			overrideVar += 2 * rho * c1 * c2
		}
	}
	totalVar := histVar + overrideVar
	if histSigma > 0 && overrideLinear > 0 {
		totalVar += 2 * rho * histSigma * overrideLinear
	}
	if totalVar < 0 {
		totalVar = 0
	}
	sigma := math.Sqrt(totalVar)
	out.DailyVolatility = &sigma

	// 3. 正态参数法 VaR / CVaR（零均值保守口径：z_α * σ 与 φ(z_α)/α * σ）。
	zAlpha := invNormalCDF(1.0 - alpha)
	pVaR := zAlpha * sigma
	pCVaR := (normalPDF(zAlpha) / alpha) * sigma
	out.ParametricVaR = &pVaR
	out.ParametricCVaR = &pCVaR

	// 4. 当全部已覆盖标的都有足够长度的历史序列（T >= ceil(1/alpha)）时，计算 Acerbi-Tasche 历史尾损并取保守上包络。
	minTailN := int(math.Ceil(1.0/alpha - 1e-12))
	if len(volOnlySyms) == 0 && len(portReturns) >= minTailN {
		hVaR, hCVaR := empiricalLossVaRCVaR(portReturns, alpha)
		out.HistoricalVaR = &hVaR
		out.HistoricalCVaR = &hCVaR
		effVaR := math.Max(hVaR, pVaR)
		effCVaR := math.Max(hCVaR, pCVaR)
		out.VaR = &effVaR
		out.CVaR = &effCVaR
		out.Method = "hybrid"
		return out
	}

	effVaR := pVaR
	effCVaR := pCVaR
	out.VaR = &effVaR
	out.CVaR = &effCVaR
	out.Method = "parametric"
	return out
}

// CheckPortfolioCVaRBudget 执行 R19 事前增量 CVaR 尾风险预算校验：CVaR(w + Δw) <= maxCVaR。
//   - maxCVaR <= 0 时视为未启用预算，直接放行；
//   - addWeight <= 0（卖出/减仓）永远放行；
//   - 预算启用且新增买单后无法计算 CVaR（数据缺失）时按 Fail-Closed 拦截。
func CheckPortfolioCVaRBudget(preInput PortfolioTailInput, addSymbol string, addWeight float64, maxCVaR float64) PortfolioCVaRDecision {
	pre := ComputePortfolioVaRCVaR(preInput)
	dec := PortfolioCVaRDecision{
		Allowed: true,
		Budget:  maxCVaR,
		PreRisk: pre,
	}
	if math.IsNaN(maxCVaR) || math.IsInf(maxCVaR, 0) {
		dec.PostRisk = pre
		dec.Allowed = false
		dec.Reason = "组合 CVaR 预算阈值非有限数（Fail-Closed）"
		return dec
	}
	if math.IsNaN(addWeight) || math.IsInf(addWeight, 0) {
		dec.PostRisk = pre
		dec.Allowed = false
		dec.Reason = "组合 CVaR 增量权重非有限数（Fail-Closed）"
		return dec
	}
	if addWeight <= 0 {
		dec.PostRisk = pre
		return dec
	}
	postWeights := make(map[string]float64, len(preInput.Weights)+1)
	for k, v := range preInput.Weights {
		postWeights[k] = v
	}
	postWeights[addSymbol] += addWeight
	postInput := preInput
	postInput.Weights = postWeights
	post := ComputePortfolioVaRCVaR(postInput)
	dec.PostRisk = post

	if maxCVaR <= 0 {
		return dec
	}
	if post.CVaR == nil || len(post.UncoveredSymbols) > 0 {
		dec.Allowed = false
		dec.Reason = "组合 CVaR 预算校验失败：缺少标的收益/波动率数据（Fail-Closed）"
		return dec
	}
	if *post.CVaR > maxCVaR+1e-9 {
		dec.Allowed = false
		dec.Reason = fmt.Sprintf("组合日度 CVaR(%.0f%%) 将达 %.2f%%，超过预算上限 %.2f%%",
			(1-post.Alpha)*100, *post.CVaR*100, maxCVaR*100)
		return dec
	}
	return dec
}

func finiteTrailingReturns(xs []float64) []float64 {
	if len(xs) == 0 {
		return nil
	}
	// 从末尾向前找最长连续有限段，避免把中间缺口误拼进对齐窗口。
	start := len(xs)
	for start > 0 {
		v := xs[start-1]
		if math.IsNaN(v) || math.IsInf(v, 0) {
			break
		}
		start--
	}
	return xs[start:]
}

func empiricalLossVaRCVaR(returns []float64, alpha float64) (varLoss, cvarLoss float64) {
	sorted := append([]float64(nil), returns...)
	sort.Float64s(sorted)
	n := len(sorted)
	idx := int(math.Ceil(alpha*float64(n)-1e-12)) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= n {
		idx = n - 1
	}
	aN := alpha * float64(n)
	k := int(math.Floor(aN))
	frac := aN - float64(k)
	sum := 0.0
	for i := 0; i < k; i++ {
		sum += sorted[i]
	}
	if frac > 0 && k < n {
		sum += frac * sorted[k]
	}
	tailMean := sum / aN
	varLoss = math.Max(0, -sorted[idx])
	cvarLoss = math.Max(0, -tailMean)
	if cvarLoss < varLoss {
		cvarLoss = varLoss
	}
	return varLoss, cvarLoss
}

func normalPDF(z float64) float64 {
	return math.Exp(-0.5*z*z) / math.Sqrt(2*math.Pi)
}

// invNormalCDF 使用 Acklam 有理逼近计算标准正态分位点 Φ^{-1}(p)，全区间绝对误差 < 1.15e-9。
func invNormalCDF(p float64) float64 {
	const (
		a1 = -3.969683028665376e+01
		a2 = 2.209460984245205e+02
		a3 = -2.759285104469687e+02
		a4 = 1.383577518672690e+02
		a5 = -3.066479806614716e+01
		a6 = 2.506628277459239e+00

		b1 = -5.447609879822406e+01
		b2 = 1.615858368580409e+02
		b3 = -1.556989798598866e+02
		b4 = 6.680131188771972e+01
		b5 = -1.328068155288572e+01

		c1 = -7.784894002430293e-03
		c2 = -3.223964580411365e-01
		c3 = -2.400758277161838e+00
		c4 = -2.549732539343734e+00
		c5 = 4.374664141464968e+00
		c6 = 2.938163982698783e+00

		d1 = 7.784695709041462e-03
		d2 = 3.224671290700398e-01
		d3 = 2.445134137142996e+00
		d4 = 3.754408661907416e+00

		pLow  = 0.02425
		pHigh = 1 - pLow
	)
	if p < pLow {
		q := math.Sqrt(-2 * math.Log(p))
		return (((((c1*q+c2)*q+c3)*q+c4)*q+c5)*q + c6) / ((((d1*q+d2)*q+d3)*q+d4)*q + 1)
	}
	if p <= pHigh {
		q := p - 0.5
		r := q * q
		return (((((a1*r+a2)*r+a3)*r+a4)*r+a5)*r + a6) * q / (((((b1*r+b2)*r+b3)*r+b4)*r+b5)*r + 1)
	}
	q := math.Sqrt(-2 * math.Log(1-p))
	return -(((((c1*q+c2)*q+c3)*q+c4)*q+c5)*q + c6) / ((((d1*q+d2)*q+d3)*q+d4)*q + 1)
}
