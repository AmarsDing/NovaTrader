package market

import (
	"fmt"
	"math"
	"testing"
	"time"
)

func lvl(p1, v1, p2, v2 float64) [][2]float64 {
	return [][2]float64{{p1, v1}, {p2, v2}, {0, 0}, {0, 0}, {0, 0}}
}

func flatHistory(n int, px float64) []DayBar {
	var h []DayBar
	prev, _ := NewEngine(engineDay(), EngineConfig{}).cfg.Calendar.PrevOpen(engineDay())
	for i := n - 1; i >= 0; i-- {
		h = append(h, DayBar{Time: prev.AddDate(0, 0, -i), Open: px, High: px * 1.01, Low: px * 0.99, Close: px, Volume: 1e6, Amount: 1e6 * px, Adj: 1})
	}
	return h
}

// 14:57 进入收盘集合竞价后，买一和卖一都是虚拟匹配量。封死的板不能因此集体炸板。
func TestClosingAuctionKeepsSealedBoards(t *testing.T) {
	e := NewEngine(engineDay(), EngineConfig{StaleAfter: 10 * time.Second, PrevPhase: PhaseWarm})
	const n = 60
	for i := 0; i < n; i++ {
		e.Load(StockInfo{Symbol: fmt.Sprintf("60%04d.SH", i), Adj: 1}, nil)
	}
	push := func(hms string, auction bool, vol int64) Update {
		var ss []Snapshot
		for i := 0; i < n; i++ {
			s := Snapshot{Symbol: fmt.Sprintf("60%04d.SH", i), Time: at(hms), AsOf: at(hms), PreClose: 10, Open: 10.5, High: 11, Low: 10.4, Last: 11, Volume: vol, Amount: float64(vol) * 11}
			if auction {
				s.Bid, s.Ask = lvl(11, 20000, 0, 5e6), lvl(11, 20000, 0, 0)
			} else {
				s.Bid, s.Ask = lvl(11, 5e6, 10.99, 1000), lvl(0, 0, 0, 0)
			}
			ss = append(ss, s)
		}
		return e.Process(ss, at(hms))
	}
	push("14:56:57", false, 1e6)
	if up := push("14:57:03", true, 1e6); len(up.Limits) != 0 || len(up.Alerts) != 0 {
		t.Fatalf("收盘竞价不该产生炸板事件：%d", len(up.Limits))
	}
	if s := e.Sentiment(at("14:57:03")); s.UpCount != n || s.BrokenCount != 0 {
		t.Fatalf("%+v", s)
	}
	if up := push("15:00:03", false, 1020000); len(up.Limits) != 0 {
		t.Fatalf("收盘价仍封板，不该有回封事件：%+v", up.Limits[0])
	}
	if b := e.Boards()[0]; b.Status != StatusSealed || b.OpenCount != 0 || b.Resealed {
		t.Fatalf("%+v", b)
	}
}

// 源没给五档时不能当成「卖一为空」而判封板。
func TestMissingBookIsNotSealed(t *testing.T) {
	tr := NewLimitTracker("600000.SH", at("00:00:00"), 10, 0.1, 0, false)
	if ev := tr.Push(Snapshot{Symbol: "600000.SH", Time: at("10:00:00"), Last: 11, High: 11, Low: 10}); len(ev) != 0 {
		t.Fatalf("%+v", ev)
	}
	if b := tr.Boards(); len(b) != 1 || !b[0].TouchedOnly {
		t.Fatalf("%+v", b)
	}
	tr.Push(Snapshot{Symbol: "600000.SH", Time: at("10:00:03"), Last: 11, High: 11, Low: 10, Bid: lvl(11, 100, 0, 0)})
	tr.Push(Snapshot{Symbol: "600000.SH", Time: at("10:00:06"), Last: 11, High: 11, Low: 10})
	if b := tr.Boards()[0]; b.Status != StatusSealed || b.OpenCount != 0 {
		t.Fatalf("缺一帧盘口不该算炸板：%+v", b)
	}
}

func TestMidSessionRestart(t *testing.T) {
	e := NewEngine(engineDay(), EngineConfig{StaleAfter: 10 * time.Second})
	const sym = "600000.SH"
	e.Load(StockInfo{Symbol: sym, Adj: 1}, nil)
	e.RestoreBoards([]LimitBoard{{
		Symbol: sym, TradeDate: engineDay(), Direction: DirUp, Status: StatusSealed, LimitPrice: 11,
		FirstSealAt: at("09:40:00"), LastSealAt: at("10:10:00"), LastBreakAt: at("10:05:00"), OpenCount: 1, SealAmount: 1e7, Consecutive: 1,
	}})
	mk := func(hms string, vol int64) []Snapshot {
		return []Snapshot{{Symbol: sym, Time: at(hms), AsOf: at(hms), PreClose: 10, Open: 10, High: 11, Low: 9.5, Last: 11, Volume: vol, Amount: float64(vol) * 10.5, Bid: lvl(11, 1e6, 0, 0)}}
	}
	if up := e.Process(mk("14:00:03", 5e7), at("14:00:03")); len(up.Limits) != 0 {
		t.Fatalf("重启后接着跟踪，不该再报首封：%+v", up.Limits)
	}
	if up := e.Process(mk("14:01:03", 50010000), at("14:01:03")); len(up.Bars) != 0 {
		t.Fatalf("重启那一分钟不完整，不该输出：%+v", up.Bars)
	}
	up := e.Process(mk("14:02:03", 50030000), at("14:02:03"))
	if len(up.Bars) != 1 || up.Bars[0].Volume != 10000 || up.Bars[0].Low != 11 {
		t.Fatalf("%+v", up.Bars)
	}
	if b := e.Boards()[0]; b.FirstSealAt != at("09:40:00") || b.OpenCount != 1 || !b.Resealed {
		t.Fatalf("%+v", b)
	}
}

// 本股在上一分钟有未成交快照，10:15 才首笔成交的冷门股仍按正常口径成线。
func TestLateFirstTradeIsNotRestart(t *testing.T) {
	e := NewEngine(engineDay(), EngineConfig{StaleAfter: 10 * time.Second})
	mk := func(sym, hms string, vol int64) Snapshot {
		return Snapshot{Symbol: sym, Time: at(hms), AsOf: at(hms), PreClose: 10, Open: 10, High: 10, Low: 10, Last: 10, Volume: vol, Amount: float64(vol) * 10, Bid: lvl(9.99, 1, 0, 0), Ask: lvl(10, 1, 0, 0)}
	}
	e.Process([]Snapshot{mk("600000.SH", "09:30:03", 100)}, at("09:30:03"))
	e.Process([]Snapshot{mk("600001.SH", "10:14:58", 0)}, at("10:14:58"))
	e.Process([]Snapshot{mk("600001.SH", "10:15:03", 500)}, at("10:15:03"))
	up := e.Process([]Snapshot{mk("600001.SH", "10:16:03", 700)}, at("10:16:03"))
	if len(up.Bars) != 1 || up.Bars[0].Volume != 500 {
		t.Fatalf("%+v", up.Bars)
	}
}

// 开盘前源的最高最低为 0，不得算出等于股价的真实波幅。
func TestPreOpenPreviewRange(t *testing.T) {
	e := NewEngine(engineDay(), EngineConfig{StaleAfter: 10 * time.Second})
	e.Load(StockInfo{Symbol: "600000.SH", Adj: 1}, flatHistory(80, 10))
	e.Process([]Snapshot{{Symbol: "600000.SH", Time: at("09:21:00"), AsOf: at("09:21:00"), PreClose: 10, Last: 10.1}}, at("09:21:00"))
	v, _, _ := e.Factors("600000.SH")
	if v["atr14"] > 0.21 {
		t.Fatalf("atr14=%v", v["atr14"])
	}
}

// 10 送 10 当天，均线和 RSI 不能把除权缺口当成腰斩。
func TestExRightsDayAdjusted(t *testing.T) {
	e := NewEngine(engineDay(), EngineConfig{StaleAfter: 10 * time.Second})
	e.Load(StockInfo{Symbol: "600000.SH", Adj: 1}, flatHistory(80, 20))
	e.Process([]Snapshot{{Symbol: "600000.SH", Time: at("10:00:00"), AsOf: at("10:00:00"), PreClose: 10, Open: 10.1, High: 10.2, Low: 10, Last: 10.2, Volume: 1e6, Amount: 1e7, Bid: lvl(10.2, 1, 0, 0), Ask: lvl(10.21, 1, 0, 0)}}, at("10:00:00"))
	v, _, _ := e.Factors("600000.SH")
	if math.Abs(v["ma5"]-10.04) > 1e-9 || v["rsi6"] != 100 || v["atr14"] > 0.3 {
		t.Fatalf("ma5=%v rsi6=%v atr=%v", v["ma5"], v["rsi6"], v["atr14"])
	}
	if info, _ := e.StockInfoOf("600000.SH"); info.Adj != 2 {
		t.Fatalf("adj=%v", info.Adj)
	}
}

// 缺了几天日线造成的价差不是除权，不得改因子。
func TestHistoryGapIsNotExRights(t *testing.T) {
	e := NewEngine(engineDay(), EngineConfig{StaleAfter: 10 * time.Second})
	h := flatHistory(80, 20)
	e.Load(StockInfo{Symbol: "600000.SH", Adj: 1}, h[:70])
	e.Process([]Snapshot{{Symbol: "600000.SH", Time: at("10:00:00"), AsOf: at("10:00:00"), PreClose: 17, Open: 17, High: 17, Low: 17, Last: 17, Volume: 1}}, at("10:00:00"))
	if info, _ := e.StockInfoOf("600000.SH"); info.Adj != 1 {
		t.Fatalf("adj=%v", info.Adj)
	}
}

func TestExpiredInSession(t *testing.T) {
	cases := []struct {
		src, asOf, now string
		want           bool
	}{
		{"11:29:57", "11:29:58", "11:31:00", false}, // 午休检查点
		{"11:29:57", "11:29:58", "13:00:03", false}, // 下午第一轮，源还没更新
		{"11:20:00", "11:20:01", "13:00:03", true},  // 上午就断流
		{"15:00:00", "15:00:15", "15:00:16", false}, // 收盘价晚到
		{"14:57:30", "15:05:00", "15:05:00", false}, // 收盘后重新拉到，已是终态
		{"14:57:30", "14:57:31", "15:05:00", true},  // 14:57 之后再没拉到过
		{"14:30:00", "15:05:00", "15:05:00", true},  // 源本身停在 14:30
		{"10:00:00", "10:00:20", "10:00:20", true},
		{"09:25:02", "09:25:03", "09:26:00", false},
	}
	for _, c := range cases {
		s := Snapshot{Time: at(c.src), AsOf: at(c.asOf)}
		if got := s.ExpiredInSession(at(c.now), 10*time.Second); got != c.want {
			t.Errorf("%+v got %v", c, got)
		}
	}
}

// 冷门股十几秒没有盘口变化时，个股标 stale，全市场不标；整条行情断掉时立刻标。
func TestMarketStaleIgnoresQuietStocks(t *testing.T) {
	e := NewEngine(engineDay(), EngineConfig{StaleAfter: 10 * time.Second})
	mk := func(i int, src, now string) Snapshot {
		return Snapshot{Symbol: fmt.Sprintf("60%04d.SH", i), Time: at(src), AsOf: at(now), PreClose: 10, Last: 10, High: 10, Low: 10, Volume: 100, Bid: lvl(9.99, 1, 0, 0), Ask: lvl(10, 1, 0, 0)}
	}
	round := func(quiet int, src, now string) Sentiment {
		var ss []Snapshot
		for i := 0; i < 100; i++ {
			if i < quiet {
				ss = append(ss, mk(i, src, now))
			} else {
				ss = append(ss, mk(i, now, now))
			}
		}
		e.Process(ss, at(now))
		return e.Sentiment(at(now))
	}
	round(0, "10:00:00", "10:00:00")
	if round(20, "10:00:00", "10:00:20").Stale {
		t.Fatal("20% 冷门股 20 秒没更新，不是断流")
	}
	if !round(20, "10:00:00", "10:01:10").Stale {
		t.Fatal("20% 超过一分钟没更新应标 stale")
	}
	if !round(100, "10:01:10", "10:01:25").Stale {
		t.Fatal("全市场同时停更应立即标 stale")
	}
}

func TestSentimentBeforeFirstTrade(t *testing.T) {
	e := NewEngine(engineDay(), EngineConfig{StaleAfter: 10 * time.Second, PrevPhase: PhaseHot})
	e.Process([]Snapshot{{Symbol: "600000.SH", Time: at("09:20:00"), AsOf: at("09:20:00"), PreClose: 10, Last: 11}}, at("09:20:00"))
	if s := e.Sentiment(at("09:20:00")); s.Phase != PhaseHot || !s.Stale {
		t.Fatalf("%+v", s)
	}
}

// 昨日涨停只剩 1 只可统计且跌 3.5% 时，不能据此把全市场判成冰点。
func TestThinProfitSampleDoesNotSetPhase(t *testing.T) {
	r := DefaultRules()
	s := Sentiment{UpCount: 60, BrokenRate: 0.2, ProfitEffect: -3.5, ProfitSample: 1}
	if got := r.Classify(s, PhaseWarm).Phase; got == PhaseIce || got == PhaseFade {
		t.Fatal(got)
	}
	s.ProfitSample = 30
	if got := r.Classify(s, PhaseWarm).Phase; got != PhaseIce {
		t.Fatal(got)
	}
}

// 国庆长假：9-30 之后外盘走了 4 天，开盘冲击要按累计计，不能只取最后一天。
func TestImpulseCompoundsLongHoliday(t *testing.T) {
	d := func(m time.Month, day int) time.Time {
		return time.Date(2026, m, day, 0, 0, 0, 0, engineDay().Location())
	}
	var qs []Quote
	for i, p := range []float64{3, 2.5, 2, -0.5} {
		qs = append(qs, Quote{Code: "SOX", TradeDate: d(10, 2+i*2), PctChg: pctPtr(p), AsOf: d(10, 3+i*2)})
	}
	m := []Mapping{{Asset: "SOX", Sector: "S", Weight: 1}}
	got := Impulse(qs, m, d(9, 30), d(10, 9).Add(9*time.Hour))["S"]
	want := (1.03*1.025*1.02*0.995 - 1) * 100
	if math.Abs(got-want) > 1e-9 {
		t.Fatalf("got %v want %v", got, want)
	}
	// 中间一天没取到，整个标的缺失。
	qs[1].PctChg = nil
	if v, ok := Impulse(qs, m, d(9, 30), d(10, 9).Add(9*time.Hour))["S"]; ok {
		t.Fatalf("缺一天仍给出 %v", v)
	}
}

// 15:05 定稿时快照停在 15:00，这是终态，不是过期：下游只读 stale=false 的行，标错等于收盘截面永远没人用。
func TestCloseCrossSectionIsNotStale(t *testing.T) {
	e := NewEngine(engineDay(), EngineConfig{StaleAfter: 10 * time.Second})
	mk := func(src, wrote string, last float64, vol int64) []Snapshot {
		var ss []Snapshot
		for i := 0; i < 20; i++ {
			ss = append(ss, Snapshot{Symbol: fmt.Sprintf("60%04d.SH", i), Time: at(src), AsOf: at(wrote), PreClose: 10, Open: 10, High: 10.5, Low: 10, Last: last, Volume: vol, Amount: float64(vol) * last, Bid: lvl(9.99, 1, 0, 0), Ask: lvl(10.6, 1, 0, 0)})
		}
		return ss
	}
	e.Process(mk("14:56:57", "14:56:58", 10, 100), at("14:56:58"))
	e.Process(mk("15:00:00", "15:00:14", 10.5, 200), at("15:00:15")) // 收盘价晚到 15 秒
	e.Process(mk("15:00:00", "15:05:00", 10.5, 200), at("15:05:00"))
	bars, rows := e.CloseDay()
	if len(bars) != 20 || bars[0].Close != 10.5 || rows[0].Stale {
		t.Fatalf("close=%v stale=%v", bars[0].Close, rows[0].Stale)
	}
	if e.Sentiment(at("15:00:00")).Stale {
		t.Fatal("收盘情绪不应 stale")
	}
}
