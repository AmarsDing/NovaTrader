package biz

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"server/pkg/tradecal"
)

func f64Ptr(v float64) *float64 { return &v }

func TestThreeWayReconcileGhostOrderAndCashDeltaHaltsOpen(t *testing.T) {
	base := time.Date(2026, 10, 21, 10, 0, 0, 0, tradecal.Shanghai())
	e, mem := newLiveEngine(t, &fakeFileBroker{}, base)
	ctx := context.Background()

	// 1) 完全一致（含 0.005 元允许舍入误差 <= 0.01 元）→ 不阻断
	res, err := e.ReconcileThreeWay(ctx, ThreeWayReconcileInput{
		Account:        "LIVE",
		Channel:        ChannelQMT,
		AsOf:           base,
		PositionsReady: true,
		CashReady:      true,
		Cash:           BrokerCash{Balance: 1_000_000.005, Available: 1_000_000.005, Frozen: 0},
		OrdersReady:    true,
		TradesReady:    true,
	})
	if err != nil || !res.Matched || res.OpenHalted {
		t.Fatalf("clean 3-way reconcile failed: %+v err=%v", res, err)
	}

	// 2) 资金差额 0.02 元 > 0.01 CNY → 阻断新开仓 OpenHalted=true
	res, err = e.ReconcileThreeWay(ctx, ThreeWayReconcileInput{
		Account:        "LIVE",
		Channel:        ChannelQMT,
		AsOf:           base.Add(5 * time.Second),
		PositionsReady: true,
		CashReady:      true,
		Cash:           BrokerCash{Balance: 999_999.98, Available: 999_999.98, Frozen: 0},
		OrdersReady:    true,
		TradesReady:    true,
	})
	if err != nil || res.Matched || !res.OpenHalted {
		t.Fatalf("cash delta > 0.01 must halt opens: %+v err=%v", res, err)
	}
	if res.CashDelta == nil || *res.CashDelta < 0.019 {
		t.Fatalf("expected cash delta ~0.02, got %v", res.CashDelta)
	}
	// 新买单被阻断
	o, err := e.Place(ctx, PlaceRequest{
		ClientOrderID: "halt-buy-1", Account: "LIVE", Symbol: "600519.SH", Side: "buy",
		Price: 10.00, Volume: 100, Source: "manual", Operator: "ada",
	})
	if err != nil || o.Status != StatusRejected {
		t.Fatalf("halted book must reject new buy: %+v err=%v", o, err)
	}

	// 3) 即使后续一帧数据吻合，也不静默解禁（必须人工 ResolveReconcileHalt）
	res, err = e.ReconcileThreeWay(ctx, ThreeWayReconcileInput{
		Account: "LIVE", Channel: ChannelQMT, AsOf: base.Add(10 * time.Second),
		PositionsReady: true, CashReady: true, Cash: BrokerCash{Available: 1_000_000},
		OrdersReady: true, TradesReady: true,
	})
	if err != nil || !res.Matched || !res.OpenHalted {
		t.Fatalf("matched frame must not silently clear OpenHalted: %+v err=%v", res, err)
	}

	// 4) 人工显式解除阻断后，再次遇到幽灵单（柜台有活动单而本地无记录）→ 再次阻断
	view, err := e.ResolveReconcileHalt(ctx, "LIVE", "ada", "checked bank statement")
	if err != nil || view.OpenHalted {
		t.Fatalf("resolve halt failed: %+v err=%v", view, err)
	}
	res, err = e.ReconcileThreeWay(ctx, ThreeWayReconcileInput{
		Account: "LIVE", Channel: ChannelQMT, AsOf: base.Add(15 * time.Second),
		PositionsReady: true, CashReady: true, Cash: BrokerCash{Available: 1_000_000},
		OrdersReady: true,
		Orders: []BrokerOrderReport{{
			SID: "ghost-999", Symbol: "600519.SH", Side: "buy", State: "ACKNOWLEDGED", Volume: 100,
		}},
		TradesReady: true,
	})
	if err != nil || res.Matched || !res.OpenHalted || len(res.GhostOrders) != 1 {
		t.Fatalf("ghost order must halt opens: %+v err=%v", res, err)
	}
	if len(mem.Dispositions()) == 0 {
		t.Fatal("resolve halt should record audit disposition")
	}
}

func TestThreeWayReconcileTerminalDivergenceNaNAndAllUnready(t *testing.T) {
	base := time.Date(2026, 10, 21, 10, 0, 0, 0, tradecal.Shanghai())
	ctx := context.Background()

	// (a) All four Ready flags false -> fail-closed (never Matched=true)
	e1, _ := newLiveEngine(t, &fakeFileBroker{}, base)
	r1, err := e1.ReconcileThreeWay(ctx, ThreeWayReconcileInput{Account: "LIVE", Channel: ChannelQMT, AsOf: base})
	if err != nil || r1.Matched || !r1.OpenHalted {
		t.Fatalf("all-unready must fail closed: %+v err=%v", r1, err)
	}

	// (b) Broker cash NaN -> fail-closed
	e2, _ := newLiveEngine(t, &fakeFileBroker{}, base)
	r2, err := e2.ReconcileThreeWay(ctx, ThreeWayReconcileInput{
		Account: "LIVE", Channel: ChannelQMT, AsOf: base,
		CashReady: true, Cash: BrokerCash{Available: math.NaN(), Frozen: 0},
	})
	if err != nil || r2.Matched || !r2.OpenHalted || r2.CashDelta != nil {
		t.Fatalf("NaN broker cash must fail closed: %+v err=%v", r2, err)
	}

	// (c) Broker active vs local terminal -> ghost/zombie order flagged
	e3, mem3 := newLiveEngine(t, &fakeFileBroker{}, base)
	if err := mem3.Commit(ctx, Batch{
		Orders: []Order{{ClientOrderID: "term-1", Book: BookLive, Symbol: "600519.SH", Side: "buy", Status: StatusCancelled, Price: 10, Volume: 100}},
	}); err != nil {
		t.Fatal(err)
	}
	r3, err := e3.ReconcileThreeWay(ctx, ThreeWayReconcileInput{
		Account: "LIVE", Channel: ChannelQMT, AsOf: base,
		OrdersReady: true,
		Orders:      []BrokerOrderReport{{SID: "term-1", Symbol: "600519.SH", Side: "buy", State: "ACKNOWLEDGED", Volume: 100}},
	})
	if err != nil || r3.Matched || !r3.OpenHalted || len(r3.GhostOrders) != 1 {
		t.Fatalf("broker active vs local terminal must halt: %+v err=%v", r3, err)
	}

	// (d) Local active vs broker terminal -> state divergence flagged
	e4, mem4 := newLiveEngine(t, &fakeFileBroker{}, base)
	if err := mem4.Commit(ctx, Batch{
		Orders: []Order{{ClientOrderID: "act-1", Book: BookLive, Symbol: "600519.SH", Side: "buy", Status: StatusSubmitted, Price: 10, Volume: 100}},
	}); err != nil {
		t.Fatal(err)
	}
	r4, err := e4.ReconcileThreeWay(ctx, ThreeWayReconcileInput{
		Account: "LIVE", Channel: ChannelQMT, AsOf: base,
		OrdersReady: true,
		Orders:      []BrokerOrderReport{{SID: "act-1", Symbol: "600519.SH", Side: "buy", State: "CANCELLED", Volume: 100}},
	})
	if err != nil || r4.Matched || !r4.OpenHalted || len(r4.MissingBrokerOrder) != 1 {
		t.Fatalf("local active vs broker terminal must halt: %+v err=%v", r4, err)
	}
}

type failingOverrideStore struct{}

func (failingOverrideStore) RecordOverride(context.Context, OverrideLogEntry) (int, error) {
	return 0, errors.New("db write failed")
}
func (failingOverrideStore) ListOverrides(context.Context, OverrideAlphaFilter) ([]OverrideLogEntry, error) {
	return nil, nil
}
func (failingOverrideStore) SyncShadowReturns(context.Context) (int, error) { return 0, nil }

func TestHITLValidationAuditDurabilityAndEngineEnforcement(t *testing.T) {
	ctx := context.Background()

	// (a) Invalid GreyZoneLow >= GreyZoneHigh must return ErrInvalid (not silently reset)
	mgr := NewHITLManager(NewMemOverrideStore(), nil)
	if _, err := mgr.SetAutonomy(ctx, AutonomyConfig{
		Level: AutonomyL2, MacroMaxPos: 0.8, GreyZoneLow: 80, GreyZoneHigh: 75,
	}, "ada", "bad_grey"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for GreyZoneLow>=GreyZoneHigh, got %v", err)
	}

	// (b) Audit store write failure must roll back SetAutonomy & Decide
	failMgr := NewHITLManager(failingOverrideStore{}, nil)
	if _, err := failMgr.SetAutonomy(ctx, AutonomyConfig{Level: AutonomyL2, MacroMaxPos: 0.5}, "ada", "test"); err == nil {
		t.Fatal("SetAutonomy must fail when RecordOverride fails")
	}
	if failMgr.GetAutonomy().Level != AutonomyL1 {
		t.Fatalf("failed SetAutonomy must keep previous level L1, got %s", failMgr.GetAutonomy().Level)
	}
	res, err := failMgr.SubmitForGate(ctx, HITLContext{TicketID: "tk-fail", Account: "LIVE", Symbol: "600519.SH", Side: "buy", Price: 10, Volume: 100})
	if err != nil || res.Ticket == nil {
		t.Fatal(err)
	}
	if _, err := failMgr.Decide(ctx, "tk-fail", HITLDecideRequest{Action: "approve", Actor: "ada"}); err == nil {
		t.Fatal("Decide must fail when RecordOverride fails")
	}
	if tk, ok := failMgr.GetTicket("tk-fail"); !ok || tk.Status != "pending" {
		t.Fatalf("failed Decide must roll ticket back to pending, got %+v", tk)
	}

	// (c) Engine.Place & AutoConsume enforce L0, MacroMaxPos, and BannedSectors
	e, _ := newEngine(t, allow{})
	if _, err := e.HITL().SetAutonomy(ctx, AutonomyConfig{Level: AutonomyL0, MacroMaxPos: 1.0}, "ada", "shadow"); err != nil {
		t.Fatal(err)
	}
	oL0, err := e.Place(ctx, PlaceRequest{ClientOrderID: "l0-1", Account: "SIM", Symbol: "600519.SH", Side: "buy", Price: 10, Volume: 100})
	if err != nil || oL0.Status != StatusRejected {
		t.Fatalf("L0 must reject Place: %+v err=%v", oL0, err)
	}
	autoL0, err := e.AutoConsume(ctx, AutoSignal{SignalID: 1, Status: "pending", Symbol: "600519.SH", Strategy: "firstboard", SignalType: "buy", FinalScore: 95}, DefaultAutoGates())
	if err != nil || autoL0.Skipped != "autonomy_l0" {
		t.Fatalf("L0 must skip AutoConsume: %+v err=%v", autoL0, err)
	}

	// MacroMaxPos = 0.20 (on 1M cash -> max 200k exposure) and banned sector "real_estate"
	if _, err := e.HITL().SetAutonomy(ctx, AutonomyConfig{
		Level: AutonomyL2, MacroMaxPos: 0.20, BannedSectors: []string{"real_estate"},
	}, "ada", "cap20"); err != nil {
		t.Fatal(err)
	}
	oSec, err := e.Place(ctx, PlaceRequest{ClientOrderID: "sec-1", Account: "SIM", Symbol: "000002.SZ", Side: "buy", Price: 10, Volume: 100, Sector: "real_estate"})
	if err != nil || oSec.Status != StatusRejected {
		t.Fatalf("banned sector must reject Place: %+v err=%v", oSec, err)
	}
	oCap, err := e.Place(ctx, PlaceRequest{ClientOrderID: "cap-1", Account: "SIM", Symbol: "600519.SH", Side: "buy", Price: 100, Volume: 2500}) // 250k > 200k
	if err != nil || oCap.Status != StatusRejected {
		t.Fatalf("macro max pos breach must reject Place: %+v err=%v", oCap, err)
	}
}

func TestHITLAutonomyLevelsFiveGatesTimeoutAndOverrideAlpha(t *testing.T) {
	now := time.Date(2026, 10, 21, 10, 0, 0, 0, tradecal.Shanghai())
	store := NewMemOverrideStore()
	mgr := NewHITLManager(store, func() time.Time { return now })
	ctx := context.Background()

	// L0: shadow only
	if _, err := mgr.SetAutonomy(ctx, AutonomyConfig{Level: AutonomyL0, MacroMaxPos: 0.8}, "ada", "init_l0"); err != nil {
		t.Fatal(err)
	}
	r0, err := mgr.SubmitForGate(ctx, HITLContext{Account: "LIVE", Symbol: "600519.SH", Side: "buy", Price: 10, Volume: 100})
	if err != nil || r0.Outcome != HITLOutcomeShadowOnly {
		t.Fatalf("L0 want SHADOW_ONLY, got %+v err=%v", r0, err)
	}

	// L2: clean signal auto-executes; each of the 5 gates triggers QUEUE_HITL
	if _, err := mgr.SetAutonomy(ctx, AutonomyConfig{Level: AutonomyL2, MacroMaxPos: 0.70, BannedSectors: []string{"real_estate"}}, "ada", "enable_l2"); err != nil {
		t.Fatal(err)
	}
	cleanRes, err := mgr.SubmitForGate(ctx, HITLContext{
		Account: "LIVE", Symbol: "600519.SH", Side: "buy", Price: 10, Volume: 1000,
		GeoPolicyShockScore: f64Ptr(20), TechScore: f64Ptr(82), NewsScore: f64Ptr(80), FlowScore: f64Ptr(84), GlobalScore: f64Ptr(78),
		ConfidenceScore: f64Ptr(86), PostOrderPosPct: f64Ptr(0.50),
	})
	if err != nil || cleanRes.Outcome != HITLOutcomeAutoExecute {
		t.Fatalf("L2 clean signal should auto execute, got %+v err=%v", cleanRes, err)
	}

	// Macro max-pos knob blocks buy exceeding 70%
	knobRes, err := mgr.SubmitForGate(ctx, HITLContext{
		Account: "LIVE", Symbol: "600519.SH", Side: "buy", Price: 10, Volume: 1000,
		PostOrderPosPct: f64Ptr(0.75),
	})
	if err != nil || knobRes.Outcome != HITLOutcomeBlocked {
		t.Fatalf("macro max-pos knob must block: %+v err=%v", knobRes, err)
	}

	// Trigger all 5 gates simultaneously on a ticket
	gated, err := mgr.SubmitForGate(ctx, HITLContext{
		TicketID: "t-5gates", SignalID: "sig-101", ShadowDecisionID: 501,
		Account: "LIVE", Symbol: "600519.SH", Side: "buy", Price: 100, Volume: 3000, // 300k >= 200k (G4)
		GeoPolicyShockScore: f64Ptr(85),                                             // G1 >= 80
		TechScore:           f64Ptr(90), NewsScore: f64Ptr(50),                      // G2 spread 40 > 25
		ConfidenceScore:     f64Ptr(68),                                             // G3 grey zone [60,75]
		LogicInvalidated:    true, InvalidationReason: "龙头炸板证伪",                     // G5
	})
	if err != nil || gated.Outcome != HITLOutcomeQueueHITL || len(gated.TriggeredGates) != 5 {
		t.Fatalf("expected 5 gates queued, got %+v err=%v", gated, err)
	}

	// Trigger another ticket for 180s Fail-Safe timeout auto-cancel
	timedOut, err := mgr.SubmitForGate(ctx, HITLContext{
		TicketID: "t-timeout", SignalID: "sig-102", ShadowDecisionID: 502,
		Account: "LIVE", Symbol: "000001.SZ", Side: "buy", Price: 10, Volume: 1000,
		GeoPolicyShockScore: f64Ptr(92),
	})
	if err != nil || timedOut.Outcome != HITLOutcomeQueueHITL {
		t.Fatalf("expected timeout ticket queued: %+v err=%v", timedOut, err)
	}

	// Decide t-5gates as veto before timeout
	decided, err := mgr.Decide(ctx, "t-5gates", HITLDecideRequest{
		Action: "veto", Actor: "ada", ReasonCode: "geo_shock_avoid", Note: "conflict risk",
	})
	if err != nil || decided.Status != "vetoed" || decided.DecidedVolume != 0 {
		t.Fatalf("veto decide failed: %+v err=%v", decided, err)
	}

	// Advance clock by 181s → t-timeout must fail-safe auto-cancel
	now = now.Add(181 * time.Second)
	if _, err := mgr.Decide(ctx, "t-timeout", HITLDecideRequest{Action: "approve", Actor: "ada"}); err == nil {
		t.Fatal("deciding after 180s timeout must fail closed")
	}
	tk, ok := mgr.GetTicket("t-timeout")
	if !ok || tk.Status != "expired_cancelled" {
		t.Fatalf("expired ticket must be expired_cancelled, got %+v", tk)
	}

	// Before shadow_signal returns mature: MeanOverrideAlpha MUST be nil ("没取到 != 0")
	repBefore, err := mgr.OverrideAlpha(ctx, OverrideAlphaFilter{TargetType: "signal"})
	if err != nil || repBefore.EvaluatedSamples != 0 || repBefore.MeanOverrideAlpha != nil {
		t.Fatalf("unmatured override alpha must be nil, got %+v err=%v", repBefore, err)
	}

	// Feed shadow_signal returns: sig-101 lost -6% (good veto => +6% alpha), sig-102 gained +4% (missed winner => -4% alpha)
	store.PutShadowReturn(ShadowReturn{DecisionID: 501, Symbol: "600519.SH", RetT5: f64Ptr(-0.06)})
	store.PutShadowReturn(ShadowReturn{DecisionID: 502, Symbol: "000001.SZ", RetT5: f64Ptr(0.04)})

	repAfter, err := mgr.OverrideAlpha(ctx, OverrideAlphaFilter{TargetType: "signal"})
	if err != nil || repAfter.EvaluatedSamples != 2 || repAfter.MeanOverrideAlpha == nil {
		t.Fatalf("matured override alpha failed: %+v err=%v", repAfter, err)
	}
	if math.Abs(*repAfter.MeanOverrideAlpha-0.01) > 1e-6 {
		t.Fatalf("expected mean override alpha +0.01, got %v", *repAfter.MeanOverrideAlpha)
	}
	if repAfter.Quadrants.GoodVeto != 1 || repAfter.Quadrants.MissedWinner != 1 {
		t.Fatalf("unexpected quadrants: %+v", repAfter.Quadrants)
	}

	// L3: whitelisted strategy auto-executes even when G3 grey-zone would otherwise fire
	if _, err := mgr.SetAutonomy(ctx, AutonomyConfig{Level: AutonomyL3, MacroMaxPos: 0.90}, "ada", "enable_l3"); err != nil {
		t.Fatal(err)
	}
	r3, err := mgr.SubmitForGate(ctx, HITLContext{
		Account: "LIVE", Symbol: "510300.SH", Side: "buy", Price: 4.0, Volume: 10000,
		Strategy: "etf_rotation", ConfidenceScore: f64Ptr(65), PostOrderPosPct: f64Ptr(0.50),
	})
	if err != nil || r3.Outcome != HITLOutcomeAutoExecute {
		t.Fatalf("L3 whitelisted strategy should auto-execute: %+v err=%v", r3, err)
	}
}

type fakeRepoSubmitter struct {
	legs []RepoLeg
}

func (f *fakeRepoSubmitter) SubmitRepoOrder(_ context.Context, _ string, leg RepoLeg) (string, error) {
	f.legs = append(f.legs, leg)
	return leg.ClientOrderID, nil
}

func TestCashRepoManagerWindowYieldMultipliersAndDryRun(t *testing.T) {
	sh := tradecal.Shanghai()
	// 2026-10-22 is Thursday (normal week -> 3 interest days: Fri settle -> Mon withdrawable)
	thuWindow := time.Date(2026, 10, 22, 15, 5, 0, 0, sh)
	thuEarly := time.Date(2026, 10, 22, 14, 50, 0, 0, sh)
	wedWindow := time.Date(2026, 10, 21, 15, 0, 0, 0, sh)

	mgr := NewCashRepoManager(DefaultCashRepoConfig())
	if mgr.IsInRepoWindow(thuEarly) {
		t.Fatal("14:50 must be outside 14:52-15:25 window")
	}
	if !mgr.IsInRepoWindow(thuWindow) {
		t.Fatal("15:05 on Thursday must be inside 14:52-15:25 window")
	}
	if d := mgr.InterestDays(wedWindow); d != 1 {
		t.Fatalf("Wednesday interest days = %d, want 1", d)
	}
	if d := mgr.InterestDays(thuWindow); d != 3 {
		t.Fatalf("Thursday interest days = %d, want 3", d)
	}

	// Missing quotes ("没取到 != 0") -> skipped cleanly
	noQuote := mgr.Plan(thuWindow, 350_000, RepoQuotes{})
	if noQuote.SkippedReason != "quotes_unavailable" || len(noQuote.Legs) != 0 {
		t.Fatalf("missing quotes must skip cleanly: %+v", noQuote)
	}

	// GC001 higher yield than R-001: 350k cash with 2% buffer (7k) -> 343k deployable:
	// 300k into 204001.SH (100k multiple) + 43k into 131810.SZ (1k multiple)!
	plan := mgr.Plan(thuWindow, 350_000, RepoQuotes{
		GC001RatePct: f64Ptr(2.60),
		R001RatePct:  f64Ptr(2.40),
	})
	if plan.SkippedReason != "" || len(plan.Legs) != 2 {
		t.Fatalf("expected 2 legs (SH+SZ), got %+v", plan)
	}
	if plan.Legs[0].Symbol != SymbolGC001 || plan.Legs[0].NotionalCNY != 300_000 || plan.Legs[0].OrderVolume != 3000 {
		t.Fatalf("SH leg mismatch: %+v", plan.Legs[0])
	}
	if plan.Legs[1].Symbol != SymbolR001 || plan.Legs[1].NotionalCNY != 43_000 || plan.Legs[1].OrderVolume != 430 {
		t.Fatalf("SZ leg mismatch: %+v", plan.Legs[1])
	}
	if plan.Legs[0].InterestDays != 3 || plan.TotalNetProfit <= 0 {
		t.Fatalf("Thursday 3-day net profit invalid: %+v", plan)
	}

	// R-001 strictly higher yield -> all deployable goes to 131810.SZ (1k multiple)
	planSZ := mgr.Plan(thuWindow, 350_000, RepoQuotes{
		GC001RatePct: f64Ptr(2.10),
		R001RatePct:  f64Ptr(2.80),
	})
	if len(planSZ.Legs) != 1 || planSZ.Legs[0].Symbol != SymbolR001 || planSZ.Legs[0].NotionalCNY != 343_000 {
		t.Fatalf("R-001 winner should capture full 343k: %+v", planSZ)
	}

	// DryRun/SIM safe: Execute must NOT call submitter
	sub := &fakeRepoSubmitter{}
	execDry, err := mgr.Execute(context.Background(), thuWindow, 350_000, RepoQuotes{GC001RatePct: f64Ptr(2.60)}, sub)
	if err != nil || execDry.Executed || len(sub.legs) != 0 {
		t.Fatalf("SIM/DryRun execute must not submit orders: %+v submitted=%d err=%v", execDry, len(sub.legs), err)
	}

	// LIVE non-dry-run executes once and is idempotent on repeat ticks
	liveCfg := DefaultCashRepoConfig()
	liveCfg.DryRun = false
	liveCfg.Account = "LIVE"
	liveMgr := NewCashRepoManager(liveCfg)
	exec1, err := liveMgr.Execute(context.Background(), thuWindow, 250_000, RepoQuotes{GC001RatePct: f64Ptr(2.50), R001RatePct: f64Ptr(2.30)}, sub)
	if err != nil || !exec1.Executed || len(sub.legs) != 2 {
		t.Fatalf("live repo execute failed: %+v legs=%d err=%v", exec1, len(sub.legs), err)
	}
	exec2, err := liveMgr.Execute(context.Background(), thuWindow.Add(time.Minute), 250_000, RepoQuotes{GC001RatePct: f64Ptr(2.50), R001RatePct: f64Ptr(2.30)}, sub)
	if err != nil || exec2.SkippedReason != "already_executed_today" || len(sub.legs) != 2 {
		t.Fatalf("second live repo execute must be idempotent: %+v legs=%d err=%v", exec2, len(sub.legs), err)
	}

	// Fail-closed on calendar error (out-of-range year 2099) & NaN/Inf cash
	unknownYear := time.Date(2099, 10, 22, 15, 5, 0, 0, sh)
	if mgr.IsInRepoWindow(unknownYear) {
		t.Fatal("calendar error year must fail closed (IsInRepoWindow=false)")
	}
	nanPlan := mgr.Plan(thuWindow, math.NaN(), RepoQuotes{GC001RatePct: f64Ptr(2.50)})
	if nanPlan.SkippedReason != "invalid_available_cash" || len(nanPlan.Legs) != 0 {
		t.Fatalf("NaN cash must be rejected cleanly: %+v", nanPlan)
	}
}
