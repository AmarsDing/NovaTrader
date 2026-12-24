package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"server/app/trade/internal/biz"
	"server/app/trade/internal/core"
	"server/app/trade/internal/service"
	"server/pkg/brokerif"

	"github.com/go-kratos/kratos/v2/log"
	khttp "github.com/go-kratos/kratos/v2/transport/http"
)

func TestDeskV2MatrixRoutes_DualMountParityValidationAndIsolation(t *testing.T) {
	mem := biz.NewMemStore()
	engine := biz.NewEngine(mem, allowRisk{}, biz.Settings{InitialCash: 1_000_000}, log.DefaultLogger)

	// Place a SIM position so SIM has active holdings & verified equity/cash, while LIVE remains unseeded (equity=0, cash=0)
	q := biz.Quote{Open: 100, High: 102, Low: 99, Close: 100, Volume: 500000, LimitUp: 110, LimitDown: 90}
	if _, err := engine.Place(context.Background(), biz.PlaceRequest{
		ClientOrderID: "m1", Account: "SIM", Symbol: "600519.SH", Side: "buy",
		Price: 100, Volume: 1000, Quote: &q,
	}); err != nil {
		t.Fatalf("seed SIM position: %v", err)
	}

	// Track LIVE QMT channel as Down to verify LIVE PB6 triggers while SIM stays standby
	now := time.Now()
	simTracker := brokerif.NewTracker(now)
	_ = simTracker.Transition(brokerif.Connected, now)
	qmtTracker := brokerif.NewTracker(now)
	_ = qmtTracker.Transition(brokerif.Down, now)
	liveCh := &core.LiveChannel{QMTTracker: qmtTracker}

	srv := khttp.NewServer()
	mountDesk(srv, service.NewTradeService(engine, simTracker, liveCh))
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	// 1) Dual-mount parity across all 4 GET endpoints (/api/trade/* and /v1/trade/*)
	for _, path := range []string{
		"/matrix?account=SIM&regime=warm",
		"/etf-rotation",
		"/t0/status?account=SIM",
		"/playbooks?account=SIM",
	} {
		apiBody := getJSON(t, ts.URL+"/api/trade"+path)
		v1Body := getJSON(t, ts.URL+"/v1/trade"+path)
		if len(apiBody) == 0 || len(v1Body) == 0 {
			t.Fatalf("empty body on dual-mount %s", path)
		}
		if path == "/etf-rotation" {
			u1, _ := apiBody["universe"].([]any)
			u2, _ := v1Body["universe"].([]any)
			if len(u1) != 9 || len(u2) != 9 {
				t.Fatalf("expected 9 default ETFs on both mounts, got %d vs %d", len(u1), len(u2))
			}
			if apiBody["data_status"] != "awaiting_market_data" {
				t.Fatalf("expected awaiting_market_data before bars, got %v", apiBody["data_status"])
			}
		}
	}

	// 2) Invalid crisis_tier -> HTTP 400 on both /api/trade/matrix and /v1/trade/matrix
	for _, badURL := range []string{
		ts.URL + "/api/trade/matrix?crisis_tier=abc",
		ts.URL + "/v1/trade/matrix?crisis_tier=abc",
		ts.URL + "/api/trade/matrix?crisis_tier=9",
		ts.URL + "/v1/trade/matrix?crisis_tier=-1",
		ts.URL + "/api/trade/matrix?regime=bogus",
	} {
		resp, err := http.Get(badURL)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d", badURL, resp.StatusCode)
		}
	}

	// 3) Invalid JSON body -> HTTP 400 on both /api/trade/matrix/rebalance-weights and /v1/trade/matrix/rebalance-weights
	for _, prefix := range []string{"/api/trade", "/v1/trade"} {
		resp, err := http.Post(ts.URL+prefix+"/matrix/rebalance-weights", "application/json", bytes.NewReader([]byte(`{not-json`)))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 for bad json on %s, got %d", prefix, resp.StatusCode)
		}
	}

	// 4) POST rebalance-weights persists into subsequent GET /api/trade/matrix & /v1/trade/matrix
	rebPayload := []byte(`{
		"strategies": [
			{"strategy_id":"mf_core","layer":"core_multi_factor","active":true,"annualized_vol":0.10,"calmar_60d":2.0,"mean_pairwise_corr":0.10},
			{"strategy_id":"sat_ultra","layer":"satellite_short","active":true,"annualized_vol":0.20,"calmar_60d":1.5,"mean_pairwise_corr":0.15},
			{"strategy_id":"etf_rot","layer":"etf_rotation","active":true,"annualized_vol":0.08,"calmar_60d":1.8,"mean_pairwise_corr":0.05},
			{"strategy_id":"core_rev","layer":"core_multi_factor","active":true,"annualized_vol":0.12,"calmar_60d":1.2,"mean_pairwise_corr":0.12}
		]
	}`)
	for _, prefix := range []string{"/api/trade", "/v1/trade"} {
		resp, err := http.Post(ts.URL+prefix+"/matrix/rebalance-weights", "application/json", bytes.NewReader(rebPayload))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("rebalance %s returned %d: %s", prefix, resp.StatusCode, raw)
		}
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		if capVal, _ := body["max_single_weight"].(float64); capVal != 0.35 {
			t.Fatalf("expected max_single_weight=0.35, got %v", capVal)
		}
	}

	matAfter := getJSON(t, ts.URL+"/v1/trade/matrix?account=SIM")
	activeAlloc, ok := matAfter["active_allocation"].(map[string]any)
	if !ok || activeAlloc == nil {
		t.Fatalf("expected persisted active_allocation in GET matrix, got %#v", matAfter)
	}
	if wList, _ := activeAlloc["weights"].([]any); len(wList) != 4 {
		t.Fatalf("expected 4 persisted strategy weights, got %#v", activeAlloc["weights"])
	}

	// 5) Unseeded LIVE account data discipline ("没取到 != 0"):
	// LIVE has Equity==0 && Cash==0 -> total_equity AND cash_repo_deployable_cny MUST both be omitted/nil!
	matLive := getJSON(t, ts.URL+"/api/trade/matrix?account=LIVE")
	if matLive["data_status"] != "partial_unverified" {
		t.Fatalf("unseeded LIVE must report partial_unverified, got %v", matLive["data_status"])
	}
	budgetLive, _ := matLive["budget"].(map[string]any)
	if budgetLive["data_complete"] != false {
		t.Fatalf("unseeded LIVE budget.data_complete must be false, got %#v", budgetLive)
	}
	if _, exists := budgetLive["total_equity"]; exists {
		t.Fatalf("unseeded LIVE must omit total_equity (没取到 != 0), got %#v", budgetLive["total_equity"])
	}
	if _, exists := budgetLive["cash_repo_deployable_cny"]; exists {
		t.Fatalf("unseeded LIVE must NOT fabricate cash_repo_deployable_cny=0, got %#v", budgetLive["cash_repo_deployable_cny"])
	}

	// 6) SIM/LIVE isolation + zero flapping under alternating & concurrent -race polling
	pbLive := getJSON(t, ts.URL+"/api/trade/playbooks?account=LIVE")
	pbSim := getJSON(t, ts.URL+"/api/trade/playbooks?account=SIM")
	if pbLive["halt_new_opens"] != true || pbLive["triggered_count"] != float64(1) {
		t.Fatalf("LIVE with QMT down must trigger PB6 and halt_new_opens, got %#v", pbLive)
	}
	if pbSim["halt_new_opens"] != false || pbSim["triggered_count"] != float64(0) {
		t.Fatalf("SIM must stay unaffected by LIVE QMT down, got %#v", pbSim)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = getJSON(t, ts.URL+"/api/trade/playbooks?account=LIVE")
			_ = getJSON(t, ts.URL+"/v1/trade/matrix?account=LIVE")
			_ = getJSON(t, ts.URL+"/api/trade/t0/status?account=LIVE")
		}()
		go func() {
			defer wg.Done()
			_ = getJSON(t, ts.URL+"/api/trade/playbooks?account=SIM")
			_ = getJSON(t, ts.URL+"/v1/trade/matrix?account=SIM")
			_ = getJSON(t, ts.URL+"/api/trade/t0/status?account=SIM")
		}()
	}
	wg.Wait()

	// After concurrent alternating SIM/LIVE polls, LIVE PB6 audit_logs must still be exactly 1 (zero flapping!)
	pbLiveAfter := getJSON(t, ts.URL+"/v1/trade/playbooks?account=LIVE")
	logs, _ := pbLiveAfter["audit_logs"].([]any)
	if len(logs) != 1 {
		t.Fatalf("expected exactly 1 audit transition on LIVE (zero flapping), got %d: %#v", len(logs), logs)
	}
}
