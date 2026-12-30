package core

import (
	"context"
	"os"
	"sync"
	"time"

	"server/app/datahub/internal/biz"
	"server/conf"
	"server/pkg/events"
	"server/pkg/observe"
	"server/pkg/registry"
	"server/pkg/scheduler"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/google/wire"
)

var ProviderSet = wire.NewSet(NewWorker)

const (
	tickEvery     = 20 * time.Second
	healthEvery   = time.Minute
	dispatchEvery = 500 * time.Millisecond
	backfillEvery = 2 * time.Second
	beatEvery     = 15 * time.Second
)

type Worker struct {
	col    *biz.Collector
	beater *registry.Beater
	bus    *events.Bus
	cfg    *conf.Datahub
	cal    *tradecal.Calendar
	sched  *scheduler.Scheduler
	log    *log.Helper
	addr   string
	id     string

	cancel      context.CancelFunc
	wg          sync.WaitGroup
	bfMu        sync.Mutex
	bfMu2       sync.Mutex // 确认回执节流独立锁：不与回补消费抢 bfMu
	lastConfirm time.Time
}

func NewWorker(col *biz.Collector, store scheduler.Store, beat *registry.Beater, bus *events.Bus, cfg *conf.Datahub, logger log.Logger) (*Worker, error) {
	id, _ := os.Hostname()
	addr := ":2011"
	if h := cfg.GetHttp(); h != nil && h.GetAddr() != "" {
		addr = h.GetAddr()
	}
	w := &Worker{
		col: col, beater: beat, bus: bus, cfg: cfg, cal: tradecal.Default,
		log: log.NewHelper(log.With(logger, "module", "datahub/core")), addr: addr, id: id,
	}
	w.sched = scheduler.New(w.cal, store, w.jobs()...)
	return w, nil
}

func (w *Worker) jobs() []scheduler.Job {
	day := func(domain string) func(context.Context) error {
		return func(ctx context.Context) error { return w.collect(ctx, domain) }
	}
	return []scheduler.Job{
		{Name: "datahub.macro", Spec: "50 7 * * *", Timeout: 3 * time.Minute, Retry: 2, Run: day(biz.DomainMacro)},
		{Name: "datahub.security", Spec: "0 8 * * *", TradingDayOnly: true, Timeout: 3 * time.Minute, Retry: 2, Run: day(biz.DomainSecurity)},
		// 盘前八点可能仍是昨日行情。集合竞价后和盘后再核验一次当日名录，不沿用过期时间。
		{Name: "datahub.security_auction", Spec: "18 9 * * *", TradingDayOnly: true, Timeout: 3 * time.Minute, Retry: 1, MaxDelay: 8 * time.Minute, Run: day(biz.DomainSecurity)},
		{Name: "datahub.security_close", Spec: "12 15 * * *", TradingDayOnly: true, Timeout: 3 * time.Minute, Retry: 1, MaxDelay: 2 * time.Hour, Run: day(biz.DomainSecurity)},
		// 板块成分逐板块抓（~500 个 × 3 类榜单）且东财客户端 QPS=2，5 分钟会稳定超时（D-05）；
		// 实测一轮约 15 分钟，域预算 25 分钟、作业上限 30 分钟留出失败定性余量。
		// 放 03:20 而不是 08:10：成分是 T-1 口径，早跑不影响正确性；3 次尝试即使全耗时也在
		// 05:00 前结束，不会与 08:00–08:20 的早间作业抢串行调度器（调度器已改为单作业失败
		// 不阻断同轮其它作业，并为失败 slot 加冷却）。
		{Name: "datahub.sector", Spec: "20 3 * * *", TradingDayOnly: true, Timeout: 30 * time.Minute, Retry: 2, Run: day(biz.DomainSector)},
		// 报表轮换烟雾探测赶在 08:10 两融采集前；网页系报表名会轮换（两融汇总旧表 9501 是活例），当日可见。
		// 每日都跑（不限交易日）：周末轮换周一 08:05 首轮即报，日期过滤用 LastOpenDay 保证非交易日也有数据基线。
		{Name: "datahub.probe_report", Spec: "5 8 * * *", Timeout: 3 * time.Minute, Retry: 1, Run: w.probeReports},
		{Name: "datahub.margin", Spec: "10 8 * * *", TradingDayOnly: true, Timeout: 3 * time.Minute, Retry: 2, Run: w.marginPrev},
		{Name: "datahub.margin_mkt", Spec: "12 8 * * *", TradingDayOnly: true, Timeout: 3 * time.Minute, Retry: 2, Run: w.marginMktPrev},
		{Name: "datahub.overseas", Spec: "20 8 * * *", TradingDayOnly: true, Timeout: 3 * time.Minute, Retry: 2, Run: day(biz.DomainOverseas)},
		{Name: "datahub.finance", Spec: "20 8 * * *", TradingDayOnly: true, Timeout: 3 * time.Minute, Retry: 2, Run: day(biz.DomainFinance)},
		// 持仓的分红送转明细：开盘前取，交易账本当天就能按新股数算可卖数量；午间再补一次早上没取到的。
		{Name: "datahub.corp_action", Spec: "45 8 * * *", TradingDayOnly: true, Timeout: 3 * time.Minute, Retry: 3, Run: w.corpActions},
		{Name: "datahub.corp_action_noon", Spec: "40 11 * * *", TradingDayOnly: true, Timeout: 3 * time.Minute, Retry: 2, Run: w.corpActions},
		// 解禁窗口赶在 brain 15:50 复盘前滚一次：盘后前、避开收盘忙时；失败也有 T-1 窗口兜底。
		{Name: "datahub.unlock", Spec: "25 15 * * *", TradingDayOnly: true, Timeout: 3 * time.Minute, Retry: 2, Run: w.unlockDaily},
		{Name: "datahub.daily_bar", Spec: "0 16 * * *", TradingDayOnly: true, Timeout: 20 * time.Minute, Retry: 2, Run: day(biz.DomainDailyBar)},
		{Name: "datahub.adj_factor", Spec: "20 16 * * *", TradingDayOnly: true, DependsOn: []string{"datahub.daily_bar"}, Timeout: 20 * time.Minute, Retry: 2, Run: day(biz.DomainAdjFactor)},
		{Name: "datahub.money_flow", Spec: "30 16 * * *", TradingDayOnly: true, Timeout: 5 * time.Minute, Retry: 2, Run: day(biz.DomainMoneyFlow)},
		{Name: "datahub.minute_bar", Spec: "40 16 * * *", TradingDayOnly: true, Timeout: 40 * time.Minute, Retry: 1, Run: day(biz.DomainMinuteBar)},
		{Name: "datahub.hsgt", Spec: "50 16 * * *", TradingDayOnly: true, Timeout: 3 * time.Minute, Retry: 2, Run: day(biz.DomainHsgtTop10)},
		// Tushare 在 15–17 点出当日股本与市值；影子评分的中性化版本 18:40 要用。
		{Name: "datahub.daily_basic", Spec: "10 17 * * *", TradingDayOnly: true, Timeout: 5 * time.Minute, Retry: 2, Run: day(biz.DomainDailyBasic)},
		{Name: "datahub.lhb", Spec: "30 17 * * *", TradingDayOnly: true, Timeout: 5 * time.Minute, Retry: 2, Run: day(biz.DomainLhb)},
		// 大宗交易为盘后披露（东财 RPT_DATA_BLOCKTRADE 收盘后陆续出齐），排在龙虎榜之后入库。
		{Name: "datahub.block_trade", Spec: "40 17 * * *", TradingDayOnly: true, Timeout: 3 * time.Minute, Retry: 2, Run: w.blockTradeDaily},
		{Name: "datahub.reconcile", Spec: "0 18 * * *", TradingDayOnly: true, DependsOn: []string{"datahub.daily_bar"}, Timeout: 10 * time.Minute, Retry: 1, Run: w.reconcile},
		// 07:30 补前一晚的漏，18:30 收当天的；调度按「当天成功过一次」判重，同名双时刻只会跑一次，所以拆成两项。
		{Name: "datahub.gap_scan_am", Spec: "30 7 * * *", Timeout: 5 * time.Minute, Retry: 1, Run: w.scanGaps},
		{Name: "datahub.gap_scan_pm", Spec: "30 18 * * *", Timeout: 5 * time.Minute, Retry: 1, Run: w.scanGaps},
		{Name: "datahub.purge_raw", Spec: "0 3 * * *", Timeout: time.Minute, Retry: 1, Run: w.purgeRaw},
	}
}

func (w *Worker) collect(ctx context.Context, domain string) error {
	if !w.col.Pipeline().DomainEnabled(domain) {
		return nil
	}
	_, err := w.col.RunDomain(ctx, domain, "", "")
	if err != nil {
		w.log.Errorf("%s: %v", domain, err)
	}
	return err
}

func (w *Worker) corpActions(ctx context.Context) error {
	ctx = biz.OpenRunTrace(ctx)
	if !w.col.Pipeline().DomainEnabled(biz.DomainAdjFactor) {
		return nil
	}
	_, err := w.col.CollectCorpActions(ctx, time.Now())
	return err
}

func (w *Worker) marginPrev(ctx context.Context) error {
	ctx = biz.OpenRunTrace(ctx)
	if !w.col.Pipeline().DomainEnabled(biz.DomainMargin) {
		return nil
	}
	day, err := w.col.PreviousOpenDay(time.Now())
	if err != nil {
		return err
	}
	_, err = w.col.CollectMargin(ctx, day, "")
	return err
}

// unlockDaily/blockTradeDaily 每日调度入口空运行 → D10 sunk 立即登记待补（不再等下一交易日）；
// 有 pending 任务覆盖当日即跳过采集（仅本调度入口接守卫与钩子；手动 RPC 链 service.Collect→RunDomain
// 本批未接——补入口时守同一规约）。
func (w *Worker) unlockDaily(ctx context.Context) error {
	ctx = biz.OpenRunTrace(ctx)
	if !w.col.Pipeline().DomainEnabled(biz.DomainUnlock) {
		return nil
	}
	day, err := w.col.LastOpenDay(time.Now())
	if err != nil {
		return err
	}
	if covered, cerr := w.col.BackfillCovered(ctx, biz.DomainUnlock, day); cerr == nil && covered {
		return nil
	}
	r, err := w.col.CollectUnlock(ctx, day, "")
	if err == nil {
		w.col.SunkEmptyBackfill(ctx, biz.DomainUnlock, day, r)
	}
	return err
}

func (w *Worker) blockTradeDaily(ctx context.Context) error {
	ctx = biz.OpenRunTrace(ctx)
	if !w.col.Pipeline().DomainEnabled(biz.DomainBlockTrade) {
		return nil
	}
	day, err := w.col.LastOpenDay(time.Now())
	if err != nil {
		return err
	}
	if covered, cerr := w.col.BackfillCovered(ctx, biz.DomainBlockTrade, day); cerr == nil && covered {
		return nil
	}
	r, err := w.col.CollectBlockTrades(ctx, day, "")
	if err == nil {
		w.col.SunkEmptyBackfill(ctx, biz.DomainBlockTrade, day, r)
	}
	return err
}

// marginMktPrev 与 marginPrev 同一 T+1 口径：全市场两融次交易日早上才有。
func (w *Worker) marginMktPrev(ctx context.Context) error {
	ctx = biz.OpenRunTrace(ctx)
	if !w.col.Pipeline().DomainEnabled(biz.DomainMarginMkt) {
		return nil
	}
	day, err := w.col.PreviousOpenDay(time.Now())
	if err != nil {
		return err
	}
	_, err = w.col.CollectMarginMkt(ctx, day, "")
	return err
}

func (w *Worker) reconcile(ctx context.Context) error {
	ctx = biz.OpenRunTrace(ctx)
	day, err := w.col.LastOpenDay(time.Now())
	if err != nil {
		return err
	}
	_, err = w.col.Reconcile(ctx, day, biz.ReconcileOptions{})
	return err
}

// probeReports 每日报表烟雾探测（巡检编排见 biz.ProbeReports）。
func (w *Worker) probeReports(ctx context.Context) error {
	ctx = biz.OpenRunTrace(ctx)
	_, err := w.col.ProbeReports(ctx)
	if err != nil && ctx.Err() == nil {
		w.log.Errorf("probe_reports: %v", err)
	}
	return err
}

func (w *Worker) scanGaps(ctx context.Context) error {
	r, err := w.col.ScanGaps(biz.OpenRunTrace(ctx))
	if r.Rows > 0 {
		w.log.Infof("gap scan: %s", r.Message)
	}
	return err
}

func (w *Worker) purgeRaw(ctx context.Context) error {
	keep := time.Duration(w.cfg.GetRawKeepDays()) * 24 * time.Hour
	n, err := w.col.PurgeRaw(ctx, keep)
	if n > 0 {
		w.log.Infof("purged %d raw responses", n)
	}
	return err
}

func (w *Worker) Start(ctx context.Context) error {
	if w.cfg.GetJobsDisabled() {
		w.log.Info("jobs disabled")
		return nil
	}
	runCtx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	w.wg.Add(6)
	go w.scheduleLoop(runCtx)
	go w.snapshotLoop(runCtx)
	go w.intradayLoop(runCtx)
	go w.intelLoop(runCtx)
	go w.maintainLoop(runCtx)
	go w.backfillLoop(runCtx)
	w.recoverRunning(runCtx)
	w.log.Info("collector loops started")
	return nil
}

func (w *Worker) recoverRunning(ctx context.Context) {
	jobs, err := w.col.RecoverBackfills(ctx)
	if err != nil {
		w.log.Errorf("recover backfill: %v", err)
		return
	}
	for _, job := range jobs {
		if job.Status != biz.JobRunning {
			continue
		}
		w.log.Infof("resume interrupted backfill %d %s", job.ID, job.Domain)
		go func(job biz.BackfillJob) {
			w.bfMu.Lock()
			defer w.bfMu.Unlock()
			w.col.RunBackfill(ctx, job)
		}(job)
	}
}

func (w *Worker) Stop(ctx context.Context) error {
	if w.cancel != nil {
		w.cancel()
	}
	done := make(chan struct{})
	go func() { w.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
	return nil
}

func (w *Worker) scheduleLoop(ctx context.Context) {
	defer w.wg.Done()
	t := time.NewTicker(tickEvery)
	defer t.Stop()
	for {
		if err := w.sched.Tick(ctx, time.Now()); err != nil && ctx.Err() == nil {
			w.log.Errorf("scheduler: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// 15:00 起交易日历已是 PostClose，撮合结果还在分批到达。给 15:05 定稿留两分钟。
// 不延长交易时段，也不唤醒其他盘中采集器。
func snapshotDue(sess tradecal.Session, now, lastClosePoll time.Time) bool {
	if biz.InQuoteSession(sess) {
		return true
	}
	if sess.Phase != tradecal.PostClose {
		return false
	}
	t := now.In(tradecal.Shanghai())
	return t.Minute() < 3 && now.Sub(lastClosePoll) >= 15*time.Second
}

func (w *Worker) snapshotLoop(ctx context.Context) {
	defer w.wg.Done()
	every := 3 * time.Second
	if s := w.cfg.GetSnapshot(); s != nil && s.GetInterval() != nil && s.GetInterval().AsDuration() > 0 {
		every = s.GetInterval().AsDuration()
	}
	t := time.NewTicker(every)
	defer t.Stop()
	var lastClosePoll time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if !w.col.Pipeline().DomainEnabled(biz.DomainSnapshot) {
				continue
			}
			now := time.Now()
			sess, err := w.cal.SessionAt(now)
			if err != nil || !snapshotDue(sess, now, lastClosePoll) {
				continue
			}
			if sess.Phase == tradecal.PostClose {
				lastClosePoll = now
			}
			if _, err := w.col.CollectSnapshot(biz.OpenRunTrace(ctx)); err != nil && ctx.Err() == nil {
				w.log.Errorf("snapshot: %v", err)
			}
		}
	}
}

func (w *Worker) intradayLoop(ctx context.Context) {
	defer w.wg.Done()
	// 三个域各自一条协程：全市场资金流要翻 55 页、近半分钟，串行会把涨停池的 10 秒节奏拖到 40 秒。
	jobs := map[string]struct {
		every time.Duration
		run   func(context.Context) error
	}{
		biz.DomainLimitPool: {10 * time.Second, func(ctx context.Context) error {
			_, err := w.col.CollectLimitPool(ctx, time.Now(), "")
			return err
		}},
		biz.DomainSectorQuote: {10 * time.Second, func(ctx context.Context) error {
			_, err := w.col.CollectSectorQuotes(ctx)
			return err
		}},
		biz.DomainMoneyFlow: {time.Minute, func(ctx context.Context) error {
			_, err := w.col.CollectIntradayFlow(ctx)
			return err
		}},
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	for domain, job := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			t := time.NewTicker(time.Second)
			defer t.Stop()
			last := map[string]time.Time{}
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					if sess, err := w.cal.SessionAt(time.Now()); err != nil || !sess.Trading {
						continue
					}
					w.maybe(ctx, domain, job.every, last, job.run)
				}
			}
		}()
	}
}

func (w *Worker) intelLoop(ctx context.Context) {
	defer w.wg.Done()
	t := time.NewTicker(time.Second)
	defer t.Stop()
	last := map[string]time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			w.maybe(ctx, biz.DomainFlash, time.Minute, last, func(ctx context.Context) error {
				_, err := w.col.CollectIntel(ctx, biz.DomainFlash)
				return err
			})
			w.maybe(ctx, biz.DomainNews, time.Minute, last, func(ctx context.Context) error {
				_, err := w.col.CollectIntel(ctx, biz.DomainNews)
				return err
			})
			w.maybe(ctx, biz.DomainAnnouncement, time.Minute, last, func(ctx context.Context) error {
				_, err := w.col.CollectIntel(ctx, biz.DomainAnnouncement)
				return err
			})
			w.maybe(ctx, biz.DomainReport, 10*time.Minute, last, func(ctx context.Context) error {
				_, err := w.col.CollectIntel(ctx, biz.DomainReport)
				return err
			})
			w.maybe(ctx, biz.DomainHotRank, 5*time.Minute, last, func(ctx context.Context) error {
				_, err := w.col.CollectHotRank(ctx)
				return err
			})
			// 股吧舆情：仅持仓+近 3 日信号股低频扫；gbapi 高频会触发验证码封禁，interval 勿低于 900s。
			w.maybe(ctx, biz.DomainGuba, 15*time.Minute, last, func(ctx context.Context) error {
				_, err := w.col.CollectIntel(ctx, biz.DomainGuba)
				return err
			})
		}
	}
}

func (w *Worker) maybe(ctx context.Context, domain string, def time.Duration, last map[string]time.Time, fn func(context.Context) error) {
	if !w.col.Pipeline().DomainEnabled(domain) {
		return
	}
	every := def
	if dc, ok := w.col.Pipeline().DomainConfig(domain); ok && dc.Interval > 0 {
		every = dc.Interval
	}
	if time.Since(last[domain]) < every {
		return
	}
	last[domain] = time.Now()
	finish := observe.ForService("datahub").Op("scheduled_collect").Begin()
	err := fn(biz.OpenRunTrace(ctx))
	observe.FinishError(finish, err)
	if err != nil && ctx.Err() == nil {
		w.log.Errorf("%s: %v", domain, err)
	}
}

func (w *Worker) maintainLoop(ctx context.Context) {
	defer w.wg.Done()
	health := time.NewTicker(healthEvery)
	dispatch := time.NewTicker(dispatchEvery)
	beat := time.NewTicker(beatEvery)
	defer health.Stop()
	defer dispatch.Stop()
	defer beat.Stop()
	w.beat(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-health.C:
			if err := w.col.PersistHealth(ctx); err != nil && ctx.Err() == nil {
				w.log.Errorf("health: %v", err)
			}
		case <-dispatch.C:
			if _, err := w.col.DispatchOutbox(ctx); err != nil && ctx.Err() == nil {
				w.log.Errorf("outbox: %v", err)
			}
		case <-beat.C:
			w.beat(ctx)
		}
	}
}

func (w *Worker) beat(ctx context.Context) {
	if err := w.beater.Beat(ctx, "datahub", w.id, w.addr); err != nil && ctx.Err() == nil {
		w.log.Errorf("heartbeat: %v", err)
	}
}

func (w *Worker) backfillLoop(ctx context.Context) {
	defer w.wg.Done()
	t := time.NewTicker(backfillEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			jobs, err := w.col.RecoverBackfills(ctx)
			if err != nil {
				w.log.Errorf("backfill list: %v", err)
				continue
			}
			for _, job := range jobs {
				if ctx.Err() != nil {
					return
				}
				if job.Status != biz.JobPending {
					continue
				}
				w.bfMu.Lock()
				done := w.col.RunBackfill(ctx, job)
				w.bfMu.Unlock()
				w.log.Infof("backfill %d %s %s rows=%d", done.ID, done.Domain, done.Status, done.Rows)
			}
			// D10 确认回执：已完成 sunk 任务按窗口行数复核真回补/登记重查。
			// tick 2s 为回补消费节奏；确认链重库读（2 域 ListBackfills + 逐任务 DomainRows），
			// 走 60s 节流——每条任务进程内只裁决一次，跑快了只是空转库。
			w.maybeConfirmSunk(ctx)
		}
	}
}

func (w *Worker) maybeConfirmSunk(ctx context.Context) {
	w.bfMu2.Lock()
	if time.Since(w.lastConfirm) < 60*time.Second {
		w.bfMu2.Unlock()
		return
	}
	w.lastConfirm = time.Now()
	w.bfMu2.Unlock()
	w.col.ConfirmSunkBackfills(ctx)
}
