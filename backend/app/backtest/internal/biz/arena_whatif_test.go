package biz

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"
	"time"

	"server/pkg/backtest"
	"server/pkg/rules"
)

type stubArenaRepo struct {
	Repo       // embed nil to satisfy unused methods cleanly in unit test
	tasks      map[string]*Task
	shadows    []Shadow
	paperEq    []backtest.EquityPoint
	signals    map[string][]ArenaSignalRecord
	positions  []WhatIfPosition
	configVals map[string]string
}

func (s *stubArenaRepo) LatestSucceeded(_ context.Context, strategy string, _ ...string) (*Task, error) {
	return s.tasks[strategy], nil
}
func (s *stubArenaRepo) Shadows(_ context.Context, f ShadowFilter) ([]Shadow, error) {
	var out []Shadow
	for _, r := range s.shadows {
		if f.Model != "" && r.Model != f.Model {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}
func (s *stubArenaRepo) Equity(_ context.Context, _ string, _, _ time.Time) ([]backtest.EquityPoint, error) {
	return s.paperEq, nil
}
func (s *stubArenaRepo) ConfigValues(_ context.Context, _ []string) (map[string]string, error) {
	return s.configVals, nil
}
func (s *stubArenaRepo) Trades(_ context.Context, _ TradeFilter) ([]backtest.Trade, int, error) {
	return nil, 0, nil
}
func (s *stubArenaRepo) StrategySignals(_ context.Context, strategy string, limit int) ([]ArenaSignalRecord, error) {
	list := s.signals[strategy]
	if len(list) > limit {
		return list[:limit], nil
	}
	return list, nil
}
func (s *stubArenaRepo) Positions(_ context.Context, _ string) ([]WhatIfPosition, error) {
	return s.positions, nil
}

func TestArenaLeaderboardAndTwoLevelDrillDown(t *testing.T) {
	now := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)
	eq := make([]backtest.EquityPoint, 0, 12)
	for i := 0; i < 12; i++ {
		eq = append(eq, backtest.EquityPoint{
			Day:    now.AddDate(0, 0, -12+i),
			Equity: 100000 * (1 + 0.004*float64(i)),
		})
	}
	la := true
	fin := now.Add(-time.Hour)
	did1, did2 := 9001, 9002
	sc, px, r1, r5 := 82.5, 15.2, 0.032, 0.068
	stratName := ""
	for _, sp := range rules.List() {
		if len(sp.Name) <= 2 || sp.Name[:2] != "t_" {
			stratName = sp.Name
			break
		}
	}
	if stratName == "" {
		t.Fatal("no registered non-test strategy found")
	}
	repo := &stubArenaRepo{
		tasks: map[string]*Task{
			stratName: {
				ID: 77, Kind: KindSingle, Strategy: stratName,
				Start: now.AddDate(0, -3, 0), End: now, FinishedAt: &fin,
				Summary: &Summary{
					TotalReturn: 0.24, AnnualReturn: 0.48, MaxDrawdown: 0.06,
					Sharpe: 2.1, WinRate: 0.62, ProfitFactor: 1.85, Rounds: 45,
					LookaheadPass: &la,
				},
			},
		},
		shadows: []Shadow{
			{ID: 1, DecisionID: did1, Symbol: "600519.SH", Model: "qwen-122b", Score: &sc, DecidedAt: now.AddDate(0, 0, -2), RefPrice: &px, RetT1: &r1, RetT5: &r5, Status: "done"},
			{ID: 2, DecisionID: did2, Symbol: "300750.SZ", Model: "qwen-122b", Score: &sc, DecidedAt: now.AddDate(0, 0, -1), RefPrice: &px, RetT1: &r1, RetT5: &r5, Status: "done"},
		},
		paperEq: eq,
		signals: map[string][]ArenaSignalRecord{
			stratName: {{SignalID: 501, DecisionID: &did1, Symbol: "600519.SH", Side: "buy", Time: now, Score: &sc, EntryPrice: &px, Reason: "首板放量"}},
		},
		configVals: map[string]string{},
	}

	uc := NewUsecase(repo, nil, nil, Settings{PaperDays: 20, PaperMaxDrawdown: 0.10, MinTrades: 30, MaxDrawdown: 0.20, MinProfitFactor: 1.2, MinSharpe: 0.5}, nil, nil)
	uc.now = func() time.Time { return now }

	board, err := uc.ArenaLeaderboard(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if board.RequiredDays != 20 || board.PaperDays != 12 || len(board.Entries) == 0 {
		t.Fatalf("unexpected board: %+v", board)
	}

	// Verify 20-day SIM admission progress & click-through decision_id on model entry.
	var foundModel bool
	for _, e := range board.Entries {
		if e.ID == "model:qwen-122b" {
			foundModel = true
			if e.LatestDecisionID == nil || *e.LatestDecisionID != did2 {
				t.Fatalf("expected latest_decision_id=%d, got %v", did2, e.LatestDecisionID)
			}
			if e.SimAdmission.CompletedDays != 2 || e.SimAdmission.RequiredDays != 20 || e.SimAdmission.ProgressPct != 10.0 {
				t.Fatalf("unexpected model sim progress: %+v", e.SimAdmission)
			}
		}
	}
	if !foundModel {
		t.Fatal("model:qwen-122b missing from leaderboard")
	}

	// Level-2 drill-down on model:qwen-122b
	detail, err := uc.ArenaEntryDetail(context.Background(), "model:qwen-122b", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Records) != 2 || detail.Records[0].DecisionID == nil || *detail.Records[0].DecisionID != did2 {
		t.Fatalf("unexpected model drill-down records: %+v", detail.Records)
	}

	// Level-2 drill-down on registered strategy
	sDetail, err := uc.ArenaEntryDetail(context.Background(), "strategy:"+stratName, 10)
	if err != nil {
		t.Fatal(err)
	}
	if sDetail.Entry.SimAdmission.CompletedDays != 0 || sDetail.Entry.SimAdmission.ProgressPct != 0 || sDetail.Entry.SimAdmission.Ready {
		t.Fatalf("unexpected strategy sim progress: %+v", sDetail.Entry.SimAdmission)
	}
	if len(sDetail.AdmissionItems) == 0 || len(sDetail.Records) != 1 || sDetail.Records[0].DecisionID == nil || *sDetail.Records[0].DecisionID != did1 {
		t.Fatalf("unexpected strategy drill-down: %+v", sDetail)
	}
}

func TestArenaModelDrillDownUsesLeaderboardGroups(t *testing.T) {
	ctx := context.Background()
	day := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	gain, loss := 0.01, -0.02
	repo := &stubArenaRepo{shadows: []Shadow{
		{DecisionID: 1, Model: "", DecidedAt: day, RetT1: &gain},
		{DecisionID: 2, Model: " alpha ", DecidedAt: day, RetT1: &loss},
		{DecisionID: 3, Model: "\t　 ", DecidedAt: day.AddDate(0, 0, 1), RetT1: &gain},
		{DecisionID: 4, Model: "alpha", DecidedAt: day.AddDate(0, 0, 1), RetT1: &loss},
	}}
	uc := NewUsecase(repo, nil, nil, Settings{PaperDays: 20}, nil, nil)
	board, err := uc.ArenaLeaderboard(ctx, "model")
	if err != nil {
		t.Fatal(err)
	}
	if len(board.Entries) != 2 {
		t.Fatalf("unexpected model groups: %+v", board.Entries)
	}
	for _, e := range board.Entries {
		wantID, wantReturn := 3, 0.0201
		switch e.ID {
		case "model:unknown_model":
		case "model:alpha":
			wantID, wantReturn = 4, -0.0396
		default:
			t.Fatalf("unexpected model id %q", e.ID)
		}
		d, err := uc.ArenaEntryDetail(ctx, e.ID, 1)
		if err != nil {
			t.Fatalf("%s: %v", e.ID, err)
		}
		if d.Entry.ID != e.ID || d.Entry.TradeCount != 2 || d.Entry.SimAdmission.CompletedDays != 2 ||
			len(d.Records) != 1 || d.Records[0].DecisionID == nil || *d.Records[0].DecisionID != wantID {
			t.Fatalf("%s: incorrect group or record limit: %+v", e.ID, d)
		}
		if len(d.Curve) != 2 || d.Curve[1].CumReturn != wantReturn ||
			e.TotalReturn == nil || math.Abs(*e.TotalReturn-wantReturn) > 1e-9 {
			t.Fatalf("%s: unexpected returns: %+v", e.ID, d.Curve)
		}
	}
	if _, err := uc.ArenaEntryDetail(ctx, "model:missing", 30); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing model returned %v", err)
	}
}

func TestWhatIfStressTestAndLimitDownTrap(t *testing.T) {
	now := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)
	eq := 200000.0
	uc := NewUsecase(&stubArenaRepo{}, nil, nil, Settings{Book: "paper"}, nil, nil)
	uc.now = func() time.Time { return now }

	res, err := uc.RunWhatIf(context.Background(), WhatIfRequest{
		ScenarioName: "geopolitical_oil_spike",
		TotalEquity:  &eq,
		Positions: []WhatIfPosition{
			{Symbol: "600028.SH", Name: "中国石化", Sector: "石油能源", Quantity: 10000, Price: 6.0},
			{Symbol: "601111.SH", Name: "中国国航", Sector: "航空", Quantity: 5000, Price: 8.0},
			{Symbol: "688981.SH", Name: "中芯国际", Sector: "半导体", Quantity: 1000, Price: 80.0},
		},
		Shocks: WhatIfShocks{
			IndexPct:         -0.06,
			CrudeOilPct:      0.12,
			USDCNHPct:        0.02,
			VIXDelta:         10.0,
			RateBps:          30,
			LiquidityHaircut: 0.01,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Degraded || res.PositionsCount != 3 || res.PortfolioDrawdownPct == nil {
		t.Fatalf("unexpected what-if result: %+v", res)
	}
	// Aviation stock with 10% limit should hit limit-down lock under -6% index + 12% oil + 2% FX + 1% haircut.
	var aviationLocked bool
	var energyRet, aviationRet float64
	for _, p := range res.Positions {
		if p.Symbol == "601111.SH" {
			aviationLocked = p.LimitDownLocked
			aviationRet = p.EstimatedReturnPct
		}
		if p.Symbol == "600028.SH" {
			energyRet = p.EstimatedReturnPct
		}
	}
	if !aviationLocked || aviationRet != -0.10 {
		t.Fatalf("expected aviation limit-down lock at -10%%, got locked=%v ret=%f", aviationLocked, aviationRet)
	}
	if energyRet <= aviationRet {
		t.Fatalf("energy (%f) should outperform aviation (%f) on oil spike", energyRet, aviationRet)
	}
	if res.SuggestedR17Tier == "normal" {
		t.Fatalf("expected elevated R17 tier on severe shock, got %s", res.SuggestedR17Tier)
	}

	// Verify JSON serialization works cleanly without NaN/Inf.
	if _, err := json.Marshal(res); err != nil {
		t.Fatal(err)
	}
}

func TestArenaLeaderboardPerStrategyIsolation(t *testing.T) {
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

	// Strategy A has 5 distinct days of realized signal PnL; Strategy B has 0 signals;
	// global paperEq has 15 days. Neither A nor B should share identical curves!
	globalEq := make([]backtest.EquityPoint, 15)
	for i := 0; i < 15; i++ {
		globalEq[i] = backtest.EquityPoint{Day: now.AddDate(0, 0, -15+i), Equity: 100_000 * (1 + 0.005*float64(i))}
	}
	p1, p2, p3, p4, p5 := 0.02, -0.01, 0.03, 0.015, 0.01
	sigsA := []ArenaSignalRecord{
		{SignalID: 1, Symbol: "600519.SH", Side: "buy", Time: now.AddDate(0, 0, -5), PnlPct: &p1},
		{SignalID: 2, Symbol: "600519.SH", Side: "buy", Time: now.AddDate(0, 0, -4), PnlPct: &p2},
		{SignalID: 3, Symbol: "600519.SH", Side: "buy", Time: now.AddDate(0, 0, -3), PnlPct: &p3},
		{SignalID: 4, Symbol: "600519.SH", Side: "buy", Time: now.AddDate(0, 0, -2), PnlPct: &p4},
		{SignalID: 5, Symbol: "600519.SH", Side: "buy", Time: now.AddDate(0, 0, -1), PnlPct: &p5},
	}
	repo := &stubArenaRepo{
		tasks: map[string]*Task{
			sA: {ID: 1, Kind: KindSingle, Strategy: sA, Summary: &Summary{TotalReturn: 0.2, AnnualReturn: 0.3, MaxDrawdown: 0.05, Sharpe: 1.5, Rounds: 40}},
			sB: {ID: 2, Kind: KindSingle, Strategy: sB, Summary: &Summary{TotalReturn: 0.1, AnnualReturn: 0.2, MaxDrawdown: 0.08, Sharpe: 1.1, Rounds: 35}},
		},
		paperEq:    globalEq,
		signals:    map[string][]ArenaSignalRecord{sA: sigsA},
		configVals: map[string]string{},
	}
	uc := NewUsecase(repo, nil, nil, Settings{PaperDays: 20, PaperMaxDrawdown: 0.10}, nil, nil)
	uc.now = func() time.Time { return now }

	board, err := uc.ArenaLeaderboard(context.Background(), "strategy")
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]ArenaEntry{}
	for _, e := range board.Entries {
		byID[e.ID] = e
	}
	eA, eB := byID["strategy:"+sA], byID["strategy:"+sB]
	if eA.SimAdmission.CompletedDays != 3 || eA.SimAdmission.ProgressPct != 15.0 {
		t.Fatalf("strategy A should derive 3 open trading days (15%%), got %+v", eA.SimAdmission)
	}
	if eB.SimAdmission.CompletedDays != 0 || eB.SimAdmission.Stage != "S1_BACKTEST_ONLY" {
		t.Fatalf("strategy B with 0 signals must NOT borrow global 15d paper curve, got %+v", eB.SimAdmission)
	}

	detailA, err := uc.ArenaEntryDetail(context.Background(), "strategy:"+sA, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(detailA.Curve) != 3 {
		t.Fatalf("expected 3-point isolated curve for strategy A, got %d", len(detailA.Curve))
	}
}

func TestSignalEquityTreatsPnlAsPercent(t *testing.T) {
	day := time.Date(2026, 12, 21, 15, 0, 0, 0, time.UTC)
	a, b := 3.2, -1.2
	eq := buildStrategySignalEquity([]ArenaSignalRecord{{Time: day, PnlPct: &a}, {Time: day.AddDate(0, 0, 1), PnlPct: &b}})
	if len(eq) != 2 || math.Abs(eq[0].Equity-103_200) > 0.01 || math.Abs(eq[1].Equity-101_961.6) > 0.01 {
		t.Fatalf("equity = %+v, want 103200 then 101961.60", eq)
	}
}

func TestModelArenaTotalMatchesItsCurve(t *testing.T) {
	day := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	r := 0.02
	var rows []Shadow
	for i := 0; i < 10; i++ { // 同一天 10 个信号，各 +2%
		rows = append(rows, Shadow{DecisionID: i + 1, DecidedAt: day, RetT1: &r})
	}
	e, curve := buildModelArenaEntry("m", rows, 20), buildModelCurve(rows)
	if math.Abs(*e.TotalReturn-0.02) > 1e-9 || math.Abs(curve[len(curve)-1].CumReturn-*e.TotalReturn) > 1e-6 {
		t.Fatalf("same-day signals must not compound: total=%v curve=%v", *e.TotalReturn, curve)
	}
}
