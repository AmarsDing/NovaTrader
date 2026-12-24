package risk

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestCrisisMetricsTierMapping(t *testing.T) {
	cfg := DefaultCrisisConfig()

	// 0 triggers (all nil: 没取到 != 0, must NOT falsely trigger) -> Normal.
	if tier, triggers := EvaluateCrisisMetrics(CrisisMetrics{}, cfg); tier != CrisisNormal || len(triggers) != 0 {
		t.Fatalf("empty metrics should be Normal, got %s %v", tier, triggers)
	}

	// Below thresholds -> Normal.
	tier, _ := EvaluateCrisisMetrics(CrisisMetrics{
		LimitDownCount:            ptrInt(49),
		MicroVsCSI300Excess3D:     ptrFloat64(-0.059),
		FuturesAnnualizedDiscount: ptrFloat64(0.15), // strictly > 0.15
		PortfolioDTL:              ptrFloat64(2.5),
		PortfolioDTLBaseline:      ptrFloat64(2.0),
	}, cfg)
	if tier != CrisisNormal {
		t.Fatalf("sub-threshold should be Normal, got %s", tier)
	}

	// 1 trigger: limit-down >= 50 -> Lv1 (60%).
	tier, triggers := EvaluateCrisisMetrics(CrisisMetrics{
		LimitDownCount: ptrInt(50),
	}, cfg)
	if tier != CrisisLv1 || len(triggers) != 1 || tier.PositionCap() != 0.60 {
		t.Fatalf("1 trigger want Lv1(60%%), got %s %v", tier, triggers)
	}

	// 2 triggers: microcap 3d excess <= -6% AND futures discount > 15% -> Lv2 (40%).
	tier, triggers = EvaluateCrisisMetrics(CrisisMetrics{
		MicroVsCSI300Excess3D:     ptrFloat64(-0.06),
		FuturesAnnualizedDiscount: ptrFloat64(0.151),
	}, cfg)
	if tier != CrisisLv2 || len(triggers) != 2 || tier.PositionCap() != 0.40 {
		t.Fatalf("2 triggers want Lv2(40%%), got %s %v", tier, triggers)
	}

	// 3 triggers: limit-down + microcap + DTL baseline spike (2.2d vs 1.0d baseline = 2.2x) -> Lv3 (<=20%).
	tier, triggers = EvaluateCrisisMetrics(CrisisMetrics{
		LimitDownCount:        ptrInt(80),
		MicroVsCSI300Excess3D: ptrFloat64(-0.08),
		PortfolioDTL:          ptrFloat64(2.2),
		PortfolioDTLBaseline:  ptrFloat64(1.0),
	}, cfg)
	if tier != CrisisLv3 || len(triggers) != 3 || tier.PositionCap() != 0.20 {
		t.Fatalf("3 triggers want Lv3(20%%), got %s %v", tier, triggers)
	}

	// 4 triggers (absolute DTL >= 3.0d) -> Lv3 (<=20%).
	tier, triggers = EvaluateCrisisMetrics(CrisisMetrics{
		LimitDownCount:            ptrInt(120),
		MicroVsCSI300Excess3D:     ptrFloat64(-0.09),
		FuturesAnnualizedDiscount: ptrFloat64(0.22),
		PortfolioDTL:              ptrFloat64(3.5),
	}, cfg)
	if tier != CrisisLv3 || len(triggers) != 4 {
		t.Fatalf("4 triggers want Lv3, got %s %v", tier, triggers)
	}
}

func TestCrisisRightSideRecoveryStateMachine(t *testing.T) {
	g := NewCrisisLiquidityGuard(DefaultCrisisConfig())
	day0 := now

	// Escalate intraday to Lv3 (20% cap).
	st := g.EvaluateIntraday(CrisisMetrics{
		LimitDownCount:            ptrInt(90),
		MicroVsCSI300Excess3D:     ptrFloat64(-0.08),
		FuturesAnnualizedDiscount: ptrFloat64(0.18),
	}, day0)
	if st.Tier != CrisisLv3 || st.EffectiveMaxPos != 0.20 {
		t.Fatalf("want Lv3 0.20, got %+v", st)
	}

	// Intraday calm NEVER relaxes tier or cap (strict right-side recovery).
	st = g.EvaluateIntraday(CrisisMetrics{
		LimitDownCount:     ptrInt(2),
		MarketMedianReturn: ptrFloat64(0.02),
	}, day0.Add(time.Hour))
	if st.Tier != CrisisLv3 || st.EffectiveMaxPos != 0.20 || st.ConsecutiveHealthyDays != 0 {
		t.Fatalf("intraday must never relax crisis tier: %+v", st)
	}

	// Day 1 close: missing MarketMedianReturn (nil) -> NOT healthy (没取到 != 0)!
	st = g.EvaluateDayClose("2026-10-12", CrisisMetrics{
		LimitDownCount: ptrInt(5),
	}, day0.AddDate(0, 0, 3))
	if st.ConsecutiveHealthyDays != 0 || st.EffectiveMaxPos != 0.20 {
		t.Fatalf("missing median return must fail-closed recovery: %+v", st)
	}

	// Day 2 close: limit-down == 15 (not < 15) -> NOT healthy.
	st = g.EvaluateDayClose("2026-10-13", CrisisMetrics{
		LimitDownCount:     ptrInt(15),
		MarketMedianReturn: ptrFloat64(0.01),
	}, day0.AddDate(0, 0, 4))
	if st.ConsecutiveHealthyDays != 0 || st.EffectiveMaxPos != 0.20 {
		t.Fatalf("limitDown=15 must not count as healthy: %+v", st)
	}

	// Day 3 close: healthy day 1 (limitDown=10 < 15, median=+0.8% > 0) -> still holds 20%!
	st = g.EvaluateDayClose("2026-10-14", CrisisMetrics{
		LimitDownCount:     ptrInt(10),
		MarketMedianReturn: ptrFloat64(0.008),
	}, day0.AddDate(0, 0, 5))
	if st.ConsecutiveHealthyDays != 1 || st.EffectiveMaxPos != 0.20 || st.Tier != CrisisLv3 {
		t.Fatalf("day 1 healthy must wait for 2 consecutive days: %+v", st)
	}

	// Idempotent duplicate close call for same day does NOT double-count!
	st = g.EvaluateDayClose("2026-10-14", CrisisMetrics{
		LimitDownCount:     ptrInt(8),
		MarketMedianReturn: ptrFloat64(0.01),
	}, day0.AddDate(0, 0, 5).Add(time.Minute))
	if st.ConsecutiveHealthyDays != 1 || st.EffectiveMaxPos != 0.20 {
		t.Fatalf("duplicate close on same day must be idempotent: %+v", st)
	}

	// Day 4 close: healthy day 2 -> ramps +20% (0.20 -> 0.40, Lv2).
	st = g.EvaluateDayClose("2026-10-15", CrisisMetrics{
		LimitDownCount:     ptrInt(7),
		MarketMedianReturn: ptrFloat64(0.005),
	}, day0.AddDate(0, 0, 6))
	if st.ConsecutiveHealthyDays != 2 || math.Abs(st.EffectiveMaxPos-0.40) > 1e-9 || st.Tier != CrisisLv2 || !st.Recovering {
		t.Fatalf("day 2 healthy should ramp to 40%% Lv2: %+v", st)
	}

	// Day 5 close: median turns negative (-0.2%) -> streak resets to 0, holds at 40%!
	st = g.EvaluateDayClose("2026-10-16", CrisisMetrics{
		LimitDownCount:     ptrInt(12),
		MarketMedianReturn: ptrFloat64(-0.002),
	}, day0.AddDate(0, 0, 7))
	if st.ConsecutiveHealthyDays != 0 || math.Abs(st.EffectiveMaxPos-0.40) > 1e-9 || st.Tier != CrisisLv2 {
		t.Fatalf("non-healthy day must reset streak and hold 40%%: %+v", st)
	}

	// Day 6 & Day 7: need 2 consecutive healthy days again before resuming +20%/day ramp-up!
	st = g.EvaluateDayClose("2026-10-19", CrisisMetrics{
		LimitDownCount:     ptrInt(6),
		MarketMedianReturn: ptrFloat64(0.004),
	}, day0.AddDate(0, 0, 10))
	if st.ConsecutiveHealthyDays != 1 || math.Abs(st.EffectiveMaxPos-0.40) > 1e-9 {
		t.Fatalf("day 1 after reset must hold 40%%: %+v", st)
	}

	// Day 7 -> 60% (Lv1)
	st = g.EvaluateDayClose("2026-10-20", CrisisMetrics{
		LimitDownCount:     ptrInt(5),
		MarketMedianReturn: ptrFloat64(0.006),
	}, day0.AddDate(0, 0, 11))
	if math.Abs(st.EffectiveMaxPos-0.60) > 1e-9 || st.Tier != CrisisLv1 {
		t.Fatalf("day 2 after reset should ramp to 60%% Lv1: %+v", st)
	}

	// Day 8 -> 80% (Normal recovering)
	st = g.EvaluateDayClose("2026-10-21", CrisisMetrics{
		LimitDownCount:     ptrInt(4),
		MarketMedianReturn: ptrFloat64(0.007),
	}, day0.AddDate(0, 0, 12))
	if math.Abs(st.EffectiveMaxPos-0.80) > 1e-9 || st.Tier != CrisisNormal || !st.Recovering {
		t.Fatalf("day 3 should ramp to 80%% recovering: %+v", st)
	}

	// Day 9 -> 100% (Normal fully recovered)
	st = g.EvaluateDayClose("2026-10-22", CrisisMetrics{
		LimitDownCount:     ptrInt(3),
		MarketMedianReturn: ptrFloat64(0.011),
	}, day0.AddDate(0, 0, 13))
	if math.Abs(st.EffectiveMaxPos-1.00) > 1e-9 || st.Tier != CrisisNormal || st.Recovering {
		t.Fatalf("day 4 should reach 100%% Normal: %+v", st)
	}

	// Secondary crisis shock immediately re-escalates from Normal -> Lv2.
	st = g.EvaluateIntraday(CrisisMetrics{
		LimitDownCount:            ptrInt(60),
		FuturesAnnualizedDiscount: ptrFloat64(0.18),
	}, day0.AddDate(0, 0, 14))
	if st.Tier != CrisisLv2 || math.Abs(st.EffectiveMaxPos-0.40) > 1e-9 {
		t.Fatalf("secondary shock should re-escalate immediately to Lv2: %+v", st)
	}
}

func TestR17CheckEnforcementAllTiers(t *testing.T) {
	p := Defaults()

	// --- Lv1 (60%, halt short-term) ---
	lv1 := &CrisisState{Tier: CrisisLv1, EffectiveMaxPos: 0.60}

	// Short-term strategy blocked by R17.
	in := base()
	in.Order.StrategyTag = "short_term"
	in.Crisis = lv1
	d := check(t, in, p, "R17")
	if !strings.Contains(d.Reason, "短线") {
		t.Fatalf("expected short-term halt reason, got: %s", d.Reason)
	}

	// ExpectedHoldDays <= 5 also treated as short-term and blocked.
	in = base()
	in.Order.ExpectedHoldDays = ptrInt(3)
	in.Crisis = lv1
	check(t, in, p, "R17")

	// Core multi-factor strategy passes and obeys 60% total position cap (shrinks if near 60%).
	in = base()
	in.Order.StrategyTag = "core_factor"
	in.Order.ExpectedHoldDays = ptrInt(10)
	in.Order.Volume = 2000 // 20,000 CNY
	in.Account.Holdings = spreadHoldings(590_000, 10)
	in.Crisis = lv1
	d = check(t, in, p, "")
	if d.Volume != 1000 || !d.Adjusted {
		t.Fatalf("Lv1 60%% cap should shrink 2000 -> 1000, got vol=%d adj=%v", d.Volume, d.Adjusted)
	}

	// Above 60% cap -> rejected by R17.
	in.Account.Holdings = spreadHoldings(600_000, 10)
	check(t, in, p, "R17")

	// --- Lv2 (40%, large-mid only) ---
	lv2 := &CrisisState{Tier: CrisisLv2, EffectiveMaxPos: 0.40}

	// Small/micro/unknown cap rejected by R17 (Fail-Closed).
	for _, capTier := range []string{"small", "micro", ""} {
		in = base()
		in.Order.StrategyTag = "core_factor"
		in.Order.MarketCapTier = capTier
		in.Crisis = lv2
		check(t, in, p, "R17")
	}

	// Large-cap short-term still rejected at Lv2.
	in = base()
	in.Order.StrategyTag = "firstboard"
	in.Order.MarketCapTier = "large"
	in.Crisis = lv2
	check(t, in, p, "R17")

	// Large/mid-cap core strategy passes within 40% cap.
	in = base()
	in.Order.StrategyTag = "core_factor"
	in.Order.MarketCapTier = "mid"
	in.Account.Holdings = spreadHoldings(395_000, 5)
	in.Crisis = lv2
	d = check(t, in, p, "")
	if d.Volume != 500 || !d.Adjusted {
		t.Fatalf("Lv2 40%% cap should shrink 1000 -> 500, got vol=%d", d.Volume)
	}

	// --- Lv3 (<=20%, halt all equity buys, bond/repo only) ---
	lv3 := &CrisisState{Tier: CrisisLv3, EffectiveMaxPos: 0.20}

	// Even large-cap core equity buy is halted at Lv3.
	in = base()
	in.Order.StrategyTag = "core_factor"
	in.Order.MarketCapTier = "large"
	in.Crisis = lv3
	d = check(t, in, p, "R17")
	if !strings.Contains(d.Reason, "国债/逆回购") {
		t.Fatalf("expected Lv3 bond/repo only reason, got: %s", d.Reason)
	}

	// Bond / reverse repo buy is ALLOWED at Lv3.
	in = base()
	in.Order.Symbol = "511880.SH"
	in.Order.MarketCapTier = "bond"
	in.Order.StrategyTag = "bond_repo"
	in.Quote = quote("511880.SH", 10.00)
	in.Crisis = lv3
	check(t, in, p, "")

	// Direct stateless CrisisMetrics in Input also enforces R17.
	in = base()
	in.CrisisMetrics = &CrisisMetrics{
		LimitDownCount:            ptrInt(80),
		MicroVsCSI300Excess3D:     ptrFloat64(-0.07),
		FuturesAnnualizedDiscount: ptrFloat64(0.18),
	}
	check(t, in, p, "R17")

	// Sells ALWAYS pass R17 even in Lv3 crisis!
	in = sellInput(1000, 1000)
	in.Crisis = lv3
	check(t, in, p, "")
}

func TestR17DefensiveHardening(t *testing.T) {
	p := Defaults()

	// 1. Caller-supplied CrisisState with EffectiveMaxPos > Tier.PositionCapWith(cfg) must be clamped to tier cap.
	//    Lv2 cap is 40% (400k on 1M equity); passing EffectiveMaxPos=0.90 with 395k used must clamp to 40% and shrink 1000 -> 500.
	in := base()
	in.Order.StrategyTag = "core_factor"
	in.Order.MarketCapTier = "large"
	in.Account.Holdings = spreadHoldings(395_000, 5)
	in.Crisis = &CrisisState{Tier: CrisisLv2, EffectiveMaxPos: 0.90}
	d := check(t, in, p, "")
	if d.Volume != 500 || !d.Adjusted {
		t.Fatalf("Lv2 EffectiveMaxPos=0.90 must clamp to 40%% cap (shrink 1000 -> 500), got vol=%d adj=%v", d.Volume, d.Adjusted)
	}

	// 2. Unknown CrisisTier (e.g. 99) must fail-closed as Lv3: block equity buys, allow bond/repo only.
	unknown := &CrisisState{Tier: CrisisTier(99), EffectiveMaxPos: 1.0}
	in = base()
	in.Order.StrategyTag = "core_factor"
	in.Order.MarketCapTier = "large"
	in.Crisis = unknown
	d = check(t, in, p, "R17")
	if !strings.Contains(d.Reason, "未知档位") || !strings.Contains(d.Reason, "国债/逆回购") {
		t.Fatalf("unknown crisis tier must fail-closed as Lv3, got: %s", d.Reason)
	}

	in = base()
	in.Order.Symbol = "511880.SH"
	in.Order.MarketCapTier = "bond"
	in.Order.StrategyTag = "bond_repo"
	in.Quote = quote("511880.SH", 10.00)
	in.Crisis = unknown
	check(t, in, p, "")
}

func TestR19ComputePortfolioVaRCVaRAndBudget(t *testing.T) {
	// 1. 纯现金空仓 → 风险确认为 0（method="empty"）。
	empty := ComputePortfolioVaRCVaR(PortfolioTailInput{Weights: map[string]float64{}})
	if empty.Method != "empty" || empty.VaR == nil || *empty.VaR != 0 || empty.CVaR == nil || *empty.CVaR != 0 {
		t.Fatalf("empty portfolio should return exact zero risk, got %+v", empty)
	}

	// 2. 有持仓但无收益序列也无波动率 → 严守「没取到 ≠ 0」，返回 nil。
	missing := ComputePortfolioVaRCVaR(PortfolioTailInput{
		Weights: map[string]float64{"000001.SZ": 0.20},
	})
	if missing.Method != "unavailable" || missing.VaR != nil || missing.CVaR != nil || len(missing.UncoveredSymbols) != 1 {
		t.Fatalf("missing returns/vol must return nil (not 0): %+v", missing)
	}

	// 3. 非法 alpha → unavailable + nil。
	badAlpha := ComputePortfolioVaRCVaR(PortfolioTailInput{
		Weights: map[string]float64{"000001.SZ": 0.20},
		Alpha:   0.8,
	})
	if badAlpha.Method != "unavailable" || badAlpha.CVaR != nil {
		t.Fatalf("invalid alpha must be unavailable: %+v", badAlpha)
	}

	// 4. 历史 + 参数混合法（N=40 >= 20 @ 95%）：含 2 个 -10% 跌停肥尾日，检验 Acerbi-Tasche 与保守上包络。
	rets := make([]float64, 40)
	for i := range rets {
		if i%2 == 0 {
			rets[i] = 0.005
		} else {
			rets[i] = -0.005
		}
	}
	rets[5] = -0.10
	rets[25] = -0.08
	// 50% 仓位 → 组合最差两日为 -5% 与 -4%，5% 尾部（2 样本）HistVaR = 4%，HistCVaR = 4.5%。
	hybrid := ComputePortfolioVaRCVaR(PortfolioTailInput{
		Weights: map[string]float64{"000001.SZ": 0.50},
		Returns: map[string][]float64{"000001.SZ": rets},
		Alpha:   0.05,
	})
	if hybrid.Method != "hybrid" || hybrid.SampleDays != 40 {
		t.Fatalf("expected hybrid N=40, got %+v", hybrid)
	}
	if math.Abs(*hybrid.HistoricalVaR-0.04) > 1e-9 || math.Abs(*hybrid.HistoricalCVaR-0.045) > 1e-9 {
		t.Fatalf("historical VaR/CVaR mismatch: var=%v cvar=%v", *hybrid.HistoricalVaR, *hybrid.HistoricalCVaR)
	}
	if *hybrid.CVaR < *hybrid.VaR || *hybrid.CVaR < *hybrid.HistoricalCVaR-1e-9 || *hybrid.CVaR < *hybrid.ParametricCVaR-1e-9 {
		t.Fatalf("hybrid envelope coherence violated: %+v", hybrid)
	}

	// 5. 短历史（N=10 < 20 @ 95%）退回纯参数法，HistoricalVaR/CVaR 保持 nil。
	short := ComputePortfolioVaRCVaR(PortfolioTailInput{
		Weights: map[string]float64{"000001.SZ": 0.40},
		Returns: map[string][]float64{"000001.SZ": rets[:10]},
		Alpha:   0.05,
	})
	if short.Method != "parametric" || short.HistoricalVaR != nil || short.ParametricCVaR == nil || *short.ParametricCVaR <= *short.ParametricVaR {
		t.Fatalf("short history should use parametric only: %+v", short)
	}

	// 6. VolatilityOverrides 参数法校验精确常系数（单标的 100% 仓位、σ=0.02）：
	//    VaR(95%) = 1.6448536 * 0.02 = 0.032897；CVaR(95%) = 2.0627128 * 0.02 = 0.041254。
	paramOnly := ComputePortfolioVaRCVaR(PortfolioTailInput{
		Weights:             map[string]float64{"000001.SZ": 1.0},
		VolatilityOverrides: map[string]float64{"000001.SZ": 0.02},
		Alpha:               0.05,
	})
	if paramOnly.Method != "parametric" || math.Abs(*paramOnly.VaR-1.64485362695*0.02) > 1e-5 || math.Abs(*paramOnly.CVaR-2.0627128075*0.02) > 1e-5 {
		t.Fatalf("parametric VaR/CVaR formula mismatch: %+v", paramOnly)
	}

	// 7. CheckPortfolioCVaRBudget：增量买单超 2.5% CVaR 预算拦截，预算内放行，缺数据 Fail-Closed，卖出永远放行。
	preIn := PortfolioTailInput{
		Weights:             map[string]float64{"000001.SZ": 0.40},
		VolatilityOverrides: map[string]float64{"000001.SZ": 0.02, "600519.SH": 0.03},
		Alpha:               0.05,
	}
	okDec := CheckPortfolioCVaRBudget(preIn, "600519.SH", 0.05, 0.025)
	if !okDec.Allowed {
		t.Fatalf("within 2.5%% CVaR budget should pass: %+v", okDec)
	}
	rejDec := CheckPortfolioCVaRBudget(preIn, "600519.SH", 0.40, 0.025)
	if rejDec.Allowed || !strings.Contains(rejDec.Reason, "CVaR") {
		t.Fatalf("breaching 2.5%% CVaR budget must reject: %+v", rejDec)
	}
	sellDec := CheckPortfolioCVaRBudget(preIn, "000001.SZ", -0.20, 0.001)
	if !sellDec.Allowed {
		t.Fatalf("sells/reductions must always pass CVaR budget: %+v", sellDec)
	}
	failClosed := CheckPortfolioCVaRBudget(PortfolioTailInput{Weights: map[string]float64{}}, "300750.SZ", 0.10, 0.025)
	if failClosed.Allowed || !strings.Contains(failClosed.Reason, "Fail-Closed") {
		t.Fatalf("missing vol/returns with active CVaR budget must fail-closed: %+v", failClosed)
	}
}
