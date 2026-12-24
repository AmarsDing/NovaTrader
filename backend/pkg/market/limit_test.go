package market

import (
	"testing"
	"time"

	"server/pkg/tradecal"
)

func limitSnap(hhmmss string, last, high float64, bid, ask [][2]float64) Snapshot {
	return Snapshot{Symbol: "000001.SZ", Time: at(hhmmss), PreClose: 10, Open: 10, High: high, Low: 10, Last: last, Volume: 1, Bid: bid, Ask: ask}
}

func TestLimitTrackerSealBreakReseal(t *testing.T) {
	tr := NewLimitTracker("000001.SZ", at("09:30:00"), 10, 0.10, 2, false)
	up, down := tr.Prices()
	if up != 11 || down != 9 {
		t.Fatal(up, down)
	}
	if ev := tr.Push(limitSnap("09:40:00", 10.99, 11, [][2]float64{{10.99, 100}}, [][2]float64{{11, 500}})); len(ev) != 0 {
		t.Fatal("touched but not sealed", ev)
	}
	ev := tr.Push(limitSnap("09:41:00", 11, 11, [][2]float64{{11, 20000}}, nil))
	if len(ev) != 1 || ev[0].Kind != EventSeal || ev[0].SealAmount != 220000 {
		t.Fatalf("%+v", ev)
	}
	ev = tr.Push(limitSnap("10:00:00", 10.95, 11, [][2]float64{{10.95, 100}}, [][2]float64{{10.96, 100}}))
	if len(ev) != 1 || ev[0].Kind != EventBreak {
		t.Fatalf("%+v", ev)
	}
	ev = tr.Push(limitSnap("10:30:00", 11, 11, [][2]float64{{11, 5000}}, nil))
	if len(ev) != 1 || ev[0].Kind != EventReseal {
		t.Fatalf("%+v", ev)
	}
	boards := tr.Boards()
	if len(boards) != 1 {
		t.Fatalf("%+v", boards)
	}
	b := boards[0]
	if b.Status != StatusSealed || b.Consecutive != 3 || b.OpenCount != 1 ||
		b.FirstSealAt.Format("15:04") != "09:41" || b.LastSealAt.Format("15:04") != "10:30" || b.SealAmount != 55000 {
		t.Fatalf("%+v", b)
	}
	tr.Push(limitSnap("14:59:00", 10.8, 11, [][2]float64{{10.8, 1}}, [][2]float64{{10.81, 1}}))
	b = tr.Boards()[0]
	if b.Status != StatusBroken || b.Consecutive != 0 || b.OpenCount != 2 {
		t.Fatalf("%+v", b)
	}
}

// 开板时刻只记录真实的「封住→打开」事件；从未开板保持零值（不回填 as_of）。
func TestLimitTrackerLastBreakAt(t *testing.T) {
	tr := NewLimitTracker("000001.SZ", at("09:30:00"), 10, 0.10, 0, false)
	tr.Push(limitSnap("09:41:00", 11, 11, [][2]float64{{11, 20000}}, nil))
	if b := tr.Boards(); len(b) != 1 || !b[0].LastBreakAt.IsZero() {
		t.Fatalf("sealed without break should have zero last_break_at: %+v", b)
	}
	tr.Push(limitSnap("10:00:00", 10.95, 11, [][2]float64{{10.95, 100}}, [][2]float64{{10.96, 100}}))
	if b := tr.Boards(); len(b) != 1 || b[0].LastBreakAt.Format("15:04") != "10:00" {
		t.Fatalf("first break not recorded: %+v", b)
	}
	tr.Push(limitSnap("10:30:00", 11, 11, [][2]float64{{11, 5000}}, nil))
	tr.Push(limitSnap("14:59:00", 10.8, 11, [][2]float64{{10.8, 1}}, [][2]float64{{10.81, 1}}))
	b := tr.Boards()[0]
	if b.Status != StatusBroken || b.OpenCount != 2 || b.LastBreakAt.Format("15:04") != "14:59" {
		t.Fatalf("last break should be the newest break event: %+v", b)
	}
}

func TestLimitDownAndNoLimit(t *testing.T) {
	tr := NewLimitTracker("000001.SZ", at("09:30:00"), 10, 0.10, 0, false)
	s := Snapshot{Symbol: "000001.SZ", Time: at("10:00:00"), PreClose: 10, High: 10, Low: 9, Last: 9, Ask: [][2]float64{{9, 1000}}}
	tr.Push(s)
	b := tr.Boards()
	if len(b) != 1 || b[0].Direction != DirDown || b[0].Status != StatusSealed || b[0].SealAmount != 9000 {
		t.Fatalf("%+v", b)
	}
	off := NewLimitTracker("000001.SZ", at("09:30:00"), 10, 0.10, 0, true)
	off.Push(limitSnap("09:41:00", 11, 11, [][2]float64{{11, 1}}, nil))
	if off.Enabled() || off.Boards() != nil {
		t.Fatal("new listing has no limit")
	}
}

func TestBoardsFromDaily(t *testing.T) {
	b := DayBar{Time: at("15:00:00"), PreClose: 1.15, High: 1.27, Low: 1.2, Close: 1.27}
	got := BoardsFromDaily("600000.SH", b, 0.10, 1, false)
	if len(got) != 1 || got[0].Status != StatusSealed || got[0].Consecutive != 2 || got[0].LimitPrice != 1.27 {
		t.Fatalf("%+v", got)
	}
	b.Close = 1.25
	got = BoardsFromDaily("600000.SH", b, 0.10, 1, false)
	if got[0].Status != StatusBroken || got[0].Consecutive != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestNoLimitFirstFiveTradingDays(t *testing.T) {
	list := time.Date(2026, 9, 28, 0, 0, 0, 0, tradecal.Shanghai()) // 周一
	cases := []struct {
		day  string
		want bool
	}{
		{"2026-09-28", true}, {"2026-09-30", true},
		// 国庆休市 10-01 至 10-07，第 4、5 个交易日是 10-08、10-09；10-10 调休周六不开市。
		{"2026-10-09", true}, {"2026-10-12", false},
	}
	for _, c := range cases {
		d, _ := time.ParseInLocation("2006-01-02", c.day, tradecal.Shanghai())
		if got := NoLimit(nil, list, d); got != c.want {
			t.Fatalf("%s: %v want %v", c.day, got, c.want)
		}
	}
	if NoLimit(nil, time.Time{}, list) {
		t.Fatal("unknown list date")
	}
	next := list.AddDate(0, 0, 1)
	if !NoLimitFor(nil, "920001.BJ", list, list) || NoLimitFor(nil, "920001.BJ", list, next) || !NoLimitFor(nil, "301001.SZ", list, next) {
		t.Fatal("北交所只有上市首日不设涨跌幅")
	}
}

func TestLimitTrackerTouchedOnlyVsEverSealedBrokenVsResealed(t *testing.T) {
	// 1. 仅盘中摸板（High >= upPx 但从未真实封板）：TouchedOnly=true, EverSealedBroken=false, Resealed=false
	trTouched := NewLimitTracker("000001.SZ", at("09:30:00"), 10, 0.10, 0, false)
	trTouched.Push(limitSnap("09:40:00", 10.95, 11.0, [][2]float64{{10.95, 500}}, [][2]float64{{11.0, 200}}))
	bs := trTouched.Boards()
	if len(bs) != 1 || !bs[0].TouchedOnly || bs[0].EverSealedBroken || bs[0].Resealed || !bs[0].FirstSealAt.IsZero() {
		t.Fatalf("touched-only misclassified: %+v", bs)
	}

	// 2. 真实封板 -> 开板（未回封）：TouchedOnly=false, EverSealedBroken=true, Resealed=false
	trBroken := NewLimitTracker("000002.SZ", at("09:30:00"), 10, 0.10, 0, false)
	trBroken.Push(limitSnap("09:41:00", 11.0, 11.0, [][2]float64{{11.0, 5000}}, nil))
	trBroken.Push(limitSnap("10:05:00", 10.80, 11.0, [][2]float64{{10.80, 200}}, [][2]float64{{10.81, 300}}))
	bs = trBroken.Boards()
	if len(bs) != 1 || bs[0].TouchedOnly || !bs[0].EverSealedBroken || bs[0].Resealed || bs[0].OpenCount != 1 {
		t.Fatalf("ever-sealed-broken misclassified: %+v", bs)
	}

	// 3. 真实封板 -> 开板 -> 回封：TouchedOnly=false, EverSealedBroken=false, Resealed=true
	trBroken.Push(limitSnap("10:25:00", 11.0, 11.0, [][2]float64{{11.0, 8000}}, nil))
	bs = trBroken.Boards()
	if len(bs) != 1 || bs[0].Status != StatusSealed || bs[0].TouchedOnly || bs[0].EverSealedBroken || !bs[0].Resealed {
		t.Fatalf("resealed misclassified: %+v", bs)
	}
}
