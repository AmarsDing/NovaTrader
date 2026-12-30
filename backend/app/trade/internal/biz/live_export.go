package biz

// =============================================================================
// 实盘多通道出口链（trade/biz ← LiveBroker: MiniQMT 主 / 东财文件单 emfile 备）
// 契约（对齐 M13 设计 T03 与 M09 文件单 / MiniQMT / UNKNOWN 纪律）：
//   - 三道闸（BrokerConnected / LiveEnabled / 运行证据准入）仍在 place() 拦截；
//     闸后委托进 pending_confirm，30 秒人工确认窗不变（或按 L0-L3 自主闸门路由）。
//   - 出口只发生在确认与撤单两条链，按「先落本地意图、后发柜台、再把传输回执
//     入账」组织：confirm 先把 submitted 落库（第一笔账本事务），网络调用在账本
//     事务之外，回执再入第二笔事务——发布永远发生在意图已持久化之后。
//   - UNKNOWN 纪律：订单保持非终态 + order_trail 记 transport_unknown +
//     notify critical，绝不自动重发；处置只许按原 ClientOrderID 只读查询。
//   - 明确错误（网关 4xx 语义拒绝、本地非法载荷）意味委托确定未发布：
//     委托 → rejected（出口失败）+ notify critical。
//   - 撤单对称：实盘撤单由柜台撤单回报落定终态 cancelled；追价超时撤单先入
//     StatusCancelling 中间态，防止重复撤单且仅在收到确认终态 CANCELLED 回执并
//     核验未成交数量后才重报。
// =============================================================================

import (
	"context"
	"fmt"

	"server/pkg/brokerif/remote"
	"server/pkg/events"
)

// FileBroker 是东财文件单出口端口（兼容旧装配与单测）；推荐经 AttachLiveBroker 挂载。
type FileBroker interface {
	Submit(ctx context.Context, order remote.Order) (remote.Receipt, error)
	Cancel(ctx context.Context, requestID, sid string) (remote.Receipt, error)
}

// AttachLiveBroker 把统一实盘通道（MiniQMT 主 / emfile 备）挂进引擎。
func (e *Engine) AttachLiveBroker(b LiveBroker) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.clearLiveProofLocked()
	e.liveBroker = b
}

// SetLiveBlocked 记下实盘通道被停用的原因，拒单时直接告诉用户，而不是笼统说「未接入」。
func (e *Engine) SetLiveBlocked(reason string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.liveBlocked = reason
}

// AttachFileBroker 兼容旧装配口：将东财文件单出口适配为 LiveBroker 后挂载。
func (e *Engine) AttachFileBroker(b FileBroker) {
	e.AttachLiveBroker(NewEMFileLiveBroker(b))
}

// LiveChannelName 返回当前已装配的实盘通道名；未装配时返回空串。
func (e *Engine) LiveChannelName() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.liveBroker == nil {
		return ""
	}
	return e.liveBroker.ChannelName()
}

func (e *Engine) liveChannelNameLocked() string {
	if e.liveBroker == nil {
		return ""
	}
	return e.liveBroker.ChannelName()
}

const (
	trailExportPublished    = "文件单已发布，等待柜台回报"
	trailCancelPublished    = "撤单文件已发布，等待柜台撤单回报"
	trailQMTExportPublished = "MiniQMT 委托已受理，等待柜台回报"
	trailQMTCancelPublished = "MiniQMT 撤单已提交，等待柜台终态确认"
	trailTransportUnknown   = "transport_unknown"
	notifyExportUnknown     = "实盘委托传输回执未知"
	notifyExportFailed      = "实盘委托出口失败"
	notifyCancelUnknown     = "实盘撤单传输回执未知"
	notifyCancelFailed      = "实盘撤单出口失败"
)

func submitPublishedTrail(channel string) string {
	if channel == ChannelQMT {
		return trailQMTExportPublished
	}
	return trailExportPublished
}

func cancelPublishedTrail(channel string) string {
	if channel == ChannelQMT {
		return trailQMTCancelPublished
	}
	return trailCancelPublished
}

func cancelRequestID(clientOrderID string) string {
	return clientOrderID + "#cancel"
}

func clipRunes(s string, n int) string {
	if len([]rune(s)) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

func isAcceptedSubmitState(state string) bool {
	switch state {
	case "FILE_PUBLISHED", "ACKNOWLEDGED", "PENDING", "SUBMITTED", "PARTIAL", "FILLED":
		return true
	default:
		return false
	}
}

func isAcceptedCancelState(rcpt LiveCancelReceipt) bool {
	if rcpt.State == "FILE_PUBLISHED" || rcpt.State == "CANCELLED" || rcpt.State == "CANCELLING" {
		return true
	}
	return rcpt.Cancelled && rcpt.State != "UNKNOWN"
}

// settleLiveSubmit 在账本事务之外向实盘通道发单，再把传输回执入第二笔事务。
func (e *Engine) settleLiveSubmit(ctx context.Context, order Order) (Order, error) {
	broker := e.liveBroker
	e.guard.markSubmitted(order.ClientOrderID, e.clock())
	var receipt LiveSubmitReceipt
	var serr error
	if broker == nil {
		serr = fmt.Errorf("%w: 实盘券商出口未装配", ErrInvalid)
	} else if !e.set.BrokerConnected || !e.set.LiveEnabled || !e.liveProofLocked() || order.Channel != e.liveProofChannel {
		serr = fmt.Errorf("%w: 发布前授权或对账状态已失效", ErrInvalid)
	} else {
		receipt, serr = broker.SubmitLive(ctx, order)
	}
	err := e.withLedger(ctx, "global", func(c context.Context) error {
		var err error
		order, err = e.recordSubmitReceipt(c, broker, order, receipt, serr)
		return err
	})
	return order, err
}

// recordSubmitReceipt 按 UNKNOWN 纪律把提交回执入账（第二笔账本事务内）。
// 三类归属只按传输证据裁决：受理/发布、结局未知、明确失败。
func (e *Engine) recordSubmitReceipt(c context.Context, broker LiveBroker, order Order, receipt LiveSubmitReceipt, serr error) (Order, error) {
	if serr == nil && isAcceptedSubmitState(receipt.State) {
		batch := Batch{Trails: []Trail{{ClientOrderID: order.ClientOrderID, Status: order.Status, Note: submitPublishedTrail(order.Channel)}}}
		if err := e.store.Commit(c, batch); err != nil {
			return Order{}, err
		}
		return order, nil
	}
	isUnknown := serr == nil || (broker != nil && broker.IsTransportUnknown(serr)) || remote.IsTransportUnknown(serr)
	if isUnknown {
		cause := receipt.Reason
		if serr != nil {
			cause = serr.Error()
		}
		batch := Batch{
			Trails: []Trail{{ClientOrderID: order.ClientOrderID, Status: order.Status, Note: trailTransportUnknown}},
			Events: []Event{notifyCritical("trade:live-export-unknown:"+order.ClientOrderID, notifyExportUnknown,
				fmt.Sprintf("委托 %s %s %s %d股 @%.2f 的实盘传输结局未知（%s）。严禁重发同一 ClientOrderID；请只读查询原委托并核对成交回报。",
					order.ClientOrderID, order.Symbol, order.Side, order.Volume, order.Price, clipRunes(cause, 120)))},
		}
		if err := e.store.Commit(c, batch); err != nil {
			return Order{}, err
		}
		return order, nil
	}
	order.Status = StatusRejected
	order.Reason = clipRunes("出口失败："+serr.Error(), 180)
	batch := Batch{
		Orders: []Order{order},
		Trails: []Trail{{ClientOrderID: order.ClientOrderID, Status: order.Status, Note: order.Reason}},
		Events: []Event{
			{Subject: events.SubjectTradeOrder, Payload: orderPayload(order)},
			notifyCritical("trade:live-export-failed:"+order.ClientOrderID, notifyExportFailed,
				fmt.Sprintf("委托 %s 被实盘通道明确拒绝：%s。委托未发出；请人工核对后重新下单。", order.ClientOrderID, order.Reason)),
		},
	}
	if err := e.store.Commit(c, batch); err != nil {
		return Order{}, err
	}
	return order, nil
}

// settleLiveCancel 发撤单请求并把回执入账：本地不预支终态，柜台撤单回报经
// 归并器落定 cancelled。cause 只进人核文案，不改语义。
func (e *Engine) settleLiveCancel(ctx context.Context, order Order, cause string) (Order, error) {
	broker := e.liveBroker
	track := e.guard.cancel(order.ClientOrderID)
	var receipt LiveCancelReceipt
	var serr error
	if broker == nil {
		serr = fmt.Errorf("%w: 实盘券商出口未装配", ErrInvalid)
	} else {
		receipt, serr = broker.CancelLive(ctx, track.requestID(order.ClientOrderID), order)
	}
	err := e.withLedger(ctx, "global", func(c context.Context) error {
		fresh, ok, err := e.store.LoadOrder(c, order.ClientOrderID)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		order, err = e.recordCancelReceipt(c, broker, fresh, receipt, serr, cause)
		return err
	})
	return order, err
}

// recordCancelReceipt 把撤单回执入账（第二笔账本事务内）。撤单请求发出后本地
// 不预支终态 cancelled：真值由柜台撤单回报落定。若处于 StatusCancelling 且收到
// 明确拒绝（非 transport_unknown），则回退到原活动态以便继续监控。
func (e *Engine) recordCancelReceipt(c context.Context, broker LiveBroker, order Order, receipt LiveCancelReceipt, serr error, cause string) (Order, error) {
	track := e.guard.cancel(order.ClientOrderID)
	if serr == nil && isAcceptedCancelState(receipt) {
		track.sentAt = e.clock()
		batch := Batch{Trails: []Trail{{ClientOrderID: order.ClientOrderID, Status: order.Status, Note: cancelPublishedTrail(order.Channel)}}}
		if err := e.store.Commit(c, batch); err != nil {
			return Order{}, err
		}
		return order, nil
	}
	isUnknown := serr == nil || (broker != nil && broker.IsTransportUnknown(serr)) || remote.IsTransportUnknown(serr)
	if isUnknown {
		// 结局未知不自动重发；cancelStalled 用柜台回报判断是否仍有效后才允许下一次。
		track.sentAt = e.clock()
		detail := receipt.Reason
		if serr != nil {
			detail = serr.Error()
		}
		batch := Batch{
			Trails: []Trail{{ClientOrderID: order.ClientOrderID, Status: order.Status, Note: trailTransportUnknown}},
			Events: []Event{notifyCritical("trade:live-cancel-unknown:"+order.ClientOrderID, notifyCancelUnknown,
				fmt.Sprintf("委托 %s 的撤单（%s）传输结局未知（%s）。严禁盲目重发撤单；请只读查询委托回报。",
					order.ClientOrderID, cause, clipRunes(detail, 120)))},
		}
		if err := e.store.Commit(c, batch); err != nil {
			return Order{}, err
		}
		return order, nil
	}
	track.fail(e.clock(), false)
	note := clipRunes("撤单出口失败："+serr.Error(), 180)
	batch := Batch{
		Trails: []Trail{{ClientOrderID: order.ClientOrderID, Status: order.Status, Note: note}},
		Events: []Event{notifyCritical("trade:live-cancel-failed:"+order.ClientOrderID, notifyCancelFailed,
			fmt.Sprintf("委托 %s 的撤单（%s）被实盘通道明确拒绝：%s。撤单未发出，委托仍在柜台有效；请人工处置。",
				order.ClientOrderID, cause, note))},
	}
	if order.Status == StatusCancelling {
		order.Status = workingStatus(order)
		order.Reason = note
		batch.Orders = []Order{order}
		batch.Events = append(batch.Events, Event{Subject: events.SubjectTradeOrder, Payload: orderPayload(order)})
	}
	if err := e.store.Commit(c, batch); err != nil {
		return Order{}, err
	}
	return order, nil
}

// notifyCritical 组装 notify.request 事件载荷（level=critical 与 notify 分类器、
// category=trade 与告警分级口径对齐；dedup_key 按委托归并防告警风暴）。
func notifyCritical(dedup, title, body string) Event {
	return Event{Subject: events.SubjectNotifyRequest, Payload: map[string]any{
		"level": "critical", "category": "trade", "title": title, "body": body, "dedup_key": dedup,
	}}
}
