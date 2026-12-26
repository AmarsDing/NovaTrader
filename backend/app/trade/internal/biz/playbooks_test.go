package biz

import (
	"sync"
	"testing"
	"time"

	"server/pkg/risk"
	"server/pkg/tradecal"
)

func f64p(v float64) *float64 { return &v }
func i64p(v int64) *int64     { return &v }
func ip(v int) *int           { return &v }
func bp(v bool) *bool         { return &v }

func hasAction(actions []PlaybookAction, code string) bool {
	for _, a := range actions {
		if a.Code == code {
			return true
		}
	}
	return false
}

func findPlaybook(t *testing.T, p PlaybookPosture, id PlaybookID) PlaybookState {
	t.Helper()
	for _, pb := range p.Playbooks {
		if pb.ID == id {
			return pb
		}
	}
	t.Fatalf("playbook %s not found", id)
	return PlaybookState{}
}

func TestPlaybooks_AllSixTriggersAndFailClosedActions(t *testing.T) {
	eng := NewPlaybookEngine(DefaultPlaybookConfig())
	now := time.Date(2026, 12, 24, 14, 35, 0, 0, tradecal.Shanghai())

	// 1) Playbook 1: LimitDownFreeze
	p1 := eng.Evaluate(PlaybookEvalInput{
		Account: "LIVE",
		Now:     now,
		Holdings: []PlaybookHoldingState{{
			Symbol:            "000001.SZ",
			Quantity:          1000,
			Available:         1000,
			LastPrice:         f64p(9.00),
			LimitDown:         f64p(9.00),
			Bid1Vol:           i64p(0),
			Ask1AmountCNY:     f64p(80_000_000),
			SealedDownMinutes: ip(5),
		}},
	})
	pb1 := findPlaybook(t, p1, Playbook1_LimitDownFreeze)
	if pb1.Status != PlaybookTriggered || pb1.Severity != SeverityCritical {
		t.Fatalf("PB1 expected triggered/critical, got %+v", pb1)
	}
	for _, code := range []string{"FORBID_CANCEL_REQUEUE", "KEEP_SINGLE_LIMIT_DOWN_QUEUE", "ARM_UNSEAL_ESCAPE_TRIGGER", "BLOCK_NEW_BUY"} {
		if !hasAction(pb1.Actions, code) {
			t.Fatalf("PB1 missing action %s: %+v", code, pb1.Actions)
		}
	}

	// 2) Playbook 2: BrokenBoardTianDiBan (with both Available and T+1 Locked shares!)
	p2 := eng.Evaluate(PlaybookEvalInput{
		Account: "LIVE",
		Now:     now,
		Holdings: []PlaybookHoldingState{{
			Symbol:             "300059.SZ",
			Quantity:           2000,
			Available:          800, // 1200 shares are T+1 locked!
			IntradayHigh:       f64p(24.00),
			LimitUp:            f64p(24.00),
			LimitDown:          f64p(16.00),
			LastPrice:          f64p(20.50), // -14.58% drop from limit-up
			HitLimitUpIntraday: true,
		}},
	})
	pb2 := findPlaybook(t, p2, Playbook2_BrokenBoardTianDiBan)
	if pb2.Status != PlaybookTriggered || pb2.Severity != SeverityCritical {
		t.Fatalf("PB2 expected triggered/critical, got %+v", pb2)
	}
	if !hasAction(pb2.Actions, "IMMEDIATE_SELL_AVAILABLE") || !hasAction(pb2.Actions, "GENERATE_NEXT_DAY_0920_STOP_PLAN") || !hasAction(pb2.Actions, "BLOCK_REENTRY_SAME_DAY") {
		t.Fatalf("PB2 missing expected T+1/available actions: %+v", pb2.Actions)
	}
	// Verify T+1 next-day 09:20 stop plan carries exact 1200 locked shares
	for _, act := range pb2.Actions {
		if act.Code == "GENERATE_NEXT_DAY_0920_STOP_PLAN" {
			if act.SuggestedShares == nil || *act.SuggestedShares != 1200 || act.ScheduleWindow != "NEXT_DAY_09:20" {
				t.Fatalf("unexpected PB2 next-day stop plan: %+v", act)
			}
		}
	}

	// 3) Playbook 3: SevereAnomalyTrim (headroom 2.5% < 4%, at 14:35 -> IMMEDIATE 50% trim)
	p3 := eng.Evaluate(PlaybookEvalInput{
		Account: "LIVE",
		Now:     now,
		Holdings: []PlaybookHoldingState{{
			Symbol:               "600111.SH",
			Quantity:             1000,
			Available:            1000,
			RegNextUpHeadroomPct: f64p(2.5),
		}},
	})
	pb3 := findPlaybook(t, p3, Playbook3_SevereAnomalyTrim)
	if pb3.Status != PlaybookTriggered || pb3.Severity != SeverityHigh {
		t.Fatalf("PB3 expected triggered/high, got %+v", pb3)
	}
	if !hasAction(pb3.Actions, "BLOCK_NEW_BUY") || !hasAction(pb3.Actions, "LATE_SESSION_AUTO_TRIM_50PCT") {
		t.Fatalf("PB3 missing expected actions: %+v", pb3.Actions)
	}
	for _, act := range pb3.Actions {
		if act.Code == "LATE_SESSION_AUTO_TRIM_50PCT" {
			if act.SuggestedShares == nil || *act.SuggestedShares != 500 || act.ScheduleWindow != "IMMEDIATE" {
				t.Fatalf("PB3 trim action mismatch: %+v", act)
			}
		}
	}

	// 4) Playbook 4: CorpActionMinefield (rights issue record day -> FORCE_EXIT_BEFORE_1430; unverified watch -> fail-closed)
	p4 := eng.Evaluate(PlaybookEvalInput{
		Account: "LIVE",
		Now:     time.Date(2026, 12, 24, 10, 0, 0, 0, tradecal.Shanghai()),
		Holdings: []PlaybookHoldingState{{
			Symbol:    "601988.SH",
			Quantity:  3000,
			Available: 3000,
			CorpAction: &risk.CorporateActionInfo{
				Symbol:                    "601988.SH",
				DataVerified:              true,
				HasRightsIssue:            true,
				RightsTradingDaysToRecord: ip(0), // record date is TODAY
			},
		}},
		WatchCorpActions: []risk.CorporateActionInfo{{
			Symbol:       "000002.SZ",
			DataVerified: true,
			CurrentPrice: f64p(1.10), // face value delisting < 1.20
		}},
	})
	pb4 := findPlaybook(t, p4, Playbook4_CorpActionMinefield)
	if pb4.Status != PlaybookTriggered || pb4.Severity != SeverityCritical {
		t.Fatalf("PB4 expected triggered/critical, got %+v", pb4)
	}
	if !hasAction(pb4.Actions, "FORCE_EXIT_BEFORE_1430") || !hasAction(pb4.Actions, "BLACKLIST_BUY_SYMBOL") {
		t.Fatalf("PB4 missing expected actions: %+v", pb4.Actions)
	}

	// 5) Playbook 5: MicrocapLiquidityCrash (R17 Lv3 -> 3 triggers: LimitDown>=50, MicroExcess<=-6%, FuturesDiscount>15%)
	p5 := eng.Evaluate(PlaybookEvalInput{
		Account: "LIVE",
		Now:     now,
		Crisis: &risk.CrisisMetrics{
			LimitDownCount:            ip(85),
			MicroVsCSI300Excess3D:     f64p(-0.085),
			FuturesAnnualizedDiscount: f64p(0.19),
			PortfolioDTL:              f64p(3.5),
		},
	})
	pb5 := findPlaybook(t, p5, Playbook5_MicrocapLiquidityCrash)
	if pb5.Status != PlaybookTriggered || pb5.Severity != SeverityEmergency {
		t.Fatalf("PB5 expected triggered/emergency at R17 Lv3, got %+v", pb5)
	}
	if !p5.HaltNewOpens || !p5.HaltSatelliteBuys || p5.EffectivePosCap != 0.20 {
		t.Fatalf("PB5 Lv3 posture wrong: halt=%v sat=%v cap=%.2f", p5.HaltNewOpens, p5.HaltSatelliteBuys, p5.EffectivePosCap)
	}
	if !hasAction(pb5.Actions, "ROTATE_TO_BOND_GOLD_CASH_REPO") || !hasAction(pb5.Actions, "ENFORCE_RIGHT_SIDE_RECOVERY") {
		t.Fatalf("PB5 missing Lv3 defense/recovery actions: %+v", pb5.Actions)
	}

	// 6) Playbook 6: BrokerDisconnectGhostOrder (disconnected + ghost order + transport_unknown + 3 price cage rejects)
	p6 := eng.Evaluate(PlaybookEvalInput{
		Account: "LIVE",
		Now:     now,
		Broker: &PlaybookBrokerHealth{
			Channel:                "qmt",
			Connected:              bp(false),
			GhostOrderCount:        1,
			TransportUnknownOrders: 2,
			CashDeltaCNY:           f64p(12.50),
			PriceCageRejectCount:   3,
		},
	})
	pb6 := findPlaybook(t, p6, Playbook6_BrokerDisconnectGhostOrder)
	if pb6.Status != PlaybookTriggered || pb6.Severity != SeverityEmergency {
		t.Fatalf("PB6 expected triggered/emergency, got %+v", pb6)
	}
	if !p6.HaltNewOpens {
		t.Fatalf("PB6 must set HaltNewOpens=true")
	}
	for _, code := range []string{"HALT_NEW_OPEN_ORDERS", "FORBID_BLIND_RESUBMIT_UNKNOWN_ORDERS", "TRIGGER_THREE_WAY_RECONCILE", "SWITCH_TO_CAGE_CLAMPED_EXECUTION"} {
		if !hasAction(pb6.Actions, code) {
			t.Fatalf("PB6 missing action %s: %+v", code, pb6.Actions)
		}
	}

	// Audit logs must have recorded state transitions across all 6 playbooks
	if len(p6.AuditLogs) < 6 {
		t.Fatalf("expected >=6 audit log transitions across 6 playbooks, got %d", len(p6.AuditLogs))
	}

	// Verify Snapshot() shares identical Fail-Closed posture aggregation as Evaluate()
	snap := eng.Snapshot("LIVE")
	if !snap.HaltNewOpens || !snap.HaltSatelliteBuys || snap.EffectivePosCap != 0.20 || snap.ActiveCrisisTier != 3 {
		t.Fatalf("Snapshot() must preserve Fail-Closed posture (halt=%v sat=%v cap=%.2f tier=%d)",
			snap.HaltNewOpens, snap.HaltSatelliteBuys, snap.EffectivePosCap, snap.ActiveCrisisTier)
	}
}

func TestPlaybook5_StatefulCrisisGuardIntradayLockAndRightSideRecovery(t *testing.T) {
	eng := NewPlaybookEngine(DefaultPlaybookConfig())
	day1 := time.Date(2026, 12, 24, 10, 30, 0, 0, tradecal.Shanghai())

	// 1) Intraday spike to 55 limit-downs -> triggers R17 Lv1 (cap = 0.60)
	p1 := eng.Evaluate(PlaybookEvalInput{
		Account: "LIVE",
		Now:     day1,
		Crisis:  &risk.CrisisMetrics{LimitDownCount: ip(55)},
	})
	pb5 := findPlaybook(t, p1, Playbook5_MicrocapLiquidityCrash)
	if pb5.Status != PlaybookTriggered || p1.EffectivePosCap != 0.60 || p1.ActiveCrisisTier != 1 {
		t.Fatalf("expected PB5 triggered Lv1 cap=0.60, got status=%s cap=%.2f tier=%d", pb5.Status, p1.EffectivePosCap, p1.ActiveCrisisTier)
	}

	// 2) Intraday tick dips from 55 -> 49 limit-downs -> MUST NOT reset PB5 or relax cap!
	p2 := eng.Evaluate(PlaybookEvalInput{
		Account: "LIVE",
		Now:     day1.Add(15 * time.Minute),
		Crisis:  &risk.CrisisMetrics{LimitDownCount: ip(49)},
	})
	pb5Still := findPlaybook(t, p2, Playbook5_MicrocapLiquidityCrash)
	if pb5Still.Status != PlaybookTriggered || p2.EffectivePosCap != 0.60 || p2.ActiveCrisisTier != 1 {
		t.Fatalf("PB5 MUST NOT relax intraday on tick 55->49: status=%s cap=%.2f tier=%d", pb5Still.Status, p2.EffectivePosCap, p2.ActiveCrisisTier)
	}

	// 3) Day 1 close healthy (limitDown=8 < 15, median=+0.01 > 0) -> 1st healthy day, still locked at 0.60
	c1 := eng.EvaluateCrisisDayClose("LIVE", "2026-12-24", risk.CrisisMetrics{
		LimitDownCount:     ip(8),
		MarketMedianReturn: f64p(0.01),
	}, time.Date(2026, 12, 24, 15, 5, 0, 0, tradecal.Shanghai()))
	if c1.EffectivePosCap != 0.60 {
		t.Fatalf("after only 1 healthy close day, cap must remain 0.60, got %.2f", c1.EffectivePosCap)
	}

	// 4) Day 2 close healthy -> 2 consecutive healthy days reached -> step up +20% to 0.80 (recovering)
	c2 := eng.EvaluateCrisisDayClose("LIVE", "2026-12-25", risk.CrisisMetrics{
		LimitDownCount:     ip(6),
		MarketMedianReturn: f64p(0.012),
	}, time.Date(2026, 12, 25, 15, 5, 0, 0, tradecal.Shanghai()))
	if c2.EffectivePosCap != 0.80 || !c2.CrisisRecovering {
		t.Fatalf("after 2 consecutive healthy close days, expected 0.80 recovering, got cap=%.2f recovering=%v", c2.EffectivePosCap, c2.CrisisRecovering)
	}
	if pb5Rec := findPlaybook(t, c2, Playbook5_MicrocapLiquidityCrash); pb5Rec.Status != PlaybookArmed {
		t.Fatalf("during 80%% right-side recovery, PB5 should be armed, got %s", pb5Rec.Status)
	}

	// 5) Day 3 close healthy -> full recovery to 1.00 (standby)
	c3 := eng.EvaluateCrisisDayClose("LIVE", "2026-12-28", risk.CrisisMetrics{
		LimitDownCount:     ip(4),
		MarketMedianReturn: f64p(0.015),
	}, time.Date(2026, 12, 28, 15, 5, 0, 0, tradecal.Shanghai()))
	if c3.EffectivePosCap != 1.0 || c3.ActiveCrisisTier != 0 || c3.CrisisRecovering {
		t.Fatalf("expected full recovery to 1.00/standby on day 3, got cap=%.2f tier=%d rec=%v", c3.EffectivePosCap, c3.ActiveCrisisTier, c3.CrisisRecovering)
	}
	if pb5Done := findPlaybook(t, c3, Playbook5_MicrocapLiquidityCrash); pb5Done.Status != PlaybookStandby {
		t.Fatalf("expected PB5 standby after full recovery, got %s", pb5Done.Status)
	}
}

func TestPlaybooks_ArmedAndConcurrentRace(t *testing.T) {
	eng := NewPlaybookEngine(DefaultPlaybookConfig())
	now := time.Date(2026, 12, 24, 10, 30, 0, 0, tradecal.Shanghai())

	// Armed states for PB1, PB3, PB5, PB6
	posture := eng.Evaluate(PlaybookEvalInput{
		Account: "SIM",
		Now:     now,
		Holdings: []PlaybookHoldingState{
			{Symbol: "000001.SZ", Quantity: 1000, Available: 1000, LastPrice: f64p(9.10), LimitDown: f64p(9.00)}, // 1.11% above limit down -> PB1 armed
			{Symbol: "600111.SH", Quantity: 1000, Available: 1000, RegNextUpHeadroomPct: f64p(6.0)},              // <8% -> PB3 armed
		},
		Crisis: &risk.CrisisMetrics{LimitDownCount: ip(35)},                                        // >=30 -> PB5 armed
		Broker: &PlaybookBrokerHealth{Channel: "qmt", Connected: bp(true), HeartbeatLagSec: ip(7)}, // >=5s -> PB6 armed
	})
	if posture.ArmedCount != 4 || posture.TriggeredCount != 0 {
		t.Fatalf("expected 4 armed / 0 triggered, got armed=%d triggered=%d", posture.ArmedCount, posture.TriggeredCount)
	}

	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_ = eng.Evaluate(PlaybookEvalInput{
				Account: "SIM",
				Now:     now.Add(time.Duration(idx) * time.Second),
				Crisis:  &risk.CrisisMetrics{LimitDownCount: ip(20 + idx*5)},
			})
			_ = eng.Snapshot("SIM")
		}(i)
	}
	wg.Wait()
}
