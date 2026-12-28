package biz

import (
	"context"
	"fmt"
	"sort"
	"time"

	"server/pkg/accountstate"
	"server/pkg/risk"
	"server/pkg/tradecal"

	"github.com/google/uuid"
)

func (e *Engine) accountSnapshot(ctx context.Context, book string) (AccountView, Cash, accountstate.Snapshot, error) {
	cash, err := e.cash(ctx, book)
	if err != nil {
		return AccountView{}, cash, accountstate.Snapshot{}, err
	}
	positions, err := e.store.ListPositions(ctx, book)
	if err != nil {
		return AccountView{}, cash, accountstate.Snapshot{}, err
	}
	// Negative limit is the explicit unbounded ledger read, not the UI's last 100.
	orders, err := e.store.ListOrders(ctx, book, -1)
	if err != nil {
		return AccountView{}, cash, accountstate.Snapshot{}, err
	}
	now := e.clock()
	s := accountstate.Snapshot{
		Version: accountstate.Version, Kind: "full", AccountID: accountstate.DefaultAccountID,
		AccountType: risk.AccountType(accountOf(book)), SnapshotID: uuid.NewString(), AsOf: now,
		TradingDay: now.In(tradecal.Shanghai()).Format("2006-01-02"), Cash: cash.Cash,
		Holdings: []risk.Holding{}, OpenOrders: []risk.OpenOrder{}, ObservedOrders: []string{},
		Reconciliation: accountstate.Reconciliation{Status: "matched", AsOf: now},
	}
	if book == BookLive {
		if e.set.BrokerConnected && e.liveStartupReconciled && !cash.OpenHalted {
			s.Reconciliation.Status, s.Reconciliation.Reason = "matched", ""
			if !e.liveLastReconciledAt.IsZero() {
				s.Reconciliation.AsOf = e.liveLastReconciledAt
			}
		} else {
			// 未连接柜台或尚未通过启动三方对账前，绝不把本地账本标为已对账。
			s.Reconciliation.Status, s.Reconciliation.Reason = "unavailable", "实盘柜台账户及启动对账尚未就绪"
		}
	}
	if cash.OpenHalted {
		s.Reconciliation.Status, s.Reconciliation.Reason = "blocked", cash.HaltReason
	}
	s.DayStartKnown = cash.DayStartDate == s.TradingDay && cash.DayStartEquity > 0
	if s.DayStartKnown {
		s.DayStartEquity = cash.DayStartEquity
	}
	view := AccountView{Book: book, Cash: cash.Cash, RealizedPnL: cash.RealizedPnL, PaperDays: cash.PaperDays, OpenHalted: cash.OpenHalted, HaltReason: cash.HaltReason}
	frozenSells := map[string]int{}
	since := observedSince(now)
	for _, o := range orders {
		if reserving(o) || !o.CreatedAt.Before(since) {
			s.ObservedOrders = append(s.ObservedOrders, o.ClientOrderID)
		}
		if !reserving(o) {
			continue
		}
		remaining := o.Volume - o.Filled
		if remaining <= 0 {
			continue
		}
		s.OpenOrders = append(s.OpenOrders, risk.OpenOrder{ClientID: o.ClientOrderID, Symbol: o.Symbol, Side: risk.Side(o.Side), Price: o.Price, Volume: remaining})
		if o.Side == "buy" {
			s.FrozenCash += e.frozenBuy(o)
		} else {
			frozenSells[o.Symbol] += remaining
		}
	}
	sort.Strings(s.ObservedOrders)
	sort.Slice(s.OpenOrders, func(i, j int) bool { return s.OpenOrders[i].ClientID < s.OpenOrders[j].ClientID })
	done := e.adjustments(ctx, book)
	anchors := e.exitAnchors(ctx, book, done)
	adjustedToday := map[string]bool{}
	for _, d := range done {
		adjustedToday[d.Symbol] = adjustedToday[d.Symbol] || d.Status == AdjustApplied && d.ExDate == s.TradingDay
	}
	for _, p := range positions {
		if p.Quantity <= 0 {
			continue
		}
		px := p.LastPrice
		if px <= 0 {
			px = p.AvgCost
		}
		h := risk.Holding{Symbol: p.Symbol, Quantity: p.Quantity, Available: p.Available, FrozenSell: frozenSells[p.Symbol], AvgCost: p.AvgCost, MarketValue: px * float64(p.Quantity), ExAdjusted: adjustedToday[p.Symbol]}
		if a, ok := anchors[p.Symbol]; ok {
			h.StopPrice, h.TakePrice = a.stop, a.take
		}
		s.Holdings = append(s.Holdings, h)
		view.Equity += px * float64(p.Quantity)
		view.UnrealizedPnL += (px - p.AvgCost) * float64(p.Quantity)
		view.PositionCount++
	}
	view.Equity += cash.Cash
	s.Equity, s.Available = view.Equity, cash.Cash-s.FrozenCash
	// Do not clamp a broken reserve into a valid account: persistence/consumer
	// validation must reject the complete snapshot and keep the last valid one.
	return view, cash, s, nil
}

// observedSince 是快照列出已完结委托的起点：上一交易日零点。列出全部历史编号，约 2.6 万笔时快照
// 就超过 NATS 1 MiB 上限而发不出去，风控随之停摆。多留一个交易日，是因为收盘快照之后的成交要到
// 次日快照才能和委托对上（accountnav）。
func observedSince(now time.Time) time.Time {
	prev, err := tradecal.Default.PrevOpen(now)
	if err != nil {
		prev = now.AddDate(0, 0, -10) // 日历缺失时按最长节假日取
	}
	y, m, d := prev.In(tradecal.Shanghai()).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, tradecal.Shanghai())
}

// exitAnchor 是一只代码的退出锚：最近执行买单计划给出的止损/止盈位。
type exitAnchor struct {
	stop, take float64
	at         time.Time
}

// exitAnchors 回填 Holdings 的 StopPrice/TakePrice——risk.WatchPosition 的 ExitTakeProfit
// 依赖 Holding.TakePrice，不回填时止盈档是事实死代码（止损仅剩 StopPct 兜底）。
// 只取「已执行」状态的买单计划，同代码多份按形成时间取最新。计划仓储未接入
// （内存账本或自动化未装配）或查不到时静默零锚：止盈/止损按未配置处理，绝不臆造。
func (e *Engine) exitAnchors(ctx context.Context, book string, done []LedgerAdjustment) map[string]exitAnchor {
	store, err := e.automationStore()
	if err != nil {
		return nil
	}
	plans, err := store.ListPlans(ctx, book, "executed")
	if err != nil {
		return nil
	}
	factor := planFactors(done)
	out := map[string]exitAnchor{}
	for _, r := range plans {
		if r.Plan.Side != "buy" || (r.Plan.StopLoss <= 0 && r.Plan.TakeProfit <= 0) {
			continue
		}
		if cur, ok := out[r.Plan.Symbol]; !ok || r.Snapshot.FormedAt.After(cur.at) {
			k := factor(r.Plan.Symbol, r.Snapshot.FormedAt)
			out[r.Plan.Symbol] = exitAnchor{stop: r.Plan.StopLoss * k, take: r.Plan.TakeProfit * k, at: r.Snapshot.FormedAt}
		}
	}
	return out
}

func reserving(o Order) bool {
	switch o.Status {
	case StatusPending, StatusSubmitted, StatusPartial, StatusCancelling, "submitting", "cancel_pending", "unknown":
		return true
	default:
		return false
	}
}

func (e *Engine) frozenBuy(o Order) float64 {
	amount := o.Price * float64(o.Volume-o.Filled)
	return amount + e.set.Fee.Cost(amount, false)
}

func (e *Engine) reserved(ctx context.Context, book, exclude string, overlay []Order) (float64, map[string]int, error) {
	orders, err := e.store.ListOrders(ctx, book, -1)
	if err != nil {
		return 0, nil, err
	}
	byID := make(map[string]Order, len(orders)+len(overlay))
	for _, o := range orders {
		byID[o.ClientOrderID] = o
	}
	for _, o := range overlay {
		byID[o.ClientOrderID] = o
	}
	cash, sells := 0.0, map[string]int{}
	for _, o := range byID {
		if o.ClientOrderID == exclude || !reserving(o) || o.Volume <= o.Filled {
			continue
		}
		if o.Side == "buy" {
			cash += e.frozenBuy(o)
		} else {
			sells[o.Symbol] += o.Volume - o.Filled
		}
	}
	return cash, sells, nil
}

// startDay sets a baseline only at an explicit day transition. Loading an old
// ledger during the session must not turn current equity into a fabricated start.
func (e *Engine) startDay(cash *Cash, positions []Position, at time.Time) {
	cash.DayStartDate = at.In(tradecal.Shanghai()).Format("2006-01-02")
	cash.DayStartEquity = cash.Cash
	for _, p := range positions {
		px := p.LastPrice
		if px <= 0 {
			px = p.AvgCost
		}
		cash.DayStartEquity += px * float64(p.Quantity)
	}
}

func (e *Engine) snapshot(ctx context.Context, book string) (AccountView, error) {
	if err := e.prepareDay(ctx, book, false, false); err != nil {
		return AccountView{}, err
	}
	if err := e.applyCorpActions(ctx, book); err != nil {
		return AccountView{}, fmt.Errorf("corporate action: %w", err)
	}
	view, cash, s, err := e.accountSnapshot(ctx, book)
	if err != nil {
		return AccountView{}, err
	}
	if _, err := e.store.CommitSnapshot(ctx, book, view, cash, s); err != nil {
		return AccountView{}, fmt.Errorf("account snapshot: %w", err)
	}
	return view, nil
}

// dayOrderDeadline 返回委托当日有效的截止时刻。A 股没有跨日委托：收盘后或非交易日
// 提交的单归属下一个交易日。留 5 分钟等最后一根分钟线与收盘成交回报到达。
func dayOrderDeadline(created time.Time) (time.Time, bool) {
	at := created.In(tradecal.Shanghai())
	closeOf := func(d time.Time) time.Time {
		return time.Date(d.Year(), d.Month(), d.Day(), 15, 0, 0, 0, tradecal.Shanghai())
	}
	day := at
	if !at.Before(closeOf(at)) {
		day = day.AddDate(0, 0, 1)
	}
	for i := 0; i < 20; i++ {
		open, err := tradecal.Default.Open(closeOf(day))
		if err != nil {
			return time.Time{}, false
		}
		if open {
			return closeOf(day).Add(5 * time.Minute), true
		}
		day = day.AddDate(0, 0, 1)
	}
	return time.Time{}, false
}

func dayOrderExpired(o Order, now time.Time) bool {
	if o.CreatedAt.IsZero() {
		return false
	}
	deadline, ok := dayOrderDeadline(o.CreatedAt)
	return ok && !now.Before(deadline)
}

// expireDayOrders 作废已过当日有效期的在途委托，防止昨天的限价单在今天跳空后被撮合。
// 实盘委托在交易所侧同样已失效；若有未收到的成交明细，由持仓/资金对账发现。
func (e *Engine) expireDayOrders(ctx context.Context, book string) error {
	orders, err := e.store.ListOpen(ctx, book, "")
	if err != nil {
		return err
	}
	now := e.clock()
	for _, o := range orders {
		if !dayOrderExpired(o, now) {
			continue
		}
		if _, err := e.closeOrder(ctx, o, "当日有效，收盘未成交自动失效"); err != nil {
			return err
		}
		e.guard.forget(o.ClientOrderID)
	}
	return nil
}

// prepareDay runs under Engine.mu before any matching or marking can change
// yesterday's ledger. A new trading day's baseline and T+1 settlement are one
// ledger transaction. Legacy rows with no baseline remain explicitly unknown.
// The old paper-day counter is not continuous-run admission evidence (N7-03).
func (e *Engine) prepareDay(ctx context.Context, book string, strict, countManualDay bool) error {
	cash, err := e.cash(ctx, book)
	if err != nil {
		return err
	}
	day := e.clock().In(tradecal.Shanghai()).Format("2006-01-02")
	if cash.DayStartDate == day {
		return nil
	}
	if cash.DayStartDate == "" {
		if strict {
			return fmt.Errorf("%w: 缺少可信日初权益，账户账期待恢复", ErrInvalid)
		}
		return nil
	}
	if _, err := time.ParseInLocation("2006-01-02", cash.DayStartDate, tradecal.Shanghai()); err != nil {
		return fmt.Errorf("%w: 非法账户账期日期", ErrInvalid)
	}
	if cash.DayStartDate > day {
		return fmt.Errorf("%w: 账户账期晚于当前时间", ErrInvalid)
	}
	open, err := tradecal.Default.Open(e.clock())
	if err != nil || !open {
		if strict {
			return fmt.Errorf("%w: 当前不是可结转的交易日", ErrInvalid)
		}
		return nil
	}
	fills, err := e.store.ListFills(ctx, book, -1)
	if err != nil {
		return err
	}
	for _, fill := range fills {
		if fill.Qty > 0 && fill.CreatedAt.In(tradecal.Shanghai()).Format("2006-01-02") == day {
			return fmt.Errorf("%w: 当日已有成交但日初权益未锁定，必须先核对账户账期", ErrInvalid)
		}
	}
	positions, err := e.store.ListPositions(ctx, book)
	if err != nil {
		return err
	}
	e.startDay(&cash, positions, e.clock())
	for i := range positions {
		positions[i].Available = positions[i].Quantity
	}
	if book == BookPaper && countManualDay {
		cash.PaperDays++
	}
	if err := e.store.Commit(ctx, Batch{Cash: &cash, Positions: positions}); err != nil {
		return err
	}
	return e.expireDayOrders(ctx, book)
}
