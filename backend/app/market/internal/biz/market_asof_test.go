package biz

import (
	"context"
	"math"
	"testing"
	"time"

	"server/pkg/market"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

func cst(y int, m time.Month, d, hh, mm int) time.Time {
	return time.Date(y, m, d, hh, mm, 0, 0, tradecal.Shanghai())
}

func quietUsecase(repo Repo, snaps SnapshotSource) *Usecase {
	return NewUsecase(repo, snaps, &fakePub{subs: map[string]int{}, last: map[string]any{}}, NewConfig(nil), log.DefaultLogger)
}

type historyRepo struct {
	fakeRepo
	hist    []market.Sentiment
	at      *market.Sentiment
	today   []market.LimitBoard
	barsEnd time.Time
}

func (r *historyRepo) SentimentHistory(_ context.Context, from, to time.Time) ([]market.Sentiment, error) {
	var out []market.Sentiment
	for _, s := range r.hist {
		if !s.AsOf.Before(from) && !s.AsOf.After(to) {
			out = append(out, s)
		}
	}
	return out, nil
}

func (r *historyRepo) SentimentAt(context.Context, time.Time, time.Time) (market.Sentiment, bool, error) {
	if r.at == nil {
		return market.Sentiment{}, false, nil
	}
	return *r.at, true, nil
}

func (r *historyRepo) Boards(_ context.Context, day time.Time, _, _ string) ([]market.LimitBoard, error) {
	var out []market.LimitBoard
	for _, b := range r.today {
		if sameDate(b.TradeDate, day) {
			out = append(out, b)
		}
	}
	return out, nil
}

func (r *historyRepo) Bars(ctx context.Context, sym, freq string, from, end time.Time, n int) ([]BarRow, error) {
	r.barsEnd = end
	return r.fakeRepo.Bars(ctx, sym, freq, from, end, n)
}

// 同一天反复跑检查点，后验不能越推越极端：先验只取上一交易日。
func TestRegimePriorIsPreviousDay(t *testing.T) {
	sent := market.Sentiment{UpCount: 48, DownCount: 9, Advance: 2700, Decline: 2300, BrokenRate: 0.27, BrokenCount: 18, MaxHeight: 4, ProfitEffect: 1.2}
	repo := &historyRepo{at: &sent}
	uc := quietUsecase(repo, &fakeSnaps{})
	now := cst(2026, 12, 23, 14, 40)
	var first, last RegimeSnapshot
	for i := 0; i < 6; i++ {
		s, err := uc.ComputeAndSaveRegime(context.Background(), now.Add(time.Duration(i)*time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = s
		}
		last = s
	}
	if math.Abs(first.HmmProbs[first.Stage]-last.HmmProbs[first.Stage]) > 1e-9 {
		t.Fatalf("相同证据重复计入：%v → %v", first.HmmProbs, last.HmmProbs)
	}
	next, _ := uc.ComputeAndSaveRegime(context.Background(), now.AddDate(0, 0, 1))
	if next.HmmProbs[first.Stage] <= first.HmmProbs[first.Stage] {
		t.Fatalf("次日应当用上前一日的后验：%v → %v", first.HmmProbs, next.HmmProbs)
	}
}

// 高开低走：盘中赚钱效应已转负，不能被 09:27 的开盘溢价盖住。
func TestRegimeKeepsLiveProfitOverOpenPremium(t *testing.T) {
	now := cst(2026, 12, 23, 14, 30)
	repo := &historyRepo{at: &market.Sentiment{UpCount: 30, Advance: 1000, Decline: 4000, ProfitEffect: -4}}
	repo.premiumRows = []PremiumRow{{Symbol: "600001.SH", BaseClose: 10, Open: 10.6, AsOf: cst(2026, 12, 23, 9, 27)}}
	snap, _, err := quietUsecase(repo, &fakeSnaps{}).buildRegimeSnapshot(context.Background(), now)
	if err != nil || snap.PrevLimitPremium == nil || *snap.PrevLimitPremium != -0.04 {
		t.Fatalf("%v %v", snap.PrevLimitPremium, err)
	}
	// 收盘溢价定稿后以定稿为准；晚于截面时刻才写入的行不可见。
	repo.premiumRows = []PremiumRow{
		{Symbol: "600001.SH", BaseClose: 10, Open: 10.6, Close: 9.8, AsOf: cst(2026, 12, 23, 14, 0)},
		{Symbol: "600002.SH", BaseClose: 10, Open: 10, Close: 11, AsOf: cst(2026, 12, 23, 16, 45)},
	}
	snap, _, _ = quietUsecase(repo, &fakeSnaps{}).buildRegimeSnapshot(context.Background(), now)
	if *snap.PrevLimitPremium != -0.02 {
		t.Fatalf("%v", *snap.PrevLimitPremium)
	}
}

func dayTrail(day time.Time, up int) []market.Sentiment {
	var out []market.Sentiment
	for _, c := range []struct {
		h, m int
		f    float64
	}{{9, 35, 0.3}, {10, 30, 0.6}, {14, 30, 0.9}, {15, 0, 1}} {
		out = append(out, market.Sentiment{
			TradeDate: day, AsOf: day.Add(time.Duration(c.h)*time.Hour + time.Duration(c.m)*time.Minute),
			UpCount: int(float64(up) * c.f), DownCount: 5, Advance: 2500 + up*5, Decline: 2500 - up*5, Flat: 50,
			MaxHeight: 5, ProfitEffect: 2, Amount: 1.5e12 * c.f, BrokenCount: 10, BrokenRate: 0.2,
		})
	}
	return out
}

func tradeDays(end time.Time, n int) []time.Time {
	var out []time.Time
	for d := market.DateOf(end); len(out) < n; d = d.AddDate(0, 0, -1) {
		if open, err := tradecal.Default.Open(d); err == nil && open && d.Before(market.DateOf(end)) {
			out = append([]time.Time{d}, out...)
		}
	}
	return out
}

// 09:35 只有 24 只涨停，折到收盘口径约 80 只；没有历史可折算时家数不参与判断。
func TestRegimeMorningLimitCountScaled(t *testing.T) {
	now := cst(2026, 12, 23, 9, 35)
	sent := market.Sentiment{UpCount: 24, DownCount: 1, Advance: 3600, Decline: 1300, MaxHeight: 5, ProfitEffect: 2.6}
	repo := &historyRepo{at: &sent}
	for _, d := range tradeDays(now, 20) {
		repo.hist = append(repo.hist, dayTrail(d, 80)...)
	}
	snap, _, _ := quietUsecase(repo, &fakeSnaps{}).buildRegimeSnapshot(context.Background(), now)
	if snap.Stage != RegimeStageWarm && snap.Stage != RegimeStageHot {
		t.Fatalf("stage=%s %v", snap.Stage, snap.HmmProbs)
	}
	if *snap.LimitUpCnt != 24 {
		t.Fatalf("快照里展示的仍是实际家数：%d", *snap.LimitUpCnt)
	}
	repo.hist = nil
	snap, _, _ = quietUsecase(repo, &fakeSnaps{}).buildRegimeSnapshot(context.Background(), now)
	if snap.Stage == RegimeStageIce {
		t.Fatalf("早盘家数少不等于冰点：%v", snap.HmmProbs)
	}
}

func TestTemperatureSeriesFromHistory(t *testing.T) {
	now := cst(2026, 12, 23, 14, 45)
	repo := &historyRepo{}
	days := tradeDays(now, 60)
	for i, d := range days {
		repo.hist = append(repo.hist, dayTrail(d, 40+i)...)
	}
	uc := quietUsecase(repo, &fakeSnaps{})
	p := uc.LatestTemperature(context.Background(), now)
	if p == nil || !p.Available || p.Temperature == nil || *p.Temperature < 60 {
		t.Fatalf("涨停家数逐日走高，温度应偏暖：%+v", p)
	}
	if !sameDate(p.AsOf, days[len(days)-1]) {
		t.Fatalf("as_of 应是真实数据时刻，不是查询时刻：%v", p.AsOf)
	}
	// 没有历史能力的仓储返回空，不报错。
	if p := quietUsecase(&fakeRepo{}, &fakeSnaps{}).LatestTemperature(context.Background(), now); p != nil {
		t.Fatalf("%+v", p)
	}
}

// 盘中重启：当天已记录的首封时刻与开板次数要接回来。
func TestWarmupRestoresTodayBoards(t *testing.T) {
	now := cst(2026, 12, 23, 14, 0)
	const sym = "600000.SH"
	first := cst(2026, 12, 23, 9, 40)
	repo := &historyRepo{today: []market.LimitBoard{
		{Symbol: sym, TradeDate: market.DateOf(now), Direction: market.DirUp, Status: market.StatusSealed, LimitPrice: 11, FirstSealAt: first, LastSealAt: first, OpenCount: 0, AsOf: first},
	}}
	repo.stocks = []market.StockInfo{{Symbol: sym}}
	repo.boards = map[string]market.LimitBoard{}
	repo.factors = map[string][]market.FactorRow{}
	sn := &fakeSnaps{snaps: []market.Snapshot{{Symbol: sym, Time: now, AsOf: now, PreClose: 10, Open: 10, High: 11, Low: 10, Last: 11, Volume: 1000, Amount: 11000, Bid: [][2]float64{{11, 500}}}}}
	uc := quietUsecase(repo, sn)
	if err := uc.Refresh(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	b := uc.Engine().Boards()
	if len(b) != 1 || !b[0].FirstSealAt.Equal(first) {
		t.Fatalf("%+v", b)
	}
}

// 除权日的溢价分母用今天的昨收。
func TestPremiumBaseOnExRightsDay(t *testing.T) {
	r := premiumRow(PremiumRow{BaseClose: premiumBase(22, 11), Open: 11.33, Close: 10.67})
	if math.Abs(r.OpenPremium-0.03) > 1e-9 || r.ClosePremium >= 0 || !r.HasClose {
		t.Fatalf("%+v", r)
	}
}

// 历史查询不得读到次日日线；送转前的换手率按当时股本折算。
func TestChipAsOfAndSplitTurnover(t *testing.T) {
	const sym = "600519.SH"
	asOf := cst(2026, 10, 20, 0, 0)
	repo := &historyRepo{}
	for i := 0; i < 30; i++ {
		px, adj, vol := 20.0, 1.0, int64(5e6)
		if i >= 15 { // 10 送 10
			px, adj, vol = 10, 2, 1e7
		}
		repo.dayBars = append(repo.dayBars, BarRow{Bar: market.Bar{Symbol: sym, Time: asOf.AddDate(0, 0, i-29), High: px, Low: px, Close: px, Volume: vol}, Adj: adj})
	}
	repo.basic = StockBasicRow{Found: true, FloatShare: 1e8}
	rep, err := quietUsecase(repo, &fakeSnaps{}).ChipDistribution(context.Background(), sym, asOf, 0, 0)
	if err != nil || rep.Status != market.ChipOK {
		t.Fatalf("%+v %v", rep, err)
	}
	if !repo.barsEnd.Before(asOf.AddDate(0, 0, 1)) {
		t.Fatalf("读到了次日：%v", repo.barsEnd)
	}
	if math.Abs(rep.CumTurnoverPct-300) > 1e-6 { // 每天都是 10%
		t.Fatalf("换手合计 %v，应为 300", rep.CumTurnoverPct)
	}
}

// 停更三周的 VIX 不能继续参与外围判断；同类资产的选择必须确定。
func TestRegimeOverseasFreshAndDeterministic(t *testing.T) {
	now := cst(2026, 12, 23, 10, 30)
	mk := func(code string, last time.Time, spike float64) []market.Quote {
		var qs []market.Quote
		for i := 0; i < 20; i++ {
			p := float64(i%2)*2 - 1
			if i == 19 {
				p = spike
			}
			d := last.AddDate(0, 0, i-19)
			qs = append(qs, market.Quote{Code: code, TradeDate: d, PctChg: &p, AsOf: d.Add(30 * time.Hour)})
		}
		return qs
	}
	repo := &historyRepo{}
	repo.quotes = mk("VIX", now.AddDate(0, 0, -21), 5)
	snap, _, _ := quietUsecase(repo, &fakeSnaps{}).buildRegimeSnapshot(context.Background(), now)
	if snap.GraiZscore != nil {
		t.Fatalf("停更标的仍给出 %v", *snap.GraiZscore)
	}
	series := map[string][]float64{"NDX": baselineSeries(2), "SPX": baselineSeries(-2), "SOX": baselineSeries(1)}
	want := ComputeGRAI(series).AssetZScores["US_TECH"]
	for i := 0; i < 50; i++ {
		if got := ComputeGRAI(series).AssetZScores["US_TECH"]; got != want {
			t.Fatalf("%v vs %v", got, want)
		}
	}
}
