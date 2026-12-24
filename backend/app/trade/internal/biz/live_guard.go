package biz

import (
	"context"
	"fmt"
	"strings"
	"time"

	"server/pkg/brokerif"
)

const (
	cancelRetryBase = 5 * time.Second
	cancelRetryMax  = 60 * time.Second
	// cancelStallWindow 内柜台仍报委托有效，说明这次撤单没有生效。
	cancelStallWindow = 30 * time.Second
	// reconcileSettle 是发单、成交、撤单到柜台快照之间的正常时差；期间的差异先观察不停机。
	reconcileSettle = 15 * time.Second
)

// liveGuard 保存实盘在途委托的进程内证据。只影响节奏与告警，不是账本：
// 丢失（重启）的后果只是多等一个观察窗或多发一次幂等撤单。由 Engine.mu 串行。
type liveGuard struct {
	submittedAt map[string]time.Time
	cancels     map[string]*cancelTrack
	diffSince   map[string]time.Time
	fillAt      map[string]time.Time // 标的最近一次柜台成交入账时刻：持仓/资金快照常晚于成交回报
	trueUpDay   string
	trueUpSum   float64
}

type cancelTrack struct {
	generation int             // 传输身份代次：网关按 request_id 去重，被拒后同号重发不会产生新的撤单文件
	failures   int             // 连续失败次数，决定退避
	rejected   map[string]bool // 已处理的柜台拒撤回报（回报文件是当日累计流，会反复读到）
	sentAt     time.Time       // 最近一次已受理或结局未知的撤单时刻
	nextAt     time.Time       // 早于此刻不自动重撤
	manual     bool            // 人工撤单：成功后不得再追价重报
}

func (g *liveGuard) cancel(id string) *cancelTrack {
	if g.cancels == nil {
		g.cancels = map[string]*cancelTrack{}
	}
	t := g.cancels[id]
	if t == nil {
		t = &cancelTrack{}
		g.cancels[id] = t
	}
	return t
}

func (g *liveGuard) markSubmitted(id string, at time.Time) {
	if g.submittedAt == nil {
		g.submittedAt = map[string]time.Time{}
	}
	g.submittedAt[id] = at
}

func (g *liveGuard) markFill(symbol string, at time.Time) {
	if g.fillAt == nil {
		g.fillAt = map[string]time.Time{}
	}
	g.fillAt[symbol] = at
}

// movingSymbols 是当前差异可由时差解释的标的：有在途委托，或刚刚成交。
func (g *liveGuard) movingSymbols(active []Order, now time.Time) map[string]bool {
	out := map[string]bool{}
	for _, o := range active {
		out[o.Symbol] = true
	}
	for sym, at := range g.fillAt {
		if now.Before(at.Add(reconcileSettle)) {
			out[sym] = true
		} else {
			delete(g.fillAt, sym)
		}
	}
	return out
}

func (g *liveGuard) forget(id string) {
	delete(g.submittedAt, id)
	delete(g.cancels, id)
}

func (t *cancelTrack) fail(now time.Time, consumed bool) {
	if consumed {
		t.generation++
	}
	t.failures++
	wait := cancelRetryBase
	for i := 1; i < t.failures && wait < cancelRetryMax; i++ {
		wait *= 2
	}
	if wait > cancelRetryMax {
		wait = cancelRetryMax
	}
	t.sentAt, t.nextAt = time.Time{}, now.Add(wait)
}

func (t *cancelTrack) newRejection(ids []string) bool {
	fresh := false
	for _, id := range ids {
		if t.rejected[id] {
			continue
		}
		if t.rejected == nil {
			t.rejected = map[string]bool{}
		}
		t.rejected[id], fresh = true, true
	}
	return fresh
}

func (t *cancelTrack) requestID(clientOrderID string) string {
	id := cancelRequestID(clientOrderID)
	if t.generation > 0 {
		id = fmt.Sprintf("%s%d", id, t.generation+1)
	}
	return id
}

// protectiveOrder 识别风控触发的减仓单（止损/止盈/强平）。
func protectiveOrder(o Order) bool {
	return o.Side == string(brokerif.Sell) && o.Operator == "risk"
}

func (e *Engine) protectiveBlocked(o Order, reason string) Event {
	day := e.clock().Format("2006-01-02")
	return notifyCritical("trade:protective-exit-blocked:"+o.Book+":"+o.Symbol+":"+day, "保护性卖出未执行",
		fmt.Sprintf("%s %s %d股 @%.3f 的止损/风控卖出没有发出：%s。持仓仍在，请立即人工处理。",
			accountOf(o.Book), o.Symbol, o.Volume, o.Price, clipRunes(reason, 100)))
}

// liveGateRevoked 返回待发出实盘委托必须作废的原因；空串表示放行条件仍成立。
// 这些都是用户主动收回的授权，恢复后应重新下单，不能复活旧单。
func (e *Engine) liveGateRevoked(ctx context.Context, order Order) (string, error) {
	if !e.set.LiveEnabled {
		return "实盘授权已撤销，未发出的委托作废", nil
	}
	buy := order.Side == string(brokerif.Buy)
	if e.hitl != nil {
		aut := e.hitl.GetAutonomy()
		if aut.Level == AutonomyL0 {
			return "已切到 L0 观察模式，未发出的委托作废", nil
		}
		if buy && aut.MacroMaxPos <= 0 {
			return "宏观总仓位上限已降为 0，未发出的买单作废", nil
		}
	}
	if buy {
		cash, err := e.cash(ctx, order.Book)
		if err != nil {
			return "", err
		}
		if cash.OpenHalted {
			return "已停止开仓，未发出的买单作废", nil
		}
	}
	return "", nil
}

// liveChannelReady 要求委托仍由下单时选定的通道发出。通道恢复后可在确认窗内再次确认。
func (e *Engine) liveChannelReady(order Order) error {
	if e.liveBroker == nil {
		return fmt.Errorf("%w: 实盘券商出口未装配", ErrInvalid)
	}
	now := e.liveChannelNameLocked()
	if now == "" {
		return fmt.Errorf("%w: 当前没有可用的实盘通道", ErrInvalid)
	}
	if order.Channel != "" && order.Channel != now {
		return fmt.Errorf("%w: 委托绑定通道 %s 当前不可用（现为 %s），不改道发送；请等待恢复或重新下单", ErrInvalid, order.Channel, now)
	}
	return nil
}

// inheritsConfirm 判定追价子单能否沿用原单的人工确认：只限风控减仓单、同一通道，
// 数量由调用方限定为原单剩余、价格限定在 ChaseCap 内。买单与手动单仍逐笔确认。
func (e *Engine) inheritsConfirm(parent Order) bool {
	return parent.Book == BookLive && protectiveOrder(parent) && e.liveChannelReady(parent) == nil
}

// workingStatus 是撤单失败后应回到的在途状态。
func workingStatus(o Order) string {
	if o.Filled > 0 {
		return StatusPartial
	}
	return StatusSubmitted
}

func brokerWorkingState(state string) bool {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "PENDING", "ACKNOWLEDGED", "PARTIAL":
		return true
	}
	return false
}

// cancelStalled 报告撤单发出后柜台仍持续报委托有效——撤单没有生效，应回到在途态重试，
// 而不是永远停在 cancelling。重启后没有发送时刻，从首次看到该证据起算。
func (e *Engine) cancelStalled(order Order, row BrokerOrderReport, asOf time.Time) bool {
	if order.Status != StatusCancelling || !brokerWorkingState(row.State) {
		return false
	}
	if asOf.IsZero() {
		asOf = e.clock()
	}
	t := e.guard.cancel(order.ClientOrderID)
	if t.sentAt.IsZero() {
		t.sentAt = asOf
		return false
	}
	return !asOf.Before(t.sentAt.Add(cancelStallWindow))
}
