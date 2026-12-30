package market

import (
	"fmt"
	"testing"
	"time"
)

func engineDay() time.Time { return at("00:00:00") }

func loadMarket(e *Engine, n int) []string {
	syms := make([]string, n)
	for i := 0; i < n; i++ {
		sym := fmt.Sprintf("%06d.SZ", i+1)
		if i%2 == 0 {
			sym = fmt.Sprintf("6%05d.SH", i+1)
		}
		syms[i] = sym
		hist := randomBars(250, int64(i))
		last := hist[len(hist)-1]
		e.Load(StockInfo{Symbol: sym, FloatShare: 1e8, Adj: last.Adj, MA5Volume: 1.5e6, PrevAmount: 3e7}, hist)
	}
	return syms
}

func TestEngineEndToEnd(t *testing.T) {
	e := NewEngine(engineDay(), EngineConfig{StaleAfter: 10 * time.Second})
	e.Load(StockInfo{Symbol: "000001.SZ", Adj: 1, PrevConsecutive: 1, FloatShare: 1e6, MA5Volume: 24000}, randomBars(100, 1))
	e.Load(StockInfo{Symbol: "000002.SZ", Adj: 1}, randomBars(100, 2))

	// 前一帧的存量不能按新价重新计价。
	prev := map[string]Snapshot{}
	mk := func(sym, hhmmss string, last float64, vol int64, bid, ask [][2]float64) Snapshot {
		ts := at(hhmmss)
		b := prev[sym]
		if b.Open == 0 {
			b.Open, b.Low = last, last
		}
		s := Snapshot{Symbol: sym, Time: ts, AsOf: ts, PreClose: 10, Open: b.Open, High: max(b.High, last), Low: min(b.Low, last), Last: last, Volume: vol, Amount: b.Amount + float64(vol-b.Volume)*last, Bid: bid, Ask: ask}
		prev[sym] = s
		return s
	}
	pre := mk("000001.SZ", "09:22:00", 10.5, 0, [][2]float64{{10.5, 3000}}, [][2]float64{{10.5, 1000}})
	e.Process([]Snapshot{pre}, at("09:22:01"))
	auc := mk("000001.SZ", "09:25:03", 10.5, 1000, [][2]float64{{10.49, 10}}, [][2]float64{{10.5, 10}})
	e.Process([]Snapshot{auc}, at("09:25:04"))
	if rows := e.AuctionCross(); len(rows) != 1 || rows[0].Values["auction_unmatched"] != 2000 || rows[0].Values["auction_vol_ratio"] != 10 {
		t.Fatalf("%+v", rows)
	}

	// 两只股票在 09:30 都有本股的快照，竞价帧本身不能证明开盘后持续接收。
	e.Process([]Snapshot{
		mk("000001.SZ", "09:30:50", 10.5, 1000, nil, nil),
		mk("000002.SZ", "09:30:50", 10, 500, nil, nil),
	}, at("09:30:51"))
	if bars := e.Flush(at("09:31:06")); len(bars) != 2 {
		t.Fatalf("开盘分钟缺失 %+v", bars)
	}
	up := e.Process([]Snapshot{
		mk("000001.SZ", "09:31:00", 11, 5000, [][2]float64{{11, 9000}}, nil),
		mk("000002.SZ", "09:31:00", 9.9, 800, [][2]float64{{9.89, 1}}, [][2]float64{{9.9, 1}}),
	}, at("09:31:01"))
	if len(up.Limits) != 1 || up.Limits[0].Kind != EventSeal || len(up.Bars) != 0 {
		t.Fatalf("%+v", up)
	}
	v, stale, ok := e.Factors("000001.SZ")
	if !ok || stale || v["up_sealed"] != 1 || v["consecutive"] != 2 || v["limit_up_price"] != 11 || v["first_seal_min"] != 2 {
		t.Fatalf("%v", v)
	}
	// 过期快照不参与计算。
	old := mk("000002.SZ", "09:32:00", 9, 900, nil, nil)
	old.AsOf = at("09:31:00")
	if up := e.Process([]Snapshot{old}, at("09:32:30")); up.Expired != 1 {
		t.Fatal("expired")
	}
	if _, stale, _ := e.Factors("000002.SZ"); !stale {
		t.Fatal("stale flag")
	}
	if bars := e.Flush(at("09:32:06")); len(bars) != 2 {
		t.Fatalf("%+v", bars)
	}

	s := e.Sentiment(at("09:33:00"))
	if s.UpCount != 1 || s.MaxHeight != 2 || !s.Stale || s.Phase == "" {
		t.Fatalf("%+v", s)
	}
	daily, rows := e.CloseDay()
	daily2, rows2 := e.CloseDay()
	if len(daily) != 2 || len(rows) != 2 || len(daily2) != 2 || rows2[0].Values["ma5"] != rows[0].Values["ma5"] {
		t.Fatal("close day must be idempotent")
	}
	if rows[0].AsOf.Format("15:04") != "15:00" {
		t.Fatal(rows[0].AsOf)
	}
}

func TestEngineCallAuctionDoesNotPolluteLimitTracker(t *testing.T) {
	e := NewEngine(engineDay(), EngineConfig{StaleAfter: 10 * time.Second})
	e.Load(StockInfo{Symbol: "000001.SZ", Name: "平安", Adj: 1, FloatShare: 1e6}, randomBars(30, 1))

	// 09:15-09:24 虚拟撮合帧：先假封涨停再撤单回落
	s918 := Snapshot{
		Symbol: "000001.SZ", Time: at("09:18:00"), AsOf: at("09:18:00"),
		PreClose: 10, Open: 11, High: 11, Low: 11, Last: 11, Volume: 0,
		Bid: [][2]float64{{11, 50000}}, Ask: nil,
	}
	s922 := Snapshot{
		Symbol: "000001.SZ", Time: at("09:22:00"), AsOf: at("09:22:00"),
		PreClose: 10, Open: 10.2, High: 11, Low: 10.2, Last: 10.2, Volume: 0,
		Bid: [][2]float64{{10.2, 5000}}, Ask: [][2]float64{{10.21, 5000}},
	}
	up1 := e.Process([]Snapshot{s918}, at("09:18:01"))
	up2 := e.Process([]Snapshot{s922}, at("09:22:01"))
	if len(up1.Limits) != 0 || len(up1.Alerts) != 0 || len(up2.Limits) != 0 || len(up2.Alerts) != 0 {
		t.Fatalf("09:15-09:24 indicative auction must not emit limit events/alerts: up1=%+v up2=%+v", up1, up2)
	}
	if boards := e.Boards(); len(boards) != 0 {
		t.Fatalf("09:15-09:24 indicative auction must not pollute Boards: %+v", boards)
	}

	// 09:35:00 盘中真实首封
	s935 := Snapshot{
		Symbol: "000001.SZ", Time: at("09:35:00"), AsOf: at("09:35:00"),
		PreClose: 10, Open: 10.2, High: 11, Low: 10.2, Last: 11, Volume: 20000, Amount: 2.2e5,
		Bid: [][2]float64{{11, 100000}}, Ask: nil,
	}
	up3 := e.Process([]Snapshot{s935}, at("09:35:01"))
	if len(up3.Limits) != 1 || up3.Limits[0].Kind != EventSeal {
		t.Fatalf("expected clean first seal at 09:35, got %+v", up3.Limits)
	}
	boards := e.Boards()
	if len(boards) != 1 || boards[0].FirstSealAt.Format("15:04") != "09:35" || boards[0].OpenCount != 0 || !boards[0].LastBreakAt.IsZero() {
		t.Fatalf("limit state contaminated by call auction: %+v", boards)
	}
	// 验证封单流通市值比与封成比：SealAmount = 11*100000 = 1.1e6；FloatMV_at_limit = 1e6*11 = 1.1e7 -> 0.10；Amount = 2.2e5 -> 5.0
	v, _, ok := e.Factors("000001.SZ")
	if !ok {
		t.Fatal("factors missing")
	}
	if v["seal_float_ratio"] < 0.0999 || v["seal_float_ratio"] > 0.1001 {
		t.Fatalf("seal_float_ratio = %v, want 0.10", v["seal_float_ratio"])
	}
	if v["seal_turnover_ratio"] < 4.999 || v["seal_turnover_ratio"] > 5.001 {
		t.Fatalf("seal_turnover_ratio = %v, want 5.0", v["seal_turnover_ratio"])
	}
}

func TestEngineSentimentResealSuccessRateAndTouchedOnly(t *testing.T) {
	e := NewEngine(engineDay(), EngineConfig{StaleAfter: 10 * time.Second})
	e.Load(StockInfo{Symbol: "000001.SZ", Adj: 1}, nil) // 仅摸板未封
	e.Load(StockInfo{Symbol: "000002.SZ", Adj: 1}, nil) // 封->炸->回封 (Resealed)
	e.Load(StockInfo{Symbol: "000003.SZ", Adj: 1}, nil) // 封->炸未回封 (EverSealedBroken)

	mk := func(sym, hhmmss string, last, high float64, vol int64, bid, ask [][2]float64) Snapshot {
		ts := at(hhmmss)
		return Snapshot{Symbol: sym, Time: ts, AsOf: ts, PreClose: 10, Open: 10, High: high, Low: 10, Last: last, Volume: vol, Amount: float64(vol) * last, Bid: bid, Ask: ask}
	}
	e.Process([]Snapshot{
		mk("000001.SZ", "09:35:00", 10.9, 11.0, 1000, [][2]float64{{10.9, 100}}, [][2]float64{{11.0, 100}}),
		mk("000002.SZ", "09:35:00", 11.0, 11.0, 1000, [][2]float64{{11.0, 5000}}, nil),
		mk("000003.SZ", "09:35:00", 11.0, 11.0, 1000, [][2]float64{{11.0, 5000}}, nil),
	}, at("09:35:01"))
	e.Process([]Snapshot{
		mk("000002.SZ", "09:40:00", 10.8, 11.0, 2000, [][2]float64{{10.8, 100}}, [][2]float64{{10.81, 100}}),
		mk("000003.SZ", "09:40:00", 10.7, 11.0, 2000, [][2]float64{{10.7, 100}}, [][2]float64{{10.71, 100}}),
	}, at("09:40:01"))
	e.Process([]Snapshot{
		mk("000002.SZ", "09:50:00", 11.0, 11.0, 3000, [][2]float64{{11.0, 6000}}, nil),
	}, at("09:50:01"))

	s := e.Sentiment(at("09:50:05"))
	if s.UpCount != 1 || s.BrokenCount != 1 || s.TouchedOnlyCount != 1 || s.EverSealedBrokenCount != 1 || s.ResealedCount != 1 {
		t.Fatalf("unexpected sentiment counts: %+v", s)
	}
	if s.BrokenRate < 0.499 || s.BrokenRate > 0.501 {
		t.Fatalf("BrokenRate = %v, want 0.5", s.BrokenRate)
	}
	if s.ResealSuccessRate == nil || *s.ResealSuccessRate < 0.499 || *s.ResealSuccessRate > 0.501 {
		t.Fatalf("ResealSuccessRate = %v, want 0.5", s.ResealSuccessRate)
	}
}

func TestSentimentStaleShare(t *testing.T) {
	e := NewEngine(engineDay(), EngineConfig{StaleAfter: 10 * time.Second})
	syms := loadMarket(e, 100)
	if !e.Sentiment(at("09:31:00")).Stale {
		t.Fatal("no quotes yet must be stale")
	}
	now := at("09:31:00")
	snaps := make([]Snapshot, len(syms))
	for i, sym := range syms {
		snaps[i] = Snapshot{Symbol: sym, Time: now, AsOf: now, PreClose: 10, Open: 10, High: 10, Low: 10, Last: 10, Volume: 100, Amount: 1000}
	}
	snaps[0].Stale = true
	e.Process(snaps, now.Add(time.Second))
	if e.Sentiment(now).Stale {
		t.Fatal("one stale quote out of 100 must not mark the market stale")
	}
	for i := 0; i < 10; i++ {
		snaps[i].Stale = true
	}
	e.Process(snaps, now.Add(2*time.Second))
	if !e.Sentiment(now).Stale {
		t.Fatal("10% stale quotes must mark the market stale")
	}
}

func TestEngineAlertsAndState(t *testing.T) {
	e := NewEngine(engineDay(), EngineConfig{})
	e.Load(StockInfo{Symbol: "000001.SZ", Adj: 1}, nil)
	mk := func(sym, hhmmss string, last float64, vol int64, ask [][2]float64) Snapshot {
		return Snapshot{Symbol: sym, Time: at(hhmmss), PreClose: 10, Open: 10, High: last, Low: 9.5, Last: last, Volume: vol, Amount: float64(vol) * last,
			Bid: [][2]float64{{last, 100}}, Ask: ask}
	}
	idx := func(hhmmss string, last float64) Snapshot {
		return Snapshot{Symbol: "000001.SH", Time: at(hhmmss), PreClose: 3000, Open: 3000, High: 3000, Low: last, Last: last, Volume: 1}
	}
	ask := [][2]float64{{0, 0}}
	var alerts []Alert
	for i := 0; i < 6; i++ {
		ts := fmt.Sprintf("09:%02d:10", 30+i)
		up := e.Process([]Snapshot{mk("000001.SZ", ts, 10, int64(100*(i+1)), [][2]float64{{10.01, 1}}), idx(ts, 3000-float64(i)*10)}, at(ts))
		alerts = append(alerts, up.Alerts...)
	}
	up := e.Process([]Snapshot{mk("000001.SZ", "09:36:20", 10.5, 900, [][2]float64{{10.51, 1}})}, at("09:36:20"))
	if len(up.Alerts) != 1 || up.Alerts[0].Kind != AlertSurge {
		t.Fatalf("%+v %+v", alerts, up.Alerts)
	}
	up = e.Process([]Snapshot{mk("000001.SZ", "09:36:40", 11, 1000, ask)}, at("09:36:40"))
	if len(up.Alerts) != 1 || up.Alerts[0].Kind != AlertLimitUp {
		t.Fatalf("%+v", up.Alerts)
	}
	up = e.Process([]Snapshot{mk("000001.SZ", "09:36:50", 10.9, 1100, [][2]float64{{10.95, 1}})}, at("09:36:50"))
	if len(up.Alerts) != 1 || up.Alerts[0].Kind != AlertBreak {
		t.Fatalf("%+v", up.Alerts)
	}
	st := e.State(at("09:37:00"))
	// 指数现价 2950，前收 3000、5 分钟前（09:30 收盘）3000：两项都是 -1.67%，5 分钟跌幅超过 -1.5%，风险度 3。
	if st.RiskLevel != 3 || st.IndexPct > -1.6 || st.Index5m > -1.6 || st.Stale {
		t.Fatalf("%+v", st)
	}
}

// 验收：5000 只股票单轮全量刷新 ≤ 30 秒。
func TestFullMarketRefreshWithin30s(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	e := NewEngine(engineDay(), EngineConfig{})
	syms := loadMarket(e, 5000)
	batch := make([]Snapshot, len(syms))
	start := time.Now()
	for round := 0; round < 3; round++ {
		ts := at("10:00:00").Add(time.Duration(round*3) * time.Second)
		for i, sym := range syms {
			px := 10 + float64(i%100)/100
			batch[i] = Snapshot{Symbol: sym, Time: ts, AsOf: ts, PreClose: 10, Open: 10, High: px, Low: 9.9, Last: px,
				Volume: int64(1e6 + round*1000 + i), Amount: 1e7, Bid: [][2]float64{{px - 0.01, 100}}, Ask: [][2]float64{{px, 100}}}
		}
		e.Process(batch, ts)
		e.Sentiment(ts)
		e.Cross(nil)
	}
	per := time.Since(start) / 3
	t.Logf("5000 stocks per round: %v", per)
	if per > 30*time.Second {
		t.Fatalf("too slow: %v", per)
	}
}

func BenchmarkProcess5000(b *testing.B) {
	e := NewEngine(engineDay(), EngineConfig{})
	syms := loadMarket(e, 5000)
	batch := make([]Snapshot, len(syms))
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		ts := at("10:00:00").Add(time.Duration(n*3) * time.Second)
		for i, sym := range syms {
			batch[i] = Snapshot{Symbol: sym, Time: ts, AsOf: ts, PreClose: 10, Open: 10, High: 10.5, Low: 9.9, Last: 10.2, Volume: int64(1e6 + n + 1), Amount: 1e7}
		}
		e.Process(batch, ts)
	}
}
