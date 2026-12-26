package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-kratos/kratos/v2/log"

	"server/pkg/productmode"
)

func productGate(t *testing.T, mode productmode.Mode, body, contentType string) (*Gate, func(role, method, path string) *httptest.ResponseRecorder, *[]string) {
	t.Helper()
	hits := &[]string{}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*hits = append(*hits, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(up.Close)
	upstreams := map[string]string{}
	for name := range DefaultUpstreams() {
		upstreams[name] = up.URL
	}
	users := []User{{Name: "owner", Role: "owner"}, {Name: "guest", Role: "viewer"}}
	g := &Gate{Settings: Settings{Secret: "secret", Users: users, Upstreams: upstreams, Mode: mode}, Audit: &memAudit{}}
	call := func(role, method, path string) *httptest.ResponseRecorder {
		user := users[0]
		if role == "viewer" {
			user = users[1]
		}
		token, err := Issue("secret", user, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(method, path, strings.NewReader("{}"))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		return w
	}
	return g, call, hits
}

// 受限接口在公开模式下一个请求都不能到上游，Owner 也不例外；自用模式照常。
func TestPublicModeClosesAdviceAndTradingAPIs(t *testing.T) {
	blocked := []string{
		"GET /api/strategy/signals", "GET /api/strategy/candidates", "GET /api/strategy/signals/1", "POST /api/strategy/scan",
		"GET /api/strategy/attributions/600519.SH", "GET /api/strategy/miss-funnel",
		"POST /api/brain/analyze", "POST /api/brain/analyze/stream", "POST /api/brain/ask/stream", "GET /api/brain/prediction-checks",
		"GET /api/brain/review/2026-12-24", "GET /api/market/report-estimates", "GET /api/market/factors",
		"GET /api/market/auction/board", "GET /api/market/microstructure/600519.SH", "GET /api/market/watchlist",
		"GET /api/intel/holding-shock", "GET /api/intel/impact/today", "GET /api/intel/narratives",
		"GET /api/trade/orders", "POST /api/trade/orders", "GET /api/trade/positions", "POST /api/trade/algo/orders", "GET /api/trade/hitl/pending",
		"GET /api/risk/state", "GET /api/notify/messages", "GET /api/backtest/arena/leaderboard",
		"GET /api/backtest/factor-shadow", "GET /api/backtest/factor-shadow/stock?symbol=600519.SH", "GET /api/backtest/strategies",
		"GET /api/market/quote/", "DELETE /api/market/quote", "GET /api/market/some-new-endpoint",
	}
	_, call, hits := productGate(t, productmode.PublicResearch, `{}`, "application/json")
	for _, line := range blocked {
		method, path, _ := strings.Cut(line, " ")
		w := call("owner", method, path)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "PRODUCT_MODE") {
			t.Errorf("%s 应关闭：%d %s", line, w.Code, w.Body)
		}
	}
	if len(*hits) != 0 {
		t.Fatalf("受限请求到了上游：%v", *hits)
	}
	_, call, hits = productGate(t, productmode.SelfUse, `{"stop_loss":1}`, "application/json")
	for _, line := range blocked[:30] {
		method, path, _ := strings.Cut(line, " ")
		if w := call("owner", method, path); w.Code != http.StatusOK || w.Body.String() != `{"stop_loss":1}` {
			t.Errorf("自用模式不应受影响 %s：%d %s", line, w.Code, w.Body)
		}
	}
	if len(*hits) != 30 {
		t.Fatalf("自用模式应全部转发：%d", len(*hits))
	}
}

func TestPublicModeAllowsResearchAndKillSwitch(t *testing.T) {
	_, call, hits := productGate(t, productmode.PublicResearch, `{}`, "application/json")
	for _, line := range []string{
		"GET /api/market/quote?symbols=600519.SH", "POST /api/market/bars-batch", "GET /api/intel/stocks/600519.SH/timeline",
		"POST /api/backtest/tasks", "GET /api/backtest/tasks/7/trades", "GET /api/datahub/sources", "POST /api/risk/killswitch",
	} {
		method, path, _ := strings.Cut(line, " ")
		if w := call("owner", method, path); w.Code != http.StatusOK {
			t.Errorf("%s 应放行：%d %s", line, w.Code, w.Body)
		}
	}
	if w := call("viewer", "GET", "/api/ops/traces"); w.Code != http.StatusForbidden {
		t.Errorf("公开模式下访客不应看到链路载荷：%d", w.Code)
	}
	*hits = nil
	call("viewer", "GET", "/api/market/intraday-alerts?limit=5&watch_only=true&watchOnly=true")
	if len(*hits) != 1 || strings.Contains(strings.ToLower((*hits)[0]), "watch") || !strings.Contains((*hits)[0], "limit=5") {
		t.Errorf("候选池筛选应去掉：%v", *hits)
	}
}

func TestPublicModeScrubsFields(t *testing.T) {
	const body = `{"phase":"warm","position_scale":0.8,"amount":12345678901234567.89,"rows":[{"symbol":"600519.SH","targetPrice":2000,"close":1500,"nested":{"up_prob":0.7,"kronosUpProb":0.7,"factor_shadow":{"bucket":1},"ok":true}}]}`
	_, call, _ := productGate(t, productmode.PublicResearch, body, "application/json")
	w := call("viewer", "GET", "/api/market/sentiment")
	if w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	for _, bad := range []string{"position_scale", "targetPrice", "up_prob", "kronos", "factor_shadow"} {
		if strings.Contains(w.Body.String(), bad) {
			t.Errorf("%s 未剔除：%s", bad, w.Body)
		}
	}
	for _, keep := range []string{`"phase":"warm"`, `"close":1500`, `"ok":true`, "12345678901234567.89"} {
		if !strings.Contains(w.Body.String(), keep) {
			t.Errorf("%s 不应受影响：%s", keep, w.Body)
		}
	}
	// 看不懂的内容不能原样放出去。
	for name, up := range map[string][2]string{"坏 JSON": {`{"a":`, "application/json"}, "非 JSON": {"target 2000", "text/plain"}, "拼接": {`{}{"up_prob":1}`, "application/json"}} {
		_, call, _ := productGate(t, productmode.PublicResearch, up[0], up[1])
		if w := call("viewer", "GET", "/api/market/sentiment"); w.Code != http.StatusBadGateway || strings.Contains(w.Body.String(), "2000") {
			t.Errorf("%s：%d %s", name, w.Code, w.Body)
		}
	}
}

func TestProductEndpoint(t *testing.T) {
	for mode, open := range map[productmode.Mode]bool{"": true, productmode.SelfUse: true, productmode.PublicResearch: false, "typo": false} {
		g := &Gate{Settings: Settings{Mode: mode}}
		w := httptest.NewRecorder()
		g.ServeHTTP(w, httptest.NewRequest("GET", "/api/product", nil))
		var out struct {
			Mode         string
			Notice       string
			Capabilities map[string]bool
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Capabilities) != 5 || (out.Mode == "self_use") != open || (out.Notice == "") != open {
			t.Errorf("%q: %+v", mode, out)
		}
		for name, v := range out.Capabilities {
			if v != open {
				t.Errorf("%q %s=%v", mode, name, v)
			}
		}
	}
}

func TestPublicModePushesOnlyMarket(t *testing.T) {
	h := NewHub(log.DefaultLogger)
	h.mode = productmode.PublicResearch
	for topic := range allowedTopics {
		h.Publish(topic, "state", map[string]any{"phase": "warm", "position_scale": 0.5})
	}
	for topic, frames := range h.buf {
		if topic != "market" && len(frames) > 0 {
			t.Errorf("%s 不应推送", topic)
		}
	}
	if len(h.buf["market"]) != 1 || strings.Contains(string(h.buf["market"][0].Raw), "position_scale") {
		t.Fatalf("行情应保留且剔除仓位建议：%+v", h.buf["market"])
	}
}

// 白名单里的路径必须真实存在，防止改名后悄悄失效或拼写放空。
func TestPublicAPIMatchesRegisteredRoutes(t *testing.T) {
	known := map[string]bool{}
	files, _ := filepath.Glob("../../../../api/*/v1/*_http.pb.go")
	extra, _ := filepath.Glob("../../../*/internal/s*/*.go")
	re := regexp.MustCompile(`"(/(?:v1|risk/v1|notify/v1)/[^"\s]+)"`)
	param := regexp.MustCompile(`\{[^}]+\}`)
	for _, f := range append(files, extra...) {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(raw), -1) {
			known[param.ReplaceAllString(m[1], "{}")] = true
		}
	}
	for _, rule := range publicAPI {
		path := strings.Join(rule.parts, "/")
		item, ok := matchRoute(path)
		if !ok || !known[item.rewritePath(path)] {
			t.Errorf("白名单接口不存在：%s %s", rule.method, path)
		}
	}
}
