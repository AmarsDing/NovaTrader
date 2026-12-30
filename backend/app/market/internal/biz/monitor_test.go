package biz

import (
	"context"
	"testing"
	"time"

	"server/pkg/market"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

/* monitor.go（竞价截面 + 连板梯队）的单元测试。fakeRepo 不能按日取数，这里各写一个小桩。 */

type auctionRepo struct {
	fakeRepo
	rows []FactorRecord
}

func (r *auctionRepo) FactorsAt(context.Context, time.Time, string, time.Time, []string) ([]FactorRecord, error) {
	return r.rows, nil
}

type ladderRepo struct {
	fakeRepo
	byDay map[string]map[string]int
}

func (r *ladderRepo) SealedOn(_ context.Context, day time.Time) (map[string]int, error) {
	return r.byDay[day.Format("2006-01-02")], nil
}

func TestAuctionCross(t *testing.T) {
	day := time.Date(2026, 10, 13, 0, 0, 0, 0, tradecal.Shanghai())
	repo := &auctionRepo{rows: []FactorRecord{
		{FactorRow: market.FactorRow{Symbol: "A", AsOf: day.Add(9*time.Hour + 25*time.Minute), Values: market.Values{
			"auction_pct": 9.98, "auction_amount": 5e7, "auction_vol_ratio": 12, "auction_turnover": 3.1,
			"auction_limit_up": 1, "auction_unmatched": 2e5,
		}}, Kind: KindAuction},
		{FactorRow: market.FactorRow{Symbol: "B", AsOf: day.Add(9*time.Hour + 25*time.Minute), Values: market.Values{
			"auction_pct": 2.5, "auction_amount": 8e7, "auction_vol_ratio": 6, "auction_limit_up": 0,
		}}, Kind: KindAuction},
		{FactorRow: market.FactorRow{Symbol: "C", AsOf: day.Add(9*time.Hour + 25*time.Minute), Values: market.Values{
			"auction_pct": -1.2, "auction_amount": 3e7,
		}}, Kind: KindAuction},
	}}
	uc := NewUsecase(repo, nil, nil, NewConfig(nil), log.DefaultLogger)

	summary, err := uc.AuctionCross(context.Background(), day, 10)
	if err != nil {
		t.Fatal(err)
	}
	if !summary.Found {
		t.Fatal("expected found=true")
	}
	if summary.TotalAmount != 1.6e8 {
		t.Fatalf("total = %v, want 1.6e8", summary.TotalAmount)
	}
	if summary.LimitUpCount != 1 || len(summary.LimitUps) != 1 || summary.LimitUps[0].Symbol != "A" {
		t.Fatalf("limit ups = %+v", summary.LimitUps)
	}
	// 抢筹按金额倒序：B(8e7) > A(5e7) > C(3e7)
	if len(summary.TopRush) != 3 || summary.TopRush[0].Symbol != "B" || summary.TopRush[2].Symbol != "C" {
		t.Fatalf("top rush = %+v", summary.TopRush)
	}
}

func TestAuctionCrossEmpty(t *testing.T) {
	uc := NewUsecase(&auctionRepo{}, nil, nil, NewConfig(nil), log.DefaultLogger)
	summary, err := uc.AuctionCross(context.Background(), time.Date(2026, 10, 13, 0, 0, 0, 0, tradecal.Shanghai()), 0)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Found || summary.TotalAmount != 0 || len(summary.TopRush) != 0 {
		t.Fatalf("empty day should be found=false with zeros: %+v", summary)
	}
}

func TestLadder(t *testing.T) {
	// 2026-10-12 周一、2026-10-13 周二都是交易日
	prev := time.Date(2026, 10, 12, 0, 0, 0, 0, tradecal.Shanghai())
	cur := time.Date(2026, 10, 13, 0, 0, 0, 0, tradecal.Shanghai())
	repo := &ladderRepo{byDay: map[string]map[string]int{
		// 1板: A, B; 2板: C; 3板: D, E; 4板: F; 5板: G, H
		"2026-10-12": {"A": 1, "B": 1, "C": 2, "D": 3, "E": 3, "F": 4, "G": 5, "H": 5},
		// A 1进2 成，B 失；C 2进3 成；D 3进4 成，E 异常 3->5 严禁误算晋级；
		// F 4进5 成，G 5进6 成，H 5板停留在 5（严禁再被旧逻辑误算成 3+ 晋级！）
		"2026-10-13": {"A": 2, "C": 3, "D": 4, "E": 5, "F": 5, "G": 6, "H": 5},
	}}
	uc := NewUsecase(repo, nil, nil, NewConfig(nil), log.DefaultLogger)

	days, totals, err := uc.Ladder(context.Background(), cur, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(days) != 1 || len(days[0].Steps) != 4 || len(totals) != 4 {
		t.Fatalf("expected 1 day with 4 buckets (1,2,3,4+), got days=%+v totals=%+v", days, totals)
	}
	steps := days[0].Steps
	// 1进2：样本 A、B，成 1
	if steps[0].From != 1 || steps[0].Sample != 2 || steps[0].Succeeded != 1 || steps[0].Rate != 0.5 {
		t.Fatalf("1进2 = %+v", steps[0])
	}
	// 2进3：样本 C，成 1
	if steps[1].From != 2 || steps[1].Sample != 1 || steps[1].Succeeded != 1 {
		t.Fatalf("2进3 = %+v", steps[1])
	}
	// 3进4：样本 D、E，仅 D(3->4) 精确晋级
	if steps[2].From != 3 || steps[2].Sample != 2 || steps[2].Succeeded != 1 {
		t.Fatalf("3进4 = %+v", steps[2])
	}
	// 4+进5+：样本 F(4->5 成)、G(5->6 成)、H(5->5 失)，3 中成 2
	if steps[3].From != 4 || steps[3].Sample != 3 || steps[3].Succeeded != 2 {
		t.Fatalf("4+进5+ = %+v", steps[3])
	}
	if totals[3].From != 4 || totals[3].Sample != 3 || totals[3].Succeeded != 2 {
		t.Fatalf("totals = %+v", totals)
	}
	_ = prev
}

func TestLadderIntradayLiveMode(t *testing.T) {
	// 当日盘中引擎已有实时封板时，Ladder 直接拿 eng.Boards() 对比前一日 SealedOn
	cur := time.Date(2026, 10, 13, 0, 0, 0, 0, tradecal.Shanghai())
	repo := &ladderRepo{byDay: map[string]map[string]int{
		"2026-10-12": {"000001.SZ": 1, "000002.SZ": 3},
		// 2026-10-13 库中尚未收盘落库（为空）
	}}
	uc := NewUsecase(repo, nil, nil, NewConfig(nil), log.DefaultLogger)
	eng := market.NewEngine(cur, market.EngineConfig{})
	eng.Load(market.StockInfo{Symbol: "000001.SZ", Adj: 1, PrevConsecutive: 1}, nil)
	eng.Load(market.StockInfo{Symbol: "000002.SZ", Adj: 1, PrevConsecutive: 3}, nil)
	ts := cur.Add(9*time.Hour + 40*time.Minute)
	eng.Process([]market.Snapshot{
		{Symbol: "000001.SZ", Time: ts, AsOf: ts, PreClose: 10, Open: 10.5, High: 11, Low: 10.5, Last: 11, Volume: 1000, Amount: 11000, Bid: [][2]float64{{11, 5000}}},
		{Symbol: "000002.SZ", Time: ts, AsOf: ts, PreClose: 10, Open: 10.5, High: 11, Low: 10.5, Last: 11, Volume: 1000, Amount: 11000, Bid: [][2]float64{{11, 5000}}},
	}, ts.Add(time.Second))
	uc.mu.Lock()
	uc.engine = eng
	uc.mu.Unlock()

	days, _, err := uc.Ladder(context.Background(), cur, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(days) != 1 || days[0].Day.Format("2006-01-02") != "2026-10-13" {
		t.Fatalf("expected live intraday ladder for 2026-10-13, got %+v", days)
	}
	if days[0].Steps[0].Succeeded != 1 || days[0].Steps[2].Succeeded != 1 {
		t.Fatalf("live 1->2 and 3->4 promotions missing: %+v", days[0].Steps)
	}
}

func TestLadderNoSample(t *testing.T) {
	// to=10-12：prev=10-09 有数据，但 10-12 连板池为空（采集中断）→ 整日剔除，不能算 0% 晋级；
	// 再往前 10-09/10-08 都有数据 → 考察日落在 10-09，样本照常统计为「全部未晋级」。
	repo := &ladderRepo{byDay: map[string]map[string]int{
		"2026-10-08": {"A": 1, "B": 1},
		"2026-10-09": {"A": 1, "B": 1},
		// 2026-10-12 无连板数据
	}}
	uc := NewUsecase(repo, nil, nil, NewConfig(nil), log.DefaultLogger)
	days, _, err := uc.Ladder(context.Background(), time.Date(2026, 10, 12, 0, 0, 0, 0, tradecal.Shanghai()), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(days) != 1 || days[0].Day.Format("2006-01-02") != "2026-10-09" {
		t.Fatalf("days = %+v", days)
	}
	// 1进2：A、B 10-09 都还是 1 板（真实全部未晋级，与「缺数据」不同）
	if days[0].Steps[0].Sample != 2 || days[0].Steps[0].Succeeded != 0 {
		t.Fatalf("1进2 = %+v（样本 2 晋级 0）", days[0].Steps[0])
	}
}

/* ---------- EmotionPath：盘中情绪路径 ---------- */

type pathRepo struct {
	fakeRepo
	auction []FactorRecord
	sealed  map[string]int
	trail   []market.Sentiment
}

func (r *pathRepo) FactorsAt(_ context.Context, _ time.Time, _ string, _ time.Time, symbols []string) ([]FactorRecord, error) {
	if len(symbols) == 0 {
		return r.auction, nil
	}
	out := []FactorRecord{}
	want := map[string]bool{}
	for _, s := range symbols {
		want[s] = true
	}
	for _, row := range r.auction {
		if want[row.Symbol] {
			out = append(out, row)
		}
	}
	return out, nil
}
func (r *pathRepo) SealedOn(context.Context, time.Time) (map[string]int, error) { return r.sealed, nil }
func (r *pathRepo) SentimentTrail(context.Context, time.Time) ([]market.Sentiment, error) {
	return r.trail, nil
}

func TestEmotionPath(t *testing.T) {
	day := time.Date(2026, 10, 13, 0, 0, 0, 0, tradecal.Shanghai())
	auc925 := day.Add(9*time.Hour + 25*time.Minute)
	repo := &pathRepo{
		auction: []FactorRecord{
			{FactorRow: market.FactorRow{Symbol: "A", AsOf: auc925, Values: market.Values{"auction_pct": 5.003, "auction_amount": 3e7, "auction_limit_up": 1}}, Kind: KindAuction},
			{FactorRow: market.FactorRow{Symbol: "B", AsOf: auc925, Values: market.Values{"auction_pct": 3.001, "auction_amount": 2e7}}, Kind: KindAuction},
		},
		sealed: map[string]int{"A": 1, "B": 1, "C": 1},
		trail: []market.Sentiment{
			{TradeDate: day, AsOf: day.Add(10 * time.Hour), UpCount: 20, DownCount: 3, BrokenCount: 5, Phase: "WARM"},
			{TradeDate: day, AsOf: day.Add(15 * time.Hour), UpCount: 45, DownCount: 5, BrokenCount: 9, Phase: "HOT"},
		},
	}
	uc := NewUsecase(repo, nil, nil, Config{}, log.DefaultLogger)
	p, err := uc.EmotionPath(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}
	if !p.AuctionFound || p.AuctionLimitUpCount != 1 {
		t.Fatalf("auction = %+v", p)
	}
	// 昨涨停 3 只，今日竞价覆盖 A/B 两只：(5.003+3.001)/2 = 4.002
	if p.PrevTierAuctionPct == nil || *p.PrevTierAuctionPct != 4.0 {
		t.Fatalf("prevTierPct = %v", p.PrevTierAuctionPct)
	}
	if p.PrevTierSample != 2 {
		t.Fatalf("sample = %d", p.PrevTierSample)
	}
	if p.Missing == nil || p.Missing[0] != "auction_prev_tier_partial" {
		t.Fatalf("missing = %v", p.Missing)
	}
	if !p.Partial {
		t.Fatalf("partial expected（竞价只覆盖部分昨涨停）")
	}
	if len(p.Points) != 3 || !p.Points[0].Auction || p.Points[0].Time != "09:25" {
		t.Fatalf("points = %+v", p.Points)
	}
	if p.Points[1].Up != 20 || p.Points[2].Phase != "HOT" {
		t.Fatalf("trail points wrong: %+v", p.Points[1:])
	}
}

func TestEmotionPathEmpty(t *testing.T) {
	day := time.Date(2026, 10, 13, 0, 0, 0, 0, tradecal.Shanghai())
	uc := NewUsecase(&pathRepo{}, nil, nil, Config{}, log.DefaultLogger)
	p, err := uc.EmotionPath(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Partial || len(p.Points) != 0 || p.PrevTierAuctionPct != nil {
		t.Fatalf("empty day path = %+v", p)
	}
	seen := map[string]bool{}
	for _, m := range p.Missing {
		seen[m] = true
	}
	if !seen["auction"] || !seen["market_sentiment"] {
		t.Fatalf("missing = %v", p.Missing)
	}
}

/* ---------- IntradayAlerts：盘中异动流筛选 ---------- */

type alertsRepo struct {
	fakeRepo
	gotMinPct  float64
	gotSymbols []string
}

func (r *alertsRepo) IntradayAlertsOn(_ context.Context, _ time.Time, minPct float64, symbols []string) ([]IntradayAlertRow, error) {
	r.gotMinPct, r.gotSymbols = minPct, symbols
	pct := 5.0
	return []IntradayAlertRow{{Symbol: "A", Name: "测试", Kind: "surge", Pct: &pct}}, nil
}

func TestIntradayAlertsWatchOnly(t *testing.T) {
	repo := &alertsRepo{}
	uc := NewUsecase(repo, nil, nil, Config{}, log.DefaultLogger)
	uc.SetWatchlist("web", []string{"A", "B"}, time.Hour)
	rows, err := uc.IntradayAlerts(context.Background(), time.Date(2026, 10, 13, 0, 0, 0, 0, tradecal.Shanghai()), 1.5, []string{"A"}, true, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	if repo.gotMinPct != 1.5 {
		t.Fatalf("minPct = %v", repo.gotMinPct)
	}
	// watch_only 叠加候选池：显式 symbols 与 watch 池并集去重。
	if len(repo.gotSymbols) != 2 {
		t.Fatalf("symbols = %v", repo.gotSymbols)
	}
}

func TestIntradayAlertsEmptyWatchPool(t *testing.T) {
	repo := &alertsRepo{}
	uc := NewUsecase(repo, nil, nil, Config{}, log.DefaultLogger)
	now := time.Now()
	uc.SetWatchlist("web", []string{"A"}, time.Minute)
	for _, symbols := range [][]string{nil, {""}} {
		rows, err := uc.IntradayAlerts(context.Background(), now, 1.5, symbols, true, now.Add(time.Hour))
		if err != nil || len(rows) != 0 || repo.gotMinPct != 0 {
			t.Fatalf("empty watch should not query the full market: rows=%v minPct=%v err=%v", rows, repo.gotMinPct, err)
		}
	}
	rows, err := uc.IntradayAlerts(context.Background(), now, 1.5, []string{"A"}, true, now.Add(time.Hour))
	if err != nil || len(rows) != 1 || len(repo.gotSymbols) != 1 || repo.gotSymbols[0] != "A" {
		t.Fatalf("explicit symbols should still apply: rows=%v symbols=%v err=%v", rows, repo.gotSymbols, err)
	}
}

func TestIntradayAlertsNoWatch(t *testing.T) {
	repo := &alertsRepo{}
	uc := NewUsecase(repo, nil, nil, Config{}, log.DefaultLogger)
	uc.SetWatchlist("web", []string{"A", "B"}, time.Hour)
	_, err := uc.IntradayAlerts(context.Background(), time.Date(2026, 10, 13, 0, 0, 0, 0, tradecal.Shanghai()), 0, nil, false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(repo.gotSymbols) != 0 {
		t.Fatalf("watchOnly=false 不应并入候选池：%v", repo.gotSymbols)
	}
}
