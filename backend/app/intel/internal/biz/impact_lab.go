package biz

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"server/pkg/impact"
)

// 影响因子引擎的存取端口与系数口径。事件研究明细、系数版本、冻结的预测和对账结果都落表，可以逐条追溯。

const indexSymbol = "000300.SH"

// AbnormalReturn 是事件研究明细的一行。算不出的收益为 nil，原因在状态里。
type AbnormalReturn struct {
	ProfileID      int
	Symbol         string
	Horizon        int
	TaxonomyCode   string
	EventType      string
	Direction      int8
	AvailableAt    time.Time
	Day0           time.Time
	EntryDate      *time.Time
	CarEvent       *float64
	CarTradable    *float64
	EventStatus    string
	TradableStatus string
	Benchmark      string
	Degraded       bool
	Beta, Sigma    float64
	EstDays        int
}

// 系数口径。
const (
	CoefExplain = "explain" // 含跳空，用来解释
	CoefAct     = "act"     // 可成交，用来决策

	sectorSuffix = "/SECTOR" // 行业口径另立大类，避免和沪深 300 口径撞键
)

// CoefRow 是一条系数，字段含义见 impact.Coef。
type CoefRow struct {
	impact.Coef
	Version    string    `json:"version"`
	Category   string    `json:"category"`
	Horizon    int       `json:"horizon"`
	Kind       string    `json:"kind"`
	HalfLife   *float64  `json:"half_life"`
	HalfLifeLo *float64  `json:"half_life_lo"`
	HalfLifeHi *float64  `json:"half_life_hi"`
	TrainTo    time.Time `json:"train_to"`
	Label      string    `json:"label"`       // 给人看的名字
	GradeLabel string    `json:"grade_label"` //
}

// ForecastRow 是一条冻结的预测及其对账结果。
type ForecastRow struct {
	impact.Forecast
	Name       string     `json:"name"`
	Side       int8       `json:"side"`
	Grade      string     `json:"grade"`
	Title      string     `json:"title"`
	Status     string     `json:"status"` // 空表示未到期；ok 已对账；其余为作废原因
	RealizedBP *float64   `json:"realized_bp"`
	SettledAt  *time.Time `json:"settled_at"`
}

// TopicEvent 是一条不针对单只股票的历史事件，Sectors 为当时推出的一跳受影响行业与方向。
type TopicEvent struct {
	HistoricalEvent
	Sectors map[string]int8
}

// OverseasClose 是一个外盘资产的一次收盘。
type OverseasClose struct {
	Day   time.Time // 当地交易日
	Close float64
}

// PulseDay 是一天的资金与情绪读数。没取到为 nil。
type PulseDay struct {
	Date               time.Time
	MarginNetBuy       *float64 // 融资净买入，元
	Amount             *float64 // 两市成交额，元
	Advance, Decline   *int
	LimitUp, LimitDown *int
	BrokenRate         *float64 // 炸板率，小数
	Phase              string
}

// CompanyExposure 是公司对某个宏观变量的暴露。
type CompanyExposure struct {
	Symbol      string    `json:"symbol"`
	Type        string    `json:"exposure_type"`
	Value       float64   `json:"value"`
	Period      time.Time `json:"period"`
	Source      string    `json:"source"`
	AvailableAt time.Time `json:"available_at"`
}

// SectorStock 是行业里值得点名的一只股票。
type SectorStock struct {
	Symbol string `json:"symbol"`
	Name   string `json:"name"`
	Role   string `json:"role"` // holding 你持有 / leader 当日领涨 / core 中军 / direct 被直接点名
}

// ImpactLabStore 是影响因子引擎的存储端口。读取一律不得返回 until 之后才能知道的内容。
type ImpactLabStore interface {
	ListHistoricalTopicEvents(ctx context.Context, category string, since, until time.Time, limit int) ([]TopicEvent, error)
	// LoadSectorBars 按行业名读成分股平均涨跌，合成基数 100 的日线。没有开盘价，可成交口径从首日收盘算起。
	LoadSectorBars(ctx context.Context, names []string, from, until time.Time) (map[string][]impact.Bar, error)
	LoadOverseasCloses(ctx context.Context, codes []string, from, until time.Time) (map[string][]OverseasClose, error)
	LoadPulseDays(ctx context.Context, since, until time.Time) ([]PulseDay, error)
	SectorStocks(ctx context.Context, names []string, asOf time.Time) (map[string][]SectorStock, error)

	StockNames(ctx context.Context, symbols []string) (map[string]string, error)

	SaveAbnormalReturns(ctx context.Context, rows []AbnormalReturn) error
	SaveCoefs(ctx context.Context, rows []CoefRow) error
	// LatestCoefs 返回每个大类最新版本的系数；category 为空表示全部。
	LatestCoefs(ctx context.Context, category string) ([]CoefRow, error)

	// InsertForecasts 只插不改，编号已存在的跳过，返回新写入的条数。
	InsertForecasts(ctx context.Context, rows []ForecastRow) (int, error)
	DueForecasts(ctx context.Context, now time.Time, limit int) ([]ForecastRow, error)
	InsertSettlement(ctx context.Context, id, status string, realizedBP *float64, at time.Time) error
	// ListForecasts 按发出时间倒序返回预测与对账结果。
	ListForecasts(ctx context.Context, since time.Time, limit int) ([]ForecastRow, error)

	ListExposures(ctx context.Context, symbols []string, asOf time.Time) ([]CompanyExposure, error)
	SaveExposure(ctx context.Context, e CompanyExposure) error
}

func (u *Usecase) labStore() (ImpactLabStore, error) {
	s, ok := u.repo.(ImpactLabStore)
	if !ok {
		return nil, fmt.Errorf("%w: 当前存储不支持影响因子引擎", ErrInvalid)
	}
	return s, nil
}

// sectorNodes 是种子图谱里的行业节点：键 → 节点。行业行情按名称或别名去对。
var sectorNodes = func() map[string]SeedNode {
	out := map[string]SeedNode{}
	for _, n := range SeedCausalNodes() {
		if n.NodeType == "sector" {
			out[n.NodeKey] = n
		}
	}
	return out
}()

// sectorBarNames 返回一个行业节点可用来找行情的名称，按优先级。
func sectorBarNames(key string) []string {
	n, ok := sectorNodes[key]
	if !ok {
		return nil
	}
	return append([]string{n.Name, strings.TrimRight(n.Name, "ⅠⅡⅢ")}, n.Aliases...)
}

// loadNodeBars 按节点键读行业日线，依次试名称与别名。
func loadNodeBars(ctx context.Context, lab ImpactLabStore, keys []string, from, until time.Time) (map[string][]impact.Bar, error) {
	names, seen := []string{}, map[string]bool{}
	for _, k := range keys {
		for _, n := range sectorBarNames(k) {
			if !seen[n] {
				seen[n] = true
				names = append(names, n)
			}
		}
	}
	if len(names) == 0 {
		return map[string][]impact.Bar{}, nil
	}
	byName, err := lab.LoadSectorBars(ctx, names, from, until)
	if err != nil {
		return nil, err
	}
	out := map[string][]impact.Bar{}
	for _, k := range keys {
		for _, n := range sectorBarNames(k) {
			if b := byName[n]; len(b) > 0 {
				out[k] = b
				break
			}
		}
	}
	return out, nil
}

// indexStudy 把指数自己当标的：基准收益记 0，得到的就是指数本身的涨跌。
func indexStudy(market []impact.MarketDay) (bars []impact.Bar, flat []impact.MarketDay) {
	for _, d := range market {
		b := impact.Bar{Date: d.Date, PreClose: 100, Close: 100 * (1 + d.Return), Volume: 1}
		if d.Open != nil {
			b.Open = 100 * (1 + *d.Open)
		}
		b.High, b.Low = math.Max(b.Open, b.Close), math.Min(b.Open, b.Close)
		bars, flat = append(bars, b), append(flat, impact.MarketDay{Date: d.Date})
	}
	return bars, flat
}

func dailyVol(returns []float64) float64 {
	const window = 250
	if len(returns) > window {
		returns = returns[len(returns)-window:]
	}
	if len(returns) < 20 {
		return 0
	}
	m, v := 0.0, 0.0
	for _, r := range returns {
		m += r / float64(len(returns))
	}
	for _, r := range returns {
		v += (r - m) * (r - m) / float64(len(returns)-1)
	}
	return math.Sqrt(v)
}

// buildTopicSnapshot 估宏观、政策、地缘、商品、产业、市场类事件：一套对沪深 300，一套对一跳受影响的行业（相对沪深 300）。
func buildTopicSnapshot(ctx context.Context, store EventHistoryStore, category string, until time.Time) (*impactSnapshot, error) {
	snap := newSnapshot(category, until)
	lab, ok := store.(ImpactLabStore)
	if !ok {
		return snap, nil
	}
	events, err := lab.ListHistoricalTopicEvents(ctx, category, until.AddDate(-historyYears, 0, 0), until, historyMaxEvents)
	if err != nil {
		return nil, err
	}
	from := until.Add(-estLookback)
	if len(events) > 0 {
		sort.SliceStable(events, func(i, j int) bool { return events[i].AvailableAt.Before(events[j].AvailableAt) })
		from = events[0].AvailableAt.Add(-estLookback)
	}
	market, err := store.LoadMarketDays(ctx, from, until)
	if err != nil {
		return nil, err
	}
	rets := make([]float64, 0, len(market))
	for _, d := range market {
		rets = append(rets, d.Return)
	}
	snap.indexVol = dailyVol(rets)
	if len(events) == 0 || len(market) == 0 {
		return snap, nil
	}
	bars, flat := indexStudy(market)
	index, keys, seen := []studyItem{}, []string{}, map[string]bool{}
	for _, e := range events {
		ev := e.HistoricalEvent
		ev.Symbol = indexSymbol
		index = append(index, studyItem{ev: ev, path: eventPath(e.TaxonomyCode, ""), bars: bars})
		for k := range e.Sectors {
			if !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		}
	}
	snap.estimate(&snap.coefSet, index, flat, true)
	sort.Strings(keys)
	sectorBars, err := loadNodeBars(ctx, lab, keys, from, until)
	if err != nil {
		return nil, err
	}
	var sector []studyItem
	for _, e := range events {
		for _, k := range sortedKeys(e.Sectors) {
			if len(sectorBars[k]) == 0 {
				snap.skipped["sector_"+impact.StatusNoBars]++
				continue
			}
			ev := e.HistoricalEvent
			ev.Symbol, ev.Direction = k, e.Sectors[k]
			sector = append(sector, studyItem{ev: ev, path: append(eventPath(e.TaxonomyCode, ""), k), bars: sectorBars[k]})
		}
	}
	snap.estimate(&snap.sector, sector, market, true)
	for k, b := range sectorBars {
		rel := make([]float64, 0, len(b))
		byDay := map[string]float64{}
		for _, d := range market {
			byDay[d.Date.Format("20060102")] = d.Return
		}
		for _, x := range b {
			if m, ok := byDay[x.Date.Format("20060102")]; ok {
				rel = append(rel, x.Close/x.PreClose-1-m)
			}
		}
		snap.sectorVol[k] = dailyVol(rel)
	}
	return snap, nil
}

func sortedKeys(m map[string]int8) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// sectorEstimate 给出事件对某个行业的剩余影响（相对沪深 300）。只认这个行业自己的样本，或同类事件对各行业的平均。
func (snap *impactSnapshot) sectorEstimate(path []string, key string, dir int8, horizon, noiseDays int, share, quality, novelty float64) (est *impact.Estimate, coef impact.Coef, ok bool) {
	vol := snap.sectorVol[key]
	tree := snap.sector.act[horizon]
	if dir == 0 || vol <= 0 || tree == nil || len(path) < 2 {
		return nil, coef, false
	}
	full := append(append([]string{}, path[:2]...), key)
	coef, _, ok = tree.Lookup(full)
	if !ok || len(coef.Path) < 2 { // 退到大类就说不清是哪类事件了
		return nil, impact.Coef{Grade: impact.GradeD}, false
	}
	e := impact.Combine([]impact.Effect{{
		ID: key, Type: strings.Join(full, "|"), Subject: key, Theta: coef.Post * float64(dir) * 1e4 * share, SE: coef.PostSE * math.Abs(share) * 1e4,
		NEff: coef.NEff, Quality: quality, Novelty: novelty, Exposure: 1,
	}}, vol*math.Sqrt(float64(noiseDays))*1e4, impactCostBP, nil)
	return &e, coef, true
}

// assessSectors 给行业标的补上实测幅度，没有样本的保持为空。
func (u *Usecase) assessSectors(a *impact.Assessment, in impact.AssessInput, snap *impactSnapshot) {
	measured := 0
	days := a.HorizonDays
	if in.NoiseDays > 0 {
		days = in.NoiseDays
	}
	for i := range a.Targets {
		t := &a.Targets[i]
		if t.Kind != "sector" {
			continue
		}
		est, coef, ok := snap.sectorEstimate(in.Path, t.Code, t.Direction, a.HorizonDays, days, a.RemainingShare, in.Quality, in.Novelty)
		if !ok {
			continue
		}
		measured++
		t.Remaining, t.Verified = est, coef.Discovered && coef.Post > 0
		if t.Verified {
			t.Path = strings.ReplaceAll(t.Path, "（专家假设）", fmt.Sprintf("（%d 个独立日期验证）", coef.Dates))
		}
	}
	if measured > 0 && a.Remaining == nil {
		a.Note = fmt.Sprintf("对整个市场没有单一幅度；%d 个行业有历史样本，见逐行业结果", measured)
	}
}

// coefRows 把快照展开成可落表的系数。独立日期不足 3 天的格子没有信息，不写。
func (snap *impactSnapshot) coefRows() []CoefRow {
	var out []CoefRow
	add := func(category string, set coefSet) {
		for _, h := range impactHorizons {
			for _, k := range []struct {
				kind string
				tree *impact.Tree
			}{{CoefExplain, set.explain[h]}, {CoefAct, set.act[h]}} {
				if k.tree == nil {
					continue
				}
				for _, c := range k.tree.Nodes() {
					if c.Dates < 3 {
						continue
					}
					r := CoefRow{Coef: c, Version: snap.version, Category: category, Horizon: h, Kind: k.kind, TrainTo: snap.trainTo}
					if d := set.decay[c.Key]; d != nil {
						r.HalfLife, r.HalfLifeLo, r.HalfLifeHi = d.HalfLife, d.Lo, d.Hi
					}
					out = append(out, r)
				}
			}
		}
	}
	add(snap.category, snap.coefSet)
	if snap.category != "CORP" {
		add(snap.category+sectorSuffix, snap.sector)
	}
	return out
}

var categoryNames = map[string]string{
	"CORP": "公司事件", "MACRO": "宏观", "GEO": "地缘", "POLICY": "产业政策", "COMMODITY": "商品", "INDUSTRY": "产业", "MARKET": "市场资金", overseasType: "外围隔夜",
}

var eventTypeNames = map[string]string{
	EventEarnings: "业绩", EventHoldingIncrease: "增持", EventRestructuring: "重组", EventContract: "合同订单", EventUnlock: "解禁",
	EventSuspension: "停复牌", EventPolicy: "政策", EventOther: "其他", EventBuyback: "回购", EventHoldingDecrease: "减持", EventPenalty: "立案处罚", EventDelistingRisk: "退市风险", EventRiskRelief: "风险解除",
	"gap": "开盘跳空", "intraday": "开盘到收盘",
}

// pathLabel 把类型路径写成人能读的名字，只取最细的两级。
func pathLabel(path []string) string {
	names := make([]string, 0, len(path))
	for i, p := range path {
		switch {
		case i == 0:
			if n := categoryNames[strings.TrimSuffix(p, sectorSuffix)]; n != "" {
				p = n
			}
		case sectorNodes[p].Name != "":
			p = sectorNodes[p].Name
		case eventTypeNames[p] != "":
			p = eventTypeNames[p]
		default:
			if t, ok := LookupTaxonomy(p); ok {
				p = t.Name
			}
		}
		names = append(names, p)
	}
	if len(names) > 2 {
		names = names[len(names)-2:]
	} else if len(names) == 2 {
		names = names[1:]
	}
	return strings.Join(names, " · ")
}
