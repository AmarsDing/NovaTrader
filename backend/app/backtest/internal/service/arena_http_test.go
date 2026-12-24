package service

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"server/app/backtest/internal/biz"
	"server/pkg/backtest"
)

type stubHTTPBacktestRepo struct {
	biz.Repo
}

func (s *stubHTTPBacktestRepo) LatestSucceeded(_ context.Context, _ string, _ ...string) (*biz.Task, error) {
	return nil, nil
}
func (s *stubHTTPBacktestRepo) Shadows(_ context.Context, _ biz.ShadowFilter) ([]biz.Shadow, error) {
	sc, r1, r5 := 80.0, 0.02, 0.05
	return []biz.Shadow{
		{ID: 1, DecisionID: 42, Symbol: "600519.SH", Model: "qwen-small", Score: &sc, DecidedAt: time.Now().UTC(), RetT1: &r1, RetT5: &r5, Status: "done"},
	}, nil
}
func (s *stubHTTPBacktestRepo) Equity(_ context.Context, _ string, _, _ time.Time) ([]backtest.EquityPoint, error) {
	return nil, nil
}
func (s *stubHTTPBacktestRepo) ConfigValues(_ context.Context, _ []string) (map[string]string, error) {
	return map[string]string{}, nil
}

func TestArenaAndWhatIfHTTP(t *testing.T) {
	uc := biz.NewUsecase(&stubHTTPBacktestRepo{}, nil, nil, biz.Settings{PaperDays: 20}, nil, nil)
	svc := NewBacktestService(uc)

	mux := http.NewServeMux()
	svc.RegisterExtraHTTP(mux.HandleFunc)

	// GET /v1/backtest/arena/leaderboard
	lbRec := httptest.NewRecorder()
	mux.ServeHTTP(lbRec, httptest.NewRequest(http.MethodGet, "/v1/backtest/arena/leaderboard", nil))
	if lbRec.Code != http.StatusOK {
		t.Fatalf("leaderboard %d %s", lbRec.Code, lbRec.Body.String())
	}

	// GET /v1/backtest/arena/entry/model:qwen-small
	enRec := httptest.NewRecorder()
	mux.ServeHTTP(enRec, httptest.NewRequest(http.MethodGet, "/v1/backtest/arena/entry/model:qwen-small", nil))
	if enRec.Code != http.StatusOK {
		t.Fatalf("entry %d %s", enRec.Code, enRec.Body.String())
	}
	var detail biz.ArenaEntryDetail
	if err := json.Unmarshal(enRec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.Records) != 1 || detail.Records[0].DecisionID == nil || *detail.Records[0].DecisionID != 42 {
		t.Fatalf("unexpected drill-down detail: %+v", detail)
	}

	// POST /v1/backtest/what-if
	wiRec := httptest.NewRecorder()
	wiReq := httptest.NewRequest(http.MethodPost, "/v1/backtest/what-if", bytes.NewBufferString(`{"scenario_name":"rate_shock","positions":[{"symbol":"600519.SH","sector":"消费","quantity":100,"price":1500}],"shocks":{"index_pct":-0.04,"rate_bps":25}}`))
	mux.ServeHTTP(wiRec, wiReq)
	if wiRec.Code != http.StatusOK {
		t.Fatalf("what-if %d %s", wiRec.Code, wiRec.Body.String())
	}
}

func TestV2LifecycleTCAAndMetrics28HTTP(t *testing.T) {
	uc := biz.NewUsecase(&stubHTTPBacktestRepo{}, nil, nil, biz.Settings{PaperDays: 20}, nil, nil)
	svc := NewBacktestService(uc)

	mux := http.NewServeMux()
	svc.RegisterExtraHTTP(mux.HandleFunc)

	// 1. Lifecycle GET & POST (both /v1 and /api; wrapped + flat payloads; 400/404/405)
	for _, path := range []string{"/v1/backtest/lifecycle", "/api/backtest/lifecycle"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s => %d %s", path, rec.Code, rec.Body.String())
		}
		var ov biz.LifecycleOverviewResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil {
			t.Fatalf("decode GET %s: %v", path, err)
		}
		if len(ov.Stages) != len(biz.AllLifecycleStages) {
			t.Fatalf("GET %s stages=%d", path, len(ov.Stages))
		}

		// Unknown strategy query => 404
		nfRec := httptest.NewRecorder()
		mux.ServeHTTP(nfRec, httptest.NewRequest(http.MethodGet, path+"?strategy=nonexistent_strat_xyz", nil))
		if nfRec.Code != http.StatusNotFound {
			t.Fatalf("GET %s unknown strategy => %d want 404", path, nfRec.Code)
		}

		// Wrapped POST payload (S1 -> S2 promote)
		wrappedBody := `{"evidence":{"strategy":"firstboard","current_stage":"S1_OfflineGate","lookahead_pass":true,"pbo":0.18,"dsr":0.97,"rounds":130}}`
		wRec := httptest.NewRecorder()
		mux.ServeHTTP(wRec, httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(wrappedBody)))
		if wRec.Code != http.StatusOK {
			t.Fatalf("POST wrapped %s => %d %s", path, wRec.Code, wRec.Body.String())
		}
		var wDec biz.LifecycleDecision
		if err := json.Unmarshal(wRec.Body.Bytes(), &wDec); err != nil {
			t.Fatal(err)
		}
		if !wDec.Changed || wDec.NextStage != biz.StageS2ShadowArchive {
			t.Fatalf("POST wrapped %s unexpected decision: %+v", path, wDec)
		}

		// Flat POST payload (S5 -> S6 demote on PSI >= 0.25)
		flatBody := `{"strategy":"firstboard","current_stage":"S5_FullProd","psi":0.31,"rolling_60d_ic":0.02,"current_weight":0.30}`
		fRec := httptest.NewRecorder()
		mux.ServeHTTP(fRec, httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(flatBody)))
		if fRec.Code != http.StatusOK {
			t.Fatalf("POST flat %s => %d %s", path, fRec.Code, fRec.Body.String())
		}
		var fDec biz.LifecycleDecision
		if err := json.Unmarshal(fRec.Body.Bytes(), &fDec); err != nil {
			t.Fatal(err)
		}
		if !fDec.Changed || fDec.NextStage != biz.StageS6Degraded || fDec.RetrainTrigger == nil || !fDec.RetrainTrigger.Triggered {
			t.Fatalf("POST flat %s unexpected decision: %+v", path, fDec)
		}

		// Invalid JSON => 400
		badRec := httptest.NewRecorder()
		mux.ServeHTTP(badRec, httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{invalid`)))
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("POST bad json %s => %d want 400", path, badRec.Code)
		}

		// Unknown stage => 400
		badStageRec := httptest.NewRecorder()
		mux.ServeHTTP(badStageRec, httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{"strategy":"x","current_stage":"S99_Bogus"}`)))
		if badStageRec.Code != http.StatusBadRequest {
			t.Fatalf("POST bad stage %s => %d want 400", path, badStageRec.Code)
		}

		// Unsupported method => 405
		mRec := httptest.NewRecorder()
		mux.ServeHTTP(mRec, httptest.NewRequest(http.MethodDelete, path, nil))
		if mRec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("DELETE %s => %d want 405", path, mRec.Code)
		}
	}

	// 2. TCA GET & POST (both /v1 and /api; 400/405)
	tcaPayload := `{
		"strategy":"leader_relay",
		"source":"live",
		"fills":[
			{"symbol":"300101.SZ","side":"buy","source":"live","target_qty":2000,"filled_qty":1400,"decision_price":10.0,"arrival_price":10.02,"avg_exec_price":10.06,"close_price":10.12,"explicit_fees":5.0,"adv_yuan":120000000},
			{"symbol":"300102.SZ","side":"buy","source":"live","target_qty":2000,"filled_qty":1500,"decision_price":10.0,"arrival_price":10.01,"avg_exec_price":10.05,"close_price":10.10,"explicit_fees":5.0,"adv_yuan":150000000},
			{"symbol":"300103.SZ","side":"sell","source":"live","target_qty":2000,"filled_qty":1500,"decision_price":10.0,"arrival_price":9.98,"avg_exec_price":9.94,"close_price":9.88,"explicit_fees":15.0,"adv_yuan":180000000}
		],
		"excursions":[
			{"round_id":1,"symbol":"300101.SZ","entry_price":10.0,"exit_price":10.2,"max_high":10.9,"min_low":9.8,"adv_yuan":120000000}
		]
	}`
	for _, path := range []string{"/v1/backtest/tca", "/api/backtest/tca"} {
		gRec := httptest.NewRecorder()
		mux.ServeHTTP(gRec, httptest.NewRequest(http.MethodGet, path, nil))
		if gRec.Code != http.StatusOK {
			t.Fatalf("GET %s => %d %s", path, gRec.Code, gRec.Body.String())
		}

		pRec := httptest.NewRecorder()
		mux.ServeHTTP(pRec, httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(tcaPayload)))
		if pRec.Code != http.StatusOK {
			t.Fatalf("POST %s => %d %s", path, pRec.Code, pRec.Body.String())
		}
		var rep biz.TCACalibrationReport
		if err := json.Unmarshal(pRec.Body.Bytes(), &rep); err != nil {
			t.Fatal(err)
		}
		if rep.TotalISBps == nil || !rep.MatchRuleByBucket[biz.LiquidityBucketSmall].Calibrated {
			t.Fatalf("POST %s unexpected TCA report: %+v", path, rep)
		}

		badRec := httptest.NewRecorder()
		mux.ServeHTTP(badRec, httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{bad`)))
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("POST bad json %s => %d want 400", path, badRec.Code)
		}

		// Mixed excursion basis => 400
		mixedRec := httptest.NewRecorder()
		mux.ServeHTTP(mixedRec, httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{"excursions":[{"round_id":1,"symbol":"600519.SH","entry_price":100,"exit_price":102,"max_high":106,"min_low":99},{"round_id":2,"symbol":"600000.SH","realized_pnl":500,"mfe_pnl":2000}]}`)))
		if mixedRec.Code != http.StatusBadRequest {
			t.Fatalf("POST mixed basis %s => %d want 400", path, mixedRec.Code)
		}

		mRec := httptest.NewRecorder()
		mux.ServeHTTP(mRec, httptest.NewRequest(http.MethodPut, path, nil))
		if mRec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("PUT %s => %d want 405", path, mRec.Code)
		}
	}

	// 3. Metrics28 GET & POST (both /v1 and /api; 400/405)
	m28Payload := `{
		"strategy":"firstboard",
		"initial_cash":1000000,
		"equity":[
			{"day":"2026-01-02T00:00:00Z","equity":1000000},
			{"day":"2026-01-03T00:00:00Z","equity":1015000},
			{"day":"2026-01-04T00:00:00Z","equity":1008000},
			{"day":"2026-01-05T00:00:00Z","equity":1025000}
		],
		"trades":[
			{"seq":1,"symbol":"600519.SH","side":"buy","price":100,"qty":1000,"amount":100000}
		],
		"lookahead_pass":true,
		"pbo":0.15
	}`
	for _, path := range []string{"/v1/backtest/metrics28", "/api/backtest/metrics28"} {
		gRec := httptest.NewRecorder()
		mux.ServeHTTP(gRec, httptest.NewRequest(http.MethodGet, path, nil))
		if gRec.Code != http.StatusOK {
			t.Fatalf("GET %s => %d %s", path, gRec.Code, gRec.Body.String())
		}
		var gRep biz.Metrics28Report
		if err := json.Unmarshal(gRec.Body.Bytes(), &gRep); err != nil {
			t.Fatal(err)
		}
		if gRep.TotalCount != 28 {
			t.Fatalf("GET %s total_count=%d want 28", path, gRep.TotalCount)
		}

		pRec := httptest.NewRecorder()
		mux.ServeHTTP(pRec, httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(m28Payload)))
		if pRec.Code != http.StatusOK {
			t.Fatalf("POST %s => %d %s", path, pRec.Code, pRec.Body.String())
		}
		var pRep biz.Metrics28Report
		if err := json.Unmarshal(pRec.Body.Bytes(), &pRep); err != nil {
			t.Fatal(err)
		}
		if pRep.TotalCount != 28 || pRep.AvailableCount == 0 {
			t.Fatalf("POST %s unexpected metrics28: total=%d avail=%d", path, pRep.TotalCount, pRep.AvailableCount)
		}

		badRec := httptest.NewRecorder()
		mux.ServeHTTP(badRec, httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{bad`)))
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("POST bad json %s => %d want 400", path, badRec.Code)
		}

		mRec := httptest.NewRecorder()
		mux.ServeHTTP(mRec, httptest.NewRequest(http.MethodPatch, path, nil))
		if mRec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("PATCH %s => %d want 405", path, mRec.Code)
		}
	}
}
