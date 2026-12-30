// Package biz 是 risk 服务的业务编排：内存账本、规则链调用、盯盘、Kill Switch、熔断锁存。
// 规则本身在 pkg/risk，这里只负责拼输入和维护状态。
package biz

import (
	"context"
	"time"

	"server/pkg/accountstate"
	"server/pkg/risk"

	"github.com/google/wire"
)

var ProviderSet = wire.NewSet(NewEngine, NewAlertCenter)

// Repo 是 data 层提供的持久化。写事件的方法要在同一事务里写 outbox。
type Repo interface {
	LoadAccountSnapshots(ctx context.Context) ([]accountstate.Snapshot, error)
	LoadParams(ctx context.Context) (map[string]string, error)
	// SaveParam 走 pkg/params.Put 生成版本快照，并写一条 kind=param 的 risk_event。
	SaveParam(ctx context.Context, key, value, old, operator string) error
	LastKill(ctx context.Context) (risk.KillState, error)
	LastMode(ctx context.Context) (risk.Mode, bool, error)
	// SaveKill 写 kind=killswitch 事件，并经 outbox 发 sys.killswitch 和 risk.alert。
	SaveKill(ctx context.Context, k risk.KillState, mode risk.Mode) error
	SaveMode(ctx context.Context, mode risk.Mode, operator, reason string) error
	// SaveBreaker 写 kind=breaker 事件，并经 outbox 发 risk.alert。account 为空表示市场类熔断。
	SaveBreaker(ctx context.Context, account risk.AccountType, active bool, reason string) error
	// SaveAlert 写 kind=reject_rate 事件，并经 outbox 发 risk.alert。
	SaveAlert(ctx context.Context, message string) error
	// SaveProtection 写 kind=protection 事件（R16 保护锁定触发留痕），并经 outbox 发 risk.alert。
	SaveProtection(ctx context.Context, account risk.AccountType, symbol, reason string, until time.Time) error
	Report(ctx context.Context, from, to time.Time) (*Report, error)
	// RejectTrend 聚合 [from,to) 内 risk_check：每日校验/拒绝计数 + 窗口按规则拒绝计数。
	RejectTrend(ctx context.Context, from, to time.Time) (*RejectTrend, error)
	// RejectRecords 查窗口内 approved=false 的 risk_check 行：Total 是过滤条件下总数，
	// Items 按 created_at 降序分页（offset/limit 已由 biz 规范化）。
	RejectRecords(ctx context.Context, f RejectRecordFilter) (*RejectRecords, error)
	// RestoreDay 读 from 以来已锁存的账户熔断和已放行的买单数，重启后当日状态不丢。
	RestoreDay(ctx context.Context, from time.Time) (DayState, error)
	// HoldingHistory 读这些持仓的全部成交，以及首笔成交以来的不复权日线。
	HoldingHistory(ctx context.Context, account risk.AccountType, symbols []string) (map[string]HoldingHistory, error)
	// RefData 读 stock_basic 和 day 那天的日线成交额。
	RefData(ctx context.Context, day time.Time) (map[string]RefInfo, error)
	// Blacklist 读 stock_blacklist 在 now 仍有效的代码（expires_at 为空为永久），
	// 返回 Tongdaxin 形式（600000.SH）的集合。M13-T11：R03 判定集 = 本集合 ∪ risk.blacklist 参数集。
	Blacklist(ctx context.Context, now time.Time) (map[string]bool, error)
}

// DayState 是需要跨重启保留的当日状态。
type DayState struct {
	Breakers map[risk.AccountType]string
	Buys     map[risk.AccountType]int
	// Orders 是当日放行过的委托，按时间升序；Cancels 是当日主动撤单数。
	Orders  []ApprovedOrder
	Cancels map[risk.AccountType]int
}

// ApprovedOrder 是审计里一笔放行的委托。Order.Volume 是申报数量，Volume 是放行数量。
type ApprovedOrder struct {
	Order  risk.Order
	Volume int
	At     time.Time
}

// RefInfo 是盘中不变的个股信息。Industry 在信号和持仓没带板块时补上。
type RefInfo struct {
	StatusAsOf time.Time // 名录更新日，只允许当日确认的停牌豁免持仓断流计时
	Industry   string
	ST         bool
	Suspended  bool
	ListDate   time.Time
	PrevAmount float64
	// PrevClose 是 PrevDay 那根日线的不复权收盘价，和今天的交易所前收盘不同即为除权。
	PrevClose float64
	PrevDay   time.Time
}

// Snapshot 是 Redis snap:latest 里的一条快照（M01 写入），只取风控用到的字段。
type Snapshot struct {
	Symbol   string
	Time     time.Time
	AsOf     time.Time
	Stale    bool
	PreClose float64
	Last     float64
	Amount   float64
	Bid1     float64
	Ask1     float64
}

// QuoteSource 读最新快照。
type QuoteSource interface {
	Quotes(ctx context.Context, symbols []string) (map[string]Snapshot, error)
}

// AuditRecord 是一次校验的审计记录。
type AuditRecord struct {
	Decision risk.Decision
	Input    risk.Input
	Latency  time.Duration
}

// Auditor 异步落审计。Submit 不阻塞，队列满时返回 false。
type Auditor interface {
	Submit(rec AuditRecord) bool
}

// Publisher 直接发事件（不经 outbox），用于 risk.exit。
type Publisher interface {
	Publish(ctx context.Context, subject string, payload any) error
}

// Report 是日度风险报告。
type Report struct {
	Checks, Approved, Rejected, Adjusted int
	Rejects                              map[string]int
	P99Latency                           time.Duration
	Events                               []Event
}

// Event 是一条 risk_event。
type Event struct {
	Kind, Mode, Source, Reason, Operator string
	Active                               bool
	At                                   time.Time
}
