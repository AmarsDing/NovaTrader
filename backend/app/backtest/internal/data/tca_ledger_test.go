package data

import (
	"math"
	"server/ent"
	"server/pkg/backtest"
	"testing"
	"time"
)

func TestLiveObservation(t *testing.T) {
	day, _ := backtest.ParseDay("2026-12-29")
	now := day.Add(18 * time.Hour)
	o := ent.TradeOrder{Book: "live", Channel: "qmt", ClientOrderID: "test", Symbol: "000001.SZ", Side: "buy", Volume: 500, Filled: 300, Status: "cancelled", CreatedAt: day.Add(10 * time.Hour)}
	f1 := ent.TradeFill{Book: "live", ClientOrderID: o.ClientOrderID, Symbol: o.Symbol, Side: o.Side, Qty: 100, Price: 10, Fee: 1}
	f2 := f1
	f2.Qty = 200
	f2.Price = 13
	f2.Fee = 3
	fills := []*ent.TradeFill{&f1, &f2}
	x, y, z := 1e9, 2e8, 15.0
	bars := []*ent.MarketData{
		{BarTime: day, Close: &z, Amount: &x},
		{BarTime: day.AddDate(0, 0, -1), Amount: &y},
	}
	note := `{"r":9.8,"ab":9.9,"aa":10.1,"mv":9000}`
	row, ok := liveObservation(&o, note, fills, bars, now)
	if !ok || row.ArrivalPrice != 10 || row.DecisionPrice != 9.8 || row.AvgExecPrice != 12 || row.ExplicitFees != 4 || row.ClosePrice != 15 || row.ADVYuan == nil || *row.ADVYuan != 2e8 || row.BarVolume == nil || *row.BarVolume != 9000 {
		t.Fatalf("bad aggregate %+v", row)
	}
	if _, ok := liveObservation(&o, note, fills, bars, day.Add(14*time.Hour)); ok {
		t.Fatal("partial used future close")
	}
	if _, ok := liveObservation(&o, note, fills[:1], bars, now); ok {
		t.Fatal("missing fills used")
	}
	if _, ok := liveObservation(&o, `{"dp":10}`, fills, bars, now); ok {
		t.Fatal("missing arrival used")
	}
	if _, ok := liveObservation(&o, `{"ap":10}`, fills, bars, now); ok {
		t.Fatal("missing decision used")
	}
	for _, change := range []func(*ent.TradeOrder){
		func(x *ent.TradeOrder) { x.Status = "submitted" }, func(x *ent.TradeOrder) { x.Book = "paper" },
		func(x *ent.TradeOrder) { x.Channel = "sim" }, func(x *ent.TradeOrder) { x.Filled = 0 },
		func(x *ent.TradeOrder) { x.Status = "filled" },
	} {
		test := o
		change(&test)
		if _, ok := liveObservation(&test, note, fills, bars, now); ok {
			t.Fatal("invalid order accepted")
		}
	}
	for _, change := range []func(*ent.TradeFill){
		func(x *ent.TradeFill) { x.Qty++ }, func(x *ent.TradeFill) { x.Book = "paper" },
		func(x *ent.TradeFill) { x.Side = "sell" }, func(x *ent.TradeFill) { x.Symbol = "000002.SZ" },
		func(x *ent.TradeFill) { x.Fee = math.NaN() }, func(x *ent.TradeFill) { x.ClientOrderID = "other" },
	} {
		test := f2
		change(&test)
		if _, ok := liveObservation(&o, note, []*ent.TradeFill{&f1, &test}, bars, now); ok {
			t.Fatal("invalid fill accepted")
		}
	}
	o.Volume = o.Filled
	o.Status = "filled"
	row, ok = liveObservation(&o, note, fills, nil, now)
	if !ok || row.ADVYuan != nil {
		t.Fatal("missing ADV must remain unknown")
	}
}
