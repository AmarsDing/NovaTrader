package market

import (
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"server/pkg/ashare"
	"server/pkg/tradecal"
)

// StockInfo 是预热时从 stock_basic 和前一交易日结果里取到的静态信息。
type StockInfo struct {
	Symbol          string
	Name            string
	ST              bool
	Suspended       bool
	FloatShare      int64
	ListDate        time.Time
	Adj             float64 // 今日使用的后复权因子，取最近一根日线的因子
	PrevConsecutive int     // 上一成交日涨停连板数；停牌跨日的取停牌前最后一个成交日
	StreakCarried   bool    // PrevConsecutive 接自停牌前，全市场的昨日这只票没有交易
	PrevAmount      float64
	MA5Volume       float64 // 前 5 日日均量
}

// EngineConfig 是引擎参数。
type EngineConfig struct {
	StaleAfter time.Duration
	BarGrace   time.Duration
	Rules      Rules
	PrevPhase  Phase
	Calendar   *tradecal.Calendar
}

type stockState struct {
	info     StockInfo
	ind      *Indicators
	agg      *Aggregator
	lim      *LimitTracker
	limBase  float64 // 建 tracker 时锁定的当日昨收，封/开板 pct 基准；与 lim 同生同灭，恒 >0
	last     Snapshot
	hasLast  bool
	preMatch *Snapshot
	auction  *Snapshot
	values   Values
	stale    bool
	flagged  bool                 // 源自己标了 stale，与按年龄判断的过期分开
	idle     bool                 // 被判过期且当日无成交：多半是停牌，不计入全市场断流比例
	restore  []LimitBoard         // 重启时从库里读回的当日涨跌停，建 tracker 时恢复
	morning  *Bar                 // 午休重启后待接续的上午累计，不能当作单根分钟发布
	closed   bool                 // 当日日线已提交进指标状态
	loaded   bool                 // Static security identity came from the successful stock-basic warmup.
	recent   ring                 // 最近几根分钟线收盘，算急拉和指数 5 分钟涨跌
	alertAt  map[string]time.Time // 同类异动 5 分钟去重（vibe watch.ts 口径），竞价落定清零
}

// 异动类别，与 M06 订阅的 market.alert 一致。
// staleShare：过期快照超过有行情股票的这一比例，整个情绪截面标 stale。个别股票偶发过期不影响全市场。
const staleShare = 0.05

const (
	// staleCrossAfter：冷门股十几秒没有盘口变化很常见，按个股的过期阈值累计会让全市场长期 stale。
	// 截面级只把超过这个交易时长没更新的股票算作断流。
	staleCrossAfter = time.Minute
	// staleBurstShare：超过这一比例的股票同时过期，说明是整条行情断了，不必等到 staleCrossAfter。
	staleBurstShare = 0.5
)

const (
	AlertLimitUp = "limit_up"
	AlertBreak   = "break"
	AlertSurge   = "surge"
)

// Alert 是 market.alert 的载荷。Pct 为急拉窗口涨幅 %（封/开板为相对锁定昨收的当日涨跌幅），Name 供前端免查表。
// pct/price 恒为取到的真值：封/开板基准 limBase 恒 >0、事件来自 Last>0 的镜头跟踪，急拉基准 ref>0 才发（0.数据纪律 §6）。
type Alert struct {
	Symbol string    `json:"symbol"`
	Kind   string    `json:"kind"`
	Time   time.Time `json:"time"`
	Price  float64   `json:"price"`
	Pct    float64   `json:"pct"`
	Name   string    `json:"name"`
}

// alertDedup 同类异动 5 分钟去重窗口（vibe watch.ts 口径）。
const alertDedup = 5 * time.Minute

// indexMinutes 指数风险度固定在 5 分钟窗口（M08 契约），不随急拉窗口参数变。
const indexMinutes = 5

// fire 闸住同类异动 5 分钟内的重复上报；放行时登记触发时刻。
func (st *stockState) fire(kind string, t time.Time) bool {
	if last, ok := st.alertAt[kind]; ok && t.Sub(last) < alertDedup {
		return false
	}
	st.alertAt[kind] = t
	return true
}

func (st *stockState) pushCloses(bars []Bar) {
	if px, ok := st.agg.takePartialClose(); ok {
		st.recent.push(px)
	}
	for _, b := range bars {
		st.recent.push(b.Close)
	}
}

// Update 是一轮快照的处理结果。
type Update struct {
	Bars            []Bar
	RejectedMinutes []RejectedMinute
	Limits          []LimitEvent
	Alerts          []Alert
	Changed         []string // 本轮因子有变化的代码
	Expired         int
}

// RejectedMinute 保留隔离的分钟和当日已知价格边界，用于行情质量记录。
type RejectedMinute struct {
	Bar             Bar
	DayLow, DayHigh float64
}

// 只在增量不可能由当日成交构成时隔离。快照可能漏掉分钟内短暂成交的价格，
// 不能用快照推导的分钟高低点否决真实成交。保留聚合器的累计基线和晚到订正能力。
func (u *Update) appendMinute(a *Aggregator, b Bar) {
	if (b.Volume == 0) != (b.Amount == 0) ||
		(b.Volume > 0 && a.dayLow > 0 && a.dayHigh >= a.dayLow &&
			!amountInRange(b.Volume, b.Amount, a.dayLow, a.dayHigh)) {
		u.RejectedMinutes = append(u.RejectedMinutes, RejectedMinute{Bar: b, DayLow: a.dayLow, DayHigh: a.dayHigh})
		return
	}
	u.Bars = append(u.Bars, b)
}

// Engine 保存全市场当天的实时状态。方法并发安全。
type Engine struct {
	mu       sync.RWMutex
	day      time.Time
	cfg      EngineConfig
	stocks   map[string]*stockState
	index    *stockState
	dataTime time.Time
}

// NewEngine 建一个交易日的引擎。
func NewEngine(day time.Time, cfg EngineConfig) *Engine {
	if cfg.Calendar == nil {
		cfg.Calendar = tradecal.Default
	}
	if cfg.BarGrace <= 0 {
		cfg.BarGrace = 5 * time.Second
	}
	if cfg.Rules.Phases == nil {
		cfg.Rules = DefaultRules()
	}
	if cfg.Rules.SurgeMinutes <= 0 {
		cfg.Rules.SurgeMinutes = 5
	}
	e := &Engine{day: dateOf(day), cfg: cfg, stocks: map[string]*stockState{}}
	e.index = e.newState(StockInfo{Symbol: cfg.Rules.IndexSymbol, Adj: 1}, NewIndicators())
	return e
}

func (e *Engine) newState(info StockInfo, ind *Indicators) *stockState {
	// 环形窗口取急拉与指数 5 分钟窗的较大者，保证两种读数都有基准。
	n := e.cfg.Rules.SurgeMinutes
	if n < indexMinutes {
		n = indexMinutes
	}
	return &stockState{info: info, ind: ind, agg: NewAggregator(info.Symbol), recent: newRing(n), alertAt: map[string]time.Time{}}
}

// Day 返回引擎所属交易日。
func (e *Engine) Day() time.Time { return e.day }

// PrevPhase 返回预热时载入的前一交易日收盘情绪阶段。
func (e *Engine) PrevPhase() Phase {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.cfg.PrevPhase
}

// StockInfoOf 返回预热载入的个股静态信息副本。
func (e *Engine) StockInfoOf(sym string) (StockInfo, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	st := e.stocks[sym]
	if st == nil {
		return StockInfo{}, false
	}
	return st.info, true
}

// Load 预热一只股票：history 是截至前一交易日的日线，按时间升序。
func (e *Engine) Load(info StockInfo, history []DayBar) {
	ind := NewIndicators()
	for _, b := range history {
		ind.Push(b)
	}
	if info.Adj <= 0 {
		info.Adj = 1
	}
	e.mu.Lock()
	e.stocks[info.Symbol] = e.newState(info, ind)
	e.stocks[info.Symbol].loaded = true
	e.mu.Unlock()
}

// RestoreBoards 载入当日已落库的涨跌停记录，供盘中重启后接着跟踪。须在第一轮 Process 之前调用。
func (e *Engine) RestoreBoards(boards []LimitBoard) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, b := range boards {
		if st := e.stocks[b.Symbol]; st != nil && dateOf(b.TradeDate).Equal(e.day) {
			st.restore = append(st.restore, b)
		}
	}
}

// DataTime 返回已处理快照里最晚的源时间。落库的 as_of 不得早于它，否则就是把后来的数据标成更早的时刻。
func (e *Engine) DataTime() time.Time {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.dataTime
}

// RestoreMorning 在 Load 后、Process 前载入当日 09:30–11:29 的汇总，时间为末根起点。
// 调用方须先验证 120 根连续、同源且已封口。只存为基线，不生成快照、平线或收盘事件。
func (e *Engine) RestoreMorning(b Bar) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	st := e.stocks[b.Symbol]
	if st == nil || st.hasLast || st.morning != nil || !b.Time.Equal(e.day.Add(11*time.Hour+29*time.Minute)) ||
		!validMorning(b) {
		return false
	}
	st.morning = &b
	return true
}

func (e *Engine) pushMinute(st *stockState, s Snapshot, now time.Time) []Bar {
	// 开盘竞价由 observeAuction 单独处理。首次连续交易帧才决定本股的分钟基线。
	if s.Time.Before(e.day.Add(9*time.Hour + 30*time.Minute)) {
		return nil
	}
	if st != e.index && s.Volume > 0 && s.Amount <= 0 {
		return nil // 只有价格和成交量，不能为这一分钟建立量额基线
	}
	if b := st.morning; b != nil {
		pm := e.day.Add(13 * time.Hour)
		if s.Time.Before(pm) {
			return nil // 午休读到的缓存只更新行情，不能重写已封口的 11:29
		}
		firstMinute := s.Time.Before(pm.Add(time.Minute))
		if st.agg.day.IsZero() {
			if firstMinute {
				st.agg.resumeAfternoon(*b, pm, s)
			} else {
				// 13:00 缺失时，不能把中间所有成交算入接入的第一分钟。
				st.agg.StartMidSession(s)
			}
		}
		if !firstMinute {
			st.morning = nil
		}
	} else if st.agg.day.IsZero() && !s.Time.Before(e.day.Add(9*time.Hour+31*time.Minute)) {
		// 午休重启后缓存的 11:29 快照可能早于最后一笔，不能代替已校验的上午汇总。
		if !now.Before(e.day.Add(11*time.Hour+30*time.Minute)) && s.Time.Before(e.day.Add(13*time.Hour)) {
			return nil
		}
		st.agg.StartMidSession(s)
	}
	return st.agg.Push(s)
}

// alignAdj 在除权除息日修正今日复权因子。日线因子只到前一交易日，当天的昨收已经是除权参考价，
// 沿用旧因子会让均线、MACD、ATR 把除权缺口当成暴跌。
// 只有最近一根日线就是上一交易日时才能这样推断；缺日线造成的价差不是除权。
func (e *Engine) alignAdj(st *stockState, preClose float64) {
	last, day := st.ind.lastRC, st.ind.lastDay
	if last <= 0 || preClose <= 0 || day.IsZero() || math.Abs(preClose-last) < 0.005 {
		return
	}
	prev, err := e.cfg.Calendar.PrevOpen(e.day)
	if err != nil || !dateOf(prev).Equal(dateOf(day)) {
		return
	}
	if k := last / preClose; k > 0.2 && k < 10 {
		st.info.Adj = st.ind.lastAdj * k
	}
}

func (e *Engine) state(sym string) *stockState {
	st := e.stocks[sym]
	if st == nil {
		st = e.newState(StockInfo{Symbol: sym, Adj: 1}, NewIndicators())
		e.stocks[sym] = st
	}
	return st
}

// Process 处理一轮快照。过期快照只计数，不参与计算。指数只用来算市场状态；基金、债券等非 A 股忽略。
func (e *Engine) Process(snaps []Snapshot, now time.Time) Update {
	e.mu.Lock()
	defer e.mu.Unlock()
	var up Update
	pm := e.day.Add(13 * time.Hour)
	open := e.day.Add(9*time.Hour + 30*time.Minute)
	closeAt := closeTime(e.day)
	for i := range snaps {
		s := snaps[i]
		if !sameDay(s.Time, e.day) {
			continue
		}
		var st *stockState
		switch {
		case s.Symbol == e.cfg.Rules.IndexSymbol:
			st = e.index
		case ashare.IsAStock(s.Symbol):
			st = e.state(s.Symbol)
		default:
			continue
		}
		// 腾讯收盘后的北交所总额可能与竞价成交口径不同，不能将差额压入
		// 14:59。行情服务仍保留原始价格；合成分钟和日线需等待可核验的收盘帧。
		if s.Source == "tencent" && strings.HasSuffix(s.Symbol, ".BJ") && !s.Time.Before(closeAt) {
			if !st.hasLast || st.last.Time.Before(closeAt) {
				st.stale, st.flagged = true, true
				up.Expired++
			}
			continue
		}
		// 已取到收盘帧后，切源或补采失败不能把日线退回竞价中间态。
		if st.hasLast && !st.last.Time.Before(closeAt) && (s.Stale || s.Time.Before(closeAt)) {
			continue
		}
		if s.ExpiredInSession(now, e.cfg.StaleAfter) || !isFinite(s.Last) || (s.Last <= 0 && !s.Time.Before(open)) ||
			(st != e.index && (!isFinite(s.Amount) || s.Amount < 0 || s.Volume < 0 ||
				(s.Volume == 0 && s.Amount > 0) || mismatchedShareUnits(s))) ||
			(st.morning != nil && !s.Time.Before(pm) && !compatibleAfternoon(*st.morning, pm, s)) {
			st.stale, st.flagged = true, s.Stale
			st.idle = s.Volume == 0 && !s.Stale
			up.Expired++
			continue
		}
		if st.hasLast && st != e.index {
			if exactShareCorrection(s, st.last) {
				// 同一成交切到整手源时沿用已知的精确累计，保留新帧的时刻与盘口。
				s.Volume, s.Amount = st.last.Volume, st.last.Amount
				s.Source = st.last.Source
			}
			if ignoreQuoteRegression(st.last, s) {
				continue
			}
		}
		st.stale = st != e.index && !s.Time.Before(closeAt) && s.Volume > 0 && s.Amount <= 0
		st.flagged, st.idle = false, false
		if s.Time.After(e.dataTime) {
			e.dataTime = s.Time
		}
		if st.hasLast && !s.Time.After(st.last.Time) && s.Volume == st.last.Volume && s.Amount == st.last.Amount {
			continue
		}
		if st.hasLast && st != e.index && exactShareCorrection(st.last, s) {
			// 已封口分钟订正仅替换存量，不重复推进收盘价窗口。
			if fixed, ok := st.agg.correctShares(st.last, s); ok {
				up.appendMinute(st.agg, fixed)
			}
		}
		closed := e.pushMinute(st, s, now)
		st.pushCloses(closed)
		st.last, st.hasLast = s, true
		if st == e.index {
			continue
		}
		for _, b := range closed {
			up.appendMinute(st.agg, b)
		}
		e.observeAuction(st, s)
		if st.lim == nil && s.PreClose > 0 {
			st.lim = e.newTracker(st.info, s.PreClose)
			st.limBase = s.PreClose
			for _, b := range st.restore {
				st.lim.Restore(b)
			}
			st.restore = nil
			e.alignAdj(st, s.PreClose)
		}
		// 09:15-09:24 虚拟撮合帧（竞价可撤单/试盘期）不得污染涨跌停跟踪器；
		// 仅在 >= 09:25:00（竞价撮合落定与连续竞价）之后推送进 st.lim，杜绝假封板/假炸板污染 FirstSealAt/OpenCount/LastBreakAt。
		if st.lim != nil && isAfterAuctionLock(s.Time) {
			evs := st.lim.Push(s)
			up.Limits = append(up.Limits, evs...)
			for _, ev := range evs {
				if ev.Direction != DirUp {
					continue
				}
				kind := AlertLimitUp
				if ev.Kind == EventBreak {
					kind = AlertBreak
				}
				if !st.fire(kind, s.Time) {
					continue
				}
				// pct 基准用锁定的当日昨收，不用本帧 PreClose：后续快照昨收缺失（PreClose=0）不得回退成伪 0（「没取到≠0」P3-10）。
				up.Alerts = append(up.Alerts, Alert{Symbol: s.Symbol, Kind: kind, Time: s.Time, Price: s.Last, Pct: pctOf(s.Last, st.limBase), Name: st.info.Name})
			}
		}
		if a, ok := e.surge(st, s); ok {
			up.Alerts = append(up.Alerts, a)
		}
		if st.closed {
			continue
		}
		st.values = e.preview(st)
		up.Changed = append(up.Changed, s.Symbol)
	}
	return up
}

// pctOf 现价相对基准的涨跌幅 %；基准 ≤0 返回 0，调用方须先保证基准有效——
// 封/开板基准为建 tracker 时锁定的当日昨收 st.limBase（恒 >0），急拉基准 ref≤0 已拦截不发警。
// 当日昨收全程缺失时 tracker 不建、不产生封/开板警报：没有判据就不发警，而不是发一条 pct=0 的假警。
func pctOf(last, base float64) float64 {
	if base <= 0 {
		return 0
	}
	return (last - base) / base * 100
}

// surge：现价相对 SurgeMinutes 根之前的分钟收盘涨幅达阈值（默认 3 分钟 1.5%），同只股票同类 5 分钟内只报一次。
func (e *Engine) surge(st *stockState, s Snapshot) (Alert, bool) {
	n := e.cfg.Rules.SurgeMinutes
	if e.cfg.Rules.SurgePct <= 0 || st.recent.n < n || s.Last <= 0 {
		return Alert{}, false
	}
	ref := st.recent.back(n - 1)
	pct := pctOf(s.Last, ref)
	if ref <= 0 || pct < e.cfg.Rules.SurgePct {
		return Alert{}, false
	}
	if !st.fire(AlertSurge, s.Time) {
		return Alert{}, false
	}
	return Alert{Symbol: s.Symbol, Kind: AlertSurge, Time: s.Time, Price: s.Last, Pct: pct, Name: st.info.Name}, true
}

// State 返回给 M08 的市场状态。
func (e *Engine) State(asOf time.Time) State {
	s := e.Sentiment(asOf)
	e.mu.RLock()
	defer e.mu.RUnlock()
	var pct, pct5 float64
	idx := e.index
	if idx.hasLast && idx.last.PreClose > 0 {
		pct = (idx.last.Last - idx.last.PreClose) / idx.last.PreClose * 100
		// 固定 5 根分钟收盘（M08 的指数 5 分钟口径），与急拉窗口参数解耦。
		if idx.recent.n >= indexMinutes {
			if ref := idx.recent.back(indexMinutes - 1); ref > 0 {
				pct5 = (idx.last.Last - ref) / ref * 100
			}
		}
	}
	return State{
		TradeDate: e.day, AsOf: asOf, Phase: s.Phase,
		RiskLevel: e.cfg.Rules.RiskLevel(s, pct, pct5),
		IndexPct:  pct, Index5m: pct5, BrokenRate: s.BrokenRate,
		ScoreCoef: s.ScoreCoef, Position: s.PositionScale,
		Stale: s.Stale || !idx.hasLast || idx.stale,
	}
}

func isAfterAuctionLock(t time.Time) bool {
	d := t.In(tradecal.Shanghai())
	return d.Hour()*60+d.Minute() >= 9*60+25
}

func (e *Engine) observeAuction(st *stockState, s Snapshot) {
	d := s.Time.In(tradecal.Shanghai())
	m := d.Hour()*60 + d.Minute()
	switch {
	case m >= 9*60+20 && m < 9*60+25:
		cp := s
		st.preMatch = &cp
	case m >= 9*60+25 && m < 9*60+30 && st.auction == nil && s.Volume > 0:
		cp := s
		st.auction = &cp
		// 竞价清零窗口（vibe watch.ts）：竞价落定把盘前去重状态清掉，
		// 开盘后的急拉/封板可以立刻重新上报，不受昨日尾盘或盘前残留压制。
		st.alertAt = map[string]time.Time{}
	}
}

func (e *Engine) newTracker(info StockInfo, preClose float64) *LimitTracker {
	ratio, err := ashare.RatioOn(info.Symbol, info.ST, e.day)
	if err != nil {
		ratio = 0
	}
	noLimit := NoLimitFor(e.cfg.Calendar, info.Symbol, info.ListDate, e.day)
	return NewLimitTracker(info.Symbol, e.day, preClose, ratio, info.PrevConsecutive, noLimit)
}

func (e *Engine) todayBar(st *stockState) DayBar {
	s := st.last
	open := s.Open
	if open <= 0 {
		open = s.Last
	}
	// 开盘前源里的最高、最低还是 0，直接代入会得到等于股价本身的真实波幅。
	high, low := s.High, s.Low
	if high <= 0 {
		high = math.Max(open, s.Last)
	}
	if low <= 0 {
		low = math.Min(open, s.Last)
	}
	return DayBar{
		Symbol: st.info.Symbol, Time: e.day, Open: open, High: high, Low: low, Close: s.Last,
		PreClose: s.PreClose, Volume: s.Volume, Amount: s.Amount,
		Adj: st.info.Adj, FloatShare: st.info.FloatShare,
	}
}

func (e *Engine) preview(st *stockState) Values {
	minutes := 1
	if slot, ok := Slot(st.last.Time); ok {
		minutes = SlotIndex(slot)
	}
	v := st.ind.Preview(e.todayBar(st), minutes).Rebase(st.info.Adj)
	e.addLimitValues(st, v)
	return v
}

func (e *Engine) addLimitValues(st *stockState, v Values) {
	if st.lim == nil || !st.lim.Enabled() {
		return
	}
	upPx, downPx := st.lim.Prices()
	v["limit_up_price"], v["limit_down_price"] = upPx, downPx
	v["up_sealed"], v["up_broken"], v["down_sealed"] = 0, 0, 0
	for _, b := range st.lim.Boards() {
		switch {
		case b.Direction == DirUp && b.Status == StatusSealed:
			v["up_sealed"] = 1
			v["consecutive"] = float64(b.Consecutive)
			if b.Resealed {
				v["up_resealed"] = 1
			}
		case b.Direction == DirUp && b.TouchedOnly:
			v["up_touched_only"] = 1
		case b.Direction == DirUp:
			v["up_broken"] = 1
		case b.Status == StatusSealed:
			v["down_sealed"] = 1
		}
		if b.Direction == DirUp {
			v["open_count"] = float64(b.OpenCount)
			v["seal_amount"] = b.SealAmount
			if !b.FirstSealAt.IsZero() {
				v["first_seal_min"] = float64(SlotIndexAt(b.FirstSealAt))
			}
			// 封单占流通市值比 & 封成比（仅在封板且分母有效时产出，遵循「没取到 ≠ 0」）
			if b.Status == StatusSealed {
				if st.info.FloatShare > 0 && upPx > 0 {
					v["seal_float_ratio"] = b.SealAmount / (float64(st.info.FloatShare) * upPx)
				}
				if st.last.Amount > 0 {
					v["seal_turnover_ratio"] = b.SealAmount / st.last.Amount
				}
			}
		}
	}
}

// SlotIndexAt 返回某时刻是当天第几个交易分钟；开盘前为 0。
func SlotIndexAt(t time.Time) int {
	slot, ok := Slot(t)
	if !ok {
		return 0
	}
	return SlotIndex(slot)
}

// Flush 封口到期的分钟线。
func (e *Engine) Flush(now time.Time) []Bar {
	return e.FlushUpdate(now).Bars
}

// FlushUpdate 同时返回隔离记录，生产落库调用方应处理这些记录。
func (e *Engine) FlushUpdate(now time.Time) Update {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out Update
	for _, st := range e.stocks {
		bars := st.agg.Flush(now, e.cfg.BarGrace)
		st.pushCloses(bars)
		for _, b := range bars {
			out.appendMinute(st.agg, b)
		}
	}
	e.index.pushCloses(e.index.agg.Flush(now, e.cfg.BarGrace))
	return out
}

// Factors 返回某只股票的实时因子副本。
func (e *Engine) Factors(sym string) (Values, bool, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	st := e.stocks[sym]
	if st == nil || st.values == nil {
		return nil, false, false
	}
	return copyValues(st.values), st.stale, true
}

// FactorRow 是截面里的一行。
type FactorRow struct {
	Symbol string    `json:"symbol"`
	AsOf   time.Time `json:"as_of"`
	Values Values    `json:"values"`
	Stale  bool      `json:"stale"`
}

// Cross 返回全市场实时截面，按代码排序。symbols 为空时返回全部。
func (e *Engine) Cross(symbols []string) []FactorRow {
	e.mu.RLock()
	defer e.mu.RUnlock()
	var out []FactorRow
	add := func(st *stockState) {
		if st == nil || st.values == nil {
			return
		}
		out = append(out, FactorRow{Symbol: st.info.Symbol, AsOf: st.last.Time, Values: copyValues(st.values), Stale: st.stale})
	}
	if len(symbols) > 0 {
		for _, s := range symbols {
			add(e.stocks[s])
		}
	} else {
		for _, st := range e.stocks {
			add(st)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Symbol < out[j].Symbol })
	return out
}

// Boards 返回全市场当前涨跌停记录。
func (e *Engine) Boards() []LimitBoard {
	e.mu.RLock()
	defer e.mu.RUnlock()
	var out []LimitBoard
	for _, st := range e.stocks {
		if st.lim != nil {
			out = append(out, st.lim.Boards()...)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Symbol != out[j].Symbol {
			return out[i].Symbol < out[j].Symbol
		}
		return out[i].Direction < out[j].Direction
	})
	return out
}

func (e *Engine) stockDays() []StockDay {
	var out []StockDay
	for _, st := range e.stocks {
		if !st.hasLast {
			continue
		}
		s := st.last
		d := StockDay{
			Symbol:    st.info.Symbol,
			ST:        st.info.ST,
			Amount:    s.Amount,
			Suspended: st.info.Suspended || s.Volume == 0,
			// 「昨日涨停」统计只算昨日真有交易的票，停牌前的涨停不算
			PrevSealed: st.info.PrevConsecutive > 0 && !st.info.StreakCarried,
		}
		if s.PreClose > 0 {
			d.PctChg = (s.Last - s.PreClose) / s.PreClose * 100
		}
		if st.lim == nil || !st.lim.Enabled() {
			d.NoLimit = true
		} else {
			upPx, _ := st.lim.Prices()
			d.OneWord = s.Open >= upPx-priceEps && s.Low >= upPx-priceEps && s.Last >= upPx-priceEps
			for _, b := range st.lim.Boards() {
				if b.Direction == DirUp {
					d.UpStatus = b.Status
					d.Consecutive = b.Consecutive
					d.OpenCount = b.OpenCount
					d.TouchedOnly = b.TouchedOnly
					d.EverSealedBroken = b.EverSealedBroken
					d.Resealed = b.Resealed
				} else {
					d.DownStatus = b.Status
				}
			}
		}
		out = append(out, d)
	}
	return out
}

// Sentiment 计算当前情绪截面。
func (e *Engine) Sentiment(asOf time.Time) Sentiment {
	e.mu.RLock()
	defer e.mu.RUnlock()
	s := ComputeSentiment(e.stockDays())
	s.TradeDate, s.AsOf = e.day, asOf
	seen, stale, dead := 0, 0, 0
	for _, st := range e.stocks {
		if st.info.Suspended || st.idle || (!st.hasLast && !st.stale) {
			continue
		}
		seen++
		if !st.stale {
			continue
		}
		stale++
		if st.flagged || !st.hasLast || sessionAge(st.last.Time, asOf) > staleCrossAfter {
			dead++
		}
	}
	s.Stale = seen == 0 || float64(dead) > staleShare*float64(seen) || float64(stale) > staleBurstShare*float64(seen)
	// 开盘前一只都没成交时没有情绪可言：沿用昨日阶段并标 stale，不拿全零截面去套阈值。
	if s.Advance+s.Decline+s.Flat == 0 {
		s.Stale = true
		if pr, ok := e.cfg.Rules.Phases[e.cfg.PrevPhase]; ok && e.cfg.PrevPhase != "" {
			s.Phase, s.ScoreCoef, s.PositionScale = e.cfg.PrevPhase, pr.ScoreCoef, pr.PositionScale
			return s
		}
	}
	return e.cfg.Rules.Classify(s, e.cfg.PrevPhase)
}

// MemberDays 给板块热度用的个股状态。
func (e *Engine) MemberDays() map[string]MemberDay {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make(map[string]MemberDay, len(e.stocks))
	for sym, st := range e.stocks {
		if !st.hasLast {
			continue
		}
		s := st.last
		m := MemberDay{Symbol: sym, Amount: s.Amount, Suspended: st.info.Suspended || s.Volume == 0}
		if s.PreClose > 0 {
			m.PctChg = (s.Last - s.PreClose) / s.PreClose * 100
		}
		if st.lim != nil {
			for _, b := range st.lim.Boards() {
				if b.Direction == DirUp {
					m.UpStatus, m.Consecutive, m.FirstSealAt, m.SealAmount = b.Status, b.Consecutive, b.FirstSealAt, b.SealAmount
				}
			}
		}
		out[sym] = m
	}
	return out
}

// AuctionCross 返回竞价因子截面。没有 09:25 快照的股票不出现。
func (e *Engine) AuctionCross() []FactorRow {
	e.mu.RLock()
	defer e.mu.RUnlock()
	var out []FactorRow
	for sym, st := range e.stocks {
		if st.auction == nil {
			continue
		}
		in := AuctionInput{
			Open: *st.auction, PreMatch: st.preMatch, MA5Volume: st.info.MA5Volume,
			FloatShare: st.info.FloatShare, PrevAmount: st.info.PrevAmount,
		}
		if st.lim != nil && st.lim.Enabled() {
			in.UpLimit, _ = st.lim.Prices()
		}
		out = append(out, FactorRow{Symbol: sym, AsOf: st.auction.Time, Values: AuctionFactors(in)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Symbol < out[j].Symbol })
	return out
}

// CloseDay 收盘定稿：用最后一条快照合成日线，提交进指标状态，返回日线和收盘因子。
// 同一天只应调用一次；再次调用返回同样的结果而不重复提交。
func (e *Engine) CloseDay() ([]DayBar, []FactorRow) {
	e.mu.Lock()
	defer e.mu.Unlock()
	asOf := closeTime(e.day)
	var bars []DayBar
	var rows []FactorRow
	syms := make([]string, 0, len(e.stocks))
	for sym := range e.stocks {
		syms = append(syms, sym)
	}
	sort.Strings(syms)
	for _, sym := range syms {
		st := e.stocks[sym]
		if !st.hasLast || st.last.Volume == 0 {
			continue
		}
		b := e.todayBar(st)
		b.Incomplete = st.last.Time.Before(asOf) || b.Amount <= 0 || !isFinite(b.Amount)
		var v Values
		if b.Incomplete {
			// 留出重试空间，未确认的日线不得提前推进指标窗口。
			v = e.preview(st)
		} else if st.closed {
			v = st.values
		} else {
			v = st.ind.Push(b).Rebase(st.info.Adj)
			e.addLimitValues(st, v)
			st.values = v
			st.closed = true
		}
		bars = append(bars, b)
		rows = append(rows, FactorRow{Symbol: sym, AsOf: asOf, Values: copyValues(v), Stale: st.stale || b.Incomplete})
	}
	return bars, rows
}

func copyValues(v Values) Values {
	out := make(Values, len(v))
	for k, x := range v {
		out[k] = x
	}
	return out
}
