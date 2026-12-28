// Package rules 是回测和实盘共用的策略接口。策略不能自己查库。
// 接口见 doc/开发文档/M06-选股与信号/设计文档.md 第 3 节。
package rules

import (
	"context"
	"math"
	"time"
)

// Bar 是一根 K 线。Time 为 K 线所属时间（日线为交易日）。
type Bar struct {
	Time                           time.Time
	Open, High, Low, Close, Amount float64
	Volume                         int64
	// Adj 是把当日原始价换算到快照基准（决策日除权后口径）的系数 k：价格字段 = 原始价 × k。
	// 0 表示未提供，按 1 处理。涨停识别与跨除权日折算止损都靠它还原原始价。
	Adj float64
}

func (b Bar) adj() float64 {
	if isFinite(b.Adj) && b.Adj > 0 {
		return b.Adj
	}
	return 1
}

// px 把复权价还原为当日原始成交价（取整到分）。
func (b Bar) px(v float64) float64 {
	if k := b.adj(); k != 1 {
		return roundCent(v / k)
	}
	return v
}

func roundCent(v float64) float64 { return math.Round(v*100) / 100 }

// Stage 是情绪阶段，取值与 M05 相同。
type Stage string

const (
	StageIce     Stage = "ICE"
	StageRecover Stage = "RECOVER"
	StageWarm    Stage = "WARM"
	StageHot     Stage = "HOT"
	StageFade    Stage = "FADE"
)

// Snapshot 是一只股票在 AsOf 时刻的可见数据。
type Snapshot struct {
	Symbol             string
	Name               string
	ST                 bool
	DelistRisk         bool // 退市/面值退市风险警示
	UnderInvestigation bool // 立案调查/重大违规风险
	Suspended          bool
	ListDate           time.Time
	AsOf               time.Time
	Bars               []Bar // 已收盘的日线，旧 → 新，不含当日
	// PreClose 是行情源给出的当日昨收（除权除息日为除权参考价），涨跌停以它为准。0 表示没取到，回落末根日线收盘。
	PreClose         float64
	Today            *Bar // 当日到 AsOf 为止；盘前为 nil
	Stage            Stage
	Overlay          OverlayState // 外盘与系统性冲击 Overlay 状态（空按 Normal）
	NegativeNews     bool
	LogicInvalidated bool // 逻辑证伪红线命中（供 P0 退出使用）
	// Factors 可选扩展因子字典（换手率/量比/板块涨幅/龙虎榜/筹码/主力净流入/竞价/14 组短线特征/缠波等）。
	// 严格遵守「没取到≠0」：键缺失表示未取到，严禁用 0 填充。
	Factors map[string]float64
	// Shortline 可选强类型短线因子容器（指针字段，nil 表示缺失）。
	Shortline *ShortlineFactors
}

// StageNum 把情绪阶段映射为有序数值（ICE=1, FADE=2, RECOVER=3, WARM=4, HOT=5）；未知或缺失返回 false。
func (s Snapshot) StageNum() (float64, bool) {
	switch s.Stage {
	case StageIce:
		return 1, true
	case StageFade:
		return 2, true
	case StageRecover:
		return 3, true
	case StageWarm:
		return 4, true
	case StageHot:
		return 5, true
	default:
		return 0, false
	}
}

// PrevClose 是当日涨跌幅的基准价：优先行情源昨收（除权日已调整），没取到时用最后一根日线收盘价。
func (s Snapshot) PrevClose() float64 {
	if isFinite(s.PreClose) && s.PreClose > 0 {
		return s.PreClose
	}
	if n := len(s.Bars); n > 0 {
		return s.Bars[n-1].Close
	}
	return 0
}

// Last 是当前价：盘中用当日最新价，盘前用昨收。
func (s Snapshot) Last() float64 {
	if s.Today != nil && s.Today.Close > 0 {
		return s.Today.Close
	}
	return s.PrevClose()
}

// AdjSince 返回把 day 当天的原始价折算到当前口径的系数（10 送 10 后为 0.5）。
// 当日买入恒为 1；窗口内找不到 day 的日线时 ok 为假，调用方不得臆测。
func (s Snapshot) AdjSince(day time.Time) (float64, bool) {
	if day.IsZero() {
		return 1, false
	}
	want := day.In(shanghaiLoc).Format("2006-01-02")
	if !s.AsOf.IsZero() && s.AsOf.In(shanghaiLoc).Format("2006-01-02") == want {
		return 1, true
	}
	for i := len(s.Bars) - 1; i >= 0; i-- {
		if t := s.Bars[i].Time; !t.IsZero() && t.In(shanghaiLoc).Format("2006-01-02") == want {
			return s.Bars[i].adj(), true
		}
	}
	return 1, false
}

// Position 是策略看到的持仓。止损止盈来自买入信号；HoldDays 为买入后经过的交易日数，买入当日为 0。
type Position struct {
	Symbol     string
	Quantity   int
	Available  int
	AvgCost    float64
	StopLoss   float64
	TakeProfit float64
	HoldDays   int
	// Exit 是调用方能给出的出口输入（持仓最高价、均价、封单比、炸板时长等），走 Exit 的策略与实盘 ExitV2 用同一套判据。
	// nil 或其中字段为 nil 表示没取到，对应分支不触发。
	Exit *ExitContext `json:"-"`
}

const (
	SideBuy  = "buy"
	SideSell = "sell"
)

// 卖出原因，写入 trade_signals.exit_kind。
const (
	ExitStopLoss           = "stop_loss"
	ExitBadNews            = "bad_news"
	ExitTakeProfit         = "take_profit"
	ExitSentiment          = "sentiment"
	ExitTime               = "time"
	ExitLogicInvalid       = "logic_invalid"
	ExitBrokenBoardPartial = "broken_board_partial"
	ExitBrokenBoardFull    = "broken_board_full"
	ExitAuctionNuclear     = "auction_nuclear"
	ExitAuctionWeak        = "auction_weak"
	ExitAuctionHighBreak   = "auction_high_break"
	ExitTrailingVWAP       = "trailing_vwap"
	ExitEventHalfLife      = "event_half_life"
	ExitContagion          = "leader_contagion"
	ExitIdiosyncraticDump  = "idiosyncratic_dump"
)

// Plan 是一笔打算提交给风控的委托。价格仍要再经过 pkg/ashare。
type Plan struct {
	Side     string
	Price    float64
	Shares   int
	Reason   string
	HoldDays int
	ExitKind string
}

// Strategy 的四个方法在回测和实盘里是同一份实现。
type Strategy interface {
	Name() string
	Filter(ctx context.Context, s Snapshot) bool
	Score(ctx context.Context, s Snapshot) float64
	EntryPlan(ctx context.Context, s Snapshot) (Plan, bool)
	ExitPlan(ctx context.Context, s Snapshot, pos Position) (Plan, bool)
}

// Lookup 读取一个数值参数，没有时 ok 为假。为 nil 时全部用默认值。
type Lookup func(key string) (float64, bool)

func pick(get Lookup, key string, def float64) float64 {
	if get == nil {
		return def
	}
	if v, ok := get(key); ok {
		return v
	}
	return def
}

func clamp(v, lo, hi float64) float64 {
	if math.IsNaN(v) {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
