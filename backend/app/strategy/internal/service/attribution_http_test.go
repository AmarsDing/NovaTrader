package service

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"server/app/strategy/internal/biz"
)

type stubAttrRepo struct {
	rows []biz.DriverAttribution
}

func (s *stubAttrRepo) SaveAttribution(_ context.Context, attr biz.DriverAttribution) (biz.DriverAttribution, error) {
	attr.ID = len(s.rows) + 1
	s.rows = append([]biz.DriverAttribution{attr}, s.rows...)
	return attr, nil
}
func (s *stubAttrRepo) ListAttributionsBySymbol(_ context.Context, symbol string, limit int) ([]biz.DriverAttribution, error) {
	var out []biz.DriverAttribution
	for _, r := range s.rows {
		if r.Symbol == symbol {
			out = append(out, r)
		}
	}
	return out, nil
}

func TestStrategyAttributionHTTP(t *testing.T) {
	uc := &biz.Usecase{}
	uc.SetAttributions(&stubAttrRepo{})
	svc := NewStrategyService(uc)

	mux := http.NewServeMux()
	svc.RegisterExtraHTTP(mux.HandleFunc)

	// POST attribution
	body := `{"symbol":"300750.SZ","strategy":"leader_relay","regime_stage":"hot","veto_passed":false,"veto_reasons":["death_turnover_negative_ofi"],"role_tag":"turnover_leader","invalidation_cond":"炸板3分钟未回封"}`
	postRec := httptest.NewRecorder()
	mux.ServeHTTP(postRec, httptest.NewRequest(http.MethodPost, "/v1/strategy/attributions", bytes.NewBufferString(body)))
	if postRec.Code != http.StatusOK {
		t.Fatalf("post %d %s", postRec.Code, postRec.Body.String())
	}

	// GET /v1/strategy/attributions/300750.SZ
	getRec := httptest.NewRecorder()
	mux.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/v1/strategy/attributions/300750.SZ", nil))
	if getRec.Code != http.StatusOK {
		t.Fatalf("get %d %s", getRec.Code, getRec.Body.String())
	}
	var resp struct {
		Symbol string                  `json:"symbol"`
		Latest *biz.DriverAttribution  `json:"latest"`
		Items  []biz.DriverAttribution `json:"items"`
	}
	if err := json.Unmarshal(getRec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Symbol != "300750.SZ" || resp.Latest == nil || resp.Latest.VetoPassed || len(resp.Latest.VetoReasons) != 1 || resp.Latest.BaseProb != nil {
		t.Fatalf("unexpected attribution response: %+v", resp)
	}
}

func TestStrategyDiagnoseDropHTTP(t *testing.T) {
	uc := &biz.Usecase{}
	svc := NewStrategyService(uc)

	mux := http.NewServeMux()
	svc.RegisterExtraHTTP(mux.HandleFunc)

	cases := []struct {
		name      string
		path      string
		body      string
		wantClass string
		wantAct   string
	}{
		{
			name:      "v1 MarketMispricing",
			path:      "/v1/strategy/diagnose-drop",
			body:      `{"symbol":"600519.SH","drop_30s_pct":-0.022,"index_drop_30s_pct":-0.008,"leader_sealed":true}`,
			wantClass: "MarketMispricing",
			wantAct:   "hold_no_panic",
		},
		{
			name:      "api LeaderBrokenContagion",
			path:      "/api/strategy/diagnose-drop",
			body:      `{"symbol":"300750.SZ","drop_30s_pct":-0.024,"leader_broken":true,"contagion_entropy":0.72}`,
			wantClass: "LeaderBrokenContagion",
			wantAct:   "reduce_contagion",
		},
		{
			name:      "v1 IdiosyncraticDump",
			path:      "/v1/strategy/diagnose-drop",
			body:      `{"symbol":"000001.SZ","drop_30s_pct":-0.026,"ofi_z":-2.3,"vpin_pct":95.5,"bocpd_prob":0.85}`,
			wantClass: "IdiosyncraticDump",
			wantAct:   "immediate_stop_loss",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, tc.path, bytes.NewBufferString(tc.body)))
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
			}
			var out biz.DropDiagnoseResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			if string(out.Class) != tc.wantClass || out.Action != tc.wantAct {
				t.Fatalf("got class=%q action=%q, want %q/%q (full=%+v)", out.Class, out.Action, tc.wantClass, tc.wantAct, out)
			}
		})
	}

	// Bad request on empty symbol & 405 on GET
	badRec := httptest.NewRecorder()
	mux.ServeHTTP(badRec, httptest.NewRequest(http.MethodPost, "/v1/strategy/diagnose-drop", bytes.NewBufferString(`{"drop_30s_pct":-0.02}`)))
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on missing symbol, got %d", badRec.Code)
	}
	getRec := httptest.NewRecorder()
	mux.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/v1/strategy/diagnose-drop", nil))
	if getRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on GET, got %d", getRec.Code)
	}
}
