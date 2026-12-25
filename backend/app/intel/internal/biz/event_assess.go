package biz

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"server/pkg/impact"
	"server/pkg/tradecal"
)

// 本文件把 pkg/impact 接到情报流程：用库里的事件、关联和日线估系数，再给单条事件出结论。
// 行情不够时照实输出「先验、无幅度」，不拿 0–100 的展示分顶替。

// HistoricalEvent 是一条可用于估计的历史公司事件。
type HistoricalEvent struct {
	ProfileID    int
	TaxonomyCode string
	EventType    string
	Symbol       string
	Direction    int8
	AvailableAt  time.Time // 市场最早能知道的时刻
}

// EventHistoryStore 提供估计系数要用的历史数据。所有方法都不得返回 until 之后的内容。
type EventHistoryStore interface {
	ListHistoricalEvents(ctx context.Context, taxonomyPrefix string, since, until time.Time, limit int) ([]HistoricalEvent, error)
	LoadDailyBars(ctx context.Context, symbols []string, from, until time.Time) (map[string][]impact.Bar, error)
	LoadMarketDays(ctx context.Context, from, until time.Time) ([]impact.MarketDay, error)
	// ClusterEventTypes 返回簇的事件类型。
	ClusterEventTypes(ctx context.Context, clusterIDs []int) (map[int]string, error)
	// UpcomingUnlockRatio 返回 (from, until] 内解禁占流通的比例（小数）；没有记录返回 nil。
	UpcomingUnlockRatio(ctx context.Context, symbol string, from, until time.Time) (*float64, error)
}

const (
	historyYears     = 3
	historyMaxEvents = 1200
	historyTTL       = 6 * time.Hour
	historyTimeout   = 3 * time.Minute
	historyRetry     = 5 * time.Minute
	barChunk         = 60
	// 估计窗 250 个交易日约合 380 个自然日。
	estLookback = 380 * 24 * time.Hour
	// 双边成本：佣金、印花税与滑点，用于和预计影响比较。
	impactCostBP = 20
)

var impactHorizons = []int{1, 5, 10, 20}

// coefSet 是一组按窗口分开的系数树与半衰期。
type coefSet struct {
	explain map[int]*impact.Tree // 含跳空
	act     map[int]*impact.Tree // 可成交
	decay   map[string]*impact.DecayFit
}

func newCoefSet() coefSet {
	return coefSet{explain: map[int]*impact.Tree{}, act: map[int]*impact.Tree{}, decay: map[string]*impact.DecayFit{}}
}

// impactSnapshot 是某一天能算出的全部系数。公司事件的系数对个股，其余大类的系数对沪深 300，sector 另存行业口径。
type impactSnapshot struct {
	coefSet
	sector    coefSet
	category  string
	builtAt   time.Time
	samples   []EventStudySample
	taxOf     map[int]string // profile → 类别
	version   string
	trainTo   time.Time
	used      int
	skipped   map[string]int // 没用上的样本与原因
	indexVol  float64        // 沪深 300 日波动，小数；0 表示不知道
	sectorVol map[string]float64
	returns   []AbnormalReturn
}

// impactCache 按「大类 + 日期」缓存。估计要读几万行日线，放在后台做，请求不等它。
type impactCache struct {
	mu      sync.Mutex
	items   map[string]*impactSnapshot
	running map[string]bool
	failed  map[string]time.Time // 上次失败的时间，避免每个请求都重试
	sync    bool                 // 测试用：在请求里同步计算
}

func (u *Usecase) historyStore() EventHistoryStore {
	s, _ := u.repo.(EventHistoryStore)
	return s
}

// impactCategories 是会估系数的大类。
var impactCategories = []string{"CORP", "MACRO", "GEO", "POLICY", "COMMODITY", "INDUSTRY", "MARKET"}

// trainUntil 返回 asOf 当天可用的训练截止时刻（不含）。同一天内不同时刻共用快照，只用到上一个交易日收盘；
// 休市日沿用最近一个交易日的截止点，周末不必重算。
func trainUntil(asOf time.Time) time.Time {
	d := dayStart(asOf)
	for i := 0; i < 30 && !isTradingDay(d.AddDate(0, 0, -1)); i++ {
		d = d.AddDate(0, 0, -1)
	}
	return d
}

func snapshotKey(category string, until time.Time) string {
	return category + "|" + until.Format("20060102")
}

// impactFor 取快照。还没算好时返回 nil 和 pending=true，并在后台启动计算。
func (u *Usecase) impactFor(category string, asOf time.Time) (snap *impactSnapshot, pending bool) {
	store := u.historyStore()
	if store == nil || category == "" {
		return nil, false
	}
	if _, ok := store.(ImpactLabStore); !ok && category != "CORP" {
		return nil, false
	}
	asOf = asOf.In(tradecal.Shanghai())
	until := trainUntil(asOf)
	key := snapshotKey(category, until)
	c := &u.impact
	c.mu.Lock()
	if c.items == nil {
		c.items, c.running, c.failed = map[string]*impactSnapshot{}, map[string]bool{}, map[string]time.Time{}
	}
	// 收盘后任务已经用当天收盘重估过，晚上直接用新系数。
	if asOf.Hour() >= 15 && isTradingDay(asOf) {
		if s := c.items[snapshotKey(category, dayStart(asOf).AddDate(0, 0, 1))]; s != nil {
			c.mu.Unlock()
			return s, false
		}
	}
	snap = c.items[key]
	fresh := snap != nil && u.Now().Sub(snap.builtAt) < historyTTL
	backoff := u.Now().Sub(c.failed[key]) < historyRetry
	if fresh || c.running[key] || backoff {
		c.mu.Unlock()
		return snap, snap == nil
	}
	c.running[key] = true
	c.mu.Unlock()

	build := func() {
		ctx, cancel := context.WithTimeout(context.Background(), historyTimeout)
		defer cancel()
		got, err := buildImpactSnapshot(ctx, store, category, until)
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.running, key)
		if err != nil {
			c.failed[key] = u.Now()
			u.log.Warnf("impact coefficients not refreshed: category=%s as_of=%s err=%v", category, until.Format("2006-01-02"), err)
			return
		}
		got.builtAt = u.Now()
		if len(c.items) > 64 { // 回看历史会产生很多键，超过就整体丢弃重算
			c.items = map[string]*impactSnapshot{}
		}
		c.items[key] = got
	}
	if c.sync {
		build()
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.items[key], c.items[key] == nil
	}
	go build()
	return snap, snap == nil
}

func eventPath(taxonomy, eventType string) []string {
	tax, ok := LookupTaxonomy(taxonomy)
	if !ok || tax.Code == TaxonomyUnclassified {
		return []string{TaxonomyUnclassified}
	}
	path := []string{tax.Category, tax.Code}
	if tax.Category == "CORP" && eventType != "" {
		path = append(path, eventType)
	}
	return path
}

func newSnapshot(category string, until time.Time) *impactSnapshot {
	return &impactSnapshot{
		coefSet: newCoefSet(), sector: newCoefSet(), category: category, taxOf: map[int]string{}, skipped: map[string]int{},
		sectorVol: map[string]float64{}, version: "local-" + until.Format("20060102"), trainTo: until,
	}
}

func buildImpactSnapshot(ctx context.Context, store EventHistoryStore, category string, until time.Time) (*impactSnapshot, error) {
	if category != "CORP" {
		return buildTopicSnapshot(ctx, store, category, until)
	}
	snap := newSnapshot(category, until)
	events, err := store.ListHistoricalEvents(ctx, category+"_", until.AddDate(-historyYears, 0, 0), until, historyMaxEvents)
	if err != nil {
		return nil, err
	}
	events = dropConfounded(events, snap.skipped)
	if len(events) == 0 {
		return snap, nil
	}
	first := events[0].AvailableAt
	symbols, seen := []string{}, map[string]bool{}
	for _, e := range events {
		if e.AvailableAt.Before(first) {
			first = e.AvailableAt
		}
		if !seen[e.Symbol] {
			seen[e.Symbol] = true
			symbols = append(symbols, e.Symbol)
		}
	}
	market, err := store.LoadMarketDays(ctx, first.Add(-estLookback), until)
	if err != nil {
		return nil, err
	}
	bars := map[string][]impact.Bar{}
	for lo := 0; lo < len(symbols); lo += barChunk {
		part, err := store.LoadDailyBars(ctx, symbols[lo:min(lo+barChunk, len(symbols))], first.Add(-estLookback), until)
		if err != nil {
			return nil, err
		}
		for k, v := range part {
			bars[k] = v
		}
	}
	items := make([]studyItem, 0, len(events))
	for _, e := range events {
		items = append(items, studyItem{ev: e, path: eventPath(e.TaxonomyCode, e.EventType), bars: bars[e.Symbol]})
	}
	snap.estimate(&snap.coefSet, items, market, false)
	return snap, nil
}

// studyItem 是一次待研究的「事件 × 标的」。
type studyItem struct {
	ev   HistoricalEvent
	path []string
	bars []impact.Bar
}

// estimate 对每条样本做事件研究，再估系数树与半衰期。
// nonOverlap 用于标的相同的样本（指数、行业）：窗口互相重叠的事件共用同一段行情，不去掉就会把一次涨跌数成很多次。
func (snap *impactSnapshot) estimate(set *coefSet, items []studyItem, market []impact.MarketDay, nonOverlap bool) {
	cfg := impact.DefaultStudyConfig()
	cfg.Horizons = impactHorizons
	cfg.RoundTripCost = 0 // 成本在决策时统一比较，不混进系数
	pos := make(map[string]int, len(market))
	for i, d := range market {
		pos[d.Date.Format("20060102")] = i
	}
	lastAt := map[string]int{}
	explain, act := map[int][]impact.Obs{}, map[int][]impact.Obs{}
	type curve struct {
		res []impact.StudyResult
		dir []float64
	}
	curves := map[string]*curve{}
	for _, it := range items {
		e, path := it.ev, it.path
		at := e.AvailableAt.In(tradecal.Shanghai())
		r := impact.Study(impact.EventInput{AvailableAt: at, Side: e.Direction}, it.bars, market, cfg)
		if r.Status != impact.StatusOK {
			snap.skipped[r.Status]++
			continue
		}
		snap.used++
		s := EventStudySample{ProfileID: e.ProfileID, EventAt: e.AvailableAt, Direction: e.Direction}
		snap.taxOf[e.ProfileID] = e.TaxonomyCode
		day0 := pos[r.Day0.Format("20060102")]
		for _, h := range impactHorizons {
			w, _ := r.Window(h)
			row := AbnormalReturn{
				ProfileID: e.ProfileID, Symbol: e.Symbol, Horizon: h, TaxonomyCode: e.TaxonomyCode, EventType: e.EventType, Direction: e.Direction,
				AvailableAt: e.AvailableAt, Day0: r.Day0, CarEvent: w.Event, CarTradable: w.Tradable, EventStatus: w.EventStatus, TradableStatus: w.TradableStatus,
				Benchmark: r.Benchmark, Degraded: r.Degraded, Beta: r.Beta, Sigma: r.Sigma, EstDays: r.EstDays,
			}
			if !r.EntryDate.IsZero() {
				d := r.EntryDate
				row.EntryDate = &d
			}
			snap.returns = append(snap.returns, row)
			if nonOverlap && w.EventStatus != impact.StatusNotMature {
				k := fmt.Sprintf("%s|%d", strings.Join(path, "|"), h)
				if prev, ok := lastAt[k]; ok && day0 < prev+h {
					snap.skipped["overlap"]++
					continue
				}
				lastAt[k] = day0
			}
			o := impact.Obs{
				EventID: fmt.Sprint(e.ProfileID), Date: r.Day0.Format("2006-01-02"), Path: path, Surprise: float64(e.Direction),
				Sigma: r.Sigma * math.Sqrt(float64(h)), AgeYears: snap.trainTo.Sub(e.AvailableAt).Hours() / 24 / 365,
			}
			if w.Event != nil {
				o.Return = *w.Event
				explain[h] = append(explain[h], o)
				switch h {
				case 1:
					s.CarT1 = w.Event
				case 5:
					s.CarT5 = w.Event
				case 20:
					s.CarT20 = w.Event
				}
			} else {
				snap.skipped[w.EventStatus]++
			}
			if w.Tradable != nil {
				o.Return = *w.Tradable
				act[h] = append(act[h], o)
			}
		}
		if !nonOverlap {
			snap.samples = append(snap.samples, s)
		}
		for l := 2; l <= len(path); l++ {
			k := strings.Join(path[:l], "|")
			if curves[k] == nil {
				curves[k] = &curve{}
			}
			curves[k].res = append(curves[k].res, r)
			curves[k].dir = append(curves[k].dir, float64(e.Direction))
		}
	}
	for _, h := range impactHorizons {
		set.explain[h] = impact.EstimateTree(explain[h], impact.DefaultTreeConfig(h))
		set.act[h] = impact.EstimateTree(act[h], impact.DefaultTreeConfig(h))
	}
	for k, c := range curves {
		dates := map[string]bool{}
		for _, r := range c.res {
			dates[r.Day0.Format("2006-01-02")] = true
		}
		if len(dates) < 30 {
			continue
		}
		f := impact.FitDecay(impact.MeanDaily(c.res, c.dir, 20), len(dates))
		if f.HalfLife != nil || f.Lo != nil {
			set.decay[k] = &f
		}
	}
}

// dropConfounded 去掉互相污染的样本：同一只股票 5 天内的同类事件只留第一条，
// 不同类事件挤在 5 天内时分不清是谁的影响，全部不用。
func dropConfounded(events []HistoricalEvent, skipped map[string]int) []HistoricalEvent {
	const gap = 5 * 24 * time.Hour
	sort.SliceStable(events, func(i, j int) bool {
		if events[i].Symbol != events[j].Symbol {
			return events[i].Symbol < events[j].Symbol
		}
		return events[i].AvailableAt.Before(events[j].AvailableAt)
	})
	kind := func(e HistoricalEvent) string {
		return e.TaxonomyCode + "|" + e.EventType + "|" + fmt.Sprint(e.Direction)
	}
	out := make([]HistoricalEvent, 0, len(events))
	for i := 0; i < len(events); {
		j := i + 1
		mixed := false
		for j < len(events) && events[j].Symbol == events[i].Symbol && events[j].AvailableAt.Sub(events[j-1].AvailableAt) <= gap {
			mixed = mixed || kind(events[j]) != kind(events[i])
			j++
		}
		switch {
		case mixed:
			skipped[impact.StatusConfounded] += j - i
		default:
			skipped["repeat"] += j - i - 1
			out = append(out, events[i])
		}
		i = j
	}
	return out
}

// hardRiskEvent 判断是否属于立案、处罚、退市这类默认禁买的事件。
func hardRiskEvent(taxonomy, eventType string) bool {
	return eventType != EventRiskRelief && (taxonomy == "CORP_COMPLIANCE_RISK" || eventType == EventPenalty || eventType == EventDelistingRisk)
}

// assessProfile 给一条事件出完整结论。任何数据取不到都降级为「先验、无幅度」，不影响画像本身。
func (u *Usecase) assessProfile(ctx context.Context, prof *EventImpactProfile, eventType string, links []string, holding bool, data *subjectData, asOf time.Time) *impact.Assessment {
	return u.assessWith(ctx, prof, eventType, links, holding, data, asOf, false)
}

// assessWith 同上。forecast 为真时单次走势的区间只按窗口剩下的交易日算，与对账口径一致。
func (u *Usecase) assessWith(ctx context.Context, prof *EventImpactProfile, eventType string, links []string, holding bool, data *subjectData, asOf time.Time, forecast bool) *impact.Assessment {
	path := eventPath(prof.TaxonomyCode, eventType)
	in := impact.AssessInput{
		EventID: fmt.Sprint(prof.ID), Path: path, TypeName: prof.TaxonomyName, Scope: prof.Scope, Direction: prof.Direction,
		Quality: prof.CredibilityWt, Official: prof.CredibilityTier == CredibilityT1, Rumor: prof.CredibilityTier == CredibilityT4,
		Novelty: 1, CostBP: impactCostBP, Holding: holding, HardRisk: hardRiskEvent(prof.TaxonomyCode, eventType),
		Elapsed: MarketElapsed(prof.CreatedAt, asOf).Hours() / 24,
	}
	if prof.NoveltyScore != nil {
		in.Novelty = clamp(*prof.NoveltyScore/100, 0, 1)
	}
	if prof.SurpriseScore != nil {
		in.Surprise = prof.SurpriseScore
	}
	in.Horizon = nearestHorizon(impact.LookupPrior(path).Horizon)
	if forecast {
		in.NoiseDays = max(1, remainingDays(prof.CreatedAt, asOf, in.Horizon))
	}
	if u.Now().Sub(asOf) < 24*time.Hour { // 回看历史时不能用后来的对账成绩
		in.Calibration = u.calibrationFor(ctx, path)
	}
	snap, pending := u.impactFor(prof.TaxonomyCategory, asOf)
	if snap != nil && prof.TaxonomyCategory != "CORP" {
		in.DailyVol = snap.indexVol
	}
	// 行业级事件对沪深 300 的平均影响不能当成行业的影响，整体幅度留空，逐行业另给。
	wide := prof.Scope == ScopeMarket || prof.Scope == ScopeGlobal
	if snap != nil && (prof.TaxonomyCategory == "CORP" || wide) {
		in.Explain, in.Act = snap.explain[in.Horizon], snap.act[in.Horizon]
		for l := len(path); l >= 2; l-- {
			if d := snap.decay[strings.Join(path[:l], "|")]; d != nil {
				in.Decay = d
				break
			}
		}
	}
	for _, sym := range links {
		// 只点名一只股票时，它就是主体；同时提到多只时分不清主次，只列出、不给幅度。
		t := impact.Target{Kind: "stock", Code: sym, Name: sym, Path: "公告或新闻直接点名", Exposure: 1, Verified: len(links) == 1}
		if prof.Direction != nil && t.Verified {
			t.Direction = *prof.Direction
		}
		in.Targets = append(in.Targets, t)
	}
	for i, h := range prof.Propagations {
		if i >= 12 {
			break
		}
		in.Targets = append(in.Targets, impact.Target{Kind: h.TargetType, Code: h.TargetKey, Name: h.TargetName, Direction: h.Direction, Path: pathText(h), Exposure: 0})
	}
	if len(links) == 1 {
		if data == nil {
			data = u.loadSubject(ctx, links[0], prof.CreatedAt, asOf)
		}
		data.fill(&in, prof.CreatedAt)
	}
	a := impact.Assess(in)
	if snap != nil && prof.TaxonomyCategory != "CORP" {
		u.assessSectors(&a, in, snap)
	}
	if pending {
		a.Missing = append(a.Missing, "历史系数正在后台计算，稍后刷新")
	}
	return &a
}

// subjectData 是一只主体股票的行情与解禁，同一只持仓的多条事件共用，不重复查库。
type subjectData struct {
	bars   []impact.Bar
	market []impact.MarketDay
	unlock *float64
}

// loadSubject 读 earliest 事件所需的估计窗到 asOf 的行情。取不到就返回空数据，由结论标明缺什么。
func (u *Usecase) loadSubject(ctx context.Context, sym string, earliest, asOf time.Time) *subjectData {
	d := &subjectData{}
	store := u.historyStore()
	if store == nil {
		return d
	}
	if r, err := store.UpcomingUnlockRatio(ctx, sym, asOf, asOf.AddDate(0, 0, 14)); err == nil {
		d.unlock = r
	}
	from := earliest.Add(-estLookback)
	bars, err := store.LoadDailyBars(ctx, []string{sym}, from, asOf)
	if err != nil || len(bars[sym]) == 0 {
		return d
	}
	market, err := store.LoadMarketDays(ctx, from, asOf)
	if err != nil {
		return d
	}
	d.bars, d.market = bars[sym], market
	return d
}

// fill 补个股波动、已兑现幅度和近期解禁。
func (d *subjectData) fill(in *impact.AssessInput, at time.Time) {
	in.UnlockRatio = d.unlock
	if len(d.bars) == 0 || len(d.market) == 0 {
		return
	}
	r := impact.Study(impact.EventInput{AvailableAt: at.In(tradecal.Shanghai()), Side: 1}, d.bars, d.market, impact.DefaultStudyConfig())
	switch r.Status {
	case impact.StatusNotMature:
		// 公开之后还没开过盘，才能说一点没兑现；已经开盘但日线没收，就是不知道。
		if in.Elapsed == 0 {
			in.RealizedBP = floatOf(0)
		}
		return
	case impact.StatusOK:
	default:
		return
	}
	in.DailyVol = r.Sigma
	sum, traded := 0.0, false
	for i, v := range r.Daily {
		if i < in.Horizon {
			sum += v
			traded = traded || v != 0
		}
	}
	if traded {
		in.RealizedBP = floatOf(sum * 1e4)
	}
}

func floatOf(v float64) *float64 { return &v }

func nearestHorizon(h int) int {
	best := impactHorizons[0]
	for _, x := range impactHorizons {
		if abs(x-h) < abs(best-h) {
			best = x
		}
	}
	return best
}

func abs(v int) int { return max(v, -v) }

func pathText(h PropagationHit) string {
	if len(h.CausalPath) == 0 {
		return ""
	}
	parts := []string{h.CausalPath[0].SrcName}
	for _, s := range h.CausalPath {
		sign := "同向"
		if s.Polarity < 0 {
			sign = "反向"
		}
		parts = append(parts, sign+"→"+s.DstName)
	}
	return strings.Join(parts, " ") + "（专家假设）"
}

// HoldingImpact 是一只持仓受全部直接事件影响的合并结论，收益率口径。
type HoldingImpact struct {
	Estimate  *impact.Estimate `json:"estimate"` // nil 表示没有一条事件有实测幅度
	Decision  impact.Decision  `json:"decision"`
	Measured  int              `json:"measured"`   // 有实测幅度的事件数
	PriorOnly int              `json:"prior_only"` // 只有方向、没有幅度的事件数
	EventIDs  []int            `json:"event_ids"`
	Note      string           `json:"note,omitempty"`
}

// 动作优先级：硬风险与降仓高于只提示，加分最低。利好不能抵消禁买。
var actionRank = map[impact.Action]int{impact.ActionReduce: 3, impact.ActionBlock: 2, impact.ActionNotify: 1, impact.ActionBoost: 0}

func (u *Usecase) assessHolding(ctx context.Context, symbol string, profiles []*EventImpactProfile, eventTypes map[int]string, links map[int][]string, drivers []HoldingShockDriver, asOf time.Time) *HoldingImpact {
	dup := map[int]int{}
	for _, d := range drivers {
		if d.DuplicateOf != nil {
			dup[d.ProfileID] = *d.DuplicateOf
		}
	}
	out := &HoldingImpact{EventIDs: []int{}}
	var effects []impact.Effect
	var worst *impact.Decision
	vol := 0.0
	earliest := asOf
	for _, p := range profiles {
		if p.CreatedAt.Before(earliest) {
			earliest = p.CreatedAt
		}
	}
	data := u.loadSubject(ctx, symbol, earliest, asOf)
	for _, p := range profiles {
		if p.Direction == nil {
			continue
		}
		a := u.assessProfile(ctx, p, eventTypes[p.ClusterID], []string{symbol}, true, data, asOf)
		out.EventIDs = append(out.EventIDs, p.ID)
		if worst == nil || actionRank[a.Decision.Action] > actionRank[worst.Action] {
			d := a.Decision
			worst = &d
		}
		if a.Remaining == nil || len(links[p.ClusterID]) > 1 { // 一条消息点名多只股票时，类均值套不到其中某一只上
			out.PriorOnly++
			continue
		}
		out.Measured++
		cluster := p.ID
		if r, ok := dup[p.ID]; ok {
			cluster = r
		}
		// 单条结论里已经乘过来源可信度与新颖度。
		effects = append(effects, impact.Effect{
			ID: fmt.Sprint(p.ID), Cluster: fmt.Sprint(cluster), Type: strings.Join(a.Path, "|"), Subject: symbol,
			Theta: a.Remaining.MeanBP, SE: a.Remaining.SEBP, NEff: a.NEff, Quality: 1, Novelty: 1, Exposure: 1,
		})
		half := (a.Remaining.PredHi80 - a.Remaining.PredLo80) / 2 / 1.2816
		vol = math.Max(vol, math.Sqrt(math.Max(0, half*half-a.Remaining.SEBP*a.Remaining.SEBP)))
	}
	if worst == nil {
		return nil
	}
	out.Decision = *worst
	if len(effects) > 0 {
		e := impact.Combine(effects, vol, impactCostBP, nil)
		out.Estimate = &e
	}
	if out.PriorOnly > 0 {
		out.Note = fmt.Sprintf("%d 条事件%s", out.PriorOnly, "只有方向："+impact.NoMagnitudeNote)
	}
	return out
}
