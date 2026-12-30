package data

import (
	"server/ent"
	"server/pkg/tradecal"
	"strings"
	"testing"
	"time"
)

func TestRecoveryCannotManufactureVolumeOrEraseEvidence(t *testing.T) {
	now := time.Date(2026, 12, 30, 16, 0, 0, 0, tradecal.Shanghai())
	ref := Recovery{Symbol: "600519.SH", Day: "2026-12-30", Adj: 1, Source: "sina_tx_close", OHLC: []float64{10, 11, 10, 11, 200, 2100, 10}, Bars: [][]float64{{0, 10, 10, 10, 10, 100, 1000}, {239, 11, 11, 11, 11, 100, 1100}}}
	if err := ref.Validate(now); err != nil {
		t.Fatal(err)
	}
	if ref.Validate(now.Add(-time.Hour)) == nil {
		t.Fatal("unclosed")
	}
	for _, bad := range []func(*Recovery){
		func(r *Recovery) { r.Bars = r.Bars[:1] }, func(r *Recovery) { r.Source = "other" }, func(r *Recovery) { r.PriorSource = "eastmoney" }, func(r *Recovery) { r.Bars = [][]float64{{0, 10, 11, 10, 11, 200, 2102}} }, func(r *Recovery) { r.Bars = nil; r.Prior = r.OHLC; r.PriorAdj = 1; r.PriorSource = "l2_tdx" },
	} {
		v := ref
		bad(&v)
		if v.Validate(now) == nil {
			t.Fatal(v)
		}
	}
}

func TestClosingWindowMatchesTicksAndMinute(t *testing.T) {
	now := time.Date(2026, 12, 30, 17, 0, 0, 0, tradecal.Shanghai())
	// 14:55:01 与末笔正好相距 60 秒，应只参加分钟合计，不参加收盘价。
	v := Recovery{Symbol: "600519.SH", Day: "2026-12-30", Adj: 1, Source: "l2_close_vwap",
		OHLC:   []float64{9, 11, 9, 10.5, 300, 3000, 10},
		Window: [][]int64{{53701, 900, 100}, {53710, 1000, 100}, {53761, 1100, 100}},
		Bars:   [][]float64{{235, 9, 10, 9, 10, 200, 1900}, {236, 11, 11, 11, 11, 100, 1100}}}
	if err := v.Validate(now); err != nil {
		t.Fatal(err)
	}
	v.Window[0][2]++
	if v.Validate(now) == nil {
		t.Fatal("window mismatch")
	}
	v.Window[0][2]--
	v.OHLC[3] = 11
	if v.Validate(now) == nil {
		t.Fatal("last trade is not official close")
	}
	v.OHLC[3] = 10.5
	v.Window[2][0] = 53820
	if v.Validate(now) == nil {
		t.Fatal("closing auction")
	}
}

func TestOnlyFullTapeCanDisplaceEarlierFlatCorrections(t *testing.T) {
	if !canReplaceMinute("l2_sohu", "dw_flat") || !canRefineDaily("dw_flat_tdx", "l2_sohu") || canReplaceMinute("dw_verified", "dw_flat") || canReplaceMinute("l2_sohu", "l2_trades") || canReplaceMinute("sina_tx_close", "tape_verified") {
		t.Fatal("source precedence")
	}
}

func TestLegacyReferenceIsNotAMinuteTrade(t *testing.T) {
	px, q, a := 14.46, int64(0), 0.
	row := &ent.MarketData{Freq: "1m", Source: "l2_no_trade", Open: &px, High: &px, Low: &px, Close: &px, Volume: &q, Amount: &a}
	if barOK(row) {
		t.Fatal("reference price leaked")
	}
	q = 100
	a = 1446
	row.Source = "tape_verified"
	if !barOK(row) {
		t.Fatal("trade dropped")
	}
}

func TestRecoveryRejectsOversizedMixedOrRepeatedBeforeDatabase(t *testing.T) {
	r := Recovery{Symbol: "920191.BJ", Day: "2026-11-13", Adj: 1, Source: "sina_history", OHLC: []float64{10, 10, 10, 10, 100, 1000, 10}, Bars: [][]float64{{0, 10, 10, 10, 10, 100, 1000}}}
	if err := r.Validate(time.Now()); err != nil {
		t.Fatal(err)
	}
	if RecoveryLimit(true) != 3 || RecoveryLimit(false) != 180 {
		t.Fatal("transaction limit")
	}
	alt := r
	alt.Symbol = "920575.BJ"
	alt.Source = "dw_verified"
	for reason, rows := range map[string][]Recovery{"过大": {r, r, r, r}, "重复": {r, r}, "混杂": {r, alt}} {
		if e := (&Repo{}).RecoverBatch(t.Context(), rows); e == nil || !strings.Contains(e.Error(), reason) {
			t.Fatal(reason, e)
		}
	}
	r.Symbol = "000001.SZ"
	if r.Validate(time.Now()) == nil || canReplaceMinute("sina_history", "dw_verified") || canReplaceMinute("sina_history", "tape_verified") {
		t.Fatal("source boundary")
	}
}
