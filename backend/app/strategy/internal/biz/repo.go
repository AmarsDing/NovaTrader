package biz

import (
	"context"
	"errors"
	"time"

	"server/pkg/events"
	"server/pkg/rules"
)

// V2 扩展因子与退出上下文键名（补充 pkg/rules/factors.go 尚未声明的策略运行态字段）。
// 严格遵守「没取到 ≠ 0」：键缺失表示未取到，严禁用 0 填充。
const (
	FactorEventDecayedImpact = "event_decayed_impact"
	FactorEventElapsedHours  = "event_elapsed_hours"
	FactorEventHalfLifeHours = "event_half_life_hours"
	FactorEventCAR75P        = "event_car_reached_75p"
	FactorFloatMV            = "float_mv"
	FactorMainNetInflow      = "main_net_inflow"
	FactorOBITop5            = "obi_top5"
	FactorSealDrop10sPct     = "seal_drop_10s_pct"
	FactorBrokenMinutes      = "broken_minutes"
	FactorResealFailed       = "reseal_failed"
	FactorPeakPrice          = "peak_price"
	FactorDrop30sPct         = "drop_30s_pct"
	FactorIndexDrop30sPct    = "index_drop_30s_pct"
	FactorLeaderSealed       = "leader_sealed"
	FactorContagionEntropy   = "contagion_entropy"
	FactorBOCPDProb          = "bocpd_prob"
)

// ErrConflict 表示状态在读取后被别人改过，迁移没有执行。
var ErrConflict = errors.New("strategy: signal status changed concurrently")

// ErrNotFound 表示信号不存在。
var ErrNotFound = errors.New("strategy: signal not found")

// ErrBadRequest 表示入参不合法。
var ErrBadRequest = errors.New("strategy: bad request")

// ErrClosureIdentityGate 标记合同 §1.3 枚举的库存恒等门触发项（账本行脏 /
// FIFO 卖超 / 窗口内 Σ卖≠Σ买 / fills 读取超限截断）。data 读取超限截断时用
// %w 包装返回，core 据此对整 pair loud Errorf + 冷却 10 分钟；其余 facts 读
// 错误（PG 瞬断、页内 5s ctx 超时）是暂态故障，不进门、不冷却。
var ErrClosureIdentityGate = errors.New("strategy: closure inventory identity gate")

// MarketSource 给出某一时刻可见的快照。实现方不能把 asOf 之后的数据放进来。
type MarketSource interface {
	// Universe 返回全市场快照。
	Universe(ctx context.Context, asOf time.Time) ([]rules.Snapshot, error)
	// Snapshots 只返回指定代码的快照，查不到的代码直接略过。
	Snapshots(ctx context.Context, symbols []string, asOf time.Time) ([]rules.Snapshot, error)
	// DailyCloses 返回 [from, to] 内每个交易日的收盘价，键为 2006-01-02。
	DailyCloses(ctx context.Context, symbol string, from, to time.Time) (map[string]float64, error)
}

// SentimentSource 是 M13-T01 接上的 M02 情绪端口：当日情绪阶段。
// ok=false 是显式缺失（源端没取到或未配置），与任一阶段都不同——消费方必须
// 按数据纪律处理：融合系数按 1.0、标记 sentiment_missing，禁止把缺失误认 WARM。
type SentimentSource interface {
	// Stage 返回 asOf 当日最新情绪阶段。
	Stage(ctx context.Context, asOf time.Time) (stage rules.Stage, ok bool, err error)
}

// RegimeOverlaySource 是双轴状态机外盘/系统性冲击 Overlay 轴只读端口（可选）。
// ok=false 表示源端无最新状态快照，消费方保持 Overlay 为空（按 1.0 处理，不编造）。
type RegimeOverlaySource interface {
	Overlay(ctx context.Context, asOf time.Time) (overlay rules.OverlayState, ok bool, err error)
}

// RegRiskSource 是单票监管异动停牌剩余涨幅空间只读端口（可选，对应 M02 /v1/market/reg-risk）。
// headroom 为小数比例（如 0.035 表示 3.5%）；ok=false 表示未取到，严禁用 0 填充。
type RegRiskSource interface {
	RegHeadroom(ctx context.Context, symbol string) (headroom float64, ok bool, err error)
}

// EventImpactSnapshot 承载单票最新活跃事件的衰减冲击与半衰期上下文。
// 指针字段为 nil 表示缺失（「没取到 ≠ 0」）。
type EventImpactSnapshot struct {
	DecayedImpact *float64
	ElapsedHours  *float64
	HalfLifeHours *float64
	CARReached75P *bool
}

// MicroSampler 是可选的盘口高频采样口：扫描间隔内持续喂微结构窗口（10 秒封单骤降、30 秒急跌、OFI）。
type MicroSampler interface {
	SampleMicro(ctx context.Context, symbols []string, asOf time.Time)
}

// EventImpactSource 提供批量单票事件衰减冲击（可选，供盘中快轨与 ExitV2 P4d 使用）。
type EventImpactSource interface {
	EventImpacts(ctx context.Context, symbols []string, asOf time.Time) (map[string]EventImpactSnapshot, error)
}

// NewsSource 是 M13-T01 接上的 M03 情报端口：当日突发利空。
// set 命中的代码当天有生效利空；missing 覆盖的代码是没查成（地址未配置或单只查询
// 失败），这些代码不得按「无利空」推断——空集（确无利空）与未取到严格区分。
type NewsSource interface {
	Negative(ctx context.Context, symbols []string, asOf time.Time) (set map[string]bool, missing map[string]bool, err error)
}

// Fact 是交给 M05 的一条因子。
type Fact struct {
	ID    string
	Label string
	Value float64
	Unit  string
	Text  string
	Dim   string
}

type AnalyzeInput struct {
	Symbol    string
	Name      string
	TraceID   string
	RuleScore float64
	Stage     rules.Stage
	AsOf      time.Time
	Facts     []Fact
}

// AnalyzeOutput 是 M05 的研判结果。Degraded 为真时 Score 不可用；Discarded 为真时这只候选作废。
type AnalyzeOutput struct {
	DecisionID int64
	Score      float64
	Dims       map[string]float64
	Summary    string
	Evidence   []string
	Degraded   bool
	Discarded  bool
	Reason     string
}

// Analyzer 是 M05 的研判端口。返回错误等同于模型不可用。
type Analyzer interface {
	Analyze(ctx context.Context, in AnalyzeInput) (AnalyzeOutput, error)
}

// ParamRepo 读 strategy_config 和当前生效版本。
type ParamRepo interface {
	Values(ctx context.Context) (map[string]string, error)
	// ActiveVersion 没有生效版本时返回 nil, nil。
	ActiveVersion(ctx context.Context) (*int, error)
}

// EnvelopeFunc 在信号写库后生成事件，这样载荷里能带上信号编号。
type EnvelopeFunc func(s *Signal, from Status) (events.Envelope, error)

type SignalRepo interface {
	// Create 在一个事务里写信号、第一条 signal_events 和 outbox。返回信号编号。
	Create(ctx context.Context, s *Signal, env EnvelopeFunc) (int, error)
	// Transition 只在当前状态仍为 from 时改成 to，同一事务写 signal_events 和 outbox。否则返回 ErrConflict。
	Transition(ctx context.Context, id int, from, to Status, reason, actor, traceID string, env EnvelopeFunc, patch *SignalPatch) (*Signal, error)
	Get(ctx context.Context, id int) (*Signal, error)
	// Latest 返回同股同方向最近一条信号，没有时返回 nil, nil。
	Latest(ctx context.Context, book, symbol, side string) (*Signal, error)
	// HasOpen 判断同股同方向是否有非终态信号。
	HasOpen(ctx context.Context, book, symbol, side string) (bool, error)
	// CountBuys 是某交易日已经出过的买入信号数，任何状态都算。
	CountBuys(ctx context.Context, book string, day time.Time) (int, error)
	// Due 返回 valid_until 已过、仍可过期的信号。
	Due(ctx context.Context, now time.Time) ([]*Signal, error)
	// LastDoneBuy 是该股最近一条已成交的买入信号，没有时返回 nil, nil。
	LastDoneBuy(ctx context.Context, book, symbol string) (*Signal, error)
	// List 按编号倒序返回。
	List(ctx context.Context, f SignalFilter) ([]*Signal, error)
	// Events 返回信号的状态变迁流水（BE-02），按发生时间升序；无历史返回空切片。
	Events(ctx context.Context, signalID int) ([]SignalEvent, error)
}

// ClosureProjectionRepo 是闭仓归并的只读投影端口（M06 done→closed 设计合同
// §1.6）：data 层只新增读方法，closed 写入零新增路径——唯一写径仍是
// SignalRepo.Transition 的 ForUpdate + CAS + signal_events + outbox 三件套。
type ClosureProjectionRepo interface {
	// CloseCandidates 返回候选信号编号：status=done ∧ side=buy ∧
	// executed_volume 非空且 > 0 ∧ book 匹配，按 id 升序 keyset 分页。
	CloseCandidates(ctx context.Context, book string, afterID, limit int) ([]int, error)
	// ClosurePairFacts 读取 (book, symbol) 的重放事实：trade_fill 全序账本
	// （超限显式报错不截断）、该 pair 全部候选形态信号行、每候选的未决意图。
	ClosurePairFacts(ctx context.Context, book, symbol string) (*ClosureFacts, error)
}

// SignalFilter 的零值字段不参与过滤。
type SignalFilter struct {
	Book   string
	Day    time.Time
	Status Status
	Side   string
	Limit  int
	// From、To 都非零时按交易日闭区间查，Day 不参与过滤（业务深度方案 E-03）。
	From, To time.Time
	Symbol   string
	Offset   int
}

// CandidateFilter 的零值字段不参与过滤。
type CandidateFilter struct {
	Day   time.Time
	Pool  string
	Stage string
	Limit int
}

// Candidate 是 strategy_candidates 的一行。
type Candidate struct {
	ID         int
	TradeDate  time.Time
	Strategy   string
	VersionID  *int
	Symbol     string
	Name       string
	Pool       string
	Stage      string
	MissReason string
	RuleScore  float64
	AIScore    *float64
	FinalScore *float64
	SignalID   *int
	RefPrice   float64
	RetT1      *float64
	RetT3      *float64
	RetT5      *float64
}

type CandidateRepo interface {
	// Save 按（交易日、模板、代码）写入或更新。已是 selected 的行不会被降级，ref_price 只在首次写入或入选时改。
	Save(ctx context.Context, list []Candidate) error
	// PoolSymbols 返回某交易日某个池里的代码。
	PoolSymbols(ctx context.Context, day time.Time, pool string) ([]string, error)
	// PendingOutcomes 返回 since 之后、today 之前、ret_t5 仍为空的候选。
	PendingOutcomes(ctx context.Context, since, today time.Time) ([]Candidate, error)
	SetOutcome(ctx context.Context, id int, t1, t3, t5 *float64) error
	// List 按最终分、规则分倒序返回。
	List(ctx context.Context, f CandidateFilter) ([]Candidate, error)
	// MissFunnel 聚合 [from, to] 闭区间内每日候选总数与 miss_reason 计数（BE-12），
	// pool 为空聚合全部池；无候选的日期不出现在结果里。
	MissFunnel(ctx context.Context, from, to time.Time, pool string) ([]MissFunnelDayRow, error)
}

type BlacklistRepo interface {
	// Active 返回 now 时仍有效的黑名单代码。
	Active(ctx context.Context, now time.Time) (map[string]bool, error)
	Add(ctx context.Context, symbol, reason, by string, expires *time.Time) error
	Remove(ctx context.Context, symbol string) error
}

// Holding 是一条持仓。
type Holding struct {
	Symbol    string
	Quantity  int
	Available int
	AvgCost   float64
}

type PositionRepo interface {
	Holdings(ctx context.Context, book string) ([]Holding, error)
}
