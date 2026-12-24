package journal

import (
	"math"
	"testing"
	"time"
)

func at(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, shanghai)
	if err != nil {
		panic(err)
	}
	return t
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestBuildTripsFIFOAndClose(t *testing.T) {
	fills := []Fill{
		{Symbol: "600000.SH", Side: "buy", Qty: 100, Price: 10, Fee: 1, SignalID: "7", At: at("2026-12-01 09:40")},
		{Symbol: "600000.SH", Side: "buy", Qty: 100, Price: 11, Fee: 1, At: at("2026-12-01 10:10")},
		{Symbol: "600000.SH", Side: "sell", Qty: 200, Price: 12, Fee: 2, At: at("2026-12-03 10:00")},
		{Symbol: "000001.SZ", Side: "buy", Qty: 100, Price: 5, At: at("2026-12-04 14:00")},
		{Symbol: "000002.SZ", Side: "sell", Qty: 100, Price: 5, At: at("2026-12-04 14:00")}, // 期初持仓，不进日志
	}
	sigs := map[string]Signal{"7": {ID: "7", Strategy: "first_board", Entry: 10.2, Stop: 9.5, At: at("2026-12-01 09:35")}}
	trips := BuildTrips(fills, sigs)
	if len(trips) != 2 {
		t.Fatalf("want 2 trips, got %d", len(trips))
	}
	open, closed := trips[0], trips[1]
	if open.Status != "open" || open.Symbol != "000001.SZ" || open.PnL != nil {
		t.Fatalf("open trip wrong: %+v", open)
	}
	if closed.Status != "closed" || closed.Qty != 200 || !near(closed.AvgEntry, 10.5) {
		t.Fatalf("closed trip wrong: %+v", closed)
	}
	if !near(*closed.PnL, 200*12-10.5*200-4) {
		t.Fatalf("pnl %v", *closed.PnL)
	}
	if *closed.HoldDays != 2 || closed.HoldBand != "2-3d" || closed.Session != "morning" {
		t.Fatalf("hold/session wrong: %d %s %s", *closed.HoldDays, closed.HoldBand, closed.Session)
	}
	if closed.Strategy != "first_board" || closed.Slippage == nil || !near(*closed.Slippage, 10.5/10.2-1) {
		t.Fatalf("signal link wrong: %+v", closed)
	}
	if closed.DelaySec == nil || *closed.DelaySec != 300 {
		t.Fatalf("delay wrong: %v", closed.DelaySec)
	}
	wantR := (200*12 - 10.5*200 - 4) / ((10.5 - 9.5) * 200)
	if closed.R == nil || !near(*closed.R, wantR) {
		t.Fatalf("R wrong: %v want %v", closed.R, wantR)
	}
}

func TestApplyBarsDailyApproxAndTPlusOne(t *testing.T) {
	trips := BuildTrips([]Fill{
		{Symbol: "A", Side: "buy", Qty: 100, Price: 10, At: at("2026-12-01 10:00")},
		{Symbol: "A", Side: "sell", Qty: 100, Price: 11, At: at("2026-12-03 10:00")},
	}, nil)
	tr := trips[0]
	daily := []Bar{
		{At: at("2026-12-01 00:00"), High: 13, Low: 9.5}, // 入场当天的最高价不能算作可卖出价
		{At: at("2026-12-02 00:00"), High: 12, Low: 9.8},
		{At: at("2026-12-03 00:00"), High: 11.5, Low: 10.5},
	}
	ApplyBars(&tr, nil, daily, at("2026-12-07 10:00"))
	if !tr.Approx || tr.MFE == nil || !near(*tr.MFE, 0.3) || !near(*tr.MAE, -0.05) {
		t.Fatalf("mfe/mae wrong: %+v", tr)
	}
	if tr.ExitEff == nil || !near(*tr.ExitEff, 100.0/200.0) {
		t.Fatalf("exit eff wrong: %v", tr.ExitEff)
	}
}

func TestApplyBarsPrefersMinute(t *testing.T) {
	trips := BuildTrips([]Fill{{Symbol: "A", Side: "buy", Qty: 100, Price: 10, At: at("2026-12-01 10:00")}}, nil)
	tr := trips[0]
	minute := []Bar{{At: at("2026-12-01 09:50"), High: 20, Low: 1}, {At: at("2026-12-01 10:30"), High: 10.4, Low: 9.9}}
	ApplyBars(&tr, minute, nil, at("2026-12-01 11:00"))
	if tr.Approx || !near(*tr.MFE, 0.04) || !near(*tr.MAE, -0.01) || tr.ExitEff != nil {
		t.Fatalf("minute bars wrong: %+v", tr)
	}
}

func TestSummarizeAndExecution(t *testing.T) {
	trips := BuildTrips([]Fill{
		{Symbol: "A", Side: "buy", Qty: 100, Price: 10, SignalID: "1", At: at("2026-12-01 09:31")},
		{Symbol: "A", Side: "sell", Qty: 100, Price: 11, At: at("2026-12-02 10:00")},
		{Symbol: "B", Side: "buy", Qty: 100, Price: 10, SignalID: "2", At: at("2026-12-01 13:30")},
		{Symbol: "B", Side: "sell", Qty: 100, Price: 9, At: at("2026-12-02 10:00")},
	}, map[string]Signal{"1": {Strategy: "s1", Entry: 10}, "2": {Strategy: "s1", Entry: 9.9}})
	groups := Summarize(trips)
	var s1 *Group
	for i := range groups {
		if groups[i].Dim == "strategy" && groups[i].Key == "s1" {
			s1 = &groups[i]
		}
	}
	if s1 == nil || s1.Trades != 2 || s1.Wins != 1 || !near(*s1.WinRate, 0.5) || !near(*s1.Expectancy, 0) {
		t.Fatalf("summary wrong: %+v", s1)
	}
	ex := SummarizeExecution(trips)
	if ex.Trades != 2 || ex.WorseThanSig != 1 || !near(*ex.AvgSlippage, (0+(10/9.9-1))/2) {
		t.Fatalf("execution wrong: %+v", ex)
	}
}

func TestBuildTrips_ReverseTIntradayPairingAndUnpairedBaseSellIgnored(t *testing.T) {
	fills := []Fill{
		// Same-day Reverse-T: sell high @12.10, buyback low @11.90
		{Symbol: "600519.SH", Side: "sell", Qty: 500, Price: 12.10, Fee: 9.0, SignalID: "rev1", At: at("2026-12-04 10:15")},
		{Symbol: "600519.SH", Side: "buy", Qty: 500, Price: 11.90, Fee: 5.0, At: at("2026-12-04 13:45")},
		// Unpaired overnight base sell on next day -> must still be discarded
		{Symbol: "000002.SZ", Side: "sell", Qty: 300, Price: 8.50, Fee: 5.0, At: at("2026-12-04 14:20")},
		{Symbol: "000002.SZ", Side: "buy", Qty: 300, Price: 8.20, Fee: 5.0, At: at("2026-12-05 10:00")},
	}
	sigs := map[string]Signal{
		"rev1": {ID: "rev1", Strategy: "intraday_t0", Entry: 12.20, Stop: 12.60, At: at("2026-12-04 10:14")},
	}
	trips := BuildTrips(fills, sigs)
	if len(trips) != 2 {
		t.Fatalf("want 2 trips (1 closed reverse_t + 1 open next-day long), got %d: %+v", len(trips), trips)
	}
	// Sorted by OpenAt desc: trips[0] is 2026-12-05 open long on 000002.SZ, trips[1] is 2026-12-04 reverse_t on 600519.SH
	rev := trips[1]
	if rev.Symbol != "600519.SH" || rev.Direction != "reverse_t" || rev.Status != "closed" {
		t.Fatalf("unexpected reverse_t trip: %+v", rev)
	}
	if rev.HoldDays == nil || *rev.HoldDays != 0 || rev.HoldBand != "intraday_t0" {
		t.Fatalf("reverse_t hold wrong: days=%v band=%s", rev.HoldDays, rev.HoldBand)
	}
	wantPnL := (12.10-11.90)*500 - 14.0
	if rev.PnL == nil || !near(*rev.PnL, wantPnL) {
		t.Fatalf("reverse_t PnL = %v, want %v", rev.PnL, wantPnL)
	}
	// Sold at 12.10 vs signal entry 12.20 -> worse sell execution => positive slippage
	wantSlip := -1.0 * (12.10/12.20 - 1.0)
	if rev.Slippage == nil || !near(*rev.Slippage, wantSlip) {
		t.Fatalf("reverse_t signed slippage = %v, want %v", rev.Slippage, wantSlip)
	}
	// Cross-day sell on 000002.SZ must NOT pair with next-day buy; next-day buy opens normal long
	nextLong := trips[0]
	if nextLong.Symbol != "000002.SZ" || nextLong.Direction != "long" || nextLong.Status != "open" {
		t.Fatalf("cross-day sell must not pair as reverse_t: %+v", nextLong)
	}
}

func TestReverseTExcursionsAreInverted(t *testing.T) {
	trip := Trip{Direction: "reverse_t", Status: "closed", AvgEntry: 10, Qty: 100, OpenAt: at("2026-12-04 10:00"), CloseAt: at("2026-12-04 14:00")}
	ApplyBars(&trip, []Bar{{At: at("2026-12-04 11:00"), High: 10.2, Low: 9.5}}, nil, at("2026-12-04 15:00"))
	if trip.MFE == nil || trip.MAE == nil || !near(*trip.MFE, 0.05) || !near(*trip.MAE, -0.02) {
		t.Fatalf("先卖 10 后最低 9.5、最高 10.2，应为 +5%% / -2%%：%v %v", *trip.MFE, *trip.MAE)
	}
}
