package market

import (
	"testing"
	"time"

	"server/pkg/tradecal"
)

// 2026-12-29 库内累计及新浪、腾讯盘后回包的量额。测试用时刻用于重放迟到和乱序，非逐帧档案。
func TestClosingAuctionVolumeAndFailover(t *testing.T) {
	end := time.Date(2026, 12, 29, 15, 0, 0, 0, tradecal.Shanghai())
	start := Snapshot{Symbol: "600519.SH", Source: "sina", Time: end.Add(-2 * time.Minute), Open: 1528, High: 1542, Low: 1523, Last: 1532, Volume: 2271089, Amount: 3481222589}
	final := start
	final.Time, final.Volume, final.Amount = end, 2310170, 3541094681
	rounded := final
	rounded.Source, rounded.Volume = "tencent", 2310200
	for _, late := range []bool{false, true} {
		rounded.Time = end
		e := NewEngine(end, EngineConfig{StaleAfter: 10 * time.Second})
		e.Process([]Snapshot{start}, start.Time)
		mid := start
		mid.Time = end.Add(-time.Second)
		e.Process([]Snapshot{mid}, mid.Time)
		if late {
			e.Flush(end.Add(time.Minute))
		}
		got := e.Process([]Snapshot{rounded}, end.Add(time.Minute)).Bars
		got = append(got, e.Flush(end.Add(time.Minute))...)
		if len(got) != 1 || got[0].Volume != 39111 {
			t.Fatalf("late=%t 整手源 %+v", late, got)
		}
		got = e.Process([]Snapshot{final}, end.Add(2*time.Minute)).Bars
		if len(got) != 1 || !got[0].Time.Equal(end.Add(-time.Minute)) || got[0].Volume != 39081 || got[0].Amount != 59872092 || got[0].Close != 1532 {
			t.Fatalf("late=%t 精确股数订正 %+v", late, got)
		}
		rounded.Time = end.Add(time.Minute)
		for _, repeat := range []Snapshot{final, rounded, mid} {
			if up := e.Process([]Snapshot{repeat}, end.Add(3*time.Minute)); len(up.Bars) != 0 {
				t.Fatalf("重复写入 %+v", up)
			}
		}
		daily, factors := e.CloseDay()
		if len(daily) != 1 || daily[0].Incomplete || daily[0].Volume != final.Volume || daily[0].Amount != final.Amount || factors[0].Stale {
			t.Fatalf("收盘量额回退 %+v %+v", daily, factors)
		}
	}
}

func TestClosingAuctionMissingSnapshot(t *testing.T) {
	e := NewEngine(engineDay(), EngineConfig{})
	s := Snapshot{Symbol: "600519.SH", Time: at("14:59:59"), Last: 1532, Volume: 2271089, Amount: 3481222589}
	e.Process([]Snapshot{s}, s.Time)
	daily, rows := e.CloseDay()
	if len(daily) != 1 || !daily[0].Incomplete || daily[0].Volume != s.Volume || !rows[0].Stale {
		t.Fatalf("缺收盘快照需保留并标记 %+v %+v", daily, rows)
	}
}
