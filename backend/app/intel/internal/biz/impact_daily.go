package biz

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"server/pkg/impact"
	"server/pkg/tradecal"
)

// 收盘后任务：到期窗口的异常收益 → 重估系数 → 冻结当日预测 → 对账到期预测 → 校准。每一步都可重跑。

const (
	forecastsPerRun   = 200
	settlePerRun      = 1000
	settleGrace       = 20 * 24 * time.Hour // 到期后停牌太久就作废，不无限期挂着
	calibLookback     = 400 * 24 * time.Hour
	calibTTL          = 10 * time.Minute
	statusTampered    = "tampered"
	sectorsPerProfile = 3
)

// ImpactRunReport 是一次收盘后任务的结果。
type ImpactRunReport struct {
	Day       time.Time      `json:"day"`
	Returns   int            `json:"returns"`
	Coefs     int            `json:"coefs"`
	Forecasts int            `json:"forecasts"`
	Settled   int            `json:"settled"`
	Voided    int            `json:"voided"`
	Skipped   map[string]int `json:"skipped"`
	Failed    []string       `json:"failed"` // 哪些大类没估出来
}

// ErrNotReady 表示当天收盘行情还没到，任务稍后重试。
var ErrNotReady = errors.New("impact: 当日收盘行情还没到")

// RunImpactDaily 执行收盘后任务。now 所在日须为交易日且已收盘。
func (u *Usecase) RunImpactDaily(ctx context.Context, now time.Time) (*ImpactRunReport, error) {
	lab, err := u.labStore()
	if err != nil {
		return nil, err
	}
	store := u.historyStore()
	if store == nil {
		return nil, fmt.Errorf("%w: 当前存储没有历史行情", ErrInvalid)
	}
	now = now.In(tradecal.Shanghai())
	day := dayStart(now)
	if !isTradingDay(day) || now.Before(day.Add(sessionClose)) {
		return nil, fmt.Errorf("%w: 收盘后任务只能在交易日 15:00 之后运行", ErrInvalid)
	}
	until := day.AddDate(0, 0, 1)
	market, err := store.LoadMarketDays(ctx, day.AddDate(0, 0, -20), until)
	if err != nil {
		return nil, err
	}
	if len(market) == 0 || !dayStart(market[len(market)-1].Date).Equal(day) {
		return nil, ErrNotReady
	}
	rep := &ImpactRunReport{Day: day, Skipped: map[string]int{}, Failed: []string{}}
	var firstErr error
	for _, cat := range impactCategories {
		snap, err := buildImpactSnapshot(ctx, store, cat, until)
		if err == nil {
			err = lab.SaveAbnormalReturns(ctx, snap.returns)
		}
		var rows []CoefRow
		if err == nil {
			rows = snap.coefRows()
			err = lab.SaveCoefs(ctx, rows)
		}
		if err != nil {
			// 一类估不出来不影响其他类，也不影响对账；整个任务仍按失败返回，由调度器重试。
			u.log.Errorf("impact daily: category=%s: %v", cat, err)
			rep.Failed = append(rep.Failed, cat)
			firstErr = errors.Join(firstErr, fmt.Errorf("%s: %w", cat, err))
			if ctx.Err() != nil {
				return rep, firstErr
			}
			continue
		}
		rep.Returns += len(snap.returns)
		rep.Coefs += len(rows)
		for k, n := range snap.skipped {
			rep.Skipped[k] += n
		}
		snap.returns = nil // 已落表，不占内存
		u.impact.put(snapshotKey(cat, until), snap, u.Now())
	}
	if rep.Settled, rep.Voided, err = u.settleForecasts(ctx, lab, store, now); err != nil {
		return rep, errors.Join(firstErr, err)
	}
	u.calib.reset() // 先对账再预测，当天的动作就能用上最新的校准
	if rep.Forecasts, err = u.freezeForecasts(ctx, lab, now); err != nil {
		return rep, errors.Join(firstErr, err)
	}
	return rep, firstErr
}

func (c *impactCache) put(key string, snap *impactSnapshot, at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		c.items, c.running, c.failed = map[string]*impactSnapshot{}, map[string]bool{}, map[string]time.Time{}
	}
	snap.builtAt = at
	c.items[key] = snap
}

// tradingDaysBetween 数 (from, to] 里的交易日。
func tradingDaysBetween(from, to time.Time) int {
	n := 0
	for d := dayStart(from).AddDate(0, 0, 1); !d.After(to); d = d.AddDate(0, 0, 1) {
		if isTradingDay(d) {
			n++
		}
	}
	return n
}

func addTradingDays(from time.Time, n int) time.Time {
	d := dayStart(from)
	for i := 0; i < maxClockDays && n > 0; i++ {
		d = d.AddDate(0, 0, 1)
		if isTradingDay(d) {
			n--
		}
	}
	return d
}

// freezeForecasts 冻结上一个交易日收盘以来新事件的预测。只有实测幅度的才冻结：没有数字的结论无从对账。
func (u *Usecase) freezeForecasts(ctx context.Context, lab ImpactLabStore, now time.Time) (int, error) {
	store, err := u.eventImpactStore()
	if err != nil {
		return 0, err
	}
	day := dayStart(now)
	profiles, err := store.ListRecentEventProfiles(ctx, ProfileWindow{Since: prevSession(day).Add(sessionClose), Until: now, Limit: shockMaxProfiles})
	if err != nil {
		return 0, err
	}
	ids := make([]int, 0, len(profiles))
	for _, p := range profiles {
		ids = append(ids, p.ClusterID)
	}
	kinds, err := u.historyStore().ClusterEventTypes(ctx, ids)
	if err != nil {
		return 0, err
	}
	links := map[int][]string{}
	if s, ok := u.repo.(HoldingShockStore); ok {
		if links, err = s.ListDirectClusterLinks(ctx, ids); err != nil {
			return 0, err
		}
	}
	hits := u.loadHits(ctx, profiles)
	var rows []ForecastRow
	seen := map[string]bool{}
	for i := range profiles {
		p := &profiles[i]
		if p.Direction == nil || len(rows) >= forecastsPerRun {
			continue
		}
		p.Propagations = hits[p.ID]
		a := u.assessWith(ctx, p, kinds[p.ClusterID], links[p.ClusterID], false, nil, now, true)
		snap, _ := u.impactFor(p.TaxonomyCategory, now)
		if snap == nil {
			continue
		}
		left := remainingDays(p.CreatedAt, now, a.HorizonDays)
		if left <= 0 {
			continue
		}
		type target struct {
			symbol string
			est    *impact.Estimate
			dir    int8
			path   []string
		}
		var targets []target
		switch {
		case p.TaxonomyCategory == "CORP":
			if len(links[p.ClusterID]) == 1 {
				targets = append(targets, target{links[p.ClusterID][0], a.Remaining, *p.Direction, a.Path})
			}
		default:
			targets = append(targets, target{indexSymbol, a.Remaining, *p.Direction, a.Path})
			for _, t := range a.Targets {
				if t.Kind == "sector" && t.Remaining != nil && len(targets) <= sectorsPerProfile {
					targets = append(targets, target{t.Code, t.Remaining, t.Direction, append(append([]string{}, a.Path[:min(2, len(a.Path))]...), t.Code)})
				}
			}
		}
		for _, t := range targets {
			key := fmt.Sprintf("%s|%s|%d", t.symbol, strings.Join(t.path, "|"), t.dir)
			if t.est == nil || seen[key] { // 同一天同一件事的多篇报道只冻结一条
				continue
			}
			f, err := impact.Freeze(impact.Forecast{
				ID: fmt.Sprintf("%d:%s:%s", p.ID, t.symbol, day.Format("20060102")), EventID: fmt.Sprint(p.ID), Symbol: t.symbol,
				Type: strings.Join(t.path, "|"), CoefVersion: snap.version, IssuedAt: now.Truncate(time.Microsecond), Horizon: left,
				DueAt: addTradingDays(day, left).Add(sessionClose), PointBP: t.est.MeanBP, Lo80: t.est.PredLo80, Hi80: t.est.PredHi80,
				ProbPositive: t.est.ProbPositive, Action: a.Decision.Action,
			})
			if err != nil {
				u.log.Warnf("impact daily: forecast not frozen: profile=%d symbol=%s: %v", p.ID, t.symbol, err)
				continue
			}
			seen[key] = true
			rows = append(rows, ForecastRow{Forecast: f, Side: t.dir, Grade: string(a.Grade), Title: p.Title})
		}
	}
	return lab.InsertForecasts(ctx, rows)
}

// remainingDays 是窗口还剩几个完整交易日。事件当天算第一天；收盘后的预测从下一个交易日起算。
func remainingDays(eventAt, now time.Time, horizon int) int {
	first := dayStart(digestStart(eventAt))
	done := 0
	if today := dayStart(now); !first.After(today) {
		done = 1 + tradingDaysBetween(first, today)
	}
	return horizon - done
}

func (u *Usecase) loadHits(ctx context.Context, profiles []EventImpactProfile) map[int][]PropagationHit {
	ids := make([]int, 0, len(profiles))
	for _, p := range profiles {
		ids = append(ids, p.ID)
	}
	if b, ok := u.repo.(batchHitStore); ok {
		if m, err := b.ListPropagationHitsFor(ctx, ids); err == nil {
			return m
		}
	}
	out := map[int][]PropagationHit{}
	if s, ok := u.repo.(CausalGraphStore); ok {
		for _, id := range ids {
			if h, err := s.ListPropagationHits(ctx, id); err == nil {
				out[id] = h
			}
		}
	}
	return out
}

// settleForecasts 给到期预测对账。买不进、卖不出、停牌的作废并写明原因，不当成 0 收益。
func (u *Usecase) settleForecasts(ctx context.Context, lab ImpactLabStore, store EventHistoryStore, now time.Time) (settled, voided int, err error) {
	due, err := lab.DueForecasts(ctx, now, settlePerRun)
	if err != nil || len(due) == 0 {
		return 0, 0, err
	}
	first := due[0].IssuedAt
	var stocks, sectors []string
	seen := map[string]bool{}
	for _, f := range due {
		if f.IssuedAt.Before(first) {
			first = f.IssuedAt
		}
		if seen[f.Symbol] || f.Symbol == indexSymbol {
			continue
		}
		seen[f.Symbol] = true
		if _, ok := sectorNodes[f.Symbol]; ok {
			sectors = append(sectors, f.Symbol)
		} else {
			stocks = append(stocks, f.Symbol)
		}
	}
	from := first.Add(-estLookback)
	market, err := store.LoadMarketDays(ctx, from, now)
	if err != nil {
		return 0, 0, err
	}
	bars := map[string][]impact.Bar{}
	for lo := 0; lo < len(stocks); lo += barChunk {
		part, err := store.LoadDailyBars(ctx, stocks[lo:min(lo+barChunk, len(stocks))], from, now)
		if err != nil {
			return 0, 0, err
		}
		for k, v := range part {
			bars[k] = v
		}
	}
	sectorBars, err := loadNodeBars(ctx, lab, sectors, from, now)
	if err != nil {
		return 0, 0, err
	}
	for k, v := range sectorBars {
		bars[k] = v
	}
	indexBars, flat := indexStudy(market)
	for _, f := range due {
		b, m := bars[f.Symbol], market
		if f.Symbol == indexSymbol {
			b, m = indexBars, flat
		}
		realized, status := realizedReturn(f, b, m, market)
		switch {
		case !f.Verify():
			realized, status = nil, statusTampered
		case status == impact.StatusOK:
			if _, err := impact.Settle(f.Forecast, realized, now); err != nil {
				u.log.Warnf("impact daily: settle %s: %v", f.ID, err)
				continue
			}
		case now.Before(f.DueAt.Add(settleGrace)):
			continue // 停牌或跌停封死，再等等
		}
		if err := lab.InsertSettlement(ctx, f.ID, status, realized, now); err != nil {
			return settled, voided, err
		}
		if status == impact.StatusOK {
			settled++
		} else {
			voided++
		}
	}
	return settled, voided, nil
}

// realizedReturn 用与估计系数相同的口径算实际超额收益（bp）。
func realizedReturn(f ForecastRow, bars []impact.Bar, bench, market []impact.MarketDay) (*float64, string) {
	if strings.HasPrefix(f.Type, overseasType+"|") {
		day := dayStart(f.DueAt)
		for _, d := range market {
			if !dayStart(d.Date).Equal(day) {
				continue
			}
			if d.Open == nil {
				return nil, impact.StatusNoBars
			}
			v := *d.Open * 1e4
			if strings.HasSuffix(f.Type, overnightIntraday) {
				v = ((1+d.Return)/(1+*d.Open) - 1) * 1e4
			}
			return &v, impact.StatusOK
		}
		return nil, impact.StatusNoBars
	}
	cfg := impact.DefaultStudyConfig()
	cfg.Horizons, cfg.RoundTripCost = []int{f.Horizon}, 0
	r := impact.Study(impact.EventInput{AvailableAt: f.IssuedAt.In(tradecal.Shanghai()), Side: f.Side}, bars, bench, cfg)
	if r.Status != impact.StatusOK {
		return nil, r.Status
	}
	w, _ := r.Window(f.Horizon)
	if w.Tradable == nil {
		return nil, w.TradableStatus
	}
	v := *w.Tradable * 1e4
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil, impact.StatusNoBars
	}
	return &v, impact.StatusOK
}

// calibCache 缓存各类预测的对账成绩，避免每条事件都查一遍。
type calibCache struct {
	mu     sync.Mutex
	at     time.Time
	byType map[string]*impact.Calibration
}

func (c *calibCache) reset() {
	c.mu.Lock()
	c.at = time.Time{}
	c.mu.Unlock()
}

// calibKey 取类型路径的前两级作为一类。
func calibKey(typePath string) string {
	parts := strings.SplitN(typePath, "|", 3)
	return strings.Join(parts[:min(2, len(parts))], "|")
}

func settlementsByType(rows []ForecastRow) map[string][]impact.Settlement {
	out := map[string][]impact.Settlement{}
	for _, r := range rows {
		if r.Status != impact.StatusOK || r.RealizedBP == nil || !r.Verify() {
			continue
		}
		k := calibKey(r.Type)
		out[k] = append(out[k], impact.Settlement{Forecast: r.Forecast, RealizedBP: *r.RealizedBP, SettledAt: deref(r.SettledAt)})
	}
	return out
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// calibrationFor 返回这一类预测的对账成绩，没有记录返回 nil。读取失败按没有处理：后果只是不允许加分。
func (u *Usecase) calibrationFor(ctx context.Context, path []string) *impact.Calibration {
	lab, ok := u.repo.(ImpactLabStore)
	if !ok {
		return nil
	}
	c := &u.calib
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.at.IsZero() || u.Now().Sub(c.at) >= calibTTL {
		rows, err := lab.ListForecasts(ctx, u.Now().Add(-calibLookback), 0)
		if err != nil {
			u.log.Warnf("impact calibration not refreshed: %v", err)
			return nil
		}
		c.byType = map[string]*impact.Calibration{}
		for k, s := range settlementsByType(rows) {
			v := impact.Calibrate(s)
			c.byType[k] = &v
		}
		c.at = u.Now()
	}
	return c.byType[calibKey(strings.Join(path, "|"))]
}
