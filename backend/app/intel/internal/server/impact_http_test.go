package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"server/app/intel/internal/biz"
	"server/app/intel/internal/service"
	"server/conf"
	"server/pkg/impact"
	"server/pkg/internalhttp/internalhttptest"

	"github.com/go-kratos/kratos/v2/log"
)

// impactStub 只实现这几个接口用到的方法，其余调用会因空指针暴露出来。
type impactStub struct {
	*stubStore
	biz.ImpactLabStore
	coefs    []biz.CoefRow
	rows     []biz.ForecastRow
	exposure *biz.CompanyExposure
}

func (s *impactStub) LatestCoefs(context.Context, string) ([]biz.CoefRow, error) { return s.coefs, nil }
func (s *impactStub) ListForecasts(context.Context, time.Time, int) ([]biz.ForecastRow, error) {
	return s.rows, nil
}
func (s *impactStub) StockNames(context.Context, []string) (map[string]string, error) {
	return map[string]string{"600000.SH": "浦发银行"}, nil
}
func (s *impactStub) SaveExposure(_ context.Context, e biz.CompanyExposure) error {
	s.exposure = &e
	return nil
}

func TestImpactEndpoints(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	f, err := impact.Freeze(impact.Forecast{ID: "1", EventID: "1", Symbol: "600000.SH", Type: "CORP|CORP_CAPITAL_ACTION|buyback", IssuedAt: now.AddDate(0, 0, -9),
		Horizon: 5, DueAt: now.AddDate(0, 0, -2), PointBP: 50, Lo80: -300, Hi80: 400, ProbPositive: 0.56, Action: impact.ActionNotify})
	if err != nil {
		t.Fatal(err)
	}
	bp := 120.0
	coef := func(grade impact.Grade, h int, kind string) biz.CoefRow {
		return biz.CoefRow{Coef: impact.Coef{Path: []string{"CORP", "CORP_CAPITAL_ACTION", "buyback"}, Post: 0.01, Grade: grade}, Version: "local-20261224", Category: "CORP", Horizon: h, Kind: kind}
	}
	st := &impactStub{stubStore: newStubStore(), rows: []biz.ForecastRow{{Forecast: f, Status: impact.StatusOK, RealizedBP: &bp, SettledAt: &now}},
		coefs: []biz.CoefRow{coef("C", 5, "act"), coef("A", 5, "act"), coef("A", 1, "explain")}}
	uc := biz.NewUsecase(st, nil, &conf.Intel{}, log.DefaultLogger)
	uc.Now = func() time.Time { return now }
	srv := NewHTTPServer(&conf.Intel{}, service.NewIntelService(uc), nil, log.DefaultLogger)
	do := func(method, path, body string, want int) map[string]any {
		t.Helper()
		req := internalhttptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s = %d %s", method, path, rec.Code, rec.Body)
		}
		out := map[string]any{}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}

	rows := do(http.MethodGet, "/api/intel/impact/coefs?horizon=5&kind=act", "", 200)["rows"].([]any)
	if len(rows) != 2 || rows[0].(map[string]any)["grade"] != "A" || !strings.HasSuffix(rows[0].(map[string]any)["label"].(string), "回购") {
		t.Errorf("coefs = %v", rows)
	}
	do(http.MethodGet, "/api/intel/impact/coefs?kind=magic", "", 400)
	do(http.MethodGet, "/api/intel/impact/coefs?horizon=x", "", 400)

	cal := do(http.MethodGet, "/api/intel/impact/calibration", "", 200)
	overall := cal["overall"].(map[string]any)
	if overall["n"] != 1.0 || overall["coverage80"] != 1.0 || overall["hit_rate"] != 1.0 || overall["ready"] != false {
		t.Errorf("overall = %v", overall)
	}
	if recent := cal["recent"].([]any); recent[0].(map[string]any)["name"] != "浦发银行" {
		t.Errorf("recent = %v", recent)
	}

	good := `{"symbol":"002475.sz","exposure_type":"us_revenue","value":0.4,"period":"2025-12-31","source":"2025 年报","available_at":"2026-04-28T18:00:00+08:00"}`
	do(http.MethodPost, "/api/intel/impact/exposures", good, 200)
	if st.exposure == nil || st.exposure.Symbol != "002475.SZ" || st.exposure.Value != 0.4 {
		t.Errorf("exposure = %+v", st.exposure)
	}
	do(http.MethodPost, "/api/intel/impact/exposures", strings.Replace(good, `"value":0.4,`, "", 1), 400) // 缺值不能当 0
	do(http.MethodGet, "/api/intel/impact/chain/abc", "", 400)
}
