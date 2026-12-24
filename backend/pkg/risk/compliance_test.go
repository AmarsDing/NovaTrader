package risk

import (
	"strings"
	"testing"
	"time"

	"server/pkg/tradecal"
)

func ptrInt64(v int64) *int64       { return &v }
func ptrFloat64(v float64) *float64 { return &v }
func ptrInt(v int) *int             { return &v }

func TestR14ComplianceParamsDefaultsAndValidation(t *testing.T) {
	p := Defaults()
	if p.MaxCancelRatio != 0.40 {
		t.Fatalf("MaxCancelRatio default = %v, want 0.40", p.MaxCancelRatio)
	}
	if p.MinOrderRestSec != 3 {
		t.Fatalf("MinOrderRestSec default = %v, want 3", p.MinOrderRestSec)
	}
	if p.MaxMinuteParticipation != 0.05 {
		t.Fatalf("MaxMinuteParticipation default = %v, want 0.05", p.MaxMinuteParticipation)
	}

	// Valid updates
	if err := p.Set("max_cancel_ratio", "0.35"); err != nil || p.MaxCancelRatio != 0.35 {
		t.Fatalf("set max_cancel_ratio failed: %v %v", err, p.MaxCancelRatio)
	}
	if err := p.Set("min_order_rest_sec", "5"); err != nil || p.MinOrderRestSec != 5 {
		t.Fatalf("set min_order_rest_sec failed: %v %v", err, p.MinOrderRestSec)
	}
	if err := p.Set("max_minute_participation", "0.03"); err != nil || p.MaxMinuteParticipation != 0.03 {
		t.Fatalf("set max_minute_participation failed: %v %v", err, p.MaxMinuteParticipation)
	}

	// Out-of-bounds rejected (cannot disable mandatory compliance gates via 0)
	if err := p.Set("max_cancel_ratio", "0"); err == nil {
		t.Fatal("max_cancel_ratio=0 should be rejected")
	}
	if err := p.Set("max_cancel_ratio", "1.1"); err == nil {
		t.Fatal("max_cancel_ratio>1 should be rejected")
	}
	if err := p.Set("min_order_rest_sec", "0"); err == nil {
		t.Fatal("min_order_rest_sec=0 should be rejected")
	}
	if err := p.Set("max_minute_participation", "0"); err == nil {
		t.Fatal("max_minute_participation=0 should be rejected")
	}
	if err := p.Set("max_minute_participation", "1.5"); err == nil {
		t.Fatal("max_minute_participation>1 should be rejected")
	}
}

func TestR14MaxCancelRatio(t *testing.T) {
	p := Defaults()

	// Daily orders < 20: high cancel ratio is NOT enforced yet.
	in := base()
	in.Counters = Counters{OrdersToday: 19, CancelsToday: 10, Today: 29}
	check(t, in, p, "")

	// Daily orders == 20, cancels == 8 -> 40.0% exactly -> passes.
	in = base()
	in.Counters = Counters{OrdersToday: 20, CancelsToday: 8, Today: 28}
	check(t, in, p, "")

	// Daily orders == 20, cancels == 9 -> 45.0% > 40% -> rejected by R14.
	in = base()
	in.Counters = Counters{OrdersToday: 20, CancelsToday: 9, Today: 29}
	d := check(t, in, p, "R14")
	if !strings.Contains(d.Reason, "撤单率") {
		t.Fatalf("expected cancel ratio reason, got: %s", d.Reason)
	}

	// Fallback when caller only populated Today + CancelsToday.
	in = base()
	in.Counters = Counters{Today: 20, CancelsToday: 9}
	check(t, in, p, "R14")

	// Protective stop-loss sell is NOT trapped by cancel-ratio gate.
	in = sellInput(1000, 1000)
	in.Order.ProtectiveStop = true
	in.Counters = Counters{OrdersToday: 20, CancelsToday: 9, Today: 29}
	check(t, in, p, "")
}

func TestR14MinOrderRestSecAndExemptions(t *testing.T) {
	p := Defaults()

	// 1. Standalone CheckCancel: 2.9s < 3s -> rejected by R14.
	d := CheckCancel(CancelInput{
		Now:      now,
		PlacedAt: now.Add(-2900 * time.Millisecond),
		Counters: Counters{OrdersToday: 5, CancelsToday: 1, Today: 6},
	}, p)
	if d.Approved || d.Rule != "R14" || !strings.Contains(d.Reason, "最小留存") {
		t.Fatalf("expected R14 min rest reject, got %+v", d)
	}

	// 2. Exactly 3.0s -> approved.
	d = CheckCancel(CancelInput{
		Now:      now,
		PlacedAt: now.Add(-3 * time.Second),
		Counters: Counters{OrdersToday: 5, CancelsToday: 1, Today: 6},
	}, p)
	if !d.Approved {
		t.Fatalf("3s rest should pass, got %+v", d)
	}

	// 3. Fail-Closed when PlacedAt is zero (missing timestamp).
	d = CheckCancel(CancelInput{
		Now:      now,
		Counters: Counters{OrdersToday: 5, CancelsToday: 1, Today: 6},
	}, p)
	if d.Approved || d.Rule != "R14" {
		t.Fatalf("missing PlacedAt must fail-closed in R14, got %+v", d)
	}

	// 4. Explicit exemption: ProtectiveStop cancels instantaneously (< 3s) AND passes.
	d = CheckCancel(CancelInput{
		Now:            now,
		PlacedAt:       now.Add(-200 * time.Millisecond),
		ProtectiveStop: true,
		Counters:       Counters{OrdersToday: 25, CancelsToday: 12, Today: 37},
	}, p)
	if !d.Approved || !strings.Contains(d.Results[0].Note, "保护性止损") {
		t.Fatalf("protective stop must be exempt from min rest & cancel ratio: %+v", d)
	}

	// 5. Explicit exemption: KillSwitch cancels instantaneously (< 3s) AND passes.
	d = CheckCancel(CancelInput{
		Now:        now,
		PlacedAt:   now.Add(-100 * time.Millisecond),
		KillSwitch: true,
		Counters:   Counters{OrdersToday: 25, CancelsToday: 12, Today: 37},
	}, p)
	if !d.Approved || !strings.Contains(d.Results[0].Note, "Kill Switch") {
		t.Fatalf("kill switch must be exempt from min rest & cancel ratio: %+v", d)
	}

	// 6. CheckCancel projects (CancelsToday+1)/OrdersToday against MaxCancelRatio.
	// 8/20 = 40%, adding 1 cancel -> 9/20 = 45% > 40% -> rejected!
	d = CheckCancel(CancelInput{
		Now:      now,
		PlacedAt: now.Add(-10 * time.Second),
		Counters: Counters{OrdersToday: 20, CancelsToday: 8, Today: 28},
	}, p)
	if d.Approved || d.Rule != "R14" || !strings.Contains(d.Reason, "撤单率") {
		t.Fatalf("projected cancel ratio 9/20 must reject: %+v", d)
	}

	// 7. Also enforced when cancel/replace goes through Check(in, p).
	placed := now.Add(-1 * time.Second)
	in := base()
	in.Order.IsCancel = true
	in.Order.CancelPlacedAt = &placed
	check(t, in, p, "R14")

	// ProtectiveStop through Check(in, p) passes instant cancel.
	in.Order.ProtectiveStop = true
	check(t, in, p, "")

	// Missing CancelPlacedAt on IsCancel through Check(in, p) fails closed.
	in = base()
	in.Order.IsCancel = true
	in.Order.CancelPlacedAt = nil
	check(t, in, p, "R14")

	// 8. ProtectiveStop BUY-order cancel routed through Check(in, p) must be exempt from BOTH
	//    MinOrderRestSec AND MaxCancelRatio (matching CheckCancel and Order.ProtectiveStop doc contract).
	in = base()
	in.Order.Side = Buy
	in.Order.IsCancel = true
	in.Order.CancelPlacedAt = &placed // 1s < 3s
	in.Order.ProtectiveStop = true
	in.Counters = Counters{OrdersToday: 20, CancelsToday: 10, Today: 30} // 55% > 40%
	d = check(t, in, p, "")
	if !strings.Contains(d.Results[13].Note, "保护性止损") {
		t.Fatalf("expected protective stop exemption note on R14, got %+v", d.Results[13])
	}

	// 9. Zero-cancel edge case: CancelsToday == 0, IsCancel == true, Today == 20 (OrdersToday == 0 fallback),
	//    MaxCancelRatio == 0.04 (< 1/20 = 0.05) -> projected 1/20 = 5% > 4% MUST reject by R14!
	strict := Defaults()
	strict.MaxCancelRatio = 0.04
	oldPlaced := now.Add(-10 * time.Second)
	in = base()
	in.Order.IsCancel = true
	in.Order.CancelPlacedAt = &oldPlaced
	in.Counters = Counters{Today: 20, CancelsToday: 0}
	d = check(t, in, strict, "R14")
	if !strings.Contains(d.Reason, "撤单率") {
		t.Fatalf("projected 1/20=5%% cancel ratio with MaxCancelRatio=4%% must reject, got: %s", d.Reason)
	}
}

func TestR14MaxMinuteParticipation(t *testing.T) {
	p := Defaults()

	// 1. Volume-based check: 1-min market vol = 100,000 shares -> 5% limit = 5,000 shares.
	in := base()
	in.Order.Volume = 5000
	in.Quote.MinuteVolume = ptrInt64(100_000)
	check(t, in, p, "")

	// 5,100 / 100,000 = 5.1% > 5% -> rejected by R14.
	in = base()
	in.Order.Volume = 5100
	in.Account.Equity = 10_000_000 // ensure R07/R08 don't shrink before R14
	in.Account.Available = 5_000_000
	in.Quote.MinuteVolume = ptrInt64(100_000)
	d := check(t, in, p, "R14")
	if !strings.Contains(d.Reason, "1 分钟成交量占比") {
		t.Fatalf("expected 1m volume participation reason, got: %s", d.Reason)
	}

	// Cumulative own volume within the same minute: 3,000 + 2,500 = 5,500 > 5,000 -> rejected.
	in = base()
	in.Order.Volume = 2500
	in.Counters.SymbolMinuteVolume = 3000
	in.Quote.MinuteVolume = ptrInt64(100_000)
	check(t, in, p, "R14")

	// 2. Amount-based fallback when MinuteVolume is nil: 1m market amount = 200,000 -> 5% = 10,000.
	in = base()
	in.Order.Price = 10.00
	in.Order.Volume = 1000 // 10,000 CNY = 5.0%
	in.Quote.MinuteAmount = ptrFloat64(200_000)
	check(t, in, p, "")

	in = base()
	in.Order.Price = 10.00
	in.Order.Volume = 1100 // 11,000 CNY = 5.5% > 5.0%
	in.Quote.MinuteAmount = ptrFloat64(200_000)
	d = check(t, in, p, "R14")
	if !strings.Contains(d.Reason, "1 分钟成交额占比") {
		t.Fatalf("expected 1m amount participation reason, got: %s", d.Reason)
	}

	// 3. Explicit 0 market volume in the last minute -> Fail-Closed reject!
	in = base()
	in.Quote.MinuteVolume = ptrInt64(0)
	check(t, in, p, "R14")

	// 4. Applies to Sell orders too (prevents price-suppression manipulation),
	//    while KillSwitch manual sell remains exempt.
	in = sellInput(10_000, 10_000)
	in.Order.Volume = 6000
	in.Quote.MinuteVolume = ptrInt64(100_000)
	check(t, in, p, "R14")

	in.KillSwitch = true
	in.Order.Source = Manual
	in.Order.Operator = "owner"
	check(t, in, p, "")
}

func TestRateComplianceCountersAndRollover(t *testing.T) {
	var r Rate
	t0 := time.Date(2026, 10, 9, 10, 0, 0, 0, tradecal.Shanghai())
	for i := 0; i < 19; i++ {
		r.RecordOrder(t0.Add(time.Duration(i) * time.Second))
	}
	for i := 0; i < 9; i++ {
		r.RecordCancel(t0.Add(time.Duration(20+i) * time.Second))
	}
	if _, applicable := r.CancelRatio(t0.Add(30 * time.Second)); applicable {
		t.Fatal("cancel ratio must not apply below 20 daily orders")
	}
	r.RecordOrder(t0.Add(31 * time.Second))
	ratio, applicable := r.CancelRatio(t0.Add(31 * time.Second))
	if !applicable || ratio != 9.0/20.0 {
		t.Fatalf("got ratio=%v applicable=%v, want 0.45 true", ratio, applicable)
	}
	_, today, orders, cancels := r.ComplianceCounts(t0.Add(31 * time.Second))
	if today != 29 || orders != 20 || cancels != 9 {
		t.Fatalf("counts mismatch: today=%d orders=%d cancels=%d", today, orders, cancels)
	}
	// Next trading day resets all counters.
	_, today, orders, cancels = r.ComplianceCounts(t0.Add(24 * time.Hour))
	if today != 0 || orders != 0 || cancels != 0 {
		t.Fatalf("day rollover failed: today=%d orders=%d cancels=%d", today, orders, cancels)
	}
}
