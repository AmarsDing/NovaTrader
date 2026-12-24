package biz

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"server/pkg/ashare"
	"server/pkg/risk"
	"server/pkg/tradecal"
)

// PlaybookID 标识六大极端实盘处置剧本。
type PlaybookID string

const (
	Playbook1_LimitDownFreeze            PlaybookID = "Playbook1_LimitDownFreeze"
	Playbook2_BrokenBoardTianDiBan       PlaybookID = "Playbook2_BrokenBoardTianDiBan"
	Playbook3_SevereAnomalyTrim          PlaybookID = "Playbook3_SevereAnomalyTrim"
	Playbook4_CorpActionMinefield        PlaybookID = "Playbook4_CorpActionMinefield"
	Playbook5_MicrocapLiquidityCrash     PlaybookID = "Playbook5_MicrocapLiquidityCrash"
	Playbook6_BrokerDisconnectGhostOrder PlaybookID = "Playbook6_BrokerDisconnectGhostOrder"
)

// PlaybookStatus 表示剧本状态机所处状态。
type PlaybookStatus string

const (
	PlaybookStandby            PlaybookStatus = "standby"
	PlaybookArmed              PlaybookStatus = "armed"
	PlaybookTriggered          PlaybookStatus = "triggered"
	PlaybookDegradedUnverified PlaybookStatus = "degraded_unverified"
)

// PlaybookSeverity 表示剧本告警与处置严重级别。
type PlaybookSeverity string

const (
	SeverityInfo      PlaybookSeverity = "info"
	SeverityWarning   PlaybookSeverity = "warning"
	SeverityHigh      PlaybookSeverity = "high"
	SeverityCritical  PlaybookSeverity = "critical"
	SeverityEmergency PlaybookSeverity = "emergency"
)

// PlaybookConfig 控制六大极端剧本的触发与警戒阈值。
type PlaybookConfig struct {
	LimitDownFreezeAmountCNY    float64               `json:"limit_down_freeze_amount_cny"` // 默认 5e7（5000万封死跌停）
	LimitDownArmDistancePct     float64               `json:"limit_down_arm_distance_pct"`  // 默认 0.015（距跌停 1.5% 警戒）
	BrokenBoardDropFromHighPct  float64               `json:"broken_board_drop_from_high"`  // 默认 0.08（涨停炸板回撤 >=8% 触发天地板剧本）
	BrokenBoardArmDropPct       float64               `json:"broken_board_arm_drop_pct"`    // 默认 0.03（涨停炸板回撤 >=3% 警戒）
	SevereAnomalyTriggerHeadPct float64               `json:"severe_anomaly_trigger_pct"`   // 默认 4.0（距 10日+100%/30日+200% 停牌线 <4% 触发）
	SevereAnomalyArmHeadPct     float64               `json:"severe_anomaly_arm_pct"`       // 默认 8.0（<8% 警戒）
	SevereAnomalyTrimRatio      float64               `json:"severe_anomaly_trim_ratio"`    // 默认 0.50（尾盘减半防关小黑屋）
	PriceCageRejectTriggerCount int                   `json:"price_cage_reject_trigger"`    // 默认 3 次价格笼子废单触发自愈
	BrokerHeartbeatLagWarnSec   int                   `json:"broker_heartbeat_lag_warn"`    // 默认 5 秒警戒
	BrokerHeartbeatLagFailSec   int                   `json:"broker_heartbeat_lag_fail"`    // 默认 15 秒断线触发
	CorpAction                  risk.CorpActionConfig `json:"corp_action"`
	Crisis                      risk.CrisisConfig     `json:"crisis"`
	MaxAuditLogs                int                   `json:"max_audit_logs"`
}

// DefaultPlaybookConfig 返回标准 Fail-Closed 极端剧本阈值。
func DefaultPlaybookConfig() PlaybookConfig {
	return PlaybookConfig{
		LimitDownFreezeAmountCNY:    50_000_000,
		LimitDownArmDistancePct:     0.015,
		BrokenBoardDropFromHighPct:  0.08,
		BrokenBoardArmDropPct:       0.03,
		SevereAnomalyTriggerHeadPct: 4.0,
		SevereAnomalyArmHeadPct:     8.0,
		SevereAnomalyTrimRatio:      0.50,
		PriceCageRejectTriggerCount: 3,
		BrokerHeartbeatLagWarnSec:   5,
		BrokerHeartbeatLagFailSec:   15,
		CorpAction:                  risk.DefaultCorpActionConfig(),
		Crisis:                      risk.DefaultCrisisConfig(),
		MaxAuditLogs:                500,
	}
}

func (c PlaybookConfig) norm() PlaybookConfig {
	def := DefaultPlaybookConfig()
	if c.LimitDownFreezeAmountCNY <= 0 {
		c.LimitDownFreezeAmountCNY = def.LimitDownFreezeAmountCNY
	}
	if c.LimitDownArmDistancePct <= 0 {
		c.LimitDownArmDistancePct = def.LimitDownArmDistancePct
	}
	if c.BrokenBoardDropFromHighPct <= 0 {
		c.BrokenBoardDropFromHighPct = def.BrokenBoardDropFromHighPct
	}
	if c.BrokenBoardArmDropPct <= 0 {
		c.BrokenBoardArmDropPct = def.BrokenBoardArmDropPct
	}
	if c.SevereAnomalyTriggerHeadPct <= 0 {
		c.SevereAnomalyTriggerHeadPct = def.SevereAnomalyTriggerHeadPct
	}
	if c.SevereAnomalyArmHeadPct <= c.SevereAnomalyTriggerHeadPct {
		c.SevereAnomalyArmHeadPct = def.SevereAnomalyArmHeadPct
	}
	if c.SevereAnomalyTrimRatio <= 0 || c.SevereAnomalyTrimRatio > 1 {
		c.SevereAnomalyTrimRatio = def.SevereAnomalyTrimRatio
	}
	if c.PriceCageRejectTriggerCount <= 0 {
		c.PriceCageRejectTriggerCount = def.PriceCageRejectTriggerCount
	}
	if c.BrokerHeartbeatLagWarnSec <= 0 {
		c.BrokerHeartbeatLagWarnSec = def.BrokerHeartbeatLagWarnSec
	}
	if c.BrokerHeartbeatLagFailSec <= c.BrokerHeartbeatLagWarnSec {
		c.BrokerHeartbeatLagFailSec = def.BrokerHeartbeatLagFailSec
	}
	if c.MaxAuditLogs <= 0 {
		c.MaxAuditLogs = def.MaxAuditLogs
	}
	return c
}

// PlaybookHoldingState 是单只持仓/关注标的用于 1–4 号剧本评估的实时微观状态。
// 严守「没取到 != 0」：所有实时行情/异动指标使用可空指针，缺失不伪造为 0。
type PlaybookHoldingState struct {
	Symbol               string                    `json:"symbol"`
	Quantity             int                       `json:"quantity"`
	Available            int                       `json:"available"` // T+0 可卖股数；T+1 锁定 = Quantity - Available
	AvgCost              float64                   `json:"avg_cost"`
	LastPrice            *float64                  `json:"last_price,omitempty"`
	PrevClose            *float64                  `json:"prev_close,omitempty"`
	IntradayHigh         *float64                  `json:"intraday_high,omitempty"`
	LimitUp              *float64                  `json:"limit_up,omitempty"`
	LimitDown            *float64                  `json:"limit_down,omitempty"`
	Bid1Vol              *int64                    `json:"bid1_vol,omitempty"`
	Ask1AmountCNY        *float64                  `json:"ask1_amount_cny,omitempty"` // 跌停板卖一封单金额
	SealedDownMinutes    *int                      `json:"sealed_down_minutes,omitempty"`
	HitLimitUpIntraday   bool                      `json:"hit_limit_up_intraday,omitempty"`
	SealDropRatio10s     *float64                  `json:"seal_drop_ratio_10s,omitempty"` // 封单 10s 骤降比例 [0,1]
	RegNextUpHeadroomPct *float64                  `json:"reg_next_up_headroom_pct,omitempty"` // 距 10日+100%/30日+200% 停牌剩余空间（百分点）
	CumReturn10DPct      *float64                  `json:"cum_return_10d_pct,omitempty"`       // 10日偏离涨幅（百分点，如 96.5）
	CumReturn30DPct      *float64                  `json:"cum_return_30d_pct,omitempty"`       // 30日偏离涨幅（百分点，如 194.0）
	CorpAction           *risk.CorporateActionInfo `json:"corp_action,omitempty"`
}

// PlaybookBrokerHealth 是用于 6 号剧本的券商连接、三方对账与价格笼子废单健康快照。
type PlaybookBrokerHealth struct {
	Channel                string   `json:"channel,omitempty"` // qmt / emfile / sim
	Connected              *bool    `json:"connected,omitempty"`
	HeartbeatLagSec        *int     `json:"heartbeat_lag_sec,omitempty"`
	OpenHalted             bool     `json:"open_halted,omitempty"`
	HaltReason             string   `json:"halt_reason,omitempty"`
	GhostOrderCount        int      `json:"ghost_order_count,omitempty"`
	TransportUnknownOrders int      `json:"transport_unknown_orders,omitempty"`
	PositionDiffCount      int      `json:"position_diff_count,omitempty"`
	CashDeltaCNY           *float64 `json:"cash_delta_cny,omitempty"`
	PriceCageRejectCount   int      `json:"price_cage_reject_count,omitempty"`
	ReconcileAgeSec        *int     `json:"reconcile_age_sec,omitempty"`
}

// PlaybookEvalInput 是六大极端实盘剧本状态机单次评估的完整输入。
type PlaybookEvalInput struct {
	Account  string                 `json:"account,omitempty"`
	Now      time.Time              `json:"now,omitempty"`
	Holdings []PlaybookHoldingState `json:"holdings,omitempty"`
	// WatchCorpActions 用于对非持仓候选标的执行 4 号剧本盘前/事前雷区检查。
	WatchCorpActions []risk.CorporateActionInfo `json:"watch_corp_actions,omitempty"`
	Crisis           *risk.CrisisMetrics        `json:"crisis,omitempty"`
	Broker           *PlaybookBrokerHealth      `json:"broker,omitempty"`
}

// PlaybookAction 描述剧本输出的一条确定性 Fail-Closed 处置指令。
type PlaybookAction struct {
	Code            string   `json:"code"`
	TargetSymbol    string   `json:"target_symbol,omitempty"`
	Direction       string   `json:"direction,omitempty"`        // sell / block_buy / halt_open / reconcile / rotate_defense
	SuggestedShares *int     `json:"suggested_shares,omitempty"` // 若有具体减仓/止损股数
	OrderType       string   `json:"order_type,omitempty"`       // limit_down_single / best5_cancel / call_auction_0920 / cage_clamped
	ScheduleWindow  string   `json:"schedule_window,omitempty"`  // e.g. "IMMEDIATE", "NEXT_DAY_09:20", "LATE_SESSION_14:30"
	Mandatory       bool     `json:"mandatory"`
	Description     string   `json:"description"`
}

// SevereAnomalyHeadroomItem 描述单只持仓在 PB3 严重异动停牌线下的剩余空间与建议减仓股数。
// 严守「没取到 != 0」：10日/30日偏离涨幅及剩余空间缺失时保持 nil。
type SevereAnomalyHeadroomItem struct {
	Symbol               string   `json:"symbol"`
	CumReturn10DPct      *float64 `json:"cum_return_10d_pct,omitempty"`
	CumReturn30DPct      *float64 `json:"cum_return_30d_pct,omitempty"`
	RegNextUpHeadroomPct *float64 `json:"reg_next_up_headroom_pct,omitempty"`
	TrimShares           int      `json:"trim_shares"`
	Status               string   `json:"status,omitempty"` // "triggered" / "armed" / "safe" / "unverified"
}

// PlaybookState 描述单个极端剧本的实时状态机快照。
type PlaybookState struct {
	ID                    PlaybookID                  `json:"id"`
	Code                  string                      `json:"code"`
	Name                  string                      `json:"name"`
	Status                PlaybookStatus              `json:"status"`
	Severity              PlaybookSeverity            `json:"severity"`
	TriggeredSymbols      []string                    `json:"triggered_symbols,omitempty"`
	Reasons               []string                    `json:"reasons,omitempty"`
	Actions               []PlaybookAction            `json:"actions,omitempty"`
	SevereAnomalyHeadroom []SevereAnomalyHeadroomItem `json:"severe_anomaly_headroom,omitempty"`
	TriggerCount          int                         `json:"trigger_count"`
	ArmedAt               *time.Time                  `json:"armed_at,omitempty"`
	TriggeredAt           *time.Time                  `json:"triggered_at,omitempty"`
	LastEvaluatedAt       time.Time                   `json:"last_evaluated_at"`
}

// PlaybookAuditLog 记录每一次剧本状态跃迁与 Fail-Closed 处置审计留痕。
type PlaybookAuditLog struct {
	ID          int              `json:"id"`
	At          time.Time        `json:"at"`
	PlaybookID  PlaybookID       `json:"playbook_id"`
	PrevStatus  PlaybookStatus   `json:"prev_status"`
	NewStatus   PlaybookStatus   `json:"new_status"`
	Severity    PlaybookSeverity `json:"severity"`
	Symbols     []string         `json:"symbols,omitempty"`
	Summary     string           `json:"summary"`
	ActionCodes []string         `json:"action_codes,omitempty"`
}

// PlaybookPosture 汇总六大剧本共同决定的全局 Fail-Closed 保护态势。
type PlaybookPosture struct {
	Account               string                      `json:"account"`
	EvaluatedAt           time.Time                   `json:"evaluated_at"`
	HaltNewOpens          bool                        `json:"halt_new_opens"`
	HaltSatelliteBuys     bool                        `json:"halt_satellite_buys"`
	ActiveCrisisTier      int                         `json:"active_crisis_tier"`
	CrisisRecovering      bool                        `json:"crisis_recovering"`
	EffectivePosCap       float64                     `json:"effective_pos_cap"`
	BlockedBuySymbols     []string                    `json:"blocked_buy_symbols,omitempty"`
	SevereAnomalyHeadroom []SevereAnomalyHeadroomItem `json:"severe_anomaly_headroom,omitempty"`
	TriggeredCount        int                         `json:"triggered_count"`
	ArmedCount            int                         `json:"armed_count"`
	HighestSeverity       PlaybookSeverity            `json:"highest_severity"`
	Playbooks             []PlaybookState             `json:"playbooks"`
	AuditLogs             []PlaybookAuditLog          `json:"audit_logs"`
}

// PlaybookEngine 是线程安全的六大极端实盘剧本状态机。
// 内嵌有状态 *risk.CrisisLiquidityGuard，保证 R17 盘中只升不降、收盘严格双日右侧阶梯恢复。
type PlaybookEngine struct {
	mu          sync.RWMutex
	cfg         PlaybookConfig
	crisisGuard *risk.CrisisLiquidityGuard
	states      map[PlaybookID]*PlaybookState
	auditSeq    int
	audits      []PlaybookAuditLog
}

var allPlaybookMeta = []struct {
	id   PlaybookID
	code string
	name string
}{
	{Playbook1_LimitDownFreeze, "PB1", "一字跌停流动性枯竭（禁撤重/单笔排队/开板逃生）"},
	{Playbook2_BrokenBoardTianDiBan, "PB2", "炸板天地板（可用即清 + T+1 锁仓生成次日 09:20 止损预案）"},
	{Playbook3_SevereAnomalyTrim, "PB3", "严重异动停牌逼近（禁新买 + 尾盘自动减半防关小黑屋）"},
	{Playbook4_CorpActionMinefield, "PB4", "公司行动与制度暗礁（配股 14:30 清仓 / 面值退市 / 问询立案 / 红利税）"},
	{Playbook5_MicrocapLiquidityCrash, "PB5", "微盘流动性踩踏（R17 四级降仓 + 切国债黄金逆回购 + 右侧恢复）"},
	{Playbook6_BrokerDisconnectGhostOrder, "PB6", "券商断线/幽灵单/价格笼子废单自愈（立即停开 + 三方对账）"},
}

// NewPlaybookEngine 初始化全部 6 个极端实盘剧本至 standby 状态，并创建有状态 R17 危机守卫。
func NewPlaybookEngine(cfg PlaybookConfig) *PlaybookEngine {
	cfg = cfg.norm()
	states := make(map[PlaybookID]*PlaybookState, len(allPlaybookMeta))
	for _, m := range allPlaybookMeta {
		states[m.id] = &PlaybookState{
			ID:       m.id,
			Code:     m.code,
			Name:     m.name,
			Status:   PlaybookStandby,
			Severity: SeverityInfo,
		}
	}
	return &PlaybookEngine{
		cfg:         cfg,
		crisisGuard: risk.NewCrisisLiquidityGuard(cfg.Crisis),
		states:      states,
	}
}

// CrisisState 返回内嵌有状态 R17 危机流动性守卫的当前快照。
func (e *PlaybookEngine) CrisisState() risk.CrisisState {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.crisisGuard.State()
}

// Evaluate 对全部 6 大极端剧本执行一轮确定性盘中状态机评估，记录跃迁审计并返回全局 Fail-Closed 态势。
// PB5 经由有状态 *risk.CrisisLiquidityGuard.EvaluateIntraday 执行：盘中只升不降，绝不因单次指标回落放松仓位上限。
func (e *PlaybookEngine) Evaluate(in PlaybookEvalInput) PlaybookPosture {
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	acct := strings.TrimSpace(in.Account)
	if acct == "" {
		acct = "SIM"
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	cfg := e.cfg
	var crisisState risk.CrisisState
	if in.Crisis != nil {
		crisisState = e.crisisGuard.EvaluateIntraday(*in.Crisis, now)
	} else {
		crisisState = e.crisisGuard.State()
	}

	evals := map[PlaybookID]PlaybookState{
		Playbook1_LimitDownFreeze:            evalPB1LimitDownFreeze(in.Holdings, cfg, now),
		Playbook2_BrokenBoardTianDiBan:       evalPB2BrokenBoardTianDiBan(in.Holdings, cfg, now),
		Playbook3_SevereAnomalyTrim:          evalPB3SevereAnomalyTrim(in.Holdings, cfg, now),
		Playbook4_CorpActionMinefield:        evalPB4CorpActionMinefield(in.Holdings, in.WatchCorpActions, cfg, now),
		Playbook5_MicrocapLiquidityCrash:     evalPB5MicrocapLiquidityCrash(crisisState, in.Crisis, cfg, now),
		Playbook6_BrokerDisconnectGhostOrder: evalPB6BrokerDisconnectGhostOrder(in.Broker, cfg, now),
	}

	for _, meta := range allPlaybookMeta {
		e.applyTransitionLocked(meta.id, meta.code, meta.name, evals[meta.id], now)
	}
	return e.buildPostureLocked(acct, now)
}

// EvaluateCrisisDayClose 在交易日收盘后推进 PB5（R17）严格右侧恢复状态机：
// 须连续 2 个交易日收盘满足跌停 <15 家且全市场中位数收红，才按 +20%/日 阶梯恢复总仓上限。
func (e *PlaybookEngine) EvaluateCrisisDayClose(account, tradingDay string, m risk.CrisisMetrics, now time.Time) PlaybookPosture {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	acct := strings.TrimSpace(account)
	if acct == "" {
		acct = "SIM"
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	crisisState := e.crisisGuard.EvaluateDayClose(tradingDay, m, now)
	nextPB5 := evalPB5MicrocapLiquidityCrash(crisisState, &m, e.cfg, now)
	for _, meta := range allPlaybookMeta {
		if meta.id == Playbook5_MicrocapLiquidityCrash {
			e.applyTransitionLocked(meta.id, meta.code, meta.name, nextPB5, now)
			break
		}
	}
	return e.buildPostureLocked(acct, now)
}

// Snapshot 返回最近一次评估后的六大剧本状态、全局 Fail-Closed 态势与审计日志副本（线程安全）。
// 与 Evaluate 复用同一份 buildPostureLocked 聚合逻辑，绝不遗漏 HaltNewOpens / EffectivePosCap / BlockedBuySymbols。
func (e *PlaybookEngine) Snapshot(account string) PlaybookPosture {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if strings.TrimSpace(account) == "" {
		account = "SIM"
	}
	return e.buildPostureLocked(account, time.Time{})
}

func (e *PlaybookEngine) applyTransitionLocked(id PlaybookID, code, name string, next PlaybookState, now time.Time) {
	prev := e.states[id]
	next.ID = id
	next.Code = code
	next.Name = name
	next.LastEvaluatedAt = now
	next.TriggerCount = prev.TriggerCount
	next.ArmedAt = prev.ArmedAt
	next.TriggeredAt = prev.TriggeredAt

	if next.Status == PlaybookArmed && prev.Status != PlaybookArmed {
		t := now
		next.ArmedAt = &t
	}
	if next.Status == PlaybookTriggered && prev.Status != PlaybookTriggered {
		t := now
		next.TriggeredAt = &t
		next.TriggerCount++
	}
	if next.Status == PlaybookStandby {
		next.ArmedAt = nil
		next.TriggeredAt = nil
	}

	if prev.Status != next.Status || (next.Status == PlaybookTriggered && prev.Severity != next.Severity) {
		e.appendAuditLocked(now, id, prev.Status, next.Status, next.Severity, next.TriggeredSymbols, next.Reasons, next.Actions)
	}

	cp := clonePlaybookState(next)
	e.states[id] = &cp
}

func (e *PlaybookEngine) buildPostureLocked(account string, evaluatedAt time.Time) PlaybookPosture {
	crisisState := e.crisisGuard.State()
	effCap := crisisState.EffectiveMaxPos
	if effCap <= 0 || effCap > 1.0 {
		effCap = 1.0
	}

	posture := PlaybookPosture{
		Account:          account,
		EvaluatedAt:      evaluatedAt,
		ActiveCrisisTier: int(crisisState.Tier),
		CrisisRecovering: crisisState.Recovering,
		EffectivePosCap:  effCap,
		HighestSeverity:  SeverityInfo,
		Playbooks:        make([]PlaybookState, 0, len(allPlaybookMeta)),
	}
	blockedSet := map[string]bool{}

	for _, meta := range allPlaybookMeta {
		st := clonePlaybookState(*e.states[meta.id])
		if posture.EvaluatedAt.IsZero() && st.LastEvaluatedAt.After(posture.EvaluatedAt) {
			posture.EvaluatedAt = st.LastEvaluatedAt
		}
		if st.Status == PlaybookTriggered {
			posture.TriggeredCount++
		} else if st.Status == PlaybookArmed {
			posture.ArmedCount++
		}
		if severityRank(st.Severity) > severityRank(posture.HighestSeverity) {
			posture.HighestSeverity = st.Severity
		}

		for _, act := range st.Actions {
			switch act.Code {
			case "HALT_NEW_OPEN_ORDERS", "ROTATE_TO_BOND_GOLD_CASH_REPO":
				posture.HaltNewOpens = true
			case "HALT_SATELLITE_SHORT_ENTRIES":
				posture.HaltSatelliteBuys = true
			case "BLOCK_NEW_BUY", "BLOCK_REENTRY_SAME_DAY", "BLACKLIST_BUY_SYMBOL":
				if act.TargetSymbol != "" {
					blockedSet[act.TargetSymbol] = true
				}
			}
		}
		if st.ID == Playbook3_SevereAnomalyTrim && len(st.SevereAnomalyHeadroom) > 0 {
			posture.SevereAnomalyHeadroom = cloneHeadroomList(st.SevereAnomalyHeadroom)
		}
		posture.Playbooks = append(posture.Playbooks, st)
	}

	if len(blockedSet) > 0 {
		posture.BlockedBuySymbols = make([]string, 0, len(blockedSet))
		for s := range blockedSet {
			posture.BlockedBuySymbols = append(posture.BlockedBuySymbols, s)
		}
		sort.Strings(posture.BlockedBuySymbols)
	}
	posture.AuditLogs = e.cloneAuditsLocked()
	return posture
}

// evalPB1LimitDownFreeze 评估 1 号剧本：一字跌停流动性枯竭。
func evalPB1LimitDownFreeze(holdings []PlaybookHoldingState, cfg PlaybookConfig, _ time.Time) PlaybookState {
	st := PlaybookState{Status: PlaybookStandby, Severity: SeverityInfo}
	for _, h := range holdings {
		if h.Quantity <= 0 || h.LastPrice == nil || h.LimitDown == nil || *h.LimitDown <= 0 {
			continue
		}
		last, ld := *h.LastPrice, *h.LimitDown
		atLimitDown := last <= ld+1e-4
		bidEmpty := h.Bid1Vol != nil && *h.Bid1Vol == 0
		heavyAskSeal := h.Ask1AmountCNY != nil && *h.Ask1AmountCNY >= cfg.LimitDownFreezeAmountCNY
		longSealed := h.SealedDownMinutes != nil && *h.SealedDownMinutes >= 3

		if atLimitDown && (bidEmpty || heavyAskSeal || longSealed) {
			st.Status = PlaybookTriggered
			st.Severity = SeverityCritical
			st.TriggeredSymbols = append(st.TriggeredSymbols, h.Symbol)
			st.Reasons = append(st.Reasons, fmt.Sprintf("%s 封死跌停 %.2f（严禁反复撤重，保留单笔排单+监控开板逃生）", h.Symbol, ld))

			avail := h.Available
			st.Actions = append(st.Actions,
				PlaybookAction{
					Code:           "FORBID_CANCEL_REQUEUE",
					TargetSymbol:   h.Symbol,
					Direction:      "hold_queue",
					Mandatory:      true,
					ScheduleWindow: "IMMEDIATE",
					Description:    "严禁对跌停排单反复撤单重报（避免丢失交易所时间优先队列）",
				},
				PlaybookAction{
					Code:            "KEEP_SINGLE_LIMIT_DOWN_QUEUE",
					TargetSymbol:    h.Symbol,
					Direction:       "sell",
					SuggestedShares: intPtrIfPos(avail),
					OrderType:       "limit_down_single",
					Mandatory:       true,
					ScheduleWindow:  "IMMEDIATE",
					Description:     fmt.Sprintf("仅保留单笔跌停价 %.2f 排单（可卖 %d 股）", ld, avail),
				},
				PlaybookAction{
					Code:           "ARM_UNSEAL_ESCAPE_TRIGGER",
					TargetSymbol:   h.Symbol,
					Direction:      "sell",
					OrderType:      "best5_cancel",
					Mandatory:      true,
					ScheduleWindow: "ON_UNSEAL",
					Description:    "监控跌停封单骤降 >70% 或撬板瞬间，立即以五档即成剩撤抢跑逃生",
				},
				PlaybookAction{
					Code:           "BLOCK_NEW_BUY",
					TargetSymbol:   h.Symbol,
					Direction:      "block_buy",
					Mandatory:      true,
					ScheduleWindow: "IMMEDIATE",
					Description:    "禁止对一字跌停标的补仓或抄底",
				},
			)
			continue
		}

		distDown := (last - ld) / ld
		if distDown <= cfg.LimitDownArmDistancePct && st.Status != PlaybookTriggered {
			st.Status = PlaybookArmed
			st.Severity = SeverityWarning
			st.TriggeredSymbols = append(st.TriggeredSymbols, h.Symbol)
			st.Reasons = append(st.Reasons, fmt.Sprintf("%s 逼近跌停（距跌停仅 %.2f%%），已进入流动性枯竭警戒", h.Symbol, distDown*100))
		}
	}
	return st
}

// evalPB2BrokenBoardTianDiBan 评估 2 号剧本：炸板 / 天地板（T+1 锁仓危机）。
func evalPB2BrokenBoardTianDiBan(holdings []PlaybookHoldingState, cfg PlaybookConfig, _ time.Time) PlaybookState {
	st := PlaybookState{Status: PlaybookStandby, Severity: SeverityInfo}
	for _, h := range holdings {
		if h.Quantity <= 0 || h.LastPrice == nil {
			continue
		}
		last := *h.LastPrice
		hitUp := h.HitLimitUpIntraday
		if !hitUp && h.IntradayHigh != nil && h.LimitUp != nil && *h.LimitUp > 0 && *h.IntradayHigh >= *h.LimitUp-1e-4 {
			hitUp = true
		}
		if !hitUp {
			continue
		}

		peak := last
		if h.IntradayHigh != nil && *h.IntradayHigh > peak {
			peak = *h.IntradayHigh
		} else if h.LimitUp != nil && *h.LimitUp > peak {
			peak = *h.LimitUp
		}
		if peak <= 0 {
			continue
		}
		dropFromHigh := (peak - last) / peak
		tianDiBan := h.LimitDown != nil && *h.LimitDown > 0 && last <= (*h.LimitDown)*1.02

		if dropFromHigh >= cfg.BrokenBoardDropFromHighPct-1e-9 || tianDiBan {
			st.Status = PlaybookTriggered
			st.Severity = SeverityCritical
			st.TriggeredSymbols = append(st.TriggeredSymbols, h.Symbol)
			t1Locked := h.Quantity - h.Available
			if t1Locked < 0 {
				t1Locked = 0
			}
			st.Reasons = append(st.Reasons, fmt.Sprintf("%s 涨停炸板回撤 %.2f%%（可卖 %d 股，T+1 锁仓 %d 股）", h.Symbol, dropFromHigh*100, h.Available, t1Locked))

			if h.Available > 0 {
				avail := h.Available
				st.Actions = append(st.Actions, PlaybookAction{
					Code:            "IMMEDIATE_SELL_AVAILABLE",
					TargetSymbol:    h.Symbol,
					Direction:       "sell",
					SuggestedShares: &avail,
					OrderType:       "best5_cancel",
					Mandatory:       true,
					ScheduleWindow:  "IMMEDIATE",
					Description:     fmt.Sprintf("立即在价格笼子内以五档即成剩撤清空可卖仓位 %d 股", avail),
				})
			}
			if t1Locked > 0 {
				locked := t1Locked
				st.Actions = append(st.Actions, PlaybookAction{
					Code:            "GENERATE_NEXT_DAY_0920_STOP_PLAN",
					TargetSymbol:    h.Symbol,
					Direction:       "sell",
					SuggestedShares: &locked,
					OrderType:       "call_auction_0920",
					Mandatory:       true,
					ScheduleWindow:  "NEXT_DAY_09:20",
					Description:     fmt.Sprintf("因 T+1 锁仓 %d 股当日不可卖，已自动生成次日 09:20 集合竞价无条件止损预案", locked),
				})
			}
			st.Actions = append(st.Actions, PlaybookAction{
				Code:           "BLOCK_REENTRY_SAME_DAY",
				TargetSymbol:   h.Symbol,
				Direction:      "block_buy",
				Mandatory:      true,
				ScheduleWindow: "IMMEDIATE",
				Description:    "当日严禁回补或加仓炸板天地板标的",
			})
			continue
		}

		sealCollapse := h.SealDropRatio10s != nil && *h.SealDropRatio10s >= 0.70
		if (dropFromHigh >= cfg.BrokenBoardArmDropPct || sealCollapse) && st.Status != PlaybookTriggered {
			st.Status = PlaybookArmed
			st.Severity = SeverityWarning
			st.TriggeredSymbols = append(st.TriggeredSymbols, h.Symbol)
			st.Reasons = append(st.Reasons, fmt.Sprintf("%s 涨停封单骤降或炸板回撤 %.2f%%，已进入天地板警戒", h.Symbol, dropFromHigh*100))
		}
	}
	return st
}

// evalPB3SevereAnomalyTrim 评估 3 号剧本：逼近 10日+100% / 30日+200% 严重异动停牌线。
func evalPB3SevereAnomalyTrim(holdings []PlaybookHoldingState, cfg PlaybookConfig, now time.Time) PlaybookState {
	st := PlaybookState{Status: PlaybookStandby, Severity: SeverityInfo}
	sh := now.In(tradecal.Shanghai())
	inLateSession := sh.Hour()*60+sh.Minute() >= 14*60+30

	for _, h := range holdings {
		if h.Quantity <= 0 {
			continue
		}
		// 优先使用显式 reg_next_up_headroom_pct；若缺失则由 10d/30d 累计偏离估算剩余空间
		var headroom *float64
		if h.RegNextUpHeadroomPct != nil {
			v := *h.RegNextUpHeadroomPct
			headroom = &v
		} else {
			if h.CumReturn10DPct != nil {
				rem := 100.0 - *h.CumReturn10DPct
				headroom = &rem
			}
			if h.CumReturn30DPct != nil {
				rem30 := 200.0 - *h.CumReturn30DPct
				if headroom == nil || rem30 < *headroom {
					headroom = &rem30
				}
			}
		}
		if headroom == nil {
			st.SevereAnomalyHeadroom = append(st.SevereAnomalyHeadroom, SevereAnomalyHeadroomItem{
				Symbol:          h.Symbol,
				CumReturn10DPct: cloneFloat64Ptr(h.CumReturn10DPct),
				CumReturn30DPct: cloneFloat64Ptr(h.CumReturn30DPct),
				Status:          "unverified",
			})
			continue
		}

		item := SevereAnomalyHeadroomItem{
			Symbol:               h.Symbol,
			CumReturn10DPct:      cloneFloat64Ptr(h.CumReturn10DPct),
			CumReturn30DPct:      cloneFloat64Ptr(h.CumReturn30DPct),
			RegNextUpHeadroomPct: cloneFloat64Ptr(headroom),
			Status:               "safe",
		}

		if *headroom < cfg.SevereAnomalyTriggerHeadPct {
			item.Status = "triggered"
			st.Status = PlaybookTriggered
			st.Severity = SeverityHigh
			st.TriggeredSymbols = append(st.TriggeredSymbols, h.Symbol)
			st.Reasons = append(st.Reasons, fmt.Sprintf("%s 距交易所严重异动停牌线仅余 %.2f%%（< %.1f%%）", h.Symbol, *headroom, cfg.SevereAnomalyTriggerHeadPct))

			st.Actions = append(st.Actions, PlaybookAction{
				Code:           "BLOCK_NEW_BUY",
				TargetSymbol:   h.Symbol,
				Direction:      "block_buy",
				Mandatory:      true,
				ScheduleWindow: "IMMEDIATE",
				Description:    "硬排雷 Veto：距严重异动停牌线不足 4%，禁止新增买入",
			})
			if h.Available > 0 {
				rawTrim := int(math.Floor(float64(h.Available) * cfg.SevereAnomalyTrimRatio))
				trimShares, err := ashare.RoundBuy(h.Symbol, rawTrim)
				if err != nil || trimShares <= 0 {
					trimShares = h.Available
				}
				item.TrimShares = trimShares
				win := "LATE_SESSION_14:30"
				if inLateSession {
					win = "IMMEDIATE"
				}
				st.Actions = append(st.Actions, PlaybookAction{
					Code:            "LATE_SESSION_AUTO_TRIM_50PCT",
					TargetSymbol:    h.Symbol,
					Direction:       "sell",
					SuggestedShares: &trimShares,
					OrderType:       "cage_clamped",
					Mandatory:       true,
					ScheduleWindow:  win,
					Description:     fmt.Sprintf("尾盘自动减仓 50%%（%d 股），防范触线停牌关小黑屋流动性风险", trimShares),
				})
			}
		} else if *headroom < cfg.SevereAnomalyArmHeadPct {
			item.Status = "armed"
			if st.Status != PlaybookTriggered {
				st.Status = PlaybookArmed
				st.Severity = SeverityWarning
				st.TriggeredSymbols = append(st.TriggeredSymbols, h.Symbol)
				st.Reasons = append(st.Reasons, fmt.Sprintf("%s 距严重异动停牌线剩余 %.2f%%（< %.1f%%），进入异动警戒", h.Symbol, *headroom, cfg.SevereAnomalyArmHeadPct))
			}
		}
		st.SevereAnomalyHeadroom = append(st.SevereAnomalyHeadroom, item)
	}
	sort.SliceStable(st.SevereAnomalyHeadroom, func(i, j int) bool {
		a, b := st.SevereAnomalyHeadroom[i], st.SevereAnomalyHeadroom[j]
		if a.RegNextUpHeadroomPct == nil && b.RegNextUpHeadroomPct == nil {
			return a.Symbol < b.Symbol
		}
		if a.RegNextUpHeadroomPct == nil {
			return false
		}
		if b.RegNextUpHeadroomPct == nil {
			return true
		}
		if *a.RegNextUpHeadroomPct != *b.RegNextUpHeadroomPct {
			return *a.RegNextUpHeadroomPct < *b.RegNextUpHeadroomPct
		}
		return a.Symbol < b.Symbol
	})
	return st
}

// evalPB4CorpActionMinefield 评估 4 号剧本：公司行动与制度暗礁雷区（复用 pkg/risk 避雷器规则）。
func evalPB4CorpActionMinefield(holdings []PlaybookHoldingState, watch []risk.CorporateActionInfo, cfg PlaybookConfig, now time.Time) PlaybookState {
	st := PlaybookState{Status: PlaybookStandby, Severity: SeverityInfo}
	guard := risk.NewCorporateActionGuard(cfg.CorpAction)

	allInfos := make([]risk.CorporateActionInfo, 0, len(holdings)+len(watch))
	holdingMap := make(map[string]PlaybookHoldingState, len(holdings))
	for _, h := range holdings {
		if h.Quantity > 0 {
			holdingMap[h.Symbol] = h
		}
		if h.CorpAction != nil {
			info := *h.CorpAction
			if info.Symbol == "" {
				info.Symbol = h.Symbol
			}
			allInfos = append(allInfos, info)
		}
	}
	allInfos = append(allInfos, watch...)
	guard.ReplaceAll(allInfos)

	seenSym := map[string]bool{}
	addSym := func(sym string) {
		if !seenSym[sym] {
			seenSym[sym] = true
			st.TriggeredSymbols = append(st.TriggeredSymbols, sym)
		}
	}

	// 1. 扫描所有持仓标的
	for _, h := range holdings {
		if h.Quantity <= 0 || h.CorpAction == nil {
			continue
		}
		alerts := guard.CheckHolding(risk.Holding{Symbol: h.Symbol, Quantity: h.Quantity, Available: h.Available}, now)
		for _, a := range alerts {
			addSym(h.Symbol)
			switch a.Action {
			case risk.CorpActionForceExit:
				st.Status = PlaybookTriggered
				st.Severity = SeverityCritical
				st.Reasons = append(st.Reasons, fmt.Sprintf("%s [%s]: %s", h.Symbol, a.Reason, a.Message))
				avail := h.Available
				st.Actions = append(st.Actions,
					PlaybookAction{
						Code:            "FORCE_EXIT_BEFORE_1430",
						TargetSymbol:    h.Symbol,
						Direction:       "sell",
						SuggestedShares: intPtrIfPos(avail),
						OrderType:       "cage_clamped",
						Mandatory:       true,
						ScheduleWindow:  "BEFORE_14:30",
						Description:     a.Message,
					},
					PlaybookAction{
						Code:           "BLACKLIST_BUY_SYMBOL",
						TargetSymbol:   h.Symbol,
						Direction:      "block_buy",
						Mandatory:      true,
						ScheduleWindow: "IMMEDIATE",
						Description:    fmt.Sprintf("禁止买入雷区标的 %s（%s）", h.Symbol, a.Reason),
					},
				)
			case risk.CorpActionBlockBuy:
				st.Status = PlaybookTriggered
				if severityRank(SeverityHigh) > severityRank(st.Severity) {
					st.Severity = SeverityHigh
				}
				st.Reasons = append(st.Reasons, fmt.Sprintf("%s [%s]: %s", h.Symbol, a.Reason, a.Message))
				st.Actions = append(st.Actions, PlaybookAction{
					Code:           "BLACKLIST_BUY_SYMBOL",
					TargetSymbol:   h.Symbol,
					Direction:      "block_buy",
					Mandatory:      true,
					ScheduleWindow: "IMMEDIATE",
					Description:    a.Message,
				})
			case risk.CorpActionWarn:
				if st.Status == PlaybookStandby {
					st.Status = PlaybookArmed
					st.Severity = SeverityWarning
				}
				st.Reasons = append(st.Reasons, fmt.Sprintf("%s [%s]: %s", h.Symbol, a.Reason, a.Message))
			}
		}
	}

	// 2. 扫描观察池/候选标的的盘前买入拦截
	for _, info := range watch {
		price := 0.0
		if info.CurrentPrice != nil {
			price = *info.CurrentPrice
		}
		shortTerm := 5
		dec := guard.CheckPreTrade(risk.CorpActionCheckInput{
			Symbol:           info.Symbol,
			Side:             risk.Buy,
			Price:            price,
			Low10D:           info.Low10D,
			ExpectedHoldDays: &shortTerm,
			Now:              now,
		})
		if !dec.Allowed {
			addSym(info.Symbol)
			if dec.Reason == risk.CorpActionUnverified {
				if st.Status == PlaybookStandby {
					st.Status = PlaybookDegradedUnverified
					st.Severity = SeverityWarning
				}
				st.Reasons = append(st.Reasons, fmt.Sprintf("%s 公司行动数据未核验（Fail-Closed 禁买）", info.Symbol))
				st.Actions = append(st.Actions, PlaybookAction{
					Code:           "REQUIRE_PREOPEN_0830_VERIFICATION",
					TargetSymbol:   info.Symbol,
					Direction:      "block_buy",
					Mandatory:      true,
					ScheduleWindow: "PREOPEN_08:30",
					Description:    dec.Message,
				})
			} else {
				st.Status = PlaybookTriggered
				if severityRank(SeverityHigh) > severityRank(st.Severity) {
					st.Severity = SeverityHigh
				}
				st.Reasons = append(st.Reasons, fmt.Sprintf("%s [%s]: %s", info.Symbol, dec.Reason, dec.Message))
				st.Actions = append(st.Actions, PlaybookAction{
					Code:           "BLACKLIST_BUY_SYMBOL",
					TargetSymbol:   info.Symbol,
					Direction:      "block_buy",
					Mandatory:      true,
					ScheduleWindow: "IMMEDIATE",
					Description:    dec.Message,
				})
			}
		}
	}
	return st
}

// evalPB5MicrocapLiquidityCrash 评估 5 号剧本：系统性微盘流动性踩踏（直接联动有状态 *risk.CrisisLiquidityGuard）。
func evalPB5MicrocapLiquidityCrash(cs risk.CrisisState, m *risk.CrisisMetrics, cfg PlaybookConfig, _ time.Time) PlaybookState {
	st := PlaybookState{Status: PlaybookStandby, Severity: SeverityInfo}

	if cs.Tier >= risk.CrisisLv1 {
		st.Status = PlaybookTriggered
		st.Reasons = append(st.Reasons, cs.Triggers...)
		if len(st.Reasons) == 0 {
			st.Reasons = append(st.Reasons, fmt.Sprintf("R17 %s 锁定生效中（盘中不可放松，需双日收盘右侧恢复）", cs.Tier.String()))
		}
		effCap := cs.EffectiveMaxPos
		if effCap <= 0 || effCap > cs.Tier.PositionCapWith(cfg.Crisis) {
			effCap = cs.Tier.PositionCapWith(cfg.Crisis)
		}

		switch cs.Tier {
		case risk.CrisisLv1:
			st.Severity = SeverityHigh
		case risk.CrisisLv2:
			st.Severity = SeverityCritical
		default:
			st.Severity = SeverityEmergency
		}

		st.Actions = append(st.Actions,
			PlaybookAction{
				Code:           "APPLY_R17_POSITION_CAP",
				Direction:      "reduce_exposure",
				Mandatory:      true,
				ScheduleWindow: "IMMEDIATE",
				Description:    fmt.Sprintf("触发 R17 %s：权益总仓上限锁定至 %.0f%%", cs.Tier.String(), effCap*100),
			},
			PlaybookAction{
				Code:           "HALT_SATELLITE_SHORT_ENTRIES",
				Direction:      "block_buy",
				Mandatory:      true,
				ScheduleWindow: "IMMEDIATE",
				Description:    "暂停全部超短线卫星策略开仓",
			},
			PlaybookAction{
				Code:           "ENFORCE_RIGHT_SIDE_RECOVERY",
				Direction:      "policy_lock",
				Mandatory:      true,
				ScheduleWindow: "POST_CLOSE",
				Description:    "锁定右侧恢复规则：须连续 2 个收盘日跌停<15家且全市场中位数收红，才允许按 +20%/日阶梯恢复",
			},
		)
		if cs.Tier >= risk.CrisisLv2 {
			st.Actions = append(st.Actions, PlaybookAction{
				Code:           "BAN_MICROCAP_ENTRIES",
				Direction:      "block_buy",
				Mandatory:      true,
				ScheduleWindow: "IMMEDIATE",
				Description:    "R17 Lv2+：禁止微盘及高波动小盘买入，仅允许大中盘或防御资产",
			})
		}
		if cs.Tier >= risk.CrisisLv3 {
			st.Actions = append(st.Actions, PlaybookAction{
				Code:           "ROTATE_TO_BOND_GOLD_CASH_REPO",
				Direction:      "rotate_defense",
				Mandatory:      true,
				ScheduleWindow: "IMMEDIATE",
				Description:    "R17 Lv3 极危防御：停止全部权益新开仓，释放资金转入 30Y 国债 / 黄金 ETF / 尾盘国债逆回购",
			})
		}
		return st
	}

	// 右侧恢复爬坡阶段（如 EffectiveMaxPos = 0.80，尚未完全恢复至 1.00）
	if cs.EffectiveMaxPos > 0 && cs.EffectiveMaxPos < 1.0-1e-9 {
		st.Status = PlaybookArmed
		st.Severity = SeverityWarning
		st.Reasons = append(st.Reasons, fmt.Sprintf("R17 右侧阶梯恢复中：当前总仓上限 %.0f%%（连续健康日 %d）", cs.EffectiveMaxPos*100, cs.ConsecutiveHealthyDays))
		st.Actions = append(st.Actions,
			PlaybookAction{
				Code:           "APPLY_R17_POSITION_CAP",
				Direction:      "reduce_exposure",
				Mandatory:      true,
				ScheduleWindow: "IMMEDIATE",
				Description:    fmt.Sprintf("R17 右侧恢复节流：权益总仓上限 %.0f%%", cs.EffectiveMaxPos*100),
			},
			PlaybookAction{
				Code:           "ENFORCE_RIGHT_SIDE_RECOVERY",
				Direction:      "policy_lock",
				Mandatory:      true,
				ScheduleWindow: "POST_CLOSE",
				Description:    "继续执行收盘双日右侧阶梯恢复直至 100%",
			},
		)
		return st
	}

	if m == nil {
		return st
	}

	// 警戒带检查（尚未到 R17 Lv1，但逼近踩踏阈值）
	var armReasons []string
	if m.LimitDownCount != nil && *m.LimitDownCount >= 30 {
		armReasons = append(armReasons, fmt.Sprintf("全市场跌停 %d 家（警戒线 30 / 触发线 %d）", *m.LimitDownCount, cfg.Crisis.LimitDownThreshold))
	}
	if m.MicroVsCSI300Excess3D != nil && *m.MicroVsCSI300Excess3D <= -0.04 {
		armReasons = append(armReasons, fmt.Sprintf("微盘3日超额 %.2f%%（警戒线 -4.0%%）", *m.MicroVsCSI300Excess3D*100))
	}
	if m.FuturesAnnualizedDiscount != nil && *m.FuturesAnnualizedDiscount > 0.10 {
		armReasons = append(armReasons, fmt.Sprintf("股指期货年化贴水 %.2f%%（警戒线 10%%）", *m.FuturesAnnualizedDiscount*100))
	}
	if m.PortfolioDTL != nil && *m.PortfolioDTL >= 2.0 {
		armReasons = append(armReasons, fmt.Sprintf("组合变现天数 DTL=%.2f 天（警戒线 2.0 天）", *m.PortfolioDTL))
	}
	if len(armReasons) > 0 {
		st.Status = PlaybookArmed
		st.Severity = SeverityWarning
		st.Reasons = armReasons
	}
	return st
}

// evalPB6BrokerDisconnectGhostOrder 评估 6 号剧本：券商断线 / 幽灵单 / 价格笼子废单自愈。
func evalPB6BrokerDisconnectGhostOrder(b *PlaybookBrokerHealth, cfg PlaybookConfig, _ time.Time) PlaybookState {
	st := PlaybookState{Status: PlaybookStandby, Severity: SeverityInfo}
	if b == nil {
		return st
	}

	disconnected := b.Connected != nil && !*b.Connected
	heartbeatFail := b.HeartbeatLagSec != nil && *b.HeartbeatLagSec >= cfg.BrokerHeartbeatLagFailSec
	cashMismatch := b.CashDeltaCNY != nil && math.Abs(*b.CashDeltaCNY) > CashDeltaToleranceCNY
	reconcileFail := b.OpenHalted || b.GhostOrderCount > 0 || b.PositionDiffCount > 0 || cashMismatch
	unknownOrders := b.TransportUnknownOrders > 0
	cageStorm := b.PriceCageRejectCount >= cfg.PriceCageRejectTriggerCount

	if disconnected || heartbeatFail || reconcileFail || unknownOrders || cageStorm {
		st.Status = PlaybookTriggered
		st.Severity = SeverityCritical
		if disconnected || b.GhostOrderCount > 0 || unknownOrders {
			st.Severity = SeverityEmergency
		}

		if disconnected {
			st.Reasons = append(st.Reasons, fmt.Sprintf("券商通道 %s 已断线", b.Channel))
		}
		if heartbeatFail {
			st.Reasons = append(st.Reasons, fmt.Sprintf("券商心跳滞后 %ds >= %ds", *b.HeartbeatLagSec, cfg.BrokerHeartbeatLagFailSec))
		}
		if b.GhostOrderCount > 0 {
			st.Reasons = append(st.Reasons, fmt.Sprintf("三方对账检出 %d 笔幽灵单", b.GhostOrderCount))
		}
		if b.PositionDiffCount > 0 {
			st.Reasons = append(st.Reasons, fmt.Sprintf("三方对账检出 %d 项持仓差异", b.PositionDiffCount))
		}
		if cashMismatch {
			st.Reasons = append(st.Reasons, fmt.Sprintf("三方对账资金差异 %.4f 元 > %.2f 元", math.Abs(*b.CashDeltaCNY), CashDeltaToleranceCNY))
		}
		if b.OpenHalted {
			reason := b.HaltReason
			if reason == "" {
				reason = "账户处于 OpenHalted 阻断状态"
			}
			st.Reasons = append(st.Reasons, reason)
		}
		if unknownOrders {
			st.Reasons = append(st.Reasons, fmt.Sprintf("存在 %d 笔 transport_unknown 状态未明委托", b.TransportUnknownOrders))
		}
		if cageStorm {
			st.Reasons = append(st.Reasons, fmt.Sprintf("价格笼子连续废单 %d 次 >= %d", b.PriceCageRejectCount, cfg.PriceCageRejectTriggerCount))
		}

		st.Actions = append(st.Actions, PlaybookAction{
			Code:           "HALT_NEW_OPEN_ORDERS",
			Direction:      "halt_open",
			Mandatory:      true,
			ScheduleWindow: "IMMEDIATE",
			Description:    "立即置 OpenHalted=true，阻断一切新开仓委托直至三方对账平账并经人工确认",
		})
		if unknownOrders || disconnected {
			st.Actions = append(st.Actions, PlaybookAction{
				Code:           "FORBID_BLIND_RESUBMIT_UNKNOWN_ORDERS",
				Direction:      "policy_lock",
				Mandatory:      true,
				ScheduleWindow: "IMMEDIATE",
				Description:    "严禁盲目重发 transport_unknown 委托，须先查柜台回执确认终态防双倍成交",
			})
		}
		if disconnected || reconcileFail || unknownOrders {
			st.Actions = append(st.Actions, PlaybookAction{
				Code:           "TRIGGER_THREE_WAY_RECONCILE",
				Direction:      "reconcile",
				Mandatory:      true,
				ScheduleWindow: "IMMEDIATE",
				Description:    "拉起本地账本 ↔ 柜台持仓/资金 ↔ 活动委托/成交三方对账守护",
			})
		}
		if cageStorm {
			st.Actions = append(st.Actions, PlaybookAction{
				Code:           "SWITCH_TO_CAGE_CLAMPED_EXECUTION",
				Direction:      "reconfigure_ems",
				OrderType:      "cage_clamped",
				Mandatory:      true,
				ScheduleWindow: "IMMEDIATE",
				Description:    "强制切换为 ashare.Cage 2% 价格笼子边界钳位报单，杜绝连续废单",
			})
		}
		return st
	}

	// 警戒态检查
	var armReasons []string
	if b.HeartbeatLagSec != nil && *b.HeartbeatLagSec >= cfg.BrokerHeartbeatLagWarnSec {
		armReasons = append(armReasons, fmt.Sprintf("券商心跳延迟升高至 %ds", *b.HeartbeatLagSec))
	}
	if b.PriceCageRejectCount > 0 {
		armReasons = append(armReasons, fmt.Sprintf("出现 %d 次价格笼子废单（警戒）", b.PriceCageRejectCount))
	}
	if b.ReconcileAgeSec != nil && *b.ReconcileAgeSec > 30 {
		armReasons = append(armReasons, fmt.Sprintf("三方对账已滞后 %ds", *b.ReconcileAgeSec))
	}
	if len(armReasons) > 0 {
		st.Status = PlaybookArmed
		st.Severity = SeverityWarning
		st.Reasons = armReasons
	}
	return st
}

func (e *PlaybookEngine) appendAuditLocked(at time.Time, id PlaybookID, prev, next PlaybookStatus, sev PlaybookSeverity, syms, reasons []string, actions []PlaybookAction) {
	e.auditSeq++
	codes := make([]string, 0, len(actions))
	for _, a := range actions {
		codes = append(codes, a.Code)
	}
	summary := strings.Join(reasons, "; ")
	if summary == "" {
		summary = fmt.Sprintf("state transition %s -> %s", prev, next)
	}
	entry := PlaybookAuditLog{
		ID:          e.auditSeq,
		At:          at,
		PlaybookID:  id,
		PrevStatus:  prev,
		NewStatus:   next,
		Severity:    sev,
		Symbols:     append([]string(nil), syms...),
		Summary:     summary,
		ActionCodes: codes,
	}
	e.audits = append(e.audits, entry)
	if len(e.audits) > e.cfg.MaxAuditLogs {
		e.audits = e.audits[len(e.audits)-e.cfg.MaxAuditLogs:]
	}
}

func (e *PlaybookEngine) cloneAuditsLocked() []PlaybookAuditLog {
	out := make([]PlaybookAuditLog, len(e.audits))
	for i, a := range e.audits {
		cp := a
		if len(a.Symbols) > 0 {
			cp.Symbols = append([]string(nil), a.Symbols...)
		}
		if len(a.ActionCodes) > 0 {
			cp.ActionCodes = append([]string(nil), a.ActionCodes...)
		}
		out[i] = cp
	}
	return out
}

func clonePlaybookState(st PlaybookState) PlaybookState {
	if len(st.TriggeredSymbols) > 0 {
		st.TriggeredSymbols = append([]string(nil), st.TriggeredSymbols...)
	}
	if len(st.Reasons) > 0 {
		st.Reasons = append([]string(nil), st.Reasons...)
	}
	if len(st.Actions) > 0 {
		st.Actions = append([]PlaybookAction(nil), st.Actions...)
	}
	if len(st.SevereAnomalyHeadroom) > 0 {
		st.SevereAnomalyHeadroom = cloneHeadroomList(st.SevereAnomalyHeadroom)
	}
	if st.ArmedAt != nil {
		t := *st.ArmedAt
		st.ArmedAt = &t
	}
	if st.TriggeredAt != nil {
		t := *st.TriggeredAt
		st.TriggeredAt = &t
	}
	return st
}

func severityRank(s PlaybookSeverity) int {
	switch s {
	case SeverityInfo:
		return 0
	case SeverityWarning:
		return 1
	case SeverityHigh:
		return 2
	case SeverityCritical:
		return 3
	case SeverityEmergency:
		return 4
	default:
		return 0
	}
}

func intPtrIfPos(v int) *int {
	if v <= 0 {
		return nil
	}
	cp := v
	return &cp
}

func cloneFloat64Ptr(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneHeadroomList(list []SevereAnomalyHeadroomItem) []SevereAnomalyHeadroomItem {
	out := make([]SevereAnomalyHeadroomItem, len(list))
	for i, it := range list {
		out[i] = SevereAnomalyHeadroomItem{
			Symbol:               it.Symbol,
			CumReturn10DPct:      cloneFloat64Ptr(it.CumReturn10DPct),
			CumReturn30DPct:      cloneFloat64Ptr(it.CumReturn30DPct),
			RegNextUpHeadroomPct: cloneFloat64Ptr(it.RegNextUpHeadroomPct),
			TrimShares:           it.TrimShares,
			Status:               it.Status,
		}
	}
	return out
}
