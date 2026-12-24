package allocation

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// LayerID 标识四层全天候资金策略矩阵的资产层。
type LayerID string

const (
	// LayerCoreMultiFactor 层 A：中频多因子核心基石仓（目标区间 45%–55%）。
	LayerCoreMultiFactor LayerID = "core_multi_factor"
	// LayerSatelliteShort 层 B：超短线情绪与龙头卫星进攻仓（目标区间 20%–30%）。
	LayerSatelliteShort LayerID = "satellite_short"
	// LayerETFRotation 层 C：免印花税多资产 ETF 防御轮动仓（目标区间 15%–25%）。
	LayerETFRotation LayerID = "etf_rotation"
	// LayerIntradayT0CashRepo 层 D：底仓日内 T+0 + 尾盘国债逆回购（零新增隔夜 Beta）。
	LayerIntradayT0CashRepo LayerID = "intraday_t0_cash_repo"

	// DefaultMaxSingleStrategyWeight 周度动态配权单子策略硬上限 35%。
	DefaultMaxSingleStrategyWeight = 0.35
	// CalmarClipMin / CalmarClipMax 60 日卡玛相对均值乘数截断区间 [0.5, 1.5]。
	CalmarClipMin = 0.5
	CalmarClipMax = 1.5
)

// LayerSpec 定义单个资产层的法定权重带宽、默认目标权重与隔夜 Beta 属性。
type LayerSpec struct {
	ID                LayerID `json:"id"`
	Name              string  `json:"name"`
	MinWeight         float64 `json:"min_weight"`
	MaxWeight         float64 `json:"max_weight"`
	DefaultWeight     float64 `json:"default_weight"`
	AddsOvernightBeta bool    `json:"adds_overnight_beta"`
	Description       string  `json:"description"`
}

// DefaultFourLayerSpecs 返回标准四层全天候资金矩阵基线规格：
//   - CoreMultiFactor: 45%–55%（默认 50%）
//   - SatelliteShort:  20%–30%（默认 25%）
//   - EtfRotation:     15%–25%（默认 20%）
//   - IntradayT0+CashRepo: 零新增隔夜 Beta（默认 5% 现金底仓 + 依托底仓 T+0 & 闲置现金逆回购）
func DefaultFourLayerSpecs() []LayerSpec {
	return []LayerSpec{
		{
			ID:                LayerCoreMultiFactor,
			Name:              "核心基石仓（中频多因子）",
			MinWeight:         0.45,
			MaxWeight:         0.55,
			DefaultWeight:     0.50,
			AddsOvernightBeta: true,
			Description:       "3–10 日调仓中频多因子增强，Barra 行业/风格中性化约束",
		},
		{
			ID:                LayerSatelliteShort,
			Name:              "卫星进攻仓（超短线情绪龙头）",
			MinWeight:         0.20,
			MaxWeight:         0.30,
			DefaultWeight:     0.25,
			AddsOvernightBeta: true,
			Description:       "情绪周期 × 龙头接力与竞价博弈，受 Veto/Regime/R17 强约束",
		},
		{
			ID:                LayerETFRotation,
			Name:              "防御轮动仓（免印花税 ETF）",
			MinWeight:         0.15,
			MaxWeight:         0.25,
			DefaultWeight:     0.20,
			AddsOvernightBeta: true,
			Description:       "宽基/红利/跨市场/黄金/30Y国债免印花税动量风险平价轮动",
		},
		{
			ID:                LayerIntradayT0CashRepo,
			Name:              "零 Beta 增厚层（底仓 T+0 + 尾盘逆回购）",
			MinWeight:         0.00,
			MaxWeight:         1.00,
			DefaultWeight:     0.05,
			AddsOvernightBeta: false,
			Description:       "依托既有底仓做 14:40 必平日内回转 T+0，闲置现金 14:52–15:25 自动 GC001/R-001 逆回购，新增隔夜 Beta 恒为 0",
		},
	}
}

// BudgetInput 是四层资金预算引擎的输入快照。
// 严守「没取到 != 0」：账户总资产/闲置现金/底仓市值缺失时必须传 nil，绝不用 0 冒充。
type BudgetInput struct {
	TotalEquity       *float64            `json:"total_equity,omitempty"`
	IdleCash          *float64            `json:"idle_cash,omitempty"`
	BaseHoldingsValue *float64            `json:"base_holdings_value,omitempty"`
	MacroMaxPos       *float64            `json:"macro_max_pos,omitempty"` // [0, 1] 顶栏宏观仓位旋钮
	CrisisTier        int                 `json:"crisis_tier,omitempty"`   // R17 档位 0/1/2/3
	RegimeStage       string              `json:"regime_stage,omitempty"`  // ice/recover/warm/hot/fade
	CustomTargets     map[LayerID]float64 `json:"custom_targets,omitempty"`
	T0OverlayCapRatio float64             `json:"t0_overlay_cap_ratio,omitempty"` // 默认 0.30（最多动用底仓 30% 做日内回转）
	AsOf              time.Time           `json:"as_of,omitempty"`
}

// LayerBudgetRow 描述单个资产层的政策目标、风控后实际有效预算与资金额。
type LayerBudgetRow struct {
	ID                 LayerID  `json:"id"`
	Name               string   `json:"name"`
	BandMin            float64  `json:"band_min"`
	BandMax            float64  `json:"band_max"`
	PolicyWeight       float64  `json:"policy_weight"`
	EffectiveWeight    float64  `json:"effective_weight"`
	EffectiveCNY       *float64 `json:"effective_cny,omitempty"`
	AddsOvernightBeta  bool     `json:"adds_overnight_beta"`
	AddedOvernightBeta float64  `json:"added_overnight_beta"`
	Notes              []string `json:"notes,omitempty"`
}

// LayerBudgetResult 是四层全天候资金预算的计算输出。
type LayerBudgetResult struct {
	AsOf                  time.Time        `json:"as_of"`
	DataComplete          bool             `json:"data_complete"`
	RegimeStage           string           `json:"regime_stage"`
	CrisisTier            int              `json:"crisis_tier"`
	EffectiveRiskCap      float64          `json:"effective_risk_cap"`
	TotalEquity           *float64         `json:"total_equity,omitempty"`
	CashReserveWeight     float64          `json:"cash_reserve_weight"`
	CashReserveCNY        *float64         `json:"cash_reserve_cny,omitempty"`
	T0OverlayCapCNY       *float64         `json:"t0_overlay_cap_cny,omitempty"`
	CashRepoDeployableCNY *float64         `json:"cash_repo_deployable_cny,omitempty"`
	LayerDOvernightBeta   float64          `json:"layer_d_overnight_beta"` // 恒为 0
	Layers                []LayerBudgetRow `json:"layers"`
	Warnings              []string         `json:"warnings,omitempty"`
}

// ComputeLayerBudget 计算四层全天候资金预算：
//  1. 校验三层风险资产（Core 45–55%、Satellite 20–30%、ETF 15–25%）均落在法定带宽内且总和 <= 1.0；
//  2. 按内盘情绪周期（ice/recover/warm/hot/fade）在法定带宽内微调政策目标；
//  3. 叠加宏观总仓位旋钮（MacroMaxPos）与 R17 危机四级上限（100%/60%/40%/20%），优先收缩高波动卫星层；
//  4. 释放资金自动划入层 D 现金/逆回购池，且层 D 新增隔夜 Beta 严格为 0；
//  5. 当 TotalEquity 缺失（nil）时，严守「没取到 != 0」，全部金额字段返回 nil。
func ComputeLayerBudget(in BudgetInput) (LayerBudgetResult, error) {
	specs := DefaultFourLayerSpecs()
	byID := make(map[LayerID]LayerSpec, len(specs))
	for _, s := range specs {
		byID[s.ID] = s
	}

	if in.CrisisTier < 0 || in.CrisisTier > 3 {
		return LayerBudgetResult{}, fmt.Errorf("invalid crisis_tier %d: must be in [0, 3]", in.CrisisTier)
	}
	if in.MacroMaxPos != nil {
		if !finite(*in.MacroMaxPos) || *in.MacroMaxPos < 0 || *in.MacroMaxPos > 1 {
			return LayerBudgetResult{}, fmt.Errorf("invalid macro_max_pos %.4f: must be in [0, 1]", *in.MacroMaxPos)
		}
	}
	if in.TotalEquity != nil && (!finite(*in.TotalEquity) || *in.TotalEquity < 0) {
		return LayerBudgetResult{}, fmt.Errorf("invalid total_equity")
	}
	if in.IdleCash != nil && (!finite(*in.IdleCash) || *in.IdleCash < 0) {
		return LayerBudgetResult{}, fmt.Errorf("invalid idle_cash")
	}
	if in.BaseHoldingsValue != nil && (!finite(*in.BaseHoldingsValue) || *in.BaseHoldingsValue < 0) {
		return LayerBudgetResult{}, fmt.Errorf("invalid base_holdings_value")
	}

	// 1. 确定三层风险资产的政策基线权重
	policy := map[LayerID]float64{
		LayerCoreMultiFactor: byID[LayerCoreMultiFactor].DefaultWeight,
		LayerSatelliteShort:  byID[LayerSatelliteShort].DefaultWeight,
		LayerETFRotation:     byID[LayerETFRotation].DefaultWeight,
	}

	stage := strings.ToLower(strings.TrimSpace(in.RegimeStage))
	switch stage {
	case "hot":
		policy[LayerCoreMultiFactor] = 0.50
		policy[LayerSatelliteShort] = 0.30
		policy[LayerETFRotation] = 0.15
	case "warm":
		policy[LayerCoreMultiFactor] = 0.50
		policy[LayerSatelliteShort] = 0.28
		policy[LayerETFRotation] = 0.17
	case "recover":
		policy[LayerCoreMultiFactor] = 0.50
		policy[LayerSatelliteShort] = 0.25
		policy[LayerETFRotation] = 0.20
	case "fade":
		policy[LayerCoreMultiFactor] = 0.48
		policy[LayerSatelliteShort] = 0.20
		policy[LayerETFRotation] = 0.25
	case "ice":
		policy[LayerCoreMultiFactor] = 0.45
		policy[LayerSatelliteShort] = 0.20
		policy[LayerETFRotation] = 0.25
	case "":
		stage = "neutral"
	default:
		return LayerBudgetResult{}, fmt.Errorf("unknown regime_stage %q", in.RegimeStage)
	}

	// 若调用方显式指定自定义目标，严格校验是否落在法定带宽内
	for _, id := range []LayerID{LayerCoreMultiFactor, LayerSatelliteShort, LayerETFRotation} {
		if w, ok := in.CustomTargets[id]; ok {
			sp := byID[id]
			if !finite(w) || w < sp.MinWeight-1e-9 || w > sp.MaxWeight+1e-9 {
				return LayerBudgetResult{}, fmt.Errorf("layer %s target %.4f outside allowed band [%.2f, %.2f]", id, w, sp.MinWeight, sp.MaxWeight)
			}
			policy[id] = w
		}
	}
	riskPolicySum := policy[LayerCoreMultiFactor] + policy[LayerSatelliteShort] + policy[LayerETFRotation]
	if riskPolicySum > 1.0+1e-9 {
		return LayerBudgetResult{}, fmt.Errorf("sum of risk layer policy weights %.4f exceeds 1.0", riskPolicySum)
	}
	policy[LayerIntradayT0CashRepo] = math.Max(0, 1.0-riskPolicySum)

	// 2. 叠加宏观总仓位旋钮与 R17 危机四级上限
	effectiveCap := 1.0
	if in.MacroMaxPos != nil && *in.MacroMaxPos < effectiveCap {
		effectiveCap = *in.MacroMaxPos
	}
	crisisCap := crisisTierPositionCap(in.CrisisTier)
	if crisisCap < effectiveCap {
		effectiveCap = crisisCap
	}

	eff := map[LayerID]float64{
		LayerCoreMultiFactor: policy[LayerCoreMultiFactor],
		LayerSatelliteShort:  policy[LayerSatelliteShort],
		LayerETFRotation:     policy[LayerETFRotation],
	}
	notes := map[LayerID][]string{}

	// R17 危机分级硬约束：Lv1 起暂停短线卫星新开仓；Lv3 权益总仓 <= 20% 且优先转入防御/逆回购
	switch in.CrisisTier {
	case 1:
		eff[LayerSatelliteShort] = 0
		notes[LayerSatelliteShort] = append(notes[LayerSatelliteShort], "R17 Lv1 警戒：暂停短线卫星新开仓，预算转入防御/现金池")
	case 2:
		eff[LayerSatelliteShort] = 0
		notes[LayerSatelliteShort] = append(notes[LayerSatelliteShort], "R17 Lv2 收缩：清空短线预算，仅限大中盘核心与防御 ETF")
	case 3:
		eff[LayerSatelliteShort] = 0
		notes[LayerSatelliteShort] = append(notes[LayerSatelliteShort], "R17 Lv3 防御：暂停全部短线与高风险权益，资金切入国债/黄金/逆回购")
	}

	// 若剩余风险层总和仍高于 effectiveCap，优先压缩 Satellite → Core → ETF（保留防御轮动优先级）
	excess := (eff[LayerCoreMultiFactor] + eff[LayerSatelliteShort] + eff[LayerETFRotation]) - effectiveCap
	if excess > 1e-9 {
		for _, id := range []LayerID{LayerSatelliteShort, LayerCoreMultiFactor, LayerETFRotation} {
			if excess <= 1e-9 {
				break
			}
			cut := math.Min(eff[id], excess)
			if cut > 0 {
				eff[id] -= cut
				excess -= cut
				notes[id] = append(notes[id], fmt.Sprintf("受宏观旋钮/R17上限(%.0f%%)压缩 %.1f%%", effectiveCap*100, cut*100))
			}
		}
	}

	effRiskSum := eff[LayerCoreMultiFactor] + eff[LayerSatelliteShort] + eff[LayerETFRotation]
	eff[LayerIntradayT0CashRepo] = math.Max(0, 1.0-effRiskSum)
	notes[LayerIntradayT0CashRepo] = append(notes[LayerIntradayT0CashRepo], "14:40 T+0 必平 + 14:52–15:25 闲置现金国债逆回购，新增隔夜 Beta = 0")

	asOf := in.AsOf
	if asOf.IsZero() {
		asOf = time.Now().UTC()
	}

	res := LayerBudgetResult{
		AsOf:                asOf,
		DataComplete:        in.TotalEquity != nil && *in.TotalEquity > 0,
		RegimeStage:         stage,
		CrisisTier:          in.CrisisTier,
		EffectiveRiskCap:    round4(effectiveCap),
		CashReserveWeight:   round4(eff[LayerIntradayT0CashRepo]),
		LayerDOvernightBeta: 0.0,
		Layers:              make([]LayerBudgetRow, 0, len(specs)),
	}

	if in.TotalEquity != nil && *in.TotalEquity > 0 {
		eq := cents(*in.TotalEquity)
		res.TotalEquity = fptr(eq)
		res.CashReserveCNY = fptr(cents(eq * eff[LayerIntradayT0CashRepo]))
	} else {
		res.Warnings = append(res.Warnings, "账户总资产未就绪（没取到 != 0），仅输出政策/有效比例，金额字段置空")
	}

	t0Ratio := in.T0OverlayCapRatio
	if !finite(t0Ratio) || t0Ratio <= 0 || t0Ratio > 1 {
		t0Ratio = 0.30
	}
	if in.BaseHoldingsValue != nil && *in.BaseHoldingsValue > 0 {
		res.T0OverlayCapCNY = fptr(cents(*in.BaseHoldingsValue * t0Ratio))
	} else if res.TotalEquity != nil {
		// 若未单传底仓市值，以核心基石有效资金按比例估算底仓 T+0 上限
		res.T0OverlayCapCNY = fptr(cents(*res.TotalEquity * eff[LayerCoreMultiFactor] * t0Ratio))
	}

	if in.IdleCash != nil {
		res.CashRepoDeployableCNY = fptr(cents(*in.IdleCash))
	} else if res.CashReserveCNY != nil {
		res.CashRepoDeployableCNY = fptr(*res.CashReserveCNY)
	}

	for _, sp := range specs {
		row := LayerBudgetRow{
			ID:                 sp.ID,
			Name:               sp.Name,
			BandMin:            sp.MinWeight,
			BandMax:            sp.MaxWeight,
			PolicyWeight:       round4(policy[sp.ID]),
			EffectiveWeight:    round4(eff[sp.ID]),
			AddsOvernightBeta:  sp.AddsOvernightBeta,
			AddedOvernightBeta: 0,
			Notes:              notes[sp.ID],
		}
		if sp.AddsOvernightBeta {
			row.AddedOvernightBeta = row.EffectiveWeight
		}
		if res.TotalEquity != nil {
			row.EffectiveCNY = fptr(cents(*res.TotalEquity * eff[sp.ID]))
		}
		res.Layers = append(res.Layers, row)
	}

	return res, nil
}

func crisisTierPositionCap(tier int) float64 {
	switch tier {
	case 0:
		return 1.0
	case 1:
		return 0.60
	case 2:
		return 0.40
	case 3:
		return 0.20
	default:
		return 0.20
	}
}

// StrategyMetrics 描述周度动态配权中单条子策略的客观量化绩效指标。
// 严守「没取到 != 0」：所有统计指标使用指针，nil 表示缺失，绝不用 0 冒充。
type StrategyMetrics struct {
	StrategyID         string   `json:"strategy_id"`
	Name               string   `json:"name,omitempty"`
	Layer              LayerID  `json:"layer,omitempty"`
	Active             bool     `json:"active"`
	AnnualizedVol      *float64 `json:"annualized_vol,omitempty"`      // sigma_k (> 0)
	Calmar60D          *float64 `json:"calmar_60d,omitempty"`          // 60 日卡玛比率
	MeanPairwiseCorr   *float64 `json:"mean_pairwise_corr,omitempty"`  // mean_rho_k ∈ [-1, 1]（若未传则由 CorrMatrix 自动计算）
	CrowdingPercentile *float64 `json:"crowding_percentile,omitempty"` // 拥挤度分位 [0, 100]（用于自动计算 CrowdingDiscount）
	CrowdingDiscount   *float64 `json:"crowding_discount,omitempty"`   // 显式拥挤度折价系数 [0, 1]（优先级高于分位）
}

// RebalanceInput 是周度动态资本分配器的输入。
type RebalanceInput struct {
	Strategies      []StrategyMetrics             `json:"strategies"`
	CorrMatrix      map[string]map[string]float64 `json:"corr_matrix,omitempty"`       // 可选：策略间相关系数矩阵
	MaxSingleWeight float64                       `json:"max_single_weight,omitempty"` // 默认 0.35（硬上限不得超过 0.35）
	AsOf            time.Time                     `json:"as_of,omitempty"`
}

// StrategyWeightResult 是单条子策略的周度配权分解明细。
type StrategyWeightResult struct {
	StrategyID       string   `json:"strategy_id"`
	Name             string   `json:"name,omitempty"`
	Layer            LayerID  `json:"layer,omitempty"`
	Eligible         bool     `json:"eligible"`
	ExcludedReason   string   `json:"excluded_reason,omitempty"`
	AnnualizedVol    *float64 `json:"annualized_vol,omitempty"`
	InvVol           *float64 `json:"inv_vol,omitempty"`
	Calmar60D        *float64 `json:"calmar_60d,omitempty"`
	CalmarMultiplier *float64 `json:"calmar_multiplier,omitempty"`
	MeanCorr         *float64 `json:"mean_corr,omitempty"`
	CorrMultiplier   *float64 `json:"corr_multiplier,omitempty"`
	CrowdingDiscount *float64 `json:"crowding_discount,omitempty"`
	RawScore         *float64 `json:"raw_score,omitempty"`
	UncappedWeight   *float64 `json:"uncapped_weight,omitempty"`
	LossScale        *float64 `json:"loss_scale,omitempty"` // 亏损策略的仓位折减 [0,1]，折出部分留现金
	FinalWeight      float64  `json:"final_weight"`
	Capped           bool     `json:"capped"`
}

// RebalanceResult 汇总周度动态资本分配结果与可审计中间项。
type RebalanceResult struct {
	AsOf                  time.Time              `json:"as_of"`
	Formula               string                 `json:"formula"`
	MaxSingleWeight       float64                `json:"max_single_weight"`
	MeanCalmar60D         *float64               `json:"mean_calmar_60d,omitempty"`
	EligibleCount         int                    `json:"eligible_count"`
	TotalAllocatedWeight  float64                `json:"total_allocated_weight"`
	UnallocatedCashWeight float64                `json:"unallocated_cash_weight"`
	Weights               []StrategyWeightResult `json:"weights"`
	LayerTotals           map[LayerID]float64    `json:"layer_totals"`
	LayerBandBreaches     []string               `json:"layer_band_breaches,omitempty"`
}

// DeriveCrowdingDiscount 将拥挤度分位 [0, 100] 映射为单调非增折价系数 (0, 1]：
//   - <= 70 分位：1.0（无折价）
//   - (70, 95) 分位：线性递减至 0.25
//   - >= 95 分位：0.10（极度拥挤重惩罚）
func DeriveCrowdingDiscount(pct float64) float64 {
	if !finite(pct) || pct <= 70.0 {
		return 1.0
	}
	if pct >= 95.0 {
		return 0.10
	}
	return 1.0 - 0.75*(pct-70.0)/25.0
}

// RebalanceWeeklyWeights 实现周度动态资金分配公式：
//
//	W_k ∝ (1 / sigma_k) × clip(Calmar_60d / mean_Calmar, 0.5, 1.5) × (1 - mean_rho_k) × CrowdingDiscount
//
// 约束与安全边界：
//  1. 单策略硬上限 <= 35%（即使外部传入更大值也会被强制钳位到 0.35）；
//  2. 采用迭代注水投影（water-filling simplex projection）将超上限部分的权重按比例重分配给未触顶策略；
//  3. 若合格策略数不足以在 <=35% 上限下填满 100%（例如仅 1–2 条策略），绝不突破 35% 上限，余量显式留存至 UnallocatedCashWeight；
//  4. 相对权重只决定「谁多谁少」。处于亏损期（Calmar < 0）的策略按 LossExposureScale 折减绝对仓位，
//     折出部分留现金、不转给其他策略——否则全部策略都在亏损时仍会 100% 满仓；
//  5. 公式不约束层级合计；某层合计超出其配置带上限时在 LayerBandBreaches 如实列出，由使用者决定；
//  6. 缺失 sigma_k / calmar_60d / 非法数值的策略按 Fail-Closed 排除并注明原因，绝不用 0 参与除零计算。
func RebalanceWeeklyWeights(in RebalanceInput) (RebalanceResult, error) {
	if len(in.Strategies) == 0 {
		return RebalanceResult{}, fmt.Errorf("strategies must not be empty")
	}

	maxCap := in.MaxSingleWeight
	if maxCap <= 0 || maxCap > DefaultMaxSingleStrategyWeight {
		maxCap = DefaultMaxSingleStrategyWeight
	}
	if !finite(maxCap) {
		return RebalanceResult{}, fmt.Errorf("invalid max_single_weight")
	}

	asOf := in.AsOf
	if asOf.IsZero() {
		asOf = time.Now().UTC()
	}

	seen := make(map[string]bool, len(in.Strategies))
	results := make([]StrategyWeightResult, len(in.Strategies))

	type candidate struct {
		idx              int
		id               string
		sigma            float64
		calmar           float64
		meanRho          float64
		crowdingDiscount float64
		rawScore         float64
	}
	var eligible []candidate

	// 第一遍：校验基础身份、活跃态、波动率、卡玛与拥挤度折价
	validIndices := make([]int, 0, len(in.Strategies))
	for i, s := range in.Strategies {
		id := strings.TrimSpace(s.StrategyID)
		if id == "" {
			return RebalanceResult{}, fmt.Errorf("strategy at index %d has empty strategy_id", i)
		}
		if seen[id] {
			return RebalanceResult{}, fmt.Errorf("duplicate strategy_id %q", id)
		}
		seen[id] = true

		results[i] = StrategyWeightResult{
			StrategyID: id,
			Name:       s.Name,
			Layer:      s.Layer,
		}
		if !s.Active {
			results[i].ExcludedReason = "inactive"
			continue
		}
		if s.AnnualizedVol == nil || !finite(*s.AnnualizedVol) || *s.AnnualizedVol <= 0 {
			results[i].ExcludedReason = "unverified_or_nonpositive_vol"
			continue
		}
		if s.Calmar60D == nil || !finite(*s.Calmar60D) {
			results[i].ExcludedReason = "unverified_calmar_60d"
			continue
		}
		if s.CrowdingDiscount != nil && (!finite(*s.CrowdingDiscount) || *s.CrowdingDiscount < 0 || *s.CrowdingDiscount > 1) {
			results[i].ExcludedReason = "invalid_crowding_discount"
			continue
		}
		if s.CrowdingPercentile != nil && (!finite(*s.CrowdingPercentile) || *s.CrowdingPercentile < 0 || *s.CrowdingPercentile > 100) {
			results[i].ExcludedReason = "invalid_crowding_percentile"
			continue
		}
		validIndices = append(validIndices, i)
	}

	// 第二遍：确定每条候选策略的 mean_rho_k（优先显式字段，其次 CorrMatrix）
	for _, i := range validIndices {
		s := in.Strategies[i]
		id := strings.TrimSpace(s.StrategyID)

		var rho float64
		if s.MeanPairwiseCorr != nil {
			if !finite(*s.MeanPairwiseCorr) || *s.MeanPairwiseCorr < -1 || *s.MeanPairwiseCorr > 1 {
				results[i].ExcludedReason = "invalid_mean_corr"
				continue
			}
			rho = *s.MeanPairwiseCorr
		} else if len(validIndices) == 1 {
			rho = 0.0
		} else if len(in.CorrMatrix) > 0 {
			sumRho, cnt := 0.0, 0
			for _, j := range validIndices {
				if i == j {
					continue
				}
				otherID := strings.TrimSpace(in.Strategies[j].StrategyID)
				r, ok := lookupCorr(in.CorrMatrix, id, otherID)
				if !ok || !finite(r) || r < -1 || r > 1 {
					cnt = -1
					break
				}
				sumRho += r
				cnt++
			}
			if cnt <= 0 {
				results[i].ExcludedReason = "unverified_pairwise_corr"
				continue
			}
			rho = sumRho / float64(cnt)
		} else {
			results[i].ExcludedReason = "unverified_pairwise_corr"
			continue
		}

		discount := 1.0
		if s.CrowdingDiscount != nil {
			discount = *s.CrowdingDiscount
		} else if s.CrowdingPercentile != nil {
			discount = DeriveCrowdingDiscount(*s.CrowdingPercentile)
		}

		eligible = append(eligible, candidate{
			idx:              i,
			id:               id,
			sigma:            *s.AnnualizedVol,
			calmar:           *s.Calmar60D,
			meanRho:          rho,
			crowdingDiscount: discount,
		})
	}

	res := RebalanceResult{
		AsOf:                  asOf,
		Formula:               "W_k ∝ (1/sigma_k) × clip(Calmar_60d / mean_Calmar, 0.5, 1.5) × (1 - mean_rho_k) × CrowdingDiscount",
		MaxSingleWeight:       maxCap,
		EligibleCount:         len(eligible),
		UnallocatedCashWeight: 1.0,
		Weights:               results,
		LayerTotals:           map[LayerID]float64{},
	}
	if len(eligible) == 0 {
		return res, nil
	}

	// 计算合格策略的 mean_Calmar
	calmarSum := 0.0
	for _, c := range eligible {
		calmarSum += c.calmar
	}
	meanCalmar := calmarSum / float64(len(eligible))
	res.MeanCalmar60D = fptr(round4(meanCalmar))

	// 计算原始得分 raw_k
	totalRaw := 0.0
	for k := range eligible {
		c := &eligible[k]
		invVol := 1.0 / c.sigma
		calmarMult := computeCalmarMultiplier(c.calmar, meanCalmar)
		corrMult := math.Max(0.0, 1.0-c.meanRho)
		raw := invVol * calmarMult * corrMult * c.crowdingDiscount
		c.rawScore = raw
		totalRaw += raw

		r := &res.Weights[c.idx]
		r.Eligible = true
		r.AnnualizedVol = fptr(c.sigma)
		r.InvVol = fptr(round6(invVol))
		r.Calmar60D = fptr(c.calmar)
		r.CalmarMultiplier = fptr(round6(calmarMult))
		r.MeanCorr = fptr(round6(c.meanRho))
		r.CorrMultiplier = fptr(round6(corrMult))
		r.CrowdingDiscount = fptr(round6(c.crowdingDiscount))
		r.RawScore = fptr(round6(raw))
	}

	if totalRaw <= 0 {
		return res, nil
	}

	// 记录未限幅权重
	rawVec := make([]float64, len(eligible))
	for k, c := range eligible {
		rawVec[k] = c.rawScore
		res.Weights[c.idx].UncappedWeight = fptr(round6(c.rawScore / totalRaw))
	}

	// 迭代注水投影：保证 0 <= w_k <= maxCap 且在可行时 sum(w_k) == 1.0
	weights, capped := projectCappedWeights(rawVec, maxCap)
	for k, c := range eligible {
		scale := LossExposureScale(c.calmar)
		res.Weights[c.idx].LossScale = fptr(round6(scale))
		weights[k] *= scale
	}
	totalAlloc := 0.0
	for k, c := range eligible {
		w := weights[k]
		res.Weights[c.idx].FinalWeight = round6(w)
		res.Weights[c.idx].Capped = capped[k]
		totalAlloc += res.Weights[c.idx].FinalWeight
		if res.Weights[c.idx].Layer != "" {
			res.LayerTotals[res.Weights[c.idx].Layer] = round6(res.LayerTotals[res.Weights[c.idx].Layer] + res.Weights[c.idx].FinalWeight)
		}
	}

	// 消除微小舍入误差（若理论应归一化到 1.0 且不违反 maxCap）
	if math.Abs(totalAlloc-1.0) <= 1e-4 {
		// 找到一个未触顶且权重最大的策略微调尾部舍入误差
		bestIdx := -1
		bestW := -1.0
		for _, c := range eligible {
			r := &res.Weights[c.idx]
			if !r.Capped && r.FinalWeight > bestW {
				bestW = r.FinalWeight
				bestIdx = c.idx
			}
		}
		if bestIdx >= 0 {
			diff := round6(1.0 - totalAlloc)
			candidateW := round6(res.Weights[bestIdx].FinalWeight + diff)
			if candidateW >= 0 && candidateW <= maxCap+1e-9 {
				res.Weights[bestIdx].FinalWeight = candidateW
				if res.Weights[bestIdx].Layer != "" {
					res.LayerTotals[res.Weights[bestIdx].Layer] = round6(res.LayerTotals[res.Weights[bestIdx].Layer] + diff)
				}
				totalAlloc = 1.0
			}
		}
	}

	res.TotalAllocatedWeight = round6(totalAlloc)
	res.UnallocatedCashWeight = round6(math.Max(0, 1.0-totalAlloc))

	for _, sp := range DefaultFourLayerSpecs() {
		if got := res.LayerTotals[sp.ID]; got > sp.MaxWeight+1e-6 {
			res.LayerBandBreaches = append(res.LayerBandBreaches, fmt.Sprintf("%s: %.1f%% > 上限 %.0f%%", sp.ID, got*100, sp.MaxWeight*100))
		}
	}

	// 确保输出层汇总键稳定（仅排序辅助验证，map 在 JSON 序列化时标准库按键排序）
	sort.SliceStable(res.Weights, func(i, j int) bool {
		return false // 保留输入顺序
	})
	return res, nil
}

// LossExposureScale 是亏损策略的仓位折减系数。60 日卡玛 = 年化收益/最大回撤，
// 60 个交易日约为 1/4 年，故 calmar/4 = 区间收益/最大回撤：-4 表示区间亏损等于最大回撤
// （正停在谷底），折减到 0；0 表示不亏，不折减；其间线性。
func LossExposureScale(calmar float64) float64 {
	if !finite(calmar) {
		return 0
	}
	return math.Max(0, math.Min(1, 1+calmar/4))
}

// computeCalmarMultiplier 计算 clip(Calmar_60d / mean_Calmar, 0.5, 1.5)。
// 当 mean_Calmar <= 0（极端全市场回撤期）时，使用单调保序平移避免除零或负号翻转。
func computeCalmarMultiplier(calmar, meanCalmar float64) float64 {
	var ratio float64
	if meanCalmar > 1e-9 {
		ratio = calmar / meanCalmar
	} else {
		scale := math.Max(math.Abs(meanCalmar), 1.0)
		ratio = 1.0 + (calmar-meanCalmar)/scale
	}
	if ratio < CalmarClipMin {
		return CalmarClipMin
	}
	if ratio > CalmarClipMax {
		return CalmarClipMax
	}
	return ratio
}

// projectCappedWeights 执行单策略硬上限投影（water-filling）。
// 若所有正得分策略均被锁定在 cap 且 cap * count < 1.0，则保持严格 <= cap，不突破上限。
func projectCappedWeights(raw []float64, cap float64) ([]float64, []bool) {
	n := len(raw)
	w := make([]float64, n)
	locked := make([]bool, n)
	remaining := 1.0

	for {
		activeSum := 0.0
		for i := 0; i < n; i++ {
			if !locked[i] && raw[i] > 0 {
				activeSum += raw[i]
			}
		}
		if activeSum <= 0 || remaining <= 1e-12 {
			break
		}
		hitCap := false
		for i := 0; i < n; i++ {
			if locked[i] || raw[i] <= 0 {
				continue
			}
			proposed := remaining * (raw[i] / activeSum)
			if proposed > cap+1e-12 {
				w[i] = cap
				locked[i] = true
				remaining -= cap
				hitCap = true
			}
		}
		if !hitCap {
			for i := 0; i < n; i++ {
				if !locked[i] && raw[i] > 0 {
					w[i] = remaining * (raw[i] / activeSum)
				}
			}
			break
		}
	}
	return w, locked
}

func lookupCorr(m map[string]map[string]float64, a, b string) (float64, bool) {
	if row, ok := m[a]; ok {
		if v, ok2 := row[b]; ok2 {
			return v, true
		}
	}
	if row, ok := m[b]; ok {
		if v, ok2 := row[a]; ok2 {
			return v, true
		}
	}
	return 0, false
}

func round4(v float64) float64 { return math.Round(v*1e4) / 1e4 }
func round6(v float64) float64 { return math.Round(v*1e6) / 1e6 }
