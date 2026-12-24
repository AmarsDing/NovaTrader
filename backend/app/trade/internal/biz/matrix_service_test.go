package biz

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"

	"server/pkg/allocation"
	"server/pkg/risk"
	"server/pkg/tradecal"
)

type stubPortfolioReader struct {
	mu   sync.RWMutex
	snap PortfolioSnapshot
	err  error
}

func (r *stubPortfolioReader) ReadPortfolio(_ context.Context, _ string) (PortfolioSnapshot, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.snap, r.err
}

func TestMatrixService_EndToEndWorkflow(t *testing.T) {
	eq := 1_000_000.0
	cash := 200_000.0
	macro := 0.85
	conn := true
	reader := &stubPortfolioReader{
		snap: PortfolioSnapshot{
			Account:         "SIM",
			Equity:          &eq,
			Cash:            &cash,
			MacroMaxPos:     &macro,
			BrokerChannel:   "sim",
			BrokerConnected: &conn,
			Positions: []Position{
				{Book: BookPaper, Symbol: "600519.SH", Quantity: 2000, Available: 1500, AvgCost: 100, LastPrice: 105},
			},
		},
	}

	curTime := time.Date(2026, 12, 24, 10, 30, 0, 0, tradecal.Shanghai())
	var timeMu sync.RWMutex
	svc := NewMatrixService(reader, func() time.Time {
		timeMu.RLock()
		defer timeMu.RUnlock()
		return curTime
	})

	ctx := context.Background()

	// 1) Initial GET matrix
	m1, err := svc.GetMatrix(ctx, MatrixQuery{Account: "SIM", RegimeStage: "warm"})
	if err != nil {
		t.Fatalf("GetMatrix: %v", err)
	}
	if m1.DataStatus != "verified" || m1.Budget.EffectiveRiskCap != 0.85 {
		t.Fatalf("unexpected matrix snapshot: %+v", m1)
	}
	if m1.ActiveAllocation != nil {
		t.Fatalf("expected nil ActiveAllocation before first rebalance")
	}

	// 2) Weekly Rebalance Weights persisted into ActiveAllocation
	reb, err := svc.RebalanceWeights(ctx, allocation.RebalanceInput{
		Strategies: []allocation.StrategyMetrics{
			{StrategyID: "core_mf", Layer: allocation.LayerCoreMultiFactor, Active: true, AnnualizedVol: f64p(0.12), Calmar60D: f64p(2.0), MeanPairwiseCorr: f64p(0.15)},
			{StrategyID: "sat_short", Layer: allocation.LayerSatelliteShort, Active: true, AnnualizedVol: f64p(0.22), Calmar60D: f64p(1.8), MeanPairwiseCorr: f64p(0.10)},
			{StrategyID: "etf_rot", Layer: allocation.LayerETFRotation, Active: true, AnnualizedVol: f64p(0.10), Calmar60D: f64p(1.5), MeanPairwiseCorr: f64p(0.05)},
			{StrategyID: "core_rev", Layer: allocation.LayerCoreMultiFactor, Active: true, AnnualizedVol: f64p(0.14), Calmar60D: f64p(1.4), MeanPairwiseCorr: f64p(0.20)},
		},
	})
	if err != nil {
		t.Fatalf("RebalanceWeights: %v", err)
	}
	if math.Abs(reb.TotalAllocatedWeight-1.0) > 1e-5 {
		t.Fatalf("rebalance weights must sum to 1.0, got %.6f", reb.TotalAllocatedWeight)
	}
	m2, err := svc.GetMatrix(ctx, MatrixQuery{Account: "SIM"})
	if err != nil {
		t.Fatalf("GetMatrix after rebalance: %v", err)
	}
	if m2.ActiveAllocation == nil || len(m2.ActiveAllocation.Weights) != 4 {
		t.Fatalf("expected ActiveAllocation reflected in matrix snapshot: %+v", m2.ActiveAllocation)
	}

	// 3) ETF Rotation: before market feed -> awaiting_market_data; after feed -> verified
	etf0 := svc.GetETFRotation(ctx)
	if etf0.Evaluated || etf0.DataStatus != "awaiting_market_data" || len(etf0.Universe) != 9 {
		t.Fatalf("unexpected initial ETF rotation view: %+v", etf0)
	}
	closesUp := make([]float64, 21)
	closesDown := make([]float64, 21)
	for i := range closesUp {
		closesUp[i] = 10.0 * math.Exp(0.002*float64(i))
		closesDown[i] = 10.0 * math.Exp(-0.003*float64(i))
	}
	svc.EvaluateETFRotation(ctx, allocation.ETFRotationInput{
		Market: map[string]allocation.ETFMarketInput{
			"510300.SH": {Symbol: "510300.SH", Closes: closesDown},
			"510500.SH": {Symbol: "510500.SH", Closes: closesDown},
			"512100.SH": {Symbol: "512100.SH", Closes: closesDown},
			"159915.SZ": {Symbol: "159915.SZ", Closes: closesDown},
			"512890.SH": {Symbol: "512890.SH", Closes: closesDown},
			"513100.SH": {Symbol: "513100.SH", Closes: closesDown},
			"513180.SH": {Symbol: "513180.SH", Closes: closesDown},
			"518880.SH": {Symbol: "518880.SH", Closes: closesUp},
			"511090.SH": {Symbol: "511090.SH", Closes: closesUp},
		},
	})
	etf1 := svc.GetETFRotation(ctx)
	if !etf1.Evaluated || etf1.DataStatus != "verified" || etf1.Result == nil || !etf1.Result.DefenseMode {
		t.Fatalf("expected verified defense ETF rotation result: %+v", etf1)
	}

	// 4) T+0 Status + 14:40 Mandatory Flat Close
	svc.UpdateT0MarketMetrics(allocation.T0EligibilityInput{
		Symbol:    "600519.SH",
		AvgAmp20D: f64p(0.04),
		ADV20D:    f64p(8e8),
		LastPrice: f64p(105.0),
		LimitUp:   f64p(115.0),
		LimitDown: f64p(95.0),
	})
	if _, err := svc.RecordT0Execution("600519.SH", allocation.T0ActionReverseTSell, 500, 106.0, 105.0); err != nil {
		t.Fatalf("RecordT0Execution: %v", err)
	}
	t0Morning := svc.GetT0Status(ctx, "SIM")
	if t0Morning.ForceFlatActive || t0Morning.EligibleCount != 1 || t0Morning.OpenLegsCount != 1 {
		t.Fatalf("unexpected morning T0 status: %+v", t0Morning)
	}

	timeMu.Lock()
	curTime = time.Date(2026, 12, 24, 14, 41, 0, 0, tradecal.Shanghai())
	timeMu.Unlock()
	t0Flat := svc.GetT0Status(ctx, "SIM")
	if !t0Flat.ForceFlatActive || len(t0Flat.MandatoryFlatSignals) != 1 || t0Flat.MandatoryFlatSignals[0].Action != allocation.T0ActionForceFlatBuy {
		t.Fatalf("expected mandatory flat buy at 14:41, got %+v", t0Flat)
	}

	// 5) Playbooks integrate crisis + live broker OpenHalted
	reader.mu.Lock()
	reader.snap.OpenHalted = true
	reader.snap.HaltReason = "ghost order mismatch"
	reader.mu.Unlock()
	svc.UpdatePlaybookContext(&risk.CrisisMetrics{LimitDownCount: ip(65)}, nil, nil)

	pb := svc.GetPlaybooks(ctx, "SIM")
	if pb.TriggeredCount != 2 || !pb.HaltNewOpens || pb.EffectivePosCap != 0.60 {
		t.Fatalf("expected PB5(Lv1) + PB6 triggered, got %+v", pb)
	}

	// 6) Concurrent -race test across all MatrixService methods
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = svc.GetMatrix(ctx, MatrixQuery{Account: "SIM"})
			_ = svc.GetETFRotation(ctx)
			_ = svc.GetT0Status(ctx, "SIM")
			_ = svc.GetPlaybooks(ctx, "SIM")
		}()
	}
	wg.Wait()
}

func TestMatrixService_NilReaderDataDiscipline(t *testing.T) {
	svc := NewMatrixService(nil, nil)
	m, err := svc.GetMatrix(context.Background(), MatrixQuery{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if m.DataStatus != "partial_unverified" || m.Budget.TotalEquity != nil {
		t.Fatalf("nil reader must never fabricate 0 equity: %+v", m)
	}
}

type multiAccountReader struct {
	mu    sync.RWMutex
	snaps map[string]PortfolioSnapshot
}

func (r *multiAccountReader) ReadPortfolio(_ context.Context, account string) (PortfolioSnapshot, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if s, ok := r.snaps[account]; ok {
		return s, nil
	}
	return PortfolioSnapshot{Account: account}, nil
}

func TestMatrixService_SIMLiveStrictIsolationAndCrisisBudgetFolding(t *testing.T) {
	simEq, simCash := 1_000_000.0, 200_000.0
	liveEq, liveCash := 500_000.0, 100_000.0
	simConn, liveConn := true, false

	reader := &multiAccountReader{
		snaps: map[string]PortfolioSnapshot{
			"SIM": {
				Account:         "SIM",
				Equity:          &simEq,
				Cash:            &simCash,
				BrokerChannel:   "sim",
				BrokerConnected: &simConn,
				Positions:       []Position{{Book: BookPaper, Symbol: "600519.SH", Quantity: 2000, Available: 2000, LastPrice: 100}},
			},
			"LIVE": {
				Account:         "LIVE",
				Equity:          &liveEq,
				Cash:            &liveCash,
				OpenHalted:      true,
				HaltReason:      "qmt disconnected",
				BrokerChannel:   "qmt",
				BrokerConnected: &liveConn,
				Positions:       []Position{{Book: BookLive, Symbol: "000001.SZ", Quantity: 1000, Available: 1000, LastPrice: 10}},
			},
		},
	}

	at1441 := time.Date(2026, 12, 24, 14, 41, 0, 0, tradecal.Shanghai())
	svc := NewMatrixService(reader, func() time.Time { return at1441 })
	ctx := context.Background()

	// 1) Record a SIM T+0 open leg -> must NOT leak into LIVE GetT0Status or MandatoryFlatSignals
	if _, err := svc.RecordT0ExecutionFor("SIM", "600519.SH", allocation.T0ActionReverseTSell, 500, 101.0, 100.0); err != nil {
		t.Fatalf("RecordT0ExecutionFor SIM: %v", err)
	}
	simT0 := svc.GetT0Status(ctx, "SIM")
	liveT0 := svc.GetT0Status(ctx, "LIVE")
	if simT0.OpenLegsCount != 1 || len(simT0.MandatoryFlatSignals) != 1 {
		t.Fatalf("SIM expected 1 open leg and 1 mandatory flat signal, got %+v", simT0)
	}
	if liveT0.OpenLegsCount != 0 || len(liveT0.MandatoryFlatSignals) != 0 {
		t.Fatalf("SIM T+0 open leg leaked into LIVE: %+v", liveT0)
	}

	// 2) Alternating GetPlaybooks(LIVE) and GetPlaybooks(SIM) must NEVER flap PB6 or inflate TriggerCount!
	for i := 0; i < 6; i++ {
		pbLive := svc.GetPlaybooks(ctx, "LIVE")
		pbSim := svc.GetPlaybooks(ctx, "SIM")
		if pbLive.TriggeredCount != 1 || !pbLive.HaltNewOpens {
			t.Fatalf("iter %d: LIVE expected PB6 triggered, got %+v", i, pbLive)
		}
		if pbSim.TriggeredCount != 0 || pbSim.HaltNewOpens {
			t.Fatalf("iter %d: SIM must stay clean standby, got %+v", i, pbSim)
		}
	}
	pbLiveFinal := svc.GetPlaybooks(ctx, "LIVE")
	pb6 := findPlaybook(t, pbLiveFinal, Playbook6_BrokerDisconnectGhostOrder)
	if pb6.TriggerCount != 1 || len(pbLiveFinal.AuditLogs) != 1 {
		t.Fatalf("alternating SIM/LIVE polls flapped PB6! triggerCount=%d auditLogs=%d", pb6.TriggerCount, len(pbLiveFinal.AuditLogs))
	}

	// 3) Active PB5 crisis tier/cap folds into GetMatrix Budget.EffectiveRiskCap (even when query CrisisTier=0)
	svc.UpdatePlaybookContextFor("SIM", &risk.CrisisMetrics{
		LimitDownCount:        ip(65),
		MicroVsCSI300Excess3D: f64p(-0.075), // 2 triggers -> R17 Lv2 (cap 0.40)
	}, nil, nil)

	matSim, err := svc.GetMatrix(ctx, MatrixQuery{Account: "SIM", CrisisTier: 0})
	if err != nil {
		t.Fatalf("GetMatrix SIM: %v", err)
	}
	if matSim.PlaybookPosture.ActiveCrisisTier != 2 || matSim.PlaybookPosture.EffectivePosCap != 0.40 {
		t.Fatalf("expected SIM PB5 Lv2 / 0.40, got %+v", matSim.PlaybookPosture)
	}
	if matSim.Budget.CrisisTier != 2 || matSim.Budget.EffectiveRiskCap != 0.40 {
		t.Fatalf("GetMatrix must fold PB5 Lv2 into Budget: got tier=%d cap=%.2f", matSim.Budget.CrisisTier, matSim.Budget.EffectiveRiskCap)
	}
	// Verify LIVE was unaffected by SIM's crisis context update
	matLive, err := svc.GetMatrix(ctx, MatrixQuery{Account: "LIVE", CrisisTier: 0})
	if err != nil {
		t.Fatalf("GetMatrix LIVE: %v", err)
	}
	if matLive.PlaybookPosture.ActiveCrisisTier != 0 || matLive.Budget.CrisisTier != 0 {
		t.Fatalf("SIM crisis context leaked into LIVE: %+v", matLive.PlaybookPosture)
	}
}
