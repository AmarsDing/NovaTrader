package biz

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"server/pkg/ashare"

	"github.com/google/uuid"
)

// AutonomyLevel 是统一 L0–L3 人机协同安全递进分级（综合升级总方案 §1.2.3）。
type AutonomyLevel string

const (
	AutonomyL0 AutonomyLevel = "L0" // 观察镜像：仅产信号与影子单，不下单
	AutonomyL1 AutonomyLevel = "L1" // 领航确认：SIM 自动，LIVE 每笔走人工确认窗
	AutonomyL2 AutonomyLevel = "L2" // 护栏半自动（LIVE 主力）：白名单常态自动，命中 5 大例外闸门交人工裁决
	AutonomyL3 AutonomyLevel = "L3" // 监督全自动：仅限低相关成熟策略（多因子基石/ETF 轮动/尾盘逆回购）受宏观旋钮管控
)

// HITL 5 大例外闸门编码。
const (
	GateGeoPolicyShock  = "G1_GEO_POLICY_SHOCK"
	GateFourDDisagree   = "G2_FOUR_D_DISAGREEMENT"
	GateGreyZoneConf    = "G3_GREY_ZONE_CONFIDENCE"
	GateLargeOrConc     = "G4_LARGE_OR_CONCENTRATED"
	GateLogicInvalid    = "G5_LOGIC_INVALIDATION"
	DefaultHITLTimeout  = 180 * time.Second
	DefaultShockThresh  = 80.0
	DefaultDisagreeMax  = 25.0
	DefaultGreyZoneLow  = 60.0
	DefaultGreyZoneHigh = 75.0
	DefaultLargeOrder   = 200_000.0
	DefaultConcPct      = 0.15
)

// L3WhitelistedStrategies 是允许在 L3 监督全自动下直接放行的成熟低相关策略集合。
var L3WhitelistedStrategies = map[string]bool{
	"multifactor_core": true,
	"etf_rotation":     true,
	"cash_repo":        true,
}

// AutonomyConfig 保存当前协同分级、顶栏宏观总仓位旋钮及 5 大例外闸门阈值。
type AutonomyConfig struct {
	Level                 AutonomyLevel `json:"level"`
	MacroMaxPos           float64       `json:"macro_max_pos"`            // [0.0, 1.0] 宏观仓位上限旋钮
	BannedSectors         []string      `json:"banned_sectors,omitempty"` // 行业软禁买白/黑名单
	GeoPolicyShockThresh  float64       `json:"geo_policy_shock_threshold"`
	DisagreementThreshold float64       `json:"disagreement_threshold"`
	GreyZoneLow           float64       `json:"grey_zone_low"`
	GreyZoneHigh          float64       `json:"grey_zone_high"`
	LargeOrderNotional    float64       `json:"large_order_notional"`
	ConcentratedPosPct    float64       `json:"concentrated_pos_pct"`
	TimeoutSeconds        int           `json:"timeout_seconds"`
	// 审批时可小幅修改的幅度（数量、价格）；nil=默认 20% / 0.5%。放宽要过冷静期，见 hitl_orders.go。
	AdjustVolumePct     *float64   `json:"adjust_volume_pct,omitempty"`
	AdjustPricePct      *float64   `json:"adjust_price_pct,omitempty"`
	PrevAdjustVolumePct *float64   `json:"prev_adjust_volume_pct,omitempty"`
	PrevAdjustPricePct  *float64   `json:"prev_adjust_price_pct,omitempty"`
	AdjustEffectiveAt   *time.Time `json:"adjust_effective_at,omitempty"`
	UpdatedBy           string     `json:"updated_by,omitempty"`
	UpdatedAt           time.Time  `json:"updated_at,omitempty"`
}

// DefaultAutonomyConfig 返回安全默认配置（L1 领航确认，100% 宏观仓位旋钮直通风控，180s 倒计时）。
func DefaultAutonomyConfig() AutonomyConfig {
	return AutonomyConfig{
		Level:                 AutonomyL1,
		MacroMaxPos:           1.0,
		GeoPolicyShockThresh:  DefaultShockThresh,
		DisagreementThreshold: DefaultDisagreeMax,
		GreyZoneLow:           DefaultGreyZoneLow,
		GreyZoneHigh:          DefaultGreyZoneHigh,
		LargeOrderNotional:    DefaultLargeOrder,
		ConcentratedPosPct:    DefaultConcPct,
		TimeoutSeconds:        int(DefaultHITLTimeout / time.Second),
	}
}

func (c AutonomyConfig) normalize() (AutonomyConfig, error) {
	switch c.Level {
	case AutonomyL0, AutonomyL1, AutonomyL2, AutonomyL3:
	default:
		return AutonomyConfig{}, fmt.Errorf("%w: 非法自主等级 %q（仅支持 L0/L1/L2/L3）", ErrInvalid, c.Level)
	}
	if math.IsNaN(c.MacroMaxPos) || math.IsInf(c.MacroMaxPos, 0) || c.MacroMaxPos < 0 || c.MacroMaxPos > 1 {
		return AutonomyConfig{}, fmt.Errorf("%w: 宏观总仓位旋钮必须在 [0, 1] 之间", ErrInvalid)
	}
	if math.IsNaN(c.GeoPolicyShockThresh) || math.IsInf(c.GeoPolicyShockThresh, 0) || c.GeoPolicyShockThresh < 0 || c.GeoPolicyShockThresh > 100 {
		return AutonomyConfig{}, fmt.Errorf("%w: 地缘/政策冲击阈值必须在 [0, 100] 之间", ErrInvalid)
	}
	if c.GeoPolicyShockThresh == 0 {
		c.GeoPolicyShockThresh = DefaultShockThresh
	}
	if math.IsNaN(c.DisagreementThreshold) || math.IsInf(c.DisagreementThreshold, 0) || c.DisagreementThreshold < 0 || c.DisagreementThreshold > 100 {
		return AutonomyConfig{}, fmt.Errorf("%w: 四维分歧阈值必须在 [0, 100] 之间", ErrInvalid)
	}
	if c.DisagreementThreshold == 0 {
		c.DisagreementThreshold = DefaultDisagreeMax
	}
	if math.IsNaN(c.GreyZoneLow) || math.IsInf(c.GreyZoneLow, 0) || math.IsNaN(c.GreyZoneHigh) || math.IsInf(c.GreyZoneHigh, 0) {
		return AutonomyConfig{}, fmt.Errorf("%w: 灰区置信度不能为 NaN/Inf", ErrInvalid)
	}
	if c.GreyZoneLow == 0 && c.GreyZoneHigh == 0 {
		c.GreyZoneLow = DefaultGreyZoneLow
		c.GreyZoneHigh = DefaultGreyZoneHigh
	} else {
		if c.GreyZoneLow == 0 {
			c.GreyZoneLow = DefaultGreyZoneLow
		}
		if c.GreyZoneHigh == 0 {
			c.GreyZoneHigh = DefaultGreyZoneHigh
		}
	}
	if c.GreyZoneLow < 0 || c.GreyZoneHigh > 100 || c.GreyZoneLow >= c.GreyZoneHigh {
		return AutonomyConfig{}, fmt.Errorf("%w: 灰区置信度区间非法 [%.1f, %.1f]（必须满足 0 <= low < high <= 100）", ErrInvalid, c.GreyZoneLow, c.GreyZoneHigh)
	}
	if math.IsNaN(c.LargeOrderNotional) || math.IsInf(c.LargeOrderNotional, 0) || c.LargeOrderNotional < 0 {
		return AutonomyConfig{}, fmt.Errorf("%w: 大额委托阈值不能为负", ErrInvalid)
	}
	if c.LargeOrderNotional == 0 {
		c.LargeOrderNotional = DefaultLargeOrder
	}
	if math.IsNaN(c.ConcentratedPosPct) || math.IsInf(c.ConcentratedPosPct, 0) || c.ConcentratedPosPct < 0 || c.ConcentratedPosPct > 1 {
		return AutonomyConfig{}, fmt.Errorf("%w: 单票集中度阈值必须在 (0, 1] 之间", ErrInvalid)
	}
	if c.ConcentratedPosPct == 0 {
		c.ConcentratedPosPct = DefaultConcPct
	}
	if err := c.normalizeAdjust(); err != nil {
		return AutonomyConfig{}, err
	}
	if c.TimeoutSeconds < 0 {
		return AutonomyConfig{}, fmt.Errorf("%w: 超时倒计时不能为负", ErrInvalid)
	}
	if c.TimeoutSeconds == 0 {
		c.TimeoutSeconds = int(DefaultHITLTimeout / time.Second)
	}
	return c, nil
}

// HITLGateHit 描述单个被触发的例外闸门详情。
type HITLGateHit struct {
	Code      string   `json:"code"`
	Name      string   `json:"name"`
	Detail    string   `json:"detail"`
	Value     *float64 `json:"value,omitempty"`
	Threshold *float64 `json:"threshold,omitempty"`
}

// HITLContext 是提交给 L0-L3 与 L2 5-Gate 闸门评估的完整上下文。
// 所有评分字段均采用可空指针（严格遵守「没取到 ≠ 0」）。
type HITLContext struct {
	TicketID            string   `json:"ticket_id,omitempty"`
	SignalID            string   `json:"signal_id,omitempty"`
	ShadowDecisionID    int      `json:"shadow_decision_id,omitempty"`
	ClientOrderID       string   `json:"client_order_id,omitempty"`
	Account             string   `json:"account"` // SIM / LIVE
	Symbol              string   `json:"symbol"`
	Side                string   `json:"side"`
	Price               float64  `json:"price"`
	Volume              int      `json:"volume"`
	Strategy            string   `json:"strategy"`
	Sector              string   `json:"sector,omitempty"`
	CurrentTotalPosPct  *float64 `json:"current_total_pos_pct,omitempty"`
	PostOrderPosPct     *float64 `json:"post_order_pos_pct,omitempty"`
	SingleStockPosPct   *float64 `json:"single_stock_pos_pct,omitempty"`
	GeoPolicyShockScore *float64 `json:"geo_policy_shock_score,omitempty"` // Gate 1: >= 80
	TechScore           *float64 `json:"tech_score,omitempty"`             // Gate 2: 4D 之一
	NewsScore           *float64 `json:"news_score,omitempty"`             // Gate 2: 4D 之一
	FlowScore           *float64 `json:"flow_score,omitempty"`             // Gate 2: 4D 之一
	GlobalScore         *float64 `json:"global_score,omitempty"`           // Gate 2: 4D 之一
	ConfidenceScore     *float64 `json:"confidence_score,omitempty"`       // Gate 3: 灰区置信度
	LogicInvalidated    bool     `json:"logic_invalidated,omitempty"`      // Gate 5: 逻辑证伪
	InvalidationReason  string   `json:"invalidation_reason,omitempty"`
	PreMortemRedLineHit bool     `json:"pre_mortem_red_line_hit,omitempty"`
}

// HITLTicket 是挂起等待人类裁决的异常工单（默认 180 秒倒计时，超时 Fail-Safe 自动放弃）。
type HITLTicket struct {
	ID               string        `json:"id"`
	Kind             string        `json:"kind,omitempty"` // order=LIVE 待确认委托 / plan=SIM 条件计划
	Bounds           *AdjustBounds `json:"bounds,omitempty"`
	DecidedPrice     *float64      `json:"decided_price,omitempty"`
	OrderStatus      string        `json:"order_status,omitempty"`
	OrderReason      string        `json:"order_reason,omitempty"`
	SignalID         string        `json:"signal_id,omitempty"`
	ShadowDecisionID int           `json:"shadow_decision_id,omitempty"`
	ClientOrderID    string        `json:"client_order_id,omitempty"`
	Account          string        `json:"account"`
	Symbol           string        `json:"symbol"`
	Side             string        `json:"side"`
	Price            float64       `json:"price"`
	OriginalVolume   int           `json:"original_volume"`
	DecidedVolume    int           `json:"decided_volume"`
	Strategy         string        `json:"strategy"`
	AutonomyLevel    AutonomyLevel `json:"autonomy_level"`
	Status           string        `json:"status"` // pending / approved / halved / vetoed / expired_cancelled
	Triggers         []HITLGateHit `json:"triggers"`
	CreatedAt        time.Time     `json:"created_at"`
	ExpiresAt        time.Time     `json:"expires_at"`
	RemainingSeconds int           `json:"remaining_seconds"`
	DecidedBy        string        `json:"decided_by,omitempty"`
	DecisionAction   string        `json:"decision_action,omitempty"`
	ReasonCode       string        `json:"reason_code,omitempty"`
	Note             string        `json:"note,omitempty"`
	DecidedAt        *time.Time    `json:"decided_at,omitempty"`
}

// HITLDecisionOutcome 是 Evaluate 的路由结论。
const (
	HITLOutcomeAutoExecute = "AUTO_EXECUTE"
	HITLOutcomeQueueHITL   = "QUEUE_HITL"
	HITLOutcomeShadowOnly  = "SHADOW_ONLY"
	HITLOutcomeBlocked     = "BLOCKED"
)

// HITLGateResult 汇总一次闸门评估的结论与（若挂起）生成的工单。
type HITLGateResult struct {
	Outcome        string        `json:"outcome"`
	AutonomyLevel  AutonomyLevel `json:"autonomy_level"`
	Reason         string        `json:"reason,omitempty"`
	TriggeredGates []HITLGateHit `json:"triggered_gates,omitempty"`
	Ticket         *HITLTicket   `json:"ticket,omitempty"`
}

// HITLDecideRequest 是人工裁决请求（批准 / 减半仓 / 否决 + 结构化归因标签）。
type HITLDecideRequest struct {
	Action     string  `json:"action"`           // approve / halve / adjust / veto
	Price      float64 `json:"price,omitempty"`  // adjust：改后限价
	Volume     int     `json:"volume,omitempty"` // adjust：改后数量
	Actor      string  `json:"actor"`            // 操作人
	ReasonCode string  `json:"reason_code"`      // 结构化归因码
	Note       string  `json:"note,omitempty"`
}

// OverrideLogEntry 对应 human_override_log 表的领域模型。
// 所有 PnL 字段可空：未到达评估窗或无 shadow_signal 时必须保持 nil（没取到 ≠ 0）。
type OverrideLogEntry struct {
	ID              int            `json:"id,omitempty"`
	TargetType      string         `json:"target_type"` // event / edge / signal / knob
	TargetID        string         `json:"target_id"`
	Actor           string         `json:"actor"`
	Action          string         `json:"action"` // approve / halve / veto / timeout_cancel / calibrate / disable
	ReasonCode      string         `json:"reason_code"`
	BeforeJSON      map[string]any `json:"before_json,omitempty"`
	AfterJSON       map[string]any `json:"after_json,omitempty"`
	ShadowPnlT1     *float64       `json:"shadow_pnl_t1,omitempty"`
	ShadowPnlT5     *float64       `json:"shadow_pnl_t5,omitempty"`
	ShadowPnlT20    *float64       `json:"shadow_pnl_t20,omitempty"`
	ActualPnlT1     *float64       `json:"actual_pnl_t1,omitempty"`
	ActualPnlT5     *float64       `json:"actual_pnl_t5,omitempty"`
	ActualPnlT20    *float64       `json:"actual_pnl_t20,omitempty"`
	OverrideAlphaT5 *float64       `json:"override_alpha_t5,omitempty"`
	Ledger          map[string]any `json:"ledger,omitempty"` // 三条线结算结果，见 override_ledger.go
	LedgerSettledAt *time.Time     `json:"ledger_settled_at,omitempty"`
	CreatedAt       time.Time      `json:"created_at"`
}

// OverrideAlphaFilter 控制 Override Alpha 查询范围。
type OverrideAlphaFilter struct {
	TargetType string
	Actor      string
	ReasonCode string
	Limit      int
}

// OverrideQuadrants 是人机协同四象限统计。
type OverrideQuadrants struct {
	GoodVeto     int `json:"good_veto"`     // 人工否决/减仓且机器原决策亏损
	MissedWinner int `json:"missed_winner"` // 人工否决/减仓但机器原决策盈利
	GoodApprove  int `json:"good_approve"`  // 人工批准且盈利
	BadApprove   int `json:"bad_approve"`   // 人工批准但亏损
}

// OverrideReasonSummary 按归因码汇总干预表现。
type OverrideReasonSummary struct {
	ReasonCode       string   `json:"reason_code"`
	Count            int      `json:"count"`
	EvaluatedCount   int      `json:"evaluated_count"`
	MeanAlphaT5      *float64 `json:"mean_alpha_t5,omitempty"`
	PositiveAlphaCnt int      `json:"positive_alpha_count"`
}

// OverrideAlphaReport 是人机干预超额收益归因报表（严格遵守「没取到 ≠ 0」：
// 当 EvaluatedSamples == 0 时，所有均值/胜率均为 nil 而非 0）。
type OverrideAlphaReport struct {
	TotalOverrides    int                     `json:"total_overrides"`
	EvaluatedSamples  int                     `json:"evaluated_samples"`
	PendingSamples    int                     `json:"pending_samples"`
	MeanOverrideAlpha *float64                `json:"mean_override_alpha_t5,omitempty"`
	CumulativeAlphaT5 *float64                `json:"cumulative_alpha_t5,omitempty"`
	WinRateT5         *float64                `json:"win_rate_t5,omitempty"`
	Quadrants         OverrideQuadrants       `json:"quadrants"`
	ByReasonCode      []OverrideReasonSummary `json:"by_reason_code"`
	Entries           []OverrideLogEntry      `json:"entries"`
}

// OverrideLogStore 持久化 human_override_log 并支持从 shadow_signal 回填影子收益。
type OverrideLogStore interface {
	RecordOverride(ctx context.Context, entry OverrideLogEntry) (int, error)
	ListOverrides(ctx context.Context, filter OverrideAlphaFilter) ([]OverrideLogEntry, error)
	SyncShadowReturns(ctx context.Context) (int, error)
}

// MemOverrideStore 是无数据库单测及降级模式使用的内存 human_override_log 存储。
type MemOverrideStore struct {
	mu      sync.Mutex
	nextID  int
	entries []OverrideLogEntry
	shadows map[int]ShadowReturn
}

// ShadowReturn 表达 shadow_signal 提供的 T+1/T+5 收益快照（未到期为 nil）。
type ShadowReturn struct {
	DecisionID int
	Symbol     string
	RetT1      *float64
	RetT5      *float64
}

func NewMemOverrideStore() *MemOverrideStore {
	return &MemOverrideStore{shadows: map[int]ShadowReturn{}}
}

func (m *MemOverrideStore) PutShadowReturn(s ShadowReturn) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.shadows[s.DecisionID] = s
}

func (m *MemOverrideStore) RecordOverride(_ context.Context, entry OverrideLogEntry) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	entry.ID = m.nextID
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now()
	}
	m.entries = append(m.entries, entry)
	return entry.ID, nil
}

func (m *MemOverrideStore) ListOverrides(_ context.Context, f OverrideAlphaFilter) ([]OverrideLogEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []OverrideLogEntry
	for i := len(m.entries) - 1; i >= 0; i-- {
		e := m.entries[i]
		if f.TargetType != "" && e.TargetType != f.TargetType {
			continue
		}
		if f.Actor != "" && e.Actor != f.Actor {
			continue
		}
		if f.ReasonCode != "" && e.ReasonCode != f.ReasonCode {
			continue
		}
		out = append(out, e)
		if f.Limit > 0 && len(out) >= f.Limit {
			break
		}
	}
	return out, nil
}

func (m *MemOverrideStore) SyncShadowReturns(_ context.Context) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	updated := 0
	for i := range m.entries {
		e := &m.entries[i]
		if e.TargetType != "signal" || e.ShadowPnlT5 != nil {
			continue
		}
		decID := extractShadowDecisionID(e.BeforeJSON)
		if decID <= 0 {
			continue
		}
		sh, ok := m.shadows[decID]
		if !ok {
			continue
		}
		if ApplyShadowReturnToEntry(e, sh.RetT1, sh.RetT5) {
			updated++
		}
	}
	return updated, nil
}

// ApplyShadowReturnToEntry 将 shadow_signal 的真实 T+1/T+5 收益回填至干预记录，
// 并按动作计算人工实际收益与 Override Alpha（actual - shadow）。
// 严守「没取到 ≠ 0」：当 shadow ret 为 nil 时绝不写入 0。
func ApplyShadowReturnToEntry(e *OverrideLogEntry, retT1, retT5 *float64) bool {
	changed := false
	scale := overrideExposureScale(e.Action)
	if before := mapNum(e.BeforeJSON, "volume"); strings.EqualFold(e.Action, "adjust") && before > 0 {
		scale = mapNum(e.AfterJSON, "decided_volume") / before
	}
	if retT1 != nil && e.ShadowPnlT1 == nil {
		s1 := *retT1
		a1 := s1 * scale
		e.ShadowPnlT1 = &s1
		e.ActualPnlT1 = &a1
		changed = true
	}
	if retT5 != nil && e.ShadowPnlT5 == nil {
		s5 := *retT5
		a5 := s5 * scale
		alpha5 := a5 - s5
		e.ShadowPnlT5 = &s5
		e.ActualPnlT5 = &a5
		e.OverrideAlphaT5 = &alpha5
		changed = true
	}
	return changed
}

func overrideExposureScale(action string) float64 {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "veto", "timeout_cancel", "disable":
		return 0.0
	case "halve":
		return 0.5
	case "approve":
		return 1.0
	default:
		return 1.0
	}
}

func extractShadowDecisionID(before map[string]any) int {
	if before == nil {
		return 0
	}
	switch v := before["shadow_decision_id"].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	default:
		return 0
	}
}

// HITLManager 统一管理 L0-L3 协同级别、宏观仓位旋钮、L2 5-Gate 异常队列、
// 180 秒倒计时 Fail-Safe 自动放弃与 Override Alpha 归因。
type HITLManager struct {
	mu      sync.Mutex
	cfg     AutonomyConfig
	tickets map[string]*HITLTicket
	store   OverrideLogStore
	now     func() time.Time
	// restored=false 表示还没有读到（或确认不存在）持久化等级，期间按 L0 执行。
	restored bool
}

func NewHITLManager(store OverrideLogStore, clock func() time.Time) *HITLManager {
	if store == nil {
		store = NewMemOverrideStore()
	}
	if clock == nil {
		clock = time.Now
	}
	return &HITLManager{
		cfg:     DefaultAutonomyConfig(),
		tickets: map[string]*HITLTicket{},
		store:   store,
		now:     clock,
	}
}

const autonomyTargetID = "autonomy"

// autonomyJSON 把整份配置写进审计行：审计行同时是重启恢复的唯一依据。
func autonomyJSON(c AutonomyConfig) map[string]any {
	raw, err := json.Marshal(c)
	if err != nil {
		return nil
	}
	out := map[string]any{}
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

// RestoreAutonomy 从最近一条 knob/autonomy 审计行恢复等级与旋钮。查无记录用默认 L1；
// 读不到或内容损坏时按 L0 停单并返回错误，由调用方重试（没取到 ≠ 用户同意下单）。
func (m *HITLManager) RestoreAutonomy(ctx context.Context) error {
	m.mu.Lock()
	if m.restored {
		m.mu.Unlock()
		return nil
	}
	m.mu.Unlock()
	cfg, err := m.loadAutonomy(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.restored {
		return nil
	}
	if err != nil {
		m.cfg.Level = AutonomyL0
		return err
	}
	m.cfg, m.restored = cfg, true
	return nil
}

func (m *HITLManager) loadAutonomy(ctx context.Context) (AutonomyConfig, error) {
	rows, err := m.store.ListOverrides(ctx, OverrideAlphaFilter{TargetType: "knob", Limit: 50})
	if err != nil {
		return AutonomyConfig{}, err
	}
	for _, row := range rows {
		if row.TargetID != autonomyTargetID {
			continue
		}
		cfg := DefaultAutonomyConfig()
		raw, err := json.Marshal(row.AfterJSON)
		if err != nil {
			return AutonomyConfig{}, err
		}
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return AutonomyConfig{}, err
		}
		cfg.UpdatedBy, cfg.UpdatedAt = row.Actor, row.CreatedAt
		return cfg.normalize()
	}
	return DefaultAutonomyConfig(), nil
}

func (m *HITLManager) GetAutonomy() AutonomyConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.cfg
	if len(m.cfg.BannedSectors) > 0 {
		out.BannedSectors = append([]string{}, m.cfg.BannedSectors...)
	}
	return out
}

// SetAutonomy 更新 L0-L3 等级与宏观仓位旋钮，并将变更先落盘 human_override_log（审计失败 fail-closed 回滚）。
func (m *HITLManager) SetAutonomy(ctx context.Context, next AutonomyConfig, actor, reasonCode string) (AutonomyConfig, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		return AutonomyConfig{}, fmt.Errorf("%w: 变更自主等级与宏观旋钮必须提供操作人", ErrInvalid)
	}
	norm, err := next.normalize()
	if err != nil {
		return AutonomyConfig{}, err
	}
	now := m.now()
	norm.UpdatedBy = actor
	norm.UpdatedAt = now

	m.mu.Lock()
	prev := m.cfg
	m.mu.Unlock()
	norm = applyAdjustCooldown(prev, norm, now)

	if reasonCode == "" {
		reasonCode = "autonomy_knob_update"
	}
	if _, err := m.store.RecordOverride(ctx, OverrideLogEntry{
		TargetType: "knob",
		TargetID:   autonomyTargetID,
		Actor:      actor,
		Action:     "calibrate",
		ReasonCode: reasonCode,
		BeforeJSON: autonomyJSON(prev),
		AfterJSON:  autonomyJSON(norm),
		CreatedAt:  now,
	}); err != nil {
		return AutonomyConfig{}, fmt.Errorf("记录自主等级变更审计失败（已回滚）: %w", err)
	}

	m.mu.Lock()
	m.cfg, m.restored = norm, true
	m.mu.Unlock()
	return norm, nil
}

// EvaluateFiveGates 按配置评估 L2 五大例外闸门，返回所有命中的闸门列表。
// 严守「没取到 ≠ 0」：缺失维度（nil）不伪造为 0。
func EvaluateFiveGates(cfg AutonomyConfig, in HITLContext) []HITLGateHit {
	var hits []HITLGateHit

	// Gate 1: Geo/Policy shock >= 80
	if in.GeoPolicyShockScore != nil && *in.GeoPolicyShockScore >= cfg.GeoPolicyShockThresh {
		val := *in.GeoPolicyShockScore
		thr := cfg.GeoPolicyShockThresh
		hits = append(hits, HITLGateHit{
			Code:      GateGeoPolicyShock,
			Name:      "地缘/政策强冲击",
			Detail:    fmt.Sprintf("冲击评分 %.1f >= %.1f", val, thr),
			Value:     &val,
			Threshold: &thr,
		})
	}

	// Gate 2: 4D disagreement > threshold (range/spread across available 4D dimensions)
	var dims []float64
	for _, p := range []*float64{in.TechScore, in.NewsScore, in.FlowScore, in.GlobalScore} {
		if p != nil && !math.IsNaN(*p) && !math.IsInf(*p, 0) {
			dims = append(dims, *p)
		}
	}
	if len(dims) >= 2 {
		minV, maxV := dims[0], dims[0]
		for _, v := range dims[1:] {
			if v < minV {
				minV = v
			}
			if v > maxV {
				maxV = v
			}
		}
		spread := maxV - minV
		if spread > cfg.DisagreementThreshold {
			thr := cfg.DisagreementThreshold
			hits = append(hits, HITLGateHit{
				Code:      GateFourDDisagree,
				Name:      "四维评分严重分歧",
				Detail:    fmt.Sprintf("四维极差 %.1f > %.1f（min=%.1f max=%.1f）", spread, thr, minV, maxV),
				Value:     &spread,
				Threshold: &thr,
			})
		}
	}

	// Gate 3: Grey-zone confidence [GreyZoneLow, GreyZoneHigh]
	if in.ConfidenceScore != nil {
		conf := *in.ConfidenceScore
		if conf >= cfg.GreyZoneLow && conf <= cfg.GreyZoneHigh {
			thr := cfg.GreyZoneHigh
			hits = append(hits, HITLGateHit{
				Code:      GateGreyZoneConf,
				Name:      "置信度灰区",
				Detail:    fmt.Sprintf("综合置信度 %.1f 落入灰区 [%.1f, %.1f]", conf, cfg.GreyZoneLow, cfg.GreyZoneHigh),
				Value:     &conf,
				Threshold: &thr,
			})
		}
	}

	// Gate 4: Large notional or concentrated single-stock position
	notional := in.Price * float64(in.Volume)
	if notional >= cfg.LargeOrderNotional {
		thr := cfg.LargeOrderNotional
		hits = append(hits, HITLGateHit{
			Code:      GateLargeOrConc,
			Name:      "大额委托",
			Detail:    fmt.Sprintf("委托金额 %.2f 元 >= %.2f 元", notional, thr),
			Value:     &notional,
			Threshold: &thr,
		})
	} else if in.SingleStockPosPct != nil && *in.SingleStockPosPct >= cfg.ConcentratedPosPct {
		val := *in.SingleStockPosPct
		thr := cfg.ConcentratedPosPct
		hits = append(hits, HITLGateHit{
			Code:      GateLargeOrConc,
			Name:      "单票集中度超限",
			Detail:    fmt.Sprintf("单票仓位占比 %.1f%% >= %.1f%%", val*100, thr*100),
			Value:     &val,
			Threshold: &thr,
		})
	}

	// Gate 5: Logic invalidation / pre-mortem red line hit
	if in.LogicInvalidated || in.PreMortemRedLineHit {
		detail := strings.TrimSpace(in.InvalidationReason)
		if detail == "" {
			detail = "触发事前验尸证伪红线或逻辑失效"
		}
		hits = append(hits, HITLGateHit{
			Code:   GateLogicInvalid,
			Name:   "逻辑证伪/事前验尸红线",
			Detail: detail,
		})
	}

	return hits
}

// SubmitForGate 按统一 L0–L3 等级、宏观总仓位旋钮、行业软禁买与 L2 五大例外闸门裁决信号去向。
func (m *HITLManager) SubmitForGate(ctx context.Context, in HITLContext) (HITLGateResult, error) {
	if strings.TrimSpace(in.Symbol) == "" || in.Volume <= 0 || in.Price <= 0 {
		return HITLGateResult{}, fmt.Errorf("%w: HITL 评估请求字段不完整", ErrInvalid)
	}
	m.mu.Lock()
	cfg := m.cfg
	m.mu.Unlock()

	res := HITLGateResult{AutonomyLevel: cfg.Level}

	// 顶层宏观总仓位旋钮与行业软禁买（仅约束买入开仓；卖出保护不受阻断）
	if strings.EqualFold(in.Side, "buy") {
		for _, banned := range cfg.BannedSectors {
			if banned != "" && strings.EqualFold(strings.TrimSpace(banned), strings.TrimSpace(in.Sector)) {
				res.Outcome = HITLOutcomeBlocked
				res.Reason = fmt.Sprintf("行业 %s 已被人工软禁买", in.Sector)
				return res, nil
			}
		}
		if in.PostOrderPosPct != nil && *in.PostOrderPosPct > cfg.MacroMaxPos+1e-9 {
			res.Outcome = HITLOutcomeBlocked
			res.Reason = fmt.Sprintf("触及宏观总仓位旋钮上限（下单后 %.1f%% > 上限 %.1f%%）", *in.PostOrderPosPct*100, cfg.MacroMaxPos*100)
			return res, nil
		}
	}

	switch cfg.Level {
	case AutonomyL0:
		res.Outcome = HITLOutcomeShadowOnly
		res.Reason = "L0 观察镜像模式：仅记录影子信号，不下单"
		return res, nil

	case AutonomyL1:
		if strings.EqualFold(in.Account, "SIM") {
			res.Outcome = HITLOutcomeAutoExecute
			res.Reason = "L1 领航模式：SIM 自动执行"
			return res, nil
		}
		hits := EvaluateFiveGates(cfg, in)
		if len(hits) == 0 {
			hits = []HITLGateHit{{Code: "L1_MANUAL_CONFIRM", Name: "L1 领航人工确认", Detail: "L1 模式下所有 LIVE 委托均须人工确认"}}
		}
		ticket := m.enqueueTicket(cfg, in, hits)
		res.Outcome = HITLOutcomeQueueHITL
		res.TriggeredGates = hits
		res.Ticket = &ticket
		res.Reason = "L1 领航确认：已挂起等待人工裁决"
		return res, nil

	case AutonomyL2:
		hits := EvaluateFiveGates(cfg, in)
		if len(hits) == 0 {
			res.Outcome = HITLOutcomeAutoExecute
			res.Reason = "L2 护栏半自动：未命中例外闸门，直通 R01-R17 风控执行"
			return res, nil
		}
		ticket := m.enqueueTicket(cfg, in, hits)
		res.Outcome = HITLOutcomeQueueHITL
		res.TriggeredGates = hits
		res.Ticket = &ticket
		res.Reason = fmt.Sprintf("L2 例外闸门触发（%d 项），已进入 180 秒人工裁决队列", len(hits))
		return res, nil

	case AutonomyL3:
		if L3WhitelistedStrategies[strings.ToLower(strings.TrimSpace(in.Strategy))] {
			res.Outcome = HITLOutcomeAutoExecute
			res.Reason = "L3 监督全自动：成熟低相关白名单策略在宏观旋钮内自动放行"
			return res, nil
		}
		// 非白名单策略在 L3 下仍需过 L2 5 大例外闸门（Fail-Closed 护栏）
		hits := EvaluateFiveGates(cfg, in)
		if len(hits) == 0 {
			res.Outcome = HITLOutcomeAutoExecute
			res.Reason = "L3 非白名单策略未触发例外闸门，允许自动执行"
			return res, nil
		}
		ticket := m.enqueueTicket(cfg, in, hits)
		res.Outcome = HITLOutcomeQueueHITL
		res.TriggeredGates = hits
		res.Ticket = &ticket
		res.Reason = "L3 非白名单策略触发例外闸门，已挂起等待人工裁决"
		return res, nil
	}

	res.Outcome = HITLOutcomeBlocked
	res.Reason = "未知自主等级，fail-closed 阻断"
	return res, nil
}

func (m *HITLManager) enqueueTicket(cfg AutonomyConfig, in HITLContext, hits []HITLGateHit) HITLTicket {
	now := m.now()
	timeout := time.Duration(cfg.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = DefaultHITLTimeout
	}
	id := strings.TrimSpace(in.TicketID)
	if id == "" {
		id = "hitl-" + uuid.NewString()[:12]
	}
	t := &HITLTicket{
		ID:               id,
		SignalID:         in.SignalID,
		ShadowDecisionID: in.ShadowDecisionID,
		ClientOrderID:    in.ClientOrderID,
		Account:          in.Account,
		Symbol:           in.Symbol,
		Side:             strings.ToLower(strings.TrimSpace(in.Side)),
		Price:            in.Price,
		OriginalVolume:   in.Volume,
		DecidedVolume:    in.Volume,
		Strategy:         in.Strategy,
		AutonomyLevel:    cfg.Level,
		Status:           "pending",
		Triggers:         append([]HITLGateHit{}, hits...),
		CreatedAt:        now,
		ExpiresAt:        now.Add(timeout),
		RemainingSeconds: int(timeout.Seconds()),
	}
	m.mu.Lock()
	m.tickets[id] = t
	m.mu.Unlock()
	return *t
}

// ListPending 返回所有仍在倒计时内的挂起工单（先自动清扫超时工单）。
func (m *HITLManager) ListPending(ctx context.Context) []HITLTicket {
	m.ExpireTimeouts(ctx)
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]HITLTicket, 0, len(m.tickets))
	for _, t := range m.tickets {
		if t.Status != "pending" {
			continue
		}
		cp := *t
		rem := int(math.Ceil(t.ExpiresAt.Sub(now).Seconds()))
		if rem < 0 {
			rem = 0
		}
		cp.RemainingSeconds = rem
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// GetTicket 按 ID 读取工单当前状态（含已裁决/已超时状态）。
func (m *HITLManager) GetTicket(id string) (HITLTicket, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tickets[id]
	if !ok {
		return HITLTicket{}, false
	}
	return *t, true
}

// Decide 执行人工裁决（approve / halve / veto），写入 human_override_log。
// 若已超过 180s 倒计时，Fail-Safe 强制自动放弃并返回 ErrInvalid。
func (m *HITLManager) Decide(ctx context.Context, ticketID string, req HITLDecideRequest) (HITLTicket, error) {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action != "approve" && action != "halve" && action != "veto" {
		return HITLTicket{}, fmt.Errorf("%w: 裁决动作只能是 approve / halve / veto", ErrInvalid)
	}
	actor := strings.TrimSpace(req.Actor)
	if actor == "" {
		return HITLTicket{}, fmt.Errorf("%w: 人工裁决必须填写操作人", ErrInvalid)
	}
	now := m.now()

	var expiredTicket *HITLTicket
	var decidedTicket HITLTicket
	var beforeMap, afterMap map[string]any

	m.mu.Lock()
	t, ok := m.tickets[strings.TrimSpace(ticketID)]
	if !ok {
		m.mu.Unlock()
		return HITLTicket{}, ErrNotFound
	}
	if t.Status != "pending" {
		st := t.Status
		m.mu.Unlock()
		return HITLTicket{}, fmt.Errorf("%w: 工单当前状态为 %s，不可重复裁决", ErrConflict, st)
	}
	if !now.Before(t.ExpiresAt) {
		t.Status = "expired_cancelled"
		t.DecisionAction = "timeout_cancel"
		t.ReasonCode = "hitl_timeout_180s"
		t.RemainingSeconds = 0
		ts := now
		t.DecidedAt = &ts
		cp := *t
		expiredTicket = &cp
		m.mu.Unlock()
		_ = m.recordTicketOverride(ctx, cp, "system/hitl-timeout", "timeout_cancel", "hitl_timeout_180s")
		return HITLTicket{}, fmt.Errorf("%w: 工单 %s 已超 180 秒倒计时，已 Fail-Safe 自动放弃", ErrInvalid, expiredTicket.ID)
	}

	prevTicket := *t
	beforeMap = map[string]any{
		"ticket_id":          t.ID,
		"signal_id":          t.SignalID,
		"shadow_decision_id": t.ShadowDecisionID,
		"symbol":             t.Symbol,
		"side":               t.Side,
		"price":              t.Price,
		"volume":             t.OriginalVolume,
		"triggers":           triggerCodes(t.Triggers),
	}

	switch action {
	case "approve":
		t.Status = "approved"
		t.DecidedVolume = t.OriginalVolume
	case "halve":
		half := t.OriginalVolume / 2
		if t.Side == "buy" {
			if rounded, rerr := ashare.RoundBuy(t.Symbol, half); rerr == nil && rounded > 0 {
				half = rounded
			}
		}
		if half <= 0 {
			t.Status = "vetoed"
			t.DecidedVolume = 0
			action = "veto"
		} else {
			t.Status = "halved"
			t.DecidedVolume = half
		}
	case "veto":
		t.Status = "vetoed"
		t.DecidedVolume = 0
	}
	t.DecidedBy = actor
	t.DecisionAction = action
	t.ReasonCode = strings.TrimSpace(req.ReasonCode)
	t.Note = strings.TrimSpace(req.Note)
	t.RemainingSeconds = 0
	ts := now
	t.DecidedAt = &ts
	decidedTicket = *t
	m.mu.Unlock()

	afterMap = map[string]any{
		"status":         decidedTicket.Status,
		"action":         action,
		"decided_volume": decidedTicket.DecidedVolume,
		"note":           decidedTicket.Note,
	}
	targetID := decidedTicket.SignalID
	if targetID == "" {
		targetID = decidedTicket.ID
	}
	if _, err := m.store.RecordOverride(ctx, OverrideLogEntry{
		TargetType: "signal",
		TargetID:   targetID,
		Actor:      actor,
		Action:     action,
		ReasonCode: decidedTicket.ReasonCode,
		BeforeJSON: beforeMap,
		AfterJSON:  afterMap,
		CreatedAt:  now,
	}); err != nil {
		// 审计落库失败必须回滚工单状态（fail-closed：绝不静默丢弃 human_override_log）
		m.mu.Lock()
		if cur, ok := m.tickets[decidedTicket.ID]; ok {
			*cur = prevTicket
		}
		m.mu.Unlock()
		return HITLTicket{}, fmt.Errorf("记录人工裁决审计失败（已回滚）: %w", err)
	}
	return decidedTicket, nil
}

// ExpireTimeouts 扫描全部挂起工单，对超过 180 秒倒计时的工单执行 Fail-Safe 自动放弃并记账。
func (m *HITLManager) ExpireTimeouts(ctx context.Context) int {
	now := m.now()
	var expired []HITLTicket
	m.mu.Lock()
	for _, t := range m.tickets {
		if t.Status != "pending" || now.Before(t.ExpiresAt) {
			continue
		}
		t.Status = "expired_cancelled"
		t.DecisionAction = "timeout_cancel"
		t.ReasonCode = "hitl_timeout_180s"
		t.RemainingSeconds = 0
		ts := now
		t.DecidedAt = &ts
		expired = append(expired, *t)
	}
	m.mu.Unlock()

	for _, t := range expired {
		_ = m.recordTicketOverride(ctx, t, "system/hitl-timeout", "timeout_cancel", "hitl_timeout_180s")
	}
	return len(expired)
}

func (m *HITLManager) recordTicketOverride(ctx context.Context, t HITLTicket, actor, action, reasonCode string) error {
	targetID := t.SignalID
	if targetID == "" {
		targetID = t.ID
	}
	_, err := m.store.RecordOverride(ctx, OverrideLogEntry{
		TargetType: "signal",
		TargetID:   targetID,
		Actor:      actor,
		Action:     action,
		ReasonCode: reasonCode,
		BeforeJSON: map[string]any{
			"ticket_id":          t.ID,
			"signal_id":          t.SignalID,
			"shadow_decision_id": t.ShadowDecisionID,
			"symbol":             t.Symbol,
			"side":               t.Side,
			"price":              t.Price,
			"volume":             t.OriginalVolume,
			"triggers":           triggerCodes(t.Triggers),
		},
		AfterJSON: map[string]any{
			"status":         t.Status,
			"decided_volume": 0,
		},
		CreatedAt: m.now(),
	})
	return err
}

func triggerCodes(hits []HITLGateHit) []string {
	out := make([]string, 0, len(hits))
	for _, h := range hits {
		out = append(out, h.Code)
	}
	return out
}

// OverrideAlpha 同步最新 shadow_signal 收益并计算人机干预超额收益（Override Alpha）与四象限报表。
func (m *HITLManager) OverrideAlpha(ctx context.Context, filter OverrideAlphaFilter) (OverrideAlphaReport, error) {
	_, _ = m.store.SyncShadowReturns(ctx)
	if filter.Limit <= 0 {
		filter.Limit = 200
	}
	entries, err := m.store.ListOverrides(ctx, filter)
	if err != nil {
		return OverrideAlphaReport{}, err
	}
	report := OverrideAlphaReport{
		TotalOverrides: len(entries),
		Entries:        entries,
	}

	var sumAlpha float64
	winCount := 0
	type reasonAcc struct {
		count     int
		evalCount int
		sumAlpha  float64
		posCount  int
	}
	byReason := map[string]*reasonAcc{}

	for _, e := range entries {
		rc := e.ReasonCode
		if rc == "" {
			rc = "unspecified"
		}
		acc, ok := byReason[rc]
		if !ok {
			acc = &reasonAcc{}
			byReason[rc] = acc
		}
		acc.count++

		if e.OverrideAlphaT5 == nil || e.ShadowPnlT5 == nil {
			report.PendingSamples++
			continue
		}
		alpha := *e.OverrideAlphaT5
		shadow := *e.ShadowPnlT5
		report.EvaluatedSamples++
		sumAlpha += alpha
		if alpha > 0 {
			winCount++
			acc.posCount++
		}
		acc.evalCount++
		acc.sumAlpha += alpha

		switch strings.ToLower(e.Action) {
		case "veto", "halve", "timeout_cancel":
			if shadow < 0 {
				report.Quadrants.GoodVeto++
			} else if shadow > 0 {
				report.Quadrants.MissedWinner++
			}
		case "approve":
			actual := shadow
			if e.ActualPnlT5 != nil {
				actual = *e.ActualPnlT5
			}
			if actual >= 0 {
				report.Quadrants.GoodApprove++
			} else {
				report.Quadrants.BadApprove++
			}
		}
	}

	if report.EvaluatedSamples > 0 {
		mean := sumAlpha / float64(report.EvaluatedSamples)
		cum := sumAlpha
		winRate := float64(winCount) / float64(report.EvaluatedSamples)
		report.MeanOverrideAlpha = &mean
		report.CumulativeAlphaT5 = &cum
		report.WinRateT5 = &winRate
	}

	keys := make([]string, 0, len(byReason))
	for k := range byReason {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		acc := byReason[k]
		row := OverrideReasonSummary{
			ReasonCode:       k,
			Count:            acc.count,
			EvaluatedCount:   acc.evalCount,
			PositiveAlphaCnt: acc.posCount,
		}
		if acc.evalCount > 0 {
			mean := acc.sumAlpha / float64(acc.evalCount)
			row.MeanAlphaT5 = &mean
		}
		report.ByReasonCode = append(report.ByReasonCode, row)
	}
	return report, nil
}
