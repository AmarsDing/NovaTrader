package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type memWorkspacePrefs struct {
	rows map[string]WorkspacePrefs
}

func (m *memWorkspacePrefs) GetWorkspacePrefs(_ context.Context, userID string) (WorkspacePrefs, bool, error) {
	p, ok := m.rows[userID]
	return p, ok, nil
}

func (m *memWorkspacePrefs) SaveWorkspacePrefs(_ context.Context, prefs WorkspacePrefs) (WorkspacePrefs, error) {
	prefs.UpdatedAt = time.Date(2026, 12, 24, 9, 30, 0, 0, time.UTC).Format(time.RFC3339)
	m.rows[prefs.UserID] = prefs
	return prefs, nil
}

func TestGateBrainSSEStreamPassThrough(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	var upstreamPath string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamPath = r.URL.Path
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		for i := 1; i <= 3; i++ {
			_, _ = fmt.Fprintf(w, "event: stage\ndata: {\"step\":%d}\n\n", i)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer up.Close()

	gate := testGate(string(hash), &memAudit{})
	gate.Settings.Upstreams["brain"] = up.URL
	token := login(t, gate, "ada", "pw")

	// Verify route matches the SSE timeout for SSE stream.
	rt, ok := matchRoute("/api/brain/analyze/stream")
	if !ok || rt.timeout != sseStreamTimeout {
		t.Fatalf("expected sseStreamTimeout SSE timeout, got ok=%v timeout=%v", ok, rt.timeout)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/brain/analyze/stream", strings.NewReader(`{"symbol":"600519.SH"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	gate.ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("sse status %d body=%s", res.Code, res.Body.String())
	}
	if upstreamPath != "/v1/brain/analyze/stream" {
		t.Fatalf("unexpected upstream path %q", upstreamPath)
	}
	if res.Header().Get("X-Accel-Buffering") != "no" {
		t.Fatalf("expected X-Accel-Buffering=no, got %q", res.Header().Get("X-Accel-Buffering"))
	}
	if !strings.Contains(res.Body.String(), `"step":3`) {
		t.Fatalf("sse body truncated: %s", res.Body.String())
	}
}

func TestGateBrainSSEPropagatesClientDisconnect(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	canceled := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			_, _ = w.Write([]byte("event: stage\ndata: {\"step\":1}\n\n"))
			f.Flush()
		}
		close(started)
		<-r.Context().Done()
		close(canceled)
	}))
	defer up.Close()

	gate := testGate(string(hash), &memAudit{})
	gate.Settings.Upstreams["brain"] = up.URL
	token := login(t, gate, "ada", "pw")

	reqCtx, cancelReq := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/api/brain/analyze/stream", strings.NewReader(`{"symbol":"600519.SH"}`)).WithContext(reqCtx)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		defer close(done)
		gate.ServeHTTP(res, req)
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream SSE handler did not start")
	}
	cancelReq()

	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream brain SSE context was NOT canceled on client disconnect")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("gate.ServeHTTP did not return after client disconnect")
	}
}

func TestGateNewUpgradeRoutesMappedCleanly(t *testing.T) {
	cases := []struct {
		apiPath  string
		upstream string
		wantPath string
	}{
		{"/api/market/regime/latest", "market", "/v1/market/regime/latest"},
		{"/api/market/lhb/seats", "market", "/v1/market/lhb/seats"},
		// intel upgrade routes mounted directly on /api/intel/* upstream
		{"/api/intel/narratives", "intel", "/api/intel/narratives"},
		{"/api/intel/events/42/impact", "intel", "/api/intel/events/42/impact"},
		{"/api/intel/events/analyze", "intel", "/api/intel/events/analyze"},
		{"/api/intel/events/42/calibrate", "intel", "/api/intel/events/42/calibrate"},
		{"/api/intel/causal-graph", "intel", "/api/intel/causal-graph"},
		{"/api/intel/causal-graph/seed", "intel", "/api/intel/causal-graph/seed"},
		{"/api/intel/causal-graph/edges/7", "intel", "/api/intel/causal-graph/edges/7"},
		{"/api/intel/policy-diff", "intel", "/api/intel/policy-diff"},
		{"/api/intel/holding-shock", "intel", "/api/intel/holding-shock"},
		{"/api/intel/impact/today", "intel", "/api/intel/impact/today"},
		{"/api/intel/impact/coefs", "intel", "/api/intel/impact/coefs"},
		{"/api/intel/impact/calibration", "intel", "/api/intel/impact/calibration"},
		{"/api/intel/impact/chain/42", "intel", "/api/intel/impact/chain/42"},
		// legacy intel route continues to map to /v1/intel/*
		{"/api/intel/news", "intel", "/v1/intel/news"},
		{"/api/brain/checkpoints/abc", "brain", "/v1/brain/checkpoints/abc"},
		{"/api/brain/ask/stream", "brain", "/v1/brain/ask/stream"},
		// trade HITL routes mounted directly on /api/trade/hitl/* upstream
		{"/api/trade/hitl/pending", "trade", "/api/trade/hitl/pending"},
		{"/api/trade/hitl/t-1/decide", "trade", "/api/trade/hitl/t-1/decide"},
		{"/api/trade/hitl/override-alpha", "trade", "/api/trade/hitl/override-alpha"},
		{"/api/trade/hitl/autonomy", "trade", "/api/trade/hitl/autonomy"},
		// legacy trade route continues to map to /v1/trade/*
		{"/api/trade/orders", "trade", "/v1/trade/orders"},
		{"/api/strategy/attributions/600519.SH", "strategy", "/v1/strategy/attributions/600519.SH"},
		{"/api/backtest/arena/leaderboard", "backtest", "/v1/backtest/arena/leaderboard"},
		{"/api/backtest/arena/entry/strategy:firstboard", "backtest", "/v1/backtest/arena/entry/strategy:firstboard"},
		{"/api/backtest/what-if", "backtest", "/v1/backtest/what-if"},
		{"/api/notify/incidents", "notify", "/notify/v1/incidents"},
		{"/api/notify/incidents/inc-1/feedback", "notify", "/notify/v1/incidents/inc-1/feedback"},
	}
	for _, tc := range cases {
		rt, ok := matchRoute(tc.apiPath)
		if !ok {
			t.Fatalf("route %s not matched", tc.apiPath)
		}
		got := rt.join + strings.TrimPrefix(tc.apiPath, rt.trim)
		if rt.name != tc.upstream || got != tc.wantPath {
			t.Errorf("%s -> (%s, %s), want (%s, %s)", tc.apiPath, rt.name, got, tc.upstream, tc.wantPath)
		}
	}
}

func TestGateWorkspacePrefsRoundTrip(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	gate := testGate(string(hash), &memAudit{})
	gate.WorkspacePrefs = &memWorkspacePrefs{rows: map[string]WorkspacePrefs{}}

	// Unauthenticated -> 401
	unauth := httptest.NewRecorder()
	gate.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, "/api/workspace/prefs", nil))
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", unauth.Code)
	}

	ada := login(t, gate, "ada", "pw")
	bob := login(t, gate, "bob", "pw")

	// Initial GET -> found: false
	req := httptest.NewRequest(http.MethodGet, "/api/workspace/prefs", nil)
	req.Header.Set("Authorization", "Bearer "+ada)
	res := httptest.NewRecorder()
	gate.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("initial get %d %s", res.Code, res.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["found"] != false || body["user_id"] != "ada" {
		t.Fatalf("unexpected initial body: %+v", body)
	}

	// PUT prefs for ada
	putRes := putJSON(t, gate, "/api/workspace/prefs", `{"dock_layouts":{"main":"v2"},"kline_drawings":{"600519.SH":[{"type":"hline","price":1500}]},"plot_configs":{"rsi":{"enabled":true}}}`, ada)
	if putRes.Code != http.StatusOK {
		t.Fatalf("put %d %s", putRes.Code, putRes.Body.String())
	}

	// GET prefs for ada -> found: true
	req = httptest.NewRequest(http.MethodGet, "/api/workspace/prefs", nil)
	req.Header.Set("Authorization", "Bearer "+ada)
	res = httptest.NewRecorder()
	gate.ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"main":"v2"`) {
		t.Fatalf("ada get %d %s", res.Code, res.Body.String())
	}

	// GET prefs for bob -> isolated (found: false)
	req = httptest.NewRequest(http.MethodGet, "/api/workspace/prefs", nil)
	req.Header.Set("Authorization", "Bearer "+bob)
	res = httptest.NewRecorder()
	gate.ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"found":false`) {
		t.Fatalf("bob isolation failed: %d %s", res.Code, res.Body.String())
	}
}

// 深度研判预算是 10 × analyze_timeout（默认 30 秒）。网关先断开，前端就只能反复续跑。
func TestSSETimeoutCoversDeepBudget(t *testing.T) {
	if deep := 10 * 30 * time.Second; sseStreamTimeout <= deep {
		t.Fatalf("sseStreamTimeout %v 不大于深度档预算 %v", sseStreamTimeout, deep)
	}
}
