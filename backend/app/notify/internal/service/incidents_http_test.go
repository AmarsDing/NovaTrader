package service

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"server/app/notify/internal/biz"
)

type stubIncidentStore struct {
	rows []biz.AlertIncident
}

func (s *stubIncidentStore) CreateIncident(_ context.Context, inc biz.AlertIncident) (biz.AlertIncident, error) {
	inc.ID = len(s.rows) + 1
	s.rows = append(s.rows, inc)
	return inc, nil
}
func (s *stubIncidentStore) UpdateIncident(_ context.Context, inc biz.AlertIncident) (biz.AlertIncident, error) {
	for i := range s.rows {
		if s.rows[i].IncidentID == inc.IncidentID {
			s.rows[i] = inc
			return inc, nil
		}
	}
	return biz.AlertIncident{}, biz.ErrNotFound
}
func (s *stubIncidentStore) GetIncident(_ context.Context, incidentID string) (biz.AlertIncident, error) {
	for _, r := range s.rows {
		if r.IncidentID == incidentID {
			return r, nil
		}
	}
	return biz.AlertIncident{}, biz.ErrNotFound
}
func (s *stubIncidentStore) ListIncidents(_ context.Context, _ biz.IncidentFilter) ([]biz.AlertIncident, error) {
	return s.rows, nil
}
func (s *stubIncidentStore) FindActiveCluster(_ context.Context, rootCauseType, sectorCode string, now time.Time) ([]biz.AlertIncident, error) {
	var out []biz.AlertIncident
	for _, r := range s.rows {
		if r.RootCauseType == rootCauseType && (sectorCode == "" || r.SectorCode == sectorCode) && r.CooldownUntil != nil && r.CooldownUntil.After(now) {
			out = append(out, r)
		}
	}
	return out, nil
}

func TestIncidentsAndFeishuBotHTTP(t *testing.T) {
	p := biz.NewPipeline(biz.Config{}, nil, nil, nil)
	p.SetIncidents(biz.NewIncidentEngine(&stubIncidentStore{}))
	svc := NewNotifyService(p)

	mux := http.NewServeMux()
	svc.RegisterExtraHTTP(mux.HandleFunc)

	// POST /notify/v1/incidents
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/notify/v1/incidents", bytes.NewBufferString(`{"severity":"P1","root_cause_type":"cross_asset","symbols":["USDCNH"]}`))
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("create incident %d %s", rec.Code, rec.Body.String())
	}
	var created biz.IncidentEvalResult
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Incident.IncidentID == "" {
		t.Fatal("missing incident_id")
	}

	// POST /notify/v1/incidents/{id}/feedback
	fbRec := httptest.NewRecorder()
	fbReq := httptest.NewRequest(http.MethodPost, "/notify/v1/incidents/"+created.Incident.IncidentID+"/feedback", bytes.NewBufferString(`{"feedback":"false_positive"}`))
	mux.ServeHTTP(fbRec, fbReq)
	if fbRec.Code != http.StatusOK {
		t.Fatalf("feedback %d %s", fbRec.Code, fbRec.Body.String())
	}

	// POST /notify/v1/feishu/command — /buy must return 403 Forbidden
	buyRec := httptest.NewRecorder()
	buyReq := httptest.NewRequest(http.MethodPost, "/notify/v1/feishu/command", bytes.NewBufferString(`{"text":"/buy 600519.SH 100"}`))
	mux.ServeHTTP(buyRec, buyReq)
	if buyRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for /buy, got %d %s", buyRec.Code, buyRec.Body.String())
	}

	// POST /notify/v1/feishu/command — /status must return 200 OK
	stRec := httptest.NewRecorder()
	stReq := httptest.NewRequest(http.MethodPost, "/notify/v1/feishu/command", bytes.NewBufferString(`{"text":"/status"}`))
	mux.ServeHTTP(stRec, stReq)
	if stRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for /status, got %d %s", stRec.Code, stRec.Body.String())
	}
}
