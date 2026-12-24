package biz

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"testing"
	"time"

	"server/pkg/impact"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

// historyMem 在内存库上补历史事件和日线。每次读取都记下 until，检查有没有越界。
type historyMem struct {
	*fullMemStore
	events []HistoricalEvent
	bars   map[string][]impact.Bar
	market []impact.MarketDay
	kinds  map[int]string
	unlock *float64
	latest time.Time
}

func (s *historyMem) see(until time.Time) {
	if until.After(s.latest) {
		s.latest = until
	}
}
func (s *historyMem) ListHistoricalEvents(_ context.Context, _ string, _, until time.Time, _ int) ([]HistoricalEvent, error) {
	s.see(until)
	var out []HistoricalEvent
	for _, e := range s.events {
		if e.AvailableAt.Before(until) {
			out = append(out, e)
		}
	}
	return out, nil
}
func (s *historyMem) LoadDailyBars(_ context.Context, symbols []string, from, until time.Time) (map[string][]impact.Bar, error) {
	s.see(until)
	out := map[string][]impact.Bar{}
	for _, sym := range symbols {
		for _, b := range s.bars[sym] {
			if !b.Date.Before(from) && b.Date.Before(dayStart(until)) {
				out[sym] = append(out[sym], b)
			}
		}
	}
	return out, nil
}
func (s *historyMem) LoadMarketDays(_ context.Context, from, until time.Time) ([]impact.MarketDay, error) {
	s.see(until)
	var out []impact.MarketDay
	for _, d := range s.market {
		if !d.Date.Before(from) && d.Date.Before(dayStart(until)) {
			out = append(out, d)
		}
	}
	return out, nil
}
func (s *historyMem) ClusterEventTypes(_ context.Context, _ []int) (map[int]string, error) {
	return s.kinds, nil
}
func (s *historyMem) UpcomingUnlockRatio(context.Context, string, time.Time, time.Time) (*float64, error) {
	return s.unlock, nil
}

// newHistoryUsecase 造 n 起减持，每起在 3 天内让股价多跌 4%。
func newHistoryUsecase(t *testing.T, n int) (*Usecase, *historyMem) {
	t.Helper()
	st := &historyMem{fullMemStore: newFullMemStore(), bars: map[string][]impact.Bar{}, kinds: map[int]string{}}
	u := NewUsecase(st, nil, nil, log.DefaultLogger)
	u.Now = func() time.Time { return flowNow }
	u.impact.sync = true
	rng := rand.New(rand.NewSource(5))
	for d := time.Date(2024, 9, 2, 0, 0, 0, 0, tradecal.Shanghai()); d.Before(flowNow); d = d.AddDate(0, 0, 1) {
		if isTradingDay(d) {
			st.market = append(st.market, impact.MarketDay{Date: d, Return: 0.01 * rng.NormFloat64()})
		}
	}
	last := len(st.market)
	for i := 0; i < n; i++ {
		sym := fmt.Sprintf("60%04d.SH", i)
		day0 := last - 30 - (i*2)%200
		px := 10.0
		for k, m := range st.market {
			r := m.Return + 0.018*rng.NormFloat64()
			if k >= day0 && k < day0+3 {
				r -= 0.04 / 3
			}
			c := px * (1 + r)
			st.bars[sym] = append(st.bars[sym], impact.Bar{Date: m.Date, Open: px, High: math.Max(px, c), Low: math.Min(px, c), Close: c, PreClose: px, Volume: 1})
			px = c
		}
		st.events = append(st.events, HistoricalEvent{ProfileID: 10000 + i, TaxonomyCode: "CORP_CAPITAL_ACTION", EventType: EventHoldingDecrease, Symbol: sym, Direction: -1,
			AvailableAt: st.market[day0].Date.Add(8 * time.Hour)})
	}
	return u, st
}

func TestImpactUsesMeasuredReturns(t *testing.T) {
	u, st := newHistoryUsecase(t, 160)
	ctx := context.Background()
	st.links = map[int][]string{500: {"600000.SH"}}
	st.kinds[500] = EventHoldingDecrease
	st.positions = []HoldingPosition{{Book: "paper", Symbol: "600000.SH", Quantity: 100, CurrentPrice: floatPtr(10)}}
	analyze(t, u, EventAnalyzeInput{ClusterID: 500, Title: "控股股东拟减持不超过3%股份", Kind: KindAnnouncement, Source: "cninfo", Sentiment: -0.5, Importance: 3})
	p, err := u.GetEventImpactRef(ctx, EventRef{ID: 500, Type: EventIDCluster}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	a := p.Impact
	if a == nil || a.Grade != impact.GradeA || a.MagnitudeBP == nil || a.Remaining == nil {
		t.Fatalf("impact = %+v", a)
	}
	if *a.MagnitudeBP > -250 || *a.MagnitudeBP < -550 || a.Magnitude80[1] >= 0 {
		t.Errorf("magnitude = %.0f bp %v, want about -400", *a.MagnitudeBP, a.Magnitude80)
	}
	if a.NEvents != 160 || a.HalfLifeSource != "measured" || a.Decision.Action != impact.ActionBlock {
		t.Errorf("n=%d half-life=%s decision=%+v", a.NEvents, a.HalfLifeSource, a.Decision)
	}
	if len(a.Targets) != 1 || a.Targets[0].Remaining == nil {
		t.Errorf("targets = %+v", a.Targets)
	}
	if p.EventStudy == nil || p.EventStudy.T5.SampleN != 160 || *p.EventStudy.T5.Median > -0.02 {
		t.Errorf("event study = %+v", p.EventStudy)
	}
	rep, err := u.ComputeHoldingShock(ctx, "paper", flowNow, 72)
	if err != nil {
		t.Fatal(err)
	}
	h := rep.Items[0].Impact
	if h == nil || h.Estimate == nil || h.Measured != 1 || h.Decision.Action != impact.ActionReduce || !h.Decision.NeedConfirm {
		t.Fatalf("holding impact = %+v", h)
	}
}

func TestImpactNeverLooksAhead(t *testing.T) {
	u, st := newHistoryUsecase(t, 160)
	asOf := st.market[len(st.market)-120].Date.Add(11 * time.Hour)
	snap, _ := u.impactFor("CORP", asOf)
	if snap == nil || snap.used == 0 || snap.used >= 160 {
		t.Fatalf("snapshot = %+v", snap)
	}
	if st.latest.After(asOf) {
		t.Fatalf("read data up to %s while replaying %s", st.latest, asOf)
	}
	for _, s := range snap.samples {
		if !s.EventAt.Before(asOf) {
			t.Fatalf("future event %+v", s)
		}
	}
}

func TestImpactWithoutHistoryIsPriorOnly(t *testing.T) {
	u, st := newHistoryUsecase(t, 4)
	st.links = map[int][]string{501: {"600000.SH"}}
	st.kinds[501] = EventPenalty
	analyze(t, u, EventAnalyzeInput{ClusterID: 501, Title: "公司收到证监会立案告知书", Kind: KindAnnouncement, Source: "cninfo", Sentiment: -0.7, Importance: 4})
	p, err := u.GetEventImpactRef(context.Background(), EventRef{ID: 501, Type: EventIDCluster}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	a := p.Impact
	if a.Grade != impact.GradeD || a.MagnitudeBP != nil || a.Remaining != nil || a.Note != impact.NoMagnitudeNote {
		t.Errorf("4 samples must not yield a magnitude: %+v", a)
	}
	if a.Decision.Action != impact.ActionBlock {
		t.Errorf("an official investigation blocks regardless of statistics: %+v", a.Decision)
	}
	if !p.EventStudy.InsufficientSample {
		t.Errorf("event study = %+v", p.EventStudy)
	}
}

func TestDropConfounded(t *testing.T) {
	at := func(d int) time.Time { return time.Date(2026, 6, d, 8, 0, 0, 0, tradecal.Shanghai()) }
	mk := func(id int, sym, kind string, dir int8, d int) HistoricalEvent {
		return HistoricalEvent{ProfileID: id, Symbol: sym, TaxonomyCode: "CORP_CAPITAL_ACTION", EventType: kind, Direction: dir, AvailableAt: at(d)}
	}
	skipped := map[string]int{}
	got := dropConfounded([]HistoricalEvent{
		mk(1, "A", EventBuyback, 1, 1), mk(2, "A", EventBuyback, 1, 3), // 进展公告，只留第一条
		mk(3, "B", EventBuyback, 1, 1), mk(4, "B", EventHoldingDecrease, -1, 4), // 混杂，都不用
		mk(5, "C", EventBuyback, 1, 1), mk(6, "C", EventHoldingDecrease, -1, 20),
	}, skipped)
	ids := []int{}
	for _, e := range got {
		ids = append(ids, e.ProfileID)
	}
	if fmt.Sprint(ids) != "[1 5 6]" || skipped[impact.StatusConfounded] != 2 || skipped["repeat"] != 1 {
		t.Fatalf("kept %v skipped %v", ids, skipped)
	}
}
