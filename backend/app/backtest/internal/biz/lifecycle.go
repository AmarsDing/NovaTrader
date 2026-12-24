package biz

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"server/pkg/backtest"
	"server/pkg/rules"
)

// LifecycleStage 定义策略 7 阶段生命周期状态机（综合升级总方案 §3.3）。
// 演进链路：S0_Incubate -> S1_OfflineGate -> S2_ShadowArchive -> S3_SimRace
// -> S4_LivePilot -> S5_FullProd -> S6_Degraded -> Retired。
type LifecycleStage string

const (
	StageS0Incubate      LifecycleStage = "S0_Incubate"
	StageS1OfflineGate   LifecycleStage = "S1_OfflineGate"
	StageS2ShadowArchive LifecycleStage = "S2_ShadowArchive"
	StageS3SimRace       LifecycleStage = "S3_SimRace"
	StageS4LivePilot     LifecycleStage = "S4_LivePilot"
	StageS5FullProd      LifecycleStage = "S5_FullProd"
	StageS6Degraded      LifecycleStage = "S6_Degraded"
	StageRetired         LifecycleStage = "Retired"
)

// AllLifecycleStages 按顺序返回全部 8 个状态节点（7 个活跃生命周期阶段 + Retired 终态）。
var AllLifecycleStages = []LifecycleStage{
	StageS0Incubate,
	StageS1OfflineGate,
	StageS2ShadowArchive,
	StageS3SimRace,
	StageS4LivePilot,
	StageS5FullProd,
	StageS6Degraded,
	StageRetired,
}

// StageMeta 描述每个阶段的资金上限、协同档位和含义。
type StageMeta struct {
	Stage          LifecycleStage `json:"stage"`
	Order          int            `json:"order"`
	Title          string         `json:"title"`
	AutomationTier string         `json:"automation_tier"` // L0 | L1 | L2 | L3 | OFF
	MaxWeightCap   float64        `json:"max_weight_cap"`
	Terminal       bool           `json:"terminal"`
}

// StageMetadata 返回各阶段的权威元数据。
func StageMetadata(s LifecycleStage) StageMeta {
	switch s {
	case StageS0Incubate:
		return StageMeta{Stage: s, Order: 0, Title: "孵化研发", AutomationTier: "L0", MaxWeightCap: 0}
	case StageS1OfflineGate:
		return StageMeta{Stage: s, Order: 1, Title: "离线统计闸门", AutomationTier: "L0", MaxWeightCap: 0}
	case StageS2ShadowArchive:
		return StageMeta{Stage: s, Order: 2, Title: "事前影子归档", AutomationTier: "L0", MaxWeightCap: 0}
	case StageS3SimRace:
		return StageMeta{Stage: s, Order: 3, Title: "模拟盘赛马", AutomationTier: "L1", MaxWeightCap: 0}
	case StageS4LivePilot:
		return StageMeta{Stage: s, Order: 4, Title: "微仓实盘试点", AutomationTier: "L2", MaxWeightCap: 0.10}
	case StageS5FullProd:
		return StageMeta{Stage: s, Order: 5, Title: "全额生产运行", AutomationTier: "L2", MaxWeightCap: 0.35}
	case StageS6Degraded:
		return StageMeta{Stage: s, Order: 6, Title: "衰退降权重训", AutomationTier: "L1", MaxWeightCap: 0.175}
	case StageRetired:
		return StageMeta{Stage: s, Order: 7, Title: "退役归档", AutomationTier: "OFF", MaxWeightCap: 0, Terminal: true}
	default:
		return StageMeta{Stage: s, Order: -1, Title: "未知阶段", AutomationTier: "OFF", MaxWeightCap: 0}
	}
}

// ParseLifecycleStage 校验并归一化阶段字符串。
func ParseLifecycleStage(raw string) (LifecycleStage, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return StageS0Incubate, nil
	}
	for _, st := range AllLifecycleStages {
		if strings.EqualFold(string(st), s) {
			return st, nil
		}
	}
	return "", fmt.Errorf("%w: unknown lifecycle stage %q", ErrBadRequest, raw)
}

// LifecyclePolicy 定义各阶段晋升/降级/退役的硬性阈值。
type LifecyclePolicy struct {
	// S1 -> S2 离线统计闸
	MaxPBO           float64 `json:"max_pbo"`            // 默认 < 0.30
	MinDSR           float64 `json:"min_dsr"`            // 默认 > 0.95
	MinOfflineRounds int     `json:"min_offline_rounds"` // 默认 >= 100

	// S2 -> S3 事前影子归档
	MinShadowDays    int `json:"min_shadow_days"`    // 默认 >= 5
	MinShadowSignals int `json:"min_shadow_signals"` // 默认 >= 10

	// S3 -> S4 模拟盘赛马准入实盘试点
	MinSimTradingDays int     `json:"min_sim_trading_days"` // 默认 >= 20
	MinSimSharpe      float64 `json:"min_sim_sharpe"`       // 默认 > 1.0

	// S4 -> S5 实盘试点晋升全额生产
	MinLivePilotDays     int     `json:"min_live_pilot_days"`      // 默认 >= 20
	MaxLiveSimDecayRatio float64 `json:"max_live_sim_decay_ratio"` // 默认 < 0.35
	DefaultMaxTCABps     float64 `json:"default_max_tca_bps"`      // 默认 <= 25.0 bps

	// S5 -> S6 衰退自动降权 + DDG-DA 重训触发
	MinRolling60dIC     float64 `json:"min_rolling_60d_ic"`     // 触发线: < 0.0
	DrawdownDegradeMult float64 `json:"drawdown_degrade_mult"`  // 触发线: > 1.2 * HistMaxDD
	MaxPSI              float64 `json:"max_psi"`                // 触发线: >= 0.25
	SingleTriggerCut    float64 `json:"single_trigger_cut"`     // 单项触发权重乘数（默认 0.50）
	MultiTriggerCut     float64 `json:"multi_trigger_cut"`      // 多项同时触发权重乘数（默认 0.25）
	SeverePSITreshold   float64 `json:"severe_psi_threshold"`   // 严重漂移 PSI（默认 0.40）

	// S6 -> Retired 淘汰门禁
	RetireAfterUnderperformDays int `json:"retire_after_underperform_days"` // 默认 >= 30 交易日

	// S6 -> S4 受控恢复门禁（DDG-DA 重训后重新回微仓试点验证）
	RecoveryMaxPSI float64 `json:"recovery_max_psi"` // 默认 < 0.20
	RecoveryMinIC  float64 `json:"recovery_min_ic"`  // 默认 > 0.02
}

// DefaultLifecyclePolicy 返回综合升级总方案与 V2-1D 规定的权威硬门禁。
func DefaultLifecyclePolicy() LifecyclePolicy {
	return LifecyclePolicy{
		MaxPBO:                      0.30,
		MinDSR:                      0.95,
		MinOfflineRounds:            100,
		MinShadowDays:               5,
		MinShadowSignals:            10,
		MinSimTradingDays:           20,
		MinSimSharpe:                1.0,
		MinLivePilotDays:            20,
		MaxLiveSimDecayRatio:        0.35,
		DefaultMaxTCABps:            25.0,
		MinRolling60dIC:             0.0,
		DrawdownDegradeMult:         1.2,
		MaxPSI:                      0.25,
		SingleTriggerCut:            0.50,
		MultiTriggerCut:             0.25,
		SeverePSITreshold:           0.40,
		RetireAfterUnderperformDays: 30,
		RecoveryMaxPSI:              0.20,
		RecoveryMinIC:               0.02,
	}
}

// Normalize 用默认硬门禁补齐零值字段，防止配置遗漏导致门禁松动。
func (p LifecyclePolicy) Normalize() LifecyclePolicy {
	d := DefaultLifecyclePolicy()
	if p.MaxPBO <= 0 || p.MaxPBO >= 1 {
		p.MaxPBO = d.MaxPBO
	}
	if p.MinDSR <= 0 || p.MinDSR >= 1 {
		p.MinDSR = d.MinDSR
	}
	if p.MinOfflineRounds <= 0 {
		p.MinOfflineRounds = d.MinOfflineRounds
	}
	if p.MinShadowDays <= 0 {
		p.MinShadowDays = d.MinShadowDays
	}
	if p.MinShadowSignals <= 0 {
		p.MinShadowSignals = d.MinShadowSignals
	}
	if p.MinSimTradingDays <= 0 {
		p.MinSimTradingDays = d.MinSimTradingDays
	}
	if p.MinSimSharpe <= 0 {
		p.MinSimSharpe = d.MinSimSharpe
	}
	if p.MinLivePilotDays <= 0 {
		p.MinLivePilotDays = d.MinLivePilotDays
	}
	if p.MaxLiveSimDecayRatio <= 0 || p.MaxLiveSimDecayRatio >= 1 {
		p.MaxLiveSimDecayRatio = d.MaxLiveSimDecayRatio
	}
	if p.DefaultMaxTCABps <= 0 {
		p.DefaultMaxTCABps = d.DefaultMaxTCABps
	}
	if p.DrawdownDegradeMult <= 1.0 {
		p.DrawdownDegradeMult = d.DrawdownDegradeMult
	}
	if p.MaxPSI <= 0 {
		p.MaxPSI = d.MaxPSI
	}
	if p.SingleTriggerCut <= 0 || p.SingleTriggerCut >= 1 {
		p.SingleTriggerCut = d.SingleTriggerCut
	}
	if p.MultiTriggerCut <= 0 || p.MultiTriggerCut >= 1 {
		p.MultiTriggerCut = d.MultiTriggerCut
	}
	if p.SeverePSITreshold <= p.MaxPSI {
		p.SeverePSITreshold = d.SeverePSITreshold
	}
	if p.RetireAfterUnderperformDays <= 0 {
		p.RetireAfterUnderperformDays = d.RetireAfterUnderperformDays
	}
	if p.RecoveryMaxPSI <= 0 || p.RecoveryMaxPSI >= p.MaxPSI {
		p.RecoveryMaxPSI = d.RecoveryMaxPSI
	}
	if p.RecoveryMinIC <= 0 {
		p.RecoveryMinIC = d.RecoveryMinIC
	}
	return p
}

// LifecycleEvidence 承载策略在当前阶段的全量客观观测证据。
// 所有数值与布尔指标一律使用指针（nil = 未取到/未核验），严守「没取到 ≠ 0」：
// 任何必填闸门字段为 nil 时，一律 Fail-Closed 阻断晋升。
type LifecycleEvidence struct {
	Strategy     string         `json:"strategy"`
	CurrentStage LifecycleStage `json:"current_stage"`
	AsOf         string         `json:"as_of,omitempty"`

	// S0 -> S1 孵化就绪证据
	SpecValid         *bool  `json:"spec_valid,omitempty"`
	DatasetManifestID string `json:"dataset_manifest_id,omitempty"`
	HasBacktest       *bool  `json:"has_backtest,omitempty"`

	// S1 -> S2 离线统计闸证据
	LookaheadPass *bool    `json:"lookahead_pass,omitempty"`
	PBO           *float64 `json:"pbo,omitempty"`
	DSR           *float64 `json:"dsr,omitempty"`
	Rounds        *int     `json:"rounds,omitempty"`
	OOSDecay      *bool    `json:"oos_decay,omitempty"`

	// S2 -> S3 事前影子归档证据
	ShadowArchiveDays *int  `json:"shadow_archive_days,omitempty"`
	ShadowSignals     *int  `json:"shadow_signals,omitempty"`
	ShadowCalibrated  *bool `json:"shadow_calibrated,omitempty"`

	// S3 -> S4 模拟盘赛马证据
	SimTradingDays       *int     `json:"sim_trading_days,omitempty"`
	SimSharpe            *float64 `json:"sim_sharpe,omitempty"`
	ReconcileErrors      *int     `json:"reconcile_errors,omitempty"`
	ComplianceViolations *int     `json:"compliance_violations,omitempty"`

	// S4 -> S5 微仓实盘试点证据
	LivePilotDays     *int     `json:"live_pilot_days,omitempty"`
	LiveSimDecayRatio *float64 `json:"live_sim_decay_ratio,omitempty"`
	LiveSharpe        *float64 `json:"live_sharpe,omitempty"`
	TCABps            *float64 `json:"tca_bps,omitempty"`
	TCABpsThreshold   *float64 `json:"tca_bps_threshold,omitempty"`

	// S5 -> S6 衰退监控 & S6 -> Retired / Recovery 证据
	Rolling60dIC             *float64 `json:"rolling_60d_ic,omitempty"`
	CurrentDrawdown          *float64 `json:"current_drawdown,omitempty"`
	HistMaxDD                *float64 `json:"hist_max_dd,omitempty"`
	PSI                      *float64 `json:"psi,omitempty"`
	CurrentWeight            *float64 `json:"current_weight,omitempty"`
	DegradedUnderperformDays *int     `json:"degraded_underperform_days,omitempty"`
	RetrainCompleted         *bool    `json:"retrain_completed,omitempty"`
}

// GateCheck 记录单条门禁的判定结果（pass | fail | missing）。
type GateCheck struct {
	Key       string   `json:"key"`
	Label     string   `json:"label"`
	Status    string   `json:"status"` // pass | fail | missing
	Observed  *float64 `json:"observed,omitempty"`
	ObservedS string   `json:"observed_text,omitempty"`
	Threshold string   `json:"threshold"`
	Passed    bool     `json:"passed"`
	Detail    string   `json:"detail"`
}

// DDGDARetrainTrigger 描述衰退态自动发出的 DDG-DA 概念漂移重训工单。
type DDGDARetrainTrigger struct {
	Triggered            bool     `json:"triggered"`
	Severity             string   `json:"severity"` // moderate | severe
	Reasons              []string `json:"reasons"`
	RecommendedHalfLifeD int      `json:"recommended_half_life_days"`
	PSI                  *float64 `json:"psi,omitempty"`
	Rolling60dIC         *float64 `json:"rolling_60d_ic,omitempty"`
	DrawdownRatio        *float64 `json:"drawdown_ratio,omitempty"`
}

// LifecycleDecision 是状态机确定性评估的完整裁决。
type LifecycleDecision struct {
	Strategy              string               `json:"strategy"`
	AsOf                  string               `json:"as_of"`
	CurrentStage          LifecycleStage       `json:"current_stage"`
	NextStage             LifecycleStage       `json:"next_stage"`
	Transition            string               `json:"transition"` // promote | demote | retire | recover | hold
	Changed               bool                 `json:"changed"`
	StageMeta             StageMeta            `json:"stage_meta"`
	Checks                []GateCheck          `json:"checks"`
	Blockers              []string             `json:"blockers,omitempty"`
	DegradeTriggers       []string             `json:"degrade_triggers,omitempty"`
	RecommendedWeightMult float64              `json:"recommended_weight_mult"`
	TargetWeightCap       float64              `json:"target_weight_cap"`
	RecommendedWeight     *float64             `json:"recommended_weight,omitempty"`
	RetrainTrigger        *DDGDARetrainTrigger `json:"retrain_trigger,omitempty"`
	Actions               []string             `json:"actions,omitempty"`
}

// LifecycleEvaluateRequest 用于 HTTP POST /v1/backtest/lifecycle。
type LifecycleEvaluateRequest struct {
	Evidence LifecycleEvidence `json:"evidence"`
	Policy   *LifecyclePolicy  `json:"policy,omitempty"`
}

// LifecycleOverviewResponse 用于 HTTP GET /v1/backtest/lifecycle。
type LifecycleOverviewResponse struct {
	AsOf       string              `json:"as_of"`
	Policy     LifecyclePolicy     `json:"policy"`
	Stages     []StageMeta         `json:"stages"`
	Strategies []LifecycleDecision `json:"strategies"`
}

// EffectiveLiveSimDecayRatio 计算或返回实盘/模拟盘衰减比：
// 优先采用显式传入的 LiveSimDecayRatio；缺失时若 SimSharpe > 0 且 LiveSharpe 存在，
// 按 (SimSharpe - LiveSharpe) / SimSharpe 推导（下限截断至 0，负衰减表示实盘更优）。
func EffectiveLiveSimDecayRatio(ev LifecycleEvidence) *float64 {
	if ev.LiveSimDecayRatio != nil && isFiniteFloat(*ev.LiveSimDecayRatio) {
		v := *ev.LiveSimDecayRatio
		return &v
	}
	if ev.SimSharpe != nil && ev.LiveSharpe != nil &&
		isFiniteFloat(*ev.SimSharpe) && isFiniteFloat(*ev.LiveSharpe) &&
		*ev.SimSharpe > 1e-9 {
		ratio := (*ev.SimSharpe - *ev.LiveSharpe) / *ev.SimSharpe
		if ratio < 0 {
			ratio = 0
		}
		return &ratio
	}
	return nil
}

// EvaluateLifecycle 按确定性 7 阶段生命周期状态机执行晋升/降级/退役裁决。
// 纯函数、无副作用、严格 Fail-Closed（缺失字段一律标 missing 并阻断晋升）。
func EvaluateLifecycle(ev LifecycleEvidence, policy LifecyclePolicy) (LifecycleDecision, error) {
	stage, err := ParseLifecycleStage(string(ev.CurrentStage))
	if err != nil {
		return LifecycleDecision{}, err
	}
	policy = policy.Normalize()
	asOf := strings.TrimSpace(ev.AsOf)
	if asOf == "" {
		asOf = time.Now().UTC().Format(time.RFC3339)
	}

	dec := LifecycleDecision{
		Strategy:              strings.TrimSpace(ev.Strategy),
		AsOf:                  asOf,
		CurrentStage:          stage,
		NextStage:             stage,
		Transition:            "hold",
		RecommendedWeightMult: 1.0,
		TargetWeightCap:       StageMetadata(stage).MaxWeightCap,
		Checks:                []GateCheck{},
	}

	switch stage {
	case StageS0Incubate:
		checks := []GateCheck{
			checkBoolGate("spec_valid", "策略声明与参数合法", ev.SpecValid, true, "true"),
			checkNonEmptyStringGate("dataset_manifest_id", "冻结 PIT 数据集清单", ev.DatasetManifestID, "non-empty manifest_id"),
			checkBoolGate("has_backtest", "完成基准离线回测", ev.HasBacktest, true, "true"),
		}
		applyPromotionResult(&dec, StageS1OfflineGate, checks, []string{"promote_to_s1_offline_gate"})

	case StageS1OfflineGate:
		// 硬门禁：Lookahead==PASS && PBO<0.30 && DSR>0.95 && Rounds>=100
		checks := []GateCheck{
			checkBoolGate("lookahead", "未来函数截断自检", ev.LookaheadPass, true, "PASS"),
			checkMaxFloatGate("pbo", "CSCV 过拟合概率 (PBO)", ev.PBO, policy.MaxPBO, false, fmt.Sprintf("< %.2f", policy.MaxPBO)),
			checkMinFloatGate("dsr", "缩减夏普比率 (DSR)", ev.DSR, policy.MinDSR, false, fmt.Sprintf("> %.2f", policy.MinDSR)),
			checkMinIntGate("rounds", "有效闭环回合数", ev.Rounds, policy.MinOfflineRounds, fmt.Sprintf(">= %d", policy.MinOfflineRounds)),
		}
		if ev.OOSDecay != nil {
			checks = append(checks, checkBoolGate("oos_decay", "样本外无显著衰减", ev.OOSDecay, false, "false"))
		}
		applyPromotionResult(&dec, StageS2ShadowArchive, checks, []string{"promote_to_s2_shadow_archive", "start_shadow_signal_archiving"})

	case StageS2ShadowArchive:
		checks := []GateCheck{
			checkMinIntGate("shadow_archive_days", "事前影子归档交易日", ev.ShadowArchiveDays, policy.MinShadowDays, fmt.Sprintf(">= %d", policy.MinShadowDays)),
			checkMinIntGate("shadow_signals", "影子信号样本量", ev.ShadowSignals, policy.MinShadowSignals, fmt.Sprintf(">= %d", policy.MinShadowSignals)),
			checkBoolGate("shadow_calibrated", "影子与回测口径一致校准", ev.ShadowCalibrated, true, "true"),
		}
		checks = append(checks, carriedOfflineChecks(ev, policy, false)...)
		applyPromotionResult(&dec, StageS3SimRace, checks, []string{"promote_to_s3_sim_race", "enroll_live_arena_sim"})

	case StageS3SimRace:
		// 硬门禁：SimTradingDays>=20 && Sharpe>1.0 && ReconcileErrors==0 && ComplianceViolations==0
		checks := []GateCheck{
			checkMinIntGate("sim_trading_days", "连续真实模拟盘交易日", ev.SimTradingDays, policy.MinSimTradingDays, fmt.Sprintf(">= %d", policy.MinSimTradingDays)),
			checkMinFloatGate("sim_sharpe", "模拟盘年化夏普比率", ev.SimSharpe, policy.MinSimSharpe, false, fmt.Sprintf("> %.2f", policy.MinSimSharpe)),
			checkZeroIntGate("reconcile_errors", "三方对账差错数", ev.ReconcileErrors, "== 0"),
			checkZeroIntGate("compliance_violations", "2025 合规违规次数", ev.ComplianceViolations, "== 0"),
		}
		checks = append(checks, carriedOfflineChecks(ev, policy, true)...)
		applyPromotionResult(&dec, StageS4LivePilot, checks, []string{"promote_to_s4_live_pilot", "allocate_pilot_capital_cap"})

	case StageS4LivePilot:
		// 首先检查是否命中严重衰退或合规/对账红线，若命中立即降入 S6_Degraded
		degradeChecks, triggers, ddRatio := evaluateDegradeTriggers(ev, policy)
		if len(triggers) > 0 {
			applyDegradation(&dec, ev, policy, degradeChecks, triggers, ddRatio)
			break
		}
		// 硬门禁：LivePilotDays>=20 && LiveSimDecayRatio<0.35 && TCABps<=Threshold
		tcaThreshold := policy.DefaultMaxTCABps
		if ev.TCABpsThreshold != nil && isFiniteFloat(*ev.TCABpsThreshold) && *ev.TCABpsThreshold > 0 {
			tcaThreshold = *ev.TCABpsThreshold
		}
		decayRatio := EffectiveLiveSimDecayRatio(ev)
		checks := []GateCheck{
			checkMinIntGate("live_pilot_days", "实盘微仓试点交易日", ev.LivePilotDays, policy.MinLivePilotDays, fmt.Sprintf(">= %d", policy.MinLivePilotDays)),
			checkMaxFloatGate("live_sim_decay_ratio", "实盘/模拟盘收益衰减比", decayRatio, policy.MaxLiveSimDecayRatio, false, fmt.Sprintf("< %.2f", policy.MaxLiveSimDecayRatio)),
			checkMaxFloatGate("tca_bps", "实盘实现缺口 (TCA IS bps)", ev.TCABps, tcaThreshold, true, fmt.Sprintf("<= %.1f bps", tcaThreshold)),
		}
		// 放开全额资金前，对账与合规必须有读数：缺失不等于零差错。
		checks = append(checks,
			checkZeroIntGate("reconcile_errors", "实盘试点对账差错数", ev.ReconcileErrors, "== 0"),
			checkZeroIntGate("compliance_violations", "实盘试点合规违规次数", ev.ComplianceViolations, "== 0"))
		checks = append(checks, carriedOfflineChecks(ev, policy, true)...)
		applyPromotionResult(&dec, StageS5FullProd, checks, []string{"promote_to_s5_full_prod", "unlock_full_risk_parity_budget"})

	case StageS5FullProd:
		// 衰退监控：Rolling60dIC<0 || Drawdown>1.2*HistMaxDD || PSI>=0.25
		degradeChecks, triggers, ddRatio := evaluateDegradeTriggers(ev, policy)
		if len(triggers) > 0 {
			applyDegradation(&dec, ev, policy, degradeChecks, triggers, ddRatio)
		} else {
			dec.Checks = degradeChecks
			dec.Transition = "hold"
			dec.Actions = []string{"maintain_full_prod_monitoring"}
			missing := 0
			for _, c := range degradeChecks {
				if c.Status == "missing" {
					missing++
					dec.Blockers = append(dec.Blockers, c.Detail)
				}
			}
			if missing > 0 {
				dec.Actions = append(dec.Actions, "restore_missing_monitoring")
			}
			if missing == len(degradeChecks) {
				// 三项衰退监控全盲时无法证明策略仍有效，不按全额生产给仓位；
				// 但也没有衰退证据，故只压上限、不降级。
				dec.TargetWeightCap = StageMetadata(StageS4LivePilot).MaxWeightCap
				dec.Actions = append(dec.Actions, "cap_weight_until_monitoring_restored")
			}
		}

	case StageS6Degraded:
		// 1. 优先检查 30 日持续跑输淘汰门禁 -> Retired
		if ev.DegradedUnderperformDays != nil && *ev.DegradedUnderperformDays >= policy.RetireAfterUnderperformDays {
			dVal := float64(*ev.DegradedUnderperformDays)
			dec.Checks = []GateCheck{
				{
					Key:       "degraded_underperform_days",
					Label:     "衰退态持续跑输交易日",
					Status:    Fail,
					Observed:  &dVal,
					ObservedS: fmt.Sprintf("%d 天", *ev.DegradedUnderperformDays),
					Threshold: fmt.Sprintf("< %d 天", policy.RetireAfterUnderperformDays),
					Passed:    false,
					Detail:    fmt.Sprintf("已持续跑输 %d 个交易日，达到 %d 日自动淘汰红线", *ev.DegradedUnderperformDays, policy.RetireAfterUnderperformDays),
				},
			}
			dec.NextStage = StageRetired
			dec.Transition = "retire"
			dec.Changed = true
			dec.RecommendedWeightMult = 0.0
			dec.TargetWeightCap = 0.0
			dec.Blockers = []string{fmt.Sprintf("衰退态持续跑输 %d 天 >= %d 天，强制退役", *ev.DegradedUnderperformDays, policy.RetireAfterUnderperformDays)}
			dec.Actions = []string{"retire_strategy", "zero_target_weight", "wind_down_positions", "archive_postmortem"}
			break
		}

		// 2. 检查是否满足 DDG-DA 重训后的受控恢复门禁 -> S4_LivePilot
		degradeChecks, triggers, ddRatio := evaluateDegradeTriggers(ev, policy)
		if ev.RetrainCompleted != nil && *ev.RetrainCompleted && len(triggers) == 0 {
			recChecks := []GateCheck{
				checkBoolGate("retrain_completed", "DDG-DA 重训已完成并过离线验证", ev.RetrainCompleted, true, "true"),
				checkMaxFloatGate("recovery_psi", "重训后特征漂移 PSI", ev.PSI, policy.RecoveryMaxPSI, false, fmt.Sprintf("< %.2f", policy.RecoveryMaxPSI)),
				checkMinFloatGate("recovery_ic", "重训后滚动 RankIC", ev.Rolling60dIC, policy.RecoveryMinIC, false, fmt.Sprintf("> %.3f", policy.RecoveryMinIC)),
			}
			if ev.CurrentDrawdown != nil && ev.HistMaxDD != nil && *ev.HistMaxDD > 0 {
				recChecks = append(recChecks, checkMaxFloatGate("recovery_dd", "当前回撤回归历史最大值内", ev.CurrentDrawdown, *ev.HistMaxDD, true, fmt.Sprintf("<= %.1f%%", *ev.HistMaxDD*100)))
			}
			allPassed := true
			var blockers []string
			for _, c := range recChecks {
				if !c.Passed {
					allPassed = false
					blockers = append(blockers, c.Detail)
				}
			}
			dec.Checks = recChecks
			if allPassed {
				dec.NextStage = StageS4LivePilot
				dec.Transition = "recover"
				dec.Changed = true
				dec.RecommendedWeightMult = 0.50
				dec.TargetWeightCap = StageMetadata(StageS4LivePilot).MaxWeightCap
				dec.Actions = []string{"recover_to_s4_live_pilot", "reverify_20d_live_pilot"}
				break
			}
			dec.Blockers = blockers
		}

		// 3. 否则保持 S6_Degraded，继续维持降权并保留 DDG-DA 重训触发器
		if len(dec.Checks) == 0 {
			dec.Checks = degradeChecks
		}
		if ev.DegradedUnderperformDays != nil {
			dVal := float64(*ev.DegradedUnderperformDays)
			dec.Checks = append(dec.Checks, GateCheck{
				Key:       "degraded_underperform_days",
				Label:     "衰退态持续跑输交易日",
				Status:    Pass,
				Observed:  &dVal,
				ObservedS: fmt.Sprintf("%d/%d 天", *ev.DegradedUnderperformDays, policy.RetireAfterUnderperformDays),
				Threshold: fmt.Sprintf("< %d 天", policy.RetireAfterUnderperformDays),
				Passed:    true,
				Detail:    fmt.Sprintf("距自动淘汰剩余 %d 个观察交易日", policy.RetireAfterUnderperformDays-*ev.DegradedUnderperformDays),
			})
		}
		mult := policy.SingleTriggerCut
		if len(triggers) >= 2 {
			mult = policy.MultiTriggerCut
		}
		dec.Transition = "hold"
		dec.DegradeTriggers = triggers
		dec.RecommendedWeightMult = mult
		dec.TargetWeightCap = StageMetadata(StageS6Degraded).MaxWeightCap
		if len(triggers) > 0 || ev.RetrainCompleted == nil || !*ev.RetrainCompleted {
			sev := "moderate"
			hl := 45
			if len(triggers) >= 2 || (ev.PSI != nil && *ev.PSI >= policy.SeverePSITreshold) {
				sev = "severe"
				hl = 30
			}
			reasons := triggers
			if len(reasons) == 0 {
				reasons = []string{"awaiting_ddg_da_retrain_validation"}
			}
			dec.RetrainTrigger = &DDGDARetrainTrigger{
				Triggered:            true,
				Severity:             sev,
				Reasons:              reasons,
				RecommendedHalfLifeD: hl,
				PSI:                  ev.PSI,
				Rolling60dIC:         ev.Rolling60dIC,
				DrawdownRatio:        ddRatio,
			}
		}
		dec.Actions = []string{"maintain_degraded_weight_cut", "monitor_ddg_da_retrain"}

	case StageRetired:
		dec.Transition = "hold"
		dec.RecommendedWeightMult = 0.0
		dec.TargetWeightCap = 0.0
		dec.Blockers = []string{"策略已处于 Retired 终态，禁止直接复活；需基于新研究版本从 S0_Incubate 重新准入"}
		dec.Actions = []string{"archived_read_only"}
	}

	dec.StageMeta = StageMetadata(dec.NextStage)
	if ev.CurrentWeight != nil && isFiniteFloat(*ev.CurrentWeight) && *ev.CurrentWeight >= 0 {
		w := math.Min(*ev.CurrentWeight*dec.RecommendedWeightMult, dec.TargetWeightCap)
		if w < 0 {
			w = 0
		}
		w = math.Round(w*1e6) / 1e6
		dec.RecommendedWeight = &w
	}
	return dec, nil
}

// carriedOfflineChecks 在离线闸之后的每次晋升重查过拟合证据：阶段由模拟/实盘天数推定，
// 不重查时 PBO=0.9 的策略只要跑满天数就能进实盘。已知不达标一律拦；realMoney=true
// （进入实盘试点或放开全额）时 PBO/DSR 没有读数也拦——没取到 ≠ 通过。
func carriedOfflineChecks(ev LifecycleEvidence, policy LifecyclePolicy, realMoney bool) []GateCheck {
	var out []GateCheck
	if ev.LookaheadPass != nil {
		out = append(out, checkBoolGate("lookahead", "未来函数截断自检", ev.LookaheadPass, true, "PASS"))
	}
	if ev.PBO != nil || realMoney {
		out = append(out, checkMaxFloatGate("pbo", "CSCV 过拟合概率 (PBO)", ev.PBO, policy.MaxPBO, false, fmt.Sprintf("< %.2f", policy.MaxPBO)))
	}
	if ev.DSR != nil || realMoney {
		out = append(out, checkMinFloatGate("dsr", "缩减夏普比率 (DSR)", ev.DSR, policy.MinDSR, false, fmt.Sprintf("> %.2f", policy.MinDSR)))
	}
	return out
}

func applyPromotionResult(dec *LifecycleDecision, next LifecycleStage, checks []GateCheck, actions []string) {
	dec.Checks = checks
	allPass := true
	var blockers []string
	for _, c := range checks {
		if !c.Passed {
			allPass = false
			blockers = append(blockers, c.Detail)
		}
	}
	if allPass {
		dec.NextStage = next
		dec.Transition = "promote"
		dec.Changed = true
		dec.TargetWeightCap = StageMetadata(next).MaxWeightCap
		dec.Actions = actions
	} else {
		dec.Transition = "hold"
		dec.Blockers = blockers
		dec.Actions = []string{"hold_current_stage_resolve_blockers"}
	}
}

func evaluateDegradeTriggers(ev LifecycleEvidence, policy LifecyclePolicy) ([]GateCheck, []string, *float64) {
	var checks []GateCheck
	var triggers []string
	var ddRatio *float64

	// 1. Rolling60dIC < 0
	if ev.Rolling60dIC == nil || !isFiniteFloat(*ev.Rolling60dIC) {
		checks = append(checks, GateCheck{
			Key:       "rolling_60d_ic",
			Label:     "60 日滚动 RankIC",
			Status:    "missing",
			Threshold: fmt.Sprintf(">= %.2f", policy.MinRolling60dIC),
			Passed:    false, // 缺失既不是正常也不是衰退：不触发降级，但不得显示为通过
			Detail:    "60 日滚动 RankIC 缺失（未取到，请补充因子追踪）",
		})
	} else {
		v := *ev.Rolling60dIC
		triggered := v < policy.MinRolling60dIC
		st := Pass
		detail := fmt.Sprintf("60 日滚动 RankIC = %.4f（正常）", v)
		if triggered {
			st = Fail
			detail = fmt.Sprintf("60 日滚动 RankIC = %.4f < %.2f（信号失效）", v, policy.MinRolling60dIC)
			triggers = append(triggers, fmt.Sprintf("rolling_60d_ic_negative(%.4f)", v))
		}
		checks = append(checks, GateCheck{
			Key:       "rolling_60d_ic",
			Label:     "60 日滚动 RankIC",
			Status:    st,
			Observed:  &v,
			ObservedS: fmt.Sprintf("%.4f", v),
			Threshold: fmt.Sprintf(">= %.2f", policy.MinRolling60dIC),
			Passed:    !triggered,
			Detail:    detail,
		})
	}

	// 2. Drawdown > 1.2 * HistMaxDD
	if ev.CurrentDrawdown == nil || ev.HistMaxDD == nil || !isFiniteFloat(*ev.CurrentDrawdown) || !isFiniteFloat(*ev.HistMaxDD) || *ev.HistMaxDD <= 0 {
		checks = append(checks, GateCheck{
			Key:       "drawdown_vs_hist_max_dd",
			Label:     "当前回撤 / 历史最大回撤",
			Status:    "missing",
			Threshold: fmt.Sprintf("<= %.2fx HistMaxDD", policy.DrawdownDegradeMult),
			Passed:    false,
			Detail:    "当前回撤或历史最大回撤缺失（未取到）",
		})
	} else {
		dd := *ev.CurrentDrawdown
		hist := *ev.HistMaxDD
		ratio := dd / hist
		ddRatio = &ratio
		limit := policy.DrawdownDegradeMult * hist
		triggered := dd > limit
		st := Pass
		detail := fmt.Sprintf("当前回撤 %.2f%% <= %.2fx 历史最大回撤(%.2f%%)", dd*100, policy.DrawdownDegradeMult, limit*100)
		if triggered {
			st = Fail
			detail = fmt.Sprintf("当前回撤 %.2f%% > %.2fx 历史最大回撤(%.2f%%)", dd*100, policy.DrawdownDegradeMult, limit*100)
			triggers = append(triggers, fmt.Sprintf("drawdown_breach(%.2fx_hist_mdd)", ratio))
		}
		checks = append(checks, GateCheck{
			Key:       "drawdown_vs_hist_max_dd",
			Label:     "当前回撤 / 历史最大回撤",
			Status:    st,
			Observed:  &ratio,
			ObservedS: fmt.Sprintf("%.2fx (%.1f%%/%.1f%%)", ratio, dd*100, hist*100),
			Threshold: fmt.Sprintf("<= %.2fx", policy.DrawdownDegradeMult),
			Passed:    !triggered,
			Detail:    detail,
		})
	}

	// 3. PSI >= 0.25
	if ev.PSI == nil || !isFiniteFloat(*ev.PSI) {
		checks = append(checks, GateCheck{
			Key:       "feature_psi",
			Label:     "特征分布漂移指数 (PSI)",
			Status:    "missing",
			Threshold: fmt.Sprintf("< %.2f", policy.MaxPSI),
			Passed:    false,
			Detail:    "特征 PSI 缺失（未取到）",
		})
	} else {
		v := *ev.PSI
		triggered := v >= policy.MaxPSI
		st := Pass
		detail := fmt.Sprintf("特征 PSI = %.3f < %.2f（分布稳定）", v, policy.MaxPSI)
		if triggered {
			st = Fail
			detail = fmt.Sprintf("特征 PSI = %.3f >= %.2f（检测到概念漂移）", v, policy.MaxPSI)
			triggers = append(triggers, fmt.Sprintf("concept_drift_psi(%.3f)", v))
		}
		checks = append(checks, GateCheck{
			Key:       "feature_psi",
			Label:     "特征分布漂移指数 (PSI)",
			Status:    st,
			Observed:  &v,
			ObservedS: fmt.Sprintf("%.3f", v),
			Threshold: fmt.Sprintf("< %.2f", policy.MaxPSI),
			Passed:    !triggered,
			Detail:    detail,
		})
	}

	return checks, triggers, ddRatio
}

func applyDegradation(dec *LifecycleDecision, ev LifecycleEvidence, policy LifecyclePolicy, checks []GateCheck, triggers []string, ddRatio *float64) {
	dec.Checks = checks
	dec.NextStage = StageS6Degraded
	dec.Transition = "demote"
	dec.Changed = true
	dec.DegradeTriggers = triggers
	dec.Blockers = append([]string{}, triggers...)

	mult := policy.SingleTriggerCut
	severity := "moderate"
	halfLife := 45
	if len(triggers) >= 2 || (ev.PSI != nil && *ev.PSI >= policy.SeverePSITreshold) {
		mult = policy.MultiTriggerCut
		severity = "severe"
		halfLife = 30
	}
	dec.RecommendedWeightMult = mult
	dec.TargetWeightCap = StageMetadata(StageS6Degraded).MaxWeightCap
	dec.RetrainTrigger = &DDGDARetrainTrigger{
		Triggered:            true,
		Severity:             severity,
		Reasons:              triggers,
		RecommendedHalfLifeD: halfLife,
		PSI:                  ev.PSI,
		Rolling60dIC:         ev.Rolling60dIC,
		DrawdownRatio:        ddRatio,
	}
	dec.Actions = []string{
		fmt.Sprintf("auto_weight_cut_to_%.0fpct", mult*100),
		"trigger_ddg_da_retrain",
		"start_30d_underperformance_watch",
	}
}

func checkBoolGate(key, label string, val *bool, want bool, threshold string) GateCheck {
	if val == nil {
		return GateCheck{
			Key: key, Label: label, Status: "missing", Threshold: threshold, Passed: false,
			Detail: fmt.Sprintf("%s 缺失（没取到≠通过）", label),
		}
	}
	obs := 0.0
	obsText := "FAIL"
	if *val {
		obs = 1.0
		obsText = "PASS"
	}
	if *val == want {
		return GateCheck{
			Key: key, Label: label, Status: Pass, Observed: &obs, ObservedS: obsText, Threshold: threshold, Passed: true,
			Detail: fmt.Sprintf("%s = %s（达标）", label, obsText),
		}
	}
	return GateCheck{
		Key: key, Label: label, Status: Fail, Observed: &obs, ObservedS: obsText, Threshold: threshold, Passed: false,
		Detail: fmt.Sprintf("%s = %s（要求 %s）", label, obsText, threshold),
	}
}

func checkNonEmptyStringGate(key, label, val, threshold string) GateCheck {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return GateCheck{
			Key: key, Label: label, Status: "missing", Threshold: threshold, Passed: false,
			Detail: fmt.Sprintf("%s 缺失", label),
		}
	}
	return GateCheck{
		Key: key, Label: label, Status: Pass, ObservedS: trimmed, Threshold: threshold, Passed: true,
		Detail: fmt.Sprintf("%s 已冻结 (%s)", label, trimmed),
	}
}

func checkMinFloatGate(key, label string, val *float64, min float64, inclusive bool, threshold string) GateCheck {
	if val == nil || !isFiniteFloat(*val) {
		return GateCheck{
			Key: key, Label: label, Status: "missing", Threshold: threshold, Passed: false,
			Detail: fmt.Sprintf("%s 缺失（没取到≠0）", label),
		}
	}
	v := *val
	ok := v > min
	if inclusive {
		ok = v >= min
	}
	st := Fail
	if ok {
		st = Pass
	}
	return GateCheck{
		Key: key, Label: label, Status: st, Observed: &v, ObservedS: fmt.Sprintf("%.4f", v), Threshold: threshold, Passed: ok,
		Detail: fmt.Sprintf("%s = %.4f（要求 %s）", label, v, threshold),
	}
}

func checkMaxFloatGate(key, label string, val *float64, max float64, inclusive bool, threshold string) GateCheck {
	if val == nil || !isFiniteFloat(*val) {
		return GateCheck{
			Key: key, Label: label, Status: "missing", Threshold: threshold, Passed: false,
			Detail: fmt.Sprintf("%s 缺失（没取到≠0）", label),
		}
	}
	v := *val
	ok := v < max
	if inclusive {
		ok = v <= max
	}
	st := Fail
	if ok {
		st = Pass
	}
	return GateCheck{
		Key: key, Label: label, Status: st, Observed: &v, ObservedS: fmt.Sprintf("%.4f", v), Threshold: threshold, Passed: ok,
		Detail: fmt.Sprintf("%s = %.4f（要求 %s）", label, v, threshold),
	}
}

func checkMinIntGate(key, label string, val *int, min int, threshold string) GateCheck {
	if val == nil {
		return GateCheck{
			Key: key, Label: label, Status: "missing", Threshold: threshold, Passed: false,
			Detail: fmt.Sprintf("%s 缺失（没取到≠0）", label),
		}
	}
	v := float64(*val)
	ok := *val >= min
	st := Fail
	if ok {
		st = Pass
	}
	return GateCheck{
		Key: key, Label: label, Status: st, Observed: &v, ObservedS: fmt.Sprintf("%d", *val), Threshold: threshold, Passed: ok,
		Detail: fmt.Sprintf("%s = %d（要求 %s）", label, *val, threshold),
	}
}

func checkZeroIntGate(key, label string, val *int, threshold string) GateCheck {
	if val == nil {
		return GateCheck{
			Key: key, Label: label, Status: "missing", Threshold: threshold, Passed: false,
			Detail: fmt.Sprintf("%s 未核验（没取到≠0）", label),
		}
	}
	v := float64(*val)
	ok := *val == 0
	st := Fail
	if ok {
		st = Pass
	}
	return GateCheck{
		Key: key, Label: label, Status: st, Observed: &v, ObservedS: fmt.Sprintf("%d", *val), Threshold: threshold, Passed: ok,
		Detail: fmt.Sprintf("%s = %d（要求 %s）", label, *val, threshold),
	}
}

func isFiniteFloat(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// EvaluateLifecycleRequest 供 HTTP POST /v1/backtest/lifecycle 调用。
func (uc *Usecase) EvaluateLifecycleRequest(_ context.Context, req LifecycleEvaluateRequest) (*LifecycleDecision, error) {
	policy := DefaultLifecyclePolicy()
	if req.Policy != nil {
		policy = *req.Policy
	}
	if strings.TrimSpace(req.Evidence.AsOf) == "" {
		req.Evidence.AsOf = uc.now().UTC().Format(time.RFC3339)
	}
	dec, err := EvaluateLifecycle(req.Evidence, policy)
	if err != nil {
		return nil, err
	}
	return &dec, nil
}

// StrategyScopedRepo 是可选的按策略隔离净值端口。
// 实现后，LifecycleOverview 与 ArenaLeaderboard 按策略名隔离查询 paper/live 净值曲线，
// 防止多策略共享同一条全局账户曲线；老 mock 未实现时退回按策略信号推导，不跨策略串用。
type StrategyScopedRepo interface {
	StrategyEquity(ctx context.Context, strategy, book string, from, to time.Time) ([]backtest.EquityPoint, error)
}

// StrategyTelemetry 承载单策略隔离采集的运行时治理指标。
// 所有字段均使用指针（nil = 未取到），严守「没取到 ≠ 0」数据纪律。
type StrategyTelemetry struct {
	TCABps               *float64
	Rolling60dIC         *float64
	PSI                  *float64
	ShadowArchiveDays    *int
	ShadowSignals        *int
	ShadowCalibrated     *bool
	ReconcileErrors      *int
	ComplianceViolations *int
}

// StrategyTelemetryRepo 是可选的单策略治理指标采集端口（对账/合规/PSI/IC/Shadow/TCA）。
type StrategyTelemetryRepo interface {
	StrategyTelemetry(ctx context.Context, strategy string) (*StrategyTelemetry, error)
}

// buildStrategySignalEquity 从单策略自身的已平仓信号（含 PnlPct）按日复利合成独立净值曲线，
// 确保在没有分策略账户快照时各策略仍保持独立曲线与天数，不共享全局账户快照。
func buildStrategySignalEquity(sigs []ArenaSignalRecord) []backtest.EquityPoint {
	byDay := map[string][]float64{}
	dayTime := map[string]time.Time{}
	for _, sg := range sigs {
		if sg.PnlPct == nil || !isFiniteFloat(*sg.PnlPct) {
			continue
		}
		k := sg.Time.Format("2006-01-02")
		// trade_signal.pnl_pct 是百分数（3.2 = +3.2%），复利前必须换成小数；
		// 直接用会把 +3.2% 的单日当成 +320%，把 -1.2% 当成归零。
		byDay[k] = append(byDay[k], *sg.PnlPct/100)
		if _, ok := dayTime[k]; !ok {
			dayTime[k] = backtest.Day(sg.Time)
		}
	}
	if len(byDay) == 0 {
		return nil
	}
	days := make([]string, 0, len(byDay))
	for d := range byDay {
		days = append(days, d)
	}
	sort.Strings(days)
	eq := 100_000.0
	out := make([]backtest.EquityPoint, 0, len(days))
	for _, d := range days {
		vals := byDay[d]
		sum := 0.0
		for _, v := range vals {
			sum += v
		}
		avg := sum / float64(len(vals))
		if 1.0+avg <= 0 {
			eq = 0
		} else {
			eq *= (1.0 + avg)
		}
		rounded := math.Round(eq*100.0) / 100.0
		out = append(out, backtest.EquityPoint{
			Day:    dayTime[d],
			Equity: rounded,
			Cash:   rounded,
		})
	}
	return out
}

// LifecycleOverview 聚合当前注册策略（或指定策略）在 7 阶段生命周期中的实时评估状态。
// 按策略名隔离模拟盘/实盘净值与治理遥测，严禁多策略共用同一条全局净值曲线。
func (uc *Usecase) LifecycleOverview(ctx context.Context, strategyFilter string) (*LifecycleOverviewResponse, error) {
	strategyFilter = strings.TrimSpace(strategyFilter)
	policy := DefaultLifecyclePolicy()
	if uc.cfg.PaperDays > 0 {
		policy.MinSimTradingDays = uc.cfg.PaperDays
	}

	var specs []rules.Spec
	if strategyFilter != "" {
		sp, ok := rules.Find(strategyFilter)
		if !ok {
			return nil, fmt.Errorf("%w: strategy %q not found", ErrNotFound, strategyFilter)
		}
		specs = []rules.Spec{sp}
	} else {
		for _, sp := range rules.List() {
			if len(sp.Name) > 2 && sp.Name[:2] == "t_" {
				continue
			}
			specs = append(specs, sp)
		}
	}

	stagesMeta := make([]StageMeta, 0, len(AllLifecycleStages))
	for _, st := range AllLifecycleStages {
		stagesMeta = append(stagesMeta, StageMetadata(st))
	}

	decisions := make([]LifecycleDecision, 0, len(specs))
	for _, sp := range specs {
		ev, err := uc.buildStrategyEvidence(ctx, sp.Name)
		if err != nil {
			return nil, err
		}
		dec, err := EvaluateLifecycle(ev, policy)
		if err != nil {
			return nil, err
		}
		decisions = append(decisions, dec)
	}

	return &LifecycleOverviewResponse{
		AsOf:       uc.now().UTC().Format(time.RFC3339),
		Policy:     policy,
		Stages:     stagesMeta,
		Strategies: decisions,
	}, nil
}

func (uc *Usecase) buildStrategyEvidence(ctx context.Context, strategy string) (LifecycleEvidence, error) {
	specValid := true
	ev := LifecycleEvidence{
		Strategy:     strategy,
		CurrentStage: StageS0Incubate,
		AsOf:         uc.now().UTC().Format(time.RFC3339),
		SpecValid:    &specValid,
	}

	var single, opt *Task
	if uc.repo != nil {
		var err error
		single, err = uc.repo.LatestSucceeded(ctx, strategy, KindSingle)
		if err != nil {
			return ev, err
		}
		opt, err = uc.repo.LatestSucceeded(ctx, strategy, KindOptimize, KindWalkForward, KindEvolve)
		if err != nil {
			return ev, err
		}
	}

	hasBT := single != nil && single.Summary != nil
	ev.HasBacktest = &hasBT
	if single != nil {
		ev.DatasetManifestID = strings.TrimSpace(single.Spec.ManifestID)
		if single.Summary != nil {
			rounds := single.Summary.Rounds
			ev.Rounds = &rounds
			ev.LookaheadPass = single.Summary.LookaheadPass
			histDD := single.Summary.MaxDrawdown
			if histDD > 0 {
				ev.HistMaxDD = &histDD
			}
		}
		if raw, rerr := uc.repo.Report(ctx, single.ID); rerr == nil && len(raw) > 0 {
			var rep backtest.Report
			if json.Unmarshal(raw, &rep) == nil {
				if rep.Metrics.DSR != nil {
					v := *rep.Metrics.DSR
					ev.DSR = &v
				} else if rep.DSR != nil && rep.DSR.DSR != nil {
					v := *rep.DSR.DSR
					ev.DSR = &v
				}
				if rep.Lookahead != nil {
					lp := rep.Lookahead.Pass
					ev.LookaheadPass = &lp
				}
				// rep.TCA 是回测撮合自己产生的缺口，不能充当 S4「实盘实现缺口」的证据；
				// ev.TCABps 只来自 StrategyTelemetry 的实盘成交。
				// 同理，回测全程平均 RankIC 不是「60 日滚动」读数：用它会让已经失效的策略一直显示正常。
			}
		}
	}

	if opt != nil {
		if opt.Summary != nil {
			decay := opt.Summary.OOSDecay
			ev.OOSDecay = &decay
		}
		if raw, rerr := uc.repo.Report(ctx, opt.ID); rerr == nil && len(raw) > 0 {
			var rep backtest.Report
			if json.Unmarshal(raw, &rep) == nil {
				if pbo := extractReportPBO(&rep); pbo != nil {
					ev.PBO = pbo
				}
			}
		}
	}

	// 按策略隔离查询模拟盘/实盘净值曲线：优先走 StrategyScopedRepo，其次由该策略自身信号合成；
	// 严禁将全局 paper/live 净值广播给所有策略。
	var paperEq, liveEq []backtest.EquityPoint
	if uc.repo != nil {
		if scopedRepo, ok := uc.repo.(StrategyScopedRepo); ok {
			var err error
			paperEq, err = scopedRepo.StrategyEquity(ctx, strategy, "paper", time.Time{}, uc.now())
			if err != nil {
				return ev, err
			}
			liveEq, err = scopedRepo.StrategyEquity(ctx, strategy, "live", time.Time{}, uc.now())
			if err != nil {
				return ev, err
			}
		}
		if arenaRepo, ok := uc.repo.(ArenaRepo); ok {
			if sigs, serr := arenaRepo.StrategySignals(ctx, strategy, 200); serr == nil && len(sigs) > 0 {
				if len(paperEq) == 0 {
					paperEq = buildStrategySignalEquity(sigs)
				}
				daySet := map[string]struct{}{}
				for _, sg := range sigs {
					daySet[sg.Time.Format("2006-01-02")] = struct{}{}
				}
				sDays := len(daySet)
				sCnt := len(sigs)
				ev.ShadowArchiveDays = &sDays
				ev.ShadowSignals = &sCnt
			}
		}
		if telRepo, ok := uc.repo.(StrategyTelemetryRepo); ok {
			if tel, terr := telRepo.StrategyTelemetry(ctx, strategy); terr == nil && tel != nil {
				if tel.TCABps != nil && isFiniteFloat(*tel.TCABps) {
					v := *tel.TCABps
					ev.TCABps = &v
				}
				if tel.Rolling60dIC != nil && isFiniteFloat(*tel.Rolling60dIC) {
					v := *tel.Rolling60dIC
					ev.Rolling60dIC = &v
				}
				if tel.PSI != nil && isFiniteFloat(*tel.PSI) {
					v := *tel.PSI
					ev.PSI = &v
				}
				if tel.ShadowArchiveDays != nil {
					v := *tel.ShadowArchiveDays
					ev.ShadowArchiveDays = &v
				}
				if tel.ShadowSignals != nil {
					v := *tel.ShadowSignals
					ev.ShadowSignals = &v
				}
				if tel.ShadowCalibrated != nil {
					v := *tel.ShadowCalibrated
					ev.ShadowCalibrated = &v
				}
				if tel.ReconcileErrors != nil {
					v := *tel.ReconcileErrors
					ev.ReconcileErrors = &v
				}
				if tel.ComplianceViolations != nil {
					v := *tel.ComplianceViolations
					ev.ComplianceViolations = &v
				}
			}
		}
	}

	if len(paperEq) > 0 {
		simDays := len(paperEq)
		ev.SimTradingDays = &simDays
		if sh := equityAnnualSharpe(paperEq); sh != nil {
			ev.SimSharpe = sh
		}
		if curDD := currentUnderwaterDrawdown(paperEq); curDD != nil {
			ev.CurrentDrawdown = curDD
		}
	}
	if len(liveEq) > 0 {
		liveDays := len(liveEq)
		ev.LivePilotDays = &liveDays
		if sh := equityAnnualSharpe(liveEq); sh != nil {
			ev.LiveSharpe = sh
		}
		if curDD := currentUnderwaterDrawdown(liveEq); curDD != nil {
			ev.CurrentDrawdown = curDD
		}
	}

	// 自动定位当前所处阶段：仅依据本策略自身观测推进，避免凭空跳级。
	switch {
	case ev.LivePilotDays != nil && *ev.LivePilotDays >= 20:
		ev.CurrentStage = StageS4LivePilot
	case ev.SimTradingDays != nil && *ev.SimTradingDays > 0:
		ev.CurrentStage = StageS3SimRace
	case ev.ShadowArchiveDays != nil && *ev.ShadowArchiveDays > 0:
		ev.CurrentStage = StageS2ShadowArchive
	case hasBT:
		ev.CurrentStage = StageS1OfflineGate
	default:
		ev.CurrentStage = StageS0Incubate
	}

	return ev, nil
}

func extractReportPBO(rep *backtest.Report) *float64 {
	if rep == nil {
		return nil
	}
	var pts []backtest.Point
	var obj string
	switch {
	case rep.Optimize != nil:
		pts, obj = rep.Optimize.Points, rep.Optimize.Objective
	case rep.Evolve != nil:
		pts, obj = rep.Evolve.Points, rep.Evolve.Objective
	default:
		return nil
	}
	if obj != "" && obj != "sharpe" {
		return nil
	}
	seg := 0
	for _, p := range pts {
		if p.Valid && len(p.Segments) >= 4 {
			seg = len(p.Segments)
			break
		}
	}
	if seg == 0 {
		return nil
	}
	matrix := make([][]float64, 0, len(pts))
	for _, p := range pts {
		if p.Valid && len(p.Segments) == seg {
			matrix = append(matrix, p.Segments)
		}
	}
	res, err := backtest.CSCV(matrix)
	if err != nil || !isFiniteFloat(res.PBO) {
		return nil
	}
	v := res.PBO
	return &v
}

func equityAnnualSharpe(eq []backtest.EquityPoint) *float64 {
	if len(eq) < 3 {
		return nil
	}
	rets := make([]float64, 0, len(eq)-1)
	for i := 1; i < len(eq); i++ {
		if eq[i-1].Equity <= 0 {
			continue
		}
		rets = append(rets, eq[i].Equity/eq[i-1].Equity-1)
	}
	if len(rets) < 2 {
		return nil
	}
	var sum float64
	for _, r := range rets {
		sum += r
	}
	mean := sum / float64(len(rets))
	var sq float64
	for _, r := range rets {
		d := r - mean
		sq += d * d
	}
	sd := math.Sqrt(sq / float64(len(rets)-1))
	if sd <= 1e-12 || !isFiniteFloat(sd) {
		return nil
	}
	sh := (mean / sd) * math.Sqrt(252.0)
	return &sh
}

// currentUnderwaterDrawdown 计算当前最新权益相对历史滚动最高点的实时水下回撤：
// (runningPeak - lastEquity) / runningPeak。若策略已创净值新高则返回 0.0；
// 若序列为空或无有效正权益点则返回 nil（「没取到 ≠ 0」）。
func currentUnderwaterDrawdown(eq []backtest.EquityPoint) *float64 {
	peak := 0.0
	last := 0.0
	hasValid := false
	for _, p := range eq {
		if !isFiniteFloat(p.Equity) || p.Equity <= 0 {
			continue
		}
		if !hasValid || p.Equity > peak {
			peak = p.Equity
		}
		last = p.Equity
		hasValid = true
	}
	if !hasValid || peak <= 0 {
		return nil
	}
	dd := (peak - last) / peak
	if dd < 0 {
		dd = 0
	}
	return &dd
}

func hasPositiveReturnStd(rets []float64) bool {
	if len(rets) < 2 {
		return false
	}
	var sum float64
	for _, r := range rets {
		sum += r
	}
	mean := sum / float64(len(rets))
	var sq float64
	for _, r := range rets {
		d := r - mean
		sq += d * d
	}
	sd := math.Sqrt(sq / float64(len(rets)-1))
	return isFiniteFloat(sd) && sd > 1e-12
}

// ===========================================================================
// 28 项机构级评估指标聚合器（六大支柱 · /v1/backtest/metrics28）
// 严守「没取到 ≠ 0」：所有缺失/样本不足指标均返回 value=nil, status="missing"。
// ===========================================================================

// Metric28Item 是 28 项机构级评估指标中的单项读数。
type Metric28Item struct {
	Index     int      `json:"index"`
	Key       string   `json:"key"`
	Pillar    string   `json:"pillar"`
	Label     string   `json:"label"`
	Value     *float64 `json:"value"` // nil 表示缺失/不可算（前端渲染 "—"）
	Unit      string   `json:"unit"`  // pct | ratio | bps | days | prob | bool | count
	Status    string   `json:"status"` // ok | warn | fail | missing
	Threshold string   `json:"threshold"`
	Note      string   `json:"note,omitempty"`
}

// PillarSummary 汇总六大支柱的完整度与达标情况。
type PillarSummary struct {
	Pillar    string `json:"pillar"`
	Total     int    `json:"total"`
	Available int    `json:"available"`
	Missing   int    `json:"missing"`
	OK        int    `json:"ok"`
	Warn      int    `json:"warn"`
	Fail      int    `json:"fail"`
}

// Metrics28Request 允许按任务/策略加载，或直接提交原始序列做实时确定性演算。
type Metrics28Request struct {
	Strategy      string                       `json:"strategy,omitempty"`
	TaskID        int                          `json:"task_id,omitempty"`
	InitialCash   float64                      `json:"initial_cash,omitempty"`
	RiskFree      float64                      `json:"risk_free,omitempty"`
	Trials        int                          `json:"trials,omitempty"`
	Equity        []backtest.EquityPoint       `json:"equity,omitempty"`
	Rounds        []backtest.Round             `json:"rounds,omitempty"`
	Trades        []backtest.Trade             `json:"trades,omitempty"`
	LookaheadPass *bool                        `json:"lookahead_pass,omitempty"`
	PBO           *float64                     `json:"pbo,omitempty"`
	CrossSections []backtest.CrossSectionSlice `json:"cross_sections,omitempty"`
	HorizonIC     []backtest.HorizonIC         `json:"horizon_ic,omitempty"`
	TCAOrders     []backtest.TCAOrder          `json:"tca_orders,omitempty"`
	Excursions    []backtest.TradeExcursion    `json:"excursions,omitempty"`
	RegimeTags    []backtest.RegimeTag         `json:"regime_tags,omitempty"`
	OverrideAlpha *float64                     `json:"override_alpha,omitempty"`
	ECE           *float64                     `json:"ece,omitempty"`
}

// Metrics28Report 是六大支柱 28 项机构级指标的统一输出。
type Metrics28Report struct {
	AsOf           string                    `json:"as_of"`
	Strategy       string                    `json:"strategy,omitempty"`
	TaskID         *int                      `json:"task_id,omitempty"`
	TotalCount     int                       `json:"total_count"`
	AvailableCount int                       `json:"available_count"`
	MissingCount   int                       `json:"missing_count"`
	PassCount      int                       `json:"pass_count"`
	WarnCount      int                       `json:"warn_count"`
	FailCount      int                       `json:"fail_count"`
	Pillars        []PillarSummary           `json:"pillars"`
	Metrics        []Metric28Item            `json:"metrics"`
	RankIC         *backtest.RankICResult    `json:"rank_ic,omitempty"`
	TCA            *backtest.TCASummary      `json:"tca,omitempty"`
	Excursion      *backtest.ExcursionSummary `json:"excursion,omitempty"`
	RegimeMatrix   *backtest.RegimeMatrix    `json:"regime_matrix,omitempty"`
}

// ComputeMetrics28 根据已提供的序列或回测报告计算六大支柱 28 项机构指标。
func (uc *Usecase) ComputeMetrics28(ctx context.Context, req Metrics28Request) (*Metrics28Report, error) {
	var rep *backtest.Report
	var taskID *int
	strategy := strings.TrimSpace(req.Strategy)

	if len(req.Equity) == 0 && (req.TaskID > 0 || strategy != "") && uc.repo != nil {
		var t *Task
		var err error
		if req.TaskID > 0 {
			t, err = uc.repo.GetTask(ctx, req.TaskID)
			if err != nil {
				return nil, err
			}
		} else {
			t, err = uc.repo.LatestSucceeded(ctx, strategy, KindSingle)
			if err != nil {
				return nil, err
			}
		}
		if t != nil {
			id := t.ID
			taskID = &id
			if strategy == "" {
				strategy = t.Strategy
			}
			if raw, rerr := uc.repo.Report(ctx, t.ID); rerr == nil && len(raw) > 0 {
				var parsed backtest.Report
				if json.Unmarshal(raw, &parsed) == nil {
					rep = &parsed
				}
			}
		}
	}

	// 计算基础指标与扩展指标
	var m *backtest.Metrics
	var sharpeComputable bool
	if len(req.Equity) > 0 {
		initCash := req.InitialCash
		if initCash <= 0 {
			initCash = req.Equity[0].Equity
		}
		rets := equityToReturns(initCash, req.Equity)
		sharpeComputable = hasPositiveReturnStd(rets)
		computed := backtest.Compute(initCash, req.RiskFree, req.Equity, req.Rounds, req.Trades)
		if req.Trials > 1 {
			dsrRes := backtest.ComputeDSR(backtest.DSRInput{
				Returns:  rets,
				RiskFree: req.RiskFree,
				Trials:   req.Trials,
			})
			computed.DSR = dsrRes.DSR
			computed.Skewness = dsrRes.Skewness
			computed.ExcessKurtosis = dsrRes.ExcessKurtosis
		}
		m = &computed
	} else if rep != nil {
		cm := rep.Metrics
		m = &cm
		if len(rep.Equity) >= 2 && rep.Config.InitialCash > 0 {
			sharpeComputable = hasPositiveReturnStd(equityToReturns(rep.Config.InitialCash, rep.Equity))
		} else {
			sharpeComputable = cm.Days >= 2 && (cm.Sharpe != 0 || cm.DSR != nil || cm.Sortino != nil)
		}
	}

	var rankIC *backtest.RankICResult
	if len(req.CrossSections) > 0 || len(req.HorizonIC) > 0 {
		r := backtest.ComputeRankIC(req.CrossSections, req.HorizonIC)
		rankIC = &r
	} else if rep != nil && rep.RankIC != nil {
		rankIC = rep.RankIC
	}

	var tcaSum *backtest.TCASummary
	if len(req.TCAOrders) > 0 {
		t := backtest.ComputeImplementationShortfall(req.TCAOrders)
		tcaSum = &t
	} else if rep != nil && rep.TCA != nil {
		tcaSum = rep.TCA
	}

	var excSum *backtest.ExcursionSummary
	if len(req.Excursions) > 0 {
		e := backtest.ComputeExcursion(req.Excursions)
		excSum = &e
	} else if rep != nil && rep.Excursion != nil {
		excSum = rep.Excursion
	}

	var regMat *backtest.RegimeMatrix
	if len(req.Equity) > 0 && len(req.RegimeTags) > 0 {
		initCash := req.InitialCash
		if initCash <= 0 {
			initCash = req.Equity[0].Equity
		}
		rm := backtest.ComputeRegimeMatrix(initCash, req.RiskFree, req.Equity, req.Rounds, req.RegimeTags)
		regMat = &rm
	} else if rep != nil && rep.RegimeMatrix != nil {
		regMat = rep.RegimeMatrix
	}

	lookaheadPass := req.LookaheadPass
	if lookaheadPass == nil && rep != nil && rep.Lookahead != nil {
		v := rep.Lookahead.Pass
		lookaheadPass = &v
	}
	pbo := req.PBO
	if pbo == nil && rep != nil {
		pbo = extractReportPBO(rep)
	}
	if pbo == nil && strategy != "" && uc.repo != nil {
		if opt, err := uc.repo.LatestSucceeded(ctx, strategy, KindOptimize, KindWalkForward, KindEvolve); err == nil && opt != nil {
			if raw, rerr := uc.repo.Report(ctx, opt.ID); rerr == nil && len(raw) > 0 {
				var optRep backtest.Report
				if json.Unmarshal(raw, &optRep) == nil {
					pbo = extractReportPBO(&optRep)
				}
			}
		}
	}

	ece := req.ECE
	if ece == nil && uc.repo != nil {
		if shadows, err := uc.repo.Shadows(ctx, ShadowFilter{}); err == nil && len(shadows) > 0 {
			ece = computeShadowECE(shadows)
		}
	}

	// 提取 28 项指针值（样本/报告缺失时严格为 nil）
	var (
		totRet, annRet, excessRet, sharpe, calmar, mdd, winRate, pf, expectancy, turnover *float64
		sortino, dsr, skew, kurt, cvar5, cvar1, tuwMax                                    *float64
		meanIC, icir, icHL                                                                *float64
		exitEff, edgeRatio                                                                *float64
		isBps, slipBps                                                                    *float64
		regimePosRatio                                                                    *float64
		lookaheadNum                                                                      *float64
	)
	if m != nil && m.Days > 0 {
		totRet = floatPtr(m.TotalReturn)
		annRet = floatPtr(m.AnnualReturn)
		if m.BenchmarkReturn != 0 || m.Excess != 0 {
			excessRet = floatPtr(m.Excess)
		}
		if sharpeComputable {
			sharpe = floatPtr(m.Sharpe)
		}
		if m.MaxDrawdown > 0 {
			calmar = floatPtr(m.Calmar)
		}
		mdd = floatPtr(m.MaxDrawdown)
		if m.Fills > 0 {
			turnover = floatPtr(m.Turnover)
		}
		sortino = m.Sortino
		dsr = m.DSR
		skew = m.Skewness
		kurt = m.ExcessKurtosis
		cvar5 = m.CVaR5
		cvar1 = m.CVaR1
		if m.TUW != nil {
			tuwMax = floatPtr(float64(m.TUW.MaxDays))
		}
	}
	if m != nil && m.Rounds > 0 {
		winRate = floatPtr(m.WinRate)
		if m.ProfitFactor > 0 {
			pf = floatPtr(m.ProfitFactor)
		}
		expectancy = floatPtr(m.Expectancy)
	}
	if rankIC != nil {
		meanIC = rankIC.MeanRankIC
		icir = rankIC.ICIRAnnualized
		if icir == nil {
			icir = rankIC.ICIR
		}
		icHL = rankIC.HalfLifeDays
	}
	if lookaheadPass != nil {
		if *lookaheadPass {
			lookaheadNum = floatPtr(1.0)
		} else {
			lookaheadNum = floatPtr(0.0)
		}
	}
	if excSum != nil {
		exitEff = excSum.AvgExitEfficiency
		edgeRatio = excSum.EdgeRatio
	}
	if tcaSum != nil {
		isBps = tcaSum.TotalISBps
		slipBps = tcaSum.SlippageBps
	}
	if regMat != nil && len(regMat.ByStage) > 0 {
		pos, valid := 0, 0
		for _, cell := range regMat.ByStage {
			if cell.CumulativeReturn != nil {
				valid++
				if *cell.CumulativeReturn > 0 {
					pos++
				}
			}
		}
		if valid > 0 {
			regimePosRatio = floatPtr(float64(pos) / float64(valid))
		}
	}

	items := []Metric28Item{
		// 支柱 1：收益与 Alpha 质量 (6)
		buildMetric28(1, "total_return", "alpha_return", "累计净收益率", totRet, "pct", "> 0%", func(v float64) string { return tierHigh(v, 0.05, 0.0) }),
		buildMetric28(2, "annual_return", "alpha_return", "年化收益率", annRet, "pct", "> 10%", func(v float64) string { return tierHigh(v, 0.10, 0.0) }),
		buildMetric28(3, "excess_return", "alpha_return", "基准超额收益 (Alpha)", excessRet, "pct", "> 0%", func(v float64) string { return tierHigh(v, 0.03, 0.0) }),
		buildMetric28(4, "rank_ic", "alpha_return", "横截面均值 RankIC", meanIC, "ratio", "|IC| > 0.03", func(v float64) string { return tierHigh(math.Abs(v), 0.03, 0.015) }),
		buildMetric28(5, "icir", "alpha_return", "信息比率 (ICIR)", icir, "ratio", "> 0.50", func(v float64) string { return tierHigh(math.Abs(v), 0.50, 0.25) }),
		buildMetric28(6, "ic_half_life_days", "alpha_return", "信号 IC 半衰期", icHL, "days", ">= 2d", func(v float64) string { return tierHigh(v, 2.0, 1.0) }),

		// 支柱 2：风险调整与统计可信度 (6)
		buildMetric28(7, "sharpe", "risk_adjusted", "年化夏普比率 (Sharpe)", sharpe, "ratio", "> 1.00", func(v float64) string { return tierHigh(v, 1.0, 0.5) }),
		buildMetric28(8, "sortino", "risk_adjusted", "索提诺比率 (Sortino)", sortino, "ratio", "> 1.30", func(v float64) string { return tierHigh(v, 1.3, 0.7) }),
		buildMetric28(9, "calmar", "risk_adjusted", "卡玛比率 (Calmar)", calmar, "ratio", "> 1.00", func(v float64) string { return tierHigh(v, 1.0, 0.5) }),
		buildMetric28(10, "dsr", "risk_adjusted", "缩减夏普概率 (DSR)", dsr, "prob", "> 0.95", func(v float64) string { return tierHigh(v, 0.95, 0.80) }),
		buildMetric28(11, "pbo", "risk_adjusted", "过拟合概率 (CSCV PBO)", pbo, "prob", "< 0.30", func(v float64) string { return tierLow(v, 0.30, 0.50) }),
		buildMetric28(12, "lookahead_pass", "risk_adjusted", "未来函数自检", lookaheadNum, "bool", "PASS (1)", func(v float64) string {
			if v >= 0.5 {
				return "ok"
			}
			return "fail"
		}),

		// 支柱 3：尾部风险与回撤动态 (6)
		buildMetric28(13, "max_drawdown", "tail_risk", "最大回撤 (MDD)", mdd, "pct", "<= 15%", func(v float64) string { return tierLow(v, 0.15, 0.25) }),
		buildMetric28(14, "tuw_max_days", "tail_risk", "最长水下天数 (TUW)", tuwMax, "days", "<= 40d", func(v float64) string { return tierLow(v, 40, 80) }),
		buildMetric28(15, "cvar_5", "tail_risk", "5% 预期尾部损失 (CVaR 5%)", cvar5, "pct", ">= -3.5%", func(v float64) string { return tierHigh(v, -0.035, -0.06) }),
		buildMetric28(16, "cvar_1", "tail_risk", "1% 极端尾部损失 (CVaR 1%)", cvar1, "pct", ">= -6.0%", func(v float64) string { return tierHigh(v, -0.06, -0.09) }),
		buildMetric28(17, "skewness", "tail_risk", "收益偏度 (Skewness)", skew, "ratio", ">= -0.50", func(v float64) string { return tierHigh(v, -0.5, -1.2) }),
		buildMetric28(18, "excess_kurtosis", "tail_risk", "超额峰度 (Excess Kurtosis)", kurt, "ratio", "<= 6.0", func(v float64) string { return tierLow(v, 6.0, 12.0) }),

		// 支柱 4：交易效率与路径质量 (6)
		buildMetric28(19, "win_rate", "trade_efficiency", "回合胜率 (Win Rate)", winRate, "pct", ">= 45%", func(v float64) string { return tierHigh(v, 0.45, 0.35) }),
		buildMetric28(20, "profit_factor", "trade_efficiency", "盈亏比 (Profit Factor)", pf, "ratio", ">= 1.30", func(v float64) string { return tierHigh(v, 1.3, 1.0) }),
		buildMetric28(21, "expectancy", "trade_efficiency", "单回合期望收益", expectancy, "pct", "> 0.3%", func(v float64) string { return tierHigh(v, 0.003, 0.0) }),
		buildMetric28(22, "turnover", "trade_efficiency", "年化单边换手率", turnover, "ratio", "<= 40x", func(v float64) string { return tierLow(v, 40, 80) }),
		buildMetric28(23, "exit_efficiency", "trade_efficiency", "退出效率 (Realized/MFE)", exitEff, "pct", ">= 40%", func(v float64) string { return tierHigh(v, 0.40, 0.25) }),
		buildMetric28(24, "edge_ratio", "trade_efficiency", "路径优势比 (E-Ratio)", edgeRatio, "ratio", ">= 1.20", func(v float64) string { return tierHigh(v, 1.2, 0.9) }),

		// 支柱 5：执行摩擦与冲击成本 (2)
		buildMetric28(25, "implementation_shortfall_bps", "execution_tca", "四维实现缺口 (Total IS)", isBps, "bps", "<= 25 bps", func(v float64) string { return tierLow(v, 25.0, 45.0) }),
		buildMetric28(26, "slippage_bps", "execution_tca", "盘口冲击滑点 (Slippage)", slipBps, "bps", "<= 12 bps", func(v float64) string { return tierLow(v, 12.0, 25.0) }),

		// 支柱 6：状态稳健性与人机校准 (2)
		buildMetric28(27, "regime_positive_ratio", "regime_hitl", "多情绪状态正收益占比", regimePosRatio, "pct", ">= 60%", func(v float64) string { return tierHigh(v, 0.60, 0.40) }),
		buildMetric28(28, "ece", "regime_hitl", "AI 概率校准误差 (ECE)", ece, "prob", "<= 0.08", func(v float64) string { return tierLow(v, 0.08, 0.15) }),
	}

	// 若调用方提供 OverrideAlpha，补充在备注里方便复盘归因
	if req.OverrideAlpha != nil && isFiniteFloat(*req.OverrideAlpha) {
		items[27].Note = fmt.Sprintf("Override Alpha = %+.2f%%", *req.OverrideAlpha*100)
	}

	out := &Metrics28Report{
		AsOf:         uc.now().UTC().Format(time.RFC3339),
		Strategy:     strategy,
		TaskID:       taskID,
		TotalCount:   len(items),
		Metrics:      items,
		RankIC:       rankIC,
		TCA:          tcaSum,
		Excursion:    excSum,
		RegimeMatrix: regMat,
	}

	pillarMap := map[string]*PillarSummary{}
	pillarOrder := []string{"alpha_return", "risk_adjusted", "tail_risk", "trade_efficiency", "execution_tca", "regime_hitl"}
	for _, p := range pillarOrder {
		pillarMap[p] = &PillarSummary{Pillar: p}
	}
	for _, it := range items {
		ps := pillarMap[it.Pillar]
		ps.Total++
		if it.Value == nil || it.Status == "missing" {
			out.MissingCount++
			ps.Missing++
			continue
		}
		out.AvailableCount++
		ps.Available++
		switch it.Status {
		case "ok":
			out.PassCount++
			ps.OK++
		case "warn":
			out.WarnCount++
			ps.Warn++
		case "fail":
			out.FailCount++
			ps.Fail++
		}
	}
	for _, p := range pillarOrder {
		out.Pillars = append(out.Pillars, *pillarMap[p])
	}
	return out, nil
}

func buildMetric28(idx int, key, pillar, label string, val *float64, unit, threshold string, classify func(float64) string) Metric28Item {
	if val == nil || !isFiniteFloat(*val) {
		return Metric28Item{
			Index: idx, Key: key, Pillar: pillar, Label: label,
			Value: nil, Unit: unit, Status: "missing", Threshold: threshold,
			Note: "数据未取到或样本不足",
		}
	}
	v := *val
	return Metric28Item{
		Index: idx, Key: key, Pillar: pillar, Label: label,
		Value: &v, Unit: unit, Status: classify(v), Threshold: threshold,
	}
}

func tierHigh(v, okMin, warnMin float64) string {
	if v >= okMin {
		return "ok"
	}
	if v >= warnMin {
		return "warn"
	}
	return "fail"
}

func tierLow(v, okMax, warnMax float64) string {
	if v <= okMax {
		return "ok"
	}
	if v <= warnMax {
		return "warn"
	}
	return "fail"
}

func floatPtr(v float64) *float64 {
	if !isFiniteFloat(v) {
		return nil
	}
	x := v
	return &x
}

func equityToReturns(initial float64, eq []backtest.EquityPoint) []float64 {
	out := make([]float64, 0, len(eq))
	prev := initial
	for _, p := range eq {
		if prev > 0 && isFiniteFloat(p.Equity) {
			out = append(out, p.Equity/prev-1)
		}
		prev = p.Equity
	}
	return out
}

// computeShadowECE 按置信度分桶计算 Expected Calibration Error (ECE)。
// 将 AI Score ∈ [0,100] 映射到预测胜率 p_hat = score/100，与实绩 RetT5>0（或 RetT1>0）对比。
func computeShadowECE(rows []Shadow) *float64 {
	type pair struct {
		prob float64
		win  float64
	}
	var samples []pair
	for _, r := range rows {
		if r.Score == nil || !isFiniteFloat(*r.Score) {
			continue
		}
		var ret *float64
		if r.RetT5 != nil {
			ret = r.RetT5
		} else if r.RetT1 != nil {
			ret = r.RetT1
		}
		if ret == nil || !isFiniteFloat(*ret) {
			continue
		}
		p := *r.Score
		if p > 1.0 {
			p = p / 100.0
		}
		if p < 0 {
			p = 0
		} else if p > 1 {
			p = 1
		}
		w := 0.0
		if *ret > 0 {
			w = 1.0
		}
		samples = append(samples, pair{prob: p, win: w})
	}
	if len(samples) < 5 {
		return nil
	}
	const bins = 5
	type bucket struct {
		n       int
		sumProb float64
		sumWin  float64
	}
	var bs [bins]bucket
	for _, s := range samples {
		idx := int(math.Floor(s.prob * bins))
		if idx >= bins {
			idx = bins - 1
		}
		if idx < 0 {
			idx = 0
		}
		bs[idx].n++
		bs[idx].sumProb += s.prob
		bs[idx].sumWin += s.win
	}
	ece := 0.0
	total := float64(len(samples))
	for _, b := range bs {
		if b.n == 0 {
			continue
		}
		fn := float64(b.n)
		ece += (fn / total) * math.Abs(b.sumWin/fn-b.sumProb/fn)
	}
	return floatPtr(ece)
}

// ensure sort import is kept cleanly used by future/helper sorting if needed
var _ = sort.Float64s
