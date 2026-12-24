package service

import (
	"context"
	"testing"
	"time"

	v1 "server/api/risk/v1"
	"server/app/risk/internal/biz"
	"server/pkg/accountstate"
	"server/pkg/risk"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

type stubRepo struct {
	mode risk.Mode
}

func (s *stubRepo) LoadAccountSnapshots(context.Context) ([]accountstate.Snapshot, error) {
	return nil, nil
}
func (s *stubRepo) HoldingHistory(context.Context, risk.AccountType, []string) (map[string]biz.HoldingHistory, error) {
	return nil, nil
}
func (s *stubRepo) LoadParams(context.Context) (map[string]string, error) {
	return map[string]string{"risk.live_admitted": "true"}, nil
}
func (s *stubRepo) SaveParam(context.Context, string, string, string, string) error { return nil }
func (s *stubRepo) LastKill(context.Context) (risk.KillState, error)                { return risk.KillState{}, nil }
func (s *stubRepo) LastMode(context.Context) (risk.Mode, bool, error)               { return s.mode, true, nil }
func (s *stubRepo) SaveKill(context.Context, risk.KillState, risk.Mode) error       { return nil }
func (s *stubRepo) SaveMode(_ context.Context, m risk.Mode, _, _ string) error {
	s.mode = m
	return nil
}
func (s *stubRepo) SaveBreaker(context.Context, risk.AccountType, bool, string) error { return nil }
func (s *stubRepo) SaveAlert(context.Context, string) error                           { return nil }
func (s *stubRepo) SaveProtection(context.Context, risk.AccountType, string, string, time.Time) error {
	return nil
}
func (s *stubRepo) Report(context.Context, time.Time, time.Time) (*biz.Report, error) {
	return &biz.Report{}, nil
}
func (s *stubRepo) RejectTrend(context.Context, time.Time, time.Time) (*biz.RejectTrend, error) {
	return &biz.RejectTrend{}, nil
}
func (s *stubRepo) RejectRecords(context.Context, biz.RejectRecordFilter) (*biz.RejectRecords, error) {
	return &biz.RejectRecords{}, nil
}
func (s *stubRepo) RestoreDay(context.Context, time.Time) (biz.DayState, error) {
	return biz.DayState{}, nil
}
func (s *stubRepo) RefData(context.Context, time.Time) (map[string]biz.RefInfo, error) {
	return map[string]biz.RefInfo{}, nil
}
func (s *stubRepo) Blacklist(context.Context, time.Time) (map[string]bool, error) {
	return map[string]bool{}, nil
}

type stubQuotes struct{}

func (stubQuotes) Quotes(context.Context, []string) (map[string]biz.Snapshot, error) {
	return map[string]biz.Snapshot{}, nil
}

type stubAudit struct{}

func (stubAudit) Submit(biz.AuditRecord) bool { return true }

type stubPub struct{}

func (stubPub) Publish(context.Context, string, any) error { return nil }

func newTestService(t *testing.T, mode risk.Mode) (*RiskService, *biz.Engine) {
	t.Helper()
	e := biz.NewEngine(&stubRepo{mode: mode}, stubQuotes{}, stubAudit{}, stubPub{}, log.DefaultLogger)
	if err := e.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	day := now.In(tradecal.Shanghai()).Format("2006-01-02")
	if err := e.OnAccount(context.Background(), biz.AccountPayload{
		Version: 1, Kind: "full", AccountID: "default", SnapshotID: "s1", Generation: 1,
		TradingDay: day, Cash: 900_000, FrozenCash: 0, DayStartKnown: true,
		AccountType: risk.SIM, Equity: 1_000_000, Available: 900_000, DayStartEquity: 1_000_000,
		Holdings:       []risk.Holding{{Symbol: "000001.SZ", Quantity: 10000, Available: 10000, AvgCost: 10, MarketValue: 100_000, Sector: "银行"}},
		OpenOrders:     []risk.OpenOrder{},
		ObservedOrders: []string{},
		AsOf:           now,
		Reconciliation: accountstate.Reconciliation{Status: "matched", AsOf: now},
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.OnAccount(context.Background(), biz.AccountPayload{
		Version: 1, Kind: "full", AccountID: "default", SnapshotID: "l1", Generation: 1,
		TradingDay: day, Cash: 50_000, FrozenCash: 0, DayStartKnown: true,
		AccountType: risk.LIVE, Equity: 100_000, Available: 50_000, DayStartEquity: 100_000,
		Holdings:       []risk.Holding{{Symbol: "600519.SH", Quantity: 50, Available: 50, AvgCost: 1000, MarketValue: 50_000, Sector: "白酒"}},
		OpenOrders:     []risk.OpenOrder{},
		ObservedOrders: []string{},
		AsOf:           now,
		Reconciliation: accountstate.Reconciliation{Status: "matched", AsOf: now},
	}); err != nil {
		t.Fatal(err)
	}
	return NewRiskService(e, nil), e
}

func TestServiceLimitsResolvesIsolatedBook(t *testing.T) {
	svc, _ := newTestService(t, risk.L2)
	rep, err := svc.Limits(context.Background(), &v1.LimitsRequest{AccountType: ""})
	if err != nil {
		t.Fatal(err)
	}
	if rep.GetAccountType() != "LIVE" {
		t.Fatalf("L2 empty account_type must resolve to LIVE, got %q", rep.GetAccountType())
	}
	foundHHI, foundCVaR := false, false
	for _, item := range rep.GetItems() {
		if item.GetKey() == "risk.max_total_pct" && item.GetUsed() != 50_000 {
			t.Fatalf("LIVE total used = %v, want 50000 (not mixed with SIM)", item.GetUsed())
		}
		if item.GetKey() == "risk.max_stock_hhi" {
			foundHHI = true
		}
		if item.GetKey() == "risk.max_portfolio_cvar" {
			foundCVaR = true
		}
	}
	if !foundHHI || !foundCVaR {
		t.Fatalf("expected R18 HHI and R19 CVaR items in LimitsReply")
	}
}

func TestServiceCheckCancel(t *testing.T) {
	svc, _ := newTestService(t, risk.L1)
	// 1s rest rejected by R14.
	rep, err := svc.CheckCancel(context.Background(), risk.SIM, time.Now().Add(-1*time.Second), false)
	if err != nil {
		t.Fatal(err)
	}
	if rep.GetApproved() || rep.GetRule() != "R14" {
		t.Fatalf("1s cancel must be rejected by R14: %+v", rep)
	}
	// Protective stop exempted.
	rep, err = svc.CheckCancel(context.Background(), risk.SIM, time.Now().Add(-200*time.Millisecond), true)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.GetApproved() {
		t.Fatalf("protective stop cancel must pass: %+v", rep)
	}
}
