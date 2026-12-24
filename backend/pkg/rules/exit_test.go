package rules

import (
	"math"
	"strings"
	"testing"
)

func TestExitV2MissingVWAPDoesNotTriggerBrokenBoardPartial(t *testing.T) {
	price := DefaultPrice()
	pos := Position{
		Symbol: "600000.SH", Quantity: 1000, Available: 1000,
		AvgCost: 11.60, StopLoss: 10.30, TakeProfit: 13.00, HoldDays: 1,
	}
	brokenSnap := firstBoardSnap()
	brokenSnap.Stage = StageWarm
	// 触及涨停 12.10 后炸板至 11.70（仍在 +5%=11.55 上方）
	brokenSnap.Today = &Bar{Open: 11.50, High: 12.10, Low: 11.50, Close: 11.70, Amount: 4e8, Volume: 3.4e7}

	// VWAP 缺失（nil）：绝不得触发破 VWAP 50% 减仓（「没取到 ≠ 0」）
	decMissing := ExitV2(brokenSnap, pos, ExitContext{
		BrokenMinutes: Float64Ptr(4.0),
		VWAP:          nil,
	}, price)
	if decMissing.Triggered {
		t.Fatalf("missing VWAP must NOT trigger P2 broken-board partial exit, got %+v", decMissing)
	}

	// VWAP 为 NaN：同样按缺失处理，不得触发
	decNaN := ExitV2(brokenSnap, pos, ExitContext{
		BrokenMinutes: Float64Ptr(4.0),
		VWAP:          Float64Ptr(math.NaN()),
	}, price)
	if decNaN.Triggered {
		t.Fatalf("NaN VWAP must NOT trigger P2 broken-board partial exit, got %+v", decNaN)
	}

	// 现价 11.70 高于 VWAP 11.60：未破均价线，不触发
	decAbove := ExitV2(brokenSnap, pos, ExitContext{
		BrokenMinutes: Float64Ptr(4.0),
		VWAP:          Float64Ptr(11.60),
	}, price)
	if decAbove.Triggered {
		t.Fatalf("price above VWAP must NOT trigger P2 broken-board partial exit, got %+v", decAbove)
	}

	// 现价 11.70 低于 VWAP 11.82 且炸板 >= 3 分钟：正常触发 50% 减仓
	decBelow := ExitV2(brokenSnap, pos, ExitContext{
		BrokenMinutes: Float64Ptr(4.0),
		VWAP:          Float64Ptr(11.82),
	}, price)
	if !decBelow.Triggered || decBelow.Tier != ExitTierP2 || decBelow.Plan.ExitKind != ExitBrokenBoardPartial || decBelow.Plan.Shares != 500 {
		t.Fatalf("broken >=3m below VWAP must trigger 50%% exit, got %+v", decBelow)
	}
}

func TestAdaptiveTrailingDrawdownByBoardAndATR(t *testing.T) {
	makeSnap := func(sym string, halfRange float64) Snapshot {
		s := firstBoardSnap()
		s.Symbol = sym
		s.Bars = make([]Bar, 20)
		for i := range s.Bars {
			s.Bars[i] = Bar{Open: 10, High: 10 + halfRange, Low: 10 - halfRange, Close: 10, Volume: 1e7, Amount: 1e8}
		}
		return s
	}

	// 相同 ATR（0.30, peak=10 → ATR/peak=3%）在不同板块：10% < 20% < 30%
	mainLock, mainDD := AdaptiveTrailingParams(makeSnap("600000.SH", 0.15), 10.0, 14)
	chiLock, chiDD := AdaptiveTrailingParams(makeSnap("300750.SZ", 0.15), 10.0, 14)
	bseLock, bseDD := AdaptiveTrailingParams(makeSnap("830799.BJ", 0.15), 10.0, 14)

	near(t, "mainLock", mainLock, 0.06, 1e-9)
	near(t, "chiLock", chiLock, 0.09, 1e-9)
	near(t, "bseLock", bseLock, 0.12, 1e-9)

	near(t, "mainDD", mainDD, 0.045, 1e-9)
	near(t, "chiDD", chiDD, 0.0675, 1e-9)
	near(t, "bseDD", bseDD, 0.09, 1e-9)
	if !(mainDD < chiDD && chiDD < bseDD) {
		t.Fatalf("expected board-scaled drawdown main < chinext < bse, got %.4f %.4f %.4f", mainDD, chiDD, bseDD)
	}

	// 极低 ATR 触发下限（主板 2.5%，创业板 3.75%，北交所 5.0%）
	_, mainFloor := AdaptiveTrailingParams(makeSnap("600000.SH", 0.01), 10.0, 14)
	_, chiFloor := AdaptiveTrailingParams(makeSnap("300750.SZ", 0.01), 10.0, 14)
	_, bseFloor := AdaptiveTrailingParams(makeSnap("830799.BJ", 0.01), 10.0, 14)
	near(t, "mainFloor", mainFloor, 0.025, 1e-9)
	near(t, "chiFloor", chiFloor, 0.0375, 1e-9)
	near(t, "bseFloor", bseFloor, 0.05, 1e-9)

	// 极高 ATR 触发上限（主板 8%，创业板 12%，北交所 16%）
	_, mainCap := AdaptiveTrailingParams(makeSnap("600000.SH", 0.50), 10.0, 14)
	_, chiCap := AdaptiveTrailingParams(makeSnap("300750.SZ", 0.50), 10.0, 14)
	_, bseCap := AdaptiveTrailingParams(makeSnap("830799.BJ", 0.50), 10.0, 14)
	near(t, "mainCap", mainCap, 0.08, 1e-9)
	near(t, "chiCap", chiCap, 0.12, 1e-9)
	near(t, "bseCap", bseCap, 0.16, 1e-9)

	// 实战对比：创业板 20% 标的高点 12.00（浮盈 +20%）回撤 5.5% 至 11.34，
	// 创业板自适应回撤阈值 6.75% 不会误洗；相同 ATR 主板阈值 4.95%（peak=10.90, ATR=0.36）在回撤 5.5% 至 10.30 时触发锁利。
	price := DefaultPrice()
	chiSnap := makeSnap("300750.SZ", 0.18) // ATR=0.36, peak=12 → ATR/peak=3%, dd=6.75%
	chiSnap.Stage = StageWarm
	chiSnap.Today = &Bar{Open: 11.60, High: 12.00, Low: 11.30, Close: 11.34}
	pos := Position{Symbol: "300750.SZ", Quantity: 1000, Available: 1000, AvgCost: 10.00, HoldDays: 1}
	if dec := ExitV2(chiSnap, pos, ExitContext{PeakPrice: Float64Ptr(12.00)}, price); dec.Triggered {
		t.Fatalf("ChiNext 5.5%% pullback below 6.75%% adaptive threshold should NOT trigger, got %+v", dec)
	}
	mainSnap := makeSnap("600000.SH", 0.18)
	mainSnap.Stage = StageWarm
	mainSnap.Today = &Bar{Open: 10.80, High: 10.90, Low: 10.28, Close: 10.30} // peak=10.90(+9%), last=10.30(-5.50% > 4.95%)
	mainPos := Position{Symbol: "600000.SH", Quantity: 1000, Available: 1000, AvgCost: 10.00, HoldDays: 1}
	if dec := ExitV2(mainSnap, mainPos, ExitContext{PeakPrice: Float64Ptr(10.90)}, price); !dec.Triggered || dec.Plan.ExitKind != ExitTrailingVWAP {
		t.Fatalf("Main board 5.50%% pullback above 4.95%% adaptive threshold should trigger, got %+v", dec)
	}
}

func TestCalcSellSharesSub200AndLotRules(t *testing.T) {
	// 1. 150 股（含 50 股碎股尾数）减仓 50%：应卖出 50 股碎股保留 100 股整手，绝不静默清仓 150 股
	shares, esc := CalcSellShares("600000.SH", 150, 0.5, true)
	if shares != 50 || esc {
		t.Fatalf("150 shares * 50%% = (%d, %v), want (50, false)", shares, esc)
	}
	// 2. 180 股减仓 70%（目标 126）：应卖出 100 股（最近合法部分卖单），不静默全清
	shares, esc = CalcSellShares("600000.SH", 180, 0.7, true)
	if shares != 100 || esc {
		t.Fatalf("180 shares * 70%% = (%d, %v), want (100, false)", shares, esc)
	}
	// 3. 仅 100 股单手：StrictPartialTrim (allowFullFallback=false) 绝不静默全清
	shares, esc = CalcSellShares("600000.SH", 100, 0.5, false)
	if shares != 0 || esc {
		t.Fatalf("strict partial trim on 100 shares = (%d, %v), want (0, false)", shares, esc)
	}
	// 4. 仅 100 股单手且允许回退时：显式标记 escalated=true，ExitV2 同步 SellRatio=1.0 与原因说明
	price := DefaultPrice()
	brokenSnap := firstBoardSnap()
	brokenSnap.Stage = StageWarm
	brokenSnap.Today = &Bar{Open: 11.50, High: 12.10, Low: 11.50, Close: 11.70}
	pos100 := Position{Symbol: "600000.SH", Quantity: 100, Available: 100, AvgCost: 11.60, HoldDays: 1}
	decStrict := ExitV2(brokenSnap, pos100, ExitContext{
		BrokenMinutes:     Float64Ptr(4.0),
		VWAP:              Float64Ptr(11.82),
		StrictPartialTrim: true,
	}, price)
	if decStrict.Triggered {
		t.Fatalf("StrictPartialTrim must suppress unsplittable 100-share partial trim, got %+v", decStrict)
	}
	decEsc := ExitV2(brokenSnap, pos100, ExitContext{
		BrokenMinutes: Float64Ptr(4.0),
		VWAP:          Float64Ptr(11.82),
	}, price)
	if !decEsc.Triggered || decEsc.Plan.Shares != 100 || !decEsc.EscalatedToFull || decEsc.SellRatio != 1.0 || !strings.Contains(decEsc.Plan.Reason, "不足200股") {
		t.Fatalf("escalated 100-share exit must set EscalatedToFull=true, SellRatio=1.0 and explicit reason, got %+v", decEsc)
	}

	// 5. 小比例减仓（30% < 50%）在 100 股时即使 allowFullFallback=true 也不得升级清仓
	shares, esc = CalcSellShares("600000.SH", 100, 0.3, true)
	if shares != 0 || esc {
		t.Fatalf("100 shares * 30%% must return (0, false), got (%d, %v)", shares, esc)
	}

	// 6. 科创板（>=200 股支持 1 股步长）：350 股 * 70% = 245 股
	shares, esc = CalcSellShares("688001.SH", 350, 0.7, false)
	if shares != 245 || esc {
		t.Fatalf("STAR 350 * 70%% = (%d, %v), want (245, false)", shares, esc)
	}
}
