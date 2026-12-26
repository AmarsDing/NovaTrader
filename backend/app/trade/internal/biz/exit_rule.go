package biz

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"server/pkg/ashare"
	"server/pkg/brokerif"
	"server/pkg/ems"
	"server/pkg/tradecal"
)

// 卖出条件（业务深度方案第二期 E-08）：移动止损、炸板即卖、定时卖出，补齐固定止损、分批止盈、开盘不及预期。只用于模拟盘。
// 每根模拟盘分钟线到达时求值（EvalExitRules），触发后按普通卖单下单，照样过风控和撮合。
// 规则只触发一次；卖单身份是 "exit-<规则编号>"，重复求值不会重复下单。

const (
	ExitTrailingStop = "trailing_stop"
	ExitLimitBreak   = "limit_break"
	ExitTimeExit     = "time_exit"
	ExitStopLoss     = "stop_loss"
	ExitTakeProfit   = "take_profit"
	ExitOpenWeak     = "open_weak"

	ExitActive    = "active"
	ExitTriggered = "triggered"
	ExitFailed    = "failed"
	ExitCancelled = "cancelled"
	ExitExpired   = "expired"
)

// 移动止损的回撤比例范围；定时卖出允许的时刻范围（避开开盘第一分钟和收盘集合竞价）。
const (
	minTrailPct = 0.01
	maxTrailPct = 0.20
	// 移动止损默认有效 30 个自然日，炸板即卖和定时卖出当天有效。
	trailingValidDays = 30
	// 触发时卖价相对收盘价的让价，保证下一根线大概率能成交；不低于跌停价。
	exitPriceGive = 0.02
)

// ExitRule 是一条卖出条件。
type ExitRule struct {
	ID            int
	Book          string
	Symbol        string
	Kind          string
	TrailPct      float64
	AtTime        string
	Price         float64 // 固定止损价或止盈价
	SellRatio     float64 // 触发时卖出可卖数量的比例，1 为全部
	OpenMinPct    float64 // 开盘不及预期的阈值，百分点
	HighWater     *float64
	SealedSeen    bool
	Status        string
	Reason        string
	ClientOrderID string
	Operator      string
	ValidUntil    time.Time
	TriggeredAt   *time.Time
	CreatedAt     time.Time
}

// ExitRuleInput 是新建卖出条件的入参。
type ExitRuleInput struct {
	Account    string
	Symbol     string
	Kind       string
	TrailPct   float64
	AtTime     string
	Price      float64
	SellRatio  float64
	OpenMinPct float64
	Operator   string
}

// ExitRuleStore 是卖出条件的存储。data.Repo 实现它；内存 Store 不实现时相关接口返回 ErrInvalid。
type ExitRuleStore interface {
	CreateExitRule(ctx context.Context, r ExitRule) (ExitRule, error)
	ListExitRules(ctx context.Context, book string, limit int) ([]ExitRule, error)
	ActiveExitRules(ctx context.Context, book, symbol string) ([]ExitRule, error)
	// UpdateExitRule 只在规则仍是 fromStatus 时写入，返回是否写入（并发下防重复触发）。
	UpdateExitRule(ctx context.Context, r ExitRule, fromStatus string) (bool, error)
	GetExitRule(ctx context.Context, id int) (ExitRule, error)
}

func (e *Engine) exitStore() (ExitRuleStore, error) {
	s, ok := e.store.(ExitRuleStore)
	if !ok {
		return nil, fmt.Errorf("%w: 当前存储不支持卖出条件", ErrInvalid)
	}
	return s, nil
}

// CreateExitRule 给模拟盘的一只持仓挂卖出条件。同一只票同一种条件只能有一条在生效。
func (e *Engine) CreateExitRule(ctx context.Context, in ExitRuleInput, now time.Time) (ExitRule, error) {
	store, err := e.exitStore()
	if err != nil {
		return ExitRule{}, err
	}
	book, err := bookOf(in.Account)
	if err != nil || book != BookPaper {
		return ExitRule{}, fmt.Errorf("%w: 卖出条件只用于模拟盘", ErrInvalid)
	}
	in.Symbol = strings.TrimSpace(in.Symbol)
	r := ExitRule{Book: book, Symbol: in.Symbol, Kind: in.Kind, Status: ExitActive, Operator: in.Operator, SellRatio: 1}
	positions, err := e.store.ListPositions(ctx, book)
	if err != nil {
		return ExitRule{}, err
	}
	var held *Position
	for i := range positions {
		if positions[i].Symbol == r.Symbol && positions[i].Quantity > 0 {
			held = &positions[i]
		}
	}
	sh := now.In(tradecal.Shanghai())
	endOfDay := time.Date(sh.Year(), sh.Month(), sh.Day(), 15, 0, 0, 0, tradecal.Shanghai())
	switch in.Kind {
	case ExitTrailingStop:
		if in.TrailPct < minTrailPct || in.TrailPct > maxTrailPct {
			return ExitRule{}, fmt.Errorf("%w: 回撤比例要在 1%%–20%% 之间", ErrInvalid)
		}
		r.TrailPct = in.TrailPct
		r.ValidUntil = endOfDay.AddDate(0, 0, trailingValidDays)
	case ExitLimitBreak:
		r.ValidUntil = endOfDay
	case ExitTimeExit:
		m, ok := clockMinutes(in.AtTime)
		if !ok || m < 9*60+31 || (m >= 11*60+30 && m < 13*60) || m > 14*60+56 {
			return ExitRule{}, fmt.Errorf("%w: 定时卖出的时刻要在连续竞价时段内（09:31–11:29、13:00–14:56）", ErrInvalid)
		}
		if sh.Hour()*60+sh.Minute() >= m {
			return ExitRule{}, fmt.Errorf("%w: %s 今天已经过了", ErrInvalid, in.AtTime)
		}
		r.AtTime = in.AtTime
		r.ValidUntil = endOfDay
	case ExitStopLoss, ExitTakeProfit:
		if in.Price <= 0 {
			return ExitRule{}, fmt.Errorf("%w: 要写触发价", ErrInvalid)
		}
		if held != nil && held.LastPrice > 0 {
			if in.Kind == ExitStopLoss && in.Price >= held.LastPrice {
				return ExitRule{}, fmt.Errorf("%w: 止损价 %.2f 不低于现价 %.2f，挂上会立刻触发", ErrInvalid, in.Price, held.LastPrice)
			}
			if in.Kind == ExitTakeProfit && in.Price <= held.LastPrice {
				return ExitRule{}, fmt.Errorf("%w: 止盈价 %.2f 不高于现价 %.2f，挂上会立刻触发", ErrInvalid, in.Price, held.LastPrice)
			}
		}
		r.Price = math.Round(in.Price*100) / 100
		if in.Kind == ExitTakeProfit && in.SellRatio > 0 {
			if in.SellRatio < 0.1 || in.SellRatio > 1 {
				return ExitRule{}, fmt.Errorf("%w: 卖出比例要在 10%%–100%% 之间", ErrInvalid)
			}
			r.SellRatio = in.SellRatio
		}
		r.ValidUntil = endOfDay.AddDate(0, 0, trailingValidDays)
	case ExitOpenWeak:
		if in.OpenMinPct < -10 || in.OpenMinPct > 10 {
			return ExitRule{}, fmt.Errorf("%w: 开盘涨幅阈值要在 −10%%–+10%% 之间", ErrInvalid)
		}
		r.OpenMinPct = in.OpenMinPct
		// 9:30 之前挂的看今天开盘，之后挂的看下一个交易日开盘
		day := sh
		open, err := tradecal.Default.Open(sh)
		if err != nil {
			return ExitRule{}, err
		}
		if !open || sh.Hour()*60+sh.Minute() >= 9*60+30 {
			next, err := tradecal.Default.NextOpen(sh)
			if err != nil {
				return ExitRule{}, err
			}
			day = next.In(tradecal.Shanghai())
		}
		r.ValidUntil = time.Date(day.Year(), day.Month(), day.Day(), 15, 0, 0, 0, tradecal.Shanghai())
	default:
		return ExitRule{}, fmt.Errorf("%w: 不认识的条件类型 %q", ErrInvalid, in.Kind)
	}
	if !now.Before(r.ValidUntil) {
		return ExitRule{}, fmt.Errorf("%w: 今天已收盘，当天有效的条件挂不上", ErrInvalid)
	}
	if held == nil {
		return ExitRule{}, fmt.Errorf("%w: 模拟盘没有 %s 的持仓", ErrInvalid, r.Symbol)
	}
	active, err := store.ActiveExitRules(ctx, book, r.Symbol)
	if err != nil {
		return ExitRule{}, err
	}
	for _, a := range active {
		if a.Kind == r.Kind {
			return ExitRule{}, fmt.Errorf("%w: %s 已经有一条同类条件在生效（#%d）", ErrConflict, r.Symbol, a.ID)
		}
	}
	return store.CreateExitRule(ctx, r)
}

// ListExitRules 返回最近的卖出条件，新的在前。
func (e *Engine) ListExitRules(ctx context.Context, account string) ([]ExitRule, error) {
	store, err := e.exitStore()
	if err != nil {
		return nil, err
	}
	book, err := bookOf(account)
	if err != nil {
		return nil, fmt.Errorf("%w: 账户只能是 SIM 或 LIVE", ErrInvalid)
	}
	return store.ListExitRules(ctx, book, 100)
}

// CancelExitRule 撤销一条还在生效的条件。
func (e *Engine) CancelExitRule(ctx context.Context, id int, operator string) (ExitRule, error) {
	store, err := e.exitStore()
	if err != nil {
		return ExitRule{}, err
	}
	r, err := store.GetExitRule(ctx, id)
	if err != nil {
		return ExitRule{}, err
	}
	if r.Status != ExitActive {
		return ExitRule{}, fmt.Errorf("%w: 条件已是 %s，不能撤销", ErrConflict, r.Status)
	}
	r.Status, r.Reason = ExitCancelled, "人工撤销"
	if operator != "" {
		r.Reason += "（" + operator + "）"
	}
	ok, err := store.UpdateExitRule(ctx, r, ExitActive)
	if err != nil {
		return ExitRule{}, err
	}
	if !ok {
		return ExitRule{}, fmt.Errorf("%w: 条件状态刚刚变了，请刷新", ErrConflict)
	}
	return r, nil
}

// ExitDecision 是一根分钟线对一条规则的求值结果。
type ExitDecision struct {
	Rule    ExitRule // 更新后的状态（最高价、是否见过封板）
	Changed bool     // 状态有变化，需要保存
	Fire    bool
	// Done 表示条件已经不可能再触发（开盘达到预期），规则直接结束
	Done   bool
	Reason string
}

// EvalExit 是纯函数：用一根分钟线（收盘价、最高价、涨跌停价、开始时间）求值一条规则。
// 涨停价未知时炸板即卖不求值；收盘价无效时什么都不做。
func EvalExit(r ExitRule, q Quote) ExitDecision {
	d := ExitDecision{Rule: r}
	if q.Close <= 0 {
		return d
	}
	switch r.Kind {
	case ExitTrailingStop:
		hw := q.Close
		if r.HighWater != nil && *r.HighWater >= hw {
			hw = *r.HighWater
		} else {
			d.Rule.HighWater, d.Changed = &hw, true
		}
		line := hw * (1 - r.TrailPct)
		if q.Close <= line {
			d.Fire = true
			d.Reason = fmt.Sprintf("收盘 %.2f 跌破移动止损线 %.2f（最高 %.2f 回撤 %.1f%%）", q.Close, line, hw, r.TrailPct*100)
		}
	case ExitLimitBreak:
		if q.LimitUp <= 0 {
			return d
		}
		sealed := q.Close >= q.LimitUp-0.005
		if sealed && !r.SealedSeen {
			d.Rule.SealedSeen, d.Changed = true, true
		}
		if !sealed && (r.SealedSeen || d.Rule.SealedSeen) {
			d.Fire = true
			d.Reason = fmt.Sprintf("涨停 %.2f 被打开，收盘 %.2f", q.LimitUp, q.Close)
		}
	case ExitTimeExit:
		m, ok := clockMinutes(r.AtTime)
		sh := q.Time.In(tradecal.Shanghai())
		if ok && !q.Time.IsZero() && sh.Hour()*60+sh.Minute() >= m {
			d.Fire = true
			d.Reason = "到点卖出 " + r.AtTime
		}
	case ExitStopLoss:
		if r.Price > 0 && q.Close <= r.Price {
			d.Fire = true
			d.Reason = fmt.Sprintf("收盘 %.2f 跌破止损价 %.2f", q.Close, r.Price)
		}
	case ExitTakeProfit:
		if r.Price > 0 && q.Close >= r.Price {
			d.Fire = true
			d.Reason = fmt.Sprintf("收盘 %.2f 达到止盈价 %.2f，卖出 %.0f%%", q.Close, r.Price, r.SellRatio*100)
		}
	case ExitOpenWeak:
		// 只看开盘第一根线（09:30），而且这根线要在规则挂上之后
		sh := q.Time.In(tradecal.Shanghai())
		if q.Time.IsZero() || sh.Hour() != 9 || sh.Minute() != 30 || q.Time.Before(r.CreatedAt.Truncate(time.Minute)) {
			return d
		}
		pre := preCloseOf(q)
		if pre <= 0 || q.Open <= 0 {
			return d
		}
		pct := (q.Open/pre - 1) * 100
		if pct < r.OpenMinPct {
			d.Fire = true
			d.Reason = fmt.Sprintf("开盘 %+.2f%% 低于预期 %+.2f%%", pct, r.OpenMinPct)
		} else {
			d.Done = true
			d.Reason = fmt.Sprintf("开盘 %+.2f%% 达到预期 %+.2f%%，不卖", pct, r.OpenMinPct)
		}
	}
	return d
}

// preCloseOf 从涨跌停价反推昨收：A 股涨跌停按昨收上下同一比例算，两者的中点就是昨收（误差在半分以内）。
// 不设涨跌幅的票推不出，返回 0。
func preCloseOf(q Quote) float64 {
	if q.LimitUp <= 0 || q.LimitDown <= 0 {
		return 0
	}
	return (q.LimitUp + q.LimitDown) / 2
}

// partialSell 是按比例卖出时的股数：主板、创业板取整手；科创板、北交所不少于起卖数量。
// 按比例凑不出一笔合法的单时就全部卖出。
func partialSell(symbol string, available int, ratio float64) int {
	if ratio <= 0 || ratio >= 1 || available <= 0 {
		return available
	}
	want := int(math.Floor(float64(available) * ratio))
	if ok, _ := ashare.CanSell(symbol, available, want); ok {
		return want
	}
	want = want / 100 * 100
	if ok, _ := ashare.CanSell(symbol, available, want); ok && want > 0 {
		return want
	}
	return available
}

// EvalExitRules 在模拟盘一根分钟线撮合之后调用：求值这只票上还在生效的条件，触发的就下卖单。
// 不持有 Engine.mu：下单走 Place，由它自己加锁。
func (e *Engine) EvalExitRules(ctx context.Context, symbol string, q Quote, now time.Time) error {
	store, ok := e.store.(ExitRuleStore)
	if !ok {
		return nil
	}
	rules, err := store.ActiveExitRules(ctx, BookPaper, symbol)
	if err != nil || len(rules) == 0 {
		return err
	}
	for _, r := range rules {
		if !now.Before(r.ValidUntil) {
			r.Status, r.Reason = ExitExpired, "有效期结束未触发"
			if _, err := store.UpdateExitRule(ctx, r, ExitActive); err != nil {
				return err
			}
			continue
		}
		d := EvalExit(r, q)
		if d.Done {
			d.Rule.Status, d.Rule.Reason = ExitExpired, d.Reason
			if _, err := store.UpdateExitRule(ctx, d.Rule, ExitActive); err != nil {
				return err
			}
			continue
		}
		if !d.Fire {
			if d.Changed {
				if _, err := store.UpdateExitRule(ctx, d.Rule, ExitActive); err != nil {
					return err
				}
			}
			continue
		}
		if err := e.fireExit(ctx, store, d, q, now); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) fireExit(ctx context.Context, store ExitRuleStore, d ExitDecision, q Quote, now time.Time) error {
	r := d.Rule
	volume, err := e.sellable(ctx, r.Symbol)
	if err != nil {
		return err
	}
	if volume <= 0 {
		// 今天买的按 T+1 不能卖：规则留着，下一根线再看；只把原因写上（原因没变就不重复写）。
		reason := d.Reason + "；当前没有可卖数量（T+1 或已挂卖单）"
		if reason == r.Reason && !d.Changed {
			return nil
		}
		r.Reason = reason
		_, err := store.UpdateExitRule(ctx, r, ExitActive)
		return err
	}
	// 下单前再确认一次规则还在生效：求值和下单之间可能刚被人工撤销。
	if cur, err := store.GetExitRule(ctx, r.ID); err != nil {
		return err
	} else if cur.Status != ExitActive {
		return nil
	}
	volume = partialSell(r.Symbol, volume, r.SellRatio)
	price := exitPriceForSymbol(r.Symbol, q)
	clientID := "exit-" + strconv.Itoa(r.ID)
	order, placeErr := e.Place(ctx, PlaceRequest{
		ClientOrderID: clientID, Account: "SIM", Symbol: r.Symbol, Side: "sell",
		Price: price, Volume: volume, Source: "auto", Operator: r.Operator,
	})
	at := now
	r.TriggeredAt, r.ClientOrderID = &at, clientID
	if placeErr != nil {
		r.Status, r.Reason = ExitFailed, d.Reason+"；下单没成功："+placeErr.Error()
	} else {
		r.Status, r.Reason = ExitTriggered, fmt.Sprintf("%s；卖出 %d 股 @%.2f（%s）", d.Reason, volume, price, order.Status)
	}
	_, err = store.UpdateExitRule(ctx, r, ExitActive)
	return err
}

// sellable 是这只票现在还能卖的数量：可卖减去底仓锁定（BaseLockedQty）及已挂未成交的卖单。
func (e *Engine) sellable(ctx context.Context, symbol string) (int, error) {
	positions, err := e.store.ListPositions(ctx, BookPaper)
	if err != nil {
		return 0, err
	}
	avail := 0
	for _, p := range positions {
		if p.Symbol == symbol {
			avail = p.Available - p.BaseLockedQty
		}
	}
	open, err := e.store.ListOpen(ctx, BookPaper, symbol)
	if err != nil {
		return 0, err
	}
	for _, o := range open {
		if o.Side == "sell" {
			avail -= o.Volume - o.Filled
		}
	}
	return max(avail, 0), nil
}

// exitPrice 是触发后的卖价（无标的代码时的兼容入口）：收盘价让 2%，按分取整，钳位在 [LimitDown, LimitUp]。
func exitPrice(q Quote) float64 {
	return exitPriceForSymbol("600000.SH", q)
}

// exitPriceForSymbol 按标的所属板块与最小变动价位计算保护性卖出价：
// 以收盘价让 2% 为目标，经 ems.ClampPrice 严格钳位到 A 股连续竞价价格笼子
// （以 Bid1→Ask1→Close 为基准，遵守科创板 0-tick 兜底、北交所 ±5%、ETF/转债 0.001 价位）
// 与每日涨跌停区间 [LimitDown, LimitUp]，防止止损卖单因击穿价格笼子被交易所拒单。
func exitPriceForSymbol(sym string, q Quote) float64 {
	desired := q.Close * (1 - exitPriceGive)
	if desired <= 0 {
		desired = 0.01
	}
	eq := ems.Quote{
		Symbol:    sym,
		Bid1:      q.Bid1,
		Ask1:      q.Ask1,
		Last:      q.Close,
		LimitUp:   q.LimitUp,
		LimitDown: q.LimitDown,
	}
	res, err := ems.ClampPrice(sym, brokerif.Sell, desired, eq)
	if err == nil && res.ClampedPrice > 0 {
		return res.ClampedPrice
	}
	p := math.Floor(desired*100) / 100
	if q.LimitDown > 0 && p < q.LimitDown {
		p = q.LimitDown
	}
	if q.LimitUp > 0 && p > q.LimitUp {
		p = q.LimitUp
	}
	return p
}

// clockMinutes 把 "HH:MM" 转成一天里的分钟数。
func clockMinutes(s string) (int, bool) {
	t, err := time.Parse("15:04", strings.TrimSpace(s))
	if err != nil {
		return 0, false
	}
	return t.Hour()*60 + t.Minute(), true
}
