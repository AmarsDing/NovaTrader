package rules

import (
	"fmt"
	"math"
)

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// VetoCode 标识一票否决硬闸门的拒绝代码。
type VetoCode string

const (
	VetoCorporateHazard     VetoCode = "veto_corporate_hazard"
	VetoDeathTurnover       VetoCode = "veto_death_turnover"
	VetoPrevOneWordWeakGap  VetoCode = "veto_prev_one_word_underperform"
	VetoSeatToxicity        VetoCode = "veto_seat_toxicity"
	VetoRegHeadroom         VetoCode = "veto_reg_headroom"
	VetoSectorCrowdingBreak VetoCode = "veto_sector_crowding_broken"
)

// VetoReason 是一条显式的一票否决原因记录。
type VetoReason struct {
	Code    VetoCode
	Message string
}

// VetoConfig 是乘性硬排雷闸门阈值配置。
type VetoConfig struct {
	MaxLockupRatio       float64 // 解禁占比上限（默认 0.05 = 5%）
	DeathTurnoverMin     float64 // 高位死亡换手率阈值（默认 0.45 = 45%）
	OneWordMinGap        float64 // 昨日一字板今日最低预期高开（缺 gap_surprise 时启用，默认 0.03）
	MaxLHBQuantRatio     float64 // 龙虎榜量化席位占比上限（默认 0.55 = 55%）
	MaxLHBLasaRatio      float64 // 龙虎榜拉萨系占比上限（默认 0.55 = 55%）
	MinRegNextUpHeadroom float64 // 距严重异动停牌线最低空间（默认 0.04 = 4%）
	MaxSectorCrowdingPct float64 // 板块拥挤度分位上限（默认 0.95 = 95%）
}

func DefaultVetoConfig() VetoConfig {
	return VetoConfig{
		MaxLockupRatio:       0.05,
		DeathTurnoverMin:     0.45,
		OneWordMinGap:        0.03,
		MaxLHBQuantRatio:     0.55,
		MaxLHBLasaRatio:      0.55,
		MinRegNextUpHeadroom: 0.04,
		MaxSectorCrowdingPct: 0.95,
	}
}

// VetoResult 是一票否决检查结果：Passed == (len(Reasons) == 0)。
type VetoResult struct {
	Passed  bool
	Reasons []VetoReason
}

// Product 返回乘性系数 ∏Veto ∈ {0, 1}。
func (v VetoResult) Product() float64 {
	if v.Passed {
		return 1
	}
	return 0
}

// Messages 返回所有否决原因的文本切片。
func (v VetoResult) Messages() []string {
	out := make([]string, len(v.Reasons))
	for i, r := range v.Reasons {
		out[i] = r.Message
	}
	return out
}

// CheckVeto 执行硬排雷一票否决闸门（∏Veto ∈ {0, 1}）。
// 严格遵守「没取到 ≠ 0」：所有可选因子必须显式存在（ok=true）才参与判定，
// 缺失字段绝不以 0 冒充（例如 reg_next_up_headroom 缺失不会误判 < 0.04）。
func CheckVeto(s Snapshot, cfg VetoConfig) VetoResult {
	var reasons []VetoReason
	add := func(code VetoCode, msg string) {
		reasons = append(reasons, VetoReason{Code: code, Message: msg})
	}

	// 1. 公司治理/合规硬雷：ST / 退市警示 / 立案调查 / 大额解禁 > 5%
	if s.ST {
		add(VetoCorporateHazard, "ST/*ST 风险警示股禁入")
	}
	if s.DelistRisk {
		add(VetoCorporateHazard, "存在退市/面值退市风险")
	} else if v, ok := s.FactorBool(FactorDelistRisk); ok && v {
		add(VetoCorporateHazard, "存在退市/面值退市风险")
	}
	if s.UnderInvestigation {
		add(VetoCorporateHazard, "处于立案调查风险期")
	} else if v, ok := s.FactorBool(FactorUnderInvestigation); ok && v {
		add(VetoCorporateHazard, "处于立案调查风险期")
	}
	if lockup, ok := s.Factor(FactorLockupRatio); ok && lockup > cfg.MaxLockupRatio+eps {
		add(VetoCorporateHazard, fmt.Sprintf("近期解禁占比 %.1f%% > %.1f%%", lockup*100, cfg.MaxLockupRatio*100))
	}

	// 2. 高位死亡换手（> 45%）+ 订单流 OFI 为负
	if tr, okTR := s.Factor(FactorTurnoverRate); okTR && tr > cfg.DeathTurnoverMin+eps {
		if ofi, okOFI := s.Factor(FactorOFIZ); okOFI && ofi < -eps {
			add(VetoDeathTurnover, fmt.Sprintf("高位死亡换手 %.1f%% 且 OFI=%.2f<0", tr*100, ofi))
		}
	}

	// 3. 昨日一字涨停板今日开盘不及预期（核按钮/派发陷阱）
	if isPrevOneWordBoard(s) {
		if gs, okGS := s.Factor(FactorGapSurprise); okGS {
			if gs < -eps {
				add(VetoPrevOneWordWeakGap, fmt.Sprintf("昨日一字板今日预期差 %.2f%% < 0（不及预期）", gs*100))
			}
		} else if s.Today != nil && s.PrevClose() > 0 && s.Today.Open > 0 {
			gap := s.Today.Open/s.PrevClose() - 1
			if gap < cfg.OneWordMinGap-eps {
				add(VetoPrevOneWordWeakGap, fmt.Sprintf("昨日一字板今日开盘 %.2f%% < %.1f%%（不及预期）", gap*100, cfg.OneWordMinGap*100))
			}
		}
	}

	// 4. 龙虎榜席位毒性陷阱（纯量化 > 55% 或 拉萨系 > 55%）
	if q, ok := s.Factor(FactorLHBQuantRatio); ok && q > cfg.MaxLHBQuantRatio+eps {
		add(VetoSeatToxicity, fmt.Sprintf("龙虎榜量化席位占比 %.1f%% > %.1f%%", q*100, cfg.MaxLHBQuantRatio*100))
	}
	if l, ok := s.Factor(FactorLHBLasaRatio); ok && l > cfg.MaxLHBLasaRatio+eps {
		add(VetoSeatToxicity, fmt.Sprintf("龙虎榜拉萨席位占比 %.1f%% > %.1f%%", l*100, cfg.MaxLHBLasaRatio*100))
	}

	// 5. 严重异动停牌剩余涨幅空间不足（reg_next_up_headroom < 4%）
	if hr, ok := s.Factor(FactorRegNextUpHeadroom); ok && hr < cfg.MinRegNextUpHeadroom-eps {
		add(VetoRegHeadroom, fmt.Sprintf("距严重异动停牌线空间 %.2f%% < %.1f%%", hr*100, cfg.MinRegNextUpHeadroom*100))
	}

	// 6. 板块极度拥挤（> 95% 分位）且板块龙头炸板
	if crowd, okC := s.Factor(FactorSectorCrowdingPct); okC && normPercentile(crowd) > cfg.MaxSectorCrowdingPct+eps {
		if broken, okB := s.FactorBool(FactorLeaderBroken); okB && broken {
			add(VetoSectorCrowdingBreak, fmt.Sprintf("板块拥挤度 %.1f%% > %.1f%% 且龙头炸板", normPercentile(crowd)*100, cfg.MaxSectorCrowdingPct*100))
		}
	}

	return VetoResult{
		Passed:  len(reasons) == 0,
		Reasons: reasons,
	}
}

// isPrevOneWordBoard 判断昨日是否为一字涨停板：优先读显式因子，否则用日线 OHLC 推断。
func isPrevOneWordBoard(s Snapshot) bool {
	if flag, ok := s.FactorBool(FactorPrevOneWord); ok {
		return flag
	}
	n := len(s.Bars)
	if n < 2 {
		return false
	}
	y := n - 1
	up, ok := barLimitUp(s.Symbol, s.ST, s.Bars, y, s.AsOf)
	if !ok {
		return false
	}
	b := s.Bars[y]
	return b.px(b.Open) >= up-eps && b.px(b.Low) >= up-eps && b.px(b.Close) >= up-eps
}

// DefaultStrategyStageMatrix 返回内置 5 大策略 × 5 情绪阶段的适配乘数矩阵 M(Strategy, Stage)。
// 退潮期对 auction_strong 与 leader_relay 硬置 0.00 禁入（总方案 §3.1）。
func DefaultStrategyStageMatrix() map[string]map[Stage]float64 {
	return map[string]map[Stage]float64{
		NameFirstBoard: {
			StageIce:     0.50,
			StageRecover: 1.10,
			StageWarm:    1.05,
			StageHot:     0.85,
			StageFade:    0.30,
		},
		NameAuctionStrong: {
			StageIce:     0.00,
			StageRecover: 1.15,
			StageWarm:    1.10,
			StageHot:     0.90,
			StageFade:    0.00,
		},
		NameLeaderRelay: {
			StageIce:     0.00,
			StageRecover: 1.05,
			StageWarm:    1.15,
			StageHot:     1.00,
			StageFade:    0.00,
		},
		NameVolumeBreakout: {
			StageIce:     0.40,
			StageRecover: 0.95,
			StageWarm:    1.10,
			StageHot:     1.00,
			StageFade:    0.50,
		},
		NamePullback: {
			StageIce:     0.60,
			StageRecover: 1.05,
			StageWarm:    1.00,
			StageHot:     0.90,
			StageFade:    0.45,
		},
	}
}

// DefaultOverlayCoefs 返回外盘/系统性冲击 Overlay 轴乘数。
func DefaultOverlayCoefs() map[OverlayState]float64 {
	return map[OverlayState]float64{
		OverlayNormal:      1.00,
		OverlayRiskOff:     0.65,
		OverlayCrisisShock: 0.00,
	}
}

const defaultFactorAlphaScale = 10.0

// FuseParams 是规则分、AI 分与乘性-加性元评分引擎的融合参数。
type FuseParams struct {
	RuleWeight float64
	AIWeight   float64
	// AIDownOnly 为真时 AI 分只能拉低、不能抬高规则分。AI 分没有校准出胜率之前，
	// 过大的权重能把规则分 60 的票抬过 75 的入选线（旧默认 0.4×60+0.6×90=78）。默认关。
	AIDownOnly          bool
	FactorAlphaScale    float64 // 多因子合成 Z 值映射到 MetaScore 分值的增益系数（默认 10.0）
	FactorPrior         float64 // 0..1，给没有 IC 证据的因子启用多少人工先验权重。默认 0：只展示不计分
	SelectScore         float64
	HighScore           float64
	StageCoef           map[Stage]float64
	StrategyStageMatrix map[string]map[Stage]float64
	OverlayCoefs        map[OverlayState]float64
	Veto                VetoConfig
}

// 模型分没有任何样本外证据支持它占多数，默认从 0.6 降到 0.2；影子记录证明有增量后再由用户调高。
const (
	defaultRuleWeight = 0.8
	defaultAIWeight   = 0.2
)

func DefaultFuse() FuseParams {
	return FuseParams{
		RuleWeight:       defaultRuleWeight,
		AIWeight:         defaultAIWeight,
		FactorAlphaScale: defaultFactorAlphaScale,
		SelectScore:      75,
		HighScore:        85,
		// 与 M05 设计文档第 5 节的情绪系数一致。
		StageCoef: map[Stage]float64{
			StageIce:     0.80,
			StageRecover: 0.95,
			StageWarm:    1.00,
			StageHot:     1.05,
			StageFade:    0.85,
		},
		StrategyStageMatrix: DefaultStrategyStageMatrix(),
		OverlayCoefs:        DefaultOverlayCoefs(),
		Veto:                DefaultVetoConfig(),
	}
}

func LoadFuse(get Lookup) FuseParams {
	d := DefaultFuse()
	coef := make(map[Stage]float64, len(d.StageCoef))
	for stage, v := range d.StageCoef {
		coef[stage] = pick(get, "m06.stage_coef."+string(stage), v)
	}
	overlay := make(map[OverlayState]float64, len(d.OverlayCoefs))
	for st, v := range d.OverlayCoefs {
		overlay[st] = pick(get, "m06.overlay_coef."+string(st), v)
	}
	rule, ai := fuseWeights(get, d)
	return FuseParams{
		RuleWeight:          rule,
		AIWeight:            ai,
		AIDownOnly:          pick(get, "m06.ai_down_only", 0) > 0,
		FactorAlphaScale:    pick(get, "m06.factor_alpha_scale", d.FactorAlphaScale),
		FactorPrior:         clamp(pick(get, "m06.factor_prior", d.FactorPrior), 0, 1),
		SelectScore:         pick(get, "m06.select_score", d.SelectScore),
		HighScore:           pick(get, "m06.high_score", d.HighScore),
		StageCoef:           coef,
		StrategyStageMatrix: d.StrategyStageMatrix,
		OverlayCoefs:        overlay,
		Veto:                d.Veto,
	}
}

// fuseWeights 读融合权重。用户只存过其中一个时，另一个取 1 减它：默认值改过之后，
// 拿存着的规则权重 0.4 配新默认的模型权重 0.2，满分只剩 60，永远过不了入选线。
func fuseWeights(get Lookup, d FuseParams) (rule, ai float64) {
	rule, ai = pick(get, "m06.rule_weight", math.NaN()), pick(get, "m06.ai_weight", math.NaN())
	hasRule, hasAI := isFinite(rule), isFinite(ai)
	switch {
	case !hasRule && !hasAI:
		return d.RuleWeight, d.AIWeight
	case !hasRule:
		return math.Max(0, 1-ai), ai
	case !hasAI:
		return rule, math.Max(0, 1-rule)
	}
	return rule, ai
}

// Coef 返回通用情绪阶段系数。阶段未知或缺失时按 1（遵守「没取到 ≠ 0」）。
func (p FuseParams) Coef(stage Stage) float64 {
	if v, ok := p.StageCoef[stage]; ok {
		return v
	}
	return 1
}

// StrategyStageCoef 返回策略 × 情绪 5 态适配乘数 M(Strategy, Stage)。
// 情绪阶段缺失（空值）按 1.0；未登记策略回落通用 StageCoef。
func (p FuseParams) StrategyStageCoef(strategy string, stage Stage) float64 {
	if stage == "" {
		return 1
	}
	mat := p.StrategyStageMatrix
	if mat == nil {
		mat = DefaultStrategyStageMatrix()
	}
	if row, ok := mat[strategy]; ok {
		if v, ok := row[stage]; ok {
			return v
		}
	}
	return p.Coef(stage)
}

// OverlayCoef 返回外盘与系统性冲击 Overlay 轴乘数。空值按 Normal (1.0)。
func (p FuseParams) OverlayCoef(overlay OverlayState) float64 {
	if overlay == "" {
		return 1
	}
	coefs := p.OverlayCoefs
	if coefs == nil {
		coefs = DefaultOverlayCoefs()
	}
	if v, ok := coefs[overlay]; ok {
		return v
	}
	return 1
}

// AdaptationMultiplier 返回双轴适配总乘数 M(Strategy, Stage, Overlay)。
func (p FuseParams) AdaptationMultiplier(strategy string, stage Stage, overlay OverlayState) float64 {
	return p.StrategyStageCoef(strategy, stage) * p.OverlayCoef(overlay)
}

// EntryGate 判断某策略在给定阶段与 Overlay 下是否还可能入选。乘数为 0 是硬禁入；
// 乘数非 0 但满分乘下来仍低于入选线（例如 RISK_OFF 0.65 × 1.15 → 最高 74.75 < 75）等价于禁入，
// 必须显式报出来，而不是让候选以「分数不够」的名义静默落选并白白消耗模型调用。
// 要在这些状态下继续开仓，调高 m06.overlay_coef.* / 阶段矩阵或降低 m06.select_score。
func (p FuseParams) EntryGate(strategy string, stage Stage, overlay OverlayState) (overlayBlocked, stageBlocked bool, reason string) {
	sc, oc := p.StrategyStageCoef(strategy, stage), p.OverlayCoef(overlay)
	switch {
	case oc <= 0:
		return true, sc <= 0, fmt.Sprintf("外盘/系统性冲击状态 %s 禁止开新仓", overlay)
	case sc <= 0:
		return false, true, fmt.Sprintf("情绪阶段 %s 禁用策略 %s", stage, strategy)
	case 100*sc < p.SelectScore-eps:
		return false, true, fmt.Sprintf("情绪阶段 %s 系数 %.2f：满分也只有 %.1f，低于入选线 %.0f，本阶段不开新仓", stage, sc, 100*sc, p.SelectScore)
	case 100*sc*oc < p.SelectScore-eps:
		return true, false, fmt.Sprintf("外盘状态 %s 系数 %.2f：满分也只有 %.1f，低于入选线 %.0f，本状态不开新仓", overlay, oc, 100*sc*oc, p.SelectScore)
	}
	return false, false, ""
}

// Fuse 保持历史向后兼容签名：计算基础规则分与 AI 分加权融合。
// ai 为 nil 或非有限数（NaN/Inf）表示模型不可用，此时降级只用规则分，degraded 为真；
// rule 为非有限数时 fail-closed 返回 0。
// AI 分在 M05 已乘过情绪系数，这里只给规则分乘系数。
func (p FuseParams) Fuse(rule float64, ai *float64, stage Stage) (score float64, degraded bool) {
	if !isFinite(rule) {
		return 0, true
	}
	r := clamp(rule, 0, 100) * p.Coef(stage)
	if !isFinite(r) {
		return 0, true
	}
	if ai == nil || !isFinite(*ai) {
		return clamp(r, 0, 100), true
	}
	out := p.RuleWeight*r + p.AIWeight*clamp(*ai, 0, 100)
	if !isFinite(out) {
		return 0, true
	}
	if p.AIDownOnly {
		out = math.Min(out, r)
	}
	return clamp(out, 0, 100), false
}

// FuseInput 是乘性-加性融合架构 FuseV2 的完整输入。
type FuseInput struct {
	Snapshot  Snapshot
	Strategy  string
	RuleScore float64
	AIScore   *float64
	// MetaScore 可选二级 Meta-Labeling / TreeSHAP 校准分（0..100）。
	// 非 nil 时优先采用显式校准分；为 nil 时由 RuleScore/AIScore 与 MultiFactorComposite 合成。
	MetaScore *float64
	// Composite 可选来自 Screen() 横截面 WinsorizeMAD + ZScore 的多因子合成结果。
	// 为 nil 且 MetaScore 为 nil 时，FuseV2 自动对 Snapshot 做单标的 MultiFactorComposite 评估。
	Composite *MultiFactorResult
	// Overlay 可选覆盖 Snapshot.Overlay；为空时回落 Snapshot.Overlay。
	Overlay OverlayState
}

// FuseResult 是乘性-加性融合架构的完整可解释输出：
// FinalScore = ∏Veto({0,1}) × M(Strategy, Stage, Overlay) × MetaScore，
// 其中 MetaScore = clamp(BaseMetaScore + FactorDelta, 0, 100)，FactorDelta = Σ FactorContributions[i].Points。
type FuseResult struct {
	FinalScore          float64
	MetaScore           float64
	BaseMetaScore       float64              // 未叠加多因子 Alpha 之前的 Rule+AI 融合基线分
	AIDelta             float64              // 相对 RuleScore 先验，AI 融合带来的精确分值变化
	FactorDelta         float64              // MultiFactorComposite 对 MetaScore 的精确加总分值贡献
	CompositeScore      *float64             // 多因子合成 0..100 分（全部 6 因子缺失时为 nil）
	FactorContributions []FactorContribution // 6 大核心因子的精确 MetaScore 分值贡献明细（供归因瀑布图直读）
	StrategyCoef        float64
	OverlayCoef         float64
	CombinedMult        float64
	VetoPassed          bool
	VetoReasons         []VetoReason
	OverlayBlocked      bool
	StageBlocked        bool
	GateReason          string // OverlayBlocked / StageBlocked 的中文说明，供日志、归因与界面直读
	Degraded            bool
	Selected            bool
	HighValue           bool
}

// FuseV2 执行乘性-加性融合：
//
//	FinalScore = ∏Veto({0,1}) × M(Strategy, Stage, Overlay) × MetaScore
//
// 任一硬 Veto 命中或 Overlay=CrisisShock 或 M(Strategy, Stage)=0 均强制 FinalScore=0，
// 绝不允许被高 AI 分/规则分拉回。
func (p FuseParams) FuseV2(in FuseInput) FuseResult {
	cfg := p.Veto
	if cfg == (VetoConfig{}) {
		cfg = DefaultVetoConfig()
	}
	veto := CheckVeto(in.Snapshot, cfg)

	overlay := in.Overlay
	if overlay == "" {
		overlay = in.Snapshot.Overlay
	}
	stageCoef := p.StrategyStageCoef(in.Strategy, in.Snapshot.Stage)
	overlayCoef := p.OverlayCoef(overlay)
	mult := stageCoef * overlayCoef

	alphaScale := p.FactorAlphaScale
	if !isFinite(alphaScale) || alphaScale <= 0 {
		alphaScale = defaultFactorAlphaScale
	}

	var (
		baseMeta      float64
		aiDelta       float64
		factorDelta   float64
		meta          float64
		degraded      bool
		compScore     *float64
		factorContibs []FactorContribution
	)

	// 计算或重缩放多因子合成（严格遵守「没取到 ≠ 0」：6 因子全缺失时 factorDelta=0, compScore=nil）
	resolveComposite := func() *MultiFactorResult {
		if in.Composite != nil {
			res := &MultiFactorResult{
				CompositeZ:    in.Composite.CompositeZ,
				ObservedCount: in.Composite.ObservedCount,
				CrossSection:  in.Composite.CrossSection,
				Contributions: make([]FactorContribution, len(in.Composite.Contributions)),
			}
			var sumPts float64
			for i, fc := range in.Composite.Contributions {
				cp := fc
				cp.Weight = effectiveWeight(cp.Weight, cp.Prior, p.FactorPrior)
				if cp.Observed && cp.ZScore != nil {
					cp.Points = alphaScale * cp.Weight * cp.Sign * (*cp.ZScore)
					sumPts += cp.Points
				} else {
					cp.Points = 0
				}
				res.Contributions[i] = cp
			}
			res.AlphaPoints = sumPts
			res.Score = clamp(50.0+sumPts*(50.0/30.0), 0, 100)
			return res
		}
		return evaluateMultiFactorSnapshot(in.Snapshot, WithPrior(DefaultMultiFactorSpecs(), p.FactorPrior), alphaScale)
	}

	switch {
	case in.MetaScore != nil:
		if !isFinite(*in.MetaScore) {
			meta = 0
			baseMeta = 0
			degraded = true
		} else {
			meta = clamp(*in.MetaScore, 0, 100)
			baseMeta = meta
		}
	case !isFinite(in.RuleScore):
		meta = 0
		baseMeta = 0
		degraded = true
	default:
		ruleClamped := clamp(in.RuleScore, 0, 100)
		if in.AIScore != nil && isFinite(*in.AIScore) {
			raw := p.RuleWeight*ruleClamped + p.AIWeight*clamp(*in.AIScore, 0, 100)
			if !isFinite(raw) {
				baseMeta = 0
				degraded = true
			} else {
				baseMeta = clamp(raw, 0, 100)
				if p.AIDownOnly {
					baseMeta = math.Min(baseMeta, ruleClamped)
				}
				aiDelta = baseMeta - ruleClamped
			}
		} else {
			// AIScore 为 nil 或 NaN/Inf：安全降级为仅用规则分
			baseMeta = ruleClamped
			degraded = true
		}

		comp := resolveComposite()
		if comp != nil {
			factorContibs = comp.Contributions
			// 权重全为 0 时没有分可言，CompositeScore 留空，不拿 50 分冒充中性结论。
			if comp.ObservedCount > 0 && comp.weighted() && isFinite(comp.AlphaPoints) {
				factorDelta = comp.AlphaPoints
				sc := comp.Score
				compScore = &sc
			}
		}
		meta = clamp(baseMeta+factorDelta, 0, 100)
	}

	rawFinal := veto.Product() * mult * meta
	final := 0.0
	if isFinite(rawFinal) {
		final = clamp(rawFinal, 0, 100)
	}
	overlayBlocked, stageBlocked, gateReason := p.EntryGate(in.Strategy, in.Snapshot.Stage, overlay)
	sel, high := p.Selected(final)
	if overlayBlocked || stageBlocked {
		sel, high = false, false
	}
	if !veto.Passed || overlayCoef <= 0 || stageCoef <= 0 || !isFinite(rawFinal) {
		final = 0
		sel, high = false, false
	}

	return FuseResult{
		FinalScore:          final,
		MetaScore:           meta,
		BaseMetaScore:       baseMeta,
		AIDelta:             aiDelta,
		FactorDelta:         factorDelta,
		CompositeScore:      compScore,
		FactorContributions: factorContibs,
		StrategyCoef:        stageCoef,
		OverlayCoef:         overlayCoef,
		CombinedMult:        mult,
		VetoPassed:          veto.Passed,
		VetoReasons:         veto.Reasons,
		OverlayBlocked:      overlayBlocked,
		StageBlocked:        stageBlocked,
		GateReason:          gateReason,
		Degraded:            degraded,
		Selected:            sel,
		HighValue:           high,
	}
}

// Selected 判断是否入选，以及是否高价值。
func (p FuseParams) Selected(score float64) (selected, high bool) {
	return score >= p.SelectScore, score >= p.HighScore
}
