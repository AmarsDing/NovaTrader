package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"server/app/market/internal/biz"
	"server/pkg/market"

	"github.com/go-kratos/kratos/v2/log"
)

type stubRegimeRepo struct {
	biz.Repo
	regimes []biz.RegimeSnapshot
	seats   []biz.LhbSeatProfile
}

func (s *stubRegimeRepo) LatestRegimeSnapshot(context.Context) (*biz.RegimeSnapshot, error) {
	if len(s.regimes) == 0 {
		return nil, nil
	}
	cp := s.regimes[0]
	return &cp, nil
}

func (s *stubRegimeRepo) RegimeHistory(_ context.Context, from, to time.Time, limit int) ([]biz.RegimeSnapshot, error) {
	var out []biz.RegimeSnapshot
	for _, r := range s.regimes {
		if !from.IsZero() && r.AsOf.Before(from) {
			continue
		}
		if !to.IsZero() && r.AsOf.After(to) {
			continue
		}
		out = append(out, r)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *stubRegimeRepo) ListLhbSeatProfiles(_ context.Context, tag string, limit int) ([]biz.LhbSeatProfile, error) {
	var out []biz.LhbSeatProfile
	for _, p := range s.seats {
		if tag != "" && p.SeatTag != tag {
			continue
		}
		out = append(out, p)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *stubRegimeRepo) SentimentAt(context.Context, time.Time, time.Time) (market.Sentiment, bool, error) {
	return market.Sentiment{}, false, nil
}
func (s *stubRegimeRepo) PremiumRows(context.Context, time.Time) ([]biz.PremiumRow, error) {
	return nil, nil
}
func (s *stubRegimeRepo) SectorHeatAt(context.Context, time.Time, time.Time, int) ([]market.SectorHeat, error) {
	return nil, nil
}
func (s *stubRegimeRepo) BarsMulti(context.Context, []string, string, time.Time, time.Time) (map[string][]biz.BarRow, error) {
	return nil, nil
}
func (s *stubRegimeRepo) OverseasQuotes(context.Context, time.Time) ([]market.Quote, error) {
	return nil, nil
}

func TestRegimeAndLhbHTTPHandlers(t *testing.T) {
	now := time.Date(2026, 12, 24, 14, 30, 0, 0, time.UTC)
	grai := -1.65
	maxPos := 0.50
	win := 0.68

	repo := &stubRegimeRepo{
		regimes: []biz.RegimeSnapshot{
			{
				AsOf:            now,
				Stage:           biz.RegimeStageWarm,
				OverlayState:    biz.OverlayRiskOff,
				GraiZscore:      &grai,
				SuggestedMaxPos: &maxPos,
				HmmProbs:        map[string]float64{"warm": 0.72, "recover": 0.28},
			},
		},
		seats: []biz.LhbSeatProfile{
			{SeatName: "机构专用", SeatTag: biz.SeatProfileInstitution, WinRateT1: &win, SampleCnt: 18, UpdatedAt: now},
			{SeatName: "拉萨营业部", SeatTag: biz.SeatProfileLasa, SampleCnt: 2, UpdatedAt: now},
		},
	}
	uc := biz.NewUsecase(repo, nil, nil, biz.NewConfig(nil), log.DefaultLogger)
	svc := NewMarketService(uc)

	// 1. GET /api/market/regime/latest
	rec := httptest.NewRecorder()
	svc.RegimeLatestHTTP()(rec, httptest.NewRequest(http.MethodGet, "/api/market/regime/latest", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("latest status=%d body=%s", rec.Code, rec.Body.String())
	}
	var latestResp struct {
		Found    bool                `json:"found"`
		Snapshot *biz.RegimeSnapshot `json:"snapshot"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &latestResp); err != nil {
		t.Fatal(err)
	}
	if !latestResp.Found || latestResp.Snapshot == nil || latestResp.Snapshot.OverlayState != biz.OverlayRiskOff {
		t.Fatalf("unexpected latest resp: %+v", latestResp)
	}

	// 2. GET /api/market/regime/history?limit=10
	rec = httptest.NewRecorder()
	svc.RegimeHistoryHTTP()(rec, httptest.NewRequest(http.MethodGet, "/api/market/regime/history?limit=10", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("history status=%d body=%s", rec.Code, rec.Body.String())
	}
	var histResp struct {
		Count int                  `json:"count"`
		Items []biz.RegimeSnapshot `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &histResp); err != nil {
		t.Fatal(err)
	}
	if histResp.Count != 1 || len(histResp.Items) != 1 {
		t.Fatalf("unexpected history resp: %+v", histResp)
	}

	// 3. GET /api/market/lhb/seats?tag=institution
	rec = httptest.NewRecorder()
	svc.LhbSeatsHTTP()(rec, httptest.NewRequest(http.MethodGet, "/api/market/lhb/seats?tag=institution", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("seats status=%d body=%s", rec.Code, rec.Body.String())
	}
	var seatsResp struct {
		Count int                  `json:"count"`
		Items []biz.LhbSeatProfile `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &seatsResp); err != nil {
		t.Fatal(err)
	}
	if seatsResp.Count != 1 || seatsResp.Items[0].SeatName != "机构专用" {
		t.Fatalf("unexpected seats resp: %+v", seatsResp)
	}

	// 4. 非法 tag 返回 400
	rec = httptest.NewRecorder()
	svc.LhbSeatsHTTP()(rec, httptest.NewRequest(http.MethodGet, "/api/market/lhb/seats?tag=bogus", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid tag want 400 got %d", rec.Code)
	}

	// 5. 空库时 latest 返回 found=false, snapshot=null（没取到 != 0）
	emptySvc := NewMarketService(biz.NewUsecase(&stubRegimeRepo{}, nil, nil, biz.NewConfig(nil), log.DefaultLogger))
	rec = httptest.NewRecorder()
	emptySvc.RegimeLatestHTTP()(rec, httptest.NewRequest(http.MethodGet, "/api/market/regime/latest", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("empty latest status=%d", rec.Code)
	}
	var emptyResp struct {
		Found    bool                `json:"found"`
		Snapshot *biz.RegimeSnapshot `json:"snapshot"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &emptyResp); err != nil || emptyResp.Found || emptyResp.Snapshot != nil {
		t.Fatalf("empty latest want found=false snapshot=nil, got %+v err=%v", emptyResp, err)
	}
}
