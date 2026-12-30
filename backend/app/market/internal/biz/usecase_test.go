package biz

import (
	"context"
	"sync"
	"testing"
	"time"

	"server/pkg/events"
	"server/pkg/market"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

type fakeRepo struct {
	mu        sync.Mutex
	stocks    []market.StockInfo
	hist      map[string][]market.DayBar
	sealed    map[string]int
	minute    []market.Bar
	daily     []market.DayBar
	factors   map[string][]market.FactorRow
	boards    map[string]market.LimitBoard
	sentiment []market.Sentiment
	heat      int
	basic     StockBasicRow
	basicErr  error
	dayBars   []BarRow

	// P2 测试桩数据
	barDays      []DailyBarDay
	barsOn       map[string]market.DayBar
	issues       []QualityIssue
	premiumRows  []PremiumRow
	premiumRange []PremiumRow
	breadthRows  []BreadthRecord
	breadthSaved []BreadthDay
	// B2 席位胜率桩数据
	seatRange []SeatRecord
	seatRows  []SeatStatRow
	seatSaved []SeatStatRow
	// B4 研报预测桩数据（estSym/estSince/estAsOf 记录调用参，钉参数序防写反）
	estRows  []ReportEstimateItem
	estSym   string
	estSince time.Time
	estAsOf  time.Time
	// M13-T12 外围/板块桩数据（默认 nil = 取不到，走缺键缺失路径）
	members map[string][]string
	names   map[string]string
	quotes  []market.Quote
	// BE-05 板块归属反向查询桩数据（默认 nil = 无归属行）。
	membership []SectorMembershipRow
	// H5 批量日线 / E7 财务摘要桩数据（默认 nil；multiErr/finErr 供错误路径用例）。
	// multiSyms/finPeriods 记录调用参，钉参数管道与截断默认。
	barsMulti  map[string][]BarRow
	multiErr   error
	multiSyms  []string
	finRows    []FinanceBriefRow
	finErr     error
	finPeriods int
	// G2 联想用字典行（SecurityBasics 默认返回它），默认 nil = 空字典。
	secBasics []SecurityBasicRow
	// 双轴 Regime & 龙虎榜四维席位画像桩
	regimes      []RegimeSnapshot
	seatProfiles []LhbSeatProfile
}

func (f *fakeRepo) LoadStocks(context.Context) ([]market.StockInfo, error) { return f.stocks, nil }
func (f *fakeRepo) StockBasic(context.Context, string) (StockBasicRow, error) {
	return f.basic, f.basicErr
}
func (f *fakeRepo) DailyHistory(context.Context, time.Time, int) (map[string][]market.DayBar, error) {
	return f.hist, nil
}
func (f *fakeRepo) SealedOn(context.Context, time.Time) (map[string]int, error) { return f.sealed, nil }
func (f *fakeRepo) ClosePhase(context.Context, time.Time) (market.Phase, error) {
	return market.PhaseWarm, nil
}
func (f *fakeRepo) Config(context.Context, string) (string, error) { return "", nil }
func (f *fakeRepo) SaveMinuteBars(_ context.Context, bars []market.Bar, _ map[string]float64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.minute = append(f.minute, bars...)
	return nil
}
func (f *fakeRepo) SaveDailyIfAbsent(_ context.Context, bars []market.DayBar) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.daily = append(f.daily, bars...)
	return nil
}
func (f *fakeRepo) SaveFactors(_ context.Context, _ time.Time, kind string, rows []market.FactorRow) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.factors[kind] = append(f.factors[kind], rows...)
	return nil
}
func (f *fakeRepo) SaveBoards(_ context.Context, boards []market.LimitBoard) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, b := range boards {
		f.boards[b.Symbol+b.Direction] = b
	}
	return nil
}
func (f *fakeRepo) SaveSentiment(_ context.Context, s market.Sentiment) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sentiment = append(f.sentiment, s)
	return nil
}
func (f *fakeRepo) SentimentTrail(context.Context, time.Time) ([]market.Sentiment, error) {
	return nil, nil
}
func (f *fakeRepo) SaveIntradayAlerts(context.Context, time.Time, []market.Alert) error { return nil }
func (f *fakeRepo) IntradayAlertsOn(context.Context, time.Time, float64, []string) ([]IntradayAlertRow, error) {
	return nil, nil
}
func (f *fakeRepo) SaveSectorHeat(context.Context, time.Time, time.Time, []market.SectorHeat) error {
	f.heat++
	return nil
}
func (f *fakeRepo) SectorMembers(context.Context, time.Time) (map[string][]string, map[string]string, error) {
	return f.members, f.names, nil
}
func (f *fakeRepo) SectorMembership(context.Context, []string, time.Time) ([]SectorMembershipRow, error) {
	return f.membership, nil
}
func (f *fakeRepo) MoneyFlows(context.Context, time.Time, int) (map[string][]market.Flow, error) {
	return nil, nil
}
func (f *fakeRepo) DayAmounts(context.Context, time.Time) (map[string]float64, error) {
	return nil, nil
}
func (f *fakeRepo) LhbSeats(context.Context, time.Time) (map[string][]market.Seat, error) {
	return nil, nil
}
func (f *fakeRepo) SeatTags(context.Context) (map[string]string, error) { return nil, nil }
func (f *fakeRepo) EnsureDefaults(context.Context) error                { return nil }
func (f *fakeRepo) OverseasQuotes(context.Context, time.Time) ([]market.Quote, error) {
	return f.quotes, nil
}
func (f *fakeRepo) OverseasMappings(context.Context) ([]market.Mapping, error) { return nil, nil }
func (f *fakeRepo) Bars(context.Context, string, string, time.Time, time.Time, int) ([]BarRow, error) {
	if f.dayBars != nil {
		return f.dayBars, nil
	}
	return nil, nil
}

// H5 批量日线 / E7 财务摘要桩（BATCH-02）。
func (f *fakeRepo) BarsMulti(_ context.Context, syms []string, _ string, _, _ time.Time) (map[string][]BarRow, error) {
	f.multiSyms = append([]string(nil), syms...)
	if f.multiErr != nil {
		return nil, f.multiErr
	}
	return f.barsMulti, nil
}
func (f *fakeRepo) FinanceBriefRows(_ context.Context, _ string, periods int) ([]FinanceBriefRow, error) {
	f.finPeriods = periods
	if f.finErr != nil {
		return nil, f.finErr
	}
	return f.finRows, nil
}

func (f *fakeRepo) FactorsAt(context.Context, time.Time, string, time.Time, []string) ([]FactorRecord, error) {
	return nil, nil
}
func (f *fakeRepo) SentimentAt(context.Context, time.Time, time.Time) (market.Sentiment, bool, error) {
	return market.Sentiment{}, false, nil
}
func (f *fakeRepo) Boards(context.Context, time.Time, string, string) ([]market.LimitBoard, error) {
	return nil, nil
}
func (f *fakeRepo) SectorHeatAt(context.Context, time.Time, time.Time, int) ([]market.SectorHeat, error) {
	return nil, nil
}

// B2 席位胜率桩
func (f *fakeRepo) LhbSeatRange(context.Context, time.Time, time.Time) ([]SeatRecord, error) {
	return f.seatRange, nil
}
func (f *fakeRepo) SaveSeatStats(_ context.Context, rows []SeatStatRow) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seatSaved = append(f.seatSaved[:0], rows...)
	return nil
}
func (f *fakeRepo) SeatStatsRows(context.Context, time.Time) ([]SeatStatRow, error) {
	return f.seatRows, nil
}

// B4 研报预测读出口：默认空（estRows 可由用例覆写）。记录三参供参数管道断言。
func (f *fakeRepo) ReportEstimateRows(_ context.Context, symbol string, since, asOf time.Time) ([]ReportEstimateItem, error) {
	f.estSym, f.estSince, f.estAsOf = symbol, since, asOf
	return f.estRows, nil
}

// 并行会话加的名称字典接口：fakeRepo 统一兜底（N0 用例另行覆写桩）。
// secBasics 非空时返回它（G2/SymbolName 用例注入字典行），默认空字典。
func (f *fakeRepo) SecurityBasics(context.Context, []string) ([]SecurityBasicRow, time.Time, error) {
	return f.secBasics, time.Time{}, nil
}

/* ---------- P2 测试桩 ---------- */

func (f *fakeRepo) DailyBarDays(context.Context, time.Time, time.Time) ([]DailyBarDay, error) {
	return f.barDays, nil
}
func (f *fakeRepo) DailyBarsOn(context.Context, time.Time) (map[string]market.DayBar, error) {
	return f.barsOn, nil
}
func (f *fakeRepo) SaveIssues(_ context.Context, issues []QualityIssue) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.issues = append(f.issues, issues...)
	return nil
}
func (f *fakeRepo) PremiumRows(context.Context, time.Time) ([]PremiumRow, error) {
	return f.premiumRows, nil
}
func (f *fakeRepo) PremiumRange(context.Context, time.Time, time.Time) ([]PremiumRow, error) {
	return f.premiumRange, nil
}
func (f *fakeRepo) SavePremiums(_ context.Context, rows []PremiumRow) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.premiumRows = append(f.premiumRows, rows...)
	return nil
}
func (f *fakeRepo) BreadthRange(context.Context, time.Time, time.Time) ([]BreadthRecord, error) {
	return f.breadthRows, nil
}
func (f *fakeRepo) SaveBreadth(_ context.Context, rec BreadthDay) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.breadthSaved = append(f.breadthSaved, rec)
	return nil
}

func (f *fakeRepo) SaveRegimeSnapshot(_ context.Context, snap RegimeSnapshot) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.regimes = append(f.regimes, snap)
	return nil
}

func (f *fakeRepo) LatestRegimeSnapshot(context.Context) (*RegimeSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.regimes) == 0 {
		return nil, nil
	}
	cp := f.regimes[len(f.regimes)-1]
	return &cp, nil
}

func (f *fakeRepo) RegimeHistory(_ context.Context, from, to time.Time, limit int) ([]RegimeSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []RegimeSnapshot
	for i := len(f.regimes) - 1; i >= 0; i-- {
		s := f.regimes[i]
		if !from.IsZero() && s.AsOf.Before(from) {
			continue
		}
		if !to.IsZero() && s.AsOf.After(to) {
			continue
		}
		out = append(out, s)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (f *fakeRepo) SaveLhbSeatProfiles(_ context.Context, rows []LhbSeatProfile) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seatProfiles = append([]LhbSeatProfile(nil), rows...)
	return nil
}

func (f *fakeRepo) ListLhbSeatProfiles(_ context.Context, tag string, limit int) ([]LhbSeatProfile, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []LhbSeatProfile
	for _, p := range f.seatProfiles {
		if tag != "" && p.SeatTag != tag {
			continue
		}
		out = append(out, p)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

type fakeSnaps struct {
	snaps        []market.Snapshot
	allCalls     int
	getOneCalls  int
	getManyCalls int
}

func (f *fakeSnaps) All(context.Context) ([]market.Snapshot, error) {
	f.allCalls++
	return f.snaps, nil
}

func (f *fakeSnaps) GetOne(_ context.Context, symbol string) (*market.Snapshot, error) {
	f.getOneCalls++
	for i := range f.snaps {
		if f.snaps[i].Symbol == symbol {
			cp := f.snaps[i]
			return &cp, nil
		}
	}
	return nil, nil
}

func (f *fakeSnaps) GetMany(_ context.Context, symbols []string) ([]market.Snapshot, error) {
	f.getManyCalls++
	want := make(map[string]struct{}, len(symbols))
	for _, s := range symbols {
		want[s] = struct{}{}
	}
	var out []market.Snapshot
	for i := range f.snaps {
		if _, ok := want[f.snaps[i].Symbol]; ok {
			out = append(out, f.snaps[i])
		}
	}
	return out, nil
}

type fakePub struct {
	mu   sync.Mutex
	subs map[string]int
	last map[string]any
}

func (p *fakePub) Publish(_ context.Context, subject string, payload any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.subs[subject]++
	p.last[subject] = payload
	return nil
}

// 一只股票从开盘到封板、到收盘定稿，验证落库和事件的完整链路。
func TestRefreshReportsImpossibleMinute(t *testing.T) {
	day := time.Date(2026, 9, 15, 0, 0, 0, 0, tradecal.Shanghai())
	const sym = "920055.BJ"
	repo := &fakeRepo{stocks: []market.StockInfo{{Symbol: sym, Name: "测试"}}}
	snaps := &fakeSnaps{}
	pub := &fakePub{subs: map[string]int{}, last: map[string]any{}}
	uc := NewUsecase(repo, snaps, pub, NewConfig(nil), log.DefaultLogger)
	ctx := context.Background()
	if err := uc.Warmup(ctx, day.Add(8*time.Hour+40*time.Minute)); err != nil {
		t.Fatal(err)
	}
	s := market.Snapshot{Symbol: sym, Time: day.Add(14*time.Hour + 58*time.Minute + 59*time.Second),
		Source: "tencent", Open: 24.88, High: 24.88, Low: 24.07, Last: 24.27, Volume: 190500, Amount: 4665355}
	refresh := func(now time.Time) {
		s.AsOf = s.Time
		snaps.snaps = []market.Snapshot{s}
		if err := uc.Refresh(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	refresh(s.Time)
	s.Time = s.Time.Add(time.Minute)
	refresh(s.Time)
	s.Time = s.Time.Add(time.Second)
	s.Source, s.Volume, s.Amount, s.Last = "sina", 190649, 4667804.75, 24.5
	refresh(s.Time.Add(time.Minute))
	if len(repo.minute) != 0 || len(repo.issues) != 1 || repo.issues[0].Check != "minute_turnover" ||
		repo.issues[0].Symbol != sym || repo.issues[0].Detail["volume"] != int64(149) {
		t.Fatalf("异常分钟进入持久化或未上报 %+v %+v", repo.minute, repo.issues)
	}
}

func TestUsecaseDayLifecycle(t *testing.T) {
	sh := tradecal.Shanghai()
	day := time.Date(2026, 9, 15, 0, 0, 0, 0, sh)
	if open, err := tradecal.Default.Open(day); err != nil || !open {
		t.Fatalf("%s must be a trading day: %v", day.Format("2006-01-02"), err)
	}
	const sym = "600000.SH"
	var hist []market.DayBar
	for i := 30; i >= 1; i-- {
		d := day.AddDate(0, 0, -i)
		hist = append(hist, market.DayBar{Symbol: sym, Time: d, Open: 10, High: 10.2, Low: 9.8, Close: 10, PreClose: 10, Volume: 1e6, Amount: 1e7, Adj: 1})
	}
	repo := &fakeRepo{
		stocks:  []market.StockInfo{{Symbol: sym, Name: "浦发银行", FloatShare: 1e9, ListDate: day.AddDate(-10, 0, 0)}},
		hist:    map[string][]market.DayBar{sym: hist},
		sealed:  map[string]int{},
		factors: map[string][]market.FactorRow{},
		boards:  map[string]market.LimitBoard{},
	}
	snaps := &fakeSnaps{}
	pub := &fakePub{subs: map[string]int{}, last: map[string]any{}}
	uc := NewUsecase(repo, snaps, pub, NewConfig(nil), log.DefaultLogger)
	ctx := context.Background()

	if err := uc.Warmup(ctx, day.Add(8*time.Hour+40*time.Minute)); err != nil {
		t.Fatal(err)
	}
	var vol int64
	var turnover float64
	tick := func(hh, mm, ss int, last float64, sealed bool) {
		t.Helper()
		ts := day.Add(time.Duration(hh)*time.Hour + time.Duration(mm)*time.Minute + time.Duration(ss)*time.Second)
		vol += 10000
		turnover += 10000 * last
		s := market.Snapshot{
			Symbol: sym, Time: ts, AsOf: ts, PreClose: 10, Open: 10.2, High: last, Low: 10.1, Last: last,
			Volume: vol, Amount: turnover, Bid: [][2]float64{{last - 0.01, 100}},
		}
		if sealed {
			s.Bid = [][2]float64{{last, 5e5}}
		} else {
			s.Ask = [][2]float64{{last + 0.01, 100}}
		}
		idx := market.Snapshot{Symbol: "000001.SH", Time: ts, AsOf: ts, PreClose: 3000, Open: 3000, High: 3010, Low: 2995, Last: 3005, Volume: vol, Amount: 1}
		snaps.snaps = []market.Snapshot{s, idx}
		if err := uc.Refresh(ctx, ts.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	tick(9, 30, 5, 10.5, false)
	tick(9, 31, 5, 10.8, false)
	tick(9, 32, 5, 11.0, true)
	tick(9, 33, 5, 11.0, true)

	if len(repo.minute) < 3 {
		t.Fatalf("closed 1m bars = %d, want ≥ 3", len(repo.minute))
	}
	if pub.subs[events.SubjectMarketAlert] == 0 || pub.subs[events.SubjectMarketLimit] == 0 {
		t.Fatalf("limit-up must publish alert and limit events: %v", pub.subs)
	}
	if pub.subs[events.SubjectMarketState] != 4 {
		t.Fatalf("market.state per round = %d, want 4", pub.subs[events.SubjectMarketState])
	}
	if b, ok := repo.boards[sym+market.DirUp]; !ok || b.Status != market.StatusSealed {
		t.Fatalf("board = %+v", repo.boards)
	}

	uc.SetWatchlist("strategy", []string{sym}, time.Hour)
	before := pub.subs[events.SubjectMarketFactor]
	tick(9, 34, 5, 11.0, true)
	if pub.subs[events.SubjectMarketFactor] == before {
		t.Fatal("watched symbol must get market.factor.updated")
	}
	watched, ok := pub.last[events.SubjectMarketBar].(map[string]any)
	if !ok {
		t.Fatal("watched minute bar event missing")
	}
	// W3 bar 双端比对：帧级 freq 恒标 1m，前端按它过滤非同周期帧。
	if watched["freq"] != "1m" {
		t.Fatalf("watched bar event must carry freq=1m: %+v", watched)
	}
	liveBars, ok := watched["bars"].([]market.Bar)
	if !ok || len(liveBars) == 0 {
		t.Fatalf("invalid watched bar event: %+v", watched)
	}
	if up, down, known := liveBars[0].ExecutionPrices(); !known || up != 11 || down != 9 {
		t.Fatalf("producer omitted known limits: %+v", liveBars[0])
	}
	// 活跃观察标的（含 ui_lease）同时收到定向五档盘口帧
	depthEv, ok := pub.last[SubjectMarketDepth].(map[string]any)
	if !ok {
		t.Fatal("watched depth event missing")
	}
	depths, ok := depthEv["depths"].([]DepthFrame)
	if !ok || len(depths) != 1 || depths[0].Symbol != sym || len(depths[0].Bid) == 0 {
		t.Fatalf("invalid watched depth event: %+v", depthEv)
	}

	cp := day.Add(10 * time.Hour)
	if err := uc.Checkpoint(ctx, cp); err != nil {
		t.Fatal(err)
	}
	rows := repo.factors[KindIntraday]
	if len(rows) != 1 || !rows[0].AsOf.Equal(cp) || rows[0].Values["up_sealed"] != 1 {
		t.Fatalf("intraday factors = %+v", rows)
	}
	if _, ok := rows[0].Values["ma5"]; !ok {
		t.Fatal("intraday row must carry indicator preview")
	}

	if err := uc.Close(ctx, day.Add(15*time.Hour+5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(repo.daily) != 1 || repo.daily[0].Close != 11 || repo.daily[0].PreClose != 10 {
		t.Fatalf("daily = %+v", repo.daily)
	}
	closeRows := repo.factors[KindClose]
	if len(closeRows) != 1 || !closeRows[0].AsOf.Equal(market.CloseTime(day)) {
		t.Fatalf("close factors = %+v", closeRows)
	}
	last := repo.sentiment[len(repo.sentiment)-1]
	if last.UpCount != 1 || !last.AsOf.Equal(market.CloseTime(day)) {
		t.Fatalf("close sentiment = %+v", last)
	}
	// 收盘重复执行不重复产出。
	if err := uc.Close(ctx, day.Add(15*time.Hour+6*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(repo.daily) != 2 || repo.daily[1].Close != 11 {
		t.Fatalf("second close must re-emit the same daily bar (upsert is idempotent): %+v", repo.daily)
	}
}

// 验证 Refresh 自动向微结构环形缓存写入 09:15-09:29 竞价帧与盘中观察池帧，
// 且 Auction 持久化微结构因子使历史 CallAuctionBoard 查询不再永久退化。
func TestRefreshRecordsLiveMicroSnapshotsAndAuctionPersistsMicroFactors(t *testing.T) {
	sh := tradecal.Shanghai()
	day := time.Date(2026, 9, 15, 0, 0, 0, 0, sh)
	const sym = "000001.SZ"
	at := func(hh, mm, ss int) time.Time {
		return day.Add(time.Duration(hh)*time.Hour + time.Duration(mm)*time.Minute + time.Duration(ss)*time.Second)
	}

	repo := &fakeRepo{
		stocks:  []market.StockInfo{{Symbol: sym, Name: "平安银行", FloatShare: 1e8, ListDate: day.AddDate(-5, 0, 0)}},
		hist:    map[string][]market.DayBar{sym: {{Symbol: sym, Time: day.AddDate(0, 0, -1), Close: 10.0, Volume: 1e7, Amount: 1e8, Adj: 1}}},
		sealed:  map[string]int{sym: 1},
		factors: map[string][]market.FactorRow{},
		boards:  map[string]market.LimitBoard{},
	}
	snaps := &fakeSnaps{}
	pub := &fakePub{subs: map[string]int{}, last: map[string]any{}}
	uc := NewUsecase(repo, snaps, pub, NewConfig(nil), log.DefaultLogger)
	ctx := context.Background()

	if err := uc.Warmup(ctx, at(8, 45, 0)); err != nil {
		t.Fatal(err)
	}

	// 1. 09:15-09:25 期间只调用 Refresh（绝不提前轮询 CallAuctionBoard）
	feed := []struct {
		ts   time.Time
		px   float64
		vol  int64
		bidV float64
		askV float64
	}{
		{at(9, 18, 0), 10.9, 0, 2_000_000, 100_000},
		{at(9, 20, 5), 10.2, 0, 200_000, 100_000},
		{at(9, 24, 55), 10.1, 0, 180_000, 100_000},
	}
	for _, f := range feed {
		snaps.snaps = []market.Snapshot{{
			Symbol: sym, Time: f.ts, AsOf: f.ts, PreClose: 10.0, Open: f.px, High: f.px, Low: f.px, Last: f.px,
			Volume: f.vol, Amount: float64(f.vol) * f.px,
			Bid: [][2]float64{{f.px, f.bidV}}, Ask: [][2]float64{{f.px, f.askV}},
		}}
		if err := uc.Refresh(ctx, f.ts.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	cached := uc.auctionSnapshotsOn(day)
	if len(cached[sym]) != 3 {
		t.Fatalf("Refresh must auto-record 09:15-09:29 auction snapshots, got %d", len(cached[sym]))
	}

	// 2. 09:25:03 竞价撮合落定并执行 Auction 落库，应持久化 withdraw_trap_ratio / ramp_slope / weak_to_strong_score
	snaps.snaps = []market.Snapshot{{
		Symbol: sym, Time: at(9, 25, 3), AsOf: at(9, 25, 3), PreClose: 10.0, Open: 10.1, High: 10.1, Low: 10.1, Last: 10.1,
		Volume: 2_000_000, Amount: 2.02e7,
		Bid: [][2]float64{{10.09, 100_000}}, Ask: [][2]float64{{10.1, 100_000}},
	}}
	if err := uc.Auction(ctx, at(9, 25, 5)); err != nil {
		t.Fatal(err)
	}
	aucRows := repo.factors[KindAuction]
	if len(aucRows) != 1 {
		t.Fatalf("expected 1 persisted auction row, got %+v", aucRows)
	}
	v := aucRows[0].Values
	if _, ok := v["withdraw_trap_ratio"]; !ok || v["withdraw_trap_ratio"] < 0.80 {
		t.Fatalf("persisted withdraw_trap_ratio missing or wrong: %v", v)
	}
	if _, ok := v["ramp_slope"]; !ok {
		t.Fatalf("persisted ramp_slope missing: %v", v)
	}
	if _, ok := v["weak_to_strong_score"]; !ok {
		t.Fatalf("persisted weak_to_strong_score missing: %v", v)
	}

	// 3. 连续竞价期间：观察池标的自动写入 recentSnapshots，非观察池无异动标的不会膨胀缓存
	uc.SetWatchlist("ui", []string{sym}, time.Hour)
	for i := 0; i < 2; i++ {
		ts := at(9, 31, i*3)
		snaps.snaps = []market.Snapshot{
			{Symbol: sym, Time: ts, AsOf: ts, PreClose: 10, Open: 10.1, High: 10.2, Low: 10.1, Last: 10.2, Volume: int64(2_100_000 + i*1000), Amount: 2.1e7, Bid: [][2]float64{{10.19, 500}}, Ask: [][2]float64{{10.20, 500}}},
			{Symbol: "600000.SH", Time: ts, AsOf: ts, PreClose: 10, Open: 10, High: 10, Low: 10, Last: 10, Volume: int64(1000 + i*100), Amount: 1e4, Bid: [][2]float64{{9.99, 100}}, Ask: [][2]float64{{10.0, 100}}},
		}
		if err := uc.Refresh(ctx, ts.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if got := uc.recentSnapshots(sym, day); len(got) < 5 {
		t.Fatalf("watched symbol should accumulate live micro snapshots in Refresh, got %d", len(got))
	}
	if got := uc.recentSnapshots("600000.SH", day); len(got) != 0 {
		t.Fatalf("unwatched inactive symbol during continuous trading should not bloat micro cache, got %d", len(got))
	}
}
