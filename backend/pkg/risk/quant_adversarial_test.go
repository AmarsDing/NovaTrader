package risk

import (
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"server/pkg/ashare"
)

func TestAdversarialAShareCageChiNext0TicksVsMainBoard10Ticks(t *testing.T) {
	// Direct ashare.Cage verification: low-priced 3.00 stock
	// Main Board (600/000): ±10 ticks (3.10 buy / 2.90 sell) > ±2% (3.06 / 2.94)
	// ChiNext (300/301) & STAR (688/689): 0 floor ticks -> strictly ±2% (3.06 / 2.94)
	// BJ (830/920) at 1.00: ±10 ticks (1.10 / 0.90) > ±5% (1.05 / 0.95)
	cases := []struct {
		sym       string
		sell      bool
		bench     float64
		wantBound float64
	}{
		{"600519.SH", false, 3.00, 3.10},
		{"600519.SH", true, 3.00, 2.90},
		{"000001.SZ", false, 3.00, 3.10},
		{"000001.SZ", true, 3.00, 2.90},
		{"300750.SZ", false, 3.00, 3.06},
		{"300750.SZ", true, 3.00, 2.94},
		{"301001.SZ", false, 3.00, 3.06},
		{"301001.SZ", true, 3.00, 2.94},
		{"688981.SH", false, 3.00, 3.06},
		{"688981.SH", true, 3.00, 2.94},
		{"830001.BJ", false, 1.00, 1.10},
		{"830001.BJ", true, 1.00, 0.90},
	}
	for _, tc := range cases {
		got, err := ashare.Cage(tc.sym, tc.sell, tc.bench)
		if err != nil || math.Abs(got-tc.wantBound) > 1e-9 {
			t.Fatalf("ashare.Cage(%s, sell=%v, %.2f) = %.4f err=%v, want %.4f", tc.sym, tc.sell, tc.bench, got, err, tc.wantBound)
		}
	}

	// End-to-end R04 check: Main Board 3.10 passes, ChiNext 3.07 rejected, ChiNext sell 2.93 rejected!
	mainIn := base()
	mainIn.Order.Symbol, mainIn.Order.Price = "600519.SH", 3.10
	mainIn.Quote = quote("600519.SH", 3.00)
	mainIn.Quote.Ask1 = 3.00
	check(t, mainIn, Defaults(), "")

	chiSell := sellInput(500, 500)
	chiSell.Order.Symbol = "300750.SZ"
	chiSell.Account.Holdings["300750.SZ"] = Holding{Symbol: "300750.SZ", Quantity: 500, Available: 500, MarketValue: 1500}
	chiSell.Quote = quote("300750.SZ", 3.00)
	chiSell.Quote.Bid1 = 3.00
	chiSell.Order.Price = 2.94
	check(t, chiSell, Defaults(), "")
	chiSell.Order.Price = 2.93
	check(t, chiSell, Defaults(), "R04")
}

func TestAdversarialR18HHIEdgeCases(t *testing.T) {
	// 1. equity <= 0 or NaN/Inf -> nil HHI and Fail-Closed CheckConcentrationHHI
	for _, eq := range []float64{0, -100_000, math.NaN(), math.Inf(1), math.Inf(-1)} {
		h := ComputePortfolioHHI(Account{Equity: eq}, nil, nil)
		if h.StockHHI != nil || h.SectorHHI != nil || h.EffectiveN != nil || h.GrossRatio != nil {
			t.Fatalf("equity=%v must yield all-nil PortfolioHHI, got %+v", eq, h)
		}
		in := base()
		in.Account.Equity = eq
		d := CheckConcentrationHHI(in, Defaults(), 100)
		if d.Approved || d.Rule != "R18" {
			t.Fatalf("equity=%v must fail-closed R18, got %+v", eq, d)
		}
	}

	// 2. Empty holdings with valid positive equity -> exact 0 HHI, nil EffectiveN (no 1/0 = +Inf)
	empty := ComputePortfolioHHI(Account{Equity: 1_000_000}, nil, nil)
	if empty.StockHHI == nil || *empty.StockHHI != 0 || empty.SectorHHI == nil || *empty.SectorHHI != 0 || empty.EffectiveN != nil || empty.GrossRatio == nil || *empty.GrossRatio != 0 {
		t.Fatalf("empty holdings HHI unexpected: %+v", empty)
	}

	// 3. Direct CheckConcentrationHHI with NaN / <=0 buy price must Fail-Closed
	for _, badPx := range []float64{0, -5, math.NaN(), math.Inf(1)} {
		in := base()
		in.Order.Price = badPx
		d := CheckConcentrationHHI(in, Defaults(), 100)
		if d.Approved || d.Rule != "R18" {
			t.Fatalf("price=%v must fail-closed R18, got %+v", badPx, d)
		}
	}

	// 4. SectorHHI >= StockHHI invariant across mixed labelled & unlabelled holdings
	acct := Account{
		Equity: 1_000_000,
		Holdings: map[string]Holding{
			"600001.SH": {Symbol: "600001.SH", MarketValue: 150_000, Sector: "AI"},
			"600002.SH": {Symbol: "600002.SH", MarketValue: 100_000, Sector: "AI"},
			"600003.SH": {Symbol: "600003.SH", MarketValue: 120_000, Sector: ""},
			"600004.SH": {Symbol: "600004.SH", MarketValue: 80_000, Sector: "医药"},
		},
	}
	h := ComputePortfolioHHI(acct, nil, nil)
	if *h.SectorHHI < *h.StockHHI-1e-12 {
		t.Fatalf("SectorHHI (%.6f) < StockHHI (%.6f)", *h.SectorHHI, *h.StockHHI)
	}
}

func TestAdversarialR19CVaREdgeCasesAndUncoveredFailClosed(t *testing.T) {
	// 1. Regression: adding an UNCOVERED symbol into a portfolio that ALREADY holds a covered symbol
	//    MUST Fail-Closed (never treat uncovered 90% weight as 0% risk!).
	pre := PortfolioTailInput{
		Weights:             map[string]float64{"000001.SZ": 0.10},
		VolatilityOverrides: map[string]float64{"000001.SZ": 0.02},
		Alpha:               0.05,
	}
	dec := CheckPortfolioCVaRBudget(pre, "300750.SZ", 0.90, 0.025)
	if dec.Allowed || !strings.Contains(dec.Reason, "Fail-Closed") {
		t.Fatalf("buying uncovered symbol into non-empty portfolio MUST fail-closed R19, got %+v", dec)
	}

	// 2. Non-finite addWeight or maxCVaR MUST Fail-Closed.
	for _, badW := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		d := CheckPortfolioCVaRBudget(pre, "000001.SZ", badW, 0.025)
		if d.Allowed {
			t.Fatalf("non-finite addWeight=%v must fail-closed, got %+v", badW, d)
		}
	}
	for _, badCap := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		d := CheckPortfolioCVaRBudget(pre, "000001.SZ", 0.05, badCap)
		if d.Allowed {
			t.Fatalf("non-finite maxCVaR=%v must fail-closed, got %+v", badCap, d)
		}
	}

	// 3. Empty/zero/negative/NaN weights -> Method="empty", exact 0 risk
	empty := ComputePortfolioVaRCVaR(PortfolioTailInput{
		Weights: map[string]float64{"A": 0, "B": -0.2, "C": math.NaN(), "D": math.Inf(1)},
	})
	if empty.Method != "empty" || empty.CVaR == nil || *empty.CVaR != 0 || empty.VaR == nil || *empty.VaR != 0 {
		t.Fatalf("non-positive/non-finite weights must yield empty zero risk, got %+v", empty)
	}

	// 4. CrisisLiquidityGuard concurrency safety under -race
	g := NewCrisisLiquidityGuard(DefaultCrisisConfig())
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			ld := 60 + id
			g.EvaluateIntraday(CrisisMetrics{LimitDownCount: &ld}, now.Add(time.Duration(id)*time.Second))
			_ = g.State()
		}(i)
	}
	wg.Wait()
	if st := g.State(); st.Tier != CrisisLv1 {
		t.Fatalf("concurrent crisis guard expected Lv1, got %+v", st)
	}
}
