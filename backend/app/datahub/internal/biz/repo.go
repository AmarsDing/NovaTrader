package biz

import (
	"context"
	"time"

	"server/pkg/events"
	"server/pkg/tradecal"
)

// Ready 是数据集完成事件 md.<domain>.ready 的载荷。仓储在写数据的同一事务里写进 outbox。
type Ready struct {
	Domain    string `json:"domain"`
	TradeDate string `json:"trade_date"`
	Count     int    `json:"count"`
	Source    string `json:"source"`
	Stale     bool   `json:"stale"`
	// Coverage 覆盖率（vibe 双闸语义）；nil = 该域无权威分母，「没取到≠满分」，不冒充 100%。
	Coverage *float64 `json:"coverage,omitempty"`
	// Partial 为真表示有覆盖但不完整（coverage 低于 CompletenessPartial 档，或池型缺席）。
	Partial bool `json:"partial,omitempty"`
	// Prior 是同一数据集此前分批已写入的行数，计入 Count；只在分批落库时使用，不进事件。
	Prior int `json:"-"`
	// SkipVintage 为真时不为每一行另存一份不可变版本（全市场分钟线每天约 160 万行，留版本会撑爆库）。
	SkipVintage bool `json:"-"`
}

// Repo 是 datahub 的持久化端口，由 data 层用 ent 实现。全部写入为 upsert，可重复执行。
type Repo interface {
	UpsertSecurities(ctx context.Context, items []Security, source string, ready Ready) (int, error)
	// UpsertNameChanges 写更名史，并把每只股票前一段名称的截止日接到下一段开始的前一天。
	UpsertNameChanges(ctx context.Context, items []NameChange, source string) (int, error)
	UpsertBars(ctx context.Context, bars []Bar, source string, ready Ready) (int, error)
	UpdateAdjFactors(ctx context.Context, items []AdjFactor, ready Ready) (int, error)
	UpsertLimitPool(ctx context.Context, day time.Time, items []LimitEntry, source string, ready Ready) (int, error)
	UpsertMoneyFlows(ctx context.Context, day time.Time, items []MoneyFlow, source string, ready Ready) (int, error)
	UpsertLhbSeats(ctx context.Context, day time.Time, items []LhbSeat, ready Ready) (int, error)
	// UpsertUnlockPlans 整窗替换 [from, to] 内的解禁计划：窗口内旧行先删再按新批写，
	// 保证源头推迟/取消的批次不再残留。窗口为空时只删不写，视为合法结果。
	UpsertUnlockPlans(ctx context.Context, from, to time.Time, items []UnlockPlan, source string, ready Ready) (int, error)
	// UpsertBlockTrades 落某日大宗交易：PIT append-only 过渡落库（dataset_record，
	// 零迁移；ent 窗口后再补 current 表），同批重采靠 revision_hash 幂等。
	UpsertBlockTrades(ctx context.Context, day time.Time, items []BlockTrade, source string, ready Ready) (int, error)
	UpsertMargins(ctx context.Context, day time.Time, items []Margin, source string, ready Ready) (int, error)
	UpsertMarginMkt(ctx context.Context, day time.Time, items []MarginMkt, source string, ready Ready) (int, error)
	// UpsertReportEstimates 写 report_estimate（info_code+est_year 幂等，PIT 多券商分歧各自成行；
	// 披露列 SetNillable：缺披露保持 NULL，不冒充 0）。
	UpsertReportEstimates(ctx context.Context, items []EstimateRow, source string, ready Ready) (int, error)
	// AppendDailyBasics 追加股本与市值：与同源最近一行内容相同的不写，内容变了另写一行。返回新增行数。
	AppendDailyBasics(ctx context.Context, day time.Time, items []DailyBasic, source string, collectedAt time.Time, ready Ready) (int, error)
	UpsertHsgtTop10(ctx context.Context, day time.Time, items []HsgtTop, source string, ready Ready) (int, error)
	SyncSectors(ctx context.Context, day time.Time, items []Sector, source string, ready Ready) (int, error)
	UpsertFinance(ctx context.Context, items []FinanceItem, source string, ready Ready) (int, error)
	UpsertOverseas(ctx context.Context, items []OverseasQuote, source string, ready Ready) (int, error)
	UpsertMacro(ctx context.Context, items []MacroPoint, source string, ready Ready) (int, error)
	InsertHotRank(ctx context.Context, at time.Time, items []HotItem, source string) (int, error)

	// ActiveSymbols 返回 day 当天已上市、未退市、未停牌的 A 股，完整率的分母。
	ActiveSymbols(ctx context.Context, day time.Time) ([]string, error)
	// DailyBars 读已入库的日线，对账用。
	DailyBars(ctx context.Context, day time.Time, symbols []string) (map[string]Bar, map[string]string, error)
	// PrevAdjBases 返回 day 之前每只股票最近一根日线的收盘与复权因子，推算当日因子用。
	PrevAdjBases(ctx context.Context, day time.Time, symbols []string) (map[string]AdjBase, error)
	// BarSymbols 返回某日某周期已入库的代码，完整率用。
	BarSymbols(ctx context.Context, day time.Time, freq string) ([]string, error)

	SaveIssues(ctx context.Context, issues []Issue) error
	ListIssues(ctx context.Context, day *time.Time, domain string, limit int) ([]StoredIssue, error)
	SaveHealth(ctx context.Context, rows []Health) error
	LoadHealth(ctx context.Context) ([]Health, error)

	Cursor(ctx context.Context, name string) (string, error)
	SetCursor(ctx context.Context, name, value string) error

	CreateBackfill(ctx context.Context, job BackfillJob) (BackfillJob, error)
	UpdateBackfill(ctx context.Context, job BackfillJob) error
	GetBackfill(ctx context.Context, id int) (BackfillJob, error)
	PendingBackfills(ctx context.Context) ([]BackfillJob, error)
	RecentBackfills(ctx context.Context, limit int) ([]BackfillJob, error)
	// ListBackfills 按域/状态/创建时间下界查补办任务（D10 sunk 确认与限频判断用；
	// domain 空=不限域，statuses 空=不限状态）。含已终态任务，与 PendingBackfills 互补。
	ListBackfills(ctx context.Context, domain string, statuses []string, since time.Time) ([]BackfillJob, error)
	// DomainRows 读窗口内已落行数（D10 sunk 确认「真回补」用）。读口没有的域返回错误，
	// 调用方一律视为未确认——「行数未知」绝不冒充 0。
	DomainRows(ctx context.Context, domain string, from, to time.Time) (int, error)

	SaveRaw(ctx context.Context, raw RawRecord) error
	PurgeRaw(ctx context.Context, before time.Time) (int, error)

	// DispatchOutbox 投递 outbox 里未发出的事件。
	DispatchOutbox(ctx context.Context, pub Publisher, limit int) (int, error)
}

// StoredIssue 是已入库的质量问题。
type StoredIssue struct {
	ID int
	Issue
	Hits     int
	LastSeen time.Time
}

// BackfillJob 是补数任务。
type BackfillJob struct {
	ID          int
	Domain      string
	Symbols     []string
	Start       time.Time
	End         time.Time
	Source      string
	Status      string
	Total       int
	Done        int
	Rows        int64
	Error       string
	RequestedBy string
	CreatedAt   time.Time
	StartedAt   *time.Time
	FinishedAt  *time.Time
}

// 补数状态。
const (
	JobPending = "pending"
	JobRunning = "running"
	JobSuccess = "success"
	JobFailed  = "failed"
)

// RawRecord 是一条原始响应。
type RawRecord struct {
	Source  string
	Domain  string
	Request string
	Status  int
	Body    []byte
	At      time.Time
}

// SnapshotMeta 是一轮快照的批次信息，写 Redis snap:meta 并随 market.snapshot 发出。
type SnapshotMeta struct {
	AsOf      time.Time `json:"as_of"`
	Source    string    `json:"source"`
	Count     int       `json:"count"`
	LatencyMs int64     `json:"latency_ms"`
	Seq       int64     `json:"seq"`
	// Stale 为真表示本轮数据不可用于自动决策（M08 拒单闸，不变）。
	Stale bool `json:"stale"`
	// StaleSince 记录 O(1) MarkStale 生效的时刻；读端据此免全量重写判定快照陈旧。
	StaleSince *time.Time `json:"stale_since,omitempty"`
	// GenerationEpoch 快照批次代际号，每次 WriteSnapshots / MarkStale 单调递增。
	GenerationEpoch int64 `json:"generation_epoch,omitempty"`
	// Coverage 相对当日活跃代码的覆盖率；nil = 分母未知（没取到≠满分）。
	Coverage *float64 `json:"coverage,omitempty"`
	// Partial 为真表示覆盖低于 CompletenessPartial 档：可用但不完整，消费方自行降权。
	Partial bool `json:"partial,omitempty"`
}

// SnapshotStore 是 Redis 上的实时数据。
type SnapshotStore interface {
	WriteSnapshots(ctx context.Context, items []Snapshot, meta SnapshotMeta) error
	MarkStale(ctx context.Context, meta SnapshotMeta) error
	Meta(ctx context.Context) (SnapshotMeta, error)
	WriteSectorQuotes(ctx context.Context, items []SectorQuote) error
	WriteIntradayFlows(ctx context.Context, items []IntradayFlow) error
}

// Publisher 发 NATS 事件。*events.Bus 满足该接口。
type Publisher interface {
	Publish(ctx context.Context, env events.Envelope) error
}

func shanghai() *time.Location { return tradecal.Shanghai() }
