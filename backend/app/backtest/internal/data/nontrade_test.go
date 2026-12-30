package data

import (
	"server/pkg/backtest"
	"testing"
	"time"
)

func TestNoTradeMarkersCannotSetPrices(t *testing.T) {
	zero := int64(0)
	a := 0.
	r := barRow{Source: "sina_zero", Volume: &zero, Amount: &a}
	if !r.nonTrade() || r.ok() {
		t.Fatal("zero marker")
	}
	r.Source = "market_agg"
	if r.nonTrade() {
		t.Fatal("unaudited quote")
	}
	r.Source = "tape_zero"
	r.Open = &a
	if r.nonTrade() {
		t.Fatal("non-null marker")
	}
	x := map[string][]backtest.MinBar{"a": {{}, {Open: 2, High: 2, Low: 2, Close: 2, Volume: 1, Amount: 2}, {}}, "b": {{}}}
	stripNonTrades(x)
	if len(x) != 1 || len(x["a"]) != 1 || x["a"][0].Open != 2 {
		t.Fatal(x)
	}
}

func TestMinuteProofBeforeMatching(t *testing.T) {
	const sym = "600519.SH"
	px, turn, qty := 10., 1000000., int64(100000)
	d := barRow{Symbol: sym, Open: &px, High: &px, Low: &px, Close: &px, Amount: &turn, Volume: &qty}
	bars := make([]backtest.MinBar, 240)
	bars[0] = backtest.MinBar{Open: 10, High: 10, Low: 10, Close: 10, Volume: qty, Amount: turn}
	bars[1] = backtest.MinBar{Open: 11, High: 11, Low: 11, Close: 11}
	by := map[string][]backtest.MinBar{sym: bars}
	check := func(rows ...barRow) error { return validateMinuteTotals(time.Time{}, rows, by) }
	if check(d) != nil || check() == nil || check(d, d) == nil {
		t.Fatal("daily bounds")
	}
	bars[0].Volume--
	if check(d) == nil {
		t.Fatal("one missing share")
	}
	bars[0].Volume++
	bars[0].High = 10.01
	if check(d) == nil {
		t.Fatal("price drift")
	}
	bars[0].High = 10
	bars[1].Amount = 0.5
	if check(d) == nil {
		t.Fatal("empty with money")
	}
	bars[1].Amount = 0
	stripNonTrades(by)
	if len(by[sym]) != 1 || by[sym][0].Volume != qty {
		t.Fatal("synthetic price leaked")
	}
}
