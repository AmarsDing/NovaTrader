// 启动 + 盘中 5–10 秒三方对账守护（Startup + Intraday 3-Way Reconciliation Daemon）。
//
// 职责（借鉴 NautilusTrader 对账纪律）：
//   - 实盘启动开放开仓前，先执行一次三方对账（本地账本 ↔ 柜台持仓/资金 ↔ 活动委托/成交）；
//   - 盘中交易时段每 5–10 秒（默认 7 秒）周期性执行三方对账，非交易时段 30 秒；
//   - 发现幽灵单（柜台存在本地未知的活动委托）或资金误差 > 0.01 CNY 或持仓/成交不平，
//     立即置位 OpenHalted=true 阻断所有新开仓，直到人工处置并显式解除。
package core

import (
	"context"
	"fmt"
	"sync"
	"time"

	"server/app/trade/internal/biz"
	"server/pkg/brokerif/qmt"
	"server/pkg/events"
	"server/pkg/observe"
	"server/pkg/symbol"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

const (
	defaultReconcileTrading    = 7 * time.Second
	minReconcileTrading        = 5 * time.Second
	maxReconcileTrading        = 10 * time.Second
	defaultReconcileNonTrading = 30 * time.Second
)

// ReconcileSource 抽象实盘三方对账事实来源（MiniQMT 主 / 东财文件单 emfile 备）。
type ReconcileSource interface {
	Channel() string
	FetchThreeWay(ctx context.Context) (biz.ThreeWayReconcileInput, error)
}

type qmtReconcileSource struct {
	cli *qmt.Client
}

// NewQMTReconcileSource 用 MiniQMT 客户端构造三方对账事实源。
func NewQMTReconcileSource(cli *qmt.Client) ReconcileSource {
	if cli == nil {
		return nil
	}
	return &qmtReconcileSource{cli: cli}
}

func (s *qmtReconcileSource) Channel() string { return s.cli.ChannelName() }

func (s *qmtReconcileSource) FetchThreeWay(ctx context.Context) (biz.ThreeWayReconcileInput, error) {
	snap, err := s.cli.Snapshot(ctx)
	if err != nil {
		return biz.ThreeWayReconcileInput{}, err
	}
	asOf := time.Now()
	if snap.ObservedAt > 0 {
		asOf = time.Unix(int64(snap.ObservedAt), 0)
	}
	in := biz.ThreeWayReconcileInput{
		Account:        "LIVE",
		Channel:        s.cli.ChannelName(),
		AsOf:           asOf,
		PositionsReady: true,
		CashReady:      true,
		Cash: biz.BrokerCash{
			Balance:   snap.Balance,
			Available: snap.Available,
			Frozen:    snap.Frozen,
		},
		OrdersReady: true,
		TradesReady: true,
	}
	for _, p := range snap.Positions {
		sym := p.Symbol
		if parsed, perr := symbol.Parse(sym); perr == nil {
			sym = parsed.Tongdaxin()
		}
		in.Positions = append(in.Positions, biz.RemotePosition{
			Symbol:    sym,
			Quantity:  p.Quantity,
			Available: p.Available,
		})
	}
	for _, o := range snap.Orders {
		in.Orders = append(in.Orders, biz.BrokerOrderReport{
			SID:          o.ClientID,
			Symbol:       o.Symbol,
			Side:         o.Side,
			State:        o.State,
			Price:        o.Price,
			PriceType:    o.PriceType,
			Volume:       o.Volume,
			Filled:       o.FilledVolume,
			RejectDetail: o.Reason,
		})
	}
	for _, tr := range snap.Trades {
		in.Trades = append(in.Trades, biz.BrokerExecution{
			SID:    tr.ClientID,
			ExecID: tr.ExecID,
			Symbol: tr.Symbol,
			Side:   tr.Side,
			Kind:   "FILL",
			Qty:    tr.Volume,
			Price:  tr.Price,
			Amount: tr.Amount,
		})
	}
	return in, nil
}

type emFileReconcileSource struct {
	src     ReportSource
	account string
}

// NewEMFileReconcileSource 用东财文件单快照来源构造三方对账事实源。
func NewEMFileReconcileSource(src ReportSource, account string) ReconcileSource {
	if src == nil {
		return nil
	}
	return &emFileReconcileSource{src: src, account: account}
}

func (s *emFileReconcileSource) Channel() string { return biz.ChannelEMFile }

func (s *emFileReconcileSource) FetchThreeWay(ctx context.Context) (biz.ThreeWayReconcileInput, error) {
	raw, err := s.src.Snapshot(ctx)
	if err != nil {
		return biz.ThreeWayReconcileInput{}, err
	}
	rep, err := parseBrokerReport(raw, s.account)
	if err != nil {
		return biz.ThreeWayReconcileInput{}, err
	}
	in := biz.ThreeWayReconcileInput{
		Account:        "LIVE",
		Channel:        biz.ChannelEMFile,
		AsOf:           rep.AsOf,
		PositionsReady: rep.SnapshotReady && rep.Positions.Ready,
		Positions:      rep.Positions.Records,
		CashReady:      rep.Cash.Ready && len(rep.Cash.Records) == 1,
		OrdersReady:    rep.Orders.Ready,
		Orders:         rep.Orders.Records,
		TradesReady:    rep.Executions.Ready,
		Trades:         rep.Executions.Records,
	}
	if in.CashReady {
		in.Cash = rep.Cash.Records[0]
	}
	return in, nil
}

// ReconcileDaemon 驱动启动对账与 5–10s 盘中三方对账循环。
// 可配置 PreIngest 钩子，在每次三方比对前先将 MiniQMT/柜台的合法回报归并进账本，
// 避免正常成交触发假阳性告警，同时确保幽灵单、资金差 > 0.01 元与持仓/终态分歧必被阻断。
type ReconcileDaemon struct {
	runMu           sync.Mutex
	engine          *biz.Engine
	source          ReconcileSource
	preIngest       func(context.Context) error
	tradingInterval time.Duration
	now             func() time.Time
	log             *log.Helper

	mu         sync.RWMutex
	hasLast    bool
	lastResult biz.ThreeWayReconcileResult
}

func NewReconcileDaemon(engine *biz.Engine, source ReconcileSource, interval time.Duration, logger log.Logger) *ReconcileDaemon {
	if interval < minReconcileTrading {
		interval = defaultReconcileTrading
	}
	if interval > maxReconcileTrading {
		interval = maxReconcileTrading
	}
	return &ReconcileDaemon{
		engine:          engine,
		source:          source,
		tradingInterval: interval,
		now:             time.Now,
		log:             log.NewHelper(log.With(logger, "module", "trade/reconcile")),
	}
}

// WithPreIngest 挂载对账前回报归并钩子（如 QMT PollEvents+Snapshot → ApplyBrokerReport）。
func (d *ReconcileDaemon) WithPreIngest(fn func(context.Context) error) *ReconcileDaemon {
	d.preIngest = fn
	return d
}

// NewQMTPreIngest 构造 MiniQMT 回报预归并钩子：对账前先消费合法成交与委托终态回报。
// 幽灵单/无本地对应单/资金差绝不会由 ApplyBrokerReport 伪造本地单，仍会在随后的三方对账中被拦截。
func NewQMTPreIngest(cli *qmt.Client, engine *biz.Engine) func(context.Context) error {
	if cli == nil || engine == nil {
		return nil
	}
	var seqMu sync.Mutex
	var seq int64
	return func(ctx context.Context) error {
		seqMu.Lock()
		since := seq
		seqMu.Unlock()
		evRes, evErr := cli.PollEvents(ctx, since, 200)
		snap, err := cli.Snapshot(ctx)
		if err != nil {
			return err
		}
		var polled []qmt.BrokerEvent
		if evErr == nil {
			polled = evRes.Events
		}
		rep := qmtSnapshotToBrokerReport(snap, polled)
		// 预归并只消费成交与委托状态，持仓对账留给紧随其后的 ReconcileThreeWay 统一执行与记账。
		rep.Positions.Ready = false
		rep.Positions.Reason = "deferred_to_three_way"
		if _, err := engine.ApplyBrokerReport(events.OpenTrace(ctx), rep); err != nil {
			return err
		}
		if evErr == nil && evRes.NextSeq > since {
			seqMu.Lock()
			if evRes.NextSeq > seq {
				seq = evRes.NextSeq
			}
			seqMu.Unlock()
		}
		return nil
	}
}

// Interval 返回当前时段下的对账周期（交易时段 5–10s，非交易时段 30s）。
func (d *ReconcileDaemon) Interval() time.Duration {
	now := d.now()
	if session, err := tradecal.Default.SessionAt(now); err == nil && session.Trading {
		return d.tradingInterval
	}
	return defaultReconcileNonTrading
}

// LastResult 返回最近一次三方对账结果。
func (d *ReconcileDaemon) LastResult() (biz.ThreeWayReconcileResult, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.lastResult, d.hasLast
}

// ReconcileStartup 在启动开放实盘开仓前执行首次三方对账。
func (d *ReconcileDaemon) ReconcileStartup(ctx context.Context) (biz.ThreeWayReconcileResult, error) {
	return d.ReconcileOnce(ctx)
}

// ReconcileOnce 执行单次三方对账：先预归并合法回报（若已配置）→ 拉取柜台事实 → 引擎账本比对 → 不平即阻断开仓。
func (d *ReconcileDaemon) ReconcileOnce(ctx context.Context) (biz.ThreeWayReconcileResult, error) {
	if d == nil || d.engine == nil || d.source == nil {
		return biz.ThreeWayReconcileResult{}, fmt.Errorf("%w: reconcile daemon not configured", biz.ErrInvalid)
	}
	d.runMu.Lock()
	defer d.runMu.Unlock()
	defer func() {
		if ctx.Err() != nil {
			d.engine.SetBrokerConnected(false)
		}
	}()
	done := observe.ForService("trade").Op("broker_report").Begin()
	if d.preIngest != nil {
		if err := d.preIngest(ctx); err != nil {
			d.engine.SetBrokerConnected(false)
			observe.FinishError(done, err)
			return biz.ThreeWayReconcileResult{}, err
		}
	}
	in, err := d.source.FetchThreeWay(ctx)
	if err != nil {
		d.engine.SetBrokerConnected(false)
		observe.FinishError(done, err)
		return biz.ThreeWayReconcileResult{}, err
	}
	ctx = events.OpenTrace(ctx)
	res, err := d.engine.ReconcileThreeWay(ctx, in)
	if err != nil {
		d.engine.SetBrokerConnected(false)
		observe.FinishError(done, err)
		return biz.ThreeWayReconcileResult{}, err
	}
	done(observe.Succeeded)

	d.mu.Lock()
	d.lastResult = res
	d.hasLast = true
	d.mu.Unlock()

	if !res.Matched {
		d.log.Warnf("3-way reconcile mismatch (%s): halted=%v reason=%s diffs=%v",
			res.Channel, res.OpenHalted, res.HaltReason, res.AllDiffs)
	}
	return res, nil
}

// Run 执行启动对账，随后按 5–10s 盘中节拍持续守护直到 ctx 取消。
func (d *ReconcileDaemon) Run(ctx context.Context) {
	if d == nil || d.source == nil {
		return
	}
	runOne := func() {
		c, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if _, err := d.ReconcileOnce(c); err != nil && ctx.Err() == nil {
			d.log.Warnf("3-way reconcile tick failed (%s): %v", d.source.Channel(), err)
		}
	}
	runOne()
	for {
		timer := time.NewTimer(d.Interval())
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			runOne()
		}
	}
}
