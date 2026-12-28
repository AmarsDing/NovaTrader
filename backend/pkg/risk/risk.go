// Package risk 是事前风控的纯规则：参数、规则链 R01–R17（含程序化交易自设保守线与危机流动性降仓）、
// 公司行动避雷器、盯盘、Kill Switch 状态和速度计数。
// 这里不访问数据库和网络。risk 服务把内存里的账户、行情拼成 Input 再调用 Check；回测直接调用。
package risk

import (
	"fmt"
	"strings"
	"time"

	"server/pkg/tradecal"
)

// Mode 是运行模式。L0 只看，L1 模拟盘，L2 半自动实盘，L3 全自动实盘（保留，按 L2 处理）。
type Mode int

const (
	L0 Mode = iota
	L1
	L2
	L3
)

func (m Mode) String() string {
	return fmt.Sprintf("L%d", int(m))
}

// ParseMode 接受 L0–L3。
func ParseMode(s string) (Mode, error) {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "L0":
		return L0, nil
	case "L1":
		return L1, nil
	case "L2":
		return L2, nil
	case "L3":
		return L3, nil
	}
	return L0, fmt.Errorf("risk: invalid mode %q", s)
}

type Side string

const (
	Buy  Side = "buy"
	Sell Side = "sell"
)

// Source 是订单来源。watch 是盯盘触发的卖单，和 auto 一样算自动单。
type Source string

const (
	Auto   Source = "auto"
	Watch  Source = "watch"
	Manual Source = "manual"
)

type AccountType string

const (
	SIM  AccountType = "SIM"
	LIVE AccountType = "LIVE"
)

// Order 是待校验的委托。Sector 由信号带入，用于板块集中度。
type Order struct {
	ExpectedConfigRevision *int        `json:"expected_config_revision,omitempty"`
	ClientID               string      `json:"client_order_id"`
	Account                AccountType `json:"account_type"`
	Symbol                 string      `json:"symbol"`
	Side                   Side        `json:"side"`
	Price                  float64     `json:"price"`
	Volume                 int         `json:"volume"`
	Source                 Source      `json:"source"`
	Operator               string      `json:"operator,omitempty"`
	Sector                 string      `json:"sector,omitempty"`

	// 2025.07 R14 合规 / R17 危机降仓 / 公司行动避雷可选元数据（零值完全向后兼容）。
	// IsCancel 为 true 时表示撤单校验（或撤改单），CancelPlacedAt 为原委托挂单时间。
	// ProtectiveStop 为 true 表示保护性止损单，豁免 R14 最小挂单留存时间与撤单率拦截。
	IsCancel       bool       `json:"is_cancel,omitempty"`
	CancelPlacedAt *time.Time `json:"cancel_placed_at,omitempty"`
	ProtectiveStop bool       `json:"protective_stop,omitempty"`
	// StrategyTag 策略类别标签，如 "short_term"/"firstboard"/"leader_relay"/"core_factor"/"etf_rotation"/"bond_repo"。
	StrategyTag string `json:"strategy_tag,omitempty"`
	// ExpectedHoldDays 策略预计持有交易日数；nil 表示未知（严守「没取到 != 0」）。
	ExpectedHoldDays *int `json:"expected_hold_days,omitempty"`
	// MarketCapTier 标的市值/资产分档："large"/"mid"/"small"/"micro"/"bond"/"repo"/"etf"，空串表示未知。
	MarketCapTier string `json:"market_cap_tier,omitempty"`
}

// Quote 是一只股票的最新行情。ListedDays 含上市当日，0 表示不知道。
type Quote struct {
	Symbol     string    `json:"symbol"`
	Last       float64   `json:"last"`
	PrevClose  float64   `json:"prev_close"`
	Bid1       float64   `json:"bid1"`
	Ask1       float64   `json:"ask1"`
	Amount     float64   `json:"amount"`
	PrevAmount float64   `json:"prev_amount"`
	ST         bool      `json:"st"`
	Suspended  bool      `json:"suspended"`
	ListedDays int       `json:"listed_days"`
	Time       time.Time `json:"time"`

	// R14 2025.07 1 分钟量比硬门禁输入（指针语义遵循「没取到 != 0」）：
	// MinuteVolume 最近 1 分钟全市场成交股数；MinuteAmount 最近 1 分钟全市场成交额（元）。
	MinuteVolume *int64   `json:"minute_volume,omitempty"`
	MinuteAmount *float64 `json:"minute_amount,omitempty"`
	// Low10D 近 10 个交易日最低价（元），用于面值退市风险判定；nil 表示未知。
	Low10D *float64 `json:"low_10d,omitempty"`
	// RefMissing 表示证券主数据里没有这只票：ST、上市日期、停牌都未知，false 不能当成「不是 ST」。
	RefMissing bool `json:"ref_missing,omitempty"`
}

// Holding 是一只持仓。Available 已扣除当日买入（T+1），FrozenSell 是在途卖单占用。
type Holding struct {
	Symbol      string  `json:"symbol"`
	Quantity    int     `json:"quantity"`
	Available   int     `json:"available"`
	FrozenSell  int     `json:"frozen_sell"`
	AvgCost     float64 `json:"avg_cost"`
	MarketValue float64 `json:"market_value"`
	Sector      string  `json:"sector,omitempty"`
	StopPrice   float64 `json:"stop_price,omitempty"`
	TakePrice   float64 `json:"take_price,omitempty"`
	HeldDays    int     `json:"held_days"`
	// ExAdjusted 表示账本今天已按除权除息调过股数、成本和止损价，风控不得再折一遍。
	ExAdjusted bool `json:"ex_adjusted,omitempty"`
}

// Sellable 是现在还能再卖的股数。
func (h Holding) Sellable() int {
	n := h.Available - h.FrozenSell
	if n < 0 {
		return 0
	}
	return n
}

// OpenOrder 是柜台上尚未成交的部分。
type OpenOrder struct {
	ClientID string  `json:"client_order_id"`
	Symbol   string  `json:"symbol"`
	Side     Side    `json:"side"`
	Price    float64 `json:"price"`
	Volume   int     `json:"volume"`
	Sector   string  `json:"sector,omitempty"`
}

// Account 是 trade 推来的账户快照。Available 是柜台可用资金，已扣掉在途买单冻结。
type Account struct {
	Type           AccountType        `json:"account_type"`
	Equity         float64            `json:"equity"`
	Available      float64            `json:"available"`
	DayStartEquity float64            `json:"day_start_equity"`
	Holdings       map[string]Holding `json:"holdings"`
	Open           []OpenOrder        `json:"open_orders"`
	AsOf           time.Time          `json:"as_of"`
}

// Reservation 是风控已放行、但账户快照里还看不到的委托。买单占资金（Amount），
// 卖单占可卖股数（Volume，Amount 恒为 0）。Side 为空按买单处理（兼容旧数据）。
type Reservation struct {
	ClientID string    `json:"client_order_id"`
	Symbol   string    `json:"symbol"`
	Sector   string    `json:"sector,omitempty"`
	Amount   float64   `json:"amount"`
	At       time.Time `json:"at"`
	Side     Side      `json:"side,omitempty"`
	Price    float64   `json:"price,omitempty"`
	Volume   int       `json:"volume,omitempty"`
}

// Market 是全市场状态。Phase、PositionScale、BurstRate 来自 M02 情绪截面（PositionScale 为 0 表示没有，
// 按 Params.PhaseScale 查表）。RiskLevel 0 正常到 3 极高。
type Market struct {
	Phase         string    `json:"phase"`
	PositionScale float64   `json:"position_scale,omitempty"`
	RiskLevel     int       `json:"risk_level"`
	IndexChange   float64   `json:"index_change"`
	Index5mChange float64   `json:"index_5m_change"`
	BurstRate     float64   `json:"burst_rate"`
	Time          time.Time `json:"time"`
	// Stale 表示当日没有取到新鲜的市场状态。自动买单在连续交易时段据此拒绝。
	Stale bool `json:"stale,omitempty"`
}

// Counters 是校验时的计数。BuysToday 是当日已放行买单数；LastSecond、Today 是申报加撤单笔数。
// OrdersToday/CancelsToday 与 SymbolMinuteVolume/SymbolMinuteAmount 用于 R14 自设门禁。
type Counters struct {
	BuysToday          int     `json:"buys_today"`
	LastSecond         int     `json:"last_second"`
	Today              int     `json:"today"`
	OrdersToday        int     `json:"orders_today,omitempty"`
	CancelsToday       int     `json:"cancels_today,omitempty"`
	SymbolMinuteVolume int     `json:"symbol_minute_volume,omitempty"`
	SymbolMinuteAmount float64 `json:"symbol_minute_amount,omitempty"`
}

// ProtectionView 是声明式保护规则（R16，借法 freqtrade protections）在校验时刻的
// 可见状态：引擎按信号闭合历史算出 symbol 级锁定（连亏锁/冷却期）后填进 Input，
// 规则链只执行、不推导。Locked 只挡自动买单，卖出与人工单永远放行。
type ProtectionView struct {
	Locked bool      `json:"locked"`
	Until  time.Time `json:"until,omitempty"`
	Reason string    `json:"reason,omitempty"`
}

// Input 是一次校验看到的全部数据，原样写进审计。
type Input struct {
	ConfigRevision int              `json:"config_revision"`
	Now            time.Time        `json:"now"`
	Session        tradecal.Session `json:"session"`
	Mode           Mode             `json:"mode"`
	KillSwitch     bool             `json:"kill_switch"`
	// KillSource、KillMode 是急停来源和急停前的模式，只用来判断行情中断恢复后保护性卖单能否继续。
	KillSource      string               `json:"kill_source,omitempty"`
	KillMode        Mode                 `json:"kill_mode,omitempty"`
	Breaker         string               `json:"breaker,omitempty"`
	Order           Order                `json:"order"`
	Account         Account              `json:"account"`
	Quote           *Quote               `json:"quote,omitempty"`
	Market          Market               `json:"market"`
	Counters        Counters             `json:"counters"`
	Reservations    []Reservation        `json:"reservations,omitempty"`
	Protection      ProtectionView       `json:"protection,omitempty"`
	Crisis          *CrisisState         `json:"crisis,omitempty"`
	CrisisMetrics   *CrisisMetrics       `json:"crisis_metrics,omitempty"`
	CorporateAction *CorporateActionInfo `json:"corporate_action,omitempty"`
}

// Result 是一条规则的结论。Volume 是这条规则之后的数量。
type Result struct {
	Rule   string `json:"rule"`
	Name   string `json:"name"`
	Pass   bool   `json:"pass"`
	Note   string `json:"note,omitempty"`
	Volume int    `json:"volume"`
}

// Decision 是校验结果。拒绝时 Rule、Reason 指向第一条失败的规则。
type Decision struct {
	Approved bool     `json:"approved"`
	Volume   int      `json:"volume"`
	Adjusted bool     `json:"adjusted"`
	Rule     string   `json:"rule,omitempty"`
	Reason   string   `json:"reason,omitempty"`
	Results  []Result `json:"results"`
}
