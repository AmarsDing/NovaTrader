package biz

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"server/pkg/ashare"
	"server/pkg/events"
	"server/pkg/market"
	"server/pkg/metrics"
	"server/pkg/params"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

var (
	mRounds  = metrics.Counter("novatrader_market_rounds", "snapshot rounds processed")
	mExpired = metrics.Counter("novatrader_market_expired_snapshots", "snapshots skipped because as_of is too old")
	mBars    = metrics.Counter("novatrader_market_bars_saved", "1m bars written")
	mErrors  = metrics.Counter("novatrader_market_errors", "refresh or job errors")
)

// heatTTL 是实时板块热度的缓存时长。
const heatTTL = 10 * time.Second

// Usecase 持有当天的引擎，并负责所有读写和事件。
type Usecase struct {
	repo  Repo
	snaps SnapshotSource
	pub   Publisher
	cfg   Config
	cal   *tradecal.Calendar
	log   *log.Helper
	watch *Watchlist

	refreshMu sync.Mutex

	mu        sync.RWMutex
	engine    *market.Engine
	adj       map[string]float64
	members   map[string][]string
	names     map[string]string
	impulse   map[string]float64
	impulseOn time.Time
	weights   market.SectorWeights
	heat      []market.SectorHeat
	prevHeat  []market.SectorHeat
	prev2Heat []market.SectorHeat
	heatAt    time.Time

	tempMu sync.Mutex
	temp   []market.TemperaturePoint
	tempAt time.Time
}

func NewUsecase(repo Repo, snaps SnapshotSource, pub Publisher, cfg Config, logger log.Logger) *Usecase {
	return &Usecase{
		repo: repo, snaps: snaps, pub: pub, cfg: cfg,
		cal:     tradecal.Default,
		log:     log.NewHelper(logger),
		watch:   NewWatchlist(),
		adj:     map[string]float64{},
		impulse: map[string]float64{},
		weights: market.DefaultSectorWeights(),
	}
}

// Engine 返回当前引擎，未预热时为 nil。
func (u *Usecase) Engine() *market.Engine {
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.engine
}

// Watch 返回候选池。
func (u *Usecase) Watch() *Watchlist { return u.watch }

// EnsureDefaults 补上席位标签和外围映射的默认行。
func (u *Usecase) EnsureDefaults(ctx context.Context) error {
	return u.repo.EnsureDefaults(ctx)
}

// streaksBeforeSuspension 返回 prev 停牌的股票在停牌前最后一个成交日的连板数。连板按个股自己的成交日接续：
// 3 连板后停牌两天，复牌再封板是 4 连板，不是首板。
// prev 的日线没采全时（不足半数股票有当日行）分不清停牌和漏采，不接续。
func (u *Usecase) streaksBeforeSuspension(ctx context.Context, hist map[string][]market.DayBar, prev time.Time) (map[string]int, error) {
	prev = market.DateOf(prev)
	lastDay := make(map[string]time.Time, len(hist))
	traded := 0
	for sym, bars := range hist {
		for i := len(bars) - 1; i >= 0; i-- {
			if bars[i].Volume > 0 { // 有的源给停牌日补 0 量的行
				lastDay[sym] = market.DateOf(bars[i].Time)
				break
			}
		}
		if lastDay[sym].Equal(prev) {
			traded++
		}
	}
	if traded*2 < len(lastDay) {
		return nil, nil
	}
	byDay := map[time.Time][]string{}
	for sym, d := range lastDay {
		if d.Before(prev) {
			byDay[d] = append(byDay[d], sym)
		}
	}
	out := map[string]int{}
	for d, syms := range byDay {
		sealed, err := u.repo.SealedOn(ctx, d)
		if err != nil {
			return nil, err
		}
		for _, sym := range syms {
			if n := sealed[sym]; n > 0 {
				out[sym] = n
			}
		}
	}
	return out, nil
}

// Warmup 为 now 所在交易日建引擎：载入日线、昨日连板、昨日情绪阶段、板块成分和阈值配置。非交易日不动现有引擎。
func (u *Usecase) Warmup(ctx context.Context, now time.Time) error {
	day := market.DateOf(now)
	open, err := u.cal.Open(day)
	if err != nil || !open {
		return err
	}
	prev, err := u.cal.PrevOpen(day)
	if err != nil {
		return err
	}
	stocks, err := u.repo.LoadStocks(ctx)
	if err != nil {
		return fmt.Errorf("warmup: stocks: %w", err)
	}
	hist, err := u.repo.DailyHistory(ctx, day, u.cfg.WarmupDays)
	if err != nil {
		return fmt.Errorf("warmup: history: %w", err)
	}
	sealed, err := u.repo.SealedOn(ctx, prev)
	if err != nil {
		return fmt.Errorf("warmup: prev boards: %w", err)
	}
	carried, err := u.streaksBeforeSuspension(ctx, hist, prev)
	if err != nil {
		return fmt.Errorf("warmup: streaks before suspension: %w", err)
	}
	phase, err := u.repo.ClosePhase(ctx, prev)
	if err != nil {
		return fmt.Errorf("warmup: prev phase: %w", err)
	}
	rules, weights, revision, err := u.loadParams(ctx)
	if err != nil {
		return err
	}
	members, names, err := u.repo.SectorMembers(ctx, day)
	if err != nil {
		return fmt.Errorf("warmup: sectors: %w", err)
	}
	eng := market.NewEngine(day, market.EngineConfig{
		StaleAfter: u.cfg.StaleAfter, BarGrace: u.cfg.BarGrace,
		Rules: rules, PrevPhase: phase, Calendar: u.cal,
	})
	adj := make(map[string]float64, len(stocks))
	for _, info := range stocks {
		bars := hist[info.Symbol]
		if n := len(bars); n > 0 {
			last := bars[n-1]
			info.Adj = last.Adj
			info.PrevAmount = last.Amount
			var sum float64
			k := 0
			for i := n - 1; i >= 0 && k < 5; i-- {
				sum += float64(bars[i].Volume)
				k++
			}
			info.MA5Volume = sum / float64(k)
		}
		info.PrevConsecutive = sealed[info.Symbol]
		if n := carried[info.Symbol]; n > 0 && info.PrevConsecutive == 0 {
			info.PrevConsecutive, info.StreakCarried = n, true
		}
		eng.Load(info, bars)
		adj[info.Symbol] = info.Adj
		if adj[info.Symbol] <= 0 {
			adj[info.Symbol] = 1
		}
	}
	// 午间重启后，用完整早盘恢复午后第一根的累计量额基线。
	if elapsed := now.Sub(day); elapsed >= 11*time.Hour+30*time.Minute && elapsed < 13*time.Hour+time.Minute {
		if repo, ok := u.repo.(interface {
			MorningBars(context.Context, time.Time) ([]market.Bar, error)
		}); ok {
			if morning, err := repo.MorningBars(ctx, day); err != nil {
				u.log.Warnf("warmup: morning bars: %v", err)
			} else {
				restored := 0
				for _, b := range morning {
					if eng.RestoreMorning(b) {
						restored++
					}
				}
				u.log.Infof("warmup: restored morning totals for %d stocks", restored)
			}
		}
	}
	// 开盘后才建引擎说明是盘中重启：把当日已记录的封板时刻、开板次数接回来。
	// 只认本服务自己写的、as_of 不晚于现在的行。读失败不挡预热。
	if now.Sub(day) > 9*time.Hour+30*time.Minute {
		if boards, err := u.repo.Boards(ctx, day, "", ""); err != nil {
			u.log.Warnf("warmup: today boards: %v", err)
		} else {
			keep := boards[:0:0]
			for _, b := range boards {
				if !b.AsOf.After(now) && !b.AsOf.IsZero() {
					keep = append(keep, b)
				}
			}
			eng.RestoreBoards(keep)
		}
	}
	u.mu.Lock()
	u.engine, u.adj, u.members, u.names, u.weights = eng, adj, members, names, weights
	u.heat, u.prevHeat, u.prev2Heat, u.heatAt = nil, nil, nil, time.Time{}
	if !sameDate(u.impulseOn, day) {
		u.impulse = map[string]float64{}
	}
	u.mu.Unlock()
	if revision != nil {
		if repo, ok := u.repo.(marketConfigRepository); ok {
			if err := repo.RecordConfig(ctx, *revision, "applied"); err != nil {
				u.log.Warn("configuration load receipt unavailable")
			}
		}
	}
	u.log.Infof("warmup %s: %d stocks, %d sectors, prev phase %q", day.Format("2006-01-02"), len(stocks), len(members), phase)
	return nil
}

func sortHeat(rows []market.SectorHeat) {
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Heat != rows[j].Heat {
			return rows[i].Heat > rows[j].Heat
		}
		return rows[i].SectorCode < rows[j].SectorCode
	})
	for i := range rows {
		rows[i].Rank = i + 1
	}
}

type marketConfigRepository interface {
	ConfigSnapshot(context.Context) (params.Snapshot, error)
	RecordConfig(context.Context, int, string) error
}

func (u *Usecase) loadParams(ctx context.Context) (market.Rules, market.SectorWeights, *int, error) {
	if repo, ok := u.repo.(marketConfigRepository); ok {
		s, err := repo.ConfigSnapshot(ctx)
		if err != nil {
			return market.Rules{}, market.SectorWeights{}, nil, fmt.Errorf("market configuration unavailable")
		}
		patch := map[string]string{}
		for _, key := range []string{market.RulesKey, market.SectorWeightsKey} {
			if v, ok := s.Values[key]; ok {
				patch[key] = v
			}
		}
		if len(patch) > 0 {
			if _, err = params.ValidatePatch(s.Values, patch); err != nil {
				_ = repo.RecordConfig(ctx, s.Revision, "failed")
				return market.Rules{}, market.SectorWeights{}, nil, err
			}
		}
		rules, _ := market.ParseRules(s.Values[market.RulesKey])
		weights, _ := market.ParseSectorWeights(s.Values[market.SectorWeightsKey])
		return rules, weights, &s.Revision, nil
	}
	raw, err := u.repo.Config(ctx, market.RulesKey)
	if err != nil {
		u.log.Warnf("read %s: %v, using defaults", market.RulesKey, err)
	}
	rules, err := market.ParseRules(raw)
	if err != nil {
		u.log.Warnf("%v, using defaults", err)
	}
	raw, err = u.repo.Config(ctx, market.SectorWeightsKey)
	if err != nil {
		u.log.Warnf("read %s: %v, using defaults", market.SectorWeightsKey, err)
	}
	weights, err := market.ParseSectorWeights(raw)
	if err != nil {
		u.log.Warnf("%v, using defaults", err)
	}
	return rules, weights, nil, nil
}

func sameDate(a, b time.Time) bool {
	return !a.IsZero() && !b.IsZero() && market.DateOf(a).Equal(market.DateOf(b))
}

// ensureEngine 在交易日里保证引擎属于今天。
func (u *Usecase) ensureEngine(ctx context.Context, now time.Time) (*market.Engine, error) {
	eng := u.Engine()
	if eng != nil && sameDate(eng.Day(), now) {
		return eng, nil
	}
	if err := u.Warmup(ctx, now); err != nil {
		return nil, err
	}
	eng = u.Engine()
	if eng == nil || !sameDate(eng.Day(), now) {
		return nil, nil
	}
	return eng, nil
}

// Refresh 读一轮快照并处理：聚合、涨停、指标预览；封口分钟线落库；发事件。
func (u *Usecase) Refresh(ctx context.Context, now time.Time) error {
	u.refreshMu.Lock()
	defer u.refreshMu.Unlock()
	eng, err := u.ensureEngine(ctx, now)
	if err != nil || eng == nil {
		return err
	}
	snaps, err := u.snaps.All(ctx)
	if err != nil {
		mErrors.Inc()
		return fmt.Errorf("refresh: snapshots: %w", err)
	}
	up := eng.Process(snaps, now)
	u.recordLiveMicroSnapshots(eng, snaps, up, now)
	mRounds.Inc()
	for i := 0; i < up.Expired; i++ {
		mExpired.Inc()
	}
	flushed := eng.FlushUpdate(now)
	bars := append(up.Bars, flushed.Bars...)
	if skipped := append(up.RejectedMinutes, flushed.RejectedMinutes...); len(skipped) > 0 {
		issues := make([]QualityIssue, 0, len(skipped))
		for _, r := range skipped {
			b := r.Bar
			issues = append(issues, QualityIssue{
				Domain: "market", Check: "minute_turnover", Symbol: b.Symbol, TradeDate: eng.Day(),
				Severity: "warn", Source: "market.aggregation",
				Message: fmt.Sprintf("%s 分钟成交量额与日内价格区间不符，已隔离待核", b.Time.Format("15:04")),
				Detail:  map[string]any{"slot": b.Time, "volume": b.Volume, "amount": b.Amount, "day_low": r.DayLow, "day_high": r.DayHigh},
			})
		}
		if err := u.repo.SaveIssues(ctx, issues); err != nil {
			mErrors.Inc()
			u.log.Errorf("save %d minute turnover issues (first %s %s): %v", len(issues), issues[0].Symbol, issues[0].Message, err)
		}
	}
	if len(bars) > 0 {
		if err := u.repo.SaveMinuteBars(ctx, bars, u.adjFor(eng, bars)); err != nil {
			mErrors.Inc()
			u.log.Errorf("save 1m bars: %v", err)
		} else {
			for range bars {
				mBars.Inc()
			}
		}
	}
	if len(up.Limits) > 0 {
		if err := u.saveChangedBoards(ctx, eng, up.Limits); err != nil {
			mErrors.Inc()
			u.log.Errorf("save limit boards: %v", err)
		}
	}
	if len(up.Alerts) > 0 {
		if err := u.repo.SaveIntradayAlerts(ctx, eng.Day(), up.Alerts); err != nil {
			mErrors.Inc()
			u.log.Errorf("save intraday alerts: %v", err)
		}
	}
	u.publish(ctx, eng, up, bars, snaps, now)
	return nil
}

// adjFor 取这批分钟线的今日复权因子。以引擎为准：除权日引擎会按交易所昨收把因子推到当天。
func (u *Usecase) adjFor(eng *market.Engine, bars []market.Bar) map[string]float64 {
	u.mu.RLock()
	base := u.adj
	u.mu.RUnlock()
	out := make(map[string]float64, len(bars))
	for _, b := range bars {
		if _, ok := out[b.Symbol]; ok {
			continue
		}
		out[b.Symbol] = base[b.Symbol]
		if info, ok := eng.StockInfoOf(b.Symbol); ok && info.Adj > 0 {
			out[b.Symbol] = info.Adj
		}
	}
	return out
}

// recordLiveMicroSnapshots 在每轮 Refresh 时自动为微结构环形缓存写入实时帧：
// 1) 09:15-09:29 集合竞价全市场 A 股快照全量入队，确保 09:25/09:26 看板无需外部轮询即可计算撤单诱多与斜率；
// 2) 连续竞价阶段对观察池（watch）及本轮触发涨跌停/异动的活跃标的入队，确保 SymbolMicrostructure 首查即有多帧 L2 历史。
func (u *Usecase) recordLiveMicroSnapshots(eng *market.Engine, snaps []market.Snapshot, up market.Update, now time.Time) {
	if len(snaps) == 0 {
		return
	}
	watch := u.watch.Symbols(now)
	active := make(map[string]struct{}, len(watch)+len(up.Limits)+len(up.Alerts))
	for _, sym := range watch {
		active[sym] = struct{}{}
	}
	for _, ev := range up.Limits {
		active[ev.Symbol] = struct{}{}
	}
	for _, a := range up.Alerts {
		active[a.Symbol] = struct{}{}
	}
	day := eng.Day()
	for i := range snaps {
		s := snaps[i]
		if !ashare.IsAStock(s.Symbol) || !sameDate(s.Time, day) || s.Expired(now, u.cfg.StaleAfter) {
			continue
		}
		sh := s.Time.In(tradecal.Shanghai())
		sec := sh.Hour()*3600 + sh.Minute()*60 + sh.Second()
		isAuction := sec >= 9*3600+15*60 && sec <= 9*3600+29*60+59
		if isAuction {
			u.RecordMicroSnapshot(s)
			continue
		}
		if _, ok := active[s.Symbol]; ok {
			u.RecordMicroSnapshot(s)
		}
	}
}

func (u *Usecase) saveChangedBoards(ctx context.Context, eng *market.Engine, evs []market.LimitEvent) error {
	changed := map[string]struct{}{}
	for _, ev := range evs {
		changed[ev.Symbol] = struct{}{}
	}
	var boards []market.LimitBoard
	for _, b := range eng.Boards() {
		if _, ok := changed[b.Symbol]; ok {
			boards = append(boards, b)
		}
	}
	return u.repo.SaveBoards(ctx, boards)
}

// SubjectMarketDepth 是定向推给活跃订阅池（含 ui_lease）的精简五档盘口帧主题（普通 NATS，不落盘）。
const SubjectMarketDepth = "market.depth"

// DepthFrame 是定向推送给 ui_lease / trade 观察标的的精简五档盘口快照。
type DepthFrame struct {
	Symbol   string       `json:"symbol"`
	Last     float64      `json:"last"`
	PreClose float64      `json:"pre_close"`
	Volume   int64        `json:"volume"`
	Amount   float64      `json:"amount"`
	Bid      [][2]float64 `json:"bid"`
	Ask      [][2]float64 `json:"ask"`
	AsOf     time.Time    `json:"as_of"`
	Stale    bool         `json:"stale"`
}

func (u *Usecase) publish(ctx context.Context, eng *market.Engine, up market.Update, bars []market.Bar, snaps []market.Snapshot, now time.Time) {
	send := func(subject string, payload any) {
		if err := u.pub.Publish(ctx, subject, payload); err != nil {
			u.log.Warnf("publish %s: %v", subject, err)
		}
	}
	for _, a := range up.Alerts {
		send(events.SubjectMarketAlert, a)
	}
	if len(up.Limits) > 0 {
		send(events.SubjectMarketLimit, map[string]any{"events": up.Limits})
	}
	watch := u.watch.Symbols(now)
	if len(watch) > 0 {
		in := make(map[string]struct{}, len(watch))
		for _, s := range watch {
			in[s] = struct{}{}
		}
		var wb []market.Bar
		for _, b := range bars {
			if _, ok := in[b.Symbol]; ok {
				wb = append(wb, eng.WithExecutionLimits(b))
			}
		}
		if len(wb) > 0 {
			// 载荷带帧级 freq（W3 bar 双端比对）：引擎固定产 1m 收盘 bar（持久化同口径见 repo SaveBars SetFreq("1m")），
			// 网关 coalesce/订阅收窄与前端行级过滤都吃这口，空 freq 会把分钟帧漏进日线视图。
			send(events.SubjectMarketBar, map[string]any{"bars": wb, "freq": "1m"})
		}
		// 定向为观察池（trade + ui_lease）推送精简五档盘口快照，支撑活跃非持仓股实时看盘。
		var depths []DepthFrame
		for _, sp := range snaps {
			if _, ok := in[sp.Symbol]; !ok || sp.Last <= 0 {
				continue
			}
			asOf := sp.FreshnessTime()
			if asOf.IsZero() {
				asOf = now
			}
			depths = append(depths, DepthFrame{
				Symbol:   sp.Symbol,
				Last:     sp.Last,
				PreClose: sp.PreClose,
				Volume:   sp.Volume,
				Amount:   sp.Amount,
				Bid:      levels5(sp.Bid),
				Ask:      levels5(sp.Ask),
				AsOf:     asOf,
				Stale:    sp.Stale,
			})
		}
		if len(depths) > 0 {
			send(SubjectMarketDepth, map[string]any{"as_of": now, "depths": depths})
		}
		var changed []string
		for _, s := range up.Changed {
			if _, ok := in[s]; ok {
				changed = append(changed, s)
			}
		}
		if len(changed) > 0 {
			send(events.SubjectMarketFactor, map[string]any{"as_of": now, "rows": eng.Cross(changed)})
		}
	}
	send(events.SubjectMarketState, eng.State(now))
}

// SectorHeatLive 返回实时板块热度，10 秒内复用。
func (u *Usecase) SectorHeatLive(now time.Time) []market.SectorHeat {
	eng := u.Engine()
	if eng == nil {
		return nil
	}
	u.mu.RLock()
	if u.heat != nil && now.Sub(u.heatAt) < heatTTL {
		h := u.heat
		u.mu.RUnlock()
		return h
	}
	members, impulse, weights := u.members, u.impulse, u.weights
	u.mu.RUnlock()
	h := market.RankSectors(members, eng.MemberDays(), impulse, weights)
	u.mu.Lock()
	if len(u.heat) > 0 {
		u.prev2Heat = u.prevHeat
		u.prevHeat = u.heat
	}
	h = market.ApplySectorRotationDelta(h, u.prevHeat, u.prev2Heat)
	u.heat, u.heatAt = h, now
	u.mu.Unlock()
	return h
}

// SectorName 返回板块名称。
func (u *Usecase) SectorName(code string) string {
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.names[code]
}

// Checkpoint 把盘中截面落库：因子、涨跌停、情绪、板块热度。as_of 为检查点时刻。
func (u *Usecase) Checkpoint(ctx context.Context, asOf time.Time) error {
	eng, err := u.ensureEngine(ctx, asOf)
	if err != nil || eng == nil {
		return err
	}
	// as_of 是回测判断「当时能不能看到」的唯一依据，不得早于截面里最晚的一条行情。
	if t := eng.DataTime(); t.After(asOf) {
		asOf = t
	}
	return u.persistCross(ctx, eng, KindIntraday, asOf, eng.Cross(nil))
}

func (u *Usecase) persistCross(ctx context.Context, eng *market.Engine, kind string, asOf time.Time, rows []market.FactorRow) error {
	for i := range rows {
		rows[i].AsOf = asOf
	}
	// 板块热度先算一次：既落 sector_heat，也同源挂到因子截面（M13-T12），
	// 两边数值必然一致，不再二次读表。
	u.mu.Lock()
	u.heat = nil
	u.mu.Unlock()
	heat := u.SectorHeatLive(asOf)
	u.attachExternal(ctx, eng.Day(), asOf, heat, rows)
	if err := u.repo.SaveFactors(ctx, eng.Day(), kind, rows); err != nil {
		return fmt.Errorf("%s factors: %w", kind, err)
	}
	boards := eng.Boards()
	for i := range boards {
		boards[i].AsOf = asOf
	}
	if err := u.repo.SaveBoards(ctx, boards); err != nil {
		return fmt.Errorf("%s boards: %w", kind, err)
	}
	if err := u.repo.SaveSentiment(ctx, eng.Sentiment(asOf)); err != nil {
		return fmt.Errorf("%s sentiment: %w", kind, err)
	}
	if err := u.repo.SaveSectorHeat(ctx, eng.Day(), asOf, heat); err != nil {
		return fmt.Errorf("%s sector heat: %w", kind, err)
	}
	if _, err := u.ComputeAndSaveRegime(ctx, asOf); err != nil {
		u.log.Warnf("%s regime snapshot: %v", kind, err)
	}
	return nil
}

// Auction 在 09:25 撮合后落竞价因子，as_of = 09:25，并同步持久化集合竞价微结构因子
// （withdraw_trap_ratio / ask_withdraw_ratio / ramp_slope / gap_surprise / weak_to_strong_score），
// 避免历史 CallAuctionBoard 查询永久退化。
func (u *Usecase) Auction(ctx context.Context, now time.Time) error {
	eng, err := u.ensureEngine(ctx, now)
	if err != nil || eng == nil {
		return err
	}
	if err := u.Refresh(ctx, now); err != nil {
		u.log.Warnf("auction refresh: %v", err)
	}
	rows := eng.AuctionCross()
	u.enrichAuctionMicroFactors(ctx, eng, rows)
	asOf := eng.Day().Add(9*time.Hour + 25*time.Minute)
	for i := range rows {
		rows[i].AsOf = asOf
	}
	return u.repo.SaveFactors(ctx, eng.Day(), KindAuction, rows)
}

func (u *Usecase) enrichAuctionMicroFactors(ctx context.Context, eng *market.Engine, rows []market.FactorRow) {
	if len(rows) == 0 {
		return
	}
	day := eng.Day()
	cached := u.auctionSnapshotsOn(day)
	prevPhase := eng.PrevPhase()
	var prevBoards map[string]market.LimitBoard
	var prevBars map[string]market.DayBar
	if u.cal != nil {
		if prevDay, err := u.cal.PrevOpen(day); err == nil {
			if bs, berr := u.repo.Boards(ctx, prevDay, market.DirUp, ""); berr == nil {
				prevBoards = make(map[string]market.LimitBoard, len(bs))
				for _, b := range bs {
					prevBoards[b.Symbol] = b
				}
			}
			if db, derr := u.repo.DailyBarsOn(ctx, prevDay); derr == nil {
				prevBars = db
			}
		}
	}
	for i := range rows {
		sym := rows[i].Symbol
		info, _ := eng.StockInfoOf(sym)
		prevBoard, hasPrevBoard := prevBoards[sym]
		prevBar, hasPrevBar := prevBars[sym]
		prevCon := info.PrevConsecutive
		if info.StreakCarried {
			prevCon = 0 // 竞价预期看的是昨日封板，停牌前的不算
		}
		if prevCon == 0 && hasPrevBoard && prevBoard.Status == market.StatusSealed {
			prevCon = prevBoard.Consecutive
		}
		sealType := inferPrevSealType(prevBoard, hasPrevBoard, prevBar, hasPrevBar, prevCon)
		var prevTurnover *float64
		if hasPrevBar && info.FloatShare > 0 && prevBar.Volume > 0 {
			tr := float64(prevBar.Volume) / float64(info.FloatShare) * 100.0
			prevTurnover = &tr
		}
		limitRatio, _ := ashare.RatioOn(sym, info.ST, day)
		preClose := prevBar.Close
		var upLimit float64
		if preClose > 0 && limitRatio > 0 {
			upLimit, _ = ashare.Limit(preClose, limitRatio)
		}
		in := market.CallAuctionMicroInput{
			Symbol:           sym,
			Name:             info.Name,
			PreClose:         preClose,
			UpLimit:          upLimit,
			LimitRatio:       limitRatio,
			PrevPhase:        prevPhase,
			PrevAmount:       info.PrevAmount,
			PrevSealType:     sealType,
			PrevTurnover:     prevTurnover,
			PrevConsecutive:  prevCon,
			PrevOpenCount:    prevBoard.OpenCount,
			Snapshots:        cached[sym],
			AuctionPct:       auctionFloatPtr(rows[i].Values, "auction_pct"),
			AuctionAmount:    auctionFloatPtr(rows[i].Values, "auction_amount"),
			AuctionTurnover:  auctionFloatPtr(rows[i].Values, "auction_turnover"),
			AuctionVolRatio:  auctionFloatPtr(rows[i].Values, "auction_vol_ratio"),
			AuctionUnmatched: auctionFloatPtr(rows[i].Values, "auction_unmatched"),
		}
		analysis := market.AnalyzeCallAuction(in)
		if rows[i].Values == nil {
			rows[i].Values = market.Values{}
		}
		for k, v := range market.AuctionMicroFactors(analysis) {
			rows[i].Values[k] = v
		}
	}
}

// Close 收盘定稿：合成日线（不覆盖 M01 已写的）、收盘因子、涨跌停、情绪、板块，as_of = 15:00。
func (u *Usecase) Close(ctx context.Context, now time.Time) error {
	eng, err := u.ensureEngine(ctx, now)
	if err != nil || eng == nil {
		return err
	}
	if err := u.Refresh(ctx, now); err != nil {
		u.log.Warnf("close refresh: %v", err)
	}
	daily, rows := eng.CloseDay()
	incomplete := 0
	for _, b := range daily {
		if b.Incomplete {
			incomplete++
		}
	}
	if incomplete > 0 {
		u.log.Warnf("收盘撮合快照缺失 %d/%d，保留不完整日线 market_partial，收盘因子已标记过期", incomplete, len(daily))
	}
	if err := u.repo.SaveDailyIfAbsent(ctx, daily); err != nil {
		return fmt.Errorf("close daily bars: %w", err)
	}
	return u.persistCross(ctx, eng, KindClose, market.CloseTime(eng.Day()), rows)
}

// Overseas 在开盘前算外围冲击，写 sector_heat（as_of = now），并供盘中热度使用。
func (u *Usecase) Overseas(ctx context.Context, now time.Time) error {
	day := market.DateOf(now)
	open, err := u.cal.Open(day)
	if err != nil || !open {
		return err
	}
	prev, err := u.cal.PrevOpen(day)
	if err != nil {
		return err
	}
	quotes, err := u.repo.OverseasQuotes(ctx, prev.AddDate(0, 0, -7))
	if err != nil {
		return err
	}
	maps, err := u.repo.OverseasMappings(ctx)
	if err != nil {
		return err
	}
	impulse := market.Impulse(quotes, maps, prev, now)
	u.mu.Lock()
	u.impulse, u.impulseOn = impulse, day
	u.heat = nil
	weights := u.weights
	u.mu.Unlock()
	rows := make([]market.SectorHeat, 0, len(impulse))
	for code, v := range impulse {
		rows = append(rows, market.SectorHeat{SectorCode: code, OverseasImpulse: v, Heat: weights.Overseas * v})
	}
	sortHeat(rows)
	return u.repo.SaveSectorHeat(ctx, day, now, rows)
}

// Capital 在 M01 的资金流、龙虎榜入库后算资金与席位因子。as_of = now，这些数据盘后才公开。
func (u *Usecase) Capital(ctx context.Context, now time.Time) error {
	day := market.DateOf(now)
	open, err := u.cal.Open(day)
	if err != nil || !open {
		return err
	}
	flows, err := u.repo.MoneyFlows(ctx, day, 5)
	if err != nil {
		return err
	}
	amounts, err := u.repo.DayAmounts(ctx, day)
	if err != nil {
		return err
	}
	seats, err := u.repo.LhbSeats(ctx, day)
	if err != nil {
		return err
	}
	tags, err := u.repo.SeatTags(ctx)
	if err != nil {
		return err
	}
	all := map[string]market.Values{}
	for sym, f := range flows {
		all[sym] = market.FlowFactors(amounts[sym], f)
	}
	for sym, s := range seats {
		v := all[sym]
		if v == nil {
			v = market.Values{}
			all[sym] = v
		}
		for k, x := range market.LhbFactors(s, tags) {
			v[k] = x
		}
	}
	asOf := now.Truncate(time.Minute)
	rows := make([]market.FactorRow, 0, len(all))
	for sym, v := range all {
		rows = append(rows, market.FactorRow{Symbol: sym, AsOf: asOf, Values: v})
	}
	return u.repo.SaveFactors(ctx, day, KindCapital, rows)
}
