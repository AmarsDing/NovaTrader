package biz

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"server/pkg/accountstate"
	"server/pkg/events"
	"server/pkg/market"
	"server/pkg/risk"
	"server/pkg/symbol"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/google/uuid"
)

const (
	reservationTTL = 60 * time.Second
	// reservationAbandon：放行后这么久形成的完整快照仍没有该委托，视为从未入账。
	reservationAbandon = 5 * time.Minute
	exitCooldown       = 60 * time.Second
	quoteCacheTTL      = time.Second
	refRefresh         = 10 * time.Minute
	blacklistRefresh   = 30 * time.Second
)

// ErrInvalid 是参数错误，service 层转成 400。
var ErrInvalid = errors.New("invalid")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

type reservation struct {
	risk.Reservation
	account risk.AccountType
}

type cachedQuote struct {
	snap    Snapshot
	fetched time.Time
}

// Engine 持有风控的全部内存状态。Check 串行执行，保证同一笔资金不会被两张单同时用掉。
type Engine struct {
	repo   Repo
	quotes QuoteSource
	audit  Auditor
	pub    Publisher
	log    *log.Helper

	now     func() time.Time
	session func(time.Time) tradecal.Session
	cal     *tradecal.Calendar

	ready          atomic.Bool
	restored       atomic.Bool // 启动恢复完成过。配置临时读不到时只停买入，减仓沿用上一次的有效参数。
	checkMu        sync.Mutex
	killMu         sync.Mutex
	mu             sync.RWMutex
	configMu       sync.Mutex
	configRevision int

	params        risk.Params
	mode          risk.Mode
	kill          risk.KillState
	killUnsaved   bool
	preKill       risk.Mode // 急停前的模式
	accounts      map[risk.AccountType]risk.Account
	accountStates map[risk.AccountType]accountstate.Snapshot
	cache         map[string]cachedQuote
	ref           map[string]RefInfo
	refAt         time.Time
	market        risk.Market
	blacklist     map[string]bool
	blacklistAt   time.Time

	lastQuoteAt  time.Time
	heldQuoteAt  map[string]time.Time
	tradingSince time.Time

	reservations map[string]reservation
	day          string
	buys         map[risk.AccountType]int
	rates        map[risk.AccountType]*risk.Rate
	breakers     map[risk.AccountType]string
	marketBrk    string
	highs        map[string]highMark
	anchors      map[string]holdingAnchor
	anchorsAt    time.Time
	approved     map[string]approval
	cancelled    map[string]bool          // 当日已计入撤单率的委托
	cancelPassed map[risk.AccountType]int // CheckCancel 已计数、还没等到回报的撤单
	noticed      map[string]time.Time
	notices      []string
	news         map[string]string
	exits        map[string]time.Time
	checks       []risk.CheckMark
	rejectAlert  time.Time
	protections  *protections

	// R17 危机流动性四级降仓守卫、R03 公司行动避雷器/严重异动/近10日低点，以及 R19 组合收益矩阵。
	crisis           *risk.CrisisLiquidityGuard
	corpActions      *risk.CorporateActionGuard
	corpActionActive bool
	low10d           map[string]float64
	severeAnomaly    map[string]risk.SevereAnomalyState
	assetReturns     map[string][]float64
	assetVol         map[string]float64
}

func NewEngine(repo Repo, quotes QuoteSource, audit Auditor, pub Publisher, logger log.Logger) *Engine {
	e := &Engine{
		repo: repo, quotes: quotes, audit: audit, pub: pub,
		log:           log.NewHelper(log.With(logger, "module", "risk/biz")),
		now:           time.Now,
		cal:           tradecal.Default,
		params:        risk.Defaults(),
		accounts:      map[risk.AccountType]risk.Account{},
		accountStates: map[risk.AccountType]accountstate.Snapshot{},
		cache:         map[string]cachedQuote{},
		ref:           map[string]RefInfo{},
		blacklist:     map[string]bool{},
		reservations:  map[string]reservation{},
		buys:          map[risk.AccountType]int{},
		rates:         map[risk.AccountType]*risk.Rate{risk.SIM: {}, risk.LIVE: {}},
		breakers:      map[risk.AccountType]string{},
		highs:         map[string]highMark{},
		anchors:       map[string]holdingAnchor{},
		approved:      map[string]approval{},
		cancelled:     map[string]bool{},
		cancelPassed:  map[risk.AccountType]int{},
		noticed:       map[string]time.Time{},
		news:          map[string]string{},
		exits:         map[string]time.Time{},
		protections:   newProtections(),
		crisis:        risk.NewCrisisLiquidityGuard(risk.DefaultCrisisConfig()),
		corpActions:   risk.NewCorporateActionGuard(risk.DefaultCorpActionConfig()),
		low10d:        map[string]float64{},
		severeAnomaly: map[string]risk.SevereAnomalyState{},
		assetReturns:  map[string][]float64{},
		assetVol:      map[string]float64{},
	}
	e.session = func(t time.Time) tradecal.Session {
		s, err := e.cal.SessionAt(t)
		if err != nil {
			return tradecal.Session{Phase: tradecal.Closed}
		}
		return s
	}
	return e
}

// Start 从库里恢复参数、Kill Switch 和模式。Kill Switch 已触发时保持触发。
func (e *Engine) Start(ctx context.Context) error {
	e.ready.Store(false)
	rows, err := e.repo.LoadParams(ctx)
	if err != nil {
		return fmt.Errorf("risk: load params: %w", err)
	}
	p, errs := risk.FromConfig(rows)
	for _, err := range errs {
		e.log.Warnf("ignore bad param: %v", err)
	}
	kill, err := e.repo.LastKill(ctx)
	if err != nil {
		return fmt.Errorf("risk: load kill switch: %w", err)
	}
	mode, ok, err := e.repo.LastMode(ctx)
	if err != nil {
		return fmt.Errorf("risk: load mode: %w", err)
	}
	if !ok {
		mode = risk.L0
	}
	if kill.Active {
		mode = risk.L0
	}
	if mode >= risk.L2 && !p.LiveAdmitted {
		mode = risk.L1
	}
	now := e.now().In(tradecal.Shanghai())
	day, err := e.repo.RestoreDay(ctx, time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, tradecal.Shanghai()))
	if err != nil {
		return fmt.Errorf("risk: restore day: %w", err)
	}
	e.mu.Lock()
	e.params, e.kill, e.mode = p, kill, mode
	e.day = e.dayKey(now)
	for a, why := range day.Breakers {
		e.breakers[a] = why
	}
	for a, n := range day.Buys {
		e.buys[a] = n
	}
	if kill.Active {
		// 急停前的模式没有单独落库。重启后只敢让模拟盘的保护性卖单继续，实盘等人工恢复。
		e.preKill = risk.L1
	}
	orders := map[risk.AccountType]int{}
	for _, o := range day.Orders {
		o.Order.Symbol = strings.ToUpper(o.Order.Symbol)
		if _, dup := e.approved[o.Order.ClientID]; !dup {
			orders[o.Order.Account]++
		}
		// 预留跟着恢复：崩溃前放行、还没进快照的委托仍占资金和可卖数量，下面装载快照时会清掉已入账的。
		e.approve(o.Order, o.Volume, o.At)
	}
	for a, r := range e.rates {
		r.Restore(now, orders[a], day.Cancels[a])
	}
	e.mu.Unlock()
	e.refreshRef(ctx)
	e.refreshBlacklist(ctx)
	snapshots, err := e.repo.LoadAccountSnapshots(ctx)
	if err != nil {
		return fmt.Errorf("risk: restore accounts: %w", err)
	}
	for _, state := range snapshots {
		if err := e.installAccount(ctx, state, true); err != nil {
			return fmt.Errorf("risk: restore account: %w", err)
		}
	}
	e.refreshAnchors(ctx)
	if err := e.ReloadConfig(ctx); err != nil {
		return err
	}
	e.ready.Store(true)
	e.restored.Store(true)
	e.log.Infof("risk started: mode=%s kill_switch=%v", mode, kill.Active)
	return nil
}

func (e *Engine) dayKey(t time.Time) string {
	return t.In(tradecal.Shanghai()).Format("2006-01-02")
}

func normSymbol(raw string) (string, bool) {
	s, err := symbol.Parse(raw)
	if err != nil {
		return "", false
	}
	return s.Tongdaxin(), true
}

// Check 是事前校验。ctx 到期视为拒绝。
func (e *Engine) Check(ctx context.Context, o risk.Order) (risk.Decision, time.Duration) {
	start := time.Now()
	if s, ok := normSymbol(o.Symbol); ok {
		o.Symbol = s
	}
	snap, haveSnap := e.quote(ctx, o.Symbol)

	e.checkMu.Lock()
	defer e.checkMu.Unlock()
	now := e.now()
	in, p := e.input(o, now, snap, haveSnap)
	d := risk.Check(in, p)
	if o.ExpectedConfigRevision != nil && *o.ExpectedConfigRevision != in.ConfigRevision {
		d = risk.Reject(risk.RuleInvalid, "风控尚未加载计划绑定的配置版本")
	}
	e.mu.RLock()
	prior, again := e.approved[o.ClientID]
	why := ""
	if d.Approved {
		why = e.gate(o, now, p)
	}
	e.mu.RUnlock()
	switch {
	case why != "":
		d = risk.Reject(risk.RuleInvalid, why)
	case again && !o.IsCancel && !prior.same(o):
		// 同一编号只能代表同一笔委托，否则第二笔会顶掉第一笔的预留。
		d = risk.Reject(risk.RuleInvalid, "client_order_id 已用于另一笔委托")
	}
	if !e.usable(o) {
		d = risk.Reject(risk.RuleInvalid, "风控尚未从库里恢复状态")
	}
	if ctx.Err() != nil {
		d = risk.Reject(risk.RuleInvalid, "风控超时")
	}
	lat := time.Since(start)
	if !e.audit.Submit(AuditRecord{Decision: d, Input: in, Latency: lat}) {
		e.log.Errorf("audit queue full, reject %s", o.ClientID)
		return risk.Reject(risk.RuleInvalid, "审计队列已满"), lat
	}
	if d.Approved {
		e.commit(in, d, now)
	}
	e.noteCheck(now, d.Approved)
	if !d.Approved && o.Side == risk.Sell && o.Source == risk.Watch {
		// 止损被拒必须让人知道，不能只留在审计表里。
		e.mu.Lock()
		e.notice("stop|"+string(o.Account)+"|"+o.Symbol, fmt.Sprintf("%s %s 保护性卖单 %d 股被拒，请人工处理：%s",
			o.Account, o.Symbol, o.Volume, d.Reason), 5*time.Minute)
		e.mu.Unlock()
	}
	return d, lat
}

// usable 判断风控状态能否用于这笔委托。启动恢复没完成时一律不放行；
// 运行中配置暂时读不到（ready 被置 false）只停买入，数据库抖动不能让止损失效。
func (e *Engine) usable(o risk.Order) bool {
	return e.ready.Load() || o.Side == risk.Sell && e.restored.Load()
}

func (e *Engine) noteCheck(at time.Time, approved bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.checks = append(e.checks, risk.CheckMark{At: at, Approved: approved})
	if len(e.checks) > 10000 {
		e.checks = e.checks[len(e.checks)-10000:]
	}
}

func (e *Engine) input(o risk.Order, now time.Time, snap Snapshot, haveSnap bool) (risk.Input, risk.Params) {
	e.rollDay(now)
	e.mu.RLock()
	defer e.mu.RUnlock()
	acct := e.accounts[o.Account]
	if acct.Holdings == nil {
		acct.Holdings = map[string]risk.Holding{}
	}
	if o.Sector == "" {
		o.Sector = e.ref[o.Symbol].Industry
	}
	in := risk.Input{
		ConfigRevision: e.configRevision,
		Now:            now,
		Session:        e.session(now),
		Mode:           e.mode,
		KillSwitch:     e.kill.Active,
		Breaker:        e.breakers[o.Account],
		Order:          o,
		Account:        acct,
		Market:         e.marketView(now),
		KillSource:     e.kill.Source,
		KillMode:       e.preKill,
	}
	if haveSnap {
		q := e.toQuote(snap, now)
		in.Quote = &q
	}
	symKey, hasSym := normSymbol(o.Symbol)
	if r := e.rates[o.Account]; r != nil {
		in.Counters.LastSecond, in.Counters.Today, in.Counters.OrdersToday, in.Counters.CancelsToday = r.ComplianceCounts(now)
		if hasSym {
			in.Counters.SymbolMinuteVolume, in.Counters.SymbolMinuteAmount = r.SymbolMinuteCounts(symKey, now)
		}
	}
	in.Counters.BuysToday = e.buys[o.Account]
	if prior, ok := e.approved[o.ClientID]; ok && !o.IsCancel { // 二次过审：自己已经计过数，不算在已用额度里
		if prior.side == risk.Buy && in.Counters.BuysToday > 0 {
			in.Counters.BuysToday--
		}
		if in.Counters.SymbolMinuteVolume >= prior.volume && now.Sub(prior.at) < time.Minute {
			in.Counters.SymbolMinuteVolume -= prior.volume
			in.Counters.SymbolMinuteAmount = math.Max(0, in.Counters.SymbolMinuteAmount-prior.price*float64(prior.volume))
		}
	}
	if e.crisis != nil {
		st := e.crisis.State()
		in.Crisis = &st
	}
	if hasSym && e.corpActions != nil {
		if info, ok := e.corpActions.Get(symKey); ok {
			cp := info
			in.CorporateAction = &cp
		} else if e.corpActionActive {
			in.CorporateAction = &risk.CorporateActionInfo{Symbol: symKey, DataVerified: false}
		}
	}
	// R16：保护锁定的可见状态（只挡自动买单，规则内判放行口径）。保护锁按 Tongdaxin
	// 形式（600519.SH）建键，与信号闭合侧一致；这里把订单代码归一化后再查，避免上层
	// 传入 sh600519 之类的别名形式漏查（risk.Check 内部同样归一化）。
	if hasSym {
		if v := e.protections.view(bookOfAccount(o.Account), symKey, now); v.Locked {
			in.Protection = v
		}
	}
	for _, r := range e.reservations {
		if o.Side == risk.Sell && now.Sub(r.At) > reservationTTL {
			continue // 可能已经丢失的预留不能一直挡住减仓；真在途的委托早已进快照
		}
		if r.account == o.Account {
			in.Reservations = append(in.Reservations, r.Reservation)
		}
	}
	sort.Slice(in.Reservations, func(i, j int) bool { return in.Reservations[i].At.Before(in.Reservations[j].At) })
	return in, e.paramsWithBlacklist()
}

// paramsWithBlacklist 把 stock_blacklist 内存集与严重异动快照并入参数副本。
// 两者均为空时直接复用 e.params，不开销拷贝。调用方持有读锁。
func (e *Engine) paramsWithBlacklist() risk.Params {
	if len(e.blacklist) == 0 && len(e.severeAnomaly) == 0 {
		return e.params
	}
	p := e.params.Clone()
	for s := range e.blacklist {
		p.Blacklist[s] = true
	}
	if len(e.severeAnomaly) > 0 {
		if p.SevereAnomaly == nil {
			p.SevereAnomaly = make(map[string]risk.SevereAnomalyState, len(e.severeAnomaly))
		}
		for s, st := range e.severeAnomaly {
			p.SevereAnomaly[s] = st
		}
	}
	return p
}

// marketView 把人工风险度下限叠加到 M02 的风险度上，并处理过期。调用方持有读锁。
// 隔夜的状态整份作废；当日过期的保留指数和炸板率（熔断不因断流解除），但 5 分钟跌幅清零，
// 不能拿旧跌幅清仓，情绪系数取原值和缺失值中较低的一个。
func (e *Engine) marketView(now time.Time) risk.Market {
	m := e.market
	switch max := e.params.MarketMaxAge; {
	case m.Time.IsZero() || e.dayKey(m.Time) != e.dayKey(now):
		m = risk.Market{Stale: true}
	case max > 0 && marketAge(m.Time, now) > max:
		m.PositionScale = math.Min(e.params.EmotionScale(m), e.params.EmotionScale(risk.Market{}))
		if m.PositionScale <= 0 { // 0 表示没有系数，不能让它回落到阶段表
			m.RiskLevel = 3
		}
		m.Phase, m.Index5mChange, m.Stale = "", 0, true
	}
	if e.params.RiskLevel > m.RiskLevel {
		m.RiskLevel = e.params.RiskLevel
	}
	return m
}

func (e *Engine) toQuote(s Snapshot, now time.Time) risk.Quote {
	ref, haveRef := e.ref[s.Symbol]
	q := risk.Quote{
		Symbol: s.Symbol, Last: s.Last, PrevClose: s.PreClose, Bid1: s.Bid1, Ask1: s.Ask1,
		Amount: s.Amount, PrevAmount: ref.PrevAmount, ST: ref.ST, Suspended: ref.Suspended,
		ListedDays: e.listedDays(ref.ListDate, now), RefMissing: !haveRef,
		Time: (market.Snapshot{Time: s.Time, AsOf: s.AsOf}).FreshnessTime(),
	}
	if low, ok := e.resolveLow10DLocked(s.Symbol, s.Last); ok {
		q.Low10D = &low
	}
	if s.Stale || s.Time.After(now.Add(time.Minute)) || s.AsOf.After(now.Add(time.Minute)) {
		q.Time = time.Time{}
	}
	return q
}

// resolveLow10DLocked 解析单只标的的近 10 日最低价（严守「没取到 ≠ 0」：无有效数据返回 false）。
// 调用方持有读锁或写锁。
func (e *Engine) resolveLow10DLocked(rawSym string, liveLast float64) (float64, bool) {
	sym, ok := normSymbol(rawSym)
	if !ok {
		sym = strings.ToUpper(strings.TrimSpace(rawSym))
	}
	var low float64
	has := false
	if v, found := e.low10d[sym]; found && v > 0 && !math.IsNaN(v) && !math.IsInf(v, 0) {
		low, has = v, true
	}
	if e.corpActions != nil {
		if info, found := e.corpActions.Get(sym); found && info.Low10D != nil && *info.Low10D > 0 && !math.IsNaN(*info.Low10D) && !math.IsInf(*info.Low10D, 0) {
			if !has || *info.Low10D < low {
				low, has = *info.Low10D, true
			}
		}
	}
	if has && liveLast > 0 && !math.IsNaN(liveLast) && !math.IsInf(liveLast, 0) && liveLast < low {
		low = liveLast
	}
	return low, has
}

// listedDays 数上市以来的交易日（含上市当日），只数到 30；不知道上市日返回 0。
func (e *Engine) listedDays(list, now time.Time) int {
	if list.IsZero() {
		return 0
	}
	if now.Sub(list) > 60*24*time.Hour {
		return 1000
	}
	n := 0
	for d := list; !d.After(now) && n <= 30; d = d.AddDate(0, 0, 1) {
		if ok, err := e.cal.Open(d); err == nil && ok {
			n++
		}
	}
	if n == 0 {
		n = 1
	}
	return n
}

func (e *Engine) commit(in risk.Input, d risk.Decision, now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	o := in.Order
	_, again := e.approved[o.ClientID]
	if r := e.rates[o.Account]; r != nil {
		if o.IsCancel {
			r.RecordCancel(now)
			e.cancelPassed[o.Account]++
		} else if again {
			r.RecordResubmit(now)
		} else {
			r.RecordOrder(now)
			if d.Volume > 0 {
				r.RecordSymbolOrder(o.Symbol, d.Volume, o.Price*float64(d.Volume), now)
			}
		}
	}
	if o.IsCancel {
		return
	}
	if o.Side == risk.Buy && !again {
		e.buys[o.Account]++
	}
	e.approve(o, d.Volume, now)
}

// approve 记下放行的委托并占住预留。买单占资金，卖单占可卖股数。调用方持有写锁。
func (e *Engine) approve(o risk.Order, volume int, at time.Time) {
	a := approval{account: o.Account, symbol: o.Symbol, side: o.Side, price: o.Price, asked: o.Volume, volume: volume, at: at}
	if old, ok := e.approved[o.ClientID]; ok {
		a.asked, a.at = old.asked, old.at
	}
	e.approved[o.ClientID] = a
	for _, id := range e.accountStates[o.Account].ObservedOrders {
		if id == o.ClientID { // 已在账本里，由账本计占用
			return
		}
	}
	r := risk.Reservation{ClientID: o.ClientID, Symbol: o.Symbol, Sector: o.Sector, At: at, Side: o.Side, Price: o.Price, Volume: volume}
	if o.Side == risk.Buy {
		r.Amount = o.Price * float64(volume)
	}
	e.reservations[o.ClientID] = reservation{Reservation: r, account: o.Account}
}

// quote 取一只股票的快照：内存里 1 秒内的直接用，否则读 Redis。
func (e *Engine) quote(ctx context.Context, sym string) (Snapshot, bool) {
	e.mu.RLock()
	c, ok := e.cache[sym]
	e.mu.RUnlock()
	if ok && e.now().Sub(c.fetched) < quoteCacheTTL {
		return c.snap, true
	}
	got, err := e.quotes.Quotes(ctx, []string{sym})
	if err != nil {
		e.log.Warnf("read quote %s: %v", sym, err)
		return c.snap, ok
	}
	s, found := got[sym]
	if !found {
		return Snapshot{}, false
	}
	e.storeQuotes(map[string]Snapshot{sym: s})
	return s, true
}

func (e *Engine) storeQuotes(m map[string]Snapshot) {
	now := e.now()
	e.mu.Lock()
	defer e.mu.Unlock()
	for sym, s := range m {
		e.cache[sym] = cachedQuote{snap: s, fetched: now}
		at := (market.Snapshot{Time: s.Time, AsOf: s.AsOf}).FreshnessTime()
		if !s.Stale && s.Last > 0 && !s.Time.IsZero() && !s.Time.After(now) && !s.AsOf.After(now) && at.After(e.lastQuoteAt) {
			e.lastQuoteAt = at
		}
	}
}

// rollDay 在换日时清掉当日计数、熔断锁存、利空标记、盯盘冷却和当日委托的预留（A 股委托当日有效）。
// 高点水位线不清：移动止盈看的是持仓以来的最高价，清掉就等于隔夜持仓从今天开盘重新起算。
func (e *Engine) rollDay(now time.Time) {
	key := e.dayKey(now)
	e.mu.Lock()
	defer e.mu.Unlock()
	if key == e.day {
		return
	}
	e.day = key
	e.buys = map[risk.AccountType]int{}
	e.breakers = map[risk.AccountType]string{}
	e.approved = map[string]approval{}
	e.reservations = map[string]reservation{}
	e.cancelled = map[string]bool{}
	e.cancelPassed = map[risk.AccountType]int{}
	e.noticed = map[string]time.Time{}
	e.news = map[string]string{}
	e.exits = map[string]time.Time{}
}

// OnAccount 收到账户快照：替换内存账本，清掉已进入快照的预留，检查当日亏损熔断。
func (e *Engine) OnAccount(ctx context.Context, p AccountPayload) error {
	return e.installAccount(ctx, p, false)
}

// ConsumeAccount is shared by the actual event consumer and contract tests.
// It checks required JSON fields before zero-valued fields can be mistaken for
// a confirmed empty account.
func (e *Engine) ConsumeAccount(ctx context.Context, raw []byte) error {
	p, err := accountstate.Decode(raw)
	if err != nil {
		return err
	}
	return e.OnAccount(ctx, p)
}

func (e *Engine) installAccount(ctx context.Context, p AccountPayload, restore bool) error {
	if err := p.Validate(); err != nil {
		return err
	}
	now := e.now()
	if p.AsOf.After(now.Add(5 * time.Second)) {
		return fmt.Errorf("account snapshot: future time")
	}
	e.mu.RLock()
	maxAge := e.params.AccountMaxAge
	e.mu.RUnlock()
	if !restore && !p.Fresh(now, maxAge) {
		return fmt.Errorf("account snapshot: stale")
	}
	if risk.DailyLossHit(risk.Account{Equity: p.Equity, DayStartEquity: p.DayStartEquity}, e.riskParams()) {
		e.prefetch(ctx, p.Holdings) // 锁存熔断前先拿到今天的前收盘，分清亏损和除权
	}
	e.checkMu.Lock()
	defer e.checkMu.Unlock()
	acct := risk.Account{
		Type: p.AccountType, Equity: p.Equity, Available: p.Available, DayStartEquity: p.DayStartEquity,
		Holdings: make(map[string]risk.Holding, len(p.Holdings)), AsOf: p.AsOf,
	}
	for _, h := range p.Holdings {
		if s, ok := normSymbol(h.Symbol); ok {
			h.Symbol = s
			acct.Holdings[s] = h
		}
	}
	for _, o := range p.OpenOrders {
		if s, ok := normSymbol(o.Symbol); ok {
			o.Symbol = s
			acct.Open = append(acct.Open, o)
		}
	}
	e.rollDay(now)
	e.mu.Lock()
	if prev, ok := e.accountStates[p.AccountType]; ok && (prev.Generation >= p.Generation || prev.AsOf.After(p.AsOf) || prev.SnapshotID == p.SnapshotID) {
		e.mu.Unlock()
		return fmt.Errorf("account snapshot: duplicate or out of order")
	}
	for s, h := range acct.Holdings {
		if h.Sector == "" {
			h.Sector = e.ref[s].Industry
			acct.Holdings[s] = h
		}
	}
	for i, o := range acct.Open {
		if o.Sector == "" {
			acct.Open[i].Sector = e.ref[o.Symbol].Industry
		}
	}
	if drop := e.exRightsDrop(acct, now); drop > 0 && acct.DayStartEquity > drop {
		// 除权日前收盘下调，而账本股数和现金还没变，这部分市值差不是当日亏损。
		acct.DayStartEquity -= drop
	}
	e.accounts[p.AccountType] = acct
	e.accountStates[p.AccountType] = p
	// 清理该账本已清仓（Quantity == 0 或已不在持仓表）的标的旧高点水位线，避免再次买入后继承陈旧峰值误触发移动止盈。
	highPrefix := string(p.AccountType) + "|"
	for k := range e.highs {
		if !strings.HasPrefix(k, highPrefix) {
			continue
		}
		sym := strings.TrimPrefix(k, highPrefix)
		if h, ok := acct.Holdings[sym]; !ok || h.Quantity <= 0 {
			delete(e.highs, k)
		}
	}
	for k := range e.anchors {
		if sym, ok := strings.CutPrefix(k, highPrefix); ok && acct.Holdings[sym].Quantity <= 0 {
			delete(e.anchors, k)
		}
	}
	observed := make(map[string]bool, len(p.ObservedOrders))
	for _, id := range p.ObservedOrders {
		observed[id] = true
	}
	for id, r := range e.reservations {
		if r.account == p.AccountType && observed[id] {
			delete(e.reservations, id)
		}
	}
	latch := ""
	if e.breakers[p.AccountType] == "" && risk.DailyLossHit(acct, e.params) {
		latch = fmt.Sprintf("当日亏损 %.2f%%", (acct.Equity-acct.DayStartEquity)/acct.DayStartEquity*100)
		e.breakers[p.AccountType] = latch
	}
	e.mu.Unlock()
	if latch != "" {
		e.log.Warnf("breaker latched for %s: %s", p.AccountType, latch)
		if err := e.repo.SaveBreaker(ctx, p.AccountType, true, latch); err != nil {
			e.log.Errorf("save breaker: %v", err)
		}
	}
	return nil
}

// OnOrderAction 把撤单计入速度上限与当日撤单计数（R14 2025.07 撤单率分子）。申报在 Check 放行时已经计过。
func (e *Engine) OnOrderAction(p OrderActionPayload) {
	if !p.cancelled() {
		return
	}
	now := e.now()
	e.rollDay(now)
	e.mu.Lock()
	defer e.mu.Unlock()
	account := p.accountType()
	r := e.rates[account]
	if r == nil || p.ClientID != "" && e.cancelled[p.ClientID] {
		return
	}
	if p.ClientID != "" {
		e.cancelled[p.ClientID] = true
	}
	if e.cancelPassed[account] > 0 { // 这笔撤单在 CheckCancel 放行时已经计过
		e.cancelPassed[account]--
		return
	}
	r.RecordCancel(now)
}

// CheckCancel 执行独立撤单校验（R14 自设保守线：速度上限 + 撤单率 ≤40% + 最小挂单留存 ≥3s）。
// 放行时计入 RecordCancel；保护性止损与 KillSwitch 显式豁免最小留存与撤单率拦截。
func (e *Engine) CheckCancel(ctx context.Context, account risk.AccountType, placedAt time.Time, protectiveStop bool) (risk.Decision, time.Duration) {
	start := time.Now()
	e.checkMu.Lock()
	defer e.checkMu.Unlock()
	now := e.now()
	e.rollDay(now)

	if account != risk.SIM && account != risk.LIVE {
		return risk.Reject(risk.RuleInvalid, fmt.Sprintf("账户类型无效 %q", account)), time.Since(start)
	}
	if !e.ready.Load() {
		return risk.Reject(risk.RuleInvalid, "风控尚未从库里恢复状态"), time.Since(start)
	}
	if ctx.Err() != nil {
		return risk.Reject(risk.RuleInvalid, "风控超时"), time.Since(start)
	}

	e.mu.RLock()
	p := e.params
	killActive := e.kill.Active
	var counters risk.Counters
	if r := e.rates[account]; r != nil {
		counters.LastSecond, counters.Today, counters.OrdersToday, counters.CancelsToday = r.ComplianceCounts(now)
	}
	counters.BuysToday = e.buys[account]
	e.mu.RUnlock()

	d := risk.CheckCancel(risk.CancelInput{
		Now:            now,
		PlacedAt:       placedAt,
		ProtectiveStop: protectiveStop,
		KillSwitch:     killActive,
		Counters:       counters,
	}, p)
	if d.Approved {
		e.mu.Lock()
		if r := e.rates[account]; r != nil {
			r.RecordCancel(now)
			e.cancelPassed[account]++
		}
		e.mu.Unlock()
	}
	return d, time.Since(start)
}

// UpdateCorporateAction 写入或更新单只标的的公司行动快照（R03）。
func (e *Engine) UpdateCorporateAction(info risk.CorporateActionInfo) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.corpActions == nil {
		e.corpActions = risk.NewCorporateActionGuard(e.params.CorpAction)
	}
	e.corpActions.Update(info)
}

// ReplaceCorporateActions 原子替换全量公司行动快照并开启缺失标的 Fail-Closed 校验。
func (e *Engine) ReplaceCorporateActions(list []risk.CorporateActionInfo) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.corpActions == nil {
		e.corpActions = risk.NewCorporateActionGuard(e.params.CorpAction)
	}
	e.corpActions.ReplaceAll(list)
	e.corpActionActive = true
}

// SetCorporateActionEnforced 控制未命中公司行动表的标的是否默认 Fail-Closed 拦截买单。
func (e *Engine) SetCorporateActionEnforced(enforced bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.corpActionActive = enforced
}

// UpdateLow10D 写入单只标的近 10 个交易日最低价（用于面值退市校验，<=0 忽略以防 0 污染）。
func (e *Engine) UpdateLow10D(rawSym string, low10d float64) {
	if low10d <= 0 || math.IsNaN(low10d) || math.IsInf(low10d, 0) {
		return
	}
	sym, ok := normSymbol(rawSym)
	if !ok {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.low10d[sym] = low10d
}

// SetLow10D 原子替换全量近 10 个交易日最低价映射。
func (e *Engine) SetLow10D(lows map[string]float64) {
	next := make(map[string]float64, len(lows))
	for k, v := range lows {
		if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			continue
		}
		if sym, ok := normSymbol(k); ok {
			next[sym] = v
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.low10d = next
}

// OnCrisisMetricsIntraday 盘中实时输入 R17 四项危机流动性指标（只允许降仓升级，绝不在盘中放松）。
func (e *Engine) OnCrisisMetricsIntraday(m risk.CrisisMetrics) risk.CrisisState {
	now := e.now()
	e.mu.RLock()
	g := e.crisis
	e.mu.RUnlock()
	if g == nil {
		return risk.CrisisState{Tier: risk.CrisisNormal, EffectiveMaxPos: 1.0, UpdatedAt: now}
	}
	return g.EvaluateIntraday(m, now)
}

// OnCrisisDayClose 收盘后输入 R17 指标并推进严格右侧恢复状态机。
func (e *Engine) OnCrisisDayClose(tradingDay string, m risk.CrisisMetrics) risk.CrisisState {
	now := e.now()
	e.mu.RLock()
	g := e.crisis
	e.mu.RUnlock()
	if g == nil {
		return risk.CrisisState{Tier: risk.CrisisNormal, EffectiveMaxPos: 1.0, UpdatedAt: now}
	}
	return g.EvaluateDayClose(tradingDay, m, now)
}

// CrisisState 返回当前 R17 危机流动性守卫的只读状态快照。
func (e *Engine) CrisisState() risk.CrisisState {
	e.mu.RLock()
	g := e.crisis
	e.mu.RUnlock()
	if g == nil {
		return risk.CrisisState{Tier: risk.CrisisNormal, EffectiveMaxPos: 1.0}
	}
	return g.State()
}

// ResetCrisis 人工或合规流程重置 R17 危机状态到常态。
func (e *Engine) ResetCrisis() risk.CrisisState {
	now := e.now()
	e.mu.RLock()
	g := e.crisis
	e.mu.RUnlock()
	if g == nil {
		return risk.CrisisState{Tier: risk.CrisisNormal, EffectiveMaxPos: 1.0, UpdatedAt: now}
	}
	return g.Reset(now)
}

// UpdateSevereAnomaly 写入单只标的的严重异常波动余量快照（10日+100% / 30日+200%）。
func (e *Engine) UpdateSevereAnomaly(rawSym string, st risk.SevereAnomalyState) {
	sym, ok := normSymbol(rawSym)
	if !ok {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.severeAnomaly[sym] = st
}

// ReplaceSevereAnomaly 原子替换严重异常波动余量表。
func (e *Engine) ReplaceSevereAnomaly(m map[string]risk.SevereAnomalyState) {
	next := make(map[string]risk.SevereAnomalyState, len(m))
	for k, st := range m {
		if sym, ok := normSymbol(k); ok {
			next[sym] = st
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.severeAnomaly = next
}

// UpdateAssetReturns 写入单只标的的历史日收益率序列（按时间升序，供 R19 实时 VaR/CVaR 计算）。
func (e *Engine) UpdateAssetReturns(rawSym string, rets []float64) {
	sym, ok := normSymbol(rawSym)
	if !ok {
		return
	}
	cp := append([]float64(nil), rets...)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.assetReturns[sym] = cp
}

// ReplaceAssetReturns 原子替换历史日收益率矩阵。
func (e *Engine) ReplaceAssetReturns(m map[string][]float64) {
	next := make(map[string][]float64, len(m))
	for k, v := range m {
		if sym, ok := normSymbol(k); ok {
			next[sym] = append([]float64(nil), v...)
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.assetReturns = next
}

// UpdateAssetVolatility 写入单只标的的单日波动率覆盖（供缺少历史序列时的 R19 参数法兜底）。
func (e *Engine) UpdateAssetVolatility(rawSym string, dailyVol float64) {
	if dailyVol <= 0 || math.IsNaN(dailyVol) || math.IsInf(dailyVol, 0) {
		return
	}
	sym, ok := normSymbol(rawSym)
	if !ok {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.assetVol[sym] = dailyVol
}

// OnSignalClosed 消费 strategy.signal.updated 终态事件，驱动 R16 保护锁定（借法
// freqtrade protections：用自己的交易结果驱动 StoplossGuard/CooldownPeriod，这里以
// 信号闭合作为「一笔完结交易」的策略侧等价物）。
// 只收 status=closed 且 book 合法、代码可解析的事件；触发新锁时落库并告警（repo 事务内
// 一并写 risk_event + risk.alert outbox）。event_id 级去重由订阅侧（runner seen-set）保证。
func (e *Engine) OnSignalClosed(ctx context.Context, p SignalClosedPayload) {
	if p.Status != "closed" {
		return
	}
	if p.Book != "paper" && p.Book != "live" {
		return
	}
	sym, err := symbol.Parse(p.StockCode)
	if err != nil || sym.Tongdaxin() == "" {
		return
	}
	now := e.now()
	e.mu.Lock()
	lock, triggered := e.protections.onClosed(p.Book, sym.Tongdaxin(), p.SignalID, p.PnlPct, p.ClosedAt, e.params, now)
	e.mu.Unlock()
	// 旧事件（closed_at 早于锁定时长）回放时会算出「已过期」的锁：可见状态本就不会生效，
	// 不应为一把死锁落库、更不应发一条指向过去的告警。
	if !triggered || !lock.Until.After(now) {
		return
	}
	account := risk.SIM
	if p.Book == "live" {
		account = risk.LIVE
	}
	if err := e.repo.SaveProtection(ctx, account, sym.Tongdaxin(), lock.Reason, lock.Until); err != nil {
		e.log.Errorf("save protection lock: %v", err)
	}
}

// OnMarketState 收到 M02 的市场状态。市场类熔断变化时落库并告警。
func (e *Engine) OnMarketState(ctx context.Context, p StatePayload) {
	if p.Stale {
		return
	}
	e.mu.Lock()
	if !p.AsOf.IsZero() && p.AsOf.Before(e.market.Time) {
		e.mu.Unlock()
		return // 乱序到达的旧状态
	}
	e.market = risk.Market{
		Phase: strings.ToUpper(p.Phase), PositionScale: p.Position, RiskLevel: p.RiskLevel,
		IndexChange: p.IndexPct / 100, Index5mChange: p.Index5m / 100, BurstRate: p.BrokenRate, Time: p.AsOf,
	}
	why := risk.MarketBreaker(e.marketView(e.now()), e.params)
	changed := why != e.marketBrk
	e.marketBrk = why
	e.mu.Unlock()
	if !changed {
		return
	}
	reason := why
	if reason == "" {
		reason = "市场类熔断解除"
	}
	if err := e.repo.SaveBreaker(ctx, "", why != "", reason); err != nil {
		e.log.Errorf("save market breaker: %v", err)
	}
}

// OnIntelAlert 把情感低于阈值的告警标为突发利空，当日有效。
func (e *Engine) OnIntelAlert(p IntelAlertPayload) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if p.Sentiment > e.params.BadNewsSentiment {
		return
	}
	for _, s := range p.Stocks {
		if sym, ok := normSymbol(s); ok {
			e.news[sym] = p.Title
		}
	}
}

// OnSnapshot 在每轮快照后刷新持仓标的的行情并盯盘。兜底轮询时 meta 为零值。
func (e *Engine) OnSnapshot(ctx context.Context, meta SnapshotMetaPayload) {
	now := e.now()
	e.mu.Lock()
	if meta.Count > 0 && !meta.Stale && !meta.Partial && !meta.AsOf.After(now) && (meta.Coverage == nil || *meta.Coverage > 0 && *meta.Coverage <= 1) && meta.AsOf.After(e.lastQuoteAt) {
		e.lastQuoteAt = meta.AsOf
	}
	e.mu.Unlock()
	e.mu.RLock()
	set := map[string]struct{}{}
	for _, a := range e.accounts {
		if !e.watchable(a.Type, now) {
			continue
		}
		for sym, h := range a.Holdings {
			if h.Quantity > 0 {
				set[sym] = struct{}{}
			}
		}
	}
	e.mu.RUnlock()
	if len(set) == 0 {
		return
	}
	syms := make([]string, 0, len(set))
	for s := range set {
		syms = append(syms, s)
	}
	got, err := e.quotes.Quotes(ctx, syms)
	if err != nil {
		e.log.Warnf("read held quotes: %v", err)
		return
	}
	e.storeQuotes(got)
	e.watch(ctx, got)
}

func (e *Engine) watch(ctx context.Context, snaps map[string]Snapshot) {
	now := e.now()
	e.rollDay(now)
	var out []ExitPayload
	e.mu.Lock()
	sess := e.session(now)
	view := e.marketView(now)
	for _, a := range e.accounts {
		if !e.watchable(a.Type, now) {
			continue
		}
		for sym, h := range a.Holdings {
			s, ok := snaps[sym]
			if !ok || h.Quantity <= 0 {
				continue
			}
			if (market.Snapshot{Time: s.Time, AsOf: s.AsOf, Stale: s.Stale}).Expired(now, e.params.QuoteMaxDelay) {
				continue
			}
			key := string(a.Type) + "|" + sym
			today := e.todayRatio(sym, s.PreClose, now)
			high := e.raiseHigh(key, s.Last, today, e.dayKey(now))
			if f := e.holdingFactor(key, h, today); f < 1 {
				h = restate(h, f)
				e.notice("ex|"+key, fmt.Sprintf("%s %s 已除权但账本成本未调整，止损止盈按系数 %.4f 折算，请核对持仓股数与现金", a.Type, sym, f), 24*time.Hour)
			}
			q := e.toQuote(s, now)
			w := risk.WatchInput{
				Input:        risk.Input{Now: now, Session: sess, Account: a, Quote: &q, Market: view},
				Holding:      h,
				High:         high,
				NegativeNews: e.news[sym] != "",
			}
			ex, hit := risk.WatchPosition(w, e.params)
			if !hit || now.Sub(e.exits[key]) < exitCooldown {
				continue
			}
			e.exits[key] = now
			out = append(out, ExitPayload{ExitID: uuid.NewString(), Exit: ex, At: now})
		}
	}
	e.mu.Unlock()
	for _, ex := range out {
		e.log.Infof("exit %s %s %s x%d @%.2f: %s", ex.Account, ex.Symbol, ex.Trigger, ex.Volume, ex.Price, ex.Note)
		if err := e.pub.Publish(ctx, events.SubjectRiskExit, ex); err != nil {
			e.log.Errorf("publish exit %s: %v", ex.Symbol, err)
			e.mu.Lock()
			delete(e.exits, string(ex.Account)+"|"+ex.Symbol)
			e.mu.Unlock()
		}
	}
}

// watchable 判断账户快照够不够盯盘：数量要新鲜且已对账。日初权益未知只影响亏损熔断，不该停掉止损。
// 调用方持有锁。
func (e *Engine) watchable(t risk.AccountType, now time.Time) bool {
	s := e.accountStates[t]
	return s.Fresh(now, e.params.AccountMaxAge) && s.Reconciliation.Status == "matched"
}

func (e *Engine) riskParams() risk.Params {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.params
}

// prefetch 把持仓行情读进缓存，失败不影响后续。
func (e *Engine) prefetch(ctx context.Context, hs []risk.Holding) {
	syms := make([]string, 0, len(hs))
	for _, h := range hs {
		if s, ok := normSymbol(h.Symbol); ok {
			syms = append(syms, s)
		}
	}
	if len(syms) == 0 {
		return
	}
	got, err := e.quotes.Quotes(ctx, syms)
	if err != nil {
		e.log.Warnf("read held quotes: %v", err)
		return
	}
	e.storeQuotes(got)
}

// Tick 每秒调用：换日、过期预留、刷新个股信息、检查行情中断。
func (e *Engine) Tick(ctx context.Context) {
	now := e.now()
	e.rollDay(now)
	sess := e.session(now)
	e.mu.Lock()
	// An elapsed TTL is not proof an order was rejected. Keep unresolved
	// reservations and block new buys until a full ledger settles the order ID.
	e.settleReservations(now)
	refDue := now.Sub(e.refAt) > refRefresh
	blacklistDue := now.Sub(e.blacklistAt) > blacklistRefresh
	down := false
	var missingSymbol string
	var since time.Duration
	if !sess.Trading {
		e.heldQuoteAt = nil
		e.tradingSince = time.Time{}
	} else {
		if e.tradingSince.IsZero() {
			e.tradingSince = now
		}
		base := e.lastQuoteAt
		if e.tradingSince.After(base) {
			base = e.tradingSince
		}
		since = now.Sub(base)
		if symbol, age := e.heldSilence(now); age > since {
			since, missingSymbol = age, symbol
		}
		down = !e.kill.Active && since > time.Duration(e.params.MarketDownSec)*time.Second && e.hasPositions()
	}
	unsaved := e.killUnsaved
	anchorDue := now.Sub(e.anchorsAt) > time.Minute && e.missingAnchor()
	_, _, rejectAlert := risk.RejectAlert(e.checks, now, e.params, e.rejectAlert)
	e.mu.Unlock()
	if unsaved {
		e.retryKillSave(ctx)
	}
	if rejectAlert {
		e.fireRejectAlert(ctx, now)
	}
	if refDue {
		e.refreshRef(ctx)
		e.refreshAnchors(ctx)
	} else if anchorDue {
		e.refreshAnchors(ctx)
	}
	e.flushNotices(ctx)
	if blacklistDue {
		e.refreshBlacklist(ctx)
	}
	if down {
		reason := fmt.Sprintf("交易时段 %d 秒没有行情且有持仓", int(since.Seconds()))
		if missingSymbol != "" {
			reason = fmt.Sprintf("持仓 %s 已 %d 秒没有有效源行情", missingSymbol, int(since.Seconds()))
		}
		if _, err := e.TriggerKill(ctx, risk.KillFromMarket, reason, ""); err != nil {
			e.log.Errorf("trigger kill switch: %v", err)
		}
	}
}

func (e *Engine) fireRejectAlert(ctx context.Context, now time.Time) {
	e.mu.RLock()
	n, rate, _ := risk.RejectAlert(e.checks, now, e.params, time.Time{})
	window := int(e.params.RejectAlertWindow.Seconds())
	e.mu.RUnlock()
	msg := fmt.Sprintf("近 %d 秒校验 %d 笔，拒绝率 %.0f%%", window, n, rate*100)
	if err := e.repo.SaveAlert(ctx, msg); err != nil {
		e.log.Errorf("save reject alert: %v", err)
		return
	}
	e.log.Warnf("reject alert: %s", msg)
	e.mu.Lock()
	e.rejectAlert = now
	e.mu.Unlock()
}

// missingAnchor 判断有没有新持仓还没还原成本参照。调用方持有锁。
func (e *Engine) missingAnchor() bool {
	for t, a := range e.accounts {
		for sym, h := range a.Holdings {
			if _, ok := e.anchors[string(t)+"|"+sym]; !ok && h.Quantity > 0 {
				return true
			}
		}
	}
	return false
}

// heldSilence 持锁调用。指数、其他股票及无源时间的心跳均不能替代持仓行情。
// 新持仓从首次看到仓位开始计时，午休清空，避免把买入前和休市时段计入断流。
func (e *Engine) heldSilence(now time.Time) (string, time.Duration) {
	active := map[string]time.Time{}
	var oldest string
	var age time.Duration
	for _, account := range e.accounts {
		for symbol, h := range account.Holdings {
			if h.Quantity <= 0 {
				continue
			}
			ref := e.ref[symbol]
			if ref.Suspended && !ref.StatusAsOf.After(now) && e.dayKey(ref.StatusAsOf) == e.dayKey(now) {
				continue
			}
			at := e.heldQuoteAt[symbol]
			if at.IsZero() || at.Before(e.tradingSince) || at.After(now) {
				at = now
			}
			v := e.cache[symbol].snap
			if v.Symbol == symbol && v.Last > 0 && !v.Stale && !v.Time.IsZero() && !v.Time.After(now) && !v.AsOf.After(now) {
				t := (market.Snapshot{Time: v.Time, AsOf: v.AsOf}).FreshnessTime()
				if t.After(at) {
					at = t
				}
			}
			active[symbol] = at
			if lag := now.Sub(at); lag > age || lag == age && symbol < oldest {
				age, oldest = lag, symbol
			}
		}
	}
	e.heldQuoteAt = active
	return oldest, age
}

// hasPositions 调用方持有锁。
func (e *Engine) hasPositions() bool {
	for _, a := range e.accounts {
		for _, h := range a.Holdings {
			if h.Quantity > 0 {
				return true
			}
		}
	}
	return false
}

func (e *Engine) refreshRef(ctx context.Context) {
	day, err := e.cal.LastClosedDay(e.now())
	if err != nil {
		e.log.Warnf("ref data: %v", err)
		day = e.now()
	}
	ref, err := e.repo.RefData(ctx, day)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.refAt = e.now()
	if err != nil {
		e.log.Warnf("load ref data: %v", err)
		return
	}
	e.ref = ref
}

// refreshBlacklist 按 30s 节拍把 stock_blacklist 读进内存。读取失败只显式告警，
// 保留上一次成功的内存集与参数集继续生效，绝不静默降级成空集（数据纪律）。
func (e *Engine) refreshBlacklist(ctx context.Context) {
	set, err := e.repo.Blacklist(ctx, e.now())
	e.mu.Lock()
	defer e.mu.Unlock()
	e.blacklistAt = e.now()
	if err != nil {
		e.log.Warnf("load stock_blacklist failed, keep last known set (%d entries) and param blacklist: %v", len(e.blacklist), err)
		return
	}
	e.blacklist = set
}

// TriggerKill 触发 Kill Switch：先在内存里停止放行，再落库发事件。
func (e *Engine) TriggerKill(ctx context.Context, source, reason, operator string) (State, error) {
	if strings.TrimSpace(source) == "" {
		return State{}, invalid("source is required")
	}
	if source == risk.KillFromClient && strings.TrimSpace(operator) == "" {
		return State{}, invalid("operator is required")
	}
	e.killMu.Lock()
	defer e.killMu.Unlock()
	e.mu.Lock()
	next, changed := e.kill.Trigger(source, reason, operator, e.now())
	if changed {
		e.preKill = e.mode
		e.kill, e.mode = next, risk.L0
	}
	pending := changed || e.killUnsaved
	e.mu.Unlock()
	if changed {
		e.log.Warnf("KILL SWITCH from %s: %s", source, reason)
	}
	if pending {
		if err := e.saveKill(ctx, next); err != nil {
			return e.State(), err
		}
	}
	return e.State(), nil
}

// saveKill 落库触发状态；失败时记下，由 Tick 和下一次触发重试。调用方持有 killMu。
func (e *Engine) saveKill(ctx context.Context, k risk.KillState) error {
	err := e.repo.SaveKill(ctx, k, risk.L0)
	e.mu.Lock()
	e.killUnsaved = err != nil
	e.mu.Unlock()
	if err != nil {
		return fmt.Errorf("kill switch is active in memory but not saved: %w", err)
	}
	return nil
}

func (e *Engine) retryKillSave(ctx context.Context) {
	e.killMu.Lock()
	defer e.killMu.Unlock()
	e.mu.RLock()
	k, pending := e.kill, e.killUnsaved && e.kill.Active
	e.mu.RUnlock()
	if !pending {
		return
	}
	if err := e.saveKill(ctx, k); err != nil {
		e.log.Errorf("%v", err)
	}
}

// ResetKill 人工恢复 Kill Switch。先落库成功再改内存；模式保持 L0。
func (e *Engine) ResetKill(ctx context.Context, operator, confirm, reason string) (State, error) {
	e.killMu.Lock()
	defer e.killMu.Unlock()
	e.mu.RLock()
	next, err := e.kill.Reset(operator, confirm, reason, e.now())
	e.mu.RUnlock()
	if err != nil {
		return State{}, invalid("%v", err)
	}
	if err := e.repo.SaveKill(ctx, next, risk.L0); err != nil {
		return State{}, err
	}
	e.mu.Lock()
	e.kill, e.mode, e.killUnsaved = next, risk.L0, false
	e.mu.Unlock()
	e.log.Warnf("kill switch reset by %s", operator)
	return e.State(), nil
}

// SetMode 切换模式。必须有操作人；Kill Switch 触发时只能 L0；L2 以上要求实盘准入。
func (e *Engine) SetMode(ctx context.Context, raw, operator, reason string) (State, error) {
	m, err := risk.ParseMode(raw)
	if err != nil {
		return State{}, invalid("%v", err)
	}
	if strings.TrimSpace(operator) == "" {
		return State{}, invalid("operator is required")
	}
	e.mu.RLock()
	err = risk.ModeAllowed(m, e.kill, e.params)
	e.mu.RUnlock()
	if err != nil {
		return State{}, invalid("%v", err)
	}
	if err := e.repo.SaveMode(ctx, m, operator, reason); err != nil {
		return State{}, err
	}
	e.mu.Lock()
	e.mode = m
	e.mu.Unlock()
	return e.State(), nil
}

// UpdateParam 校验后落库再生效。关掉实盘准入时，L2 以上自动降到 L1。
func (e *Engine) UpdateParam(ctx context.Context, key, value, operator string) (State, error) {
	if strings.TrimSpace(operator) == "" {
		return State{}, invalid("operator is required")
	}
	key = strings.TrimPrefix(strings.TrimSpace(key), risk.KeyPrefix)
	e.mu.RLock()
	next := e.params.Clone()
	e.mu.RUnlock()
	if key == "blacklist" {
		if bad := risk.InvalidBlacklist(value); len(bad) > 0 {
			return State{}, invalid("黑名单里有认不出的代码：%s", strings.Join(bad, "、"))
		}
	}
	old, _ := next.Get(key)
	if err := next.Set(key, value); err != nil {
		return State{}, invalid("%v", err)
	}
	canonical, _ := next.Get(key)
	if err := e.repo.SaveParam(ctx, risk.KeyPrefix+key, canonical, old, operator); err != nil {
		return State{}, err
	}
	if _, ok := e.repo.(configRepository); ok {
		if err := e.ReloadConfig(ctx); err != nil {
			return State{}, err
		}
		return e.State(), nil
	}
	e.mu.Lock()
	cur := e.params.Clone()
	_ = cur.Set(key, canonical)
	e.params = cur
	downgrade := e.mode >= risk.L2 && !cur.LiveAdmitted
	if downgrade {
		e.mode = risk.L1
	}
	e.mu.Unlock()
	if downgrade {
		if err := e.repo.SaveMode(ctx, risk.L1, operator, "实盘准入关闭，自动降到 L1"); err != nil {
			e.log.Errorf("save mode: %v", err)
		}
	}
	return e.State(), nil
}

// State 是对外展示的状态。
type State struct {
	Ready          bool
	Mode           risk.Mode
	Kill           risk.KillState
	Breakers       map[string]string
	MarketBreaker  string
	BuysToday      int
	Params         map[string]string
	AccountAsOf    map[string]time.Time
	LastQuoteAt    time.Time
	ConfigRevision int
	ConfigReady    bool
}

func (e *Engine) State() State {
	e.mu.RLock()
	defer e.mu.RUnlock()
	s := State{
		Ready: e.ready.Load(),
		Mode:  e.mode, Kill: e.kill, MarketBreaker: e.marketBrk, Params: e.params.Values(),
		Breakers: map[string]string{}, AccountAsOf: map[string]time.Time{}, LastQuoteAt: e.lastQuoteAt,
		ConfigRevision: e.configRevision,
		ConfigReady:    e.ready.Load(),
	}
	for k, v := range e.breakers {
		s.Breakers[string(k)] = v
	}
	for k, a := range e.accounts {
		s.AccountAsOf[string(k)] = a.AsOf
	}
	for _, n := range e.buys {
		s.BuysToday += n
	}
	return s
}

// Report 返回某个上海日期的日度风险报告。
func (e *Engine) Report(ctx context.Context, date string) (string, *Report, error) {
	day := e.now().In(tradecal.Shanghai())
	if date != "" {
		d, err := time.ParseInLocation("2006-01-02", date, tradecal.Shanghai())
		if err != nil {
			return "", nil, invalid("date must be YYYY-MM-DD")
		}
		day = d
	}
	from := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, tradecal.Shanghai())
	r, err := e.repo.Report(ctx, from, from.AddDate(0, 0, 1))
	return from.Format("2006-01-02"), r, err
}
