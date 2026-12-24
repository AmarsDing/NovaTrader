package backtest

import (
	"context"
	"math"
	"math/rand"
	"sync"
	"testing"
	"time"

	"server/pkg/brokerif/sim"
	"server/pkg/tradecal"
)

func TestAdversarialQueueFillModelDeterminismFillsHash(t *testing.T) {
	// Build a deterministic 20-day daily market where every bar touches & opens off limit-up
	// (Open=prev*1.10, Low < LimitUp), exercising QueueFillModel on every single buy order!
	start := time.Date(2025, 1, 2, 0, 0, 0, 0, tradecal.Shanghai())
	var days []time.Time
	for i := 0; i < 65; i++ {
		d := start.AddDate(0, 0, i)
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		days = append(days, d)
	}
	bars := make([]DayBar, len(days))
	prev := 10.00
	for i, d := range days {
		// Opened limit-up bar: Open near limit-up so Open+1tick clamps to LimitUp while Low < LimitUp!
		up := math.Round(prev*1.10*100) / 100
		open := up
		low := math.Round(prev*1.05*100) / 100
		closePx := math.Round(prev*1.01*100) / 100 // mild drift so price stays reasonable
		bars[i] = DayBar{
			Day:      d,
			Open:     open,
			High:     up,
			Low:      low,
			Close:    closePx,
			PreClose: prev,
			Volume:   1_000_000,
			Amount:   1_000_000 * closePx,
			Adj:      1.0,
		}
		prev = closePx
	}
	mem := &Memory{
		Days:  days,
		Daily: map[string][]DayBar{sym: bars},
	}

	makeCfg := func(seed int64) Config {
		c := DefaultConfig()
		c.Strategy = "t_script"
		c.Freq = Freq1d
		c.Start = dayKey(days[20])
		c.End = dayKey(days[len(days)-1])
		c.Seed = seed
		c.QueueFill = &sim.QueueFillModel{
			SealToFloatMV:   0.04,
			OpenCount:       1,
			FirstSealMinute: 30,
			Seed:            seed,
		}
		return c
	}

	// Sequential reproducibility across identical runs
	cur = &script{buy: map[string]bool{sym: true}, shares: 500, buys: 10000}
	baseRes, err := Run(context.Background(), makeCfg(42), mem, nil)
	if err != nil {
		t.Fatalf("base Run failed: %v", err)
	}
	if baseRes.FillsHash == "" || len(baseRes.Trades) == 0 {
		t.Fatalf("expected non-empty FillsHash and trades, got trades=%d rejects=%+v", len(baseRes.Trades), baseRes.RejectWhy)
	}
	if baseRes.RejectWhy["涨停排队未成交"] == 0 {
		t.Fatalf("expected probabilistic QueueFillModel to reject some opened-limit-up bars, rejects=%+v", baseRes.RejectWhy)
	}

	for run := 0; run < 4; run++ {
		cur = &script{buy: map[string]bool{sym: true}, shares: 500, buys: 10000}
		again, err := Run(context.Background(), makeCfg(42), mem, nil)
		if err != nil {
			t.Fatalf("repeat Run %d failed: %v", run, err)
		}
		if again.FillsHash != baseRes.FillsHash || len(again.Trades) != len(baseRes.Trades) {
			t.Fatalf("QueueFillModel determinism violated: hash %s != %s", again.FillsHash, baseRes.FillsHash)
		}
	}

	// Concurrency determinism under -race (using read-only Cache + breakout_ref which has no shared mutable global)
	refCfg := makeCfg(42)
	refCfg.Strategy = "breakout_ref"
	cache, err := NewCache(context.Background(), mem, refCfg)
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	hashes := make([]string, 8)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			r, err := Run(context.Background(), refCfg, cache, nil)
			if err != nil {
				t.Errorf("concurrent Run %d: %v", idx, err)
				return
			}
			hashes[idx] = r.FillsHash
		}(g)
	}
	wg.Wait()
	for i := 1; i < len(hashes); i++ {
		if hashes[i] != hashes[0] {
			t.Fatalf("concurrent QueueFillModel FillsHash diverged: %s != %s", hashes[i], hashes[0])
		}
	}
}

func TestAdversarialWalkForwardPurgeEmbargoStrictNonOverlap(t *testing.T) {
	m := market(5, 180, 11, false)
	dayIdx := make(map[string]int, len(m.Days))
	for i, d := range m.Days {
		dayIdx[dayKey(d)] = i
	}

	combos := []struct {
		train, test, purge, embargo int
	}{
		{50, 20, 0, 0},
		{50, 20, 3, 0},
		{50, 20, 0, 4},
		{50, 20, 5, 5},
		{45, 25, 10, 7},
	}

	for _, tc := range combos {
		cur = &script{buy: map[string]bool{sym: true}, shares: 1000, buys: 100000}
		cfg := scriptOptimizeCfg(m)
		sc := SearchConfig{
			MinTrades:   1,
			TrainDays:   tc.train,
			TestDays:    tc.test,
			PurgeDays:   tc.purge,
			EmbargoDays: tc.embargo,
			Workers:     2,
		}
		wf, _, err := WalkForward(context.Background(), cfg, sc, m, nil)
		if err != nil {
			t.Fatalf("WalkForward(%+v): %v", tc, err)
		}
		if len(wf.Windows) < 2 {
			t.Fatalf("WalkForward(%+v) expected >=2 windows, got %d", tc, len(wf.Windows))
		}
		for i, w := range wf.Windows {
			tr0 := dayIdx[w.TrainStart]
			tr1 := dayIdx[w.TrainEnd]
			te0 := dayIdx[w.TestStart]
			te1 := dayIdx[w.TestEnd]

			if tr1-tr0+1 != tc.train {
				t.Fatalf("win %d train len=%d want %d", i, tr1-tr0+1, tc.train)
			}
			if te1-te0+1 != tc.test {
				t.Fatalf("win %d test len=%d want %d", i, te1-te0+1, tc.test)
			}
			// STRICT NON-OVERLAP INVARIANT: te0 > tr1 + purge + embargo
			if !(te0 > tr1+tc.purge+tc.embargo) {
				t.Fatalf("LEAKAGE in win %d (%+v): te0=%d <= tr1(%d)+purge(%d)+embargo(%d)",
					i, tc, te0, tr1, tc.purge, tc.embargo)
			}
			if te0-tr1-1 != tc.purge+tc.embargo {
				t.Fatalf("win %d exact gap = %d, want %d", i, te0-tr1-1, tc.purge+tc.embargo)
			}
			if i > 0 {
				prevTe1 := dayIdx[wf.Windows[i-1].TestEnd]
				if te0 <= prevTe1 {
					t.Fatalf("win %d test overlaps previous test: te0=%d <= prevTe1=%d", i, te0, prevTe1)
				}
			}
		}
	}

	// Verify Optimize also respects purge + embargo strict non-overlap.
	cur = &script{buy: map[string]bool{sym: true}, shares: 1000, buys: 100000}
	opt, _, err := Optimize(context.Background(), scriptOptimizeCfg(m), SearchConfig{
		MinTrades:   1,
		ISRatio:     0.6,
		PurgeDays:   4,
		EmbargoDays: 6,
		Workers:     2,
	}, m, nil)
	if err != nil {
		t.Fatalf("Optimize with purge+embargo: %v", err)
	}
	isEnd := dayIdx[opt.ISEnd]
	oosStart := dayIdx[opt.OOSStart]
	if !(oosStart > isEnd+4+6) {
		t.Fatalf("Optimize leakage: oosStart=%d <= isEnd(%d)+10", oosStart, isEnd)
	}
}

func TestAdversarialBrinsonExactMathematicalIdentity(t *testing.T) {
	assertIdentity := func(t *testing.T, label string, got *BrinsonAttribution) {
		t.Helper()
		if got == nil {
			t.Fatalf("%s: expected non-nil BrinsonAttribution", label)
		}
		sumASI := got.Allocation + got.Selection + got.Interaction
		excess := got.PortfolioReturn - got.BenchmarkReturn
		if math.Abs(sumASI-excess) > 1e-9 {
			t.Fatalf("%s: Brinson identity violated: sum(A+S+I)=%.12f != R_p-R_b=%.12f (diff=%.3e)",
				label, sumASI, excess, sumASI-excess)
		}
		if math.Abs(got.Residual) > 1e-9 {
			t.Fatalf("%s: Residual=%.3e exceeds 1e-9", label, got.Residual)
		}
		var secA, secS, secI float64
		for _, s := range got.Sectors {
			if math.Abs(s.TotalEffect-(s.Allocation+s.Selection+s.Interaction)) > 1e-12 {
				t.Fatalf("%s sector %s TotalEffect mismatch", label, s.Sector)
			}
			secA += s.Allocation
			secS += s.Selection
			secI += s.Interaction
		}
		if math.Abs(secA-got.Allocation) > 1e-12 || math.Abs(secS-got.Selection) > 1e-12 || math.Abs(secI-got.Interaction) > 1e-12 {
			t.Fatalf("%s: sector sums do not match totals", label)
		}
	}

	// 1. Unnormalized / rounding-drift / percentage weights MUST still satisfy exact identity (< 1e-9)!
	driftHoldings := []BrinsonHolding{
		{Sector: "Tech", Weight: 0.3333, Return: 0.12},
		{Sector: "Finance", Weight: 0.3333, Return: -0.04},
		{Sector: "Consumer", Weight: 0.3333, Return: 0.08},
	}
	assertIdentity(t, "rounding_drift_weights", ComputeBrinsonAttribution(
		driftHoldings,
		map[string]float64{"Tech": 0.50, "Finance": 0.50},
		map[string]float64{"Tech": 0.06, "Finance": 0.02, "Consumer": 0.05},
	))

	pctHoldings := []BrinsonHolding{
		{Sector: "Tech", Weight: 45, Return: 0.15},
		{Sector: "Healthcare", Weight: 35, Return: -0.02},
		{Sector: "OffBench", Weight: 20, Return: 0.25},
	}
	assertIdentity(t, "percentage_weights_100", ComputeBrinsonAttribution(
		pctHoldings,
		map[string]float64{"Tech": 60, "Finance": 40},
		map[string]float64{"Tech": 0.09, "Finance": 0.03},
	))

	// 2. Partial cash portfolio (explicit Cash sector vs unnormalized 75% equity weights)
	assertIdentity(t, "partial_cash_unnormalized", ComputeBrinsonAttribution(
		[]BrinsonHolding{{Sector: "Tech", Weight: 0.75, Return: 0.10}},
		map[string]float64{"Tech": 1.00},
		map[string]float64{"Tech": 0.05},
	))
	assertIdentity(t, "explicit_cash_sector", ComputeBrinsonAttribution(
		[]BrinsonHolding{
			{Sector: "Tech", Weight: 0.75, Return: 0.10},
			{Sector: "Cash", Weight: 0.25, Return: 0.00},
		},
		map[string]float64{"Tech": 1.00},
		map[string]float64{"Tech": 0.05},
	))

	// 3. 50 deterministic randomized multi-sector portfolios (1..10 sectors, negative/positive returns, partial overlaps)
	rng := rand.New(rand.NewSource(20261224))
	allSectors := []string{"S0", "S1", "S2", "S3", "S4", "S5", "S6", "S7", "S8", "S9"}
	for trial := 0; trial < 50; trial++ {
		var hs []BrinsonHolding
		bw := map[string]float64{}
		sr := map[string]float64{}
		for _, sec := range allSectors {
			if rng.Float64() < 0.7 {
				nLots := 1 + rng.Intn(3)
				for k := 0; k < nLots; k++ {
					hs = append(hs, BrinsonHolding{
						Sector: sec,
						Weight: 0.01 + rng.Float64()*0.30,
						Return: (rng.Float64() - 0.5) * 0.40,
					})
				}
			}
			if rng.Float64() < 0.7 {
				bw[sec] = 0.01 + rng.Float64()*0.30
				sr[sec] = (rng.Float64() - 0.5) * 0.30
			} else if rng.Float64() < 0.5 {
				sr[sec] = (rng.Float64() - 0.5) * 0.30
			}
		}
		if len(hs) == 0 || len(bw) == 0 {
			continue
		}
		assertIdentity(t, "randomized_trial", ComputeBrinsonAttribution(hs, bw, sr))
	}

	// 4. Negative weights or non-finite returns must fail-closed with nil
	if ComputeBrinsonAttribution(
		[]BrinsonHolding{{Sector: "Tech", Weight: -0.1, Return: 0.05}},
		map[string]float64{"Tech": 1.0},
		map[string]float64{"Tech": 0.05},
	) != nil {
		t.Fatal("negative portfolio weight must return nil")
	}
	if ComputeBrinsonAttribution(
		[]BrinsonHolding{{Sector: "Tech", Weight: 1.0, Return: math.Inf(1)}},
		map[string]float64{"Tech": 1.0},
		map[string]float64{"Tech": 0.05},
	) != nil {
		t.Fatal("Inf portfolio return must return nil")
	}
}
