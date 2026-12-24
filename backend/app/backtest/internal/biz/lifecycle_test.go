package biz

import (
	"context"
	"encoding/json"
	"math"
	"sync"
	"testing"
	"time"

	"server/pkg/backtest"
	"server/pkg/rules"
	"server/pkg/rules/decl"
)

func bp(v bool) *bool       { return &v }
func ip(v int) *int         { return &v }
func fp(v float64) *float64 { return &v }

func TestLifecycleFullStateMachineProgression(t *testing.T) {
	policy := DefaultLifecyclePolicy()

	// S0 -> S1
	d0, err := EvaluateLifecycle(LifecycleEvidence{
		Strategy:          "firstboard",
		CurrentStage:      StageS0Incubate,
		SpecValid:         bp(true),
		DatasetManifestID: "ds_pit_20261201",
		HasBacktest:       bp(true),
	}, policy)
	if err != nil {
		t.Fatalf("S0->S1 unexpected err: %v", err)
	}
	if !d0.Changed || d0.NextStage != StageS1OfflineGate || d0.Transition != "promote" {
		t.Fatalf("expected promote to S1_OfflineGate, got %+v", d0)
	}

	// S1 -> S2: Lookahead==PASS && PBO<0.30 && DSR>0.95 && Rounds>=100
	d1, err := EvaluateLifecycle(LifecycleEvidence{
		Strategy:      "firstboard",
		CurrentStage:  StageS1OfflineGate,
		LookaheadPass: bp(true),
		PBO:           fp(0.24),
		DSR:           fp(0.97),
		Rounds:        ip(125),
		OOSDecay:      bp(false),
	}, policy)
	if err != nil {
		t.Fatalf("S1->S2 unexpected err: %v", err)
	}
	if !d1.Changed || d1.NextStage != StageS2ShadowArchive || d1.Transition != "promote" {
		t.Fatalf("expected promote to S2_ShadowArchive, got %+v", d1)
	}

	// S2 -> S3
	d2, err := EvaluateLifecycle(LifecycleEvidence{
		Strategy:          "firstboard",
		CurrentStage:      StageS2ShadowArchive,
		ShadowArchiveDays: ip(7),
		ShadowSignals:     ip(22),
		ShadowCalibrated:  bp(true),
	}, policy)
	if err != nil {
		t.Fatalf("S2->S3 unexpected err: %v", err)
	}
	if !d2.Changed || d2.NextStage != StageS3SimRace {
		t.Fatalf("expected promote to S3_SimRace, got %+v", d2)
	}

	// S3 -> S4: SimTradingDays>=20 && Sharpe>1.0 && ReconcileErrors==0 && ComplianceViolations==0
	d3, err := EvaluateLifecycle(LifecycleEvidence{
		Strategy:             "firstboard",
		CurrentStage:         StageS3SimRace,
		SimTradingDays:       ip(20),
		SimSharpe:            fp(1.35),
		ReconcileErrors:      ip(0),
		ComplianceViolations: ip(0),
		PBO:                  fp(0.12), // 动用真钱前必须带着离线过拟合证据
		DSR:                  fp(0.97),
	}, policy)
	if err != nil {
		t.Fatalf("S3->S4 unexpected err: %v", err)
	}
	if !d3.Changed || d3.NextStage != StageS4LivePilot || d3.TargetWeightCap != 0.10 {
		t.Fatalf("expected promote to S4_LivePilot, got %+v", d3)
	}

	// S4 -> S5: LivePilotDays>=20 && LiveSimDecayRatio<0.35 && TCABps<=Threshold
	d4, err := EvaluateLifecycle(LifecycleEvidence{
		Strategy:             "firstboard",
		CurrentStage:         StageS4LivePilot,
		LivePilotDays:        ip(22),
		SimSharpe:            fp(1.60),
		LiveSharpe:           fp(1.20), // derived decay = 0.25 < 0.35
		TCABps:               fp(18.5),
		TCABpsThreshold:      fp(22.0),
		ReconcileErrors:      ip(0),
		ComplianceViolations: ip(0),
		PBO:                  fp(0.12),
		DSR:                  fp(0.97),
	}, policy)
	if err != nil {
		t.Fatalf("S4->S5 unexpected err: %v", err)
	}
	if !d4.Changed || d4.NextStage != StageS5FullProd || d4.TargetWeightCap != 0.35 {
		t.Fatalf("expected promote to S5_FullProd, got %+v", d4)
	}

	// S5 -> S6: Rolling60dIC < 0 triggers demotion + weight cut + DDG-DA retrain
	d5, err := EvaluateLifecycle(LifecycleEvidence{
		Strategy:        "firstboard",
		CurrentStage:    StageS5FullProd,
		Rolling60dIC:    fp(-0.015),
		CurrentDrawdown: fp(0.08),
		HistMaxDD:       fp(0.10),
		PSI:             fp(0.12),
		CurrentWeight:   fp(0.30),
	}, policy)
	if err != nil {
		t.Fatalf("S5->S6 unexpected err: %v", err)
	}
	if !d5.Changed || d5.NextStage != StageS6Degraded || d5.Transition != "demote" {
		t.Fatalf("expected demote to S6_Degraded, got %+v", d5)
	}
	if d5.RecommendedWeightMult != 0.50 {
		t.Fatalf("expected 0.50 weight mult on single trigger, got %v", d5.RecommendedWeightMult)
	}
	if d5.RecommendedWeight == nil || math.Abs(*d5.RecommendedWeight-0.15) > 1e-6 {
		t.Fatalf("expected recommended weight 0.15, got %v", d5.RecommendedWeight)
	}
	if d5.RetrainTrigger == nil || !d5.RetrainTrigger.Triggered {
		t.Fatalf("expected DDG-DA retrain trigger to fire: %+v", d5.RetrainTrigger)
	}

	// S6 -> S4 controlled recovery after DDG-DA retrain
	dRec, err := EvaluateLifecycle(LifecycleEvidence{
		Strategy:                 "firstboard",
		CurrentStage:             StageS6Degraded,
		RetrainCompleted:         bp(true),
		PSI:                      fp(0.11),
		Rolling60dIC:             fp(0.045),
		CurrentDrawdown:          fp(0.06),
		HistMaxDD:                fp(0.10),
		DegradedUnderperformDays: ip(12),
	}, policy)
	if err != nil {
		t.Fatalf("S6->S4 recovery unexpected err: %v", err)
	}
	if !dRec.Changed || dRec.NextStage != StageS4LivePilot || dRec.Transition != "recover" {
		t.Fatalf("expected recovery to S4_LivePilot, got %+v", dRec)
	}

	// S6 -> Retired after 30 trading days of underperformance
	dRet, err := EvaluateLifecycle(LifecycleEvidence{
		Strategy:                 "firstboard",
		CurrentStage:             StageS6Degraded,
		DegradedUnderperformDays: ip(30),
		CurrentWeight:            fp(0.15),
	}, policy)
	if err != nil {
		t.Fatalf("S6->Retired unexpected err: %v", err)
	}
	if !dRet.Changed || dRet.NextStage != StageRetired || dRet.Transition != "retire" {
		t.Fatalf("expected retire, got %+v", dRet)
	}
	if dRet.RecommendedWeightMult != 0 || dRet.RecommendedWeight == nil || *dRet.RecommendedWeight != 0 {
		t.Fatalf("expected zero weight on retirement, got mult=%v weight=%v", dRet.RecommendedWeightMult, dRet.RecommendedWeight)
	}

	// Retired is terminal
	dTerm, err := EvaluateLifecycle(LifecycleEvidence{
		Strategy:         "firstboard",
		CurrentStage:     StageRetired,
		RetrainCompleted: bp(true),
	}, policy)
	if err != nil {
		t.Fatalf("Retired err: %v", err)
	}
	if dTerm.Changed || dTerm.NextStage != StageRetired || !dTerm.StageMeta.Terminal {
		t.Fatalf("expected Retired to be terminal, got %+v", dTerm)
	}
}

func TestLifecycleHardGatesAndFailClosedMissingData(t *testing.T) {
	policy := DefaultLifecyclePolicy()

	// S1->S2 boundary failures: PBO == 0.30 (must be < 0.30), DSR == 0.95 (must be > 0.95), Rounds == 99
	d1, err := EvaluateLifecycle(LifecycleEvidence{
		Strategy:      "s1_edge",
		CurrentStage:  StageS1OfflineGate,
		LookaheadPass: bp(true),
		PBO:           fp(0.30),
		DSR:           fp(0.95),
		Rounds:        ip(99),
	}, policy)
	if err != nil {
		t.Fatal(err)
	}
	if d1.Changed || len(d1.Blockers) != 3 {
		t.Fatalf("expected 3 boundary blockers on S1->S2, got changed=%v blockers=%v", d1.Changed, d1.Blockers)
	}

	// S3->S4 fail-closed on nil ReconcileErrors / ComplianceViolations ("没取到 != 0")
	d3, err := EvaluateLifecycle(LifecycleEvidence{
		Strategy:       "s3_missing",
		CurrentStage:   StageS3SimRace,
		SimTradingDays: ip(25),
		SimSharpe:      fp(1.8),
		PBO:            fp(0.1),
		DSR:            fp(0.97),
		// ReconcileErrors & ComplianceViolations intentionally nil!
	}, policy)
	if err != nil {
		t.Fatal(err)
	}
	if d3.Changed || d3.NextStage != StageS3SimRace {
		t.Fatalf("nil reconcile/compliance MUST fail-closed and block S3->S4, got %+v", d3)
	}
	missingCount := 0
	for _, c := range d3.Checks {
		if c.Status == "missing" {
			missingCount++
		}
	}
	if missingCount != 2 {
		t.Fatalf("expected 2 missing checks, got %d (%+v)", missingCount, d3.Checks)
	}

	// S4->S5 fails on decay >= 0.35 or TCA > threshold
	d4, err := EvaluateLifecycle(LifecycleEvidence{
		Strategy:          "s4_fail",
		CurrentStage:      StageS4LivePilot,
		LivePilotDays:     ip(25),
		LiveSimDecayRatio: fp(0.35),
		TCABps:            fp(26.0),
		TCABpsThreshold:   fp(25.0),
	}, policy)
	if err != nil {
		t.Fatal(err)
	}
	// 衰减、TCA 超限；对账、合规、PBO、DSR 没有读数——全额放开前缺一不可。
	if d4.Changed || len(d4.Blockers) != 6 {
		t.Fatalf("expected S4->S5 hold with 6 blockers, got %+v", d4)
	}

	// S5->S6 multi-trigger: Drawdown > 1.2*HistMaxDD AND PSI >= 0.25 -> severe 0.25 weight cut
	d5, err := EvaluateLifecycle(LifecycleEvidence{
		Strategy:        "s5_multi",
		CurrentStage:    StageS5FullProd,
		Rolling60dIC:    fp(0.02),
		CurrentDrawdown: fp(0.13), // > 1.2 * 0.10 = 0.12
		HistMaxDD:       fp(0.10),
		PSI:             fp(0.28), // >= 0.25
		CurrentWeight:   fp(0.32),
	}, policy)
	if err != nil {
		t.Fatal(err)
	}
	if !d5.Changed || d5.NextStage != StageS6Degraded {
		t.Fatalf("expected S5->S6 demote, got %+v", d5)
	}
	if d5.RecommendedWeightMult != 0.25 || d5.RetrainTrigger == nil || d5.RetrainTrigger.Severity != "severe" {
		t.Fatalf("expected severe multi-trigger weight cut 0.25, got mult=%v trigger=%+v", d5.RecommendedWeightMult, d5.RetrainTrigger)
	}
	if d5.RetrainTrigger.RecommendedHalfLifeD != 30 {
		t.Fatalf("expected 30d half-life under severe drift, got %d", d5.RetrainTrigger.RecommendedHalfLifeD)
	}
}

func TestMetrics28MissingAndPopulatedAndRace(t *testing.T) {
	uc := NewUsecase(nil, nil, nil, Settings{PaperDays: 20}, nil, nil)

	// 1. Empty request strictly obeys "没取到 != 0": 28 missing, 0 available
	emptyRep, err := uc.ComputeMetrics28(context.Background(), Metrics28Request{Strategy: "empty_test"})
	if err != nil {
		t.Fatal(err)
	}
	if emptyRep.TotalCount != 28 || emptyRep.MissingCount != 28 || emptyRep.AvailableCount != 0 {
		t.Fatalf("expected 28 missing on empty input, got total=%d avail=%d miss=%d", emptyRep.TotalCount, emptyRep.AvailableCount, emptyRep.MissingCount)
	}
	for _, it := range emptyRep.Metrics {
		if it.Value != nil || it.Status != "missing" {
			t.Fatalf("metric %s fabricated value on empty input: %+v", it.Key, it)
		}
	}

	// 2. Populated institutional dataset
	baseDay := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	eq := make([]backtest.EquityPoint, 0, 120)
	tags := make([]backtest.RegimeTag, 0, 120)
	cur := 1_000_000.0
	bench := 1_000_000.0
	stages := []string{"ice", "recover", "warm", "hot", "fade"}
	for i := 0; i < 120; i++ {
		ret := 0.0025 + 0.004*math.Sin(float64(i)*0.7)
		if i%17 == 0 {
			ret = -0.018
		}
		cur *= (1 + ret)
		bench *= (1 + 0.0005)
		day := baseDay.AddDate(0, 0, i)
		eq = append(eq, backtest.EquityPoint{Day: day, Equity: cur, Cash: cur * 0.2, Benchmark: bench})
		tags = append(tags, backtest.RegimeTag{Day: day, Stage: stages[i%len(stages)], Overlay: "normal"})
	}
	rounds := []backtest.Round{
		{ID: 1, Symbol: "600519.SH", OpenTime: baseDay, CloseTime: baseDay.AddDate(0, 0, 2), PnL: 12000, Return: 0.06, HoldDays: 2},
		{ID: 2, Symbol: "000001.SZ", OpenTime: baseDay.AddDate(0, 0, 3), CloseTime: baseDay.AddDate(0, 0, 5), PnL: -4000, Return: -0.02, HoldDays: 2},
		{ID: 3, Symbol: "300750.SZ", OpenTime: baseDay.AddDate(0, 0, 6), CloseTime: baseDay.AddDate(0, 0, 9), PnL: 18000, Return: 0.09, HoldDays: 3},
	}
	trades := []backtest.Trade{
		{Seq: 1, Symbol: "600519.SH", Side: "buy", Time: baseDay, Price: 100, Qty: 2000, Amount: 200_000, Fee: 60},
		{Seq: 2, Symbol: "600519.SH", Side: "sell", Time: baseDay.AddDate(0, 0, 2), Price: 106, Qty: 2000, Amount: 212_000, Fee: 270},
		{Seq: 3, Symbol: "000001.SZ", Side: "buy", Time: baseDay.AddDate(0, 0, 3), Price: 10, Qty: 20_000, Amount: 200_000, Fee: 60},
		{Seq: 4, Symbol: "000001.SZ", Side: "sell", Time: baseDay.AddDate(0, 0, 5), Price: 9.8, Qty: 20_000, Amount: 196_000, Fee: 250},
	}
	cs := []backtest.CrossSectionSlice{
		{AsOf: baseDay, Points: []backtest.FactorPoint{
			{Symbol: "A", Factor: 1, ForwardReturn: 0.01}, {Symbol: "B", Factor: 2, ForwardReturn: 0.02},
			{Symbol: "C", Factor: 3, ForwardReturn: 0.04}, {Symbol: "D", Factor: 4, ForwardReturn: 0.05},
		}},
		{AsOf: baseDay.AddDate(0, 0, 1), Points: []backtest.FactorPoint{
			{Symbol: "A", Factor: 1, ForwardReturn: -0.01}, {Symbol: "B", Factor: 2, ForwardReturn: 0.03},
			{Symbol: "C", Factor: 3, ForwardReturn: 0.01}, {Symbol: "D", Factor: 4, ForwardReturn: 0.06},
		}},
	}
	req := Metrics28Request{
		Strategy:      "firstboard",
		InitialCash:   1_000_000,
		RiskFree:      0.02,
		Trials:        5,
		Equity:        eq,
		Rounds:        rounds,
		Trades:        trades,
		LookaheadPass: bp(true),
		PBO:           fp(0.18),
		CrossSections: cs,
		HorizonIC:     []backtest.HorizonIC{{HorizonDays: 1, MeanRankIC: 0.08}, {HorizonDays: 5, MeanRankIC: 0.04}},
		TCAOrders: []backtest.TCAOrder{{
			Symbol: "600519.SH", Side: "buy", TargetQty: 1000, FilledQty: 1000,
			DecisionPrice: 100, ArrivalPrice: 100.05, AvgExecPrice: 100.12, ClosePrice: 100.20, ExplicitFees: 30,
		}},
		Excursions: []backtest.TradeExcursion{
			{RoundID: 1, Symbol: "600519.SH", EntryPrice: 100, ExitPrice: 106, MaxHigh: 108, MinLow: 98.5},
		},
		RegimeTags:    tags,
		ECE:           fp(0.04),
		OverrideAlpha: fp(0.012),
	}

	fullRep, err := uc.ComputeMetrics28(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if fullRep.TotalCount != 28 || fullRep.AvailableCount != 28 || fullRep.MissingCount != 0 {
		var missingKeys []string
		for _, it := range fullRep.Metrics {
			if it.Value == nil || it.Status == "missing" {
				missingKeys = append(missingKeys, it.Key)
			}
		}
		t.Fatalf("expected all 28 metrics populated, got avail=%d miss=%d missing=%v", fullRep.AvailableCount, fullRep.MissingCount, missingKeys)
	}
	if len(fullRep.Pillars) != 6 {
		t.Fatalf("expected 6 pillars, got %d", len(fullRep.Pillars))
	}

	// 3. Concurrency safety under -race
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := uc.ComputeMetrics28(context.Background(), req); err != nil {
				t.Errorf("concurrent metrics28 err: %v", err)
			}
			if _, err := EvaluateLifecycle(LifecycleEvidence{
				Strategy: "firstboard", CurrentStage: StageS1OfflineGate,
				LookaheadPass: bp(true), PBO: fp(0.20), DSR: fp(0.98), Rounds: ip(150),
			}, DefaultLifecyclePolicy()); err != nil {
				t.Errorf("concurrent lifecycle err: %v", err)
			}
		}()
	}
	wg.Wait()
}

func TestRDAgentEmittedDSLCompatibleWithGoDeclParse(t *testing.T) {
	// Verifies the exact JSON structure emitted by research-worker/nt_research/rd_agent_loop.py
	// parses cleanly with Go's strict backend/pkg/rules/decl.Parse.
	sampleJSON := []byte(`{
		"version": 1,
		"name": "rd_ofi_vpin_clean",
		"title": "纯净盘口订单流 (OFI × 低毒性)",
		"hold_days": 2,
		"params": [{"name": "min_factor_val", "default": 0.0, "min": -10.0, "max": 10.0}],
		"filter": {
			"op": "and",
			"args": [
				{
					"op": "and",
					"args": [
						{"op": "gt", "args": [{"op": "field", "name": "last"}, {"op": "num", "num": 1.2}]},
						{"op": "gt", "args": [{"op": "field", "name": "amount"}, {"op": "num", "num": 50000000.0}]}
					]
				},
				{
					"op": "gt",
					"args": [
						{"op": "mul", "args": [{"op": "field", "name": "ofi_z"}, {"op": "sub", "args": [{"op": "num", "num": 1.0}, {"op": "field", "name": "vpin_pct"}]}]},
						{"op": "param", "name": "min_factor_val"}
					]
				}
			]
		},
		"score": {
			"base": 50.0,
			"adds": [{
				"when": {"op": "gt", "args": [{"op": "mul", "args": [{"op": "field", "name": "ofi_z"}, {"op": "sub", "args": [{"op": "num", "num": 1.0}, {"op": "field", "name": "vpin_pct"}]}]}, {"op": "num", "num": 0.0}]},
				"num": {"op": "clamp", "args": [{"op": "mul", "args": [{"op": "mul", "args": [{"op": "field", "name": "ofi_z"}, {"op": "sub", "args": [{"op": "num", "num": 1.0}, {"op": "field", "name": "vpin_pct"}]}]}, {"op": "num", "num": 15.0}]}, {"op": "num", "num": -30.0}, {"op": "num", "num": 30.0}]},
				"cap": 30.0
			}]
		},
		"entry": {"price": {"op": "field", "name": "last"}}
	}`)
	def, err := decl.Parse(sampleJSON)
	if err != nil {
		t.Fatalf("RD-Agent DSL JSON failed Go decl.Parse: %v", err)
	}
	if def.Name != "rd_ofi_vpin_clean" || def.HoldDays != 2 {
		t.Fatalf("unexpected parsed definition: %+v", def)
	}
}

func TestMetrics28NoFabricatedTurnoverOrSharpe(t *testing.T) {
	uc := NewUsecase(nil, nil, nil, Settings{PaperDays: 20}, nil, nil)
	baseDay := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)

	// 1. Empty Trades MUST leave turnover nil / missing (never 0.0 "ok").
	eq := []backtest.EquityPoint{
		{Day: baseDay, Equity: 1_000_000},
		{Day: baseDay.AddDate(0, 0, 1), Equity: 1_010_000},
		{Day: baseDay.AddDate(0, 0, 2), Equity: 1_005_000},
	}
	rep, err := uc.ComputeMetrics28(context.Background(), Metrics28Request{
		Strategy:    "no_trades_test",
		InitialCash: 1_000_000,
		Equity:      eq,
		Trades:      nil,
	})
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]Metric28Item{}
	for _, it := range rep.Metrics {
		byKey[it.Key] = it
	}
	if byKey["turnover"].Value != nil || byKey["turnover"].Status != "missing" {
		t.Fatalf("expected missing turnover when Trades is empty, got %+v", byKey["turnover"])
	}
	if byKey["sharpe"].Value == nil {
		t.Fatalf("expected valid sharpe when return std > 0, got %+v", byKey["sharpe"])
	}

	// 2. Single-day equity or flat/zero-variance equity MUST leave sharpe nil / missing.
	flatEq := []backtest.EquityPoint{
		{Day: baseDay, Equity: 1_000_000},
		{Day: baseDay.AddDate(0, 0, 1), Equity: 1_000_000},
		{Day: baseDay.AddDate(0, 0, 2), Equity: 1_000_000},
	}
	flatRep, err := uc.ComputeMetrics28(context.Background(), Metrics28Request{
		Strategy:    "flat_eq_test",
		InitialCash: 1_000_000,
		Equity:      flatEq,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range flatRep.Metrics {
		if it.Key == "sharpe" && (it.Value != nil || it.Status != "missing") {
			t.Fatalf("expected missing sharpe on zero-variance equity, got %+v", it)
		}
	}

	oneDayRep, err := uc.ComputeMetrics28(context.Background(), Metrics28Request{
		Strategy:    "one_day_test",
		InitialCash: 1_000_000,
		Equity:      []backtest.EquityPoint{{Day: baseDay, Equity: 1_020_000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range oneDayRep.Metrics {
		if it.Key == "sharpe" && (it.Value != nil || it.Status != "missing") {
			t.Fatalf("expected missing sharpe on single-day equity, got %+v", it)
		}
	}
}

func TestLifecycleOverviewNilRepoAndCurrentUnderwaterDrawdown(t *testing.T) {
	// 1. Nil repo must NEVER panic in LifecycleOverview
	uc := NewUsecase(nil, nil, nil, Settings{PaperDays: 20}, nil, nil)
	ov, err := uc.LifecycleOverview(context.Background(), "")
	if err != nil {
		t.Fatalf("LifecycleOverview with nil repo failed: %v", err)
	}
	if len(ov.Stages) != len(AllLifecycleStages) {
		t.Fatalf("expected %d stage metadata items, got %d", len(AllLifecycleStages), len(ov.Stages))
	}

	// 2. Current underwater drawdown recovers to 0.0 when strategy hits a new equity high
	// (even though historical all-time max drawdown was 20%).
	d0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	recoveredEq := []backtest.EquityPoint{
		{Day: d0, Equity: 1_000_000},
		{Day: d0.AddDate(0, 0, 1), Equity: 800_000},   // 20% historical trough
		{Day: d0.AddDate(0, 0, 2), Equity: 1_050_000}, // recovered to new high
	}
	ddRecovered := currentUnderwaterDrawdown(recoveredEq)
	if ddRecovered == nil || math.Abs(*ddRecovered) > 1e-9 {
		t.Fatalf("expected 0.0 current underwater drawdown after recovery, got %v", ddRecovered)
	}

	// Still underwater below peak (peak=1.2M, last=1.08M => 10% underwater)
	underwaterEq := []backtest.EquityPoint{
		{Day: d0, Equity: 1_000_000},
		{Day: d0.AddDate(0, 0, 1), Equity: 1_200_000},
		{Day: d0.AddDate(0, 0, 2), Equity: 1_080_000},
	}
	ddUnder := currentUnderwaterDrawdown(underwaterEq)
	if ddUnder == nil || math.Abs(*ddUnder-0.10) > 1e-9 {
		t.Fatalf("expected 0.10 current underwater drawdown, got %v", ddUnder)
	}

	// Empty equity -> nil ("没取到 != 0")
	if ddEmpty := currentUnderwaterDrawdown(nil); ddEmpty != nil {
		t.Fatalf("expected nil underwater drawdown on empty equity, got %v", *ddEmpty)
	}
}

type stubScopedLifecycleRepo struct {
	Repo
	tasks      map[string]*Task
	reports    map[int]json.RawMessage
	paperByS   map[string][]backtest.EquityPoint
	liveByS    map[string][]backtest.EquityPoint
	telemetry  map[string]*StrategyTelemetry
	signalsByS map[string][]ArenaSignalRecord
}

func (s *stubScopedLifecycleRepo) LatestSucceeded(_ context.Context, strategy string, kinds ...string) (*Task, error) {
	for _, k := range kinds {
		if t, ok := s.tasks[strategy+":"+k]; ok {
			return t, nil
		}
	}
	return s.tasks[strategy], nil
}
func (s *stubScopedLifecycleRepo) Report(_ context.Context, id int) (json.RawMessage, error) {
	return s.reports[id], nil
}
func (s *stubScopedLifecycleRepo) StrategyEquity(_ context.Context, strategy, book string, _, _ time.Time) ([]backtest.EquityPoint, error) {
	if book == "live" {
		return s.liveByS[strategy], nil
	}
	return s.paperByS[strategy], nil
}
func (s *stubScopedLifecycleRepo) StrategyTelemetry(_ context.Context, strategy string) (*StrategyTelemetry, error) {
	return s.telemetry[strategy], nil
}
func (s *stubScopedLifecycleRepo) StrategySignals(_ context.Context, strategy string, limit int) ([]ArenaSignalRecord, error) {
	list := s.signalsByS[strategy]
	if len(list) > limit {
		return list[:limit], nil
	}
	return list, nil
}
func (s *stubScopedLifecycleRepo) Positions(_ context.Context, _ string) ([]WhatIfPosition, error) {
	return nil, nil
}

func TestLifecycleOverviewStrategyIsolationAndTelemetry(t *testing.T) {
	var stratNames []string
	for _, sp := range rules.List() {
		if len(sp.Name) <= 2 || sp.Name[:2] != "t_" {
			stratNames = append(stratNames, sp.Name)
		}
	}
	if len(stratNames) < 2 {
		t.Fatalf("need at least 2 registered non-test strategies, got %v", stratNames)
	}
	sA, sB := stratNames[0], stratNames[1]
	now := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)

	// Strategy A has 22 isolated paper days with strong Sharpe and clean reconcile/compliance, but no PBO/DSR
	// was ever computed: running long enough on paper is not a substitute for overfitting evidence.
	paperA := make([]backtest.EquityPoint, 22)
	eq := 100_000.0
	for i := 0; i < 22; i++ {
		if i%3 == 0 {
			eq *= 1.012
		} else {
			eq *= 1.004
		}
		paperA[i] = backtest.EquityPoint{Day: now.AddDate(0, 0, -22+i), Equity: eq}
	}
	// Strategy B has NO paper/live equity and only a backtest -> stays at S1_OfflineGate (never inherits Strategy A's curve!).
	la := true
	repo := &stubScopedLifecycleRepo{
		tasks: map[string]*Task{
			sA + ":" + KindSingle: {ID: 1, Strategy: sA, Kind: KindSingle, Spec: Spec{ManifestID: "m-a"}, Summary: &Summary{Rounds: 120, MaxDrawdown: 0.08, LookaheadPass: &la}},
			sB + ":" + KindSingle: {ID: 2, Strategy: sB, Kind: KindSingle, Spec: Spec{ManifestID: "m-b"}, Summary: &Summary{Rounds: 50, MaxDrawdown: 0.10, LookaheadPass: &la}},
		},
		paperByS: map[string][]backtest.EquityPoint{
			sA: paperA,
		},
		telemetry: map[string]*StrategyTelemetry{
			sA: {
				TCABps:               fp(12.5),
				Rolling60dIC:         fp(0.045),
				PSI:                  fp(0.08),
				ReconcileErrors:      ip(0),
				ComplianceViolations: ip(0),
			},
		},
	}

	uc := NewUsecase(repo, nil, nil, Settings{PaperDays: 20}, nil, nil)
	uc.now = func() time.Time { return now }

	ov, err := uc.LifecycleOverview(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	byStrat := map[string]LifecycleDecision{}
	for _, d := range ov.Strategies {
		byStrat[d.Strategy] = d
	}
	decA, okA := byStrat[sA]
	decB, okB := byStrat[sB]
	if !okA || !okB {
		t.Fatalf("missing strategies in overview: %v", byStrat)
	}
	if decA.CurrentStage != StageS3SimRace || decA.Changed || len(decA.Blockers) != 2 {
		t.Fatalf("strategy A should wait at S3 for PBO and DSR only, got %+v", decA)
	}
	if decB.CurrentStage != StageS1OfflineGate || decB.NextStage != StageS1OfflineGate {
		t.Fatalf("strategy B must stay isolated at S1_OfflineGate (not inherit global/A paper curve), got %+v", decB)
	}
}

func TestOverfitStrategyCannotReachRealMoney(t *testing.T) {
	ev := LifecycleEvidence{Strategy: "x", CurrentStage: StageS3SimRace, SimTradingDays: ip(30), SimSharpe: fp(2), ReconcileErrors: ip(0), ComplianceViolations: ip(0), PBO: fp(0.9), DSR: fp(0.1)}
	d, err := EvaluateLifecycle(ev, DefaultLifecyclePolicy())
	if err != nil || d.Changed || len(d.Blockers) != 2 {
		t.Fatalf("PBO=0.9 DSR=0.1 must block: %+v %v", d, err)
	}
}

func TestBlindFullProdMonitoringIsNotHealthy(t *testing.T) {
	d, err := EvaluateLifecycle(LifecycleEvidence{Strategy: "x", CurrentStage: StageS5FullProd, CurrentWeight: fp(0.3)}, DefaultLifecyclePolicy())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range d.Checks {
		if c.Passed || c.Status != "missing" {
			t.Fatalf("missing telemetry reported as passed: %+v", c)
		}
	}
	if d.NextStage != StageS5FullProd || d.TargetWeightCap != 0.10 || *d.RecommendedWeight != 0.10 || len(d.Blockers) != 3 {
		t.Fatalf("blind monitoring must cap weight without faking a decay signal: %+v", d)
	}
}
