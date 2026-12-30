package market

import (
	"math"
	"testing"
	"time"
)

// 量额与上午汇总取自 600519.SH 2026-12-29，盘中快照仅用于重放边界。
func morningSummary() Bar {
	return Bar{Symbol: "600519.SH", Time: at("11:29:00"), Open: 1528, High: 1538, Low: 1523,
		Close: 1527, Volume: 1_289_279, Amount: 1_974_403_521}
}

func afternoonQuote(b Bar, tick string, price float64, volume int64, amount float64) Snapshot {
	return Snapshot{Symbol: b.Symbol, Time: at(tick), AsOf: at(tick), PreClose: 1527,
		Open: b.Open, High: b.High, Low: b.Low, Last: price, Volume: volume, Amount: amount}
}

func middayRestart(t *testing.T, b Bar) *Engine {
	t.Helper()
	e := NewEngine(engineDay(), EngineConfig{StaleAfter: 10 * time.Second})
	e.Load(StockInfo{Symbol: b.Symbol}, nil)
	if !e.RestoreMorning(b) || e.RestoreMorning(b) {
		t.Fatal("上午累计只能接入一次")
	}
	if !e.DataTime().IsZero() || len(e.Flush(at("13:02:10"))) != 0 {
		t.Fatal("仅载入汇总不能生成实时行情")
	}
	return e
}

func TestRestoreMorningResumesFirstMinute(t *testing.T) {
	b := morningSummary()
	e := middayRestart(t, b)
	e.Process(nil, at("12:22:10"))
	cache := afternoonQuote(b, "11:30:00", b.Close, b.Volume, b.Amount)
	e.Process([]Snapshot{cache}, at("12:23:00"))
	if out := e.Flush(at("12:23:05")); len(out) != 0 {
		t.Fatalf("午休缓存改写上午分钟 %+v", out)
	}
	first := afternoonQuote(b, "13:00:05", 1526.4, b.Volume+1000, b.Amount+1_526_400)
	last := afternoonQuote(b, "13:00:58", 1526.79, 1_338_779, 2_049_966_374)
	next := afternoonQuote(b, "13:01:10", 1526.18, 1_342_979, 2_056_376_335)
	e.Process([]Snapshot{first}, first.Time)
	e.Process([]Snapshot{last}, last.Time)
	up := e.Process([]Snapshot{next}, next.Time)
	if len(up.Bars) != 1 {
		t.Fatalf("缺少 13:00 分钟 %+v", up.Bars)
	}
	got := up.Bars[0]
	if got.Volume != 49_500 || got.Amount != 75_562_853 || !got.Time.Equal(at("13:00:00")) ||
		got.Open != first.Last || got.Low != first.Last || got.High != last.Last || got.Close != last.Last {
		t.Fatalf("13:00 混入了上午价量 %+v", got)
	}
	bars := e.Flush(at("13:02:06"))
	if len(bars) != 1 || bars[0].Volume != 4200 || bars[0].Amount != 6_409_961 {
		t.Fatalf("13:01 应继续按相邻累计做差 %+v", bars)
	}
	daily, _ := e.CloseDay()
	if len(daily) != 1 || daily[0].Volume != b.Volume+got.Volume+bars[0].Volume ||
		daily[0].Amount != b.Amount+got.Amount+bars[0].Amount {
		t.Fatalf("分钟累计与日线不符 %+v", daily)
	}
}

func TestRestoreMorningRejectsUntrustedSummary(t *testing.T) {
	e := NewEngine(engineDay(), EngineConfig{})
	valid := morningSummary()
	e.Load(StockInfo{Symbol: valid.Symbol}, nil)
	for _, change := range []func(*Bar){
		func(b *Bar) { b.Symbol = "600001.SH" },
		func(b *Bar) { b.Time = b.Time.AddDate(0, 0, -1) },
		func(b *Bar) { b.Time = at("11:28:00") },
		func(b *Bar) { b.Open = b.Low - 1 },
		func(b *Bar) { b.Close = b.High + 1 },
		func(b *Bar) { b.Amount = math.NaN() },
		func(b *Bar) { b.Volume *= 100 },
	} {
		b := valid
		change(&b)
		if e.RestoreMorning(b) {
			t.Fatalf("错误接受汇总 %+v", b)
		}
	}
	s := afternoonQuote(valid, "13:00:03", 1526.79, 1_338_779, 2_049_966_374)
	e.Process([]Snapshot{s}, s.Time)
	if e.RestoreMorning(valid) {
		t.Fatal("接收实时帧后不能重置汇总")
	}
}

func TestRestoreMorningRejectsIncompatibleQuotes(t *testing.T) {
	b := morningSummary()
	b.Symbol = "688001.SH"
	e := middayRestart(t, b)
	good := afternoonQuote(b, "13:00:05", 1526.79, 1_338_779, 2_049_966_374)
	for _, change := range []func(*Snapshot){
		func(s *Snapshot) { s.Volume *= 100 },
		func(s *Snapshot) { s.Volume = b.Volume - 1 },
		func(s *Snapshot) { s.Amount = b.Amount },
		func(s *Snapshot) { s.Amount += 1_000_000 }, // 全天均价仍合理，但分段均价超界
		func(s *Snapshot) { s.Last = b.High + 1 },
		func(s *Snapshot) { s.Low = 0 },
	} {
		bad := good
		change(&bad)
		if up := e.Process([]Snapshot{bad}, bad.Time); up.Expired != 1 || len(up.Bars) != 0 {
			t.Fatalf("不兼容快照进入计算 %+v", bad)
		}
	}
	e.Process([]Snapshot{good}, good.Time)
	bad := good
	bad.Volume *= 100
	e.Process([]Snapshot{bad}, bad.Time)
	got := e.Flush(at("13:01:06"))
	if len(got) != 1 || got[0].Volume != 49_500 || got[0].Amount != 75_562_853 {
		t.Fatalf("正常帧被切源异常污染 %+v", got)
	}
}

func TestColdStartWaitsForEachSymbol(t *testing.T) {
	b := morningSummary()
	e := NewEngine(engineDay(), EngineConfig{StaleAfter: 10 * time.Second})
	e.Process(nil, at("09:30:00"))
	stale := afternoonQuote(b, "09:30:03", 1527, 100, 152700)
	stale.Stale = true
	e.Process([]Snapshot{stale}, stale.Time)
	e.Process(nil, at("12:22:10"))
	// 休市时按交易时间算年龄，缓存仍可供展示，却不能据此认定 11:29 已封口。
	cache := afternoonQuote(b, "11:29:57", b.Close, b.Volume-100, b.Amount-152700)
	if up := e.Process([]Snapshot{cache}, at("12:25:10")); up.Expired != 0 {
		t.Fatal("该快照在午休展示仍有效")
	}
	first := afternoonQuote(b, "13:00:58", 1526.79, 1_338_779, 2_049_966_374)
	other := first
	other.Symbol = "600000.SH"
	other.Time, other.AsOf = at("13:00:01"), at("13:00:01")
	e.Process([]Snapshot{other}, other.Time)
	e.Process([]Snapshot{first}, first.Time)
	if out := e.Flush(at("13:01:06")); len(out) != 0 {
		t.Fatalf("缺少上午累计时不应发布 13:00 %+v", out)
	}
	next := afternoonQuote(b, "13:01:10", 1526.18, 1_342_979, 2_056_376_335)
	e.Process([]Snapshot{next}, next.Time)
	got := e.Flush(at("13:02:06"))
	if len(got) != 1 || got[0].Volume != 4200 || got[0].Amount != 6_409_961 || got[0].Symbol != b.Symbol {
		t.Fatalf("不应为另一个缺帧标的补线，已接入标的仅取增量 %+v", got)
	}
}

func TestRestoreMorningMissedFirstMinute(t *testing.T) {
	b := morningSummary()
	e := middayRestart(t, b)
	first := afternoonQuote(b, "13:02:10", 1526.79, 1_338_779, 2_049_966_374)
	e.Process([]Snapshot{first}, first.Time)
	if out := e.Flush(at("13:05:10")); len(out) != 0 {
		t.Fatalf("首帧迟到后又断流，不应补线 %+v", out)
	}
	next := afternoonQuote(b, "13:05:12", 1526.18, 1_342_979, 2_056_376_335)
	e.Process([]Snapshot{next}, next.Time)
	if out := e.Flush(at("13:06:10")); len(out) != 0 {
		t.Fatalf("不能将三分钟的增量全算在 13:05 %+v", out)
	}
}

func TestEngineRejectsHundredfoldVolumeBeforeAggregation(t *testing.T) {
	e := NewEngine(engineDay(), EngineConfig{})
	s := Snapshot{Symbol: "688001.SH", Time: at("09:30:10"), Open: 30.81, High: 30.81, Low: 30.5,
		Last: 30.66, Volume: 10_275_300, Amount: 3_144_280}
	index := s
	index.Symbol = e.cfg.Rules.IndexSymbol
	up := e.Process([]Snapshot{s, index}, s.Time)
	if up.Expired != 1 || !e.index.hasLast {
		t.Fatalf("个股量纲异常应拦截，指数点位不参与量纲校验 %+v", up)
	}
	s.Volume /= 100
	s.Time = at("09:30:20")
	e.Process([]Snapshot{s}, s.Time)
	s.Volume *= 100
	s.Time = at("09:30:25")
	if up := e.Process([]Snapshot{s}, s.Time); up.Expired != 1 {
		t.Fatal("切源后的百倍错量污染累计")
	}
	got := e.Flush(at("09:31:06"))
	if len(got) != 1 || got[0].Volume != 102_753 || got[0].Amount != 3_144_280 {
		t.Fatalf("错误快照写入首根 %+v", got)
	}
}
