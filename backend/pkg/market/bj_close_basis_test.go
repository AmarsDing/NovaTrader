package market

import (
	"testing"
	"time"
)

// 12 月 30 日实测：两份收盘价一致，腾讯的总量与竞价累计差 600045 股。
func TestBJClosingTurnoverWaitsForAuctionBasis(t *testing.T) {
	e := NewEngine(engineDay(), EngineConfig{})
	exact := Snapshot{Symbol: "920208.BJ", Source: "sina", Time: at("15:30:02"), Open: 9.37, High: 9.61, Low: 9.30, Last: 9.49, PreClose: 9.35, Volume: 1294655, Amount: 12227811.38}
	total := exact
	total.Time = at("15:34:02")
	total.Source = "tencent"
	total.Volume = 1894700
	total.Amount = 17807811
	now := total.Time.Add(time.Second)
	if u := e.Process([]Snapshot{total}, now); len(u.Bars) != 0 || u.Expired != 1 {
		t.Fatal(u.Expired, len(u.Bars))
	}
	e.Process([]Snapshot{exact}, now)
	if u := e.Process([]Snapshot{total}, now); len(u.Bars) != 0 || u.Expired != 0 {
		t.Fatal("changed close")
	}
	daily, _ := e.CloseDay()
	if len(daily) != 1 || daily[0].Volume != exact.Volume || daily[0].Amount != exact.Amount {
		t.Fatalf("wrong basis %+v", daily)
	}
}
