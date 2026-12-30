package biz

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"server/pkg/impact"
	"server/pkg/tradecal"
)

// 系数表、预测成绩单、单条事件的反应曲线与传导链。

// CoefReport 是系数查询结果。
type CoefReport struct {
	Rows    []CoefRow         `json:"rows"`
	Version map[string]string `json:"version"` // 大类 → 最新版本
	Note    string            `json:"note"`
}

// CoefQuery 过滤系数。零值表示不过滤。
type CoefQuery struct {
	Category string
	Horizon  int
	Kind     string
	Grade    string // A/B/C：只要不差于该等级的
}

// ImpactCoefs 返回最新一版系数。
func (u *Usecase) ImpactCoefs(ctx context.Context, q CoefQuery) (*CoefReport, error) {
	lab, err := u.labStore()
	if err != nil {
		return nil, err
	}
	if q.Kind != "" && q.Kind != CoefExplain && q.Kind != CoefAct {
		return nil, fmt.Errorf("%w: kind 必须为 explain / act", ErrInvalid)
	}
	if q.Grade != "" && !strings.Contains("ABCD", q.Grade) {
		return nil, fmt.Errorf("%w: grade 必须为 A / B / C / D", ErrInvalid)
	}
	rows, err := lab.LatestCoefs(ctx, strings.ToUpper(strings.TrimSpace(q.Category)))
	if err != nil {
		return nil, err
	}
	out := &CoefReport{Rows: []CoefRow{}, Version: map[string]string{}}
	for _, r := range rows {
		out.Version[r.Category] = r.Version
		if q.Horizon > 0 && r.Horizon != q.Horizon || q.Kind != "" && r.Kind != q.Kind || q.Grade != "" && string(r.Grade) > q.Grade {
			continue
		}
		r.Label, r.GradeLabel = pathLabel(r.Path), r.Grade.Label()
		out.Rows = append(out.Rows, r)
	}
	sort.SliceStable(out.Rows, func(i, j int) bool {
		a, b := out.Rows[i], out.Rows[j]
		if a.Grade != b.Grade {
			return a.Grade < b.Grade
		}
		return math.Abs(a.Post) > math.Abs(b.Post)
	})
	if len(rows) == 0 {
		out.Note = "还没有估计过系数。收盘后任务在交易日 18:40 运行，也可能是历史事件或日线不足"
	}
	return out, nil
}

// CalibrationGroup 是一类预测的成绩。
type CalibrationGroup struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	impact.Calibration
	Pending int `json:"pending"`
	Voided  int `json:"voided"`
}

// CalibrationReport 是预测成绩单。
type CalibrationReport struct {
	AsOf     time.Time          `json:"as_of"`
	Overall  CalibrationGroup   `json:"overall"`
	Groups   []CalibrationGroup `json:"groups"`
	Recent   []ForecastRow      `json:"recent"`
	Tampered int                `json:"tampered"` // 内容与封存时不一致的预测，不计入成绩
	Note     string             `json:"note"`
}

const recentForecasts = 30

// ImpactCalibration 汇总全部冻结预测的到期对账。预测发出后不可修改，作废的单独列出，不从分母里悄悄拿掉。
func (u *Usecase) ImpactCalibration(ctx context.Context) (*CalibrationReport, error) {
	lab, err := u.labStore()
	if err != nil {
		return nil, err
	}
	now := u.Now()
	rows, err := lab.ListForecasts(ctx, now.Add(-calibLookback), 0)
	if err != nil {
		return nil, err
	}
	out := &CalibrationReport{AsOf: now, Groups: []CalibrationGroup{}, Recent: []ForecastRow{}}
	groups := map[string]*CalibrationGroup{}
	for _, r := range rows {
		k := calibKey(r.Type)
		g := groups[k]
		if g == nil {
			g = &CalibrationGroup{Key: k, Label: categoryLabel(k)}
			groups[k] = g
		}
		switch {
		case r.Status == statusTampered || !r.Verify():
			out.Tampered++
		case r.Status == "":
			g.Pending++
			out.Overall.Pending++
		case r.Status != impact.StatusOK:
			g.Voided++
			out.Overall.Voided++
		}
		if r.Status != "" && len(out.Recent) < recentForecasts {
			out.Recent = append(out.Recent, r)
		}
	}
	byType := settlementsByType(rows)
	var all []impact.Settlement
	for k, g := range groups {
		g.Calibration = impact.Calibrate(byType[k])
		all = append(all, byType[k]...)
		out.Groups = append(out.Groups, *g)
	}
	out.Overall.Key, out.Overall.Label, out.Overall.Calibration = "all", "全部预测", impact.Calibrate(all)
	sort.Slice(out.Groups, func(i, j int) bool {
		if out.Groups[i].N != out.Groups[j].N {
			return out.Groups[i].N > out.Groups[j].N
		}
		return out.Groups[i].Key < out.Groups[j].Key
	})
	u.nameForecasts(ctx, lab, out.Recent)
	switch {
	case len(rows) == 0:
		out.Note = "还没有冻结过预测。只有历史样本足够、能给出幅度的事件才会冻结预测"
	case out.Overall.N == 0:
		out.Note = "已有预测在等待到期，还没有成绩"
	}
	return out, nil
}

func (u *Usecase) nameForecasts(ctx context.Context, lab ImpactLabStore, rows []ForecastRow) {
	var syms []string
	for _, r := range rows {
		if _, ok := sectorNodes[r.Symbol]; !ok && r.Symbol != indexSymbol {
			syms = append(syms, r.Symbol)
		}
	}
	names := map[string]string{}
	if len(syms) > 0 {
		if m, err := lab.StockNames(ctx, syms); err == nil {
			names = m
		}
	}
	for i := range rows {
		r := &rows[i]
		switch n, ok := sectorNodes[r.Symbol]; {
		case ok:
			r.Name = strings.TrimRight(n.Name, "ⅠⅡⅢ")
		case r.Symbol == indexSymbol:
			r.Name = "沪深 300"
		default:
			r.Name = names[r.Symbol]
		}
	}
}

// categoryLabel 给「大类|类别」起名。
func categoryLabel(key string) string {
	parts := strings.Split(key, "|")
	l := pathLabel(parts)
	if parts[0] == overseasType {
		return "外围隔夜 · " + l
	}
	return l
}

// CurvePoint 是反应曲线上的一个窗口。
type CurvePoint struct {
	Day  int     `json:"day"`
	Mean float64 `json:"mean_bp"`
	Lo50 float64 `json:"lo50_bp"`
	Hi50 float64 `json:"hi50_bp"`
	Lo80 float64 `json:"lo80_bp"`
	Hi80 float64 `json:"hi80_bp"`
	N    int     `json:"n_dates"`
}

// CurveActual 是事件后某天的实际累计超额。停牌为 nil。
type CurveActual struct {
	Day  int      `json:"day"`
	Date string   `json:"date"`
	BP   *float64 `json:"car_bp"`
}

// ImpactCurve 是「预期累计超额 + 区间 + 实际走势」。
type ImpactCurve struct {
	Symbol  string        `json:"symbol"`
	Name    string        `json:"name"`
	Points  []CurvePoint  `json:"points"` // 为空表示没有历史样本
	Actual  []CurveActual `json:"actual"`
	NowDay  float64       `json:"now_day"` // 已经过去的交易日，可带小数
	Horizon int           `json:"horizon"`
	Note    string        `json:"note"`
}

// ChainSector 是传导链里的一个行业。
type ChainSector struct {
	impact.Target
	Hops   int           `json:"hops"`
	Stocks []SectorStock `json:"stocks"`
}

// ImpactChain 是「事件 → 机制 → 行业 → 个股」与反应曲线。
type ImpactChain struct {
	ProfileID  int                `json:"profile_id"`
	Title      string             `json:"title"`
	At         time.Time          `json:"at"`
	Assessment *impact.Assessment `json:"assessment"`
	Stocks     []SectorStock      `json:"stocks"` // 直接点名的股票
	Sectors    []ChainSector      `json:"sectors"`
	Hidden     int                `json:"hidden"` // 没列出来的行业数
	Curve      *ImpactCurve       `json:"curve"`
}

const maxChainSectors = 6

// ImpactChain 返回一条事件的传导链与反应曲线。
func (u *Usecase) ImpactChain(ctx context.Context, ref EventRef, asOf time.Time) (*ImpactChain, error) {
	lab, err := u.labStore()
	if err != nil {
		return nil, err
	}
	prof, err := u.GetEventImpactRef(ctx, ref, asOf)
	if err != nil {
		return nil, err
	}
	if asOf.IsZero() {
		asOf = u.Now()
	}
	out := &ImpactChain{ProfileID: prof.ID, Title: prof.Title, At: prof.CreatedAt, Assessment: prof.Impact, Stocks: []SectorStock{}, Sectors: []ChainSector{}}
	held := map[string]string{}
	heldSectors := map[string][]SectorStock{}
	if s, ok := u.repo.(HoldingShockStore); ok {
		if pos, perr := s.ListOpenPositions(ctx, "all"); perr == nil {
			for _, p := range pos {
				held[p.Symbol] = p.Name
				for _, sec := range p.Sectors {
					heldSectors[sec] = append(heldSectors[sec], SectorStock{Symbol: p.Symbol, Name: p.Name, Role: "holding"})
				}
			}
		}
	}
	hop := map[string]int{}
	for _, h := range prof.Propagations {
		hop[h.TargetKey] = h.HopCount
	}
	if prof.Impact != nil {
		for _, t := range prof.Impact.Targets {
			switch {
			case t.Kind == "stock":
				role := "direct"
				if _, ok := held[t.Code]; ok {
					role = "holding"
				}
				name := held[t.Code]
				if name == "" {
					name = u.stockName(ctx, lab, t.Code)
				}
				out.Stocks = append(out.Stocks, SectorStock{Symbol: t.Code, Name: name, Role: role})
			case t.Kind == "sector" && len(out.Sectors) < maxChainSectors:
				out.Sectors = append(out.Sectors, ChainSector{Target: t, Hops: hop[t.Code], Stocks: []SectorStock{}})
			case t.Kind == "sector":
				out.Hidden++
			}
		}
	}
	var names []string
	for _, s := range out.Sectors {
		names = append(names, sectorBarNames(s.Code)...)
	}
	if len(names) > 0 {
		byName, serr := lab.SectorStocks(ctx, names, asOf)
		if serr != nil {
			u.log.Warnf("impact chain: sector stocks unavailable: %v", serr)
		}
		for i := range out.Sectors {
			s := &out.Sectors[i]
			seen := map[string]bool{}
			add := func(list []SectorStock) {
				for _, x := range list {
					if !seen[x.Symbol] && len(s.Stocks) < 4 {
						seen[x.Symbol] = true
						s.Stocks = append(s.Stocks, x)
					}
				}
			}
			for _, n := range sectorBarNames(s.Code) {
				add(heldSectors[n])
			}
			for _, n := range sectorBarNames(s.Code) {
				add(byName[n])
			}
			s.Name = strings.TrimRight(s.Name, "ⅠⅡⅢ")
		}
	}
	out.Curve = u.impactCurve(ctx, prof, out.Stocks, asOf)
	return out, nil
}

// stockName 取股票名称，取不到时返回代码。
func (u *Usecase) stockName(ctx context.Context, lab ImpactLabStore, symbol string) string {
	if m, err := lab.StockNames(ctx, []string{symbol}); err == nil && m[symbol] != "" {
		return m[symbol]
	}
	return symbol
}

// impactCurve 画单条事件的预期与实际。点名一只股票画个股，市场级事件画沪深 300，其余没有单一标的，不画。
func (u *Usecase) impactCurve(ctx context.Context, prof *EventImpactProfile, stocks []SectorStock, asOf time.Time) *ImpactCurve {
	hist := u.historyStore()
	if hist == nil || prof.Impact == nil {
		return nil
	}
	c := &ImpactCurve{Points: []CurvePoint{}, Actual: []CurveActual{}, Horizon: impactHorizons[len(impactHorizons)-1]}
	from := prof.CreatedAt.Add(-estLookback)
	market, err := hist.LoadMarketDays(ctx, from, asOf)
	if err != nil {
		u.log.Warnf("impact curve: market days unavailable: %v", err)
		return nil
	}
	var bars []impact.Bar
	bench := market
	switch {
	case prof.TaxonomyCategory == "CORP" && len(stocks) == 1:
		c.Symbol, c.Name = stocks[0].Symbol, stocks[0].Name
		m, err := hist.LoadDailyBars(ctx, []string{c.Symbol}, from, asOf)
		if err != nil {
			u.log.Warnf("impact curve: bars unavailable: %v", err)
		}
		bars = m[c.Symbol]
	case prof.TaxonomyCategory != "CORP" && (prof.Scope == ScopeMarket || prof.Scope == ScopeGlobal):
		c.Symbol, c.Name = indexSymbol, "沪深 300"
		bars, bench = indexStudy(market)
	default:
		return nil
	}
	c.NowDay = math.Round(MarketElapsed(prof.CreatedAt, asOf).Hours()/24*100) / 100
	r := impact.Study(impact.EventInput{AvailableAt: prof.CreatedAt.In(tradecal.Shanghai()), Side: 1}, bars, bench, impact.DefaultStudyConfig())
	if r.Status == impact.StatusOK {
		cum := 0.0
		day := dayStart(r.Day0)
		for i, x := range r.Daily {
			cum += x
			a := CurveActual{Day: i + 1, Date: addTradingDays(day, i).Format("2006-01-02")}
			if r.DailyOK[i] || x != 0 {
				v := math.Round(cum*1e5) / 10
				a.BP = &v
			}
			c.Actual = append(c.Actual, a)
		}
	}
	if prof.Impact.Direction == nil {
		c.Note = "没有判断出方向，只画实际走势"
		return c
	}
	snap, _ := u.impactFor(prof.TaxonomyCategory, asOf)
	if snap != nil {
		dir := float64(*prof.Impact.Direction)
		for _, h := range impactHorizons {
			k, _, ok := snap.explain[h].Lookup(prof.Impact.Path)
			if !ok {
				continue
			}
			sd := math.Sqrt(k.PostSE*k.PostSE+k.EventSD*k.EventSD) * 1e4
			m := k.Post * dir * 1e4
			r1 := func(v float64) float64 { return math.Round(v*10) / 10 }
			c.Points = append(c.Points, CurvePoint{Day: h, Mean: r1(m), Lo50: r1(m - 0.6745*sd), Hi50: r1(m + 0.6745*sd), Lo80: r1(m - 1.2816*sd), Hi80: r1(m + 1.2816*sd), N: k.Dates})
		}
	}
	if len(c.Points) == 0 {
		c.Note = "只有经验判断，没有历史数据支持幅度，只画实际走势"
	}
	return c
}

var exposureTypes = map[string]bool{
	"us_revenue": true, "overseas_revenue": true, "crude_cost": true, "gold_revenue": true, "copper_cost": true, "coal_cost": true, "usd_debt": true,
}

// SaveCompanyExposure 登记公司暴露。没有出处或公布时间的不收：不知道何时公布就会被提前用到。
func (u *Usecase) SaveCompanyExposure(ctx context.Context, e CompanyExposure) error {
	lab, err := u.labStore()
	if err != nil {
		return err
	}
	e.Symbol, e.Source = strings.ToUpper(strings.TrimSpace(e.Symbol)), strings.TrimSpace(e.Source)
	switch {
	case e.Symbol == "" || len(e.Symbol) > 16:
		return fmt.Errorf("%w: 股票代码不合法", ErrInvalid)
	case !exposureTypes[e.Type]:
		return fmt.Errorf("%w: 不支持的暴露类型 %q", ErrInvalid, e.Type)
	case math.IsNaN(e.Value) || e.Value < -1 || e.Value > 1:
		return fmt.Errorf("%w: 比例须在 -1 到 1 之间", ErrInvalid)
	case e.Source == "" || e.Period.IsZero() || e.AvailableAt.IsZero():
		return fmt.Errorf("%w: 须填写报告期、出处与公布时间", ErrInvalid)
	case e.AvailableAt.Before(e.Period):
		return fmt.Errorf("%w: 公布时间早于报告期", ErrInvalid)
	}
	return lab.SaveExposure(ctx, e)
}
