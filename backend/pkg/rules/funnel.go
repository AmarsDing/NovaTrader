package rules

import (
	"context"
	"math"
	"sort"

	"server/pkg/factor"
)

// 硬过滤的淘汰原因。
const (
	DropNoData             = "no_data"
	DropST                 = "st"
	DropDelistRisk         = "delist_risk"
	DropUnderInvestigation = "under_investigation"
	DropSuspended          = "suspended"
	DropNew                = "new_listing"
	DropAmount             = "low_amount"
	DropLimitUp            = "at_limit_up"
	DropBlacklist          = "blacklist"
)

// FactorEventDecayedImpact 与 biz.FactorEventDecayedImpact 保持同键，供多因子合成引擎直接读取。
const FactorEventDecayedImpact = "event_decayed_impact"

// FunnelParams 是漏斗规则部分的参数。
type FunnelParams struct {
	MinAmount   float64 // 昨日成交额下限，元
	MinListDays int     // 上市自然日下限
	RuleTopN    int     // 规则分排序后保留的数量
}

func DefaultFunnel() FunnelParams {
	return FunnelParams{MinAmount: 5e7, MinListDays: 90, RuleTopN: 100}
}

// LoadFunnel 从参数表读取，键名见 M06 设计文档第 13 节。
func LoadFunnel(get Lookup) FunnelParams {
	d := DefaultFunnel()
	return FunnelParams{
		MinAmount:   pick(get, "m06.min_amount", d.MinAmount),
		MinListDays: int(pick(get, "m06.min_list_days", float64(d.MinListDays))),
		RuleTopN:    int(pick(get, "m06.rule_top_n", float64(d.RuleTopN))),
	}
}

// HardFilter 返回淘汰原因，通过时返回空字符串。black 为 nil 表示没有黑名单。
// 上市日期未知时不按次新淘汰。
func HardFilter(s Snapshot, p FunnelParams, black func(symbol string) bool) string {
	if len(s.Bars) < 2 {
		return DropNoData
	}
	if s.ST {
		return DropST
	}
	if s.DelistRisk {
		return DropDelistRisk
	}
	if v, ok := s.FactorBool(FactorDelistRisk); ok && v {
		return DropDelistRisk
	}
	if s.UnderInvestigation {
		return DropUnderInvestigation
	}
	if v, ok := s.FactorBool(FactorUnderInvestigation); ok && v {
		return DropUnderInvestigation
	}
	if s.Suspended {
		return DropSuspended
	}
	if black != nil && black(s.Symbol) {
		return DropBlacklist
	}
	if !s.ListDate.IsZero() && s.AsOf.Sub(s.ListDate).Hours() < float64(p.MinListDays)*24 {
		return DropNew
	}
	if s.Bars[len(s.Bars)-1].Amount < p.MinAmount {
		return DropAmount
	}
	if s.Today != nil {
		up, _, err := todayLimits(s)
		if err != nil {
			return DropNoData
		}
		if s.Today.Close >= up-eps {
			return DropLimitUp
		}
	}
	return ""
}

// Candidate 是通过规则打分的一只股票。
type Candidate struct {
	Snapshot  Snapshot
	Strategy  Strategy
	Score     float64
	Composite *MultiFactorResult // 跨截面 WinsorizeMAD + ZScore 合成的多因子 Alpha 评估（全部 6 因子缺失时为 nil）
}

// ScreenResult 是漏斗规则部分的结果。Ranked 已按分数从高到低排好并截断。
type ScreenResult struct {
	Ranked  []Candidate
	Dropped map[string]int
	Matched int
}

// Screen 对全部快照做硬过滤、模板筛选、跨截面多因子标准化与打分。一只股票命中多个模板时取高分那个。
func Screen(ctx context.Context, snaps []Snapshot, strategies []Strategy, p FunnelParams, black func(string) bool) ScreenResult {
	res := ScreenResult{Dropped: map[string]int{}}
	passed := make([]Snapshot, 0, len(snaps))
	for _, s := range snaps {
		if reason := HardFilter(s, p, black); reason != "" {
			res.Dropped[reason]++
			continue
		}
		passed = append(passed, s)
		var best *Candidate
		for _, st := range strategies {
			if !st.Filter(ctx, s) {
				continue
			}
			score := clamp(st.Score(ctx, s), 0, 100)
			if best == nil || score > best.Score {
				best = &Candidate{Snapshot: s, Strategy: st, Score: score}
			}
		}
		if best != nil {
			res.Ranked = append(res.Ranked, *best)
		}
	}
	res.Matched = len(res.Ranked)

	// 在全量通过硬过滤的横截面上做 MAD 去极值 + Z-Score 标准化与多因子 Alpha 合成。
	if len(res.Ranked) > 0 {
		composites := ComputeMultiFactorCrossSection(passed, DefaultMultiFactorSpecs())
		for i := range res.Ranked {
			if comp, ok := composites[res.Ranked[i].Snapshot.Symbol]; ok && comp != nil && comp.ObservedCount > 0 {
				res.Ranked[i].Composite = comp
			}
		}
	}

	sort.SliceStable(res.Ranked, func(i, j int) bool {
		a, b := res.Ranked[i], res.Ranked[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		return a.Snapshot.Symbol < b.Snapshot.Symbol
	})
	if p.RuleTopN > 0 && len(res.Ranked) > p.RuleTopN {
		res.Ranked = res.Ranked[:p.RuleTopN]
	}
	return res
}

const (
	madNormalConsistency = 1.4826 // Φ^-1(0.75) 倒数，使 MAD 在正态分布下与标准差同量纲
	defaultWinsorizeK    = 3.0
	defaultFactorClipZ   = 3.0
	minCrossSectionCount = 3
)

// WinsorizeMAD 对横截面因子执行中位数绝对偏差（MAD）去极值：
//
//	x'_i = clamp(x_i, med - k * 1.4826 * MAD, med + k * 1.4826 * MAD)
//
// 严格遵守「没取到 ≠ 0」：NaN/Inf 与缺失标的不会写入结果，也不参与中位数/MAD 估计。
func WinsorizeMAD(values map[string]float64, k float64) map[string]float64 {
	if len(values) == 0 {
		return map[string]float64{}
	}
	if !isFinite(k) || k <= 0 {
		k = defaultWinsorizeK
	}
	finite := make([]float64, 0, len(values))
	out := make(map[string]float64, len(values))
	for sym, v := range values {
		if !isFinite(v) {
			continue
		}
		finite = append(finite, v)
		out[sym] = v
	}
	if len(finite) < 2 {
		return out
	}
	med := medianFloat64(finite)
	devs := make([]float64, len(finite))
	for i, v := range finite {
		devs[i] = math.Abs(v - med)
	}
	sigmaMAD := madNormalConsistency * medianFloat64(devs)
	if !isFinite(sigmaMAD) || sigmaMAD <= eps {
		return out
	}
	lo := med - k*sigmaMAD
	hi := med + k*sigmaMAD
	for sym, v := range out {
		out[sym] = clamp(v, lo, hi)
	}
	return out
}

// ZScore 对横截面因子执行样本 Z-Score 标准化：z_i = (x_i - μ) / σ。
// 严格遵守「没取到 ≠ 0」：仅处理有限观测值；样本数 < 2 或标准差为 0 时对已观测标的返回 0，绝不产生 NaN/Inf。
func ZScore(values map[string]float64) map[string]float64 {
	out := make(map[string]float64, len(values))
	if len(values) == 0 {
		return out
	}
	finiteKeys := make([]string, 0, len(values))
	sum := 0.0
	for sym, v := range values {
		if !isFinite(v) {
			continue
		}
		finiteKeys = append(finiteKeys, sym)
		sum += v
	}
	n := len(finiteKeys)
	if n == 0 {
		return out
	}
	if n == 1 {
		out[finiteKeys[0]] = 0
		return out
	}
	mean := sum / float64(n)
	varSum := 0.0
	for _, sym := range finiteKeys {
		d := values[sym] - mean
		varSum += d * d
	}
	std := math.Sqrt(varSum / float64(n-1))
	if !isFinite(std) || std <= eps {
		for _, sym := range finiteKeys {
			out[sym] = 0
		}
		return out
	}
	for _, sym := range finiteKeys {
		out[sym] = (values[sym] - mean) / std
	}
	return out
}

// NeutralizeByGroup 对横截面因子按分组（如行业/板块）去组内均值，消除行业暴露偏差。
// 仅含单只股票或缺少分组标签的标的回退减去全市场均值。
func NeutralizeByGroup(values map[string]float64, groupBySymbol map[string]string) map[string]float64 {
	out := make(map[string]float64, len(values))
	if len(values) == 0 {
		return out
	}
	globalSum := 0.0
	globalN := 0
	groupSum := map[string]float64{}
	groupN := map[string]int{}
	for sym, v := range values {
		if !isFinite(v) {
			continue
		}
		globalSum += v
		globalN++
		if g := groupBySymbol[sym]; g != "" {
			groupSum[g] += v
			groupN[g]++
		}
	}
	if globalN == 0 {
		return out
	}
	globalMean := globalSum / float64(globalN)
	for sym, v := range values {
		if !isFinite(v) {
			continue
		}
		refMean := globalMean
		if g := groupBySymbol[sym]; g != "" && groupN[g] >= 2 {
			refMean = groupSum[g] / float64(groupN[g])
		}
		out[sym] = v - refMean
	}
	return out
}

func medianFloat64(in []float64) float64 {
	cp := make([]float64, len(in))
	copy(cp, in)
	sort.Float64s(cp)
	n := len(cp)
	if n == 0 {
		return 0
	}
	mid := n / 2
	if n%2 == 1 {
		return cp[mid]
	}
	return 0.5 * (cp[mid-1] + cp[mid])
}

// MultiFactorSpec 描述多因子合成模型中的单个正交因子配置。
type MultiFactorSpec struct {
	Key          string  // Snapshot.Factors / Shortline 因子键名
	Label        string  // 中文展示名（归因与诊断共用）
	Weight       float64 // 有 IC 证据的权重，取自 factor.Shortline 权重表；没有证据为 0，只展示不计分
	Prior        float64 // 没有证据时的人工先验，由 FuseParams.FactorPrior 决定是否启用
	Sign         float64 // 方向：+1 越高越好，-1 越低越好（如 VPIN 毒性）
	NeutralValue float64 // 小样本（<3 只观测）时的中性中心值
	NaturalScale float64 // 小样本标准化尺度（>0）
	IsPercentile bool    // true 时兼容 0..100 与 0..1 百分位规整
}

// FactorContribution 记录单个因子对 MetaScore 的精确可解释贡献。
// Value / ZScore 为 nil 时显式表达该因子未取到（「没取到 ≠ 0」），Points=0。
type FactorContribution struct {
	Key      string
	Label    string
	Value    *float64
	ZScore   *float64
	Weight   float64
	Prior    float64 // 未启用的人工先验权重
	Sign     float64
	Points   float64 // 对 MetaScore（0..100 量纲）的精确贡献分值
	Observed bool
}

// MultiFactorResult 是跨截面或单标的 MultiFactorComposite 的完整输出。
type MultiFactorResult struct {
	CompositeZ    float64              // 加权标准化合成 Z 值（Σ w_f * sign_f * z_f）
	Score         float64              // 映射到 [0, 100] 的多因子综合分（50 为中性）
	AlphaPoints   float64              // 对 MetaScore 的精确加权分值调整（= Σ Contributions[i].Points）
	ObservedCount int                  // 实际观测到的有效因子数
	CrossSection  bool                 // true 表示使用了横截面 WinsorizeMAD + ZScore
	Contributions []FactorContribution // 按配置顺序记录全部 6 个核心因子的精确贡献（缺失项 Observed=false, Value=nil）
}

// weighted 表示至少有一个观测到的因子真正计分。
func (r *MultiFactorResult) weighted() bool {
	for _, c := range r.Contributions {
		if c.Observed && c.Weight > 0 {
			return true
		}
	}
	return false
}

// shortlineTable 是短线因子权重表，随程序内置，装载失败属于打包错误。
var shortlineTable = func() *factor.WeightTable {
	t, err := factor.LoadWeights(factor.Shortline)
	if err != nil {
		panic(err)
	}
	return t
}()

// DefaultMultiFactorSpecs 返回 6 个微结构/基础模型/事件/缠论/封单因子的配置，权重来自版本化权重表。
// 此前这里写死 0.22/0.18/… 并称为 IC 权重，实际从未由 IC 算出；现在没有证据的一律为 0。
func DefaultMultiFactorSpecs() []MultiFactorSpec {
	specs := multiFactorScales()
	for i := range specs {
		for _, e := range shortlineTable.Factors {
			if e.Key == specs[i].Key {
				specs[i].Weight, specs[i].Prior = e.Weight, e.Prior
			}
		}
	}
	return specs
}

// WithPrior 给没有证据权重的因子启用 k 倍先验（k 取 0..1）。
func WithPrior(specs []MultiFactorSpec, k float64) []MultiFactorSpec {
	out := append([]MultiFactorSpec(nil), specs...)
	for i := range out {
		out[i].Weight = effectiveWeight(out[i].Weight, out[i].Prior, k)
	}
	return out
}

func effectiveWeight(weight, prior, k float64) float64 {
	if weight > 0 || !isFinite(k) || k <= 0 {
		return weight
	}
	return prior * math.Min(k, 1)
}

// multiFactorScales 是各因子的方向与单只股票没有截面可比时的标准化尺度。
func multiFactorScales() []MultiFactorSpec {
	return []MultiFactorSpec{
		{
			Key: FactorOFIZ, Label: "订单流失衡(OFI-Z)",
			Sign: +1, NeutralValue: 0.0, NaturalScale: 1.5,
		},
		{
			Key: FactorVPINPct, Label: "成交毒性(VPIN分位)",
			Sign: -1, NeutralValue: 0.50, NaturalScale: 0.25, IsPercentile: true,
		},
		{
			Key: FactorKronosUpProb, Label: "Kronos上涨概率",
			Sign: +1, NeutralValue: 0.50, NaturalScale: 0.15,
		},
		{
			Key: FactorEventDecayedImpact, Label: "事件衰减冲击I(t)",
			Sign: +1, NeutralValue: 0.0, NaturalScale: 0.50,
		},
		{
			Key: FactorChanBeichiScore, Label: "缠论背驰强度",
			Sign: +1, NeutralValue: 0.0, NaturalScale: 0.50,
		},
		{
			Key: FactorSealToFloatMV, Label: "封单流通市值比",
			Sign: +1, NeutralValue: 0.015, NaturalScale: 0.015,
		},
	}
}

// ComputeMultiFactorCrossSection 对全横截面快照执行 MAD 去极值 + Z-Score 标准化并合成 MultiFactorComposite。
// 对任一因子：若横截面有效观测 >= 3 且存在离散度，使用 WinsorizeMAD + ZScore；
// 否则对该因子回退到领域中性中心/自然尺度标准化，严格保持缺失标的为 nil（「没取到 ≠ 0」）。
func ComputeMultiFactorCrossSection(snaps []Snapshot, specs []MultiFactorSpec) map[string]*MultiFactorResult {
	return computeMultiFactorCrossSection(snaps, specs, defaultFactorAlphaScale)
}

func computeMultiFactorCrossSection(snaps []Snapshot, specs []MultiFactorSpec, alphaScale float64) map[string]*MultiFactorResult {
	if len(specs) == 0 {
		specs = DefaultMultiFactorSpecs()
	}
	if !isFinite(alphaScale) || alphaScale <= 0 {
		alphaScale = defaultFactorAlphaScale
	}
	out := make(map[string]*MultiFactorResult, len(snaps))
	if len(snaps) == 0 {
		return out
	}

	// 1. 按因子收集全横截面原始观测值
	rawByFactor := make([]map[string]float64, len(specs))
	zByFactor := make([]map[string]float64, len(specs))
	usedCross := make([]bool, len(specs))
	for fIdx, sp := range specs {
		raw := make(map[string]float64)
		for _, s := range snaps {
			if s.Symbol == "" {
				continue
			}
			v, ok := readSpecFactor(s, sp)
			if !ok {
				continue
			}
			raw[s.Symbol] = v
		}
		rawByFactor[fIdx] = raw
		if len(raw) >= minCrossSectionCount {
			win := WinsorizeMAD(raw, defaultWinsorizeK)
			z := ZScore(win)
			// 仅当横截面存在非零离散度时采用横截面 Z-Score；全相同时回退自然尺度避免丢失信号水平
			hasDispersion := false
			for _, zv := range z {
				if math.Abs(zv) > eps {
					hasDispersion = true
					break
				}
			}
			if hasDispersion {
				zByFactor[fIdx] = z
				usedCross[fIdx] = true
			}
		}
	}

	// 2. 为每只股票合成多因子 Alpha 与精确因子贡献明细
	for _, s := range snaps {
		if s.Symbol == "" {
			continue
		}
		res := &MultiFactorResult{
			Contributions: make([]FactorContribution, len(specs)),
		}
		var compZ float64
		for fIdx, sp := range specs {
			fc := FactorContribution{
				Key:    sp.Key,
				Label:  sp.Label,
				Weight: sp.Weight,
				Prior:  sp.Prior,
				Sign:   sp.Sign,
			}
			if rawVal, ok := rawByFactor[fIdx][s.Symbol]; ok {
				var z float64
				if usedCross[fIdx] {
					z = clamp(zByFactor[fIdx][s.Symbol], -defaultFactorClipZ, defaultFactorClipZ)
					res.CrossSection = true
				} else {
					z = domainStandardize(rawVal, sp)
				}
				pts := alphaScale * sp.Weight * sp.Sign * z
				rv := rawVal
				zv := z
				fc.Value = &rv
				fc.ZScore = &zv
				fc.Points = pts
				fc.Observed = true
				compZ += sp.Weight * sp.Sign * z
				res.ObservedCount++
			}
			res.Contributions[fIdx] = fc
		}
		res.CompositeZ = compZ
		res.AlphaPoints = alphaScale * compZ
		res.Score = clamp(50.0+res.AlphaPoints*(50.0/30.0), 0, 100)
		out[s.Symbol] = res
	}
	return out
}

// EvaluateMultiFactorSnapshot 对单只快照计算 MultiFactorComposite（在无横截面上下文时使用领域标准化）。
// 若 6 个核心因子全部缺失，返回 ObservedCount=0 且 AlphaPoints=0（严格「没取到 ≠ 0」）。
func EvaluateMultiFactorSnapshot(s Snapshot, specs []MultiFactorSpec) *MultiFactorResult {
	return evaluateMultiFactorSnapshot(s, specs, defaultFactorAlphaScale)
}

func evaluateMultiFactorSnapshot(s Snapshot, specs []MultiFactorSpec, alphaScale float64) *MultiFactorResult {
	if len(specs) == 0 {
		specs = DefaultMultiFactorSpecs()
	}
	if !isFinite(alphaScale) || alphaScale <= 0 {
		alphaScale = defaultFactorAlphaScale
	}
	res := &MultiFactorResult{
		Contributions: make([]FactorContribution, len(specs)),
	}
	var compZ float64
	for i, sp := range specs {
		fc := FactorContribution{
			Key:    sp.Key,
			Label:  sp.Label,
			Weight: sp.Weight,
			Prior:  sp.Prior,
			Sign:   sp.Sign,
		}
		if rawVal, ok := readSpecFactor(s, sp); ok {
			z := domainStandardize(rawVal, sp)
			pts := alphaScale * sp.Weight * sp.Sign * z
			rv := rawVal
			zv := z
			fc.Value = &rv
			fc.ZScore = &zv
			fc.Points = pts
			fc.Observed = true
			compZ += sp.Weight * sp.Sign * z
			res.ObservedCount++
		}
		res.Contributions[i] = fc
	}
	res.CompositeZ = compZ
	res.AlphaPoints = alphaScale * compZ
	res.Score = clamp(50.0+res.AlphaPoints*(50.0/30.0), 0, 100)
	return res
}

func readSpecFactor(s Snapshot, sp MultiFactorSpec) (float64, bool) {
	v, ok := s.Factor(sp.Key)
	if !ok || !isFinite(v) {
		return 0, false
	}
	if sp.IsPercentile {
		v = normPercentile(v)
	}
	return v, true
}

func domainStandardize(val float64, sp MultiFactorSpec) float64 {
	scale := sp.NaturalScale
	if !isFinite(scale) || scale <= eps {
		scale = 1.0
	}
	return clamp((val-sp.NeutralValue)/scale, -defaultFactorClipZ, defaultFactorClipZ)
}
