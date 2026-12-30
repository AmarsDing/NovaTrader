package backtest

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash"
	"math"
	"sort"
	"strings"
	"time"

	"server/pkg/ashare"
	"server/pkg/brokerif"
	"server/pkg/brokerif/sim"
	"server/pkg/rules"
	"server/pkg/tradecal"
)

// Pricer 是策略可选实现的接口：下单决策时按计划价给出买入限价、止损价、止盈价，与实盘信号的价位一致。
// 止损止盈写进持仓，供 ExitPlan 使用。返回错误时这次不下单。
type Pricer interface {
	BuyLevels(s rules.Snapshot, ref float64) (limit, stop, take float64, err error)
}

type symData struct {
	bars     []DayBar
	cur      int // bars[:cur] 早于今天
	names    []NameSpan
	listDate time.Time
	delist   time.Time // 摘牌日，未知为零
}

// dayView 是一只股票当天不变的部分：复权后的已收盘日线、ST、涨跌停价、以及无前瞻的 20 日均额/波动率。
type dayView struct {
	bars     []rules.Bar
	name     string
	st       bool
	alive    bool
	up, down float64
	today    *DayBar
	agg      *rules.Bar
	adv20    float64
	vol20    float64
	// 分钟回放中当日是否封过涨停、最近一次开板的时刻。口径同实盘微结构：没封住过就没有炸板时长。
	wasSealed   bool
	brokenSince time.Time
}

type order struct {
	seq      int // 决策先后。资金不够时先满足先做出的决策（分数高的排在前面）
	symbol   string
	side     string
	qty      int
	limit    float64
	stop     float64
	take     float64
	reason   string
	exitKind string
	snapshot rules.Snapshot
	decision float64 // 决策时的价格，跨除权日时折到当日口径
}

type holding struct {
	openIdx int
	round   *Round
	stop    float64
	take    float64
	costK   float64 // 成本价折算系数：账户记原始成本，给策略看的成本要和当日价格同口径
	peak    float64 // 截至昨日收盘的持仓期最高价，当日口径
	// partialIdx 是最近一次炸板/竞价减半成交的交易日序号，没有为 -1。同一天只减半一次。
	partialIdx int
}

type engine struct {
	cfg   Config
	strat rules.Strategy
	src   Source
	rule  sim.MatchRule

	days     []time.Time
	data     map[string]*symData
	symbols  []string
	bench    []DayBar
	seals    map[string]float64 // 代码|日期 → 收盘封单额 / 流通市值
	phases   []PhasePoint
	firstDay time.Time
	prevDay  time.Time

	acct    *sim.Account
	hold    map[string]*holding
	last    map[string]float64
	view    map[string]*dayView
	pending map[string]*order

	dayIdx    int
	today     time.Time
	orders    []OrderLog
	trades    []Trade
	rounds    []Round
	tcaOrders []TCAOrder
	barsTotal int64
	oid       int
	roundSeq  int
	rejects   map[string]int
	equity    []EquityPoint
	warn      []string
	warned    map[string]bool
	data0     hash.Hash
	cutoff    time.Time
}

// Run 执行一次回测。progress 可为 nil。
func Run(ctx context.Context, cfg Config, src Source, progress Progress) (*Result, error) {
	start, end, err := cfg.Normalize()
	if err != nil {
		return nil, err
	}
	spec, _ := rules.Find(cfg.Strategy)
	strat, err := spec.New(cfg.Params)
	if err != nil {
		return nil, err
	}
	e := &engine{
		cfg:     cfg,
		strat:   strat,
		src:     src,
		rule:    sim.MatchRule{SlippageTicks: cfg.SlippageTicks, VolumeCap: cfg.VolumeCap, LimitFill: cfg.LimitFill},
		acct:    sim.NewAccount(cfg.InitialCash, cfg.Fee.Fee()),
		hold:    map[string]*holding{},
		last:    map[string]float64{},
		pending: map[string]*order{},
		rejects: map[string]int{},
		warned:  map[string]bool{},
		data0:   sha256.New(),
	}
	if err := e.load(ctx, start, end); err != nil {
		return nil, err
	}
	for i, d := range e.days {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		e.dayIdx, e.today = i, d
		if i > 0 {
			e.prevDay = e.days[i-1]
		}
		e.acct.Fee = cfg.Fee.Fee().On(d)
		if err := e.prepareDay(d); err != nil {
			return nil, err
		}
		if cfg.Freq == Freq1m {
			if err := e.runMinutes(ctx, d); err != nil {
				return nil, err
			}
			e.closeDay(d)
		} else {
			e.fillDaily(ctx, d)
			e.closeDay(d)
			e.signalDaily(ctx, d)
		}
		if progress != nil {
			progress(i+1, len(e.days))
		}
	}
	for range e.pending {
		e.rejects["区间结束"]++
	}
	return e.result(), nil
}

func (e *engine) load(ctx context.Context, start, end time.Time) error {
	days, err := e.src.TradingDays(ctx, start, end)
	if err != nil {
		return err
	}
	if len(days) == 0 {
		return fmt.Errorf("backtest: %s 至 %s 没有交易日", dayKey(start), dayKey(end))
	}
	// 日历可能以 UTC 存储（冻结清单就是）。UTC 的 16:00 与上海次日 00:00 是同一时刻，
	// 但取年月日会差一天，成交时间和权益日期会整体前移，前视自检也会误报。
	e.days = make([]time.Time, len(days))
	for i, d := range days {
		e.days[i] = Day(d)
	}
	from := start.AddDate(0, 0, -(e.cfg.HistoryBars*3/2 + 10))
	daily, err := e.src.DailyBars(ctx, from, end)
	if err != nil {
		return err
	}
	names, err := e.src.Names(ctx)
	if err != nil {
		return err
	}
	lists, err := e.src.ListDates(ctx)
	if err != nil {
		return err
	}
	phases, err := e.src.Phases(ctx, from, end.AddDate(0, 0, 1))
	if err != nil {
		return err
	}
	e.phases = visiblePhases(phases)
	delists := map[string]time.Time{}
	if ds, ok := e.src.(DelistSource); ok {
		if delists, err = ds.DelistDates(ctx); err != nil {
			return err
		}
	}
	if ss, ok := e.src.(SealSource); ok {
		seals, err := ss.SealRatios(ctx, start, end)
		if err != nil {
			return err
		}
		e.seals = map[string]float64{}
		for _, p := range seals {
			if p.Ratio > 0 && !math.IsInf(p.Ratio, 0) {
				e.seals[p.Symbol+"|"+dayKey(p.Day)] = p.Ratio
			}
		}
	}
	e.data = map[string]*symData{}
	keys := make([]string, 0, len(daily))
	for sym := range daily {
		keys = append(keys, sym)
	}
	sort.Strings(keys)
	for _, sym := range keys {
		bars := daily[sym]
		e.hashBars(sym, bars)
		if sym == e.cfg.Benchmark {
			e.bench = bars
		}
		if !ashare.IsAStock(sym) || len(bars) == 0 {
			continue
		}
		e.data[sym] = &symData{bars: bars, names: names[sym], listDate: lists[sym], delist: delists[sym]}
		e.symbols = append(e.symbols, sym)
		if e.firstDay.IsZero() || bars[0].Day.Before(e.firstDay) {
			e.firstDay = bars[0].Day
		}
		if last := bars[len(bars)-1].Day; last.After(e.cutoff) {
			e.cutoff = last
		}
	}
	e.hashMeta()
	if ns, ok := e.src.(NoteSource); ok {
		for _, n := range ns.Notes() {
			e.warnOnce(n)
		}
	}
	if len(e.symbols) == 0 {
		return fmt.Errorf("backtest: %s 至 %s 没有 A 股日线", dayKey(from), dayKey(end))
	}
	if len(names) == 0 {
		e.warnOnce("缺少名称史（stock_name_history），ST 判定按非 ST 处理，结果可能偏乐观")
	}
	if len(e.phases) == 0 {
		e.warnOnce("缺少情绪阶段历史（market_sentiment），阶段一律按 WARM")
	}
	if len(e.bench) == 0 {
		e.warnOnce("缺少基准 " + e.cfg.Benchmark + " 日线，不做基准对比")
	}
	e.warnOnce("回测不重放消息面：NegativeNews 恒为 false，模型分不参与")
	for _, s := range e.symbols {
		h := 0
		sd := e.data[s]
		for h < len(sd.bars) && sd.bars[h].Day.Before(days[0]) {
			h++
		}
		if h > 0 && sd.bars[h-1].Day.After(e.prevDay) {
			e.prevDay = sd.bars[h-1].Day
		}
	}
	return nil
}

// visiblePhases 把只有日期、没有时刻的情绪阶段推迟到当日收盘才可见。
// 日级阶段由全天行情算出，按 00:00 生效等于开盘前就知道当天涨跌。
func visiblePhases(in []PhasePoint) []PhasePoint {
	out := make([]PhasePoint, len(in))
	for i, p := range in {
		if d := Day(p.AsOf); p.AsOf.Equal(d) {
			p.AsOf = at(d, 15, 0)
		}
		out[i] = p
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].AsOf.Before(out[j].AsOf) })
	return out
}

// hashMeta 把名称史、上市摘牌日、情绪阶段并入数据指纹：它们同样决定成交，漏掉会把“数据变了”误判成“不可复现”。
func (e *engine) hashMeta() {
	for _, s := range e.symbols {
		sd := e.data[s]
		fmt.Fprintf(e.data0, "|%s|%d|%d", s, unixOrZero(sd.listDate), unixOrZero(sd.delist))
		for _, n := range sd.names {
			if n.Observed {
				e.warnOnce("部分名称取自当时已采集的证券名录，按最近可见快照判断 ST。首次观测前与两次采集之间的更名可能缺失")
				fmt.Fprint(e.data0, "|observed")
			}
			fmt.Fprintf(e.data0, "|%s|%d|%d", n.Name, unixOrZero(n.Start), unixOrZero(n.End))
		}
	}
	for _, p := range e.phases {
		fmt.Fprintf(e.data0, "|%d|%s", p.AsOf.Unix(), p.Phase)
	}
	keys := make([]string, 0, len(e.seals))
	for k := range e.seals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(e.data0, "|%s|%g", k, e.seals[k])
	}
}

func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func (e *engine) warnOnce(msg string) {
	if !e.warned[msg] {
		e.warned[msg] = true
		e.warn = append(e.warn, msg)
	}
}

func (e *engine) hashBars(sym string, bars []DayBar) {
	e.data0.Write([]byte(sym))
	var buf [8]byte
	for _, b := range bars {
		binary.LittleEndian.PutUint64(buf[:], uint64(b.Day.Unix()))
		e.data0.Write(buf[:])
		for _, v := range []float64{b.Open, b.High, b.Low, b.Close, b.Amount, b.Adj, b.PreClose} {
			binary.LittleEndian.PutUint64(buf[:], math.Float64bits(v))
			e.data0.Write(buf[:])
		}
		binary.LittleEndian.PutUint64(buf[:], uint64(b.Volume))
		e.data0.Write(buf[:])
	}
}

func (e *engine) hashMinutes(day time.Time, mins map[string][]MinBar, syms []string) {
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], uint64(day.Unix()))
	e.data0.Write(buf[:])
	for _, sym := range syms {
		e.data0.Write([]byte(sym))
		for _, b := range mins[sym] {
			binary.LittleEndian.PutUint64(buf[:], uint64(b.Time.Unix()))
			e.data0.Write(buf[:])
			for _, v := range []float64{b.Open, b.High, b.Low, b.Close, b.Amount} {
				binary.LittleEndian.PutUint64(buf[:], math.Float64bits(v))
				e.data0.Write(buf[:])
			}
			binary.LittleEndian.PutUint64(buf[:], uint64(b.Volume))
			e.data0.Write(buf[:])
		}
	}
}

// prepareDay 推进游标，为前一交易日有行情或仍有持仓的股票建当日视图，并处理除权入账。
func (e *engine) prepareDay(d time.Time) error {
	e.view = map[string]*dayView{}
	for _, sym := range e.symbols {
		sd := e.data[sym]
		for sd.cur < len(sd.bars) && sd.bars[sd.cur].Day.Before(d) {
			sd.cur++
		}
		_, held := e.hold[sym]
		if sd.cur == 0 {
			continue
		}
		prev := sd.bars[sd.cur-1]
		alive := prev.Day.Equal(e.prevDay)
		if !alive && !held {
			continue
		}
		var today *DayBar
		if sd.cur < len(sd.bars) && sd.bars[sd.cur].Day.Equal(d) {
			today = &sd.bars[sd.cur]
		}
		if held && today == nil && e.delisted(sd, prev, d) {
			e.settleDelisted(sym, d)
			if !alive {
				continue
			}
		}
		ref := adj(prev.Adj)
		if today != nil {
			ref = adj(today.Adj)
		}
		from := sd.cur - e.cfg.HistoryBars
		if from < 0 {
			from = 0
		}
		bars := make([]rules.Bar, 0, sd.cur-from)
		for _, b := range sd.bars[from:sd.cur] {
			k := adj(b.Adj) / ref
			bars = append(bars, rules.Bar{Time: b.Day, Open: b.Open * k, High: b.High * k, Low: b.Low * k, Close: b.Close * k, Volume: b.Volume, Amount: b.Amount, Adj: k})
		}
		name, st := nameOn(sd.names, d)
		if name == "" {
			name = sym
		}
		base := prev.Close * adj(prev.Adj) / ref
		if today != nil && today.PreClose > 0 {
			base = today.PreClose
		}
		ratio, err := ashare.RatioOn(sym, st, d)
		if err != nil {
			return err
		}
		up, down := ashare.Limit(base, ratio)
		if e.newListing(sym, sd, d) || delistPeriodStart(sd.names, prev.Day, d) {
			up, down = 0, 0
		}
		e.view[sym] = &dayView{
			bars:  bars[:len(bars):len(bars)],
			name:  name,
			st:    st,
			alive: alive,
			up:    up,
			down:  down,
			today: today,
			adv20: rollingADV20(sd.bars[:sd.cur]),
			vol20: rollingVol20(bars),
		}
		if _, ok := e.last[sym]; !ok || !held {
			e.last[sym] = prev.Close
		}
		if today != nil {
			f0, f1 := adj(prev.Adj), adj(today.Adj)
			if math.Abs(f1/f0-1) > 0.01 && today.PreClose > 0 && math.Abs(today.PreClose-prev.Close) < ashare.Tick/2 {
				// 交易所前收等于昨收，说明今天没有除权，因子变化是数据问题（常见于因子未补采、停在默认值 1）。
				// 照单全收会凭空产生几倍的“除权入账”。
				e.warnOnce(sym + " " + dayKey(d) + " 复权因子跳变但交易所前收未变，按没有除权处理")
				f1 = f0
			}
			if math.Abs(f1-f0) > 1e-9*f0 {
				if h := e.hold[sym]; h != nil {
					e.exRights(sym, h, prev, f0/f1, d)
				}
				if o := e.pending[sym]; o != nil {
					o.rebase(f0 / f1)
				}
			}
		}
	}
	return nil
}

func adj(f float64) float64 {
	if f <= 0 {
		return 1
	}
	return f
}

// nameOn 返回 d 当天的名称和是否 ST。
func nameOn(spans []NameSpan, d time.Time) (string, bool) {
	for i := len(spans) - 1; i >= 0; i-- {
		s := spans[i]
		if !s.Start.After(d) && (s.End.IsZero() || !s.End.Before(d)) {
			return s.Name, strings.Contains(strings.ToUpper(s.Name), "ST")
		}
	}
	return "", false
}

// newListing 判断是否处于上市后不设涨跌幅的阶段，天数由板块和上市时的制度决定。
// 没有上市日期时，首根日线晚于整份数据的首日才认为是新股；首日就有数据的无从判断，按老股处理。
func (e *engine) newListing(sym string, sd *symData, d time.Time) bool {
	first := sd.bars[0].Day
	if !sd.listDate.IsZero() {
		first = Day(sd.listDate)
		if first.Before(e.firstDay) {
			return false
		}
	} else if !first.After(e.firstDay) {
		return false
	}
	free, err := ashare.NoLimitDaysOn(sym, first)
	if err != nil {
		return false
	}
	n := 0
	for i := sd.cur - 1; i >= 0 && n < free && !sd.bars[i].Day.Before(first); i-- {
		n++
	}
	return n < free
}

// delistPeriodStart 判断 d 是否退市整理期首日（名称当天才带“退”），这一天不设涨跌幅。
func delistPeriodStart(names []NameSpan, prev, d time.Time) bool {
	if !ashare.DelistFirstDayFree(d) {
		return false
	}
	now, _ := nameOn(names, d)
	was, _ := nameOn(names, prev)
	return was != "" && strings.Contains(now, "退") && !strings.Contains(was, "退")
}

// delisted 判断持仓股票是否已摘牌：摘牌日已到；没有摘牌日时，退市整理期名称（带“退”）且之后再无行情。
func (e *engine) delisted(sd *symData, prev DayBar, d time.Time) bool {
	if !sd.delist.IsZero() {
		return !d.Before(Day(sd.delist))
	}
	name, _ := nameOn(sd.names, prev.Day)
	return sd.cur == len(sd.bars) && strings.Contains(name, "退")
}

// settleDelisted 按 DelistRecovery 结清摘牌股票。摘牌后场内不能再卖，继续按最后价估值会一直虚增权益并占用仓位名额。
func (e *engine) settleDelisted(sym string, d time.Time) {
	h, pos := e.hold[sym], e.acct.Book.Position(sym)
	px := e.last[sym] * e.cfg.DelistRecovery
	amount := round2(float64(pos.Quantity) * px)
	e.acct.WriteOff(sym, amount)
	h.round.SellAmount += amount
	t := at(d, 9, 15)
	r := e.closeRound(sym, h, t, ReasonDelisted)
	e.trades = append(e.trades, Trade{
		Seq: len(e.trades) + 1, Symbol: sym, Side: SideDelist, Time: t,
		Price: round2(px), Qty: pos.Quantity, Amount: amount, Reason: ReasonDelisted, PnL: r.PnL, RoundID: r.ID,
	})
	delete(e.pending, sym)
	e.warnOnce(fmt.Sprintf("持仓期间有股票摘牌，按最后收盘价的 %.0f%% 结清", e.cfg.DelistRecovery*100))
}

// closeRound 结束一个持仓回合并返回它。
func (e *engine) closeRound(sym string, h *holding, t time.Time, reason string) Round {
	r := h.round
	r.CloseTime = t
	r.PnL = round2(r.SellAmount - r.BuyAmount - r.Fees + r.Income)
	if r.BuyAmount > 0 {
		r.Return = r.PnL / r.BuyAmount
	}
	r.HoldDays = e.dayIdx - r.openIdx
	r.ExitReason = reason
	e.rounds = append(e.rounds, *r)
	delete(e.hold, sym)
	return *r
}

// rebase 把隔夜委托的价位折到除权后的口径，否则 10 送 10 当天会拿 20 元的止损去比 10 元的现价。
func (o *order) rebase(k float64) {
	o.limit, o.stop, o.take = round2(o.limit*k), round2(o.stop*k), round2(o.take*k)
	o.decision *= k
}

// exRights 持仓跨除权日：按 q × 前收 × (1 − k) 记入现金，计入该回合盈亏；k 是除权前后因子之比。
// 止损、止盈、成本和最近价同时折到除权后的口径，否则次日会被当成暴跌触发止损。
func (e *engine) exRights(sym string, h *holding, prev DayBar, k float64, d time.Time) {
	h.stop, h.take = round2(h.stop*k), round2(h.take*k)
	h.costK *= k
	h.peak *= k
	e.last[sym] *= k
	pos := e.acct.Book.Position(sym)
	if pos.Quantity <= 0 {
		return
	}
	credit := math.Round(float64(pos.Quantity)*prev.Close*(1-k)*100) / 100
	e.acct.Credit(credit)
	h.round.Income += credit
	e.trades = append(e.trades, Trade{
		Seq: len(e.trades) + 1, Symbol: sym, Side: "dividend", Time: d.Add(9*time.Hour + 15*time.Minute),
		Qty: pos.Quantity, Amount: credit, Reason: "除权等值入账", RoundID: h.round.ID,
	})
}

func (e *engine) stageAt(t time.Time) rules.Stage {
	i := sort.Search(len(e.phases), func(i int) bool { return e.phases[i].AsOf.After(t) })
	if i == 0 {
		return rules.StageWarm
	}
	return rules.Stage(e.phases[i-1].Phase)
}

func (e *engine) snapshot(sym string, asOf time.Time, today *rules.Bar) rules.Snapshot {
	v := e.view[sym]
	var t *rules.Bar
	if today != nil {
		c := *today
		t = &c
	}
	return rules.Snapshot{
		Symbol: sym, Name: v.name, ST: v.st, Suspended: t == nil && !v.alive,
		ListDate: e.data[sym].listDate, AsOf: asOf,
		Bars: v.bars, Today: t, Stage: e.stageAt(asOf),
	}
}

func (e *engine) position(sym string) rules.Position {
	p := e.acct.Book.Position(sym)
	rp := rules.Position{Symbol: sym, Quantity: p.Quantity, Available: p.Available, AvgCost: p.AvgCost}
	if h := e.hold[sym]; h != nil {
		rp.AvgCost *= h.costK
		rp.StopLoss, rp.TakeProfit, rp.HoldDays = h.stop, h.take, e.dayIdx-h.openIdx
	}
	return rp
}

// exitContext 用回测能看到的数据构造实盘同款出口输入。取不到的字段一律留 nil，不拿 0 或收盘后的数据顶替：
// 盘中封单额、10 秒封单骤降、二封失败、30 秒急跌、事件半衰期在历史数据里没有，对应分支不会触发。
func (e *engine) exitContext(sym string, s rules.Snapshot) *rules.ExitContext {
	h := e.hold[sym]
	if h == nil || s.Today == nil {
		return nil
	}
	ctx := &rules.ExitContext{HasPartialSold: h.partialIdx == e.dayIdx}
	if s.Today.Volume > 0 && s.Today.Amount > 0 {
		// 均价落在当日高低点之外说明量额单位不一致，按没取到处理。
		if vwap := s.Today.Amount / float64(s.Today.Volume); vwap >= s.Today.Low*0.999 && vwap <= s.Today.High*1.001 {
			ctx.VWAP = &vwap
		}
	}
	// 买入当日的最高价可能出现在成交之前，只用现价；之后各日用当日至今的最高价。
	peak := math.Max(h.peak, s.Today.Close)
	if e.dayIdx > h.openIdx {
		peak = math.Max(peak, s.Today.High)
	}
	if peak > 0 {
		ctx.PeakPrice = &peak
	}
	v := e.view[sym]
	if v == nil {
		return ctx
	}
	if !v.brokenSince.IsZero() {
		mins := s.AsOf.Sub(v.brokenSince).Minutes()
		ctx.BrokenMinutes = &mins
	}
	if v.up > 0 && s.Today.Close >= v.up-ashare.Tick/2 {
		// 封单额只有收盘定稿值，盘中决策看不到。
		if r, ok := e.seals[sym+"|"+dayKey(e.today)]; ok && e.cfg.Freq == Freq1d {
			ctx.SealToFloatMV = &r
		} else {
			e.warnOnce("持仓封死涨停但没有当时的封单额，涨停锁仓豁免按缺失处理，仍会止盈或到期卖出；实盘有封单额时可能继续持有")
		}
	}
	return ctx
}

func (e *engine) slotsUsed() int {
	n := len(e.hold)
	for _, o := range e.pending {
		if o.side == rules.SideBuy {
			n++
		}
	}
	return n
}

func (e *engine) equityNow() float64 {
	v := e.acct.Cash
	for sym := range e.hold {
		v += float64(e.acct.Book.Position(sym).Quantity) * e.last[sym]
	}
	return v
}

type cand struct {
	sym   string
	score float64
}

// rank 对没持仓的股票做 Filter + Score，按分数降序、代码升序，取前 limit 个。
func (e *engine) rank(ctx context.Context, asOf time.Time, todayOf func(string) *rules.Bar, limit int) []cand {
	var out []cand
	for _, sym := range e.symbols {
		v := e.view[sym]
		if v == nil || (todayOf == nil && !v.alive) {
			continue
		}
		if _, held := e.hold[sym]; held {
			continue
		}
		var today *rules.Bar
		if todayOf != nil {
			if today = todayOf(sym); today == nil {
				continue
			}
		}
		s := e.snapshot(sym, asOf, today)
		if !e.strat.Filter(ctx, s) {
			continue
		}
		out = append(out, cand{sym: sym, score: e.strat.Score(ctx, s)})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].score != out[j].score {
			return out[i].score > out[j].score
		}
		return out[i].sym < out[j].sym
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (e *engine) heldSymbols() []string {
	out := make([]string, 0, len(e.hold))
	for sym := range e.hold {
		out = append(out, sym)
	}
	sort.Strings(out)
	return out
}

func at(d time.Time, hour, min int) time.Time {
	return time.Date(d.Year(), d.Month(), d.Day(), hour, min, 0, 0, tradecal.Shanghai())
}

func (e *engine) runMinutes(ctx context.Context, d time.Time) error {
	cands := e.rank(ctx, at(d, 9, 25), nil, e.cfg.MaxCandidates)
	watch := e.heldSymbols()
	for _, c := range cands {
		watch = append(watch, c.sym)
	}
	if len(watch) == 0 {
		return nil
	}
	sorted := append([]string(nil), watch...)
	sort.Strings(sorted)
	mins, err := e.src.MinuteBars(ctx, d, sorted)
	if err != nil {
		return err
	}
	e.hashMinutes(d, mins, sorted)
	var timeline []time.Time
	seen := map[int64]bool{}
	for _, sym := range sorted {
		for _, b := range mins[sym] {
			if k := b.Time.Unix(); !seen[k] {
				seen[k] = true
				timeline = append(timeline, b.Time)
			}
		}
	}
	sort.Slice(timeline, func(i, j int) bool { return timeline[i].Before(timeline[j]) })
	cur := map[string]int{}
	for _, t := range timeline {
		present := map[string]MinBar{}
		for _, sym := range sorted {
			bars, i := mins[sym], cur[sym]
			if i < len(bars) && bars[i].Time.Equal(t) {
				present[sym] = bars[i]
				cur[sym] = i + 1
			}
		}
		for _, o := range e.pendingInOrder() {
			if b, ok := present[o.symbol]; ok {
				e.execute(ctx, o, sim.Quote{Open: b.Open, High: b.High, Low: b.Low, Volume: b.Volume}, b.Time)
				delete(e.pending, o.symbol)
			}
		}
		for sym, b := range present {
			v := e.view[sym]
			if v == nil {
				continue
			}
			e.barsTotal++
			if v.agg == nil {
				v.agg = &rules.Bar{Time: d, Open: b.Open, High: b.High, Low: b.Low}
			}
			v.agg.High = math.Max(v.agg.High, b.High)
			v.agg.Low = math.Min(v.agg.Low, b.Low)
			v.agg.Close = b.Close
			switch sealed := v.up > 0 && b.Close >= v.up-ashare.Tick/2; {
			case sealed:
				v.wasSealed, v.brokenSince = true, time.Time{}
			case v.wasSealed && v.brokenSince.IsZero():
				v.brokenSince = b.Time
			}
			v.agg.Volume += b.Volume
			v.agg.Amount += b.Amount
			e.last[sym] = b.Close
		}
		asOf := t.Add(time.Minute)
		for _, sym := range watch {
			v := e.view[sym]
			if v == nil || v.agg == nil || e.pending[sym] != nil {
				continue
			}
			e.decide(ctx, sym, e.snapshot(sym, asOf, v.agg))
		}
	}
	for sym := range e.pending {
		e.rejects["收盘作废"]++
		delete(e.pending, sym)
	}
	return nil
}

// decide 为一只股票生成至多一张委托：持仓且可卖时问 ExitPlan，没持仓且有空位时问 EntryPlan。
func (e *engine) decide(ctx context.Context, sym string, s rules.Snapshot) {
	if _, held := e.hold[sym]; held {
		pos := e.position(sym)
		if pos.Available <= 0 {
			return
		}
		pos.Exit = e.exitContext(sym, s)
		plan, ok := e.strat.ExitPlan(ctx, s, pos)
		if !ok || plan.Side != rules.SideSell {
			return
		}
		qty := pos.Available
		if plan.Shares > 0 && plan.Shares < qty {
			qty = plan.Shares
		}
		if ok, _ := ashare.CanSell(sym, pos.Available, qty); !ok {
			qty = pos.Available
		}
		e.place(&order{symbol: sym, side: rules.SideSell, qty: qty, limit: plan.Price, reason: exitReason(plan), exitKind: plan.ExitKind, snapshot: s})
		return
	}
	if e.slotsUsed() >= e.cfg.MaxPositions {
		return
	}
	plan, ok := e.strat.EntryPlan(ctx, s)
	if !ok || plan.Side != rules.SideBuy {
		return
	}
	ref := plan.Price
	if ref <= 0 {
		ref = s.Last()
	}
	if ref <= 0 {
		return
	}
	o := &order{symbol: sym, side: rules.SideBuy, limit: plan.Price, reason: plan.Reason, snapshot: s}
	if p, ok := e.strat.(Pricer); ok {
		limit, stop, take, err := p.BuyLevels(s, ref)
		if err != nil {
			e.rejects["价位无效"]++
			return
		}
		o.limit, o.stop, o.take = limit, stop, take
	}
	qty := plan.Shares
	if qty <= 0 {
		qty = int(e.equityNow() * e.cfg.PositionPct / ref)
	}
	qty, _ = ashare.RoundBuy(sym, qty)
	if qty <= 0 {
		e.rejects["仓位不足一手"]++
		return
	}
	o.qty = qty
	e.place(o)
}

func (e *engine) place(o *order) {
	o.seq, o.decision = len(e.orders), o.snapshot.Last()
	e.pending[o.symbol] = o
	e.orders = append(e.orders, OrderLog{Time: o.snapshot.AsOf, Symbol: o.symbol, Side: o.side, Qty: o.qty, Limit: o.limit, Reason: o.reason})
}

// pendingInOrder 返回待撮合委托：先卖后买，买单按决策先后（同一时刻即分数从高到低）。
// 按代码排序会让 000 开头的低分股先占用现金。
func (e *engine) pendingInOrder() []*order {
	out := make([]*order, 0, len(e.pending))
	for _, o := range e.pending {
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool {
		if si, sj := out[i].side == rules.SideSell, out[j].side == rules.SideSell; si != sj {
			return si
		}
		return out[i].seq < out[j].seq
	})
	return out
}

func exitReason(p rules.Plan) string {
	if p.Reason != "" {
		return p.Reason
	}
	return p.ExitKind
}

func (e *engine) execute(ctx context.Context, o *order, q sim.Quote, t time.Time) {
	v := e.view[o.symbol]
	if v == nil {
		e.rejects["停牌或无成交"]++
		return
	}
	q.LimitUp, q.LimitDown = v.up, v.down
	side := brokerif.Buy
	if o.side == rules.SideSell {
		side = brokerif.Sell
	}
	rule := e.rule
	if e.cfg.QueueFill != nil {
		qf := *e.cfg.QueueFill
		if qf.Seed == 0 {
			qf.Seed = e.cfg.Seed
		}
		// 每只股票每天每个方向只抽一次签。策略被拒后下一分钟会重新下单，若按分钟重抽，
		// 5% 的排队概率一小时后就成了 95%。
		qf.DayKey = dayKey(t)
		rule.QueueFill = &qf
	}
	if e.cfg.Impact != nil {
		imp := *e.cfg.Impact
		if imp.ADVYuan <= 0 && v.adv20 > 0 {
			imp.ADVYuan = v.adv20
		}
		if imp.DailyVol <= 0 && v.vol20 > 0 {
			imp.DailyVol = v.vol20
		}
		rule.Impact = &imp
	}

	decisionPx := o.decision
	if decisionPx <= 0 {
		decisionPx = q.Open
	}
	closePx := q.Open
	if v.today != nil && v.today.Close > 0 {
		closePx = v.today.Close
	}
	var advPtr *float64
	if v.adv20 > 0 {
		a := v.adv20
		advPtr = &a
	}
	var barVolPtr *int64
	if q.Volume > 0 {
		bv := q.Volume
		barVolPtr = &bv
	}

	pos := e.acct.Book.Position(o.symbol)
	f := sim.Match(o.symbol, side, o.qty, pos.Available, o.limit, q, rule)
	if f.Qty == 0 {
		e.rejects[f.Reason]++
		if decisionPx > 0 && closePx > 0 && o.qty > 0 {
			e.tcaOrders = append(e.tcaOrders, TCAOrder{
				Symbol:        o.symbol,
				Side:          o.side,
				TargetQty:     o.qty,
				FilledQty:     0,
				DecisionPrice: decisionPx,
				ArrivalPrice:  q.Open,
				ClosePrice:    closePx,
				ExplicitFees:  0,
				ADVYuan:       advPtr,
				BarVolume:     barVolPtr,
			})
		}
		return
	}
	e.oid++
	id := fmt.Sprintf("bt-%d", e.oid)
	if side == brokerif.Buy {
		n := e.acct.Affordable(o.symbol, f.Qty, f.Price)
		if n == 0 {
			e.rejects["资金不足"]++
			return
		}
		ex, err := e.acct.Buy(ctx, id, o.symbol, n, f.Price)
		if err != nil {
			e.rejects["资金不足"]++
			return
		}
		h := e.hold[o.symbol]
		if h == nil {
			e.roundSeq++
			h = &holding{costK: 1, partialIdx: -1, openIdx: e.dayIdx, stop: o.stop, take: o.take, round: &Round{ID: e.roundSeq, Symbol: o.symbol, OpenTime: t, openIdx: e.dayIdx}}
			e.hold[o.symbol] = h
		}
		h.peak = math.Max(h.peak, ex.Price)
		h.round.BuyAmount += ex.Amount
		h.round.Fees += ex.Fee
		e.trades = append(e.trades, Trade{
			Seq: len(e.trades) + 1, Symbol: o.symbol, Side: rules.SideBuy, Time: t,
			Price: ex.Price, Qty: ex.Qty, Amount: ex.Amount, Fee: ex.Fee, Reason: o.reason, RoundID: h.round.ID,
			ArrivalPrice: q.Open, ImpactBps: f.ImpactBps,
		})
		e.tcaOrders = append(e.tcaOrders, TCAOrder{
			Symbol:        o.symbol,
			Side:          rules.SideBuy,
			TargetQty:     o.qty,
			FilledQty:     ex.Qty,
			DecisionPrice: decisionPx,
			ArrivalPrice:  q.Open,
			AvgExecPrice:  ex.Price,
			ClosePrice:    closePx,
			ExplicitFees:  ex.Fee,
			ADVYuan:       advPtr,
			BarVolume:     barVolPtr,
		})
		e.last[o.symbol] = ex.Price
		return
	}
	ex, err := e.acct.Sell(ctx, id, o.symbol, f.Qty, f.Price)
	if err != nil {
		e.rejects["不可卖"]++
		return
	}
	h := e.hold[o.symbol]
	if o.exitKind == rules.ExitBrokenBoardPartial || o.exitKind == rules.ExitAuctionHighBreak {
		h.partialIdx = e.dayIdx
	}
	h.round.SellAmount += ex.Amount
	h.round.Fees += ex.Fee
	tr := Trade{
		Seq: len(e.trades) + 1, Symbol: o.symbol, Side: rules.SideSell, Time: t,
		Price: ex.Price, Qty: ex.Qty, Amount: ex.Amount, Fee: ex.Fee, Reason: o.reason, RoundID: h.round.ID,
		ArrivalPrice: q.Open, ImpactBps: f.ImpactBps,
	}
	e.tcaOrders = append(e.tcaOrders, TCAOrder{
		Symbol:        o.symbol,
		Side:          rules.SideSell,
		TargetQty:     o.qty,
		FilledQty:     ex.Qty,
		DecisionPrice: decisionPx,
		ArrivalPrice:  q.Open,
		AvgExecPrice:  ex.Price,
		ClosePrice:    closePx,
		ExplicitFees:  ex.Fee,
		ADVYuan:       advPtr,
		BarVolume:     barVolPtr,
	})
	if e.acct.Book.Position(o.symbol).Quantity == 0 {
		tr.PnL = e.closeRound(o.symbol, h, t, o.reason).PnL
	}
	e.trades = append(e.trades, tr)
	e.last[o.symbol] = ex.Price
}

// rollingADV20 计算截至前一交易日（不含当日，严守无前瞻）的近 20 日日均成交额（元）。
func rollingADV20(bars []DayBar) float64 {
	n := len(bars)
	if n == 0 {
		return 0
	}
	start := n - 20
	if start < 0 {
		start = 0
	}
	sum, cnt := 0.0, 0
	for _, b := range bars[start:] {
		amt := b.Amount
		if amt <= 0 && b.Close > 0 && b.Volume > 0 {
			amt = b.Close * float64(b.Volume)
		}
		if amt > 0 {
			sum += amt
			cnt++
		}
	}
	if cnt == 0 {
		return 0
	}
	return sum / float64(cnt)
}

// rollingVol20 计算复权日线近 20 个收益率的样本标准差 sigma_20d。
func rollingVol20(bars []rules.Bar) float64 {
	n := len(bars)
	if n < 3 {
		return 0
	}
	start := n - 21
	if start < 0 {
		start = 0
	}
	rets := make([]float64, 0, n-start-1)
	for i := start + 1; i < n; i++ {
		if bars[i-1].Close > 0 && bars[i].Close > 0 {
			rets = append(rets, bars[i].Close/bars[i-1].Close-1)
		}
	}
	if len(rets) < 2 {
		return 0
	}
	_, sd := meanStd(rets)
	return sd
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// fillDaily 日线回测：用当日日线撮合前一交易日收盘生成的委托，开盘价成交。
func (e *engine) fillDaily(ctx context.Context, d time.Time) {
	for _, o := range e.pendingInOrder() {
		sym := o.symbol
		delete(e.pending, sym)
		v := e.view[sym]
		if v == nil || v.today == nil {
			e.rejects["停牌或无成交"]++
			continue
		}
		b := v.today
		e.execute(ctx, o, sim.Quote{Open: b.Open, High: b.High, Low: b.Low, Volume: b.Volume}, at(d, 9, 30))
	}
}

// signalDaily 日线回测：15:00 用含当日的数据生成委托，下一交易日开盘撮合。
// 调用前已 RollDay，因此当日买入的股数在下一交易日开盘时可卖。
func (e *engine) signalDaily(ctx context.Context, d time.Time) {
	asOf := at(d, 15, 0)
	todayOf := func(sym string) *rules.Bar {
		v := e.view[sym]
		if v == nil || v.today == nil {
			return nil
		}
		b := v.today
		return &rules.Bar{Time: d, Open: b.Open, High: b.High, Low: b.Low, Close: b.Close, Volume: b.Volume, Amount: b.Amount}
	}
	for _, sym := range e.heldSymbols() {
		if t := todayOf(sym); t != nil {
			e.decide(ctx, sym, e.snapshot(sym, asOf, t))
		}
	}
	for _, c := range e.rank(ctx, asOf, todayOf, 0) {
		if e.slotsUsed() >= e.cfg.MaxPositions {
			break
		}
		e.decide(ctx, c.sym, e.snapshot(c.sym, asOf, todayOf(c.sym)))
	}
}

// closeDay 按不复权收盘价估值，记权益点，然后进入下一交易日的 T+1 状态。
func (e *engine) closeDay(d time.Time) {
	for sym, v := range e.view {
		if v.today != nil {
			e.last[sym] = v.today.Close
			if h := e.hold[sym]; h != nil {
				h.peak = math.Max(h.peak, v.today.Close)
				if e.dayIdx > h.openIdx {
					h.peak = math.Max(h.peak, v.today.High)
				}
			}
			if e.cfg.Freq == Freq1d {
				e.barsTotal++
			}
		}
	}
	e.equity = append(e.equity, EquityPoint{Day: d, Equity: round2(e.equityNow()), Cash: round2(e.acct.Cash)})
	e.acct.Book.RollDay()
}

func (e *engine) result() *Result {
	res := &Result{
		Config:     e.cfg,
		Orders:     e.orders,
		Trades:     e.trades,
		Rounds:     e.rounds,
		RejectWhy:  e.rejects,
		Equity:     e.equity,
		Warnings:   e.warn,
		DataHash:   hex.EncodeToString(e.data0.Sum(nil)),
		DataCutoff: e.cutoff,
		TCAOrders:  e.tcaOrders,
		BarsTotal:  e.barsTotal,
	}
	for _, n := range e.rejects {
		res.Rejects += n
	}
	e.fillBenchmark(res.Equity)
	for _, sym := range e.heldSymbols() {
		p, h := e.acct.Book.Position(sym), e.hold[sym]
		stale := e.staleDays(sym)
		if stale > 0 {
			e.warnOnce(fmt.Sprintf("%s 期末已 %d 个交易日无行情，仍按最后价 %.2f 估值", sym, stale, e.last[sym]))
		}
		res.Open = append(res.Open, OpenPosition{
			StaleDays: stale,
			Symbol:    sym, Qty: p.Quantity, AvgCost: p.AvgCost * h.costK, Last: e.last[sym],
			Value: round2(float64(p.Quantity) * e.last[sym]), HoldDays: e.dayIdx - h.openIdx,
		})
	}
	res.Warnings = e.warn
	res.FillsHash = FillsHash(e.trades)
	return res
}

// staleDays 是区间末尾连续没有行情的交易日数。
func (e *engine) staleDays(sym string) int {
	bars := e.data[sym].bars
	last := bars[len(bars)-1].Day
	n := 0
	for i := len(e.days) - 1; i >= 0 && e.days[i].After(last); i-- {
		n++
	}
	return n
}

// fillBenchmark 把基准收盘价按首个交易日的前收归一到初始资金。基准缺某日时沿用上一日。
func (e *engine) fillBenchmark(eq []EquityPoint) {
	if len(e.bench) == 0 || len(eq) == 0 {
		return
	}
	closes := make(map[string]float64, len(e.bench))
	base := 0.0
	for _, b := range e.bench {
		closes[dayKey(b.Day)] = b.Close
		if b.Day.Before(eq[0].Day) {
			base = b.Close
		} else if base == 0 {
			base = b.Open
		}
	}
	if base <= 0 {
		return
	}
	last := base
	for i := range eq {
		if c, ok := closes[dayKey(eq[i].Day)]; ok {
			last = c
		}
		eq[i].Benchmark = round2(e.cfg.InitialCash * last / base)
	}
}

// FillsHash 是成交明细的指纹。重跑时数据哈希相同，它也必须相同。
func FillsHash(trades []Trade) string {
	h := sha256.New()
	for _, t := range trades {
		fmt.Fprintf(h, "%d|%s|%s|%d|%.4f|%d|%.4f|%.4f|%s\n", t.Seq, t.Symbol, t.Side, t.Time.Unix(), t.Price, t.Qty, t.Amount, t.Fee, t.Reason)
	}
	return hex.EncodeToString(h.Sum(nil))
}
