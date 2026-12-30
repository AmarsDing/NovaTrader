package biz

import (
	"context"
	"server/pkg/tradecal"
	"testing"
	"time"
)

type auditSwitchBroker struct {
	LiveBroker
	name string
}

func (b auditSwitchBroker) ChannelName() string { return b.name }
func TestAuditSwitch(t *testing.T) {
	now := time.Date(2026, 10, 21, 10, 0, 0, 0, tradecal.Shanghai())
	ctx := context.Background()
	e, _ := newLiveEngine(t, &fakeFileBroker{}, now)
	up := true
	e.AttachLiveBroker(&FallbackLiveBroker{Primary: auditSwitchBroker{name: ChannelQMT}, PrimaryReady: func() bool { return up }, Fallback: auditSwitchBroker{name: ChannelEMFile}})
	in := ThreeWayReconcileInput{Account: "LIVE", Channel: ChannelQMT, AsOf: now, PositionsReady: true, CashReady: true, OrdersReady: true, TradesReady: true, Cash: BrokerCash{Available: 1000000, Balance: 1000000}}
	res, err := e.ReconcileThreeWay(ctx, in)
	if err != nil || !res.Matched {
		t.Fatal(err)
	}
	initial := e.LiveChannelName()
	up = false
	_, _, s, err := e.accountSnapshot(ctx, BookLive)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("from=%s to=%s startup=%v connected=%v reconciliation=%s account=%s", initial, e.LiveChannelName(), e.LiveStartupReconciled(), e.BrokerConnected(), s.Reconciliation.Status, s.AccountID)
	if e.LiveChannelName() != initial && s.Reconciliation.Status == "matched" {
		t.Error("switched channel inherited previous reconciliation")
	}
}
