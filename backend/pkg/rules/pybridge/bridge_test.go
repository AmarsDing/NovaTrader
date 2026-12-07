package pybridge

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"server/pkg/rules"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPyBridgeRoundTripAndFailClosed(t *testing.T) {
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		action := req["action"].(string)
		body := map[string]any{"pass": true, "score": 86.5, "price": 12.34, "hold_days": 3, "reason": "多因子高分"}
		if action == "exit" {
			body = map[string]any{"exit": true, "price": 13.0, "reason": "止盈离场", "exit_kind": "take_profit"}
		}
		raw, _ := json.Marshal(body)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewReader(raw)),
		}, nil
	})
	st, err := New(Config{StrategyName: "py_momo", Endpoint: "http://127.0.0.1:18090", Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	snap := rules.Snapshot{Symbol: "600519.SH", Bars: []rules.Bar{{Close: 12.0}}, Today: &rules.Bar{Close: 12.34}}
	ctx := context.Background()
	if !st.Filter(ctx, snap) {
		t.Fatal("expected filter pass")
	}
	if sc := st.Score(ctx, snap); sc != 86.5 {
		t.Fatalf("expected score 86.5, got %v", sc)
	}
	plan, ok := st.EntryPlan(ctx, snap)
	if !ok || plan.Price != 12.34 || plan.HoldDays != 3 {
		t.Fatalf("unexpected entry plan: %+v ok=%v", plan, ok)
	}
	exitPlan, ok := st.ExitPlan(ctx, snap, rules.Position{Symbol: "600519.SH", Available: 200})
	if !ok || exitPlan.Side != rules.SideSell || exitPlan.Shares != 200 {
		t.Fatalf("unexpected exit plan: %+v ok=%v", exitPlan, ok)
	}

	// Fail-closed: HTTP 500 must reject cleanly
	badSt, _ := New(Config{
		StrategyName: "py_fail",
		Endpoint:     "http://127.0.0.1:18090",
		Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 500, Body: io.NopCloser(bytes.NewReader(nil))}, nil
		}),
	})
	if badSt.Filter(ctx, snap) {
		t.Fatal("500 must fail closed")
	}
	if _, ok := badSt.EntryPlan(ctx, snap); ok {
		t.Fatal("500 entry must fail closed")
	}
}
