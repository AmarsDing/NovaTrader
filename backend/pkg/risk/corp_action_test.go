package risk

import (
	"strings"
	"testing"
	"time"

	"server/pkg/tradecal"
)

func shDate(y int, m time.Month, d, h, min, sec int) time.Time {
	return time.Date(y, m, d, h, min, sec, 0, tradecal.Shanghai())
}

func TestCorporateActionFailClosedAndSellsAlwaysPass(t *testing.T) {
	g := NewCorporateActionGuard(DefaultCorpActionConfig())

	// Missing symbol info -> Buy blocked (Fail-Closed).
	d := g.CheckPreTrade(CorpActionCheckInput{
		Symbol: "000001.SZ", Side: Buy, Price: 10.00, Now: now,
	})
	if d.Allowed || d.Reason != CorpActionUnverified {
		t.Fatalf("missing info must fail-closed on buy, got %+v", d)
	}

	// Unverified record -> Buy blocked (Fail-Closed).
	g.Update(CorporateActionInfo{Symbol: "000001.SZ", DataVerified: false})
	d = g.CheckPreTrade(CorpActionCheckInput{
		Symbol: "000001.SZ", Side: Buy, Price: 10.00, Now: now,
	})
	if d.Allowed || d.Reason != CorpActionUnverified {
		t.Fatalf("unverified info must fail-closed on buy, got %+v", d)
	}

	// Sell ALWAYS passes even when unverified or missing!
	d = g.CheckPreTrade(CorpActionCheckInput{
		Symbol: "000001.SZ", Side: Sell, Price: 10.00, Now: now,
	})
	if !d.Allowed {
		t.Fatalf("sell must never be blocked by corp action guard: %+v", d)
	}
}

func TestCorporateActionRightsIssue(t *testing.T) {
	g := NewCorporateActionGuard(DefaultCorpActionConfig())
	recDate := shDate(2026, 10, 9, 0, 0, 0) // Friday 2026-10-09

	g.Update(CorporateActionInfo{
		Symbol:           "600519.SH",
		DataVerified:     true,
		HasRightsIssue:   true,
		RightsRecordDate: &recDate,
		CurrentPrice:     ptrFloat64(1500.0),
	})

	// 1. Before record date (2026-10-08): hard-block new buys.
	preDay := shDate(2026, 10, 8, 10, 0, 0)
	d := g.CheckPreTrade(CorpActionCheckInput{
		Symbol: "600519.SH", Side: Buy, Price: 1500.0, Now: preDay,
	})
	if d.Allowed || d.Reason != CorpActionRightsIssue {
		t.Fatalf("buy before rights record date must be blocked: %+v", d)
	}

	// 2. On record date (2026-10-09 08:30 pre-open): hard-block buys + FORCE EXIT before 14:30.
	recMorning := shDate(2026, 10, 9, 8, 30, 0)
	d = g.CheckPreTrade(CorpActionCheckInput{
		Symbol: "600519.SH", Side: Buy, Price: 1500.0, Now: recMorning,
	})
	if d.Allowed || d.Reason != CorpActionRightsIssue {
		t.Fatalf("buy on rights record date must be blocked: %+v", d)
	}

	rep := g.ScanPreOpen(
		map[string]Holding{"600519.SH": {Symbol: "600519.SH", Quantity: 100, Available: 100}},
		[]string{"600519.SH"},
		recMorning,
	)
	if len(rep.ForceExits) != 1 || rep.ForceExits[0].Reason != CorpActionRightsIssue {
		t.Fatalf("expected 1 rights-issue force exit on record date, got %+v", rep.ForceExits)
	}
	cutoff := rep.ForceExits[0].MustExitBefore
	if cutoff == nil || cutoff.Hour() != 14 || cutoff.Minute() != 30 {
		t.Fatalf("force exit deadline must be 14:30 Shanghai time, got %v", cutoff)
	}
	if _, blocked := rep.BlockedBuys["600519.SH"]; !blocked {
		t.Fatalf("watchlist rights-issue symbol must be in BlockedBuys")
	}

	// 3. After record date (2026-10-12): rights record passed -> buy allowed again.
	postDay := shDate(2026, 10, 12, 10, 0, 0)
	d = g.CheckPreTrade(CorpActionCheckInput{
		Symbol: "600519.SH", Side: Buy, Price: 1500.0, Now: postDay,
	})
	if !d.Allowed {
		t.Fatalf("buy after rights record date should be allowed: %+v", d)
	}
}

func TestCorporateActionHighDividendTaxTrap(t *testing.T) {
	g := NewCorporateActionGuard(DefaultCorpActionConfig())
	// 2026-10-08 Thu -> 2026-10-09 Fri (1) -> 2026-10-12 Mon (2 trading days!)
	// Note: 2026-10-10 Sat is a makeup workday, market is CLOSED per tradecal.
	recDate := shDate(2026, 10, 12, 0, 0, 0)
	g.Update(CorporateActionInfo{
		Symbol:             "601398.SH",
		DataVerified:       true,
		DividendYield:      ptrFloat64(0.045), // 4.5% > 2.5%
		DividendRecordDate: &recDate,
		CurrentPrice:       ptrFloat64(6.00),
	})

	thu := shDate(2026, 10, 8, 10, 0, 0) // 2 trading days before Mon 2026-10-12

	// Short-term (HoldDays <= 15) blocked!
	for _, days := range []int{2, 5, 15} {
		d := g.CheckPreTrade(CorpActionCheckInput{
			Symbol: "601398.SH", Side: Buy, Price: 6.00, ExpectedHoldDays: ptrInt(days), Now: thu,
		})
		if d.Allowed || d.Reason != CorpActionHighDivTax {
			t.Fatalf("holdDays=%d within 2d of high-div record date must block: %+v", days, d)
		}
	}

	// Unknown HoldDays (nil) -> Fail-Closed blocked!
	d := g.CheckPreTrade(CorpActionCheckInput{
		Symbol: "601398.SH", Side: Buy, Price: 6.00, ExpectedHoldDays: nil, Now: thu,
	})
	if d.Allowed || d.Reason != CorpActionHighDivTax {
		t.Fatalf("unknown holdDays must fail-closed on high-div tax trap: %+v", d)
	}

	// Medium/long-term (HoldDays > 15, e.g., 16 or 30) -> allowed!
	d = g.CheckPreTrade(CorpActionCheckInput{
		Symbol: "601398.SH", Side: Buy, Price: 6.00, ExpectedHoldDays: ptrInt(16), Now: thu,
	})
	if !d.Allowed {
		t.Fatalf("holdDays=16 (>15) should pass high-div tax trap: %+v", d)
	}

	// More than 2 trading days before record date (3 trading days out) -> allowed!
	g.Update(CorporateActionInfo{
		Symbol:                      "601398.SH",
		DataVerified:                true,
		DividendYield:               ptrFloat64(0.045),
		DividendTradingDaysToRecord: ptrInt(3),
		CurrentPrice:                ptrFloat64(6.00),
	})
	d = g.CheckPreTrade(CorpActionCheckInput{
		Symbol: "601398.SH", Side: Buy, Price: 6.00, ExpectedHoldDays: ptrInt(3), Now: thu,
	})
	if !d.Allowed {
		t.Fatalf("3 trading days before record date should pass: %+v", d)
	}

	// Dividend yield <= 2.5% (exactly 2.5%) -> allowed!
	g.Update(CorporateActionInfo{
		Symbol:                      "601398.SH",
		DataVerified:                true,
		DividendYield:               ptrFloat64(0.025),
		DividendTradingDaysToRecord: ptrInt(1),
		CurrentPrice:                ptrFloat64(6.00),
	})
	d = g.CheckPreTrade(CorpActionCheckInput{
		Symbol: "601398.SH", Side: Buy, Price: 6.00, ExpectedHoldDays: ptrInt(3), Now: thu,
	})
	if !d.Allowed {
		t.Fatalf("dividend yield 2.5%% (<=2.5%%) should pass: %+v", d)
	}
}

func TestCorporateActionFaceValueDelisting(t *testing.T) {
	g := NewCorporateActionGuard(DefaultCorpActionConfig())

	// Price < 1.20 (1.19) -> hard-block buys.
	g.Update(CorporateActionInfo{
		Symbol:       "000002.SZ",
		DataVerified: true,
		CurrentPrice: ptrFloat64(1.19),
		Low10D:       ptrFloat64(1.10),
	})
	d := g.CheckPreTrade(CorpActionCheckInput{
		Symbol: "000002.SZ", Side: Buy, Price: 1.19, Now: now,
	})
	if d.Allowed || d.Reason != CorpActionFaceValueDelist {
		t.Fatalf("price 1.19 (<1.20) must block: %+v", d)
	}

	// Rebounded to 1.35 CNY, but touched < 1.00 (0.99) in past 10d -> hard-block buys!
	g.Update(CorporateActionInfo{
		Symbol:       "000002.SZ",
		DataVerified: true,
		CurrentPrice: ptrFloat64(1.35),
		Low10D:       ptrFloat64(0.99),
	})
	d = g.CheckPreTrade(CorpActionCheckInput{
		Symbol: "000002.SZ", Side: Buy, Price: 1.35, Now: now,
	})
	if d.Allowed || d.Reason != CorpActionFaceValueDelist {
		t.Fatalf("Low10D 0.99 (<1.00) must block even at 1.35: %+v", d)
	}

	// Price == 1.20 and Low10D == 1.00 -> passes!
	g.Update(CorporateActionInfo{
		Symbol:       "000002.SZ",
		DataVerified: true,
		CurrentPrice: ptrFloat64(1.20),
		Low10D:       ptrFloat64(1.00),
	})
	d = g.CheckPreTrade(CorpActionCheckInput{
		Symbol: "000002.SZ", Side: Buy, Price: 1.20, Now: now,
	})
	if !d.Allowed {
		t.Fatalf("price=1.20 & Low10D=1.00 should pass: %+v", d)
	}
}

func TestCorporateActionUnlockInquiryInvestigation(t *testing.T) {
	g := NewCorporateActionGuard(DefaultCorpActionConfig())

	// Lockup unlock == 5.0% -> allowed.
	g.Update(CorporateActionInfo{
		Symbol:              "300750.SZ",
		DataVerified:        true,
		CurrentPrice:        ptrFloat64(200.0),
		LockupUnlockRatio5D: ptrFloat64(0.05),
	})
	if d := g.CheckPreTrade(CorpActionCheckInput{Symbol: "300750.SZ", Side: Buy, Price: 200.0, Now: now}); !d.Allowed {
		t.Fatalf("5%% unlock should pass: %+v", d)
	}

	// Lockup unlock > 5.0% (5.1%) -> hard-block buys.
	g.Update(CorporateActionInfo{
		Symbol:              "300750.SZ",
		DataVerified:        true,
		CurrentPrice:        ptrFloat64(200.0),
		LockupUnlockRatio5D: ptrFloat64(0.051),
	})
	if d := g.CheckPreTrade(CorpActionCheckInput{Symbol: "300750.SZ", Side: Buy, Price: 200.0, Now: now}); d.Allowed || d.Reason != CorpActionLockupUnlock {
		t.Fatalf("5.1%% unlock must block: %+v", d)
	}

	// Regulatory inquiry -> hard-block buys.
	g.Update(CorporateActionInfo{
		Symbol:            "300750.SZ",
		DataVerified:      true,
		CurrentPrice:      ptrFloat64(200.0),
		RegulatoryInquiry: true,
	})
	if d := g.CheckPreTrade(CorpActionCheckInput{Symbol: "300750.SZ", Side: Buy, Price: 200.0, Now: now}); d.Allowed || d.Reason != CorpActionRegulatoryInquiry {
		t.Fatalf("regulatory inquiry must block: %+v", d)
	}

	// Under investigation -> hard-block buys.
	g.Update(CorporateActionInfo{
		Symbol:             "300750.SZ",
		DataVerified:       true,
		CurrentPrice:       ptrFloat64(200.0),
		UnderInvestigation: true,
	})
	if d := g.CheckPreTrade(CorpActionCheckInput{Symbol: "300750.SZ", Side: Buy, Price: 200.0, Now: now}); d.Allowed || d.Reason != CorpActionInvestigation {
		t.Fatalf("investigation must block: %+v", d)
	}
}

func TestCorporateActionIntegratedInRiskCheckR03(t *testing.T) {
	p := Defaults()

	// Verified clean corporate action passes full R01-R17 chain.
	in := base()
	in.CorporateAction = &CorporateActionInfo{
		Symbol:       "000001.SZ",
		DataVerified: true,
		CurrentPrice: ptrFloat64(10.00),
		Low10D:       ptrFloat64(9.50),
	}
	check(t, in, p, "")

	// Unverified corporate action fails closed at R03.
	in = base()
	in.CorporateAction = &CorporateActionInfo{Symbol: "000001.SZ", DataVerified: false}
	d := check(t, in, p, "R03")
	if !strings.Contains(d.Reason, "未核验") {
		t.Fatalf("expected unverified reason, got: %s", d.Reason)
	}

	// Rights issue fails at R03.
	in = base()
	in.CorporateAction = &CorporateActionInfo{
		Symbol:                    "000001.SZ",
		DataVerified:              true,
		HasRightsIssue:            true,
		RightsTradingDaysToRecord: ptrInt(0),
	}
	d = check(t, in, p, "R03")
	if !strings.Contains(d.Reason, "配股") {
		t.Fatalf("expected rights issue reason, got: %s", d.Reason)
	}

	// Quote Low10D < 1.00 caught at R03 even when info.Low10D is nil.
	in = base()
	in.Quote.Low10D = ptrFloat64(0.98)
	in.CorporateAction = &CorporateActionInfo{
		Symbol:       "000001.SZ",
		DataVerified: true,
	}
	d = check(t, in, p, "R03")
	if !strings.Contains(d.Reason, "面值退市") {
		t.Fatalf("expected face-value delisting reason, got: %s", d.Reason)
	}

	// Sell always passes R03 even with investigation/rights issue!
	in = sellInput(1000, 1000)
	in.CorporateAction = &CorporateActionInfo{
		Symbol:             "000001.SZ",
		DataVerified:       true,
		HasRightsIssue:     true,
		UnderInvestigation: true,
	}
	check(t, in, p, "")
}

func TestCorporateActionIntradayDropNotMaskedByPreOpenSnapshot(t *testing.T) {
	p := Defaults()

	// Pre-open snapshot at 08:30 recorded prev-close CurrentPrice=1.25 and Low10D=1.05 (both safe),
	// then stock crashes intraday to Last=1.15 (< 1.20) -> MUST be blocked at R03!
	in := base()
	in.Order.Symbol = "000002.SZ"
	in.Order.Price = 1.15
	in.Quote = quote("000002.SZ", 1.25)
	in.Quote.Last = 1.15
	in.Quote.Bid1 = 1.14
	in.Quote.Ask1 = 1.15
	in.CorporateAction = &CorporateActionInfo{
		Symbol:       "000002.SZ",
		DataVerified: true,
		CurrentPrice: ptrFloat64(1.25),
		Low10D:       ptrFloat64(1.05),
	}
	d := check(t, in, p, "R03")
	if !strings.Contains(d.Reason, "面值退市") {
		t.Fatalf("intraday drop to 1.15 must not be masked by pre-open 1.25 snapshot, got: %s", d.Reason)
	}

	// Pre-open snapshot recorded CurrentPrice=1.25 and Low10D=1.05, then intraday dips below 1.00
	// (Quote.Low10D=0.98) and bounces to Last=1.22 -> MUST be blocked at R03!
	in = base()
	in.Order.Symbol = "000002.SZ"
	in.Order.Price = 1.22
	in.Quote = quote("000002.SZ", 1.25)
	in.Quote.Last = 1.22
	in.Quote.Bid1 = 1.21
	in.Quote.Ask1 = 1.22
	in.Quote.Low10D = ptrFloat64(0.98)
	in.CorporateAction = &CorporateActionInfo{
		Symbol:       "000002.SZ",
		DataVerified: true,
		CurrentPrice: ptrFloat64(1.25),
		Low10D:       ptrFloat64(1.05),
	}
	d = check(t, in, p, "R03")
	if !strings.Contains(d.Reason, "面值退市") || !strings.Contains(d.Reason, "0.98") {
		t.Fatalf("intraday Low10D=0.98 must not be masked by pre-open 1.05 snapshot, got: %s", d.Reason)
	}

	// Non-positive *info.CurrentPrice (<= 0) must still fail closed even when orderPrice > 0.
	cd := CheckCorporateAction(
		&CorporateActionInfo{Symbol: "000002.SZ", DataVerified: true, CurrentPrice: ptrFloat64(0)},
		"000002.SZ", Buy, 1.50, nil, nil, now, DefaultCorpActionConfig(), tradecal.Default,
	)
	if cd.Allowed || cd.Reason != CorpActionFaceValueDelist {
		t.Fatalf("non-positive info.CurrentPrice must fail-closed, got %+v", cd)
	}
}

func TestCorporateActionSymbolMismatchFailClosed(t *testing.T) {
	p := Defaults()

	// Clean verified snapshot for 600519.SH attached to an order for 000002.SZ -> MUST fail closed!
	in := base()
	in.Order.Symbol = "000002.SZ"
	in.Quote = quote("000002.SZ", 10.00)
	in.CorporateAction = &CorporateActionInfo{
		Symbol:       "600519.SH",
		DataVerified: true,
		CurrentPrice: ptrFloat64(1500.0),
	}
	d := check(t, in, p, "R03")
	if !strings.Contains(d.Reason, "不匹配") {
		t.Fatalf("mismatched CorporateAction.Symbol must fail closed at R03, got: %s", d.Reason)
	}

	// Direct CheckCorporateAction returns CorpActionUnverified on symbol mismatch.
	cd := CheckCorporateAction(
		&CorporateActionInfo{Symbol: "600519.SH", DataVerified: true, CurrentPrice: ptrFloat64(1500.0)},
		"000002.SZ", Buy, 10.00, nil, nil, now, DefaultCorpActionConfig(), tradecal.Default,
	)
	if cd.Allowed || cd.Reason != CorpActionUnverified {
		t.Fatalf("want CorpActionUnverified on symbol mismatch, got %+v", cd)
	}

	// Equivalent normalized symbol format (e.g. sz000001 vs 000001.SZ) matches cleanly.
	cd = CheckCorporateAction(
		&CorporateActionInfo{Symbol: "sz000001", DataVerified: true, CurrentPrice: ptrFloat64(10.00)},
		"000001.SZ", Buy, 10.00, nil, nil, now, DefaultCorpActionConfig(), tradecal.Default,
	)
	if !cd.Allowed {
		t.Fatalf("equivalent normalized symbols should match, got %+v", cd)
	}
}
