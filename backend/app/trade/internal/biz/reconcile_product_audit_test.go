package biz

import (
	"context"
	"errors"
	"server/pkg/tradecal"
	"testing"
	"time"
)

type auditFailedLedger struct{ *MemStore }

func (s auditFailedLedger) Commit(ctx context.Context, b Batch) error {
	if len(b.Events) > 0 {
		return errors.New("simulated event commit failure")
	}
	return s.MemStore.Commit(ctx, b)
}
func TestAuditMatrix(t *testing.T) {
	now := time.Date(2026, 10, 21, 10, 0, 0, 0, tradecal.Shanghai())
	ctx := context.Background()
	for m := 0; m < 16; m++ {
		e, _ := newLiveEngine(t, &fakeFileBroker{}, now)
		e.SetBrokerConnected(false)
		in := ThreeWayReconcileInput{Account: "LIVE", Channel: ChannelEMFile, AsOf: now, PositionsReady: m&1 != 0, CashReady: m&2 != 0, OrdersReady: m&4 != 0, TradesReady: m&8 != 0}
		if in.CashReady {
			in.Cash = BrokerCash{Available: 1000000, Balance: 1000000}
		}
		res, err := e.ReconcileThreeWay(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("mask=%04b matched=%v halt=%v startup=%v", m, res.Matched, res.OpenHalted, e.LiveStartupReconciled())
		if m == 15 && (!res.Matched || !e.LiveStartupReconciled()) {
			t.Error("complete snapshot was not accepted")
		}
		if m != 15 && (res.Matched || e.LiveStartupReconciled()) {
			t.Errorf("incomplete snapshot treated as a match (%04b)", m)
		}
	}
}
func TestAuditCommit(t *testing.T) {
	now := time.Date(2026, 10, 21, 10, 0, 0, 0, tradecal.Shanghai())
	ctx := context.Background()
	e, mem := newLiveEngine(t, &fakeFileBroker{}, now)
	e.SetBrokerConnected(false)
	e.store = auditFailedLedger{mem}
	in := ThreeWayReconcileInput{Account: "LIVE", Channel: ChannelEMFile, AsOf: now, PositionsReady: true, CashReady: true, OrdersReady: true, TradesReady: true, Cash: BrokerCash{Available: 1000000, Balance: 1000000}}
	_, err := e.ReconcileThreeWay(ctx, in)
	t.Logf("err=%v startup=%v", err, e.LiveStartupReconciled())
	if err == nil || e.LiveStartupReconciled() {
		t.Errorf("unexpected state after simulated commit failure")
	}
}
func TestAuditResolution(t *testing.T) {
	now := time.Date(2026, 10, 21, 10, 0, 0, 0, tradecal.Shanghai())
	ctx := context.Background()
	e, _ := newLiveEngine(t, &fakeFileBroker{}, now)
	in := ThreeWayReconcileInput{Account: "LIVE", Channel: ChannelEMFile, AsOf: now, PositionsReady: true, CashReady: true, OrdersReady: true, TradesReady: true, Cash: BrokerCash{Available: 1000000, Balance: 1000000}}
	res, err := e.ReconcileThreeWay(ctx, in)
	if err != nil || !res.Matched {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	in.AsOf = now
	in.Cash = BrokerCash{Available: 900000, Balance: 900000}
	res, err = e.ReconcileThreeWay(ctx, in)
	if err != nil || !res.OpenHalted {
		t.Fatal(err)
	}
	_, err = e.ResolveReconcileHalt(ctx, "LIVE", "audit", "mock")
	if err != nil {
		t.Fatal(err)
	}
	_, _, s, err := e.accountSnapshot(ctx, BookLive)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("after mismatch + manual resolution without recheck: status=%s asof=%v", s.Reconciliation.Status, s.Reconciliation.AsOf)
	if s.Reconciliation.Status == "matched" {
		t.Errorf("stale match after resolution")
	}
}
