package biz

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"server/pkg/brokerif"
	"server/pkg/ems"
	"server/pkg/events"
	"server/pkg/market"
	"server/pkg/tradecal"
)

const chaseTick = 0.01

// SweepWorking 撤掉超时的盯盘限价单，并在追价上限内重报剩余数量。
//   - SIM：本地同步撤单并按剩余未成交量重报；
//   - LIVE：先将委托转入 StatusCancelling 中间态（防后续 500ms 周期重复发撤单），
//     由 SweepWorking 公开入口在账本事务之外向 LiveBroker 发撤单；
//     严禁提前重报！只有收到柜台终态 CANCELLED 回执并核验未成交数量后，
//     才由 OnChaseCancelConfirmed 发起下一代追价重报（根除双倍成交）。
func (e *Engine) sweepWorking(ctx context.Context) (liveDue []Order, err error) {
	now := e.clock()
	var due []Order
	for _, status := range []string{StatusSubmitted, StatusPartial} {
		rows, err := e.store.ListByStatus(ctx, status)
		if err != nil {
			return nil, err
		}
		for _, order := range rows {
			if order.Book == BookPaper && dayOrderExpired(order, now) {
				if _, err := e.closeOrder(ctx, order, "当日有效，收盘未成交自动失效"); err != nil {
					return nil, err
				}
				continue
			}
			if chaseable(order, now, e.set.WorkTimeout) {
				due = append(due, order)
			}
		}
	}
	for _, order := range due {
		if order.Book == BookLive {
			marked, ok, err := e.markLiveCancelling(ctx, order)
			if err != nil {
				return nil, err
			}
			if ok {
				liveDue = append(liveDue, marked)
			}
			continue
		}
		if err := e.chase(ctx, order); err != nil {
			return nil, err
		}
	}
	return liveDue, nil
}

// markLiveCancelling 在发撤单前将实盘超时盯盘单转入 StatusCancelling 中间态：
// 防止并发/后续轮询重复撤单，同时保持资金/可卖冻结直到柜台确认终态 CANCELLED。
func (e *Engine) markLiveCancelling(ctx context.Context, order Order) (Order, bool, error) {
	fresh, ok, err := e.store.LoadOrder(ctx, order.ClientOrderID)
	if err != nil || !ok {
		return Order{}, false, err
	}
	now := e.clock()
	if !chaseable(fresh, now, e.set.WorkTimeout) {
		return Order{}, false, nil
	}
	// 撤单被拒后退避重试（5s 起翻倍、60s 封顶）：扫描每 500ms 一拍，不退避会每秒
	// 向柜台重复发两次撤单。人工已撤的单由人工链路跟进。
	if t := e.guard.cancel(fresh.ClientOrderID); t.manual || now.Before(t.nextAt) {
		return Order{}, false, nil
	}
	fresh.Status = StatusCancelling
	fresh.Reason = "超时撤单中，等待柜台终态确认"
	if err := e.store.Commit(ctx, Batch{
		Orders: []Order{fresh},
		Trails: []Trail{{ClientOrderID: fresh.ClientOrderID, Status: fresh.Status, Note: fresh.Reason}},
		Events: []Event{{Subject: events.SubjectTradeOrder, Payload: orderPayload(fresh)}},
	}); err != nil {
		return Order{}, false, err
	}
	return fresh, true, nil
}

func chaseable(order Order, now time.Time, timeout time.Duration) bool {
	if order.Source != "watch" {
		return false
	}
	if order.Status != StatusSubmitted && order.Status != StatusPartial {
		return false
	}
	if order.CreatedAt.IsZero() {
		return false
	}
	return !now.Before(workingDeadline(order, timeout))
}

// Runtime SIM matching uses closed minute bars labelled by their start. The
// first entire bar after an intra-minute order cannot be visible until the
// following minute closes. Give it a normal working window after that point;
// otherwise a 60-second chase repeatedly cancels before any eligible bar.
// LIVE remains based on actual submission age and never uses SIM bars.
func workingDeadline(order Order, timeout time.Duration) time.Time {
	if order.Book != BookPaper {
		return order.CreatedAt.Add(timeout)
	}
	first, ok := market.Slot(order.CreatedAt)
	if !ok {
		return order.CreatedAt.Add(timeout)
	}
	if first.Before(order.CreatedAt) {
		first, ok = market.NextSlot(first)
		if !ok {
			return order.CreatedAt.Add(timeout)
		}
	}
	visible := first.Add(time.Minute + 5*time.Second)
	sh := first.In(tradecal.Shanghai())
	if sh.Hour() == 11 && sh.Minute() == 29 || sh.Hour() == 14 && sh.Minute() == 59 {
		visible = visible.Add(25 * time.Second)
	}
	return visible.Add(timeout)
}

func (e *Engine) chase(ctx context.Context, order Order) error {
	fresh, ok, err := e.store.LoadOrder(ctx, order.ClientOrderID)
	if err != nil {
		return err
	}
	if !ok || !chaseable(fresh, e.clock(), e.set.WorkTimeout) {
		return nil
	}
	root, gen, base, err := e.chaseOrigin(ctx, fresh)
	if err != nil {
		return err
	}
	remain := fresh.Volume - fresh.Filled
	next, okPrice := chasePriceInCage(fresh.Symbol, fresh.Side, fresh.Price, base, e.set.ChaseCap, nil)
	reason := "超时撤单"
	if gen >= e.set.ChaseMax || remain <= 0 || !okPrice {
		if gen >= e.set.ChaseMax || !okPrice {
			reason = "超时撤单，已到追价上限"
		}
	}
	if fresh, err = e.closeOrder(ctx, fresh, reason); err != nil {
		return err
	}
	if reason != "超时撤单" || remain <= 0 {
		return nil
	}
	_, err = e.placeDurable(ctx, PlaceRequest{
		BusinessKey:     "chase:" + root + "#" + strconv.Itoa(gen+1),
		ClientOrderID:   root + "#" + strconv.Itoa(gen+1),
		Account:         accountOf(fresh.Book),
		Symbol:          fresh.Symbol,
		Side:            fresh.Side,
		Price:           next,
		Volume:          remain,
		Source:          "watch",
		Operator:        fresh.Operator,
		SignalID:        fresh.SignalID,
		StrategyVersion: fresh.StrategyVersion,
		ForceExit:       protectiveOrder(fresh),
	})
	return err
}

// OnChaseCancelConfirmed 仅在收到柜台终态 CANCELLED 回执且核验未成交数量后，
// 对原处于 StatusCancelling 的盯盘委托发起下一代追价重报。
// 若委托未处于终态 StatusCancelled 或未成交量 <= 0 或已超追价次数/幅度上限，绝不重报。
func (e *Engine) OnChaseCancelConfirmed(ctx context.Context, clientOrderID string) (Order, bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var child Order
	var created bool
	err := e.withLedger(ctx, "global", func(c context.Context) error {
		var err error
		child, created, err = e.chaseResubmitConfirmedLocked(c, clientOrderID)
		return err
	})
	if err == nil && created {
		child, err = e.sendInherited(ctx, child)
	}
	return child, created, err
}

// sendInherited 把沿用确认的追价子单发往柜台（账本事务之外）；待确认的子单原样返回。
func (e *Engine) sendInherited(ctx context.Context, child Order) (Order, error) {
	if child.Book != BookLive || child.Status != StatusSubmitted {
		return child, nil
	}
	return e.settleLiveSubmit(ctx, child)
}

// chaseResubmitConfirmedLocked 在已持锁与账本事务内执行确认撤单后的追价重报。
func (e *Engine) chaseResubmitConfirmedLocked(ctx context.Context, clientOrderID string) (Order, bool, error) {
	fresh, ok, err := e.store.LoadOrder(ctx, strings.TrimSpace(clientOrderID))
	if err != nil {
		return Order{}, false, err
	}
	if !ok {
		return Order{}, false, ErrNotFound
	}
	if fresh.Status != StatusCancelled {
		return Order{}, false, fmt.Errorf("%w: 委托 %s 当前状态为 %s，未收到终态 CANCELLED 前禁止追价重报", ErrInvalid, fresh.ClientOrderID, fresh.Status)
	}
	if fresh.Source != "watch" {
		return Order{}, false, nil
	}
	remain := fresh.Volume - fresh.Filled
	if remain <= 0 {
		return Order{}, false, nil
	}
	root, gen, base, err := e.chaseOrigin(ctx, fresh)
	if err != nil {
		return Order{}, false, err
	}
	if gen >= e.set.ChaseMax {
		return Order{}, false, nil
	}
	next, okPrice := chasePriceInCage(fresh.Symbol, fresh.Side, fresh.Price, base, e.set.ChaseCap, nil)
	if !okPrice {
		return Order{}, false, nil
	}
	nextID := root + "#" + strconv.Itoa(gen+1)
	if existing, exists, err := e.store.LoadOrder(ctx, nextID); err != nil {
		return Order{}, false, err
	} else if exists {
		return existing, false, nil
	}
	child, err := e.placeDurable(ctx, PlaceRequest{
		BusinessKey:     "chase:" + nextID,
		ClientOrderID:   nextID,
		Account:         accountOf(fresh.Book),
		Symbol:          fresh.Symbol,
		Side:            fresh.Side,
		Price:           next,
		Volume:          remain,
		Source:          "watch",
		Operator:        fresh.Operator,
		SignalID:        fresh.SignalID,
		StrategyVersion: fresh.StrategyVersion,
		ForceExit:       protectiveOrder(fresh),
		// 止损追单再等 30 秒人工确认，超时就整笔作废，保护性退出等于没有。
		inheritedConfirm: e.inheritsConfirm(fresh),
	})
	if err != nil {
		return Order{}, false, err
	}
	return child, true, nil
}

func (e *Engine) chaseOrigin(ctx context.Context, order Order) (root string, gen int, base float64, err error) {
	root, gen = splitChase(order.ClientOrderID)
	base = order.Price
	if gen > 0 {
		parent, ok, loadErr := e.store.LoadOrder(ctx, root)
		if loadErr != nil {
			return "", 0, 0, loadErr
		}
		if ok && parent.Price > 0 {
			base = parent.Price
		}
	}
	return root, gen, base, nil
}

func splitChase(id string) (string, int) {
	i := strings.LastIndex(id, "#")
	if i <= 0 || i == len(id)-1 {
		return id, 0
	}
	n, err := strconv.Atoi(id[i+1:])
	if err != nil || n < 0 {
		return id, 0
	}
	return id[:i], n
}

func chasePrice(side string, current, base, cap float64) (float64, bool) {
	if side == "sell" {
		next := round2(current - chaseTick)
		floor := round2(base * (1 - cap))
		if next <= 0 || next < floor-1e-9 {
			return 0, false
		}
		return next, true
	}
	next := round2(current + chaseTick)
	ceil := round2(base * (1 + cap))
	if next > ceil+1e-9 {
		return 0, false
	}
	return next, true
}

// chasePriceInCage 按标的最小变动价位（股票 0.01 / ETF&转债 0.001）步进追价，
// 并严格使用 ems.ClampPrice 钳位到 A 股连续竞价价格笼子（含科创板 0-tick 兜底、
// 北交所 ±5% 与每日涨跌停 [LimitDown, LimitUp]），杜绝追价单触发交易所笼子废单。
func chasePriceInCage(sym, side string, current, base, cap float64, q *ems.Quote) (float64, bool) {
	tick := chaseTick
	if t, err := ems.TickSizeForSymbol(sym); err == nil && t > 0 {
		tick = t
	}
	var desired float64
	if side == "sell" {
		desired = ems.RoundTick(current-tick, tick, ems.RoundNearest)
		floor := ems.RoundTick(base*(1-cap), tick, ems.RoundCeil)
		if desired <= 0 || desired < floor-1e-9 {
			return 0, false
		}
	} else {
		desired = ems.RoundTick(current+tick, tick, ems.RoundNearest)
		ceil := ems.RoundTick(base*(1+cap), tick, ems.RoundFloor)
		if desired > ceil+1e-9 {
			return 0, false
		}
	}

	var cageQuote ems.Quote
	if q != nil {
		cageQuote = *q
		if cageQuote.Symbol == "" {
			cageQuote.Symbol = sym
		}
	} else {
		cageQuote = ems.Quote{Symbol: sym, Last: base}
	}
	res, err := ems.ClampPrice(sym, brokerif.Side(side), desired, cageQuote)
	if err != nil {
		// 非标准代码回退到普通追价口径（向后兼容测试里的伪代码）。
		return chasePrice(side, current, base, cap)
	}
	clamped := res.ClampedPrice
	if side == "sell" {
		floor := ems.RoundTick(base*(1-cap), tick, ems.RoundCeil)
		if clamped <= 0 || clamped < floor-1e-9 || clamped >= current-1e-9 {
			return 0, false
		}
	} else {
		ceil := ems.RoundTick(base*(1+cap), tick, ems.RoundFloor)
		if clamped > ceil+1e-9 || clamped <= current+1e-9 {
			return 0, false
		}
	}
	return clamped, true
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
