package biz

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"server/pkg/rules"
)

// RoleTag 板块位阶角色枚举（综合升级总方案 §3.3.1）。
const (
	RoleSpaceLeader    = "space_leader"
	RoleTurnoverLeader = "turnover_leader"
	RoleCore           = "core"
	RoleFollower       = "follower"
)

const maxShapDrivers = 6

// ShapDriver 表示单个因子的 TreeSHAP 正负推力贡献，供前端 NtAttributionWaterfall 渲染。
// Value == nil 显式表达该因子本次缺失（「没取到 ≠ 0」）。
type ShapDriver struct {
	Feature      string   `json:"feature"`
	Label        string   `json:"label"`
	Value        *float64 `json:"value"`        // nil 表示缺失（「没取到 ≠ 0」）
	Contribution float64  `json:"contribution"` // 正值推动看多，负值拉低胜率
	Direction    string   `json:"direction"`    // positive | negative | neutral
}

// DriverAttribution 对应 stock_driver_attributions 表。
type DriverAttribution struct {
	ID               int          `json:"id"`
	Symbol           string       `json:"symbol"`
	TS               time.Time    `json:"ts"`
	Strategy         string       `json:"strategy"`
	RegimeStage      string       `json:"regime_stage"`
	VetoPassed       bool         `json:"veto_passed"`
	VetoReasons      []string     `json:"veto_reasons"`
	BaseProb         *float64     `json:"base_prob"`
	FinalProb        *float64     `json:"final_prob"`
	ShapDrivers      []ShapDriver `json:"shap_drivers"`
	RoleTag          string       `json:"role_tag"`
	InvalidationCond string       `json:"invalidation_cond"`
	CreatedAt        time.Time    `json:"created_at"`
}

// AttributionRepo 读写 stock_driver_attributions。
type AttributionRepo interface {
	SaveAttribution(ctx context.Context, attr DriverAttribution) (DriverAttribution, error)
	ListAttributionsBySymbol(ctx context.Context, symbol string, limit int) ([]DriverAttribution, error)
}

func (uc *Usecase) SetAttributions(r AttributionRepo) {
	if uc != nil {
		uc.attributions = r
	}
}

func validateRoleTag(tag string) (string, error) {
	t := strings.ToLower(strings.TrimSpace(tag))
	switch t {
	case "", RoleSpaceLeader, RoleTurnoverLeader, RoleCore, RoleFollower:
		return t, nil
	default:
		return "", fmt.Errorf("%w: invalid role_tag %q", ErrBadRequest, tag)
	}
}

func validateProb(name string, p *float64) error {
	if p == nil {
		return nil
	}
	if math.IsNaN(*p) || math.IsInf(*p, 0) || *p < 0 || *p > 1 {
		return fmt.Errorf("%w: %s must be in [0,1]", ErrBadRequest, name)
	}
	return nil
}

// SaveAttribution 校验并持久化一条单票信号驱动归因记录。
func (uc *Usecase) SaveAttribution(ctx context.Context, attr DriverAttribution) (DriverAttribution, error) {
	if uc == nil || uc.attributions == nil {
		return DriverAttribution{}, fmt.Errorf("%w: attribution store unavailable", ErrNotFound)
	}
	attr.Symbol = strings.ToUpper(strings.TrimSpace(attr.Symbol))
	attr.Strategy = strings.TrimSpace(attr.Strategy)
	if attr.Symbol == "" || attr.Strategy == "" {
		return DriverAttribution{}, fmt.Errorf("%w: symbol and strategy are required", ErrBadRequest)
	}
	role, err := validateRoleTag(attr.RoleTag)
	if err != nil {
		return DriverAttribution{}, err
	}
	attr.RoleTag = role
	if err := validateProb("base_prob", attr.BaseProb); err != nil {
		return DriverAttribution{}, err
	}
	if err := validateProb("final_prob", attr.FinalProb); err != nil {
		return DriverAttribution{}, err
	}
	if attr.TS.IsZero() {
		attr.TS = time.Now().UTC()
	}
	if attr.VetoReasons == nil {
		attr.VetoReasons = []string{}
	}
	if !attr.VetoPassed && len(attr.VetoReasons) == 0 {
		attr.VetoReasons = []string{"unspecified_veto"}
	}
	for i := range attr.ShapDrivers {
		if attr.ShapDrivers[i].Direction == "" {
			attr.ShapDrivers[i].Direction = shapDirection(attr.ShapDrivers[i].Contribution)
		}
	}
	// 按贡献绝对值降序排列，便于瀑布图直接渲染 Top 驱动。
	sort.SliceStable(attr.ShapDrivers, func(i, j int) bool {
		return math.Abs(attr.ShapDrivers[i].Contribution) > math.Abs(attr.ShapDrivers[j].Contribution)
	})
	return uc.attributions.SaveAttribution(ctx, attr)
}

// AttributionsBySymbol 返回指定标的的最新及历史驱动归因列表。
func (uc *Usecase) AttributionsBySymbol(ctx context.Context, symbol string, limit int) ([]DriverAttribution, error) {
	if uc == nil || uc.attributions == nil {
		return nil, fmt.Errorf("%w: attribution store unavailable", ErrNotFound)
	}
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	if symbol == "" {
		return nil, fmt.Errorf("%w: symbol required", ErrBadRequest)
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	return uc.attributions.ListAttributionsBySymbol(ctx, symbol, limit)
}

// BuildAttributionFromScored 将一次扫描融合结果转为可持久化的单票归因快照。
func BuildAttributionFromScored(pk scored, ts time.Time) DriverAttribution {
	return BuildAttributionFromFuse(pk.cand, pk.fuse, pk.ai, ts)
}

// BuildAttributionFromFuse 基于 FuseV2 的真实元评分分解构建单票双向归因快照：
//   - BaseProb = RuleScore / 100.0（规则模板先验）；
//   - FinalProb = FinalScore / 100.0（经 AI 融合 + 6 因子 MultiFactorComposite + 情绪×策略×外盘乘数 + 硬 Veto 后的最终分）；
//   - ShapDrivers 与真实 MetaScore/FinalScore 逐项数学对齐（杜绝脱节的伪 SHAP 启发式）：
//     1) ai_score: (BaseMetaScore - RuleScore) / 100（AI 缺失/降级时显式 Value=nil）；
//     2) MultiFactorComposite 6 大因子（ofi_z / vpin_pct / kronos_up_prob / event_decayed_impact / chan_beichi_score / seal_to_float_mv）：
//        直接读取 fuseRes.FactorContributions 的精确 Points / 100，缺失因子显式 Value=nil、Direction="neutral"；
//     3) regime_multiplier: (CombinedMult - 1) * MetaScore / 100；
//     4) veto_gate（若被一票否决）: -(CombinedMult * MetaScore) / 100。
//   - 在未触发 [0,1] 截断时严格满足：BaseProb + Σ(全量组件 Contribution) == FinalProb。
func BuildAttributionFromFuse(cand rules.Candidate, fuseRes rules.FuseResult, ai *AnalyzeOutput, ts time.Time) DriverAttribution {
	snap := cand.Snapshot
	base := clampUnit(cand.Score / 100.0)
	final := clampUnit(fuseRes.FinalScore / 100.0)

	vetoReasons := make([]string, 0, len(fuseRes.VetoReasons)+2)
	for _, r := range fuseRes.VetoReasons {
		if r.Message != "" {
			vetoReasons = append(vetoReasons, fmt.Sprintf("%s: %s", r.Code, r.Message))
		} else {
			vetoReasons = append(vetoReasons, string(r.Code))
		}
	}
	if fuseRes.OverlayBlocked {
		vetoReasons = append(vetoReasons, "overlay_blocked: "+orDefault(fuseRes.GateReason, "外盘/系统性冲击状态禁止开新仓"))
	}
	if fuseRes.StageBlocked {
		vetoReasons = append(vetoReasons, "stage_blocked: "+orDefault(fuseRes.GateReason, fmt.Sprintf("策略 %s 在情绪阶段 %s 禁入", cand.Strategy.Name(), snap.Stage)))
	}
	vetoPassed := fuseRes.VetoPassed && !fuseRes.OverlayBlocked && !fuseRes.StageBlocked

	observed := make([]ShapDriver, 0, 10)
	missing := make([]ShapDriver, 0, 8)
	addObs := func(feature, label string, val, contrib float64) {
		v := val
		c := round4(contrib)
		observed = append(observed, ShapDriver{
			Feature:      feature,
			Label:        label,
			Value:        &v,
			Contribution: c,
			Direction:    shapDirection(c),
		})
	}
	addMiss := func(feature, label string) {
		missing = append(missing, ShapDriver{
			Feature:      feature,
			Label:        label,
			Value:        nil,
			Contribution: 0,
			Direction:    "neutral",
		})
	}

	// 1. 四维 AI 研判对 MetaScore 的精确增量贡献（相对于 RuleScore 先验）
	if ai != nil && !ai.Degraded && isFiniteNum(ai.Score) {
		aiDelta := fuseRes.AIDelta
		// 兼容外部手工构造的最小 FuseResult（未填 AIDelta 但填了 BaseMetaScore）
		if aiDelta == 0 && fuseRes.BaseMetaScore > 0 && math.Abs(fuseRes.BaseMetaScore-cand.Score) > 1e-9 {
			aiDelta = fuseRes.BaseMetaScore - cand.Score
		}
		addObs("ai_score", "四维AI研判", ai.Score, aiDelta/100.0)
	} else {
		addMiss("ai_score", "四维AI研判(缺失)")
	}

	// 2. MultiFactorComposite 6 大正交因子的精确 MetaScore 贡献（直接来自 FuseV2，零脱节伪 SHAP）
	factorContribs := fuseRes.FactorContributions
	if len(factorContribs) == 0 {
		if eval := rules.EvaluateMultiFactorSnapshot(snap, nil); eval != nil {
			factorContribs = eval.Contributions
		}
	}
	for _, fc := range factorContribs {
		if fc.Observed && fc.Value != nil {
			addObs(fc.Key, fc.Label, *fc.Value, fc.Points/100.0)
		} else {
			addMiss(fc.Key, fc.Label+"(缺失)")
		}
	}

	// 3. 双轴状态机乘数 M(Strategy, Stage, Overlay) 对最终分的精确增量贡献
	if snap.Stage != "" || snap.Overlay != "" {
		multDelta := (fuseRes.CombinedMult - 1.0) * fuseRes.MetaScore / 100.0
		addObs("regime_multiplier", "双轴情绪×策略乘数", fuseRes.CombinedMult, multDelta)
	} else {
		addMiss("regime_multiplier", "双轴情绪×策略乘数(缺失)")
	}

	// 4. 硬排雷一票否决闸门（仅命中时计入精确归零扣减）
	if !fuseRes.VetoPassed {
		vetoDelta := -(fuseRes.CombinedMult * fuseRes.MetaScore) / 100.0
		addObs("veto_gate", "硬排雷一票否决", 0, vetoDelta)
	}

	// 按 |contribution| 降序截取 Top-6 双向驱动；不足 6 项时补齐核心缺失标记（Value=nil）
	sort.SliceStable(observed, func(i, j int) bool {
		return math.Abs(observed[i].Contribution) > math.Abs(observed[j].Contribution)
	})
	drivers := make([]ShapDriver, 0, maxShapDrivers)
	for _, d := range observed {
		if len(drivers) >= maxShapDrivers {
			break
		}
		drivers = append(drivers, d)
	}
	for _, m := range missing {
		if len(drivers) >= maxShapDrivers {
			break
		}
		drivers = append(drivers, m)
	}

	role := resolveRoleTag(snap)
	invalidation := buildInvalidationCond(cand, fuseRes, ai, role, vetoReasons)

	return DriverAttribution{
		Symbol:           snap.Symbol,
		TS:               ts.UTC(),
		Strategy:         cand.Strategy.Name(),
		RegimeStage:      strings.ToLower(string(snap.Stage)),
		VetoPassed:       vetoPassed,
		VetoReasons:      vetoReasons,
		BaseProb:         &base,
		FinalProb:        &final,
		ShapDrivers:      drivers,
		RoleTag:          role,
		InvalidationCond: invalidation,
	}
}

func orDefault(s, def string) string {
	if s != "" {
		return s
	}
	return def
}

func resolveRoleTag(snap rules.Snapshot) string {
	switch rules.ClassifyRole(snap) {
	case rules.RoleSpaceLeader:
		return RoleSpaceLeader
	case rules.RoleTurnoverLeader:
		return RoleTurnoverLeader
	case rules.RoleCore:
		return RoleCore
	case rules.RoleFollower:
		return RoleFollower
	}
	return inferRoleTag(snap.Factors)
}

func inferRoleTag(factors map[string]float64) string {
	if len(factors) == 0 {
		return ""
	}
	if streak, ok := factors["limit_streak"]; ok && streak >= 3 {
		return RoleSpaceLeader
	}
	if t, ok := factors[rules.FactorTurnoverRate]; ok && t >= 0.15 {
		return RoleTurnoverLeader
	}
	if mv, ok := factors[FactorFloatMV]; ok && mv >= 1e10 {
		return RoleCore
	}
	return ""
}

func buildInvalidationCond(cand rules.Candidate, fuseRes rules.FuseResult, ai *AnalyzeOutput, role string, vetoReasons []string) string {
	if len(vetoReasons) > 0 {
		return "硬闸门拦截：" + strings.Join(vetoReasons, "；")
	}
	if ai != nil && strings.TrimSpace(ai.Reason) != "" {
		return strings.TrimSpace(ai.Reason)
	}
	switch role {
	case RoleSpaceLeader, RoleTurnoverLeader:
		return "龙头炸板 3 分钟无法回封、跌破日内 VWAP 且 OFI 持续翻负，或触及硬止损价"
	case RoleCore:
		return "放量跌破日内均价线 VWAP、VPIN 升破 92% 分位或触及策略硬止损价"
	case RoleFollower:
		return "板块龙头炸板传导、跟风补涨不及预期破开盘价，或触及硬止损价"
	default:
		return "跌破日内均线 VWAP 且五档 OFI 翻负，或触及策略硬止损价"
	}
}

func shapDirection(c float64) string {
	switch {
	case c > 1e-9:
		return "positive"
	case c < -1e-9:
		return "negative"
	default:
		return "neutral"
	}
}

func normalizePct01(v float64) float64 {
	if v > 1.0 && v <= 100.0 {
		return v / 100.0
	}
	return v
}

func clampRange(v, lo, hi float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampUnit(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return math.Round(v*1e4) / 1e4
}
