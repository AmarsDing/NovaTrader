// 实盘回报轮询回路：交易时段 2s / 非交易时段 30s 拉取实盘通道（MiniQMT 主通道的
// PollEvents + Snapshot，或降级 emfile 的 broker-gw 快照），交给 biz.ApplyBrokerReport 归并入账。
//
// 纪律（对齐 M13 设计 T04 与包级 live_channel 注释）：
//   - broker 未连接（健康链 Tracker 停在 idle/down）时明示休眠——不发起调用、
//     不算失败，只按既定节拍等健康探测把它拉回 connected；
//   - 快照解析失败 = 数据纪律异常：记日志跳过整帧，绝不把坏帧当空帧入账；
//   - 归并结果（入账/重放/孤儿/对账）只走 biz.ReportOutcome 落日志与观测，
//     每条链路同一根 trace，事件走 outbox（同事务）。
package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"server/app/trade/internal/biz"
	"server/pkg/brokerif"
	"server/pkg/brokerif/qmt"
	"server/pkg/brokerif/remote"
	"server/pkg/events"
	"server/pkg/observe"
	"server/pkg/symbol"
	"server/pkg/tradecal"
)

// ReportSource 是东财文件单实盘回报的只读来源：remote.Client 天然实现，
// 测试注入 broker-gw simulator 语义的回放器（同一协议载荷，不经网络）。
type ReportSource interface {
	Snapshot(context.Context) (json.RawMessage, error)
}

const (
	reportTickTrading    = 2 * time.Second
	reportTickNonTrading = 30 * time.Second
)

// reportSource 选择 emfile 回报来源：测试注入优先，否则用装配好的 emfile 客户端。
func (r *Runner) reportSource() ReportSource {
	if r.reportSrc != nil {
		return r.reportSrc
	}
	if r.live != nil && r.live.Client != nil {
		return r.live.Client
	}
	return nil
}

func (r *Runner) hasReportChannel() bool {
	return (r.live != nil && r.live.QMTClient != nil) || r.reportSource() != nil
}

// reportLoop 与 loop/liveProbeLoop 同一派发纪律：Start 内统一 wg.Add+go，
// ctx 取消即退出。通道未装配时如实缺席不占循环。
func (r *Runner) reportLoop(ctx context.Context) {
	if !r.hasReportChannel() {
		return
	}
	next := time.Duration(0)
	for {
		timer := time.NewTimer(next)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		next = r.reportInterval(ctx)
		c, cancel := context.WithTimeout(ctx, 2*remoteCallBudget())
		tick := r.reportOnce(c)
		cancel()
		if tick.err != nil && ctx.Err() == nil {
			r.log.Warnf("broker report: %v", tick.err)
			continue
		}
		if tick.dormant {
			r.log.Debugf("broker report dormant: %s", tick.reason)
			continue
		}
		if tick.merged || len(tick.out.SectionsSkipped) > 0 {
			r.log.Infof("broker report %s: fills=%d replay=%d orders=%d unknown=%d orphans=%d skipped=%v halting=%v",
				tick.out.Account, tick.out.FillsApplied, tick.out.FillsReplayed, tick.out.OrdersAdvanced,
				tick.out.OrdersUnknown, len(tick.out.Orphans), tick.out.SectionsSkipped, tick.halted())
		}
	}
}

func remoteCallBudget() time.Duration { return 10 * time.Second }

// reportInterval 按上海日历选节拍：交易时段 2s，其余 30s；日历不识别的年份
// 按非交易时段处理（tradecal 包级纪律：不自己猜盘中）。
func (r *Runner) reportInterval(ctx context.Context) time.Duration {
	if ctx.Err() != nil {
		return reportTickNonTrading
	}
	now := time.Now()
	if r.now != nil {
		now = r.now()
	}
	session, err := tradecal.Default.SessionAt(now)
	if err == nil && session.Trading {
		return reportTickTrading
	}
	return reportTickNonTrading
}

type reportTick struct {
	dormant bool
	reason  string
	merged  bool
	out     biz.ReportOutcome
	err     error
}

func (t reportTick) halted() bool {
	return t.out.Reconciled != nil && !*t.out.Reconciled
}

// reportOnce 执行一拍：优先消费 MiniQMT 主通道（PollEvents + Snapshot），
// 主通道未配置或停机时再走 emfile 备通道。错误全部显式返回，「没取到」不写成「没有」。
func (r *Runner) reportOnce(ctx context.Context) (tick reportTick) {
	if r.live != nil && r.live.QMTClient != nil {
		qmtActive := true
		if r.live.QMTTracker != nil {
			st, _ := r.live.QMTTracker.Current()
			if st == brokerif.Idle || st == brokerif.Down {
				qmtActive = false
			}
		}
		if qmtActive {
			return r.qmtReportOnce(ctx)
		}
		if r.e != nil && r.e.HasStore() {
			r.e.SetBrokerConnected(false)
			return reportTick{dormant: true, reason: "主通道离线，禁止归并其他账户回报"}
		}
		if r.reportSource() == nil {
			st, _ := r.live.QMTTracker.Current()
			return reportTick{dormant: true, reason: "MiniQMT 未连接（" + string(st) + "），回报轮询休眠"}
		}
	}
	src := r.reportSource()
	if src == nil {
		return reportTick{dormant: true, reason: "实盘回报通道未装配"}
	}
	if tr := r.liveTracker(); tr != nil {
		status, _ := tr.Current()
		if status == brokerif.Idle || status == brokerif.Down {
			return reportTick{dormant: true, reason: "broker 未连接（" + string(status) + "），回报轮询休眠"}
		}
	}
	done := observe.ForService("trade").Op("broker_report").Begin()
	raw, err := src.Snapshot(ctx)
	if err != nil {
		done(observe.Failed)
		tick.err = err
		return tick
	}
	rep, err := parseBrokerReport(raw, r.reportAccount())
	if err != nil {
		done(observe.Rejected)
		tick.err = err
		return tick
	}
	ctx = events.OpenTrace(ctx)
	out, err := r.e.ApplyBrokerReport(ctx, rep)
	if err != nil {
		observe.FinishError(done, err)
		tick.err = err
		return tick
	}
	done(observe.Succeeded)
	tick.out, tick.merged = out, true
	return tick
}

// qmtReportOnce 拉取 MiniQMT 异步事件队列（PollEvents）+ 实时快照（Snapshot），
// 合并成交与委托终态后归并进 Engine.ApplyBrokerReport，并在归并成功后推进事件游标。
func (r *Runner) qmtReportOnce(ctx context.Context) (tick reportTick) {
	if r.live == nil || r.live.QMTClient == nil {
		return reportTick{dormant: true, reason: "MiniQMT 通道未装配"}
	}
	done := observe.ForService("trade").Op("broker_report").Begin()
	r.qmtSeqMu.Lock()
	since := r.qmtEventSeq
	r.qmtSeqMu.Unlock()

	evRes, evErr := r.live.QMTClient.PollEvents(ctx, since, 200)
	snap, err := r.live.QMTClient.Snapshot(ctx)
	if err != nil {
		done(observe.Failed)
		tick.err = err
		return tick
	}
	var polled []qmt.BrokerEvent
	if evErr == nil {
		polled = evRes.Events
	}
	rep := qmtSnapshotToBrokerReport(snap, polled)
	ctx = events.OpenTrace(ctx)
	out, err := r.e.ApplyBrokerReport(ctx, rep)
	if err != nil {
		observe.FinishError(done, err)
		tick.err = err
		return tick
	}
	if evErr == nil && evRes.NextSeq > since {
		r.qmtSeqMu.Lock()
		if evRes.NextSeq > r.qmtEventSeq {
			r.qmtEventSeq = evRes.NextSeq
		}
		r.qmtSeqMu.Unlock()
	}
	done(observe.Succeeded)
	tick.out, tick.merged = out, true
	return tick
}

// qmtSnapshotToBrokerReport 将 MiniQMT 的 AccountSnapshot 与 PollEvents 增量回调事件
// 合并转换为 biz.BrokerReport，供 Engine.ApplyBrokerReport 幂等入账成交、推进委托状态
// （含 StatusCancelling → StatusCancelled 终态确认触发追价重报）与持仓对账。
func qmtSnapshotToBrokerReport(snap qmt.AccountSnapshot, evs []qmt.BrokerEvent) biz.BrokerReport {
	asOf := time.Now()
	if snap.ObservedAt > 0 {
		asOf = time.Unix(int64(snap.ObservedAt), 0)
	}
	rep := biz.BrokerReport{Channel: biz.ChannelQMT, SnapshotReady: true,
		Account: snap.AccountID,
		AsOf:    asOf,
		Orders: biz.ReportSection[biz.BrokerOrderReport]{
			Ready: true,
		},
		Executions: biz.ReportSection[biz.BrokerExecution]{
			Ready: true,
		},
		Positions: biz.ReportSection[biz.RemotePosition]{
			Ready: true,
		},
		Cash: biz.ReportSection[biz.BrokerCash]{
			Ready: true,
			Records: []biz.BrokerCash{{
				Balance:   snap.Balance,
				Available: snap.Available,
				Frozen:    snap.Frozen,
			}},
		},
	}

	for _, p := range snap.Positions {
		sym := p.Symbol
		if parsed, err := symbol.Parse(sym); err == nil {
			sym = parsed.Tongdaxin()
		}
		rep.Positions.Records = append(rep.Positions.Records, biz.RemotePosition{
			Symbol:    sym,
			Quantity:  p.Quantity,
			Available: p.Available,
		})
	}

	orderIdx := make(map[string]int, len(snap.Orders))
	upsertOrder := func(o qmt.OrderReceipt) {
		sid := strings.TrimSpace(o.ClientID)
		if sid == "" {
			return
		}
		sym := o.Symbol
		if parsed, err := symbol.Parse(sym); err == nil {
			sym = parsed.Tongdaxin()
		}
		row := biz.BrokerOrderReport{
			SID:          sid,
			Symbol:       sym,
			Side:         strings.ToLower(strings.TrimSpace(o.Side)),
			State:        strings.ToUpper(strings.TrimSpace(o.State)),
			Price:        o.Price,
			PriceType:    o.PriceType,
			Volume:       o.Volume,
			Filled:       o.FilledVolume,
			RejectDetail: o.Reason,
		}
		if idx, exists := orderIdx[sid]; exists {
			rep.Orders.Records[idx] = row
		} else {
			orderIdx[sid] = len(rep.Orders.Records)
			rep.Orders.Records = append(rep.Orders.Records, row)
		}
	}
	for _, o := range snap.Orders {
		upsertOrder(o)
	}

	execSeen := make(map[string]bool, len(snap.Trades))
	addTrade := func(tr qmt.TradeReceipt) {
		eid := strings.TrimSpace(tr.ExecID)
		// 成交编号跨委托、跨市场会重复，去重身份必须带委托号。
		key := strings.TrimSpace(tr.ClientID) + "|" + eid
		if eid == "" || execSeen[key] {
			return
		}
		execSeen[key] = true
		sym := tr.Symbol
		if parsed, err := symbol.Parse(sym); err == nil {
			sym = parsed.Tongdaxin()
		}
		amt := tr.Amount
		if amt <= 0 && tr.Volume > 0 && tr.Price > 0 {
			amt = tr.Price * float64(tr.Volume)
		}
		rep.Executions.Records = append(rep.Executions.Records, biz.BrokerExecution{
			SID:    strings.TrimSpace(tr.ClientID),
			ExecID: eid,
			Symbol: sym,
			Side:   strings.ToLower(strings.TrimSpace(tr.Side)),
			Kind:   "FILL",
			Qty:    tr.Volume,
			Price:  tr.Price,
			Amount: amt,
		})
	}
	for _, tr := range snap.Trades {
		addTrade(tr)
	}

	// 合并异步回调队列（PollEvents）中的最新 order/trade 事件，确保实时终态与成交不遗漏。
	for _, ev := range evs {
		switch ev.Type {
		case "order":
			var o qmt.OrderReceipt
			if err := json.Unmarshal(ev.Payload, &o); err == nil {
				upsertOrder(o)
			}
		case "trade":
			var tr qmt.TradeReceipt
			if err := json.Unmarshal(ev.Payload, &tr); err == nil {
				addTrade(tr)
			}
		case "cancel_error":
			// 柜台拒绝撤单：委托仍有效，必须让本地从 cancelling 回到在途态。
			var ce struct {
				ClientID string `json:"client_id"`
			}
			if err := json.Unmarshal(ev.Payload, &ce); err == nil && strings.TrimSpace(ce.ClientID) != "" {
				rep.Executions.Records = append(rep.Executions.Records, biz.BrokerExecution{
					SID: strings.TrimSpace(ce.ClientID), ExecID: fmt.Sprintf("cancel-error-%d", ev.Seq), Kind: "CANCEL_REJECTED",
				})
			}
		}
	}
	return rep
}

func (r *Runner) liveTracker() *brokerif.Tracker {
	if r.live == nil {
		return nil
	}
	return r.live.Tracker
}

func (r *Runner) reportAccount() string {
	if r.live != nil && r.live.Client != nil {
		return r.live.Client.Account()
	}
	return r.reportAcct
}

// parseBrokerReport 把协议快照翻成 biz 归并输入：各节按自身新鲜度独立置位，
// 数据纪律的「没取到≠没有」由节级 Ready 显式承载。
func parseBrokerReport(raw json.RawMessage, account string) (biz.BrokerReport, error) {
	snap, err := remote.ParseSnapshot(raw, account)
	if err != nil {
		return biz.BrokerReport{}, err
	}
	rep := biz.BrokerReport{Account: snap.AccountID, AsOf: snap.Observed, Channel: biz.ChannelEMFile, SnapshotReady: snap.Ready}
	rep.Orders.Ready = snap.Orders.Ready()
	rep.Orders.Reason = sectionReason("order_status.csv", snap.Orders.Available, snap.Orders.Fresh, snap.Orders.Reason)
	for _, row := range snap.Orders.Records {
		side, err := row.Side()
		if err != nil {
			return biz.BrokerReport{}, err
		}
		rep.Orders.Records = append(rep.Orders.Records, biz.BrokerOrderReport{
			SID: row.SID, Symbol: row.Symbol, Side: side, State: row.State,
			Price: priceOf(row.Price), Volume: row.Volume, Filled: row.FilledVolume,
			RejectDetail: row.RejectDetail,
		})
	}
	rep.Executions.Ready = snap.Executions.Ready()
	rep.Executions.Reason = sectionReason("execution_report.csv", snap.Executions.Available, snap.Executions.Fresh, snap.Executions.Reason)
	for _, row := range snap.Executions.Records {
		report := biz.BrokerExecution{SID: row.SID, ExecID: row.ExecID, Symbol: row.Symbol, Kind: row.Kind,
			Qty: row.Volume, Price: priceOf(row.Price), Amount: priceOf(row.Amount)}
		if side, err := row.Side(); err == nil {
			report.Side = side
		}
		rep.Executions.Records = append(rep.Executions.Records, report)
	}
	rep.Positions.Ready = snap.Positions.Ready()
	rep.Positions.Reason = sectionReason("position.csv", snap.Positions.Available, snap.Positions.Fresh, snap.Positions.Reason)
	for _, row := range snap.Positions.Records {
		parsed, err := symbol.Parse(row.Symbol)
		if err != nil {
			return biz.BrokerReport{}, err
		}
		rep.Positions.Records = append(rep.Positions.Records, biz.RemotePosition{
			Symbol: parsed.Tongdaxin(), Quantity: row.Volume, Available: row.AvailableNow,
		})
	}
	rep.Cash.Ready = snap.Cash.Ready()
	rep.Cash.Reason = sectionReason("cash.csv", snap.Cash.Available, snap.Cash.Fresh, snap.Cash.Reason)
	for _, row := range snap.Cash.Records {
		rep.Cash.Records = append(rep.Cash.Records, biz.BrokerCash{
			Balance: priceOf(row.Balance), Available: priceOf(row.Available), Frozen: priceOf(row.Frozen),
		})
	}
	return rep, nil
}

func sectionReason(name string, available bool, fresh *bool, reason string) string {
	if reason != "" {
		return name + ":" + reason
	}
	if !available {
		return name + ":REPORT_UNAVAILABLE"
	}
	if fresh != nil && !*fresh {
		return name + ":STALE"
	}
	return name + ":NOT_READY"
}

func priceOf(raw string) float64 {
	value, _ := strconv.ParseFloat(raw, 64)
	return value
}
