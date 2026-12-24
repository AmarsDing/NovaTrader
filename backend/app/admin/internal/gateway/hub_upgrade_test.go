package gateway

import (
	"encoding/json"
	"fmt"
	"testing"

	"server/pkg/events"

	"github.com/go-kratos/kratos/v2/log"
)

func TestHubMarketLVQCoalescesWithoutDisconnectingAndProtectsAlerts(t *testing.T) {
	h := NewHub(log.DefaultLogger)
	// Buffer size 8 -> market headroom threshold is 6 (75%), reserving 2 slots for alerts/signals.
	c := testClient(8)
	subscribeReady(h, c, []string{"market", "alert", "signal"})

	// Fill 6 market ticks for different symbols to hit headroom threshold, then spam 50 updates for 600519.SH.
	for i := 0; i < 6; i++ {
		h.Publish("market", "tick", map[string]any{"symbol": "00000" + string(rune('1'+i)), "freq": "1m", "last": float64(10 + i)})
	}
	h.flushMarket()
	if len(c.Send) != 6 {
		t.Fatalf("expected 6 initial market frames in Send, got %d", len(c.Send))
	}

	// Send 50 updates for 600519.SH (1m): should coalesce in LVQ without disconnecting client.
	for i := 1; i <= 50; i++ {
		h.Publish("market", "tick", map[string]any{"symbol": "600519.SH", "freq": "1m", "last": float64(1500 + i)})
		h.flushMarket()
	}

	if h.slowDisconnects != 0 {
		t.Fatalf("slow market quotes must not disconnect client, got slowDisconnects=%d", h.slowDisconnects)
	}
	if h.marketLVQDrops.Load() == 0 {
		t.Fatal("expected stale market quotes to be coalesced/dropped in LVQ")
	}

	// Critical alert and signal must still fit into the reserved headroom without being dropped.
	h.Publish("alert", "alert", map[string]any{"msg": "risk_breach"})
	h.Publish("signal", "signal", map[string]any{"symbol": "600519.SH", "side": "buy"})
	if h.slowDisconnects != 0 {
		t.Fatalf("critical events should fit in reserved headroom, got slowDisconnects=%d", h.slowDisconnects)
	}

	// Drain client buffer and flush LVQ: client must receive both critical frames and the LATEST 600519.SH tick (1550).
	initial := drain(c)
	var sawAlert, sawSignal bool
	for _, m := range initial {
		if m.Topic == "alert" {
			sawAlert = true
		}
		if m.Topic == "signal" {
			sawSignal = true
		}
	}
	if !sawAlert || !sawSignal {
		t.Fatalf("missing critical frames: alert=%v signal=%v", sawAlert, sawSignal)
	}

	h.flushMarket()
	drained := framesOf(drain(c))
	if len(drained) != 1 {
		t.Fatalf("expected 1 coalesced LVQ frame for 600519.SH, got %d", len(drained))
	}
	payload := drained[0].Payload.(map[string]any)
	if payload["symbol"] != "600519.SH" || payload["last"].(float64) != 1550 {
		t.Fatalf("LVQ did not retain latest quote: %+v", payload)
	}
}

func TestHubForwardsMarketFiltersAsUILeaseToWatchlist(t *testing.T) {
	h := NewHub(log.DefaultLogger)
	var capturedSubject string
	var capturedBody []byte
	h.leasePublish = func(subject string, data []byte) error {
		capturedSubject = subject
		capturedBody = append([]byte(nil), data...)
		return nil
	}

	c := testClient(16)
	h.beginSubscription(c, []string{"market"}, map[string]int64{"market": 0}, h.epoch, 1, false, []marketFilter{
		{Symbol: "600519.SH", Freq: "1m"},
		{Symbol: "300750.SZ", Freq: "1m"},
	})

	if capturedSubject != events.SubjectMarketWatchlist {
		t.Fatalf("expected subject %s, got %q", events.SubjectMarketWatchlist, capturedSubject)
	}
	env, err := events.Unmarshal(capturedBody)
	if err != nil {
		t.Fatalf("unmarshal ui_lease envelope: %v", err)
	}
	if env.Source != "ui_lease" || env.Subject != events.SubjectMarketWatchlist {
		t.Fatalf("unexpected envelope source=%q subject=%q", env.Source, env.Subject)
	}
	var lease uiWatchLease
	if err := json.Unmarshal(env.Payload, &lease); err != nil {
		t.Fatalf("unmarshal uiWatchLease: %v", err)
	}
	if lease.TTLSeconds != 90 || lease.Version != 1 {
		t.Fatalf("unexpected lease metadata: %+v", lease)
	}
	if len(lease.Symbols) != 2 || lease.Symbols[0] != "300750.SZ" || lease.Symbols[1] != "600519.SH" {
		t.Fatalf("unexpected lease symbols: %+v", lease.Symbols)
	}
}

func TestHubPiggybacksCompactDepthOnTargetedUILeaseFrames(t *testing.T) {
	h := NewHub(log.DefaultLogger)
	allClient := testClient(16)
	targetedClient := testClient(16)

	subscribeReady(h, allClient, []string{"market"})
	subscribeScoped(h, targetedClient, []string{"market"}, []marketFilter{{Symbol: "600519.SH", Freq: "1m"}})

	// First publish a depth quote for 600519.SH so hub caches its compact 5-level depth.
	h.Publish("market", "depth", map[string]any{
		"symbol":     "600519.SH",
		"bid_prices": []float64{1500.0, 1499.5, 1499.0},
		"bid_vols":   []float64{120, 80, 50},
		"ask_prices": []float64{1500.5, 1501.0},
		"ask_vols":   []float64{60, 40},
		"limit_up":   1650.0,
		"limit_down": 1350.0,
	})
	h.flushMarket()
	drain(allClient)
	drain(targetedClient)

	// Now publish a 1m bar without depth; targeted ui_lease client should receive piggybacked depth.
	h.Publish("market", "bar", map[string]any{
		"symbol": "600519.SH",
		"freq":   "1m",
		"time":   "2026-12-24T09:35:00+08:00",
		"open":   1500.0,
		"high":   1502.0,
		"low":    1499.0,
		"close":  1501.0,
	})
	h.flushMarket()

	targetedFrames := framesOf(drain(targetedClient))
	if len(targetedFrames) != 1 {
		t.Fatalf("expected 1 targeted bar frame, got %d", len(targetedFrames))
	}
	tp := targetedFrames[0].Payload.(map[string]any)
	depth, ok := tp["depth"].(compactDepth)
	if !ok {
		t.Fatalf("expected compactDepth piggybacked on targeted ui_lease frame, got %T (%+v)", tp["depth"], tp)
	}
	if len(depth.Bids) != 3 || len(depth.Asks) != 2 || depth.OBITop5 == nil {
		t.Fatalf("unexpected piggybacked depth: %+v", depth)
	}

	// Unfiltered client should not receive mutated depth on the plain bar.
	allFrames := framesOf(drain(allClient))
	if len(allFrames) != 1 {
		t.Fatalf("expected 1 unfiltered bar frame, got %d", len(allFrames))
	}
	if _, leaked := allFrames[0].Payload.(map[string]any)["depth"]; leaked {
		t.Fatal("unfiltered bar frame should not have depth piggybacked")
	}
}

func TestHubUILeaseNormalizesFiltersInvalidAndCapsAt200(t *testing.T) {
	h := NewHub(log.DefaultLogger)
	var captured []byte
	h.leasePublish = func(_ string, data []byte) error {
		captured = append([]byte(nil), data...)
		return nil
	}

	filters := make([]marketFilter, 0, 230)
	// Inject malformed symbols alongside 220 valid A-share codes (including raw 6-digit format).
	filters = append(filters,
		marketFilter{Symbol: "INVALID_SYM", Freq: "1m"},
		marketFilter{Symbol: "12345", Freq: "1m"},
		marketFilter{Symbol: "600519", Freq: "1m"}, // should normalize to 600519.SH
	)
	for i := 0; i < 220; i++ {
		filters = append(filters, marketFilter{Symbol: fmt.Sprintf("60%04d.SH", i), Freq: "1m"})
	}

	c := testClient(16)
	h.beginSubscription(c, []string{"market"}, map[string]int64{"market": 0}, h.epoch, 1, false, filters)

	if len(captured) == 0 {
		t.Fatal("expected ui_lease to be published")
	}
	env, err := events.Unmarshal(captured)
	if err != nil {
		t.Fatalf("unmarshal ui_lease: %v", err)
	}
	var lease uiWatchLease
	if err := json.Unmarshal(env.Payload, &lease); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if len(lease.Symbols) != maxUILeaseSymbols {
		t.Fatalf("expected ui_lease symbols capped at %d, got %d", maxUILeaseSymbols, len(lease.Symbols))
	}
	for _, s := range lease.Symbols {
		if s == "INVALID_SYM" || s == "12345" || s == "600519" {
			t.Fatalf("malformed or unnormalized symbol leaked into ui_lease: %q", s)
		}
	}
}
