package service_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"server/app/brain/internal/biz"
	"server/app/brain/internal/server"
	"server/app/brain/internal/service"
	"server/conf"
	"server/pkg/llm"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

type svcStubLLM struct{}

func (svcStubLLM) Chat(_ context.Context, req llm.Request) (llm.Response, error) {
	var content string
	switch req.Task {
	case "fast_analyze":
		content = `{"score":72,"summary":"趋势结构健康，维持观察","risks":["注意短线波动"],"evidence":["F:close"]}`
	case "synthesis":
		content = `{"summary":"综合研判偏多","evidence":["F:close"]}`
	case "debate_bull":
		content = `{"theses":[{"point":"趋势稳健","evidence":["F:close"],"confidence":75}]}`
	case "debate_bear":
		content = `{"premortems":[{"failure_mode":"情绪回落","trigger":"跌破均线","severity":"medium","evidence":["F:close"]}]}`
	case "debate_judge":
		content = `{"invalidation_redline":"跌破均线即证伪","disagreement_score":45,"judge_summary":"多空分歧可控","evidence":["F:close"]}`
	case "ask":
		content = `{"answer":"依据收盘价与成交额，当前走势平稳","evidence":["F:close"]}`
	default:
		ev := "F:close"
		switch req.Task {
		case "news":
			ev = "N:1"
		case "capital":
			ev = "F:amount"
		case "external":
			ev = "F:industry"
		}
		content = `{"score":72,"reasons":[{"text":"数据表现稳健","evidence":["` + ev + `"]}],"risks":["注意回撤"]}`
	}
	resp := llm.Response{Content: content, Model: "stub-" + string(req.Tier), PromptTokens: 60, CompletionTokens: 30}
	if req.Validate != nil {
		if err := req.Validate(content); err != nil {
			return resp, err
		}
	}
	return resp, nil
}

func (svcStubLLM) Stats(context.Context) []llm.TierStats { return nil }

type svcStubMarket struct{ failNews bool }

func (m *svcStubMarket) Stock(context.Context, string) (*biz.StockInfo, error) {
	return &biz.StockInfo{Symbol: "600519.SH", Name: "贵州茅台", Industry: "白酒"}, nil
}
func (m *svcStubMarket) DailyBars(context.Context, string, time.Time, int) ([]biz.Bar, error) {
	d := time.Date(2026, 10, 8, 0, 0, 0, 0, tradecal.Shanghai())
	return []biz.Bar{
		{Time: d.AddDate(0, 0, -1), Open: 100, High: 102, Low: 99, Close: 101, Volume: 1_000_000, Amount: 1e8, AdjFactor: 1},
		{Time: d, Open: 101, High: 104, Low: 100.5, Close: 103, Volume: 1_200_000, Amount: 1.2e8, AdjFactor: 1},
	}, nil
}
func (m *svcStubMarket) StockNews(context.Context, string, time.Time, time.Time, int) ([]biz.Intel, error) {
	if m.failNews {
		return nil, context.DeadlineExceeded
	}
	return []biz.Intel{{ID: "N:1", Title: "业绩稳增", Body: "披露稳健增长", Importance: 4, Time: time.Now()}}, nil
}
func (m *svcStubMarket) MarketNews(context.Context, time.Time, time.Time, int, int) ([]biz.Intel, error) {
	return nil, nil
}
func (m *svcStubMarket) Holdings(context.Context) ([]biz.Holding, error) { return nil, nil }
func (m *svcStubMarket) Factors(context.Context, string, time.Time) (map[string]float64, error) {
	return nil, nil
}
func (m *svcStubMarket) Phase(context.Context, time.Time) (string, error) { return "WARM", nil }

type svcStubDecisions struct {
	next int
	rows map[int]*biz.DecisionRecord
}

func (d *svcStubDecisions) Begin(_ context.Context, kind, sym, tr string) (int, error) {
	d.next++
	if d.rows == nil {
		d.rows = map[int]*biz.DecisionRecord{}
	}
	d.rows[d.next] = &biz.DecisionRecord{Kind: kind, Symbol: sym, TraceID: tr}
	return d.next, nil
}
func (d *svcStubDecisions) Finish(_ context.Context, id int, rec biz.DecisionRecord) error {
	d.rows[id] = &rec
	return nil
}
func (d *svcStubDecisions) Get(_ context.Context, id int) (*biz.DecisionRecord, error) {
	if r, ok := d.rows[id]; ok {
		return r, nil
	}
	return nil, biz.ErrNotFound
}

type sseFrame struct {
	ID    string
	Event string
	Data  map[string]any
}

func parseSSEStream(t *testing.T, body string) []sseFrame {
	t.Helper()
	var frames []sseFrame
	sc := bufio.NewScanner(strings.NewReader(body))
	var cur sseFrame
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if cur.Event != "" {
				frames = append(frames, cur)
				cur = sseFrame{}
			}
		case strings.HasPrefix(line, "id: "):
			cur.ID = strings.TrimPrefix(line, "id: ")
		case strings.HasPrefix(line, "event: "):
			cur.Event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			raw := strings.TrimPrefix(line, "data: ")
			var m map[string]any
			if err := json.Unmarshal([]byte(raw), &m); err != nil {
				t.Fatalf("invalid SSE JSON %q: %v", raw, err)
			}
			cur.Data = m
		}
	}
	return frames
}

func newTestServer(market *svcStubMarket) (*httptest.Server, *biz.MemCheckpointRepo) {
	cp := biz.NewMemCheckpointRepo()
	uc := biz.NewUsecase(biz.NewSettings(nil), svcStubLLM{}, market, &svcStubDecisions{}, nil, nil, nil, cp, nil, nil, log.DefaultLogger)
	svc := service.NewBrainService(uc)
	hs := server.NewHTTPServer(&conf.Brain{}, svc, log.DefaultLogger)
	return httptest.NewServer(hs), cp
}

func TestHTTPAnalyzeAndAskSSEEndpoints(t *testing.T) {
	ts, _ := newTestServer(&svcStubMarket{})
	defer ts.Close()

	// 1. POST /api/brain/analyze/stream (deep tier)
	resp, err := http.Post(ts.URL+"/api/brain/analyze/stream", "application/json",
		bytes.NewBufferString(`{"symbol":"600519.SH","mode":"deep","rule_score":65}`))
	if err != nil {
		t.Fatalf("POST analyze/stream err = %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q, want text/event-stream", ct)
	}
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	frames := parseSSEStream(t, buf.String())
	seen := map[string]bool{}
	var decisionID float64
	for _, f := range frames {
		seen[f.Event] = true
		if f.Event == "done" {
			decisionID, _ = f.Data["decision_id"].(float64)
		}
	}
	for _, want := range []string{"run_started", "step_update", "token_delta", "validation_result", "inline_cards", "done"} {
		if !seen[want] {
			t.Fatalf("SSE stream missing %q, got events=%v", want, seen)
		}
	}
	if decisionID <= 0 {
		t.Fatalf("expected positive decision_id in done frame, got %v", decisionID)
	}

	// 2. POST /api/brain/ask/stream (using decision_id from analyze/stream)
	askBody, _ := json.Marshal(map[string]any{
		"decision_id": int(decisionID),
		"question":    "技术面如何？",
		"mode":        "fast",
	})
	askResp, err := http.Post(ts.URL+"/api/brain/ask/stream", "application/json", bytes.NewReader(askBody))
	if err != nil {
		t.Fatalf("POST ask/stream err = %v", err)
	}
	defer askResp.Body.Close()
	if ct := askResp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("ask Content-Type = %q", ct)
	}
	buf.Reset()
	_, _ = buf.ReadFrom(askResp.Body)
	askFrames := parseSSEStream(t, buf.String())
	askSeen := map[string]bool{}
	for _, f := range askFrames {
		askSeen[f.Event] = true
	}
	if !askSeen["run_started"] || !askSeen["token_delta"] || !askSeen["done"] {
		t.Fatalf("ask SSE frames incomplete: %v", askSeen)
	}

	// 3. Invalid mode returns 400 JSON before opening SSE
	badResp, err := http.Post(ts.URL+"/api/brain/analyze/stream", "application/json",
		bytes.NewBufferString(`{"symbol":"600519.SH","mode":"ultra"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid mode status = %d, want 400", badResp.StatusCode)
	}

	// 4. AskStream with nonexistent decision_id emits exactly ONE failed SSE frame (no duplicate)
	nfAskResp, err := http.Post(ts.URL+"/api/brain/ask/stream", "application/json",
		bytes.NewBufferString(`{"decision_id":99999,"question":"测试不存在的记录"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer nfAskResp.Body.Close()
	buf.Reset()
	_, _ = buf.ReadFrom(nfAskResp.Body)
	nfFrames := parseSSEStream(t, buf.String())
	failedCount := 0
	for _, f := range nfFrames {
		if f.Event == "failed" {
			failedCount++
		}
	}
	if failedCount != 1 {
		t.Fatalf("expected exactly 1 failed SSE frame on ask error, got %d (frames=%+v)", failedCount, nfFrames)
	}
}

func TestHTTPCheckpointRecent(t *testing.T) {
	ts, repo := newTestServer(&svcStubMarket{})
	defer ts.Close()
	for _, status := range []string{biz.StatusRunning, biz.StatusPaused, biz.StatusDone, biz.StatusAborted, biz.StatusFailed} {
		if err := repo.Upsert(context.Background(), &biz.RunCheckpoint{
			ThreadID: status, Status: status, Kind: "ask",
			RequestMeta:     map[string]any{"question": "question text"},
			CompletedStages: []biz.CompletedStage{{Stage: "ask", Output: map[string]any{"answer": "answer text"}}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	get := func(path string, wantStatus int, dst any) {
		t.Helper()
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != wantStatus {
			t.Fatalf("GET %s status = %d, want %d", path, resp.StatusCode, wantStatus)
		}
		if dst != nil {
			if err := json.NewDecoder(resp.Body).Decode(dst); err != nil {
				t.Fatal(err)
			}
		}
	}
	var list struct {
		Items []*biz.RunCheckpoint `json:"items"`
	}
	get("/api/brain/checkpoints?limit=30", http.StatusOK, &list)
	if len(list.Items) != 2 || list.Items[0].Status != biz.StatusPaused || list.Items[1].Status != biz.StatusRunning {
		t.Fatalf("unexpected unfinished list: %+v", list.Items)
	}
	list.Items = nil
	get("/v1/brain/checkpoints?scope=recent&limit=5", http.StatusOK, &list)
	if len(list.Items) != 3 || list.Items[0].Status != biz.StatusDone || list.Items[1].Status != biz.StatusPaused || list.Items[2].Status != biz.StatusRunning {
		t.Fatalf("unexpected recent list: %+v", list.Items)
	}
	for _, item := range list.Items {
		if item.RequestMeta != nil || len(item.CompletedStages) != 1 || item.CompletedStages[0].Output != nil {
			t.Fatalf("expected summary without question or answer: %+v", item)
		}
	}
	get("/api/brain/checkpoints?scope=recent&limit=1", http.StatusOK, &list)
	if len(list.Items) != 1 || list.Items[0].ThreadID != biz.StatusDone {
		t.Fatalf("unexpected limited recent list: %+v", list.Items)
	}
	var snapshot biz.RunCheckpoint
	get("/api/brain/checkpoints/done", http.StatusOK, &snapshot)
	if snapshot.RequestMeta["question"] != "question text" || len(snapshot.CompletedStages) != 1 || snapshot.CompletedStages[0].Output["answer"] != "answer text" {
		t.Fatal("list stripped content from stored checkpoint")
	}
	get("/api/brain/checkpoints?scope=unknown", http.StatusBadRequest, nil)
}

func TestHTTPCheckpointEndpointsLifecycle(t *testing.T) {
	mk := &svcStubMarket{failNews: true}
	ts, cpRepo := newTestServer(mk)
	defer ts.Close()

	// 1. 运行一次缺新闻的 analyze/stream，读完 SSE 流直至结束，生成带 missing_tasks 的 checkpoint
	resp, err := http.Post(ts.URL+"/api/brain/analyze/stream", "application/json",
		bytes.NewBufferString(`{"symbol":"600519.SH","mode":"standard","thread_id":"thr-http-1"}`))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	// 2. 新闻仍失败时 retry-missing 返回 200 但 recovered=0
	resp2, err := http.Post(ts.URL+"/api/brain/checkpoints/thr-http-1/retry-missing", "application/json",
		bytes.NewBufferString(`{"tool":"market.news"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("retry-missing (still failing) status = %d", resp2.StatusCode)
	}

	// 3. 恢复新闻后再 retry-missing -> recovered=1, still_missing=0
	mk.failNews = false
	resp3, err := http.Post(ts.URL+"/api/brain/checkpoints/thr-http-1/retry-missing", "application/json",
		bytes.NewBufferString(`{"tool":"market.news"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp3.Body.Close()
	var retryOut biz.RetryMissingResult
	if err := json.NewDecoder(resp3.Body).Decode(&retryOut); err != nil {
		t.Fatal(err)
	}
	if retryOut.Recovered != 1 || len(retryOut.StillMissing) != 0 {
		t.Fatalf("retry-missing recovered=%d still=%v", retryOut.Recovered, retryOut.StillMissing)
	}

	// 4. 写入一条 running 检查点，完整验证 pause -> GET /checkpoints -> resume (SSE)
	if err := cpRepo.Upsert(context.Background(), &biz.RunCheckpoint{
		ThreadID: "thr-http-paused",
		Kind:     "analyze",
		Symbol:   "600519.SH",
		Mode:     biz.ModeFast,
		Status:   biz.StatusRunning,
		RequestMeta: map[string]any{
			"symbol": "600519.SH",
			"mode":   "fast",
		},
	}); err != nil {
		t.Fatal(err)
	}
	pauseResp, err := http.Post(ts.URL+"/api/brain/checkpoints/thr-http-paused/pause", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer pauseResp.Body.Close()
	if pauseResp.StatusCode != http.StatusOK {
		t.Fatalf("pause status = %d, want 200", pauseResp.StatusCode)
	}

	listResp, err := http.Get(ts.URL + "/api/brain/checkpoints")
	if err != nil {
		t.Fatal(err)
	}
	defer listResp.Body.Close()
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/brain/checkpoints status = %d", listResp.StatusCode)
	}
	var listed struct {
		Items []*biz.RunCheckpoint `json:"items"`
	}
	if err := json.NewDecoder(listResp.Body).Decode(&listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Items) != 1 || listed.Items[0].ThreadID != "thr-http-paused" || listed.Items[0].Status != biz.StatusPaused {
		t.Fatalf("GET /api/brain/checkpoints unexpected items: %+v", listed.Items)
	}

	// 5. Resume with SSE Accept header streams remaining stages to done
	reqRes, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/brain/checkpoints/thr-http-paused/resume", nil)
	reqRes.Header.Set("Accept", "text/event-stream")
	resResp, err := http.DefaultClient.Do(reqRes)
	if err != nil {
		t.Fatal(err)
	}
	defer resResp.Body.Close()
	if resResp.StatusCode != http.StatusOK || !strings.HasPrefix(resResp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("resume SSE status=%d ct=%q", resResp.StatusCode, resResp.Header.Get("Content-Type"))
	}
	var sseBuf bytes.Buffer
	_, _ = sseBuf.ReadFrom(resResp.Body)
	resFrames := parseSSEStream(t, sseBuf.String())
	if len(resFrames) == 0 || resFrames[len(resFrames)-1].Event != "done" {
		t.Fatalf("expected resume SSE to end with done, got %+v", resFrames)
	}

	// 6. POST /api/brain/checkpoints/nonexistent/pause -> 404
	nfResp, err := http.Post(ts.URL+"/api/brain/checkpoints/nonexistent/pause", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer nfResp.Body.Close()
	if nfResp.StatusCode != http.StatusNotFound {
		t.Fatalf("nonexistent pause status = %d, want 404", nfResp.StatusCode)
	}

	// 7. POST /v1/brain/checkpoints/thr-http-1/abort (兼容 gateway 改写前缀)
	abResp, err := http.Post(ts.URL+"/v1/brain/checkpoints/thr-http-1/abort", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer abResp.Body.Close()
	if abResp.StatusCode != http.StatusOK {
		t.Fatalf("abort status = %d, want 200", abResp.StatusCode)
	}

	// 8. Malformed JSON on retry-missing returns HTTP 400 (never silently retries all)
	badJSONResp, err := http.Post(ts.URL+"/api/brain/checkpoints/thr-http-1/retry-missing", "application/json",
		bytes.NewBufferString(`{not-valid-json`))
	if err != nil {
		t.Fatal(err)
	}
	defer badJSONResp.Body.Close()
	if badJSONResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed JSON on retry-missing status = %d, want 400", badJSONResp.StatusCode)
	}
}
