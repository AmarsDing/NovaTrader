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

// 「今天什么在影响市场」：外围、政策、地缘、资金、情绪五格，以及受影响的行业与持仓。
// 有本地样本的才给 bp；资金与情绪只描述当前状态，不冒充预测。

// CellDriver 是一格里的一个读数。
type CellDriver struct {
	Name  string   `json:"name"`
	Value *float64 `json:"value"`
	Unit  string   `json:"unit"` // pct 百分比 / yi 亿元 / count 家 / 空
	Note  string   `json:"note,omitempty"`
}

// CellEvent 是一格里的一条消息。
type CellEvent struct {
	ProfileID int       `json:"profile_id"`
	Title     string    `json:"title"`
	Taxonomy  string    `json:"taxonomy"`
	Direction int8      `json:"direction"`
	Counted   float64   `json:"counted_weight"`
	Path      string    `json:"path,omitempty"`
	At        time.Time `json:"at"`
}

// ImpactCell 是五格之一。
type ImpactCell struct {
	Key        string       `json:"key"`
	Label      string       `json:"label"`
	Kind       string       `json:"kind"` // forecast 对后续的预计 / state 当前状态
	Direction  *int8        `json:"direction"`
	Headline   string       `json:"headline"`
	MeanBP     *float64     `json:"mean_bp"`
	Lo80       *float64     `json:"lo80_bp"` // 单次实际走势的 80% 区间
	Hi80       *float64     `json:"hi80_bp"`
	Target     string       `json:"target"` // 幅度说的是什么，如「沪深 300 开盘跳空」
	Grade      impact.Grade `json:"grade"`
	GradeLabel string       `json:"grade_label"`
	ValidUntil *time.Time   `json:"valid_until"`
	ValidLabel string       `json:"valid_label"`
	DataDate   string       `json:"data_date,omitempty"`
	Stale      bool         `json:"stale"`
	Drivers    []CellDriver `json:"drivers"`
	Events     []CellEvent  `json:"events"`
	EventCount int          `json:"event_count"`
	Missing    []string     `json:"missing"`
}

// ImpactSector 是一个受影响的行业。
type ImpactSector struct {
	Key       string           `json:"key"`
	Name      string           `json:"name"`
	Direction int8             `json:"direction"`
	Strength  float64          `json:"strength"` // 0–100，只用于排序
	Estimate  *impact.Estimate `json:"estimate"`
	Grade     impact.Grade     `json:"grade"`
	Verified  bool             `json:"verified"` // 传导方向是否有本地数据支持
	Events    []CellEvent      `json:"events"`
}

// ImpactHolding 是一只受影响的持仓。
type ImpactHolding struct {
	Symbol    string            `json:"symbol"`
	Name      string            `json:"name"`
	Quantity  int               `json:"quantity"`
	Direction int8              `json:"direction"`
	Events    []CellEvent       `json:"events"`
	Impact    *HoldingImpact    `json:"impact"`
	Exposures []CompanyExposure `json:"exposures"`
}

// ImpactToday 是首页一屏的全部内容。
type ImpactToday struct {
	AsOf     time.Time       `json:"as_of"`
	Session  string          `json:"session"` // 影响落到哪个交易日
	Cells    []ImpactCell    `json:"cells"`
	Sectors  []ImpactSector  `json:"sectors"`
	Holdings []ImpactHolding `json:"holdings"`
	Pending  bool            `json:"pending"` // 历史系数还在后台计算
	Note     string          `json:"note"`
}

const (
	maxCellEvents     = 5
	maxImpactSectors  = 12
	pulseMinDays      = 20
	pulseWindow       = 60
	impactTodayWindow = 72 * time.Hour
	netDirectionMin   = 3.0
)

func newCell(key, label, kind string) ImpactCell {
	return ImpactCell{Key: key, Label: label, Kind: kind, Grade: impact.GradeD, Drivers: []CellDriver{}, Events: []CellEvent{}, Missing: []string{}}
}

func dirOf(v, dead float64) *int8 {
	var d int8
	switch {
	case v > dead:
		d = 1
	case v < -dead:
		d = -1
	default:
		return nil
	}
	return &d
}

// ImpactToday 汇总当前仍在生效的影响。
func (u *Usecase) ImpactToday(ctx context.Context, book string, asOf time.Time) (*ImpactToday, error) {
	lab, err := u.labStore()
	if err != nil {
		return nil, err
	}
	store, err := u.eventImpactStore()
	if err != nil {
		return nil, err
	}
	if asOf.IsZero() {
		asOf = u.Now()
	}
	asOf = asOf.In(tradecal.Shanghai())
	window := ProfileWindow{Since: lookbackStart(asOf, impactTodayWindow), LongSince: lookbackStart(asOf, shockLongWindow), Until: asOf, Limit: shockMaxProfiles}
	loaded, err := store.ListRecentEventProfiles(ctx, window)
	if err != nil {
		return nil, err
	}
	var profiles []EventImpactProfile
	for _, p := range loaded {
		if !window.Contains(p) || p.TaxonomyCategory == "CORP" || p.TaxonomyCode == TaxonomyUnclassified {
			continue
		}
		EnrichProfileView(&p, asOf)
		if p.CurrentDecay != nil && math.Abs(p.CurrentDecay.EffectiveImpact) >= 0.5 {
			profiles = append(profiles, p)
		}
	}
	hits := u.loadHits(ctx, profiles)
	for i := range profiles {
		profiles[i].Propagations = hits[profiles[i].ID]
	}
	out := &ImpactToday{AsOf: asOf, Session: targetSession(asOf).Format("2006-01-02"), Sectors: []ImpactSector{}, Holdings: []ImpactHolding{}}
	policy, p1 := u.eventCell(ctx, "policy", "政策", profiles, asOf, "MACRO", "POLICY")
	geo, p2 := u.eventCell(ctx, "geo", "地缘", profiles, asOf, "GEO")
	out.Pending = p1 || p2
	funds, mood := u.pulseCells(ctx, lab, asOf)
	out.Cells = []ImpactCell{u.overseasCell(ctx, asOf), policy, geo, funds, mood}
	out.Sectors = u.impactSectors(profiles, asOf)
	if out.Holdings, err = u.impactHoldings(ctx, lab, book, asOf); err != nil {
		return nil, err
	}
	out.Note = "bp 为万分之一；区间是单次实际走势的 80% 范围。没有本地样本的只给方向，" + impact.NoMagnitudeNote + "。"
	return out, nil
}

func (u *Usecase) overseasCell(ctx context.Context, asOf time.Time) ImpactCell {
	c := newCell("overseas", "外围", "forecast")
	c.Target = "沪深 300 开盘跳空"
	c.GradeLabel = impact.GradeD.Label()
	v, err := u.overnight(ctx, asOf)
	if err != nil {
		u.log.Warnf("impact today: overseas unavailable: %v", err)
		c.Headline = "外盘行情没取到"
		c.Missing = append(c.Missing, "外盘收盘")
		return c
	}
	for _, a := range overseasAssets {
		x, ok := v.Changes[a.Code]
		if !ok {
			c.Missing = append(c.Missing, a.Name+"（上次 A 股收盘后没有新收盘）")
			continue
		}
		pct := round4(x * 100)
		c.Drivers = append(c.Drivers, CellDriver{Name: a.Name, Value: &pct, Unit: "pct"})
	}
	c.Missing = append(c.Missing, strings.Join(overseasNotCollected, "、")+"（尚未采集）")
	open := v.Day.Add(sessionOpen)
	c.ValidUntil, c.ValidLabel = &open, "开盘即兑现，不能延续到下午"
	day := v.Day.Format("1 月 2 日")
	if len(v.Changes) == 0 {
		c.Headline = "上次 A 股收盘后外盘没有新收盘，等今晚外盘"
		if asOf.After(open) {
			c.Headline = "外盘休市或没有更新，外围对今天没有新信息"
		}
		return c
	}
	if v.Gap == nil {
		c.Grade, c.GradeLabel = impact.GradeD, impact.GradeD.Label()
		spx, ok := v.Changes["SPX"]
		if ok {
			c.Direction = dirOf(spx, overnightQuiet)
			c.Headline = fmt.Sprintf("标普 500 %+.2f%%，方向参考文献，幅度没有本地样本支持（%d/%d 个交易日）", spx*100, v.GapModel.N, impact.OvernightMinDays)
		} else {
			c.Headline = "外盘有更新，但本地样本不足，不给方向和幅度"
		}
		return c
	}
	c.Grade, c.GradeLabel = v.GapModel.Grade, v.GapModel.Grade.Label()
	c.MeanBP, c.Lo80, c.Hi80 = &v.Gap.MeanBP, &v.Gap.PredLo80, &v.Gap.PredHi80
	c.Direction = dirOf(v.Gap.MeanBP, 5)
	c.Headline = fmt.Sprintf("%s沪深 300 开盘预计 %+.0f bp", day, v.Gap.MeanBP)
	if v.GapModel.R2OOS <= 0 {
		c.Headline += "，但样本外没有证实预测力"
		c.Direction = nil
	}
	r2 := round4(v.GapModel.R2OOS * 100)
	c.Drivers = append(c.Drivers, CellDriver{Name: "样本外解释度", Value: &r2, Unit: "pct", Note: fmt.Sprintf("滚动 %d 个交易日", v.GapModel.N)})
	if v.Intraday != nil {
		c.Drivers = append(c.Drivers, CellDriver{Name: "开盘到收盘预计", Value: &v.Intraday.MeanBP, Unit: "bp", Note: v.DayModel.Grade.Label()})
	}
	return c
}

// eventCell 汇总某几个大类的消息。净方向用去重后的展示分，幅度只取有沪深 300 样本的事件。
func (u *Usecase) eventCell(ctx context.Context, key, label string, profiles []EventImpactProfile, asOf time.Time, cats ...string) (ImpactCell, bool) {
	c := newCell(key, label, "forecast")
	c.Target, c.GradeLabel = "沪深 300", impact.GradeD.Label()
	want := map[string]bool{}
	for _, x := range cats {
		want[x] = true
	}
	var drivers []HoldingShockDriver
	byID := map[int]*EventImpactProfile{}
	for i := range profiles {
		p := &profiles[i]
		if !want[p.TaxonomyCategory] {
			continue
		}
		eff := p.CurrentDecay.EffectiveImpact
		drivers = append(drivers, HoldingShockDriver{ProfileID: p.ID, EventTitle: p.Title, TaxonomyCode: p.TaxonomyCode, Direction: *dirOr(eff), DecayedShock: eff})
		byID[p.ID] = p
	}
	pending := false
	for _, x := range cats {
		if _, wait := u.impactFor(x, asOf); wait {
			pending = true
		}
	}
	c.EventCount = len(drivers)
	if len(drivers) == 0 {
		c.Headline = "近期没有仍在生效的" + label + "消息"
		return c, pending
	}
	net := combineDrivers(drivers)
	c.Direction = dirOf(net, netDirectionMin)
	sort.SliceStable(drivers, func(i, j int) bool {
		return math.Abs(drivers[i].DecayedShock*drivers[i].CountedWeight) > math.Abs(drivers[j].DecayedShock*drivers[j].CountedWeight)
	})
	var effects []impact.Effect
	vol, kept, horizon := 0.0, 0, 0
	for _, d := range drivers {
		if d.CountedWeight == 0 {
			continue
		}
		p := byID[d.ProfileID]
		kept++
		if len(c.Events) < maxCellEvents {
			c.Events = append(c.Events, CellEvent{ProfileID: p.ID, Title: p.Title, Taxonomy: p.TaxonomyName, Direction: d.Direction, Counted: d.CountedWeight, At: p.CreatedAt})
		}
		if kept > 20 || p.Direction == nil {
			continue
		}
		a := u.assessProfile(ctx, p, "", nil, false, nil, asOf)
		if kept == 1 {
			c.ValidLabel = halfLifeText(a)
		}
		if a.Remaining == nil {
			continue
		}
		effects = append(effects, impact.Effect{
			ID: fmt.Sprint(p.ID), Type: strings.Join(a.Path, "|"), Subject: indexSymbol, Theta: a.Remaining.MeanBP, SE: a.Remaining.SEBP,
			NEff: a.NEff, Quality: 1, Novelty: 1, Exposure: 1,
		})
		if snap, _ := u.impactFor(p.TaxonomyCategory, asOf); snap != nil {
			vol = snap.indexVol
		}
		horizon = max(horizon, a.HorizonDays)
		if len(effects) == 1 || a.Grade > c.Grade { // 合并结果的可信度取最弱的一条
			c.Grade = a.Grade
		}
	}
	if len(effects) > 0 {
		e := impact.Combine(effects, vol*math.Sqrt(float64(horizon))*1e4, 0, nil)
		c.MeanBP, c.Lo80, c.Hi80 = &e.MeanBP, &e.PredLo80, &e.PredHi80
		c.Target = fmt.Sprintf("沪深 300 未来 %d 个交易日", horizon)
		c.GradeLabel = c.Grade.Label()
	}
	word := "多空相抵，方向不明"
	if c.Direction != nil && *c.Direction > 0 {
		word = "合计偏利好"
	} else if c.Direction != nil {
		word = "合计偏利空"
	}
	c.Headline = fmt.Sprintf("%d 条消息在生效，%s", kept, word)
	return c, pending
}

func dirOr(v float64) *int8 {
	d := int8(1)
	if v < 0 {
		d = -1
	}
	return &d
}

func halfLifeText(a *impact.Assessment) string {
	switch {
	case a.HalfLifeSource == "uncertain" || a.HalfLifeDays == nil:
		return "持续时间不确定"
	case a.HalfLifeSource == "measured":
		return fmt.Sprintf("约 %.1f 个交易日影响减半（历史拟合）", *a.HalfLifeDays)
	}
	return fmt.Sprintf("约 %.1f 个交易日影响减半（专家假设）", *a.HalfLifeDays)
}

// percentile 是 v 在 hist 里的分位，0..1。
func percentile(hist []float64, v float64) float64 {
	n := 0
	for _, h := range hist {
		if h < v {
			n++
		}
	}
	return float64(n) / float64(len(hist))
}

// extreme 只在明显偏离近期常态时给方向。
func extreme(p float64) *int8 {
	switch {
	case p >= 0.8:
		return dirOr(1)
	case p <= 0.2:
		return dirOr(-1)
	}
	return nil
}

func (u *Usecase) pulseCells(ctx context.Context, lab ImpactLabStore, asOf time.Time) (funds, mood ImpactCell) {
	funds, mood = newCell("funds", "资金", "state"), newCell("mood", "情绪", "state")
	for _, c := range []*ImpactCell{&funds, &mood} {
		c.GradeLabel, c.ValidLabel = "当前状态", "描述最近一次读数，不是预测"
	}
	funds.Missing = append(funds.Missing, "北向资金当日净买入（已停止公布）")
	days, err := lab.LoadPulseDays(ctx, asOf.AddDate(0, 0, -pulseWindow*2), asOf)
	if err != nil {
		u.log.Warnf("impact today: pulse unavailable: %v", err)
		funds.Headline, mood.Headline = "资金数据没取到", "情绪数据没取到"
		return funds, mood
	}
	closed := prevSession(asOf)
	if isTradingDay(asOf) && asOf.Hour() >= 16 {
		closed = dayStart(asOf)
	}
	// 资金：融资净买入为主，成交额为辅。融资数据次日早上才公布，晚一天是正常的。
	pick := func(get func(PulseDay) *float64) (last *float64, date time.Time, hist []float64) {
		for _, d := range days {
			if v := get(d); v != nil {
				if last != nil {
					hist = append(hist, *last)
				}
				last, date = v, d.Date
			}
		}
		if len(hist) > pulseWindow {
			hist = hist[len(hist)-pulseWindow:]
		}
		return last, date, hist
	}
	yi := func(v *float64) *float64 { x := round4(*v / 1e8); return &x }
	if v, date, hist := pick(func(d PulseDay) *float64 { return d.MarginNetBuy }); v != nil {
		word := "融资净买入"
		if *v < 0 {
			word = "融资净偿还"
		}
		funds.DataDate = date.Format("2006-01-02")
		funds.Stale = date.Before(prevSession(closed))
		funds.Headline = fmt.Sprintf("%s %.1f 亿元", word, math.Abs(*v)/1e8)
		note := "历史不足 20 天，无法比较"
		if len(hist) >= pulseMinDays {
			p := percentile(hist, *v)
			note = fmt.Sprintf("高于近 %d 日里 %.0f%% 的日子", len(hist), p*100)
			if d := extreme(p); d != nil && float64(*d)**v > 0 {
				funds.Direction = d
			}
			funds.Headline += "，" + note
		}
		funds.Drivers = append(funds.Drivers, CellDriver{Name: "融资净买入", Value: yi(v), Unit: "yi", Note: note})
	} else {
		funds.Headline = "没有融资数据"
		funds.Missing = append(funds.Missing, "融资买入与偿还")
	}
	if v, date, hist := pick(func(d PulseDay) *float64 { return d.Amount }); v != nil {
		dr := CellDriver{Name: "两市成交额", Value: yi(v), Unit: "yi", Note: date.Format("01-02")}
		if len(hist) >= pulseMinDays {
			m := 0.0
			for _, h := range hist[len(hist)-pulseMinDays:] {
				m += h / pulseMinDays
			}
			dr.Note = fmt.Sprintf("较 20 日均值 %+.0f%%", (*v/m-1)*100)
		}
		funds.Drivers = append(funds.Drivers, dr)
	}
	ratio := func(d PulseDay) *float64 {
		if d.Advance == nil || d.Decline == nil || *d.Advance+*d.Decline == 0 {
			return nil
		}
		x := float64(*d.Advance) / float64(*d.Advance+*d.Decline)
		return &x
	}
	v, date, hist := pick(ratio)
	if v == nil {
		mood.Headline = "没有涨跌家数"
		mood.Missing = append(mood.Missing, "涨跌家数")
		return funds, mood
	}
	mood.DataDate, mood.Stale = date.Format("2006-01-02"), date.Before(closed)
	pct := round4(*v * 100)
	mood.Headline = fmt.Sprintf("上涨家数占 %.0f%%", pct)
	dr := CellDriver{Name: "上涨家数占比", Value: &pct, Unit: "pct", Note: "历史不足 20 天，无法比较"}
	if len(hist) >= pulseMinDays {
		p := percentile(hist, *v)
		dr.Note = fmt.Sprintf("高于近 %d 日里 %.0f%% 的日子", len(hist), p*100)
		mood.Direction = extreme(p)
		mood.Headline += "，" + dr.Note
	}
	mood.Drivers = append(mood.Drivers, dr)
	for _, d := range days {
		if !d.Date.Equal(date) {
			continue
		}
		count := func(name string, n *int) {
			if n != nil {
				x := float64(*n)
				mood.Drivers = append(mood.Drivers, CellDriver{Name: name, Value: &x, Unit: "count"})
			}
		}
		count("涨停", d.LimitUp)
		count("跌停", d.LimitDown)
		if d.BrokenRate != nil {
			x := round4(*d.BrokenRate * 100)
			mood.Drivers = append(mood.Drivers, CellDriver{Name: "炸板率", Value: &x, Unit: "pct"})
		}
	}
	return funds, mood
}

// impactSectors 把各事件的传导结果按行业合并。
func (u *Usecase) impactSectors(profiles []EventImpactProfile, asOf time.Time) []ImpactSector {
	type agg struct {
		name    string
		drivers []HoldingShockDriver
		hits    map[int]PropagationHit
		grade   impact.Grade
		allOK   bool
		effects []impact.Effect
		noise   float64
	}
	groups := map[string]*agg{}
	byID := map[int]*EventImpactProfile{}
	for i := range profiles {
		p := &profiles[i]
		if p.Direction == nil {
			continue
		}
		byID[p.ID] = p
		for _, h := range p.Propagations {
			if h.TargetType != "sector" || h.Direction == 0 || h.HopCount > 2 {
				continue
			}
			g := groups[h.TargetKey]
			if g == nil {
				g = &agg{name: h.TargetName, hits: map[int]PropagationHit{}, grade: impact.GradeA, allOK: true}
				groups[h.TargetKey] = g
			}
			if _, dup := g.hits[p.ID]; dup {
				continue
			}
			g.hits[p.ID] = h
			g.drivers = append(g.drivers, HoldingShockDriver{
				ProfileID: p.ID, EventTitle: p.Title, TaxonomyCode: p.TaxonomyCode, Direction: h.Direction,
				DecayedShock: float64(h.Direction) * math.Abs(h.PropagatedScore*p.CurrentDecay.EffectiveImpact/math.Max(1, math.Abs(deref(p.InitialMagnitude)))),
			})
		}
	}
	out := make([]ImpactSector, 0, len(groups))
	for key, g := range groups {
		net := combineDrivers(g.drivers)
		s := ImpactSector{Key: key, Name: strings.TrimRight(g.name, "ⅠⅡⅢ"), Direction: *dirOr(net), Strength: math.Abs(net), Grade: impact.GradeD, Events: []CellEvent{}}
		sort.SliceStable(g.drivers, func(i, j int) bool { return math.Abs(g.drivers[i].DecayedShock) > math.Abs(g.drivers[j].DecayedShock) })
		for _, d := range g.drivers {
			if d.CountedWeight == 0 {
				continue
			}
			p, h := byID[d.ProfileID], g.hits[d.ProfileID]
			if len(s.Events) < maxCellEvents {
				s.Events = append(s.Events, CellEvent{ProfileID: p.ID, Title: p.Title, Taxonomy: p.TaxonomyName, Direction: h.Direction, Counted: d.CountedWeight, Path: pathText(h), At: p.CreatedAt})
			}
			snap, _ := u.impactFor(p.TaxonomyCategory, asOf)
			if snap == nil {
				continue
			}
			path := eventPath(p.TaxonomyCode, "")
			prior := impact.LookupPrior(path)
			hz := nearestHorizon(prior.Horizon)
			share := impact.RemainingShare(MarketElapsed(p.CreatedAt, asOf).Hours()/24, prior.HalfLife, float64(hz))
			nov := 1.0
			if p.NoveltyScore != nil {
				nov = clamp(*p.NoveltyScore/100, 0, 1)
			}
			est, coef, ok := snap.sectorEstimate(path, key, h.Direction, hz, hz, share, p.CredibilityWt, nov)
			if !ok {
				continue
			}
			g.allOK = g.allOK && coef.Discovered && coef.Post > 0
			if coef.Grade > g.grade {
				g.grade = coef.Grade
			}
			g.noise = math.Max(g.noise, snap.sectorVol[key]*math.Sqrt(float64(hz))*1e4)
			g.effects = append(g.effects, impact.Effect{
				ID: fmt.Sprint(p.ID), Type: strings.Join(path, "|"), Subject: key, Theta: est.MeanBP, SE: est.SEBP, NEff: coef.NEff, Quality: 1, Novelty: 1, Exposure: 1,
			})
		}
		if len(g.effects) > 0 {
			e := impact.Combine(g.effects, g.noise, impactCostBP, nil)
			s.Estimate, s.Grade, s.Verified = &e, g.grade, g.allOK
		}
		out = append(out, s)
	}
	// 有历史样本的排在只有经验判断的前面。
	sort.SliceStable(out, func(i, j int) bool {
		if a, b := out[i].Estimate != nil, out[j].Estimate != nil; a != b {
			return a
		}
		if out[i].Strength != out[j].Strength {
			return out[i].Strength > out[j].Strength
		}
		return out[i].Key < out[j].Key
	})
	return out[:min(len(out), maxImpactSectors)]
}

func (u *Usecase) impactHoldings(ctx context.Context, lab ImpactLabStore, book string, asOf time.Time) ([]ImpactHolding, error) {
	rep, err := u.ComputeHoldingShock(ctx, book, asOf, int(impactTodayWindow.Hours()))
	if err != nil {
		return nil, err
	}
	out := []ImpactHolding{}
	var syms []string
	for _, it := range rep.Items {
		if len(it.Drivers) == 0 && it.Impact == nil {
			continue
		}
		h := ImpactHolding{Symbol: it.Symbol, Name: it.Name, Quantity: it.Quantity, Impact: it.Impact, Events: []CellEvent{}, Exposures: []CompanyExposure{}}
		if it.NetShockScore != nil {
			if d := dirOf(*it.NetShockScore, netDirectionMin); d != nil {
				h.Direction = *d
			}
		}
		for _, d := range it.Drivers {
			if d.CountedWeight == 0 || len(h.Events) >= maxCellEvents {
				continue
			}
			h.Events = append(h.Events, CellEvent{ProfileID: d.ProfileID, Title: d.EventTitle, Taxonomy: d.TaxonomyCode, Direction: d.Direction, Counted: d.CountedWeight, Path: d.TargetNodeName})
		}
		out = append(out, h)
		syms = append(syms, it.Symbol)
	}
	if len(syms) == 0 {
		return out, nil
	}
	if ex, err := lab.ListExposures(ctx, syms, asOf); err != nil {
		u.log.Warnf("impact today: exposures unavailable: %v", err)
	} else {
		for i := range out {
			for _, e := range ex {
				if e.Symbol == out[i].Symbol {
					out[i].Exposures = append(out[i].Exposures, e)
				}
			}
		}
	}
	// 需要动手的排在前面。
	rank := func(h ImpactHolding) int {
		if h.Impact == nil {
			return -1
		}
		return actionRank[h.Impact.Decision.Action]
	}
	sort.SliceStable(out, func(i, j int) bool { return rank(out[i]) > rank(out[j]) })
	return out, nil
}
