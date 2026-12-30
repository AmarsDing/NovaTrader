package biz

import (
	"context"
	"testing"
	"time"
)

type latestEquityStub struct {
	*stubArenaRepo
	book  string
	to    time.Time
	calls int
}

func (s *latestEquityStub) LatestEquity(_ context.Context, book string, to time.Time) (*float64, error) {
	s.calls++
	s.book, s.to = book, to
	value := 175000.0
	return &value, nil
}

func TestWhatIfLatestEquityAndOverride(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	repo := &latestEquityStub{stubArenaRepo: &stubArenaRepo{}}
	uc := NewUsecase(repo, nil, nil, Settings{Book: "paper"}, nil, nil)
	uc.now = func() time.Time { return now }
	res, err := uc.RunWhatIf(context.Background(), WhatIfRequest{})
	if err != nil || res.BaseEquity == nil || *res.BaseEquity != 175000 || !res.Degraded ||
		repo.calls != 1 || repo.book != "paper" || !repo.to.Equal(now) {
		t.Fatalf("unexpected latest snapshot: %+v, err=%v", res, err)
	}
	value := 250000.0
	res, err = uc.RunWhatIf(context.Background(), WhatIfRequest{TotalEquity: &value})
	if err != nil || res.BaseEquity == nil || *res.BaseEquity != value || repo.calls != 1 {
		t.Fatalf("explicit equity should skip lookup: %+v, err=%v", res, err)
	}
}
