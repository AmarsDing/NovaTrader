package biz

import (
	"context"
	"encoding/json"
	"math"
	"sync"
	"testing"
	"time"

	"server/pkg/backtest"
	"server/pkg/brokerif"
	"server/pkg/brokerif/sim"
)

func TestTCALiquidityBucketingAnd4WayISCalibration(t *testing.T) {
	now := time.Date(2026, 12, 24, 15, 30, 0, 0, time.UTC)
	barVolSmall := int64(20_000)
	barVolMed := int64(80_000)
	barVolLarge := int64(300_000)

	fills := []TCAFillRecord{
		// Bucket 1: ADV < 2亿 (thin liquidity, heavy slippage ~4-5 ticks, partial fills)
		{Symbol: "300101.SZ", Side: "buy", Source: "live", TargetQty: 2000, FilledQty: 1400, DecisionPrice: 10.00, ArrivalPrice: 10.02, AvgExecPrice: 10.06, ClosePrice: 10.12, ExplicitFees: 5.0, ADVYuan: fp(1.2e8), BarVolume: &barVolSmall},
		{Symbol: "300102.SZ", Side: "buy", Source: "live", TargetQty: 2000, FilledQty: 1200, DecisionPrice: 10.00, ArrivalPrice: 10.01, AvgExecPrice: 10.06, ClosePrice: 10.15, ExplicitFees: 5.0, ADVYuan: fp(0.8e8), BarVolume: &barVolSmall},
		{Symbol: "300103.SZ", Side: "sell", Source: "live", TargetQty: 2000, FilledQty: 1500, DecisionPrice: 10.00, ArrivalPrice: 9.98, AvgExecPrice: 9.94, ClosePrice: 9.85, ExplicitFees: 15.0, ADVYuan: fp(1.5e8), BarVolume: &barVolSmall},

		// Bucket 2: 2-10亿 (moderate liquidity, ~2 ticks slippage, good fill rate)
		{Symbol: "002001.SZ", Side: "buy", Source: "live", TargetQty: 3000, FilledQty: 3000, DecisionPrice: 20.00, ArrivalPrice: 20.01, AvgExecPrice: 20.03, ClosePrice: 20.10, ExplicitFees: 12.0, ADVYuan: fp(4.5e8), BarVolume: &barVolMed},
		{Symbol: "002002.SZ", Side: "buy", Source: "live", TargetQty: 3000, FilledQty: 2800, DecisionPrice: 20.00, ArrivalPrice: 20.01, AvgExecPrice: 20.03, ClosePrice: 20.08, ExplicitFees: 12.0, ADVYuan: fp(6.0e8), BarVolume: &barVolMed},
		{Symbol: "002003.SZ", Side: "sell", Source: "live", TargetQty: 3000, FilledQty: 3000, DecisionPrice: 20.00, ArrivalPrice: 19.99, AvgExecPrice: 19.97, ClosePrice: 19.90, ExplicitFees: 40.0, ADVYuan: fp(9.5e8), BarVolume: &barVolMed},

		// Bucket 3: > 10亿 (deep liquidity, ~1 tick slippage, 100% fill)
		{Symbol: "600519.SH", Side: "buy", Source: "live", TargetQty: 5000, FilledQty: 5000, DecisionPrice: 50.00, ArrivalPrice: 50.00, AvgExecPrice: 50.01, ClosePrice: 50.20, ExplicitFees: 50.0, ADVYuan: fp(35e8), BarVolume: &barVolLarge},
		{Symbol: "601318.SH", Side: "buy", Source: "live", TargetQty: 5000, FilledQty: 5000, DecisionPrice: 50.00, ArrivalPrice: 50.01, AvgExecPrice: 50.02, ClosePrice: 50.15, ExplicitFees: 50.0, ADVYuan: fp(28e8), BarVolume: &barVolLarge},
		{Symbol: "300750.SZ", Side: "sell", Source: "live", TargetQty: 5000, FilledQty: 5000, DecisionPrice: 50.00, ArrivalPrice: 50.00, AvgExecPrice: 49.99, ClosePrice: 49.80, ExplicitFees: 175.0, ADVYuan: fp(42e8), BarVolume: &barVolLarge},

		// Missing ADV fill: must go to adv_unknown, NEVER adv_lt_2e8!
		{Symbol: "688001.SH", Side: "buy", Source: "live", TargetQty: 1000, FilledQty: 1000, DecisionPrice: 30.00, ArrivalPrice: 30.01, AvgExecPrice: 30.03, ClosePrice: 30.05, ExplicitFees: 10.0, ADVYuan: nil},
	}

	rep, err := CalibrateTCA(TCACalibrationRequest{
		Strategy: "leader_relay",
		Source:   "live",
		Fills:    fills,
	}, now)
	if err != nil {
		t.Fatalf("CalibrateTCA err: %v", err)
	}
	if rep.Degraded {
		t.Fatalf("expected non-degraded report")
	}
	if rep.DelayBps == nil || rep.SlippageBps == nil || rep.OpportunityBps == nil || rep.FeesBps == nil || rep.TotalISBps == nil {
		t.Fatalf("expected all 4-way IS bps populated: %+v", rep)
	}
	// Exact additive conservation: delay + slippage + opportunity + fees == total
	sumBps := *rep.DelayBps + *rep.SlippageBps + *rep.OpportunityBps + *rep.FeesBps
	if math.Abs(sumBps-*rep.TotalISBps) > 1e-6 {
		t.Fatalf("4-way IS components do not sum to TotalISBps: %.6f vs %.6f", sumBps, *rep.TotalISBps)
	}

	// Verify 4 buckets (3 standard + adv_unknown because 1 fill had nil ADV)
	if len(rep.Buckets) != 4 {
		t.Fatalf("expected 4 liquidity buckets including adv_unknown, got %d", len(rep.Buckets))
	}

	smallRec := rep.MatchRuleByBucket[LiquidityBucketSmall]
	medRec := rep.MatchRuleByBucket[LiquidityBucketMedium]
	largeRec := rep.MatchRuleByBucket[LiquidityBucketLarge]
	unkRec := rep.MatchRuleByBucket[LiquidityBucketUnknown]

	if !smallRec.Calibrated || !medRec.Calibrated || !largeRec.Calibrated {
		t.Fatalf("expected all 3 ADV buckets calibrated: small=%+v med=%+v large=%+v", smallRec, medRec, largeRec)
	}
	if unkRec.Calibrated || unkRec.Confidence != "insufficient_samples" {
		t.Fatalf("expected adv_unknown (1 fill) uncalibrated, got %+v", unkRec)
	}

	// Small-cap illiquid bucket MUST recommend higher slippage ticks and tighter volume cap than large-cap!
	if smallRec.RecommendedSlippageTicks <= largeRec.RecommendedSlippageTicks {
		t.Fatalf("expected small ADV slippage ticks (%d) > large ADV (%d)", smallRec.RecommendedSlippageTicks, largeRec.RecommendedSlippageTicks)
	}
	if smallRec.RecommendedVolumeCap >= largeRec.RecommendedVolumeCap {
		t.Fatalf("expected small ADV volume cap (%.4f) < large ADV (%.4f)", smallRec.RecommendedVolumeCap, largeRec.RecommendedVolumeCap)
	}
	if smallRec.RecommendedLimitFill != sim.LimitFillNever {
		t.Fatalf("expected illiquid bucket limit_fill=never, got %s", smallRec.RecommendedLimitFill)
	}

	// Verify calibrated sim.MatchRule plugs directly into pkg/brokerif/sim.Match without error
	fill := sim.Match("600519.SH", brokerif.Buy, 1000, 0, 0, sim.Quote{
		Open: 50.00, High: 50.50, Low: 49.80, Volume: 100_000, LimitUp: 55.00, LimitDown: 45.00,
	}, largeRec.MatchRule)
	if fill.Qty != 1000 || fill.Price <= 50.00 {
		t.Fatalf("calibrated MatchRule produced unexpected sim.Match fill: %+v", fill)
	}
}

func TestTCAMFEMAEExitEfficiencyAndDiagnosticTag(t *testing.T) {
	now := time.Date(2026, 12, 24, 15, 30, 0, 0, time.UTC)

	// High MFE (~8%) but realized gain only ~2% => ExitEfficiency = 25% (< 40%) -> MUST emit "退出过早/回吐过重"
	lowEffRep, err := CalibrateTCA(TCACalibrationRequest{
		Strategy: "firstboard",
		Excursions: []TCAExcursionInput{
			{RoundID: 1, Symbol: "600519.SH", EntryPrice: 100, ExitPrice: 102.0, MaxHigh: 108.0, MinLow: 99.0, ADVYuan: fp(20e8)},
			{RoundID: 2, Symbol: "000001.SZ", EntryPrice: 10, ExitPrice: 10.25, MaxHigh: 10.90, MinLow: 9.85, ADVYuan: fp(5e8)},
			{RoundID: 3, Symbol: "300750.SZ", EntryPrice: 50, ExitPrice: 51.0, MaxHigh: 54.0, MinLow: 49.0, ADVYuan: fp(15e8)},
		},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if lowEffRep.Excursion.AvgMFE == nil || *lowEffRep.Excursion.AvgMFE < 0.08 {
		t.Fatalf("expected AvgMFE >= 0.08, got %v", lowEffRep.Excursion.AvgMFE)
	}
	if lowEffRep.Excursion.AvgExitEfficiency == nil || *lowEffRep.Excursion.AvgExitEfficiency >= 0.40 {
		t.Fatalf("expected AvgExitEfficiency < 0.40, got %v", lowEffRep.Excursion.AvgExitEfficiency)
	}
	foundTag := false
	for _, tag := range lowEffRep.DiagnosticTags {
		if tag == ExitDiagEarlyOrGiveback {
			foundTag = true
			break
		}
	}
	if !foundTag {
		t.Fatalf("expected diagnostic tag %q, got %v", ExitDiagEarlyOrGiveback, lowEffRep.DiagnosticTags)
	}

	// Good exit efficiency (~75%) must NOT emit "退出过早/回吐过重"
	goodEffRep, err := CalibrateTCA(TCACalibrationRequest{
		Strategy: "firstboard",
		Excursions: []TCAExcursionInput{
			{RoundID: 1, Symbol: "600519.SH", EntryPrice: 100, ExitPrice: 106.5, MaxHigh: 108.0, MinLow: 99.0},
			{RoundID: 2, Symbol: "000001.SZ", EntryPrice: 10, ExitPrice: 10.70, MaxHigh: 10.90, MinLow: 9.90},
		},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range goodEffRep.DiagnosticTags {
		if tag == ExitDiagEarlyOrGiveback {
			t.Fatalf("did not expect %q when exit efficiency is high (%v)", ExitDiagEarlyOrGiveback, *goodEffRep.Excursion.AvgExitEfficiency)
		}
	}

	// PnL-basis excursion + missing/zero MFE & missing MAEPnL ("没取到 != 0")
	pnlRep, err := CalibrateTCA(TCACalibrationRequest{
		Excursions: []TCAExcursionInput{
			{RoundID: 10, Symbol: "600000.SH", RealizedPnL: fp(1200), MFEPnL: fp(6000), MAEPnL: fp(-500)}, // 20% eff
			{RoundID: 11, Symbol: "600001.SH", RealizedPnL: fp(-800), MFEPnL: fp(0), MAEPnL: nil},        // MFE==0 & nil MAE
		},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if pnlRep.Excursion.PerTrade[1].ExitEfficiency != nil {
		t.Fatalf("expected nil exit efficiency when MFE == 0, got %v", *pnlRep.Excursion.PerTrade[1].ExitEfficiency)
	}
	if pnlRep.Excursion.PerTrade[1].MAE != nil {
		t.Fatalf("expected nil MAE when MAEPnL is nil, got %v", *pnlRep.Excursion.PerTrade[1].MAE)
	}
	// AvgMAE must NOT be diluted by 0.0 from the nil-MAE trade; must equal -500 exactly.
	if pnlRep.Excursion.AvgMAE == nil || math.Abs(*pnlRep.Excursion.AvgMAE-(-500.0)) > 1e-6 {
		t.Fatalf("expected AvgMAE -500 (undiluted by nil), got %v", pnlRep.Excursion.AvgMAE)
	}
	if pnlRep.Excursion.AvgExitEfficiency == nil || math.Abs(*pnlRep.Excursion.AvgExitEfficiency-0.20) > 1e-6 {
		t.Fatalf("expected AvgExitEfficiency 0.20, got %v", pnlRep.Excursion.AvgExitEfficiency)
	}

	// All MAEPnL nil -> AvgMAE, MedianMAE, EdgeRatio MUST all be nil (never fabricated 0.0)
	allNilMAERep, err := CalibrateTCA(TCACalibrationRequest{
		Excursions: []TCAExcursionInput{
			{RoundID: 12, Symbol: "600000.SH", RealizedPnL: fp(1500), MFEPnL: fp(5000), MAEPnL: nil},
		},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if allNilMAERep.Excursion.AvgMAE != nil || allNilMAERep.Excursion.MedianMAE != nil || allNilMAERep.Excursion.EdgeRatio != nil {
		t.Fatalf("expected nil AvgMAE/MedianMAE/EdgeRatio when all MAEPnL missing, got %+v", allNilMAERep.Excursion)
	}

	// Mixing return-basis and pnl-basis excursions in one batch MUST return ErrBadRequest
	_, mixErr := CalibrateTCA(TCACalibrationRequest{
		Excursions: []TCAExcursionInput{
			{RoundID: 1, Symbol: "600519.SH", EntryPrice: 100, ExitPrice: 104, MaxHigh: 108, MinLow: 98},
			{RoundID: 2, Symbol: "600000.SH", RealizedPnL: fp(1200), MFEPnL: fp(6000), MAEPnL: fp(-500)},
		},
	}, now)
	if mixErr == nil {
		t.Fatalf("expected ErrBadRequest when mixing return-basis and pnl-basis excursions")
	}

	// Empty input -> degraded and all pointers nil
	emptyRep, err := CalibrateTCA(TCACalibrationRequest{}, now)
	if err != nil {
		t.Fatal(err)
	}
	if !emptyRep.Degraded || emptyRep.TotalISBps != nil || emptyRep.Excursion.AvgMFE != nil {
		t.Fatalf("expected degraded empty report with nil metrics, got %+v", emptyRep)
	}

	// Race check
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = CalibrateTCA(TCACalibrationRequest{
				Excursions: []TCAExcursionInput{
					{RoundID: 1, Symbol: "600519.SH", EntryPrice: 100, ExitPrice: 102, MaxHigh: 109, MinLow: 99},
				},
			}, now)
		}()
	}
	wg.Wait()
}

type stubTCARepo struct {
	Repo
	task   *Task
	report json.RawMessage
	trades []backtest.Trade
}

func (s *stubTCARepo) GetTask(_ context.Context, _ int) (*Task, error) { return s.task, nil }
func (s *stubTCARepo) LatestSucceeded(_ context.Context, _ string, _ ...string) (*Task, error) {
	return s.task, nil
}
func (s *stubTCARepo) Report(_ context.Context, _ int) (json.RawMessage, error) { return s.report, nil }
func (s *stubTCARepo) Trades(_ context.Context, _ TradeFilter) ([]backtest.Trade, int, error) {
	return s.trades, len(s.trades), nil
}

func TestRunTCACalibrationFallsBackToReportTCAAndTrades(t *testing.T) {
	now := time.Date(2026, 12, 24, 15, 30, 0, 0, time.UTC)

	// Case 1: req.Fills empty -> falls back to parsed.TCA.Orders (with ADVYuan bucketing!)
	advSmall := 1.2e8
	tcaSum := backtest.ComputeImplementationShortfall([]backtest.TCAOrder{
		{Symbol: "300101.SZ", Side: "buy", TargetQty: 2000, FilledQty: 2000, DecisionPrice: 10.00, ArrivalPrice: 10.01, AvgExecPrice: 10.05, ClosePrice: 10.10, ExplicitFees: 6.0, ADVYuan: &advSmall},
		{Symbol: "300102.SZ", Side: "buy", TargetQty: 2000, FilledQty: 2000, DecisionPrice: 10.00, ArrivalPrice: 10.01, AvgExecPrice: 10.06, ClosePrice: 10.12, ExplicitFees: 6.0, ADVYuan: &advSmall},
		{Symbol: "300103.SZ", Side: "sell", TargetQty: 2000, FilledQty: 2000, DecisionPrice: 10.00, ArrivalPrice: 9.99, AvgExecPrice: 9.94, ClosePrice: 9.90, ExplicitFees: 16.0, ADVYuan: &advSmall},
	})
	rawWithTCA, err := json.Marshal(&backtest.Report{
		Kind:   KindSingle,
		Config: backtest.DefaultConfig(),
		TCA:    &tcaSum,
	})
	if err != nil {
		t.Fatal(err)
	}
	repo1 := &stubTCARepo{
		task:   &Task{ID: 11, Strategy: "firstboard", Kind: KindSingle},
		report: rawWithTCA,
	}
	uc1 := NewUsecase(repo1, nil, nil, Settings{}, nil, nil)
	uc1.now = func() time.Time { return now }

	rep1, err := uc1.RunTCACalibration(context.Background(), TCACalibrationRequest{Strategy: "firstboard"})
	if err != nil {
		t.Fatalf("RunTCACalibration(parsed.TCA) err: %v", err)
	}
	if rep1.Degraded || rep1.OverallTCA.ValidOrders != 3 || rep1.SlippageBps == nil || *rep1.SlippageBps <= 0 {
		t.Fatalf("expected non-degraded TCA from parsed.TCA, got %+v", rep1)
	}
	// 回测成交可以做成本归因，但不能用来校准产生它的撮合参数（否则每校准一次滑点就涨一档）。
	if rec := rep1.MatchRuleByBucket[LiquidityBucketSmall]; rec.Calibrated || rec.Confidence != "sim_only_not_evidence" {
		t.Fatalf("simulated fills must not calibrate their own slippage, got %+v", rec)
	}

	// Case 2: req.Fills empty & legacy report without parsed.TCA -> falls back to repo.Trades
	rawLegacy, err := json.Marshal(&backtest.Report{
		Kind:   KindSingle,
		Config: backtest.Config{SlippageTicks: 2, VolumeCap: 0.1, LimitFill: sim.LimitFillOpened},
	})
	if err != nil {
		t.Fatal(err)
	}
	repo2 := &stubTCARepo{
		task:   &Task{ID: 12, Strategy: "firstboard", Kind: KindSingle},
		report: rawLegacy,
		trades: []backtest.Trade{
			{Seq: 1, Symbol: "600519.SH", Side: "buy", Price: 10.02, ArrivalPrice: 10.00, Qty: 1000, Amount: 10020, Fee: 5.0},
			{Seq: 2, Symbol: "600519.SH", Side: "sell", Price: 10.48, ArrivalPrice: 10.50, Qty: 1000, Amount: 10480, Fee: 12.0},
			{Seq: 3, Symbol: "000001.SZ", Side: "buy", Price: 20.02, Qty: 500, Amount: 10010, Fee: 5.0}, // reconstructs arrival from SlippageTicks=2
		},
	}
	uc2 := NewUsecase(repo2, nil, nil, Settings{}, nil, nil)
	uc2.now = func() time.Time { return now }

	rep2, err := uc2.RunTCACalibration(context.Background(), TCACalibrationRequest{TaskID: 12})
	if err != nil {
		t.Fatalf("RunTCACalibration(Trades fallback) err: %v", err)
	}
	if rep2.Degraded || rep2.OverallTCA.ValidOrders != 3 || rep2.SlippageBps == nil || *rep2.SlippageBps <= 0 {
		t.Fatalf("expected non-degraded TCA from Trades fallback, got %+v", rep2)
	}
}

func TestCalibrationHasFixedPointOnSimulatedFills(t *testing.T) {
	ticks := 1
	adv := 5e8
	for round := 0; round < 10; round++ {
		var fills []TCAFillRecord
		for i := 0; i < 20; i++ {
			fills = append(fills, TCAFillRecord{Symbol: "002001.SZ", Side: "buy", Source: "sim", TargetQty: 1000, FilledQty: 1000,
				DecisionPrice: 20, ArrivalPrice: 20, AvgExecPrice: 20 + float64(ticks)*0.01, ClosePrice: 20, ADVYuan: &adv})
		}
		cfg := DefaultTCACalibratorConfig()
		cfg.CurrentRule.SlippageTicks = ticks
		rep, err := CalibrateTCA(TCACalibrationRequest{Fills: fills, Config: &cfg}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		ticks = rep.MatchRuleByBucket[LiquidityBucketMedium].RecommendedSlippageTicks
	}
	if ticks != 1 {
		t.Fatalf("self-calibration drifted 1 -> %d ticks", ticks)
	}
}
