package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"server/app/trade/internal/biz"
	"server/conf"
	"server/pkg/appcfg"
	"server/pkg/brokerif"
	"server/pkg/ems"
	"server/pkg/events"
	"server/pkg/market"
	"server/pkg/observe"
	"server/pkg/outbox"
	"server/pkg/registry"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/google/uuid"
	"github.com/google/wire"
	"github.com/nats-io/nats.go"
)

var ProviderSet = wire.NewSet(NewRunner, NewChannelTracker, NewLiveChannel)

// NewChannelTracker 建 sim 执行通道的状态机单例（G7）：Runner 记心跳，service 读状态面。
func NewChannelTracker() *brokerif.Tracker { return brokerif.NewTracker(time.Now()) }

// Runner 每 10 秒记一次模拟账户快照，投递 outbox，并用分钟线撮合未完成的模拟委托。
// 快照回路同时充当 sim 执行通道的心跳（G7）：连续失败按 brokerif.Observer 口径
// 折算为通道降级/停机，迁移发布到 trade.channel.status。
type Runner struct {
	now     func() time.Time
	e       *biz.Engine
	bus     *events.Bus
	publish func(ctx context.Context, env events.Envelope) error
	box     *outbox.Dispatcher
	track   *brokerif.Tracker
	obs     *brokerif.Observer
	live    *LiveChannel
	// reportSrc 可选注入（测试用 broker-gw simulator 语义的假来源）；
	// 生产由 live.Client 解析——接口注入，回报回路不经测试网络。
	reportSrc ReportSource
	// reportAcct 是假来源的回声账户（仅测试装配用）：ParseSnapshot 的账户
	// 回声校验在两条路径都走同一份校验，测试不豁免身份门槛。
	reportAcct string
	// liveUnknownBaseline 是 transport_unknown 告警的边沿基线：只记探测循环一根
	// goroutine，无需加锁。归零重武装、上升沿才打屏（告警转净纪律，同 U6 族）。
	liveUnknownBaseline int
	// qmtEventSeq 追踪 MiniQMT /v1/events/poll 已入账的最高事件序号。
	qmtSeqMu        sync.Mutex
	qmtEventSeq     int64
	reconcileDaemon *ReconcileDaemon
	repoQuoteFn     func(context.Context) (biz.RepoQuotes, error)
	repoSubmitter   biz.RepoOrderSubmitter
	algoQuoteFn     func(context.Context, string) (ems.Quote, error)
	lastQuotesMu    sync.RWMutex
	lastQuotes      map[string]ems.Quote
	beater          *registry.Beater
	addr            string
	id              string
	interval        time.Duration
	log             *log.Helper
	sub             *nats.Subscription
	exitSub         *nats.Subscription
	sigSub          *nats.Subscription
	cancel          context.CancelFunc
	watchOwner      string
	lifecycle       sync.Mutex
	runCtx          context.Context
	started         bool
	stopping        bool
	done            chan struct{}
	wg              sync.WaitGroup
}

func NewRunner(c *conf.Trade, e *biz.Engine, ch *brokerif.Tracker, live *LiveChannel, beat *registry.Beater, bus *events.Bus, box *outbox.Dispatcher, logger log.Logger) *Runner {
	every := 10 * time.Second
	if c != nil && c.GetSnapshotInterval() != nil && c.GetSnapshotInterval().AsDuration() > 0 {
		every = c.GetSnapshotInterval().AsDuration()
	}
	if ch == nil {
		ch = NewChannelTracker()
	}
	id, _ := os.Hostname()
	addr := ":2091"
	if h := c.GetHttp(); h != nil && h.GetAddr() != "" {
		addr = h.GetAddr()
	}
	r := &Runner{e: e, bus: bus, box: box, interval: every, log: log.NewHelper(logger), watchOwner: "trade." + uuid.NewString(), beater: beat, addr: addr, id: id}
	if bus != nil {
		r.publish = bus.Publish
	}
	r.track = ch
	r.obs = brokerif.NewObserver(ch, time.Now)
	r.track.Subscribe(func(from, to brokerif.Status, at time.Time) {
		r.publishChannel("sim", from, to, at)
	})
	// 实盘多通道（MiniQMT 主 + emfile 备）：未配置时 live 为 nil、状态面如实缺席；
	// 配置了但起不来的半件实例已在装配期如实停在 down。
	if live != nil {
		r.live = live
		if live.QMTTracker != nil {
			live.QMTTracker.Subscribe(func(from, to brokerif.Status, at time.Time) {
				r.publishChannel("qmt", from, to, at)
			})
		}
		if live.Tracker != nil {
			live.Tracker.Subscribe(func(from, to brokerif.Status, at time.Time) {
				r.publishChannel("emfile", from, to, at)
			})
		}
		if live.blocked != "" && e != nil {
			e.SetLiveBlocked(live.blocked)
		}
		if broker := live.ActiveBroker(); broker != nil {
			e.AttachLiveBroker(broker)
		}
		if e != nil && e.HasStore() {
			r.reconcileDaemon = r.buildReconcileDaemon(logger)
		}
	}
	return r
}

func (r *Runner) buildReconcileDaemon(logger log.Logger) *ReconcileDaemon {
	if r.e == nil {
		return nil
	}
	if r.live != nil && r.live.QMTClient != nil {
		return NewReconcileDaemon(r.e, NewQMTReconcileSource(r.live.QMTClient), defaultReconcileTrading, logger).
			WithPreIngest(NewQMTPreIngest(r.live.QMTClient, r.e))
	}
	if rs := r.reportSource(); rs != nil {
		return NewReconcileDaemon(r.e, NewEMFileReconcileSource(rs, r.reportAccount()), defaultReconcileTrading, logger)
	}
	return nil
}

// ConfigureCashRepo 注入 14:52–15:25 尾盘国债逆回购行情提供者与可选实盘下单口。
func (r *Runner) ConfigureCashRepo(quoteFn func(context.Context) (biz.RepoQuotes, error), submitter biz.RepoOrderSubmitter) {
	r.repoQuoteFn = quoteFn
	r.repoSubmitter = submitter
}

// ConfigureAlgoQuote 注入算法执行器（TWAP/UVWAP/POV/Iceberg/Limit-Sweep）的实时 L1 行情读取口。
func (r *Runner) ConfigureAlgoQuote(quoteFn func(context.Context, string) (ems.Quote, error)) {
	r.algoQuoteFn = quoteFn
}

func (r *Runner) cacheBarQuote(sym string, q ems.Quote) {
	r.lastQuotesMu.Lock()
	if r.lastQuotes == nil {
		r.lastQuotes = map[string]ems.Quote{}
	}
	r.lastQuotes[sym] = q
	r.lastQuotesMu.Unlock()
}

func (r *Runner) resolveAlgoQuote(ctx context.Context, sym string) (ems.Quote, error) {
	if r.algoQuoteFn != nil {
		return r.algoQuoteFn(ctx, sym)
	}
	r.lastQuotesMu.RLock()
	q, ok := r.lastQuotes[sym]
	r.lastQuotesMu.RUnlock()
	if !ok {
		return ems.Quote{}, ems.ErrMissingBenchmark
	}
	// 行情中断时停止拆单：用几十分钟前的价格继续追单等于盲打。
	now := time.Now()
	if r.now != nil {
		now = r.now()
	}
	if !q.At.IsZero() && now.Sub(q.At) > algoQuoteMaxAge {
		return ems.Quote{}, fmt.Errorf("%w: %s 行情停在 %s", ems.ErrMissingBenchmark, sym, q.At.Format("15:04:05"))
	}
	return q, nil
}

const algoQuoteMaxAge = 3 * time.Minute

// TickAlgo 执行一拍活跃算法母单调度（拆单、±2% 价格笼子钳位、冰山补单、扫单重报价）。
func (r *Runner) TickAlgo(ctx context.Context) ([]biz.Order, error) {
	if r.e == nil || r.e.Algo() == nil {
		return nil, nil
	}
	now := time.Now()
	if r.now != nil {
		now = r.now()
	}
	return r.e.Algo().Tick(ctx, now, r.resolveAlgoQuote)
}

// algoLoop 按 1 秒节拍驱动引擎内所有活跃的算法母单。
func (r *Runner) algoLoop(ctx context.Context) {
	if r.e == nil || r.e.Algo() == nil {
		return
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c, cancel := context.WithTimeout(ctx, 5*time.Second)
			if c.Err() != nil {
				cancel()
				return
			}
			if _, err := r.TickAlgo(c); err != nil && c.Err() == nil {
				r.log.Warnf("algo tick: %v", err)
			}
			cancel()
		}
	}
}

// Channel 暴露 sim 执行通道的状态机，供状态读面与测试订阅（G7）。
func (r *Runner) Channel() *brokerif.Tracker { return r.track }

// channelOK/channelFail 是 nil 安全的心跳记账；测试里按字面量拼的 Runner 没有状态机。
func (r *Runner) channelOK() {
	if r.obs != nil {
		r.obs.Ok()
	}
}

func (r *Runner) channelFail() {
	if r.obs != nil {
		r.obs.Fail()
	}
}

// publishChannel 把每次状态迁移投递到 trade.channel.status（随 trade.> 走 JetStream）。
// 回调由 Tracker 在锁外同步触发，发布带 5s 上限，不会反压状态机。
// 链纪律（决策 C）：Tracker 回调结构上不带因果父，每次迁移即一条根链——OpenTrace
// 幂等开新链、不编 causation_id；若未来 Tracker 透传上游链，OpenTrace 尊重不另开。
// channel 参数区分 sim（快照心跳折算）与 emfile（broker-gw 健康探测折算）两条通道。
func (r *Runner) publishChannel(channel string, from, to brokerif.Status, at time.Time) {
	if r.publish == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ctx = events.OpenTrace(ctx)
	env, err := events.NewWithContext(ctx, "trade", events.SubjectTradeChannel, map[string]any{
		"channel": channel, "from": string(from), "to": string(to),
		"at": at.UTC().Format(time.RFC3339),
	})
	if err != nil {
		r.log.Warnf("channel event: %v", err)
		return
	}
	if err := r.publish(ctx, env); err != nil {
		r.log.Warnf("publish channel %s→%s: %v", from, to, err)
	}
}

func (r *Runner) Start(ctx context.Context) error {
	r.lifecycle.Lock()
	if r.stopping {
		r.lifecycle.Unlock()
		return fmt.Errorf("trade runner is stopped; create a new runner to restart")
	}
	if r.started {
		r.lifecycle.Unlock()
		return nil
	}
	r.started = true
	r.runCtx, r.cancel = context.WithCancel(ctx)
	r.done = make(chan struct{})
	ctx = r.runCtx
	// Stop also waits for startup, so it cannot miss a subscription being installed.
	r.wg.Add(1)
	r.lifecycle.Unlock()
	defer r.wg.Done()
	startupCtx, startupCancel := context.WithTimeout(ctx, 10*time.Second)
	defer startupCancel()
	if err := observedTradeCall("snapshot", func() error { _, err := r.e.Snapshot(startupCtx, "SIM"); return err }); err != nil {
		r.beginStop()
		return err
	}
	if err := observedTradeCall("intent_recovery", func() error { return r.e.RecoverIntents(startupCtx) }); err != nil && startupCtx.Err() == nil {
		r.log.Warnf("recover intents: %v", err)
	}
	if r.e.Algo() != nil {
		if err := r.e.Algo().Restore(startupCtx); err != nil && startupCtx.Err() == nil {
			r.log.Errorf("restore algo parents: %v", err)
		}
	}
	if err := startupCtx.Err(); err != nil {
		r.beginStop()
		return err
	}
	sub, err := r.bus.Conn().Subscribe(events.SubjectMarketBar, r.onBars)
	if err != nil {
		r.log.Warnf("subscribe bars: %v", err)
	} else {
		r.keepSubscription(sub, false)
	}
	if sub, err = r.subscribeExit(startupCtx); err != nil {
		r.log.Warnf("subscribe exit: %v", err)
	} else {
		r.keepSubscription(sub, true)
	}
	if sub, err = r.subscribeSignal(startupCtx); err != nil {
		r.log.Warnf("subscribe signals: %v", err)
	} else {
		r.keepSignalSubscription(sub)
	}
	r.lifecycle.Lock()
	if r.stopping || ctx.Err() != nil {
		r.lifecycle.Unlock()
		r.beginStop()
		return context.Canceled
	}
	for _, run := range []func(context.Context){r.loop, r.evidenceLoop, r.watchLoop, r.liveProbeLoop, r.reportLoop, r.reconcileLoop, r.cashRepoLoop, r.algoLoop, r.beatLoop} {
		r.wg.Add(1)
		go func(run func(context.Context)) {
			defer r.wg.Done()
			if ctx.Err() == nil {
				run(ctx)
			}
		}(run)
	}
	r.lifecycle.Unlock()
	// 引擎装配（首帧快照）已是 Start 前置条件；走到这里 sim 通道视为连上。
	r.channelOK()
	return nil
}

// liveProbeLoop 是实盘通道（MiniQMT 主 + emfile 备）的健康心跳：按 LiveChannel.Interval
// 节拍探测网关，成败折算进各自 Tracker。两路均未装配时直接返回不占循环。
func (r *Runner) liveProbeLoop(ctx context.Context) {
	if r.live == nil || !r.live.HasAnyClient() {
		return
	}
	ticker := time.NewTicker(r.live.Interval())
	defer ticker.Stop()
	r.probeLive(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.probeLive(ctx)
		}
	}
}

// probeLive 做一次实盘多通道健康探测并折算 LIVE 通道闸（MiniQMT 主 / emfile 备任一健康
// 且通过启动三方对账才允许开闸 BrokerConnected=true；探测失败或启动对账未通过一律 fail-closed）。
func (r *Runner) probeLive(ctx context.Context) {
	if ctx.Err() != nil || r.live == nil || !r.live.HasAnyClient() {
		return
	}
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	done := observe.ForService("trade").Op("live_probe").Begin()

	anyHealthy := false
	primaryHealthy := false
	unknownTotal := 0
	unknownChannel := ""
	var lastErr error

	if r.live.QMTClient != nil {
		qh, qerr := r.live.ProbeQMT(c)
		if qerr != nil {
			lastErr = qerr
			if c.Err() == nil {
				r.log.Warnf("qmt probe: %v", qerr)
			}
		} else {
			anyHealthy = true
			primaryHealthy = true
			if qh.TransportUnknown > 0 {
				unknownChannel = biz.ChannelQMT
			}
			unknownTotal += qh.TransportUnknown
		}
	}
	if r.live.Client != nil {
		eh, eerr := r.live.Probe(c)
		if eerr != nil {
			lastErr = eerr
			if c.Err() == nil {
				r.log.Warnf("emfile probe: %v", eerr)
			}
		} else {
			anyHealthy = true
			if eh.TransportUnknown > 0 && unknownChannel == "" {
				unknownChannel = biz.ChannelEMFile
			}
			unknownTotal += eh.TransportUnknown
		}
	}

	// 两个券商共享默认 LIVE 账本时只接受主通道核验。不能由备用通道的健康状态代替。
	if !anyHealthy || (r.live.QMTClient != nil && !primaryHealthy && r.e != nil && r.e.HasStore()) {
		observe.FinishError(done, lastErr)
		if r.e != nil {
			r.e.SetBrokerConnected(false)
		}
		return
	}
	// 启动对账闸门：装配了持久化账本与对账守护时，必须在首次连接/断线重连后先通过
	// 启动三方对账（Matched && !OpenHalted），绝不在启动对账完成前抢先放开 BrokerConnected=true。
	if r.e != nil && r.e.HasStore() && !r.e.LiveStartupReconciled() {
		daemon := r.reconcileDaemon
		if daemon == nil {
			daemon = r.buildReconcileDaemon(log.DefaultLogger)
			r.reconcileDaemon = daemon
		}
		if daemon != nil {
			res, rerr := daemon.ReconcileStartup(c)
			if rerr != nil || !res.Matched || res.OpenHalted {
				observe.FinishError(done, rerr)
				r.e.SetBrokerConnected(false)
				if c.Err() == nil {
					r.log.Warnf("live startup reconcile blocked gate: matched=%v halted=%v err=%v", res.Matched, res.OpenHalted, rerr)
				}
				return
			}
		}
	}
	done(observe.Succeeded)
	if r.e != nil {
		r.e.SetBrokerConnected(true)
	}
	r.noteLiveUnknownForChannel(unknownChannel, unknownTotal)
}

// reconcileLoop 运行 5–10 秒盘中三方对账守护（优先 MiniQMT，次选 emfile）。
// 启动对账优先由 probeLive 门控完成，盘中循环持续校核持仓/资金/活动单/成交。
func (r *Runner) reconcileLoop(ctx context.Context) {
	daemon := r.reconcileDaemon
	if daemon == nil {
		daemon = r.buildReconcileDaemon(log.DefaultLogger)
		r.reconcileDaemon = daemon
	}
	if daemon == nil || r.e == nil {
		return
	}
	daemon.Run(ctx)
}

// TickCashRepo 执行一拍 14:52–15:25 尾盘自动国债逆回购检查（DryRun/SIM 默认安全）。
func (r *Runner) TickCashRepo(ctx context.Context, quotes biz.RepoQuotes) (biz.RepoPlanResult, error) {
	if r.e == nil || r.e.CashRepo() == nil {
		return biz.RepoPlanResult{}, nil
	}
	now := time.Now()
	if r.now != nil {
		now = r.now()
	}
	cfg := r.e.CashRepo().Config()
	if !cfg.Enabled || !r.e.CashRepo().IsInRepoWindow(now) {
		return biz.RepoPlanResult{SkippedReason: "outside_repo_window"}, nil
	}
	acct, err := r.e.Account(ctx, cfg.Account)
	if err != nil {
		return biz.RepoPlanResult{}, err
	}
	return r.e.CashRepo().Execute(ctx, now, acct.Cash, quotes, r.repoSubmitter)
}

// cashRepoLoop 在盘尾 14:52–15:25 按分钟节拍驱动自动国债逆回购管理器。
// 未注入行情提供者时保持静默，不虚构利率（「没取到 ≠ 0」）。
func (r *Runner) cashRepoLoop(ctx context.Context) {
	if r.e == nil || r.e.CashRepo() == nil || r.repoQuoteFn == nil {
		return
	}
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	step := func() {
		now := time.Now()
		if r.now != nil {
			now = r.now()
		}
		if !r.e.CashRepo().IsInRepoWindow(now) {
			return
		}
		c, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		quotes, err := r.repoQuoteFn(c)
		if err != nil {
			r.log.Warnf("cash repo quotes unavailable: %v", err)
			return
		}
		res, err := r.TickCashRepo(c, quotes)
		if err != nil {
			r.log.Warnf("cash repo tick failed: %v", err)
			return
		}
		if res.Executed || len(res.Legs) > 0 {
			r.log.Infof("cash repo %s dry_run=%v executed=%v legs=%d notional=%.2f est_net=%.2f",
				res.Account, res.DryRun, res.Executed, len(res.Legs), res.TotalNotional, res.TotalNetProfit)
		}
	}
	step()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			step()
		}
	}
}

// noteLiveUnknown 是 transport_unknown 的告警边沿纪律（D7）：回执滞留 PREPARED/UNKNOWN
// 意味文件单到量化终端的结局未知，按决策 3 只能人工上机核对、严禁重发同一 SID。
// 计数上升沿才告警（M10 再按 dedup_key 合并同义重复），计数归零重新武装——同源
// 滞留数不变不重复打屏，恢复后新发能再次提醒。
func (r *Runner) noteLiveUnknown(unknown int) {
	r.noteLiveUnknownForChannel("", unknown)
}

func (r *Runner) noteLiveUnknownForChannel(channel string, unknown int) {
	if unknown <= 0 {
		r.liveUnknownBaseline = 0
		return
	}
	if unknown <= r.liveUnknownBaseline {
		return
	}
	r.liveUnknownBaseline = unknown
	r.publishLiveUnknown(channel, unknown)
}

// publishLiveUnknown 把 transport_unknown 上升沿投递到 notify.request（L2=warn，
// category=trade 与 alert-levels.ts levelOf 对齐）。按通道准确文案区分 MiniQMT 与东财文件单。
func (r *Runner) publishLiveUnknown(channel string, unknown int) {
	if r.publish == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ctx = events.OpenTrace(ctx)
	title := "实盘通道传输回执未知"
	body := fmt.Sprintf("实盘网关报告 %d 笔委托/撤单回执处于 UNKNOWN：是否已被柜台执行结局未知。"+
		"严禁重发同一单号；请先只读查询原委托并核对成交回报。", unknown)
	if channel == biz.ChannelQMT {
		title = "MiniQMT 传输回执未知"
		body = fmt.Sprintf("MiniQMT 网关报告 %d 笔委托/撤单回执处于 UNKNOWN：是否已被柜台执行结局未知。"+
			"严禁重发同一 ClientOrderID；请只读查询原委托并核对成交回报。", unknown)
	} else if channel == biz.ChannelEMFile || channel == "" {
		title = "东财文件单传输回执未知"
		body = fmt.Sprintf("broker-gw 报告 %d 笔委托/撤单回执处于 PREPARED/UNKNOWN：文件是否被量化终端执行结局未知。"+
			"严禁重发同一 SID；先上机核对成交回报，再按原 SID 只读查询。", unknown)
	}
	env, err := events.NewWithContext(ctx, "trade", events.SubjectNotifyRequest, map[string]any{
		"level":     "warn",
		"category":  "trade",
		"title":     title,
		"body":      body,
		"dedup_key": "trade:live-transport-unknown",
	})
	if err != nil {
		r.log.Warnf("live unknown event: %v", err)
		return
	}
	if err := r.publish(ctx, env); err != nil {
		r.log.Warnf("publish live transport unknown: %v", err)
	}
}

const beatEvery = 15 * time.Second

// beat 是 serviceinstance 心跳记录纪律：失败只在父 ctx 未取消时记日志，Beat 本身
// 为 nil 接收者返回错误而不 panic，便于测试里按字面量拼 Runner 时省略 beater。
func (r *Runner) beat(ctx context.Context) {
	if err := r.beater.Beat(ctx, "trade", r.id, r.addr); err != nil && ctx.Err() == nil {
		r.log.Errorf("heartbeat: %v", err)
	}
}

// beatLoop 与 loop/evidenceLoop/watchLoop/liveProbeLoop 同一派发纪律：Start 内统一
// wg.Add(1)+go run(ctx)，defer wg.Done 由外层包装负责。beater 为 nil（测试装配）
// 时直接返回，不占循环。
func (r *Runner) beatLoop(ctx context.Context) {
	if r.beater == nil {
		return
	}
	t := time.NewTicker(beatEvery)
	defer t.Stop()
	r.beat(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.beat(ctx)
		}
	}
}

const exitConsumer = "trade_risk_exit"

func (r *Runner) subscribeExit(ctx context.Context) (*nats.Subscription, error) {
	js := r.bus.JetStream()
	info, err := js.ConsumerInfo(events.StreamName, exitConsumer, nats.Context(ctx))
	if errors.Is(err, nats.ErrConsumerNotFound) {
		info, err = js.AddConsumer(events.StreamName, &nats.ConsumerConfig{
			Durable: exitConsumer, FilterSubject: events.SubjectRiskExit, DeliverSubject: nats.NewInbox(),
			DeliverPolicy: nats.DeliverAllPolicy, AckPolicy: nats.AckExplicitPolicy,
			AckWait: 30 * time.Second, MaxAckPending: 64,
		}, nats.Context(ctx))
	}
	if err != nil {
		return nil, err
	}
	if info.Config.FilterSubject != events.SubjectRiskExit || info.Config.AckPolicy != nats.AckExplicitPolicy || info.Config.DeliverSubject == "" || info.Config.DeliverGroup != "" {
		return nil, fmt.Errorf("risk exit durable has incompatible configuration")
	}
	// Explicitly bind a durable owned by the server. Unsubscribe on shutdown then
	// stops callbacks without deleting its acknowledgement/recovery position.
	return js.Subscribe(events.SubjectRiskExit, r.onExit, nats.Bind(events.StreamName, exitConsumer), nats.ManualAck())
}

// signalConsumer 是 M13-T02 自动消费者的 durable 名：重启/重挂续用同一
// ack 位置，完成消费的信号事件不被重放（重放也只会命中 execution_intent 唯一
// 约束而跳过并计数）。ack 纪律与 risk.exit 消费者一致：显式 ack、30s 窗。
const signalConsumer = "trade_signal_auto"

func (r *Runner) subscribeSignal(ctx context.Context) (*nats.Subscription, error) {
	js := r.bus.JetStream()
	info, err := js.ConsumerInfo(events.StreamName, signalConsumer, nats.Context(ctx))
	if errors.Is(err, nats.ErrConsumerNotFound) {
		info, err = js.AddConsumer(events.StreamName, &nats.ConsumerConfig{
			Durable: signalConsumer, FilterSubject: events.SubjectSignal, DeliverSubject: nats.NewInbox(),
			DeliverPolicy: nats.DeliverAllPolicy, AckPolicy: nats.AckExplicitPolicy,
			AckWait: 30 * time.Second, MaxAckPending: 64,
		}, nats.Context(ctx))
	}
	if err != nil {
		return nil, err
	}
	if info.Config.FilterSubject != events.SubjectSignal || info.Config.AckPolicy != nats.AckExplicitPolicy || info.Config.DeliverSubject == "" || info.Config.DeliverGroup != "" {
		return nil, fmt.Errorf("signal auto durable has incompatible configuration")
	}
	return js.Subscribe(events.SubjectSignal, r.onSignal, nats.Bind(events.StreamName, signalConsumer), nats.ManualAck())
}

// onSignal 解开 strategy.signal.updated 的信封，过滤链与消费动作收口到
// biz.AutoConsume（终审仍在 place() 内联风控，契约见 automation.go 头注）。
// ack 纪律：信封/载荷不可信即 ack 丢弃；过滤或去重跳过即 ack；处理成功才 ack；
// 消费失败先投 notify（critical）再 nak 让 durable 重投——残余意图已占位，
// 重放只会命中唯一约束跳过并计数，绝不产生第二意图。
func (r *Runner) onSignal(msg *nats.Msg) {
	op := observe.ForService("trade").Op("signal_auto")
	op.Received()
	env, err := events.Unmarshal(msg.Data)
	var observed func(observe.Outcome)
	if err == nil {
		observed = op.BeginFrom(env.SourceOrZero(), env.Time)
	} else {
		observed = op.Begin()
	}
	outcome := observe.Rejected
	defer func() { observed(outcome) }()
	ctx, finish, active := r.beginCallback()
	if !active {
		outcome = observe.Cancelled
		return // Leave unacknowledged for the next active instance.
	}
	defer finish()
	if err != nil || env.Subject != events.SubjectSignal || env.Source != "strategy" || msg.Subject != events.SubjectSignal {
		r.log.Warnf("signal envelope: %v", err)
		_ = msg.Ack()
		return
	}
	var body struct {
		SignalID   int     `json:"signal_id"`
		Book       string  `json:"book"`
		Status     string  `json:"status"`
		StockCode  string  `json:"stock_code"`
		Strategy   string  `json:"strategy"`
		SignalType string  `json:"signal_type"`
		FinalScore float64 `json:"final_score"`
		AIDegraded bool    `json:"ai_degraded"`
	}
	if err := json.Unmarshal(env.Payload, &body); err != nil || body.SignalID <= 0 {
		r.log.Warnf("signal payload: %v", err)
		_ = msg.Ack()
		return
	}
	if ctx.Err() != nil {
		outcome = observe.Cancelled
		return
	}
	out, err := r.e.AutoConsume(events.ContextWithEnvelope(ctx, env), biz.AutoSignal{
		SignalID: body.SignalID, Book: body.Book, Status: body.Status, Symbol: body.StockCode,
		Strategy: body.Strategy, SignalType: body.SignalType, FinalScore: body.FinalScore, AIDegraded: body.AIDegraded,
	}, r.autoGates(ctx))
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			outcome = observe.Cancelled
		} else {
			outcome = observe.Failed
		}
		r.log.Warnf("signal auto %d %s: %v", body.SignalID, body.StockCode, err)
		if ctx.Err() == nil {
			r.publishAutoFailure(body.SignalID, body.StockCode, err)
			_ = msg.Nak()
		}
		return
	}
	if out.Skipped != "" {
		outcome = observe.Skipped
		r.log.Debugf("signal auto %d skipped: %s", body.SignalID, out.Skipped)
	} else {
		outcome = observe.Succeeded
		r.log.Infof("signal auto %d: plan %s authorized", body.SignalID, out.Plan.Plan.PlanID)
	}
	_ = msg.Ack()
}

// autoGates 是 M13-T02 闸门三键的运行期读取（appcfg 5s 缓存，策略化文本市
// app.trade.auto.score_min/.templates/.allow_degraded，白名单在 pkg/params）。
// 键缺省/非法一律回落出厂闸门（默认两模板、阈值 80、AI 降级不开新仓），
// 非法值被当成缺省表达而不是被当成 0/空集——「没取到≠0」。
func (r *Runner) autoGates(ctx context.Context) biz.AutoGates {
	g := biz.DefaultAutoGates()
	if v := strings.TrimSpace(appcfg.Get(ctx, "app.trade.auto.score_min")); v != "" {
		if n, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && n >= 0 && n <= 100 {
			g.ScoreMin = n
		}
	}
	if v := strings.TrimSpace(appcfg.Get(ctx, "app.trade.auto.templates")); v != "" {
		var names []string
		if err := json.NewDecoder(strings.NewReader(v)).Decode(&names); err == nil {
			set := map[string]bool{}
			for _, n := range names {
				if s := strings.TrimSpace(n); s != "" {
					set[s] = true
				}
			}
			if len(set) > 0 {
				g.Templates = set
			}
		}
	}
	if v := strings.TrimSpace(appcfg.Get(ctx, "app.trade.auto.allow_degraded")); v != "" {
		g.AllowDegraded = v == "true"
	}
	return g
}

// publishAutoFailure 把自动消费失败投递到 notify.request（level=critical 与
// notify 分类器对齐，category=trade）。dedup_key 按信号归并：同一信号的失败
// 只留最新一条。与 publishChannel 同一链路纪律：OpenTrace 幂等开根链、5s
// 发布上限、失败只记日志不反压信号消费。
func (r *Runner) publishAutoFailure(signalID int, symbol string, cause error) {
	if r.publish == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ctx = events.OpenTrace(ctx)
	env, err := events.NewWithContext(ctx, "trade", events.SubjectNotifyRequest, map[string]any{
		"level":    "critical",
		"category": "trade",
		"title":    "全自动条件计划生成失败",
		"body": fmt.Sprintf("信号 %d %s 的计划生成或授权失败：%v。"+
			"残余意图保留待人工核对；同一信号不会被自动重发。", signalID, symbol, cause),
		"dedup_key": fmt.Sprintf("trade:auto-plan:%d", signalID),
	})
	if err != nil {
		r.log.Warnf("auto failure event: %v", err)
		return
	}
	if err := r.publish(ctx, env); err != nil {
		r.log.Warnf("publish auto failure: %v", err)
	}
}

func (r *Runner) keepSubscription(sub *nats.Subscription, exit bool) {
	r.lifecycle.Lock()
	if !r.stopping && r.runCtx.Err() == nil {
		if exit {
			r.exitSub = sub
		} else {
			r.sub = sub
		}
		r.lifecycle.Unlock()
		return
	}
	r.lifecycle.Unlock()
	_ = sub.Unsubscribe()
}

// keepSignalSubscription 与 keepSubscription 同一份生命周期纪律：
// 停机可见前只允许登记，之后立即退订，绝不丢下一条还在回调的订阅。
func (r *Runner) keepSignalSubscription(sub *nats.Subscription) {
	r.lifecycle.Lock()
	if !r.stopping && r.runCtx.Err() == nil {
		r.sigSub = sub
		r.lifecycle.Unlock()
		return
	}
	r.lifecycle.Unlock()
	_ = sub.Unsubscribe()
}

// beginCallback and beginStop serialize WaitGroup admission. Once stopping is
// visible, even a queued callback cannot begin new engine work.
func (r *Runner) beginCallback() (context.Context, func(), bool) {
	r.lifecycle.Lock()
	defer r.lifecycle.Unlock()
	if r.stopping {
		return nil, nil, false
	}
	base := r.runCtx
	if base == nil { // Existing isolated core tests call handlers without Start.
		base = context.Background()
	}
	if base.Err() != nil {
		return nil, nil, false
	}
	r.wg.Add(1)
	ctx, cancel := context.WithTimeout(base, 10*time.Second)
	return ctx, func() { cancel(); r.wg.Done() }, true
}

// Evidence collection has its own bounded loop. A slow source or evidence DB
// cannot stall the order/outbox ticker, and no client-supplied clock is used.
func (r *Runner) evidenceLoop(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	sample := func() {
		if ctx.Err() != nil {
			return
		}
		c, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		finish := observe.ForService("trade").Op("paper_evidence").Begin()
		stored, err := r.e.RecordPaperRunSampleObserved(c)
		if err == nil && !stored {
			finish(observe.Skipped)
		} else {
			observe.FinishError(finish, err)
		}
		if err != nil && ctx.Err() == nil {
			r.log.Warnf("paper run evidence: %v", err)
		}
	}
	sample()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sample()
		}
	}
}

// onBars 解开 M02 的事件信封，再把分钟线交给模拟撮合；不接受无来源的裸载荷。
func (r *Runner) onBars(msg *nats.Msg) {
	notice := observe.ForService("trade").Op("minute_notice")
	notice.Received()
	noticeFinish := notice.Begin()
	noticeOutcome := observe.Rejected
	defer func() { noticeFinish(noticeOutcome) }()
	ctx, finish, active := r.beginCallback()
	if !active {
		noticeOutcome = observe.Cancelled
		return
	}
	defer finish()
	env, err := events.Unmarshal(msg.Data)
	if err != nil || env.Subject != events.SubjectMarketBar || env.Source != "market" {
		r.log.Warnf("bar envelope: subject=%s error=%v", env.Subject, err)
		return
	}
	var body struct {
		Bars []market.Bar `json:"bars"`
	}
	if err := json.Unmarshal(env.Payload, &body); err != nil {
		r.log.Warnf("bar payload: %v", err)
		return
	}
	if len(body.Bars) > market.MaxTradeWatchSymbols {
		return
	}
	noticeOutcome = observe.Succeeded
	if len(body.Bars) == 0 {
		noticeOutcome = observe.Skipped
	}
	for _, b := range body.Bars {
		if ctx.Err() != nil {
			return
		}
		now := time.Now()
		if r.now != nil {
			now = r.now()
		}
		op := observe.ForService("trade").Op("minute_bar")
		op.Received()
		done := op.BeginFrom(b.Time, env.Time)
		if slot, valid := market.Slot(b.Time); !valid || !slot.Equal(b.Time) || b.Time.IsZero() || now.Before(b.Time.Add(time.Minute)) || now.Sub(b.Time) > 2*time.Minute {
			done(observe.Rejected)
			continue
		}
		up, down, known := b.ExecutionPrices()
		if !known {
			done(observe.Rejected)
			continue
		}
		applied, err := r.e.ApplySourceBar(events.ContextWithEnvelope(ctx, env), "SIM", b.Symbol, biz.Quote{
			Time: b.Time,
			Open: b.Open, High: b.High, Low: b.Low, Close: b.Close, Volume: b.Volume,
			LimitUp: up, LimitDown: down,
		})
		if err != nil {
			observe.FinishError(done, err)
		} else if !applied.Consumed {
			done(observe.Skipped)
		} else {
			done(observe.Succeeded)
		}
		if err != nil {
			r.log.Warnf("apply %s: %v", b.Symbol, err)
			continue
		}
		if !applied.Consumed {
			continue
		}
		r.cacheBarQuote(b.Symbol, ems.Quote{Symbol: b.Symbol, Last: b.Close, LimitUp: up, LimitDown: down, MinuteVol: b.Volume, At: b.Time})
		// 业务深度方案 E-08：这根线撮合完，再看这只票的卖出条件（移动止损、炸板即卖、定时卖出）。
		// 触发后下的卖单只会被之后的分钟线撮合。
		if exitErr := r.e.EvalExitRules(ctx, b.Symbol, biz.Quote{
			Time: b.Time, Open: b.Open, High: b.High, Low: b.Low, Close: b.Close, Volume: b.Volume,
			LimitUp: up, LimitDown: down,
		}, now); exitErr != nil {
			r.log.Warnf("exit rules %s: %v", b.Symbol, exitErr)
		}
	}
}

func (r *Runner) onExit(msg *nats.Msg) {
	op := observe.ForService("trade").Op("risk_exit")
	op.Received()
	env, err := events.Unmarshal(msg.Data)
	var observed func(observe.Outcome)
	if err == nil {
		observed = op.BeginFrom(env.SourceOrZero(), env.Time)
	} else {
		observed = op.Begin()
	}
	outcome := observe.Rejected
	defer func() { observed(outcome) }()
	ctx, finish, active := r.beginCallback()
	if !active {
		outcome = observe.Cancelled
		return // Leave unacknowledged for the next active instance.
	}
	defer finish()
	if err != nil || env.Subject != events.SubjectRiskExit || env.Source != "risk" || msg.Subject != events.SubjectRiskExit {
		r.log.Warnf("exit envelope: %v", err)
		_ = msg.Ack()
		return
	}
	var body struct {
		ExitID  string  `json:"exit_id"`
		Symbol  string  `json:"symbol"`
		Account string  `json:"account_type"`
		Volume  int     `json:"volume"`
		Price   float64 `json:"price"`
		Trigger string  `json:"trigger"`
	}
	if err := json.Unmarshal(env.Payload, &body); err != nil || body.ExitID == "" || body.Volume <= 0 || body.Price <= 0 || (body.Account != "SIM" && body.Account != "LIVE") {
		r.log.Warnf("exit payload: %v", err)
		_ = msg.Ack()
		return
	}
	if ctx.Err() != nil {
		outcome = observe.Cancelled
		return
	}
	order, err := r.e.Place(events.ContextWithEnvelope(ctx, env), biz.PlaceRequest{
		ClientOrderID: body.ExitID,
		Account:       body.Account,
		Symbol:        body.Symbol,
		Side:          "sell",
		Price:         body.Price,
		Volume:        body.Volume,
		Source:        "watch",
		Operator:      "risk",
		ForceExit:     true,
		// A protection trigger such as "stop_loss" is not a strategy signal ID.
		// Its original event remains the causal source of this exit order.
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			outcome = observe.Cancelled
		} else {
			outcome = observe.Failed
		}
		r.log.Warnf("exit place %s: %v", body.Symbol, err)
		if ctx.Err() == nil {
			_ = msg.Nak()
		}
		return
	}
	if order.Status == biz.StatusRejected {
		outcome = observe.Rejected
	} else {
		outcome = observe.Succeeded
	}
	r.log.Infof("exit order %s %s %s", order.ClientOrderID, order.Status, order.Reason)
	_ = msg.Ack()
}

func (r *Runner) beginStop() <-chan struct{} {
	r.lifecycle.Lock()
	defer r.lifecycle.Unlock()
	if r.done == nil {
		r.done = make(chan struct{})
	}
	if !r.stopping {
		r.stopping = true
		if r.cancel != nil {
			r.cancel()
		}
		bars, exits, signals := r.sub, r.exitSub, r.sigSub
		r.sub, r.exitSub, r.sigSub = nil, nil, nil
		go func() {
			if bars != nil {
				_ = bars.Unsubscribe()
			}
			if exits != nil {
				_ = exits.Unsubscribe()
			}
			if signals != nil {
				_ = signals.Unsubscribe()
			}
			r.wg.Wait()
			close(r.done)
		}()
	}
	return r.done
}

func (r *Runner) Stop(ctx context.Context) error {
	done := r.beginStop()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Runner) loop(ctx context.Context) {
	snap := time.NewTicker(r.interval)
	dispatch := time.NewTicker(500 * time.Millisecond)
	// 干预账本每半小时结算一次到期记录：分钟线有保留期，只等用户打开报表才结算会缺行情。
	var ledgerAt time.Time
	defer snap.Stop()
	defer dispatch.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-snap.C:
			c, cancel := context.WithTimeout(ctx, 10*time.Second)
			if c.Err() != nil {
				cancel()
				return
			}
			if err := observedTradeCall("intent_recovery", func() error { return r.e.RecoverIntents(c) }); err != nil && c.Err() == nil {
				r.log.Warnf("recover intents: %v", err)
			}
			if c.Err() == nil {
				if err := observedTradeCall("snapshot", func() error { _, err := r.e.Snapshot(c, "SIM"); return err }); err != nil && c.Err() == nil {
					r.log.Warnf("snapshot: %v", err)
					r.channelFail()
				} else if c.Err() == nil {
					r.channelOK()
				}
			}
			if c.Err() == nil && time.Since(ledgerAt) >= 30*time.Minute {
				ledgerAt = time.Now()
				lc, stop := context.WithTimeout(ctx, 30*time.Second)
				if _, err := r.e.SettleOverrides(lc); err != nil && ctx.Err() == nil {
					r.log.Warnf("override ledger: %v", err)
				}
				stop()
			}
			cancel()
		case <-dispatch.C:
			c, cancel := context.WithTimeout(ctx, 10*time.Second)
			if c.Err() != nil {
				cancel()
				return
			}
			if err := observedTradeCall("plan_tick", func() error { return r.e.TickPlans(c) }); err != nil && c.Err() == nil {
				r.log.Debugf("conditional plans: %v", err)
			}
			if c.Err() == nil {
				if err := observedTradeCall("confirm_expiry", func() error { return r.e.ExpireConfirms(c) }); err != nil && c.Err() == nil {
					r.log.Warnf("confirm: %v", err)
				}
				if r.e.HITL() != nil {
					r.e.HITL().ExpireTimeouts(c)
				}
			}
			if c.Err() == nil {
				if err := observedTradeCall("watch_sweep", func() error { return r.e.SweepWorking(c) }); err != nil && c.Err() == nil {
					r.log.Warnf("chase: %v", err)
				}
			}
			if c.Err() == nil {
				if err := observedTradeCall("outbox", func() error { _, err := r.box.Dispatch(c, 100); return err }); err != nil && c.Err() == nil {
					r.log.Warnf("outbox: %v", err)
				}
			}
			cancel()
		}
	}
}
