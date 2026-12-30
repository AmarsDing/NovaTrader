package biz

import (
	"context"
	"fmt"
	"math"
	"server/pkg/market"
	stockSymbol "server/pkg/symbol"
	"time"
)

func (e *Engine) ApplyBar(ctx context.Context, account, symbol string, q Quote) (out []Order, err error) {
	result, err := e.ApplySourceBar(ctx, account, symbol, q)
	return result.Orders, err
}

type BarApplication struct {
	Orders   []Order
	Consumed bool
}

func (e *Engine) ApplySourceBar(ctx context.Context, account, symbol string, q Quote) (result BarApplication, err error) {
	var out []Order
	e.mu.Lock()
	defer e.mu.Unlock()
	err = e.withLedger(ctx, "global", func(c context.Context) error {
		book, err := bookOf(account)
		if err != nil || book != BookPaper {
			return fmt.Errorf("%w: only SIM may match source bars", ErrInvalid)
		}
		parsed, err := stockSymbol.Parse(symbol)
		if err != nil || parsed.Tongdaxin() != symbol {
			return fmt.Errorf("%w: canonical SIM bar symbol required", ErrInvalid)
		}
		// Zero-time quotes belong to existing isolated/manual simulation paths.
		// The runtime consumer requires source time before it calls this method.
		if q.Time.IsZero() {
			out, err = e.applyBar(c, account, symbol, q)
			result.Consumed = err == nil
			return err
		}
		if q.Close <= 0 || math.IsNaN(q.Close) || math.IsInf(q.Close, 0) || !q.Time.Equal(q.Time.UTC().Truncate(time.Minute)) {
			return fmt.Errorf("%w: validated SIM minute close/time required", ErrInvalid)
		}
		cursor, ok := e.store.(SimBarStore)
		if !ok {
			return fmt.Errorf("%w: durable SIM bar cursor unavailable", ErrInvalid)
		}
		start := q.Time.UTC().Truncate(time.Minute)
		last, err := cursor.LastConsumedSimBar(c, book, symbol)
		if err != nil {
			return err
		}
		if !start.After(last) {
			return nil
		}
		if !last.IsZero() && market.DateOf(start).Equal(market.DateOf(last)) {
			next, ok := market.NextSlot(last)
			if !ok || !next.Equal(start) {
				return fmt.Errorf("%w: %s 分钟断档 %s 至 %s，禁止跨缺口撮合", ErrInvalid, symbol, last.Format(time.RFC3339), start.Format(time.RFC3339))
			}
		}
		out, err = e.applyBar(c, account, symbol, q)
		if err != nil {
			return err
		}
		err = cursor.AdvanceSimBar(c, book, symbol, start, q.Close)
		result.Consumed = err == nil
		return err
	})
	result.Orders = out
	if err != nil {
		result.Consumed = false
	}
	return
}
func (e *Engine) Cancel(ctx context.Context, id string) (out Order, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	err = e.withLedger(ctx, "global", func(c context.Context) error { out, err = e.cancelOrder(c, id); return err })
	if err != nil || out.Book != BookLive || (out.Status != StatusSubmitted && out.Status != StatusPartial && out.Status != StatusCancelling) {
		return out, err
	}
	// M13-T03 撤单第二段：账本事务之外发撤单文件，回执另起一笔事务入账；
	// 本地不预支终态，柜台撤单回报经归并器落定。
	e.guard.cancel(out.ClientOrderID).manual = true
	return e.settleLiveCancel(ctx, out, "人工撤单")
}
func (e *Engine) Confirm(ctx context.Context, id string) (out Order, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var refuse error
	err = e.withLedger(ctx, "global", func(c context.Context) error { out, refuse, err = e.confirm(c, id); return err })
	if err == nil && refuse != nil {
		return Order{}, refuse
	}
	if err != nil || out.Book != BookLive || out.Status != StatusSubmitted {
		return out, err
	}
	// M13-T03 出口第二段：本地 submitted 已落库，账本事务之外写文件单，
	// 传输回执（发布/UNKNOWN/明确失败）再入第二笔事务——绝不自动重发。
	return e.settleLiveSubmit(ctx, out)
}
func (e *Engine) Snapshot(ctx context.Context, account string) (out AccountView, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	err = e.withLedger(ctx, "global", func(c context.Context) error { out, err = e.snapshotAccount(c, account); return err })
	return
}
func (e *Engine) RollDay(ctx context.Context, account string) (out AccountView, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	err = e.withLedger(ctx, "global", func(c context.Context) error { out, err = e.rollDay(c, account); return err })
	return
}
func (e *Engine) Reconcile(ctx context.Context, account string, remote []RemotePosition) (matched bool, diffs []string, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	err = e.withLedger(ctx, "global", func(c context.Context) error { matched, diffs, err = e.reconcile(c, account, remote); return err })
	return
}
func (e *Engine) ExpireConfirms(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.withLedger(ctx, "global", e.expireConfirms)
}
func (e *Engine) SweepWorking(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	var liveDue []Order
	err := e.withLedger(ctx, "global", func(c context.Context) error {
		var err error
		liveDue, err = e.sweepWorking(c)
		return err
	})
	if err != nil {
		return err
	}
	for _, order := range liveDue {
		// 实盘超时盯盘单只发撤单文件；本地与追价重报都等柜台撤单回报。
		if _, err := e.settleLiveCancel(ctx, order, "超时撤单"); err != nil {
			return err
		}
	}
	return nil
}
