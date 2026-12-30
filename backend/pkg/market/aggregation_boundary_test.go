package market

import (
	"testing"
	"time"
)

func boundaryQuote(tick string, volume int64, amount float64) Snapshot {
	return Snapshot{Symbol: "600519.SH", Source: "tencent", Time: at(tick), PreClose: 10,
		Open: 10, High: 11, Low: 9, Last: 10, Volume: volume, Amount: amount}
}

func TestMinuteBaselinePerSymbol(t *testing.T) {
	for _, auction := range []bool{false, true} {
		e := NewEngine(engineDay(), EngineConfig{})
		if auction {
			e.Process([]Snapshot{boundaryQuote("09:25:00", 100, 1000)}, at("09:25:00"))
		}
		other := boundaryQuote("09:30:05", 100, 1000)
		other.Symbol = "600000.SH"
		e.Process([]Snapshot{other}, other.Time)
		e.Flush(at("09:31:06"))
		e.Process([]Snapshot{boundaryQuote("13:00:12", 120000, 1200000)}, at("13:00:12"))
		if up := e.Process([]Snapshot{boundaryQuote("13:01:12", 120500, 1205000)}, at("13:01:12")); len(up.Bars) != 0 {
			t.Fatalf("auction=%t 另一股或竞价提供了虚假分钟基线 %+v", auction, up.Bars)
		}
		if got := e.Flush(at("13:02:06")); len(got) != 1 || got[0].Volume != 500 || got[0].Amount != 5000 {
			t.Fatalf("接入后的首个完整分钟 %+v", got)
		}
	}
}

func TestMinuteGapDoesNotInventTrades(t *testing.T) {
	for _, flush := range []bool{false, true} {
		a := NewAggregator("600519.SH")
		a.Push(boundaryQuote("09:30:50", 100, 1000))
		var bars []Bar
		if flush {
			bars = a.Flush(at("09:33:06"), 5*time.Second)
		}
		bars = append(bars, a.Push(boundaryQuote("09:33:21", 500, 5000))...)
		bars = append(bars, a.Push(boundaryQuote("09:33:56", 600, 6000))...)
		bars = append(bars, a.Push(boundaryQuote("09:34:03", 700, 7000))...)
		bars = append(bars, a.Flush(at("09:35:06"), 5*time.Second)...)
		if len(bars) != 2 || !bars[0].Time.Equal(at("09:30:00")) || !bars[1].Time.Equal(at("09:34:00")) ||
			bars[1].Volume != 100 || bars[1].Amount != 1000 {
			t.Fatalf("flush=%t 缺帧期间不能按零成交或把增量全计入 09:33 %+v", flush, bars)
		}
	}
}

func TestMinuteUnpairedTurnover(t *testing.T) {
	e := NewEngine(engineDay(), EngineConfig{})
	e.Process([]Snapshot{boundaryQuote("09:30:45", 100000, 1000000)}, at("09:30:45"))
	for _, q := range []Snapshot{boundaryQuote("09:31:35", 100000, 1000300), boundaryQuote("09:31:36", 100100, 1000000)} {
		if up := e.Process([]Snapshot{q}, q.Time); len(up.Bars) != 0 || len(up.Changed) != 0 {
			t.Fatalf("单边增量已进入聚合 %+v", up)
		}
	}
	e.Process([]Snapshot{boundaryQuote("09:31:45", 100100, 1001000)}, at("09:31:45"))
	if got := e.Flush(at("09:32:06")); len(got) != 1 || got[0].Volume != 100 || got[0].Amount != 1000 {
		t.Fatalf("单边增量污染后续基线 %+v", got)
	}
}

func TestMinuteShareCorrectionAcrossBoundary(t *testing.T) {
	for _, flush := range []bool{false, true} {
		for _, shares := range []int64{99970, 100030} {
			e := NewEngine(engineDay(), EngineConfig{})
			q := boundaryQuote("09:30:55", 100000, float64(shares)*10)
			e.Process([]Snapshot{q}, q.Time)
			if flush {
				e.Flush(at("09:31:06"))
			}
			q.Time, q.Source, q.Volume = at("09:31:07"), "sina", shares
			got := e.Process([]Snapshot{q}, q.Time).Bars
			if len(got) != 1 || got[0].Volume != shares || !got[0].Time.Equal(at("09:30:00")) ||
				e.stocks[q.Symbol].recent.n != 1 {
				t.Fatalf("flush=%t 同额订正应只改原分钟 %+v", flush, got)
			}
			q.Time, q.Volume, q.Amount = at("09:31:34"), shares+100, q.Amount+1000
			e.Process([]Snapshot{q}, q.Time)
			got = e.Flush(at("09:32:06"))
			if len(got) != 1 || got[0].Volume != 100 || got[0].Amount != 1000 {
				t.Fatalf("flush=%t 订正污染下分钟 %+v", flush, got)
			}
		}
	}
}

func TestMinuteShareCorrectionAfterQuietMinutes(t *testing.T) {
	e := NewEngine(engineDay(), EngineConfig{})
	q := boundaryQuote("09:30:55", 100000, 999700)
	e.Process([]Snapshot{q}, q.Time)
	q.Time = at("09:32:12")
	e.Process([]Snapshot{q}, q.Time)
	e.Flush(at("09:33:06"))
	q.Time, q.Source, q.Volume = at("09:33:08"), "sina", 99970
	got := e.Process([]Snapshot{q}, q.Time).Bars
	if len(got) != 1 || got[0].Volume != 99970 || !got[0].Time.Equal(at("09:30:00")) {
		t.Fatalf("订正应追溯至最近一根有成交的完整分钟 %+v", got)
	}
}

func TestClosingMissingAmountCanRetry(t *testing.T) {
	e := NewEngine(engineDay(), EngineConfig{})
	q := boundaryQuote("15:00:00", 100000, 0)
	e.Process([]Snapshot{q}, q.Time)
	if _, stale, ok := e.Factors(q.Symbol); !ok || !stale {
		t.Fatal("缺少收盘成交额不能发布新鲜因子")
	}
	daily, rows := e.CloseDay()
	if len(daily) != 1 || !daily[0].Incomplete || !rows[0].Stale || len(e.Flush(at("15:01:00"))) != 0 {
		t.Fatalf("单边累计不能定稿 %+v %+v", daily, rows)
	}
	q.Amount = 1000000
	e.Process([]Snapshot{q}, at("15:01:00"))
	daily, rows = e.CloseDay()
	if len(daily) != 1 || daily[0].Incomplete || rows[0].Stale || daily[0].Amount != q.Amount {
		t.Fatalf("补齐量额后仍未定稿 %+v %+v", daily, rows)
	}
}
