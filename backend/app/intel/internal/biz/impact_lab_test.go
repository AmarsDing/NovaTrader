package biz

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"
	"time"

	"server/pkg/impact"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

// labMem 是影响因子引擎的内存存储。
type labMem struct {
	*historyMem
	topics    []TopicEvent
	sectors   map[string][]impact.Bar // 按行业名
	closes    map[string][]OverseasClose
	pulse     []PulseDay
	coefs     []CoefRow
	returns   []AbnormalReturn
	forecasts []ForecastRow
	exposures []CompanyExposure
	leaders   map[string][]SectorStock
}

func (s *labMem) ListHistoricalTopicEvents(_ context.Context, category string, since, until time.Time, _ int) ([]TopicEvent, error) {
	s.see(until)
	var out []TopicEvent
	for _, e := range s.topics {
		if strings.HasPrefix(e.TaxonomyCode, category+"_") && e.AvailableAt.Before(until) && !e.AvailableAt.Before(since) {
			out = append(out, e)
		}
	}
	return out, nil
}
func (s *labMem) LoadSectorBars(_ context.Context, names []string, from, until time.Time) (map[string][]impact.Bar, error) {
	s.see(until)
	out := map[string][]impact.Bar{}
	for _, n := range names {
		for _, b := range s.sectors[n] {
			if !b.Date.Before(from) && b.Date.Before(closedDay(until)) {
				out[n] = append(out[n], b)
			}
		}
	}
	return out, nil
}
func (s *labMem) LoadOverseasCloses(_ context.Context, codes []string, _, until time.Time) (map[string][]OverseasClose, error) {
	out := map[string][]OverseasClose{}
	for _, c := range codes {
		for _, q := range s.closes[c] {
			if !q.Day.After(until) {
				out[c] = append(out[c], q)
			}
		}
	}
	return out, nil
}
func (s *labMem) LoadPulseDays(context.Context, time.Time, time.Time) ([]PulseDay, error) {
	return s.pulse, nil
}
func (s *labMem) SectorStocks(context.Context, []string, time.Time) (map[string][]SectorStock, error) {
	return s.leaders, nil
}
func (s *labMem) StockNames(context.Context, []string) (map[string]string, error) {
	return map[string]string{}, nil
}
func (s *labMem) SaveAbnormalReturns(_ context.Context, rows []AbnormalReturn) error {
	s.returns = append(s.returns, rows...)
	return nil
}
func (s *labMem) SaveCoefs(_ context.Context, rows []CoefRow) error {
	s.coefs = append(s.coefs, rows...)
	return nil
}
func (s *labMem) LatestCoefs(context.Context, string) ([]CoefRow, error) { return s.coefs, nil }
func (s *labMem) InsertForecasts(_ context.Context, rows []ForecastRow) (int, error) {
	n := 0
next:
	for _, r := range rows {
		for _, old := range s.forecasts {
			if old.ID == r.ID {
				continue next
			}
		}
		s.forecasts = append(s.forecasts, r)
		n++
	}
	return n, nil
}
func (s *labMem) DueForecasts(_ context.Context, now time.Time, _ int) ([]ForecastRow, error) {
	var out []ForecastRow
	for _, f := range s.forecasts {
		if f.Status == "" && !f.DueAt.After(now) {
			out = append(out, f)
		}
	}
	return out, nil
}
func (s *labMem) InsertSettlement(_ context.Context, id, status string, bp *float64, at time.Time) error {
	for i := range s.forecasts {
		if s.forecasts[i].ID == id {
			s.forecasts[i].Status, s.forecasts[i].RealizedBP, s.forecasts[i].SettledAt = status, bp, &at
		}
	}
	return nil
}
func (s *labMem) ListForecasts(context.Context, time.Time, int) ([]ForecastRow, error) {
	return s.forecasts, nil
}
func (s *labMem) ListExposures(context.Context, []string, time.Time) ([]CompanyExposure, error) {
	return s.exposures, nil
}
func (s *labMem) SaveExposure(_ context.Context, e CompanyExposure) error {
	s.exposures = append(s.exposures, e)
	return nil
}

// closedDay 与 data 层口径一致：收盘后包含当天。
func closedDay(until time.Time) time.Time {
	d := dayStart(until)
	if until.In(tradecal.Shanghai()).Hour() >= 15 {
		return d.AddDate(0, 0, 1)
	}
	return d
}

func (s *labMem) LoadDailyBars(_ context.Context, symbols []string, from, until time.Time) (map[string][]impact.Bar, error) {
	s.see(until)
	out := map[string][]impact.Bar{}
	for _, sym := range symbols {
		for _, b := range s.bars[sym] {
			if !b.Date.Before(from) && b.Date.Before(closedDay(until)) {
				out[sym] = append(out[sym], b)
			}
		}
	}
	return out, nil
}
func (s *labMem) LoadMarketDays(_ context.Context, from, until time.Time) ([]impact.MarketDay, error) {
	s.see(until)
	var out []impact.MarketDay
	for _, d := range s.market {
		if !d.Date.Before(from) && d.Date.Before(closedDay(until)) {
			out = append(out, d)
		}
	}
	return out, nil
}

var labStart = time.Date(2024, 9, 2, 0, 0, 0, 0, tradecal.Shanghai())

// newLabUsecase 造到 2026-12-31 的指数行情；开盘跳空 = 0.3 × 前夜标普涨跌 + 噪声。
func newLabUsecase(t *testing.T, now time.Time) (*Usecase, *labMem) {
	t.Helper()
	st := &labMem{
		historyMem: &historyMem{fullMemStore: newFullMemStore(), bars: map[string][]impact.Bar{}, kinds: map[int]string{}},
		sectors:    map[string][]impact.Bar{}, closes: map[string][]OverseasClose{}, leaders: map[string][]SectorStock{},
	}
	u := NewUsecase(st, nil, nil, log.DefaultLogger)
	u.Now = func() time.Time { return now }
	u.impact.sync = true
	rng := rand.New(rand.NewSource(11))
	spx := 5000.0
	var lastMove float64
	for d := labStart; !d.After(time.Date(2026, 12, 31, 0, 0, 0, 0, tradecal.Shanghai())); d = d.AddDate(0, 0, 1) {
		if isTradingDay(d) {
			open := 0.3*lastMove + 0.002*rng.NormFloat64()
			st.market = append(st.market, impact.MarketDay{Date: d, Open: &open, Return: (1+open)*(1+0.008*rng.NormFloat64()) - 1})
			lastMove = 0
		}
		if wd := d.Weekday(); wd != time.Saturday && wd != time.Sunday {
			r := 0.011 * rng.NormFloat64()
			spx *= 1 + r
			lastMove = (1+lastMove)*(1+r) - 1
			st.closes["SPX"] = append(st.closes["SPX"], OverseasClose{Day: d, Close: spx})
		}
	}
	return u, st
}

func (s *labMem) indexOf(day time.Time) int {
	for i, d := range s.market {
		if d.Date.Equal(dayStart(day)) {
			return i
		}
	}
	return -1
}

// addStock 造一只股票，事件日起 3 天每天多跌 shock/3。
func (s *labMem) addStock(sym string, day0 int, shock float64, rng *rand.Rand) {
	px := 10.0
	for k, m := range s.market {
		r := m.Return + 0.018*rng.NormFloat64()
		if k >= day0 && k < day0+3 {
			r += shock / 3
		}
		open := px * (1 + *m.Open)
		c := px * (1 + r)
		s.bars[sym] = append(s.bars[sym], impact.Bar{Date: m.Date, Open: open, High: math.Max(open, c), Low: math.Min(open, c), Close: c, PreClose: px, Volume: 1})
		px = c
	}
}

func evening(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 18, 40, 0, 0, tradecal.Shanghai())
}

func TestRunImpactDailyFreezesThenSettles(t *testing.T) {
	now := evening(2026, 12, 10)
	u, st := newLabUsecase(t, now)
	ctx := context.Background()
	rng := rand.New(rand.NewSource(3))
	today := st.indexOf(now)
	for i := 0; i < 160; i++ {
		sym, day0 := fmt.Sprintf("60%04d.SH", i), today-30-(i*2)%200
		st.addStock(sym, day0, -0.04, rng)
		st.events = append(st.events, HistoricalEvent{ProfileID: 10000 + i, TaxonomyCode: "CORP_CAPITAL_ACTION", EventType: EventHoldingDecrease, Symbol: sym, Direction: -1,
			AvailableAt: st.market[day0].Date.Add(8 * time.Hour)})
	}
	// 当天盘后出的减持公告，明天起跌。
	st.addStock("601999.SH", today+1, -0.04, rng)
	st.links = map[int][]string{700: {"601999.SH"}}
	st.kinds[700] = EventHoldingDecrease
	analyze(t, u, EventAnalyzeInput{ClusterID: 700, Title: "控股股东拟减持不超过3%股份", Kind: KindAnnouncement, Source: "cninfo", Sentiment: -0.5, Importance: 3, PublishTime: now.Add(-time.Hour)})

	rep, err := u.RunImpactDaily(ctx, now)
	if err != nil || len(rep.Failed) > 0 {
		t.Fatalf("report %+v err %v", rep, err)
	}
	if rep.Returns == 0 || rep.Coefs == 0 || rep.Forecasts != 1 {
		t.Fatalf("report = %+v", rep)
	}
	f := st.forecasts[0]
	if f.PointBP >= -50 || f.Lo80 >= f.PointBP || f.Hi80 <= f.PointBP || !f.Verify() || f.Symbol != "601999.SH" || f.CoefVersion != "local-20261211" {
		t.Fatalf("forecast = %+v", f)
	}
	if want := addTradingDays(now, f.Horizon).Add(sessionClose); !f.DueAt.Equal(want) {
		t.Errorf("due %s want %s", f.DueAt, want)
	}
	if st.latest.After(evening(2026, 12, 10).AddDate(0, 0, 1)) {
		t.Errorf("read data up to %s", st.latest)
	}
	again, err := u.RunImpactDaily(ctx, now)
	if err != nil || again.Forecasts != 0 || len(st.forecasts) != 1 || st.forecasts[0].Digest != f.Digest {
		t.Fatalf("rerun must not touch issued forecasts: %+v err %v", again, err)
	}

	later := f.DueAt.Add(4 * time.Hour)
	u.Now = func() time.Time { return later }
	rep, err = u.RunImpactDaily(ctx, later)
	if err != nil || rep.Settled != 1 {
		t.Fatalf("report %+v err %v", rep, err)
	}
	got := st.forecasts[0]
	if got.Status != impact.StatusOK || got.RealizedBP == nil || *got.RealizedBP > 100 || *got.RealizedBP < -1200 {
		t.Fatalf("settled = %+v bp=%v", got.Status, deref(got.RealizedBP))
	}
	cal, err := u.ImpactCalibration(ctx)
	if err != nil || cal.Overall.N != 1 || cal.Overall.Ready || len(cal.Groups) != 1 || cal.Groups[0].Label == "" || len(cal.Recent) != 1 {
		t.Fatalf("calibration = %+v err %v", cal, err)
	}
}

func TestRunImpactDailyWaitsForClose(t *testing.T) {
	now := evening(2026, 12, 10)
	u, st := newLabUsecase(t, now)
	if _, err := u.RunImpactDaily(context.Background(), now.Add(-6*time.Hour)); !errors.Is(err, ErrInvalid) {
		t.Errorf("intraday run: %v", err)
	}
	st.market = st.market[:st.indexOf(now)]
	if _, err := u.RunImpactDaily(context.Background(), now); !errors.Is(err, ErrNotReady) {
		t.Errorf("without today's bar: %v", err)
	}
}

func TestTamperedForecastIsVoided(t *testing.T) {
	now := evening(2026, 12, 10)
	u, st := newLabUsecase(t, now)
	if n, err := u.RunImpactOvernight(context.Background(), time.Date(2026, 12, 10, 8, 55, 0, 0, tradecal.Shanghai())); err != nil || n != 2 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	st.forecasts[0].PointBP += 10
	rep, err := u.RunImpactDaily(context.Background(), now)
	if err != nil || rep.Settled != 1 || rep.Voided != 1 || st.forecasts[0].Status != statusTampered || st.forecasts[0].RealizedBP != nil {
		t.Fatalf("report %+v status %q err %v", rep, st.forecasts[0].Status, err)
	}
	cal, _ := u.ImpactCalibration(context.Background())
	if cal.Tampered != 1 || cal.Overall.N != 1 {
		t.Fatalf("calibration = %+v", cal)
	}
	day := st.market[st.indexOf(now)]
	if got := *st.forecasts[1].RealizedBP; math.Abs(got-((1+day.Return)/(1+*day.Open)-1)*1e4) > 1e-6 {
		t.Errorf("intraday realized %.2f", got)
	}
}

func TestOvernightUsesOnlyKnownCloses(t *testing.T) {
	at := time.Date(2026, 12, 10, 8, 55, 0, 0, tradecal.Shanghai())
	u, st := newLabUsecase(t, at)
	v, err := u.overnight(context.Background(), at)
	if err != nil {
		t.Fatal(err)
	}
	c := st.closes["SPX"]
	i := 0
	for ; !c[i].Day.Equal(time.Date(2026, 12, 9, 0, 0, 0, 0, tradecal.Shanghai())); i++ {
	}
	if want := c[i].Close/c[i-1].Close - 1; math.Abs(v.Changes["SPX"]-want) > 1e-12 {
		t.Errorf("spx change = %v want last night's %v", v.Changes["SPX"], want)
	}
	if v.Gap == nil || v.GapModel.Grade != impact.GradeA || math.Abs(v.Gap.MeanBP-0.3*v.Changes["SPX"]*1e4) > 15 {
		t.Fatalf("gap = %+v model %+v", v.Gap, v.GapModel)
	}
	if v.DayModel.Grade == impact.GradeA {
		t.Errorf("intraday part has no effect but got grade A (r2 %.3f)", v.DayModel.R2OOS)
	}
	// 只有一晚没有新收盘：说「没有更新」，不当成 0。
	st.closes["SPX"] = c[:i]
	v, _ = u.overnight(context.Background(), at)
	if len(v.Changes) != 0 || v.Gap != nil {
		t.Errorf("holiday treated as a move: %+v", v.Changes)
	}
	cell := u.overseasCell(context.Background(), at)
	if cell.MeanBP != nil || cell.Direction != nil || !strings.Contains(cell.Headline, "没有新收盘") {
		t.Errorf("cell = %+v", cell)
	}
}

func TestOverseasCellPriorOnlyWhenSamplesShort(t *testing.T) {
	at := time.Date(2026, 12, 10, 8, 55, 0, 0, tradecal.Shanghai())
	u, st := newLabUsecase(t, at)
	st.closes["SPX"] = st.closes["SPX"][len(st.closes["SPX"])-40:]
	st.closes["SPX"][len(st.closes["SPX"])-17].Close *= 1.02 // 12 月 9 日
	cell := u.overseasCell(context.Background(), at)
	if cell.MeanBP != nil || cell.Grade != impact.GradeD || !strings.Contains(cell.Headline, "没有本地样本支持") {
		t.Fatalf("cell = %+v", cell)
	}
	if cell.Direction == nil || *cell.Direction != 1 {
		t.Errorf("direction = %v", cell.Direction)
	}
}

func topicUsecase(t *testing.T, now time.Time, n int) (*Usecase, *labMem) {
	u, st := newLabUsecase(t, now)
	rng := rand.New(rand.NewSource(9))
	key := "sw2:consumer_elec"
	hit := map[int]bool{}
	today := st.indexOf(now)
	for i := 0; i < n; i++ {
		d := today - 22 - i*6
		hit[d] = true
		st.topics = append(st.topics, TopicEvent{
			HistoricalEvent: HistoricalEvent{ProfileID: 20000 + i, TaxonomyCode: "GEO_TARIFF_SANCTION", Direction: -1, AvailableAt: st.market[d].Date.Add(8 * time.Hour)},
			Sectors:         map[string]int8{key: -1},
		})
	}
	for i, m := range st.market {
		r := m.Return + 0.008*rng.NormFloat64()
		if hit[i] || hit[i-1] || hit[i-2] { // 事件后三天各多跌 1%
			r -= 0.01
		}
		st.sectors["消费电子"] = append(st.sectors["消费电子"], impact.Bar{Date: m.Date, PreClose: 100, Close: 100 * (1 + r), Volume: 1})
	}
	return u, st
}

func TestSectorCoefficients(t *testing.T) {
	now := time.Date(2026, 12, 10, 10, 30, 0, 0, tradecal.Shanghai())
	u, _ := topicUsecase(t, now, 60)
	snap, pending := u.impactFor("GEO", now)
	if pending || snap == nil {
		t.Fatal("no snapshot")
	}
	path := []string{"GEO", "GEO_TARIFF_SANCTION"}
	c, _, ok := snap.sector.explain[5].Lookup(append(path, "sw2:consumer_elec"))
	if !ok || c.Post < 0.015 || c.Post > 0.04 || !c.Discovered {
		t.Fatalf("coef = %+v, want about 3%% in the expected direction", c)
	}
	// 20 日窗口与 6 日一次的事件重叠，只能留下互不重叠的那些。
	if c, _, _ := snap.sector.explain[20].Lookup(append(path, "sw2:consumer_elec")); c.N > 18 {
		t.Errorf("20-day windows overlap: %d samples from 60 events six days apart", c.N)
	}
	est, _, ok := snap.sectorEstimate(path, "sw2:consumer_elec", -1, 5, 5, 1, 1, 1)
	if !ok || est.MeanBP >= 0 || est.PredHi80 <= est.MeanBP {
		t.Fatalf("estimate = %+v", est)
	}
	if _, _, ok := snap.sectorEstimate(path, "sw2:battery", -1, 5, 5, 1, 1, 1); ok {
		t.Error("a sector without price history must not get a magnitude")
	}
}

func TestImpactTodayFiveCells(t *testing.T) {
	now := time.Date(2026, 12, 10, 10, 30, 0, 0, tradecal.Shanghai())
	u, st := topicUsecase(t, now, 60)
	ctx := context.Background()
	if _, err := u.EnsureSeedCausalGraph(ctx); err != nil {
		t.Fatal(err)
	}
	st.pulse = nil
	for i := 0; i < 30; i++ {
		d := st.market[st.indexOf(now)-30+i].Date
		net, amt, adv, dec := float64(i)*1e8, 1.5e12, 2000+i*50, 3000-i*50
		st.pulse = append(st.pulse, PulseDay{Date: d, MarginNetBuy: &net, Amount: &amt, Advance: &adv, Decline: &dec})
	}
	st.positions = []HoldingPosition{{Book: "paper", Symbol: "002475.SZ", Name: "立讯精密", Quantity: 100, CurrentPrice: floatPtr(50), Sectors: []string{"消费电子"}}}
	for i, title := range []string{"美国宣布对华半导体加征关税", "美国宣布对华半导体加征关税50%"} {
		analyze(t, u, EventAnalyzeInput{ClusterID: 800 + i, Title: title, Kind: KindNews, Source: "xinhua", Sentiment: -0.7, Importance: 5, PublishTime: now.Add(-time.Hour)})
	}
	v, err := u.ImpactToday(ctx, "paper", now)
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{}
	byKey := map[string]ImpactCell{}
	for _, c := range v.Cells {
		keys = append(keys, c.Key)
		byKey[c.Key] = c
		if c.Headline == "" || c.GradeLabel == "" {
			t.Errorf("cell %s has no plain text: %+v", c.Key, c)
		}
	}
	if fmt.Sprint(keys) != "[overseas policy geo funds mood]" {
		t.Fatalf("cells = %v", keys)
	}
	geo := byKey["geo"]
	if geo.Direction == nil || *geo.Direction != -1 || geo.EventCount != 2 || len(geo.Events) != 1 {
		t.Errorf("geo = %+v (a reprint must be counted once)", geo)
	}
	if p := byKey["policy"]; p.EventCount != 0 || p.Direction != nil || p.MeanBP != nil {
		t.Errorf("policy = %+v", p)
	}
	if f := byKey["funds"]; f.Direction == nil || *f.Direction != 1 || f.Kind != "state" || f.MeanBP != nil {
		t.Errorf("funds = %+v", f)
	}
	if len(v.Sectors) == 0 {
		t.Fatal("no affected sectors")
	}
	found := false
	for _, s := range v.Sectors {
		if s.Key == "sw2:consumer_elec" {
			found = s.Estimate != nil && s.Direction == -1 && v.Sectors[0].Key == s.Key
		} else if s.Estimate != nil {
			t.Errorf("%s has a magnitude without samples", s.Key)
		}
	}
	if !found {
		t.Errorf("consumer electronics sector missing or without estimate: %+v", v.Sectors)
	}
	if len(v.Holdings) != 1 || v.Holdings[0].Symbol != "002475.SZ" {
		t.Errorf("holdings = %+v", v.Holdings)
	}
	chain, err := u.ImpactChain(ctx, EventRef{ID: 800, Type: EventIDCluster}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(chain.Sectors) == 0 || chain.Assessment == nil || chain.Curve == nil {
		t.Fatalf("chain = %+v", chain)
	}
	held := false
	for _, s := range chain.Sectors {
		for _, x := range s.Stocks {
			held = held || x.Role == "holding" && x.Symbol == "002475.SZ"
		}
	}
	if !held {
		t.Errorf("holding not linked to its sector: %+v", chain.Sectors)
	}
}

func TestRemainingDays(t *testing.T) {
	mk := func(d, h int) time.Time { return time.Date(2026, 12, d, h, 0, 0, 0, tradecal.Shanghai()) }
	for _, c := range []struct {
		event, now time.Time
		h, want    int
	}{
		{mk(10, 17), mk(10, 19), 5, 5}, // 盘后公告：第一天是明天
		{mk(10, 10), mk(10, 19), 5, 4}, // 盘中公告：今天已经用掉
		{mk(9, 10), mk(10, 19), 5, 3},
		{mk(10, 10), mk(10, 19), 1, 0},
		{mk(12, 10), mk(14, 19), 5, 4}, // 周六的消息周一才反应
	} {
		if got := remainingDays(c.event, c.now, c.h); got != c.want {
			t.Errorf("event %s now %s h=%d: %d want %d", c.event, c.now, c.h, got, c.want)
		}
	}
}

func TestSaveExposureNeedsProvenance(t *testing.T) {
	u, st := newLabUsecase(t, evening(2026, 12, 10))
	ok := CompanyExposure{Symbol: "002475.SZ", Type: "us_revenue", Value: 0.42, Period: time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC), Source: "2025 年报", AvailableAt: evening(2026, 4, 28)}
	if err := u.SaveCompanyExposure(context.Background(), ok); err != nil || len(st.exposures) != 1 {
		t.Fatal(err)
	}
	for name, mut := range map[string]func(*CompanyExposure){
		"type": func(e *CompanyExposure) { e.Type = "vibes" }, "value": func(e *CompanyExposure) { e.Value = 42 },
		"source": func(e *CompanyExposure) { e.Source = " " }, "time": func(e *CompanyExposure) { e.AvailableAt = time.Time{} },
		"early": func(e *CompanyExposure) { e.AvailableAt = e.Period.AddDate(0, 0, -1) },
	} {
		bad := ok
		mut(&bad)
		if err := u.SaveCompanyExposure(context.Background(), bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s accepted: %v", name, err)
		}
	}
}
