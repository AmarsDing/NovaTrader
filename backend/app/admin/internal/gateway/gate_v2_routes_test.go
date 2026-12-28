package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type capturedUpstreamReq struct {
	Service    string `json:"service"`
	Method     string `json:"method"`
	Path       string `json:"path"`
	RawPath    string `json:"raw_path"`
	RawQuery   string `json:"raw_query"`
	User       string `json:"user"`
	Role       string `json:"role"`
	Body       string `json:"body"`
	EscapedURL string `json:"escaped_url"`
}

// newStrictV2Upstream 创建一个严格白名单上游模拟服务：只有命中允许路径表才返回 200，
// 任何前缀重写错误或路径偏差都会立即返回 404，防止“通配吞错”掩盖真实路由回归。
func newStrictV2Upstream(t *testing.T, service string, allowed map[string]struct{}) (*httptest.Server, func() []capturedUpstreamReq) {
	t.Helper()
	var mu sync.Mutex
	var hits []capturedUpstreamReq
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := allowed[r.URL.Path]; !ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"service": service,
				"error":   "unexpected_upstream_path",
				"path":    r.URL.Path,
			})
			return
		}
		var bodyBuf bytes.Buffer
		if r.Body != nil {
			_, _ = bodyBuf.ReadFrom(r.Body)
		}
		rec := capturedUpstreamReq{
			Service:    service,
			Method:     r.Method,
			Path:       r.URL.Path,
			RawPath:    r.URL.RawPath,
			RawQuery:   r.URL.RawQuery,
			User:       r.Header.Get("X-User"),
			Role:       r.Header.Get("X-User-Role"),
			Body:       bodyBuf.String(),
			EscapedURL: r.URL.EscapedPath(),
		}
		mu.Lock()
		hits = append(hits, rec)
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(rec)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []capturedUpstreamReq {
		mu.Lock()
		defer mu.Unlock()
		out := make([]capturedUpstreamReq, len(hits))
		copy(out, hits)
		return out
	}
}

// TestGateV2RoutesEndToEndProxy 通过真实 ReverseProxy + 7 个独立严格白名单上游，
// 对全部 V2 路由（market / strategy / trade / backtest / intel / brain / notify）执行零 404 端到端契约验证。
func TestGateV2RoutesEndToEndProxy(t *testing.T) {
	type routeCase struct {
		name         string
		method       string
		apiURL       string
		body         string
		wantService  string
		wantPath     string
		wantRawQuery string
		wantAudit    string
	}

	cases := []routeCase{
		// ── market ─────────────────────────────────────────────────────────────
		{
			name:         "market_auction_board",
			method:       http.MethodGet,
			apiURL:       "/api/market/auction/board?date=2026-12-24&limit=50",
			wantService:  "market",
			wantPath:     "/v1/market/auction/board",
			wantRawQuery: "date=2026-12-24&limit=50",
		},
		{
			name:         "market_microstructure_symbol",
			method:       http.MethodGet,
			apiURL:       "/api/market/microstructure/600519.SH?window=5m",
			wantService:  "market",
			wantPath:     "/v1/market/microstructure/600519.SH",
			wantRawQuery: "window=5m",
		},
		{
			name:         "market_sector_roles",
			method:       http.MethodGet,
			apiURL:       "/api/market/sector-roles?limit=20",
			wantService:  "market",
			wantPath:     "/v1/market/sector-roles",
			wantRawQuery: "limit=20",
		},
		{
			name:        "market_regime_latest",
			method:      http.MethodGet,
			apiURL:      "/api/market/regime/latest",
			wantService: "market",
			wantPath:    "/v1/market/regime/latest",
		},
		{
			name:         "market_regime_history",
			method:       http.MethodGet,
			apiURL:       "/api/market/regime/history?days=30",
			wantService:  "market",
			wantPath:     "/v1/market/regime/history",
			wantRawQuery: "days=30",
		},
		{
			name:         "market_lhb_seats",
			method:       http.MethodGet,
			apiURL:       "/api/market/lhb/seats?tag=institution",
			wantService:  "market",
			wantPath:     "/v1/market/lhb/seats",
			wantRawQuery: "tag=institution",
		},

		// ── strategy ───────────────────────────────────────────────────────────
		{
			name:        "strategy_diagnose_drop_post",
			method:      http.MethodPost,
			apiURL:      "/api/strategy/diagnose-drop",
			body:        `{"symbol":"300750.SZ","drop_pct":-0.045}`,
			wantService: "strategy",
			wantPath:    "/v1/strategy/diagnose-drop",
		},
		{
			name:         "strategy_attributions_by_symbol",
			method:       http.MethodGet,
			apiURL:       "/api/strategy/attributions/600519.SH?limit=10",
			wantService:  "strategy",
			wantPath:     "/v1/strategy/attributions/600519.SH",
			wantRawQuery: "limit=10",
		},
		{
			name:        "strategy_attributions_post",
			method:      http.MethodPost,
			apiURL:      "/api/strategy/attributions",
			body:        `{"symbol":"600519.SH","strategy":"leader_relay"}`,
			wantService: "strategy",
			wantPath:    "/v1/strategy/attributions",
		},

		// ── trade ──────────────────────────────────────────────────────────────
		{
			name:         "trade_matrix_get",
			method:       http.MethodGet,
			apiURL:       "/api/trade/matrix?account=SIM",
			wantService:  "trade",
			wantPath:     "/v1/trade/matrix",
			wantRawQuery: "account=SIM",
		},
		{
			name:        "trade_matrix_rebalance_weights",
			method:      http.MethodPost,
			apiURL:      "/api/trade/matrix/rebalance-weights",
			body:        `{"account":"SIM","mode":"risk_parity_calmar"}`,
			wantService: "trade",
			wantPath:    "/v1/trade/matrix/rebalance-weights",
			wantAudit:   "trade.matrix_rebalance",
		},
		{
			name:        "trade_etf_rotation",
			method:      http.MethodGet,
			apiURL:      "/api/trade/etf-rotation",
			wantService: "trade",
			wantPath:    "/v1/trade/etf-rotation",
		},
		{
			name:         "trade_t0_status",
			method:       http.MethodGet,
			apiURL:       "/api/trade/t0/status?account=SIM",
			wantService:  "trade",
			wantPath:     "/v1/trade/t0/status",
			wantRawQuery: "account=SIM",
		},
		{
			name:        "trade_playbooks",
			method:      http.MethodGet,
			apiURL:      "/api/trade/playbooks",
			wantService: "trade",
			wantPath:    "/v1/trade/playbooks",
		},
		{
			name:        "trade_cash_repo_plan",
			method:      http.MethodPost,
			apiURL:      "/api/trade/cash-repo/plan",
			body:        `{"account":"SIM"}`,
			wantService: "trade",
			wantPath:    "/v1/trade/cash-repo/plan",
		},
		{
			name:         "trade_tca_live",
			method:       http.MethodGet,
			apiURL:       "/api/trade/tca/live?account=SIM",
			wantService:  "trade",
			wantPath:     "/v1/trade/tca/live",
			wantRawQuery: "account=SIM",
		},
		{
			name:        "trade_algo_plan_post",
			method:      http.MethodPost,
			apiURL:      "/api/trade/algo/plan",
			body:        `{"account":"SIM","symbol":"600519.SH","side":"buy","algo":"ICEBERG","total_volume":1000,"display_qty":300}`,
			wantService: "trade",
			wantPath:    "/v1/trade/algo/plan",
		},
		{
			name:        "trade_algo_orders_post",
			method:      http.MethodPost,
			apiURL:      "/api/trade/algo/orders",
			body:        `{"parent_id":"algo-twap-1","account":"SIM","symbol":"600519.SH","side":"buy","algo":"TWAP","total_volume":1000}`,
			wantService: "trade",
			wantPath:    "/v1/trade/algo/orders",
			wantAudit:   "trade.algo_order",
		},
		{
			name:         "trade_algo_orders_get",
			method:       http.MethodGet,
			apiURL:       "/api/trade/algo/orders?account=SIM",
			wantService:  "trade",
			wantPath:     "/v1/trade/algo/orders",
			wantRawQuery: "account=SIM",
		},
		{
			name:        "trade_algo_order_cancel_post",
			method:      http.MethodPost,
			apiURL:      "/api/trade/algo/orders/algo-twap-1/cancel",
			body:        `{}`,
			wantService: "trade",
			wantPath:    "/v1/trade/algo/orders/algo-twap-1/cancel",
			wantAudit:   "trade.algo_cancel",
		},
		{
			name:        "trade_hitl_pending_passthrough",
			method:      http.MethodGet,
			apiURL:      "/api/trade/hitl/pending",
			wantService: "trade",
			wantPath:    "/api/trade/hitl/pending",
		},
		{
			name:        "trade_hitl_decide_passthrough",
			method:      http.MethodPost,
			apiURL:      "/api/trade/hitl/tk-42/decide",
			body:        `{"action":"approve","reason_code":"risk_verified"}`,
			wantService: "trade",
			wantPath:    "/api/trade/hitl/tk-42/decide",
			wantAudit:   "trade.hitl",
		},
		{
			name:         "trade_hitl_override_alpha_passthrough",
			method:       http.MethodGet,
			apiURL:       "/api/trade/hitl/override-alpha?limit=50",
			wantService:  "trade",
			wantPath:     "/api/trade/hitl/override-alpha",
			wantRawQuery: "limit=50",
		},
		{
			name:        "trade_hitl_autonomy_get_passthrough",
			method:      http.MethodGet,
			apiURL:      "/api/trade/hitl/autonomy",
			wantService: "trade",
			wantPath:    "/api/trade/hitl/autonomy",
		},
		{
			name:        "trade_hitl_autonomy_post_passthrough",
			method:      http.MethodPost,
			apiURL:      "/api/trade/hitl/autonomy",
			body:        `{"level":"L2","macro_max_pos":0.6}`,
			wantService: "trade",
			wantPath:    "/api/trade/hitl/autonomy",
			wantAudit:   "trade.hitl",
		},

		// ── backtest ───────────────────────────────────────────────────────────
		{
			name:        "backtest_lifecycle_get",
			method:      http.MethodGet,
			apiURL:      "/api/backtest/lifecycle",
			wantService: "backtest",
			wantPath:    "/v1/backtest/lifecycle",
		},
		{
			name:        "backtest_lifecycle_post",
			method:      http.MethodPost,
			apiURL:      "/api/backtest/lifecycle",
			body:        `{"strategy":"firstboard","action":"evaluate"}`,
			wantService: "backtest",
			wantPath:    "/v1/backtest/lifecycle",
		},
		{
			name:         "backtest_tca_get",
			method:       http.MethodGet,
			apiURL:       "/api/backtest/tca?days=20",
			wantService:  "backtest",
			wantPath:     "/v1/backtest/tca",
			wantRawQuery: "days=20",
		},
		{
			name:        "backtest_tca_post",
			method:      http.MethodPost,
			apiURL:      "/api/backtest/tca",
			body:        `{"fills":[]}`,
			wantService: "backtest",
			wantPath:    "/v1/backtest/tca",
		},
		{
			name:         "backtest_metrics28_get",
			method:       http.MethodGet,
			apiURL:       "/api/backtest/metrics28?strategy=firstboard",
			wantService:  "backtest",
			wantPath:     "/v1/backtest/metrics28",
			wantRawQuery: "strategy=firstboard",
		},
		{
			name:        "backtest_metrics28_post",
			method:      http.MethodPost,
			apiURL:      "/api/backtest/metrics28",
			body:        `{"strategy":"firstboard"}`,
			wantService: "backtest",
			wantPath:    "/v1/backtest/metrics28",
		},
		{
			name:         "backtest_arena_leaderboard",
			method:       http.MethodGet,
			apiURL:       "/api/backtest/arena/leaderboard?kind=strategy",
			wantService:  "backtest",
			wantPath:     "/v1/backtest/arena/leaderboard",
			wantRawQuery: "kind=strategy",
		},
		{
			name:        "backtest_arena_entry",
			method:      http.MethodGet,
			apiURL:      "/api/backtest/arena/entry/strategy:firstboard",
			wantService: "backtest",
			wantPath:    "/v1/backtest/arena/entry/strategy:firstboard",
		},
		{
			name:        "backtest_what_if",
			method:      http.MethodPost,
			apiURL:      "/api/backtest/what-if",
			body:        `{"scenario_name":"oil_shock","shocks":{"oil_pct":0.08}}`,
			wantService: "backtest",
			wantPath:    "/v1/backtest/what-if",
		},

		// ── intel ──────────────────────────────────────────────────────────────
		{
			name:         "intel_narratives_passthrough",
			method:       http.MethodGet,
			apiURL:       "/api/intel/narratives?active_only=true",
			wantService:  "intel",
			wantPath:     "/api/intel/narratives",
			wantRawQuery: "active_only=true",
		},
		{
			name:        "intel_event_impact_passthrough",
			method:      http.MethodGet,
			apiURL:      "/api/intel/events/42/impact",
			wantService: "intel",
			wantPath:    "/api/intel/events/42/impact",
		},
		{
			name:        "intel_event_analyze_passthrough",
			method:      http.MethodPost,
			apiURL:      "/api/intel/events/analyze",
			body:        `{"title":"央行降准"}`,
			wantService: "intel",
			wantPath:    "/api/intel/events/analyze",
		},
		{
			name:        "intel_event_calibrate_passthrough",
			method:      http.MethodPost,
			apiURL:      "/api/intel/events/42/calibrate",
			body:        `{"credibility_tier":"T1"}`,
			wantService: "intel",
			wantPath:    "/api/intel/events/42/calibrate",
		},
		{
			name:         "intel_causal_graph_passthrough",
			method:       http.MethodGet,
			apiURL:       "/api/intel/causal-graph?root=geo:hormuz_strait&max_hops=3",
			wantService:  "intel",
			wantPath:     "/api/intel/causal-graph",
			wantRawQuery: "root=geo:hormuz_strait&max_hops=3",
		},
		{
			name:        "intel_causal_graph_seed_passthrough",
			method:      http.MethodPost,
			apiURL:      "/api/intel/causal-graph/seed",
			body:        `{}`,
			wantService: "intel",
			wantPath:    "/api/intel/causal-graph/seed",
		},
		{
			name:        "intel_causal_graph_edge_override_passthrough",
			method:      http.MethodPut,
			apiURL:      "/api/intel/causal-graph/edges/7",
			body:        `{"weight":0.8}`,
			wantService: "intel",
			wantPath:    "/api/intel/causal-graph/edges/7",
		},
		{
			name:         "intel_policy_diff_get_passthrough",
			method:       http.MethodGet,
			apiURL:       "/api/intel/policy-diff?limit=10",
			wantService:  "intel",
			wantPath:     "/api/intel/policy-diff",
			wantRawQuery: "limit=10",
		},
		{
			name:        "intel_policy_diff_post_passthrough",
			method:      http.MethodPost,
			apiURL:      "/api/intel/policy-diff",
			body:        `{"curr_text":"适度宽松","prev_text":"稳健"}`,
			wantService: "intel",
			wantPath:    "/api/intel/policy-diff",
		},
		{
			name:         "intel_holding_shock_passthrough",
			method:       http.MethodGet,
			apiURL:       "/api/intel/holding-shock?book=SIM",
			wantService:  "intel",
			wantPath:     "/api/intel/holding-shock",
			wantRawQuery: "book=SIM",
		},
		{
			name:        "intel_legacy_news_rewritten",
			method:      http.MethodGet,
			apiURL:      "/api/intel/news",
			wantService: "intel",
			wantPath:    "/v1/intel/news",
		},

		// ── brain ──────────────────────────────────────────────────────────────
		{
			name:        "brain_analyze_stream",
			method:      http.MethodPost,
			apiURL:      "/api/brain/analyze/stream",
			body:        `{"symbol":"600519.SH","mode":"deep"}`,
			wantService: "brain",
			wantPath:    "/v1/brain/analyze/stream",
		},
		{
			name:        "brain_ask_stream",
			method:      http.MethodPost,
			apiURL:      "/api/brain/ask/stream",
			body:        `{"symbol":"600519.SH","question":"逻辑是否证伪"}`,
			wantService: "brain",
			wantPath:    "/v1/brain/ask/stream",
		},
		{
			name:         "brain_checkpoints_list",
			method:       http.MethodGet,
			apiURL:       "/api/brain/checkpoints?limit=20",
			wantService:  "brain",
			wantPath:     "/v1/brain/checkpoints",
			wantRawQuery: "limit=20",
		},
		{
			name:        "brain_checkpoint_get",
			method:      http.MethodGet,
			apiURL:      "/api/brain/checkpoints/thr-1",
			wantService: "brain",
			wantPath:    "/v1/brain/checkpoints/thr-1",
		},
		{
			name:        "brain_checkpoint_pause",
			method:      http.MethodPost,
			apiURL:      "/api/brain/checkpoints/thr-1/pause",
			body:        `{}`,
			wantService: "brain",
			wantPath:    "/v1/brain/checkpoints/thr-1/pause",
		},
		{
			name:        "brain_checkpoint_resume",
			method:      http.MethodPost,
			apiURL:      "/api/brain/checkpoints/thr-1/resume",
			body:        `{}`,
			wantService: "brain",
			wantPath:    "/v1/brain/checkpoints/thr-1/resume",
		},
		{
			name:        "brain_checkpoint_abort",
			method:      http.MethodPost,
			apiURL:      "/api/brain/checkpoints/thr-1/abort",
			body:        `{}`,
			wantService: "brain",
			wantPath:    "/v1/brain/checkpoints/thr-1/abort",
		},
		{
			name:        "brain_checkpoint_retry_missing",
			method:      http.MethodPost,
			apiURL:      "/api/brain/checkpoints/thr-1/retry-missing",
			body:        `{"task_id":"t-1"}`,
			wantService: "brain",
			wantPath:    "/v1/brain/checkpoints/thr-1/retry-missing",
		},

		// ── notify ─────────────────────────────────────────────────────────────
		{
			name:         "notify_incidents_list",
			method:       http.MethodGet,
			apiURL:       "/api/notify/incidents?severity=P0",
			wantService:  "notify",
			wantPath:     "/notify/v1/incidents",
			wantRawQuery: "severity=P0",
		},
		{
			name:        "notify_incidents_create",
			method:      http.MethodPost,
			apiURL:      "/api/notify/incidents",
			body:        `{"severity":"P1","root_cause_type":"sector_cluster"}`,
			wantService: "notify",
			wantPath:    "/notify/v1/incidents",
		},
		{
			name:        "notify_incident_detail",
			method:      http.MethodGet,
			apiURL:      "/api/notify/incidents/inc-99",
			wantService: "notify",
			wantPath:    "/notify/v1/incidents/inc-99",
		},
		{
			name:        "notify_incident_feedback",
			method:      http.MethodPost,
			apiURL:      "/api/notify/incidents/inc-99/feedback",
			body:        `{"feedback":"useful"}`,
			wantService: "notify",
			wantPath:    "/notify/v1/incidents/inc-99/feedback",
		},
		{
			name:        "notify_feishu_command",
			method:      http.MethodPost,
			apiURL:      "/api/notify/feishu/command",
			body:        `{"text":"/status"}`,
			wantService: "notify",
			wantPath:    "/notify/v1/feishu/command",
		},
	}

	allowedByService := map[string]map[string]struct{}{}
	for _, tc := range cases {
		if allowedByService[tc.wantService] == nil {
			allowedByService[tc.wantService] = map[string]struct{}{}
		}
		allowedByService[tc.wantService][tc.wantPath] = struct{}{}
	}

	hash, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	audit := &memAudit{}
	gate := testGate(string(hash), audit)
	for svc, allowed := range allowedByService {
		srv, _ := newStrictV2Upstream(t, svc, allowed)
		gate.Settings.Upstreams[svc] = srv.URL
	}

	ownerToken := login(t, gate, "ada", "pw")

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			beforeAudit := len(audit.rows)
			var bodyReader *bytes.Buffer
			if tc.body != "" {
				bodyReader = bytes.NewBufferString(tc.body)
			} else {
				bodyReader = &bytes.Buffer{}
			}
			req := httptest.NewRequest(tc.method, tc.apiURL, bodyReader)
			req.Header.Set("Authorization", "Bearer "+ownerToken)
			if tc.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			// 注入伪造身份头，验证网关强制覆盖为真实登录主体。
			req.Header.Set("X-User", "spoofed-attacker")
			req.Header.Set("X-User-Role", "viewer")

			res := httptest.NewRecorder()
			gate.ServeHTTP(res, req)
			if res.Code != http.StatusOK {
				t.Fatalf("%s %s -> status %d, body=%s", tc.method, tc.apiURL, res.Code, res.Body.String())
			}

			var got capturedUpstreamReq
			if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode upstream echo failed: %v (raw=%s)", err, res.Body.String())
			}
			if got.Service != tc.wantService {
				t.Errorf("service = %q, want %q", got.Service, tc.wantService)
			}
			if got.Method != tc.method {
				t.Errorf("method = %q, want %q", got.Method, tc.method)
			}
			if got.Path != tc.wantPath {
				t.Errorf("path = %q, want %q", got.Path, tc.wantPath)
			}
			if got.RawQuery != tc.wantRawQuery {
				t.Errorf("raw_query = %q, want %q", got.RawQuery, tc.wantRawQuery)
			}
			if got.User != "ada" || got.Role != "owner" {
				t.Errorf("identity headers not rewritten: X-User=%q X-User-Role=%q", got.User, got.Role)
			}
			if tc.body != "" && got.Body != tc.body {
				t.Errorf("body = %q, want %q", got.Body, tc.body)
			}

			if tc.wantAudit != "" {
				added := audit.rows[beforeAudit:]
				if len(added) != 2 {
					t.Fatalf("expected 2 audit rows (attempt+result) for %s, got %+v", tc.wantAudit, added)
				}
				if added[0].Action != tc.wantAudit || added[0].Phase != PhaseAttempt || added[0].Outcome != OutcomePending || added[0].OK {
					t.Errorf("unexpected attempt audit row: %+v", added[0])
				}
				if added[1].Action != tc.wantAudit || added[1].Phase != PhaseResult || added[1].Outcome != OutcomeSuccess || !added[1].OK {
					t.Errorf("unexpected result audit row: %+v", added[1])
				}
			}
		})
	}
}

// TestGateV2RouteAuthRBACAndMethodContract 验证所有 V2 路由的鉴权、角色隔离（Viewer 禁写）与 HEAD 降级 GET。
func TestGateV2RouteAuthRBACAndMethodContract(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	gate := testGate(string(hash), &memAudit{})

	marketSrv, marketHits := newStrictV2Upstream(t, "market", map[string]struct{}{
		"/v1/market/auction/board": {},
	})
	tradeSrv, tradeHits := newStrictV2Upstream(t, "trade", map[string]struct{}{
		"/v1/trade/matrix":                        {},
		"/v1/trade/matrix/rebalance-weights":      {},
		"/v1/trade/tca/live":                      {},
		"/v1/trade/algo/plan":                     {},
		"/v1/trade/algo/orders":                   {},
		"/v1/trade/algo/orders/algo-twap-1/cancel": {},
		"/api/trade/hitl/tk-1/decide":             {},
	})
	strategySrv, strategyHits := newStrictV2Upstream(t, "strategy", map[string]struct{}{
		"/v1/strategy/diagnose-drop": {},
	})
	backtestSrv, backtestHits := newStrictV2Upstream(t, "backtest", map[string]struct{}{
		"/v1/backtest/metrics28": {},
		"/v1/backtest/what-if":   {},
	})
	gate.Settings.Upstreams["market"] = marketSrv.URL
	gate.Settings.Upstreams["trade"] = tradeSrv.URL
	gate.Settings.Upstreams["strategy"] = strategySrv.URL
	gate.Settings.Upstreams["backtest"] = backtestSrv.URL

	viewer := login(t, gate, "bob", "pw")

	// 1. 未登录一律 401。
	for _, path := range []string{
		"/api/market/auction/board",
		"/api/trade/matrix",
		"/api/trade/tca/live",
		"/api/trade/algo/orders",
		"/api/backtest/metrics28",
	} {
		res := httptest.NewRecorder()
		gate.ServeHTTP(res, httptest.NewRequest(http.MethodGet, path, nil))
		if res.Code != http.StatusUnauthorized {
			t.Fatalf("unauth GET %s -> %d, want 401", path, res.Code)
		}
	}

	// 2. Viewer 可读 V2 GET & HEAD（HEAD 自动降级 GET 转发上游，避免 Kratos 404）。
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/market/auction/board"},
		{http.MethodHead, "/api/market/auction/board"},
		{http.MethodGet, "/api/trade/matrix"},
		{http.MethodGet, "/api/trade/tca/live"},
		{http.MethodGet, "/api/trade/algo/orders"},
		{http.MethodGet, "/api/backtest/metrics28"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+viewer)
		res := httptest.NewRecorder()
		gate.ServeHTTP(res, req)
		if res.Code != http.StatusOK {
			t.Fatalf("viewer %s %s -> %d body=%s", tc.method, tc.path, res.Code, res.Body.String())
		}
	}
	mHits := marketHits()
	if len(mHits) != 2 || mHits[1].Method != http.MethodGet {
		t.Fatalf("expected HEAD downgraded to GET upstream, got hits=%+v", mHits)
	}

	// 3. Viewer 禁止写任何 V2 POST 路由，且绝不穿透到上游。
	beforeTrade := len(tradeHits())
	beforeStrategy := len(strategyHits())
	beforeBacktest := len(backtestHits())
	for _, path := range []string{
		"/api/trade/matrix/rebalance-weights",
		"/api/trade/algo/plan",
		"/api/trade/algo/orders",
		"/api/trade/algo/orders/algo-twap-1/cancel",
		"/api/trade/hitl/tk-1/decide",
		"/api/strategy/diagnose-drop",
		"/api/backtest/what-if",
	} {
		res := postJSON(t, gate, path, `{}`, viewer)
		if res.Code != http.StatusForbidden {
			t.Fatalf("viewer POST %s -> %d, want 403", path, res.Code)
		}
	}
	if len(tradeHits()) != beforeTrade || len(strategyHits()) != beforeStrategy || len(backtestHits()) != beforeBacktest {
		t.Fatalf("viewer forbidden writes leaked to upstream")
	}

	// 4. 未知前缀必须返回 404。
	req := httptest.NewRequest(http.MethodGet, "/api/unknown/v2/probe", nil)
	req.Header.Set("Authorization", "Bearer "+viewer)
	res := httptest.NewRecorder()
	gate.ServeHTTP(res, req)
	if res.Code != http.StatusNotFound {
		t.Fatalf("unknown route -> %d, want 404", res.Code)
	}
}

// TestGateV2EncodedPathAndBoundarySafety 验证带转义字符的路径参数与 intel 透传路径边界不串台。
func TestGateV2EncodedPathAndBoundarySafety(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	gate := testGate(string(hash), &memAudit{})

	var seenEscaped string
	backtestSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenEscaped = r.URL.EscapedPath()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer backtestSrv.Close()
	gate.Settings.Upstreams["backtest"] = backtestSrv.URL

	owner := login(t, gate, "ada", "pw")
	req := httptest.NewRequest(http.MethodGet, "/api/backtest/arena/entry/model%3Aqwen%2F7b", nil)
	req.Header.Set("Authorization", "Bearer "+owner)
	res := httptest.NewRecorder()
	gate.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("encoded arena entry status=%d body=%s", res.Code, res.Body.String())
	}
	if seenEscaped != "/v1/backtest/arena/entry/model%3Aqwen%2F7b" {
		t.Fatalf("escaped path corrupted: got %q, want %q", seenEscaped, "/v1/backtest/arena/entry/model%3Aqwen%2F7b")
	}

	// intel 非斜杠结尾透传前缀必须遵循路径边界，不能误吞同前缀但不同段名的路由。
	boundaryCases := []struct {
		apiPath  string
		wantPath string
	}{
		{"/api/intel/narratives", "/api/intel/narratives"},
		{"/api/intel/narratives/12", "/api/intel/narratives/12"},
		{"/api/intel/narratives-legacy", "/v1/intel/narratives-legacy"},
		{"/api/intel/causal-graph", "/api/intel/causal-graph"},
		{"/api/intel/causal-graph/seed", "/api/intel/causal-graph/seed"},
		{"/api/intel/causal-graph-legacy", "/v1/intel/causal-graph-legacy"},
		{"/api/intel/policy-diff", "/api/intel/policy-diff"},
		{"/api/intel/policy-diff-legacy", "/v1/intel/policy-diff-legacy"},
		{"/api/intel/holding-shock", "/api/intel/holding-shock"},
		{"/api/intel/holding-shock-legacy", "/v1/intel/holding-shock-legacy"},
	}
	for _, tc := range boundaryCases {
		rt, ok := matchRoute(tc.apiPath)
		if !ok {
			t.Fatalf("route %s not matched", tc.apiPath)
		}
		if got := rt.rewritePath(tc.apiPath); rt.name != "intel" || got != tc.wantPath {
			t.Errorf("boundary %s -> (%s, %s), want (intel, %s)", tc.apiPath, rt.name, got, tc.wantPath)
		}
	}
}

// TestGateV2BrainCheckpointSSEQueryParamAndAccept 验证 checkpoint resume/retry-missing
// 在 ?stream=true 或 Accept: text/event-stream 下均走无缓冲 SSE 代理并透传客户端取消信号。
func TestGateV2BrainCheckpointSSEQueryParamAndAccept(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name   string
		apiURL string
		accept string
	}{
		{
			name:   "resume_query_stream_true",
			apiURL: "/api/brain/checkpoints/thr-v2/resume?stream=true",
		},
		{
			name:   "retry_missing_accept_event_stream",
			apiURL: "/api/brain/checkpoints/thr-v2/retry-missing",
			accept: "text/event-stream",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started := make(chan struct{})
			canceled := make(chan struct{})
			var seenPath string
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seenPath = r.URL.Path
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				if f, ok := w.(http.Flusher); ok {
					_, _ = fmt.Fprint(w, "event: stage\ndata: {\"ok\":true}\n\n")
					f.Flush()
				}
				close(started)
				<-r.Context().Done()
				close(canceled)
			}))
			defer up.Close()

			gate := testGate(string(hash), &memAudit{})
			gate.Settings.Upstreams["brain"] = up.URL
			owner := login(t, gate, "ada", "pw")

			reqCtx, cancelReq := context.WithCancel(context.Background())
			req := httptest.NewRequest(http.MethodPost, tc.apiURL, strings.NewReader(`{}`)).WithContext(reqCtx)
			req.Header.Set("Authorization", "Bearer "+owner)
			req.Header.Set("Content-Type", "application/json")
			if tc.accept != "" {
				req.Header.Set("Accept", tc.accept)
			}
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
				t.Fatal("client disconnect did not cancel upstream brain SSE request")
			}
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("ServeHTTP did not return after cancel")
			}

			if !strings.HasPrefix(seenPath, "/v1/brain/checkpoints/thr-v2/") {
				t.Errorf("unexpected upstream path %q", seenPath)
			}
			if res.Header().Get("X-Accel-Buffering") != "no" {
				t.Errorf("expected X-Accel-Buffering=no, got %q", res.Header().Get("X-Accel-Buffering"))
			}
		})
	}
}

// TestGateV2AuditFailClosedAndTimeouts 验证敏感写接口审计关闸 503 与重计算路由超时档位。
func TestGateV2AuditFailClosedAndTimeouts(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}

	// 审计关闭时，敏感写接口（matrix/rebalance-weights、algo/orders、algo/orders/*/cancel 与 hitl/*）必须 Fail-Closed 返回 503 且绝不打到上游。
	tradeSrv, tradeHits := newStrictV2Upstream(t, "trade", map[string]struct{}{
		"/v1/trade/matrix/rebalance-weights":       {},
		"/v1/trade/algo/orders":                    {},
		"/v1/trade/algo/orders/algo-twap-1/cancel": {},
		"/api/trade/hitl/tk-9/decide":              {},
	})
	gateNoAudit := testGate(string(hash), nil)
	gateNoAudit.Settings.Upstreams["trade"] = tradeSrv.URL
	owner := login(t, gateNoAudit, "ada", "pw")

	for _, path := range []string{
		"/api/trade/matrix/rebalance-weights",
		"/api/trade/algo/orders",
		"/api/trade/algo/orders/algo-twap-1/cancel",
		"/api/trade/hitl/tk-9/decide",
	} {
		res := postJSON(t, gateNoAudit, path, `{}`, owner)
		if res.Code != http.StatusServiceUnavailable {
			t.Fatalf("audit-off POST %s -> %d, want 503", path, res.Code)
		}
	}
	if len(tradeHits()) != 0 {
		t.Fatalf("audit-off sensitive writes leaked to upstream: %+v", tradeHits())
	}

	// 验证 backtest 全部 V2 路由均保持 3m 长超时，SSE 路由用 sseStreamTimeout。
	for _, path := range []string{
		"/api/backtest/lifecycle",
		"/api/backtest/tca",
		"/api/backtest/metrics28",
		"/api/backtest/arena/leaderboard",
		"/api/backtest/what-if",
	} {
		rt, ok := matchRoute(path)
		if !ok || rt.timeout != 3*time.Minute {
			t.Errorf("%s timeout = %v (ok=%v), want 3m", path, rt.timeout, ok)
		}
	}
	for _, path := range []string{
		"/api/brain/analyze/stream",
		"/api/brain/ask/stream",
	} {
		rt, ok := matchRoute(path)
		if !ok || rt.timeout != sseStreamTimeout {
			t.Errorf("%s timeout = %v (ok=%v), want sseStreamTimeout", path, rt.timeout, ok)
		}
	}
}

// TestGateV2AdversarialPathTraversalAndEncodedBoundary 针对路径穿越、双斜杠、反斜杠、
// 百分号编码前缀伪造与末尾斜杠绕过审计等对抗向量进行严格回归验证。
func TestGateV2AdversarialPathTraversalAndEncodedBoundary(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}

	var upstreamHits int
	var lastIntelPath string
	catchAll := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits++
		lastIntelPath = r.URL.EscapedPath()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer catchAll.Close()

	audit := &memAudit{}
	gate := testGate(string(hash), audit)
	for name := range gate.Settings.Upstreams {
		gate.Settings.Upstreams[name] = catchAll.URL
	}
	owner := login(t, gate, "ada", "pw")
	viewer := login(t, gate, "bob", "pw")

	// 1. 路径穿越 / 点段 / 双斜杠 / 反斜杠 / 编码点段一律 400 且绝不穿透上游（防读 /metrics 或绕过审计）。
	traversalCases := []struct {
		name   string
		method string
		rawURL string
		token  string
	}{
		{"viewer_dotdot_metrics", http.MethodGet, "/api/trade/../../metrics", viewer},
		{"viewer_encoded_dotdot_observability", http.MethodGet, "/api/market/..%2F..%2Finternal/observability", viewer},
		{"owner_dotdot_bypass_algo_audit", http.MethodPost, "/api/trade/foo/../algo/orders", owner},
		{"owner_encoded_dotdot_bypass_algo_audit", http.MethodPost, "/api/trade/foo/%2e%2e/algo/orders", owner},
		{"owner_single_dot_algo", http.MethodPost, "/api/trade/algo/./orders", owner},
		{"owner_double_slash_algo", http.MethodPost, "/api/trade//algo/orders", owner},
		{"owner_double_trailing_slash", http.MethodPost, "/api/trade/algo/orders//", owner},
		{"owner_encoded_backslash", http.MethodGet, "/api/trade/foo%5C..%5Cmetrics", owner},
		{"owner_encoded_dotdot_in_param", http.MethodPost, "/api/trade/algo/orders/a%2F..%2Fb/cancel", owner},
		{"owner_encoded_double_slash_in_param", http.MethodGet, "/api/backtest/arena/entry/a%2F%2Fb", owner},
	}
	for _, tc := range traversalCases {
		t.Run(tc.name, func(t *testing.T) {
			before := upstreamHits
			req := httptest.NewRequest(tc.method, tc.rawURL, strings.NewReader(`{}`))
			req.Header.Set("Authorization", "Bearer "+tc.token)
			res := httptest.NewRecorder()
			gate.ServeHTTP(res, req)
			if res.Code != http.StatusBadRequest {
				t.Fatalf("%s %s -> %d, want 400 (body=%s)", tc.method, tc.rawURL, res.Code, res.Body.String())
			}
			if upstreamHits != before {
				t.Fatalf("%s leaked request to upstream", tc.name)
			}
		})
	}

	// 2. 百分号编码前缀（%2F）绝不能伪造路由段边界。
	t.Run("encoded_prefix_slash_rejected", func(t *testing.T) {
		before := upstreamHits
		req := httptest.NewRequest(http.MethodGet, "/api/trade%2Fmatrix", nil)
		req.Header.Set("Authorization", "Bearer "+viewer)
		res := httptest.NewRecorder()
		gate.ServeHTTP(res, req)
		if res.Code != http.StatusNotFound {
			t.Fatalf("GET /api/trade%%2Fmatrix -> %d, want 404", res.Code)
		}
		if upstreamHits != before {
			t.Fatalf("encoded prefix leaked to upstream")
		}
	})

	t.Run("encoded_intel_boundary_does_not_spoof_passthrough", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/intel/narratives%2Ffoo", nil)
		req.Header.Set("Authorization", "Bearer "+viewer)
		res := httptest.NewRecorder()
		gate.ServeHTTP(res, req)
		if res.Code != http.StatusOK {
			t.Fatalf("GET /api/intel/narratives%%2Ffoo -> %d", res.Code)
		}
		if lastIntelPath != "/v1/intel/narratives%2Ffoo" {
			t.Fatalf("encoded intel boundary spoofed passthrough: got %q, want /v1/intel/narratives%%2Ffoo", lastIntelPath)
		}
	})

	t.Run("encoded_sse_suffix_does_not_spoof_sse", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/brain/analyze%2Fstream", strings.NewReader(`{}`))
		if isSSEStreamRequest(req) {
			t.Fatalf("encoded %%2Fstream must not be classified as SSE stream route")
		}
	})

	// 3. 末尾斜杠绝不能绕过 Fail-Closed 审计（审计关闸必须 503 且零穿透）。
	t.Run("trailing_slash_cannot_bypass_fail_closed_audit", func(t *testing.T) {
		before := upstreamHits
		gateNoAudit := testGate(string(hash), nil)
		gateNoAudit.Settings.Upstreams["trade"] = catchAll.URL
		gateNoAudit.Settings.Upstreams["risk"] = catchAll.URL
		ownerNoAudit := login(t, gateNoAudit, "ada", "pw")

		for _, path := range []string{
			"/api/trade/orders/",
			"/api/trade/algo/orders/",
			"/api/trade/algo/orders/algo-1/cancel/",
			"/api/trade/matrix/rebalance-weights/",
			"/api/trade/admission/live/grant/",
			"/api/trade/admission/live/revoke/",
			"/api/trade/live/cash-baseline/",
			"/api/trade/hitl/tk-1/decide/",
			"/api/trade/plans/",
			"/api/risk/mode/",
			"/api/risk/killswitch/",
			"/api/risk/killswitch/reset/",
			"/api/risk/params/",
		} {
			res := postJSON(t, gateNoAudit, path, `{}`, ownerNoAudit)
			if res.Code != http.StatusServiceUnavailable {
				t.Fatalf("audit-off POST %s -> %d, want 503", path, res.Code)
			}
		}
		if upstreamHits != before {
			t.Fatalf("trailing-slash audit bypass leaked %d hits to upstream", upstreamHits-before)
		}
	})

	// 4. 所有非 GET/HEAD 写方法（PUT/PATCH/DELETE/POST）对 Viewer 在全部 Wave 2A/2C 路由均 403。
	t.Run("viewer_blocked_for_all_mutating_methods", func(t *testing.T) {
		before := upstreamHits
		mutating := []struct {
			method string
			path   string
		}{
			{http.MethodPost, "/api/trade/algo/plan"},
			{http.MethodPost, "/api/trade/algo/orders"},
			{http.MethodPut, "/api/trade/algo/orders"},
			{http.MethodDelete, "/api/trade/algo/orders/algo-1"},
			{http.MethodPost, "/api/trade/algo/orders/algo-1/cancel"},
			{http.MethodPost, "/api/trade/matrix/rebalance-weights"},
			{http.MethodPost, "/api/trade/cash-repo/plan"},
			{http.MethodPost, "/api/trade/hitl/tk-1/decide"},
			{http.MethodPost, "/api/trade/hitl/autonomy"},
			{http.MethodPut, "/api/intel/causal-graph/edges/7"},
			{http.MethodPatch, "/api/intel/causal-graph/edges/7"},
			{http.MethodPut, "/api/intel/events/42/calibrate"},
			{http.MethodPost, "/api/intel/impact/exposures"},
			{http.MethodPost, "/api/brain/analyze/stream"},
			{http.MethodPost, "/api/brain/checkpoints/thr-1/resume?stream=true"},
		}
		for _, tc := range mutating {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`))
			req.Header.Set("Authorization", "Bearer "+viewer)
			res := httptest.NewRecorder()
			gate.ServeHTTP(res, req)
			if res.Code != http.StatusForbidden {
				t.Fatalf("viewer %s %s -> %d, want 403", tc.method, tc.path, res.Code)
			}
		}
		if upstreamHits != before {
			t.Fatalf("viewer mutating methods leaked %d hits to upstream", upstreamHits-before)
		}
	})

	// 5. 备份写盘动作在审计关闭时必须前置 503，绝不先执行 pg_dump。
	t.Run("backup_fail_closed_before_running", func(t *testing.T) {
		runner := &memBackup{result: BackupResult{Path: "backups/x.sql", Size: 1, Database: "db"}}
		gateNoAudit := testGate(string(hash), nil)
		gateNoAudit.Backup = runner
		ownerNoAudit := login(t, gateNoAudit, "ada", "pw")
		res := postJSON(t, gateNoAudit, "/api/ops/backup", `{"confirm":"BACKUP"}`, ownerNoAudit)
		if res.Code != http.StatusServiceUnavailable {
			t.Fatalf("audit-off backup -> %d, want 503", res.Code)
		}
		if runner.calls != 0 {
			t.Fatalf("backup runner executed %d times despite audit disabled", runner.calls)
		}
	})

	// 6. 配置/改密/测试连接采用严格 Owner 白名单（非 owner 角色如 Viewer / guest 一律 403）。
	t.Run("config_endpoints_enforce_owner_allowlist", func(t *testing.T) {
		gateCfg := testGate(string(hash), &memAudit{})
		gateCfg.Params = &memParams{on: true, rows: map[string]string{}}
		for _, badRole := range []string{"Viewer", "guest", ""} {
			gateCfg.Settings.Users = []User{{Name: "u", Role: badRole}}
			tok, err := Issue(gateCfg.Settings.Secret, gateCfg.Settings.Users[0], gateCfg.now())
			if err != nil {
				t.Fatal(err)
			}
			if res := putJSON(t, gateCfg, "/api/config", `{"base_revision":0,"values":{}}`, tok); res.Code != http.StatusForbidden {
				t.Fatalf("role %q PUT /api/config -> %d, want 403", badRole, res.Code)
			}
			if res := postJSON(t, gateCfg, "/api/config/test", `{"key":"app.auth.metrics_token","value":"x"}`, tok); res.Code != http.StatusForbidden {
				t.Fatalf("role %q POST /api/config/test -> %d, want 403", badRole, res.Code)
			}
			if res := postJSON(t, gateCfg, "/api/config/password", `{"base_revision":0,"current_password":"pw","new_password":"newpw-123"}`, tok); res.Code != http.StatusForbidden {
				t.Fatalf("role %q POST /api/config/password -> %d, want 403", badRole, res.Code)
			}
		}
	})

	// 7. 审计映射与 sensitive() 一致性守恒：每条 auditAction 输出都必须受 Fail-Closed 保护。
	t.Run("all_audit_actions_are_sensitive", func(t *testing.T) {
		paths := []string{
			"/api/backtest/research/jobs",
			"/api/trade/plans",
			"/api/trade/plans/p1/authorize",
			"/api/backtest/datasets",
			"/api/risk/mode",
			"/api/risk/killswitch",
			"/api/risk/killswitch/reset",
			"/api/risk/params",
			"/api/trade/orders",
			"/api/trade/algo/orders",
			"/api/trade/algo/orders/algo-1/cancel",
			"/api/trade/orders/o1/cancel",
			"/api/trade/orders/o1/confirm",
			"/api/trade/admission/live/grant",
			"/api/trade/admission/live/revoke",
			"/api/trade/live/cash-baseline",
			"/api/trade/hitl/tk-1/decide",
			"/api/trade/hitl/autonomy",
			"/api/trade/matrix/rebalance-weights",
			"/api/backtest/proposals/1/approve",
			"/api/backtest/proposals/1/reject",
			"/api/backtest/strategies/s1/rollback",
		}
		for _, p := range paths {
			act := auditAction(http.MethodPost, p)
			if act == "" {
				t.Errorf("POST %s returned empty auditAction", p)
			} else if !sensitive(act) {
				t.Errorf("auditAction(%q) = %q is NOT marked sensitive (fail-open risk!)", p, act)
			}
		}
	})
}
