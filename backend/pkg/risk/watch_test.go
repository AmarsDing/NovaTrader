package risk

import (
	"testing"
	"time"

	"server/pkg/tradecal"
)

func watchInput(last float64) WatchInput {
	in := base()
	in.Quote = quote("000001.SZ", 10.00)
	in.Quote.Last, in.Quote.Bid1, in.Quote.Ask1 = last, last-0.01, last
	return WatchInput{
		Input: in,
		Holding: Holding{
			Symbol: "000001.SZ", Quantity: 1000, Available: 1000, AvgCost: 10.00,
			StopPrice: 9.50, TakePrice: 11.00, HeldDays: 1,
		},
		High: 10.00,
	}
}

func wantExit(t *testing.T, w WatchInput, trigger string) Exit {
	t.Helper()
	e, ok := WatchPosition(w, Defaults())
	if trigger == "" {
		if ok {
			t.Fatalf("unexpected exit %+v", e)
		}
		return e
	}
	if !ok || e.Trigger != trigger {
		t.Fatalf("want %s, got ok=%v %+v", trigger, ok, e)
	}
	return e
}

func TestWatchTriggers(t *testing.T) {
	wantExit(t, watchInput(10.20), "")
	e := wantExit(t, watchInput(9.50), ExitStopLoss)
	if e.Volume != 1000 || e.Symbol != "000001.SZ" {
		t.Fatalf("%+v", e)
	}

	// 没有止损价时用成本 × 95%。
	w := watchInput(9.51)
	w.Holding.StopPrice = 0
	wantExit(t, w, "")
	w = watchInput(9.50)
	w.Holding.StopPrice = 0
	wantExit(t, w, ExitStopLoss)

	w = watchInput(10.20)
	w.Market.Index5mChange = -0.016
	wantExit(t, w, ExitIndexPlunge)

	w = watchInput(10.20)
	w.NegativeNews = true
	wantExit(t, w, ExitBadNews)

	// 最高 10.60（浮盈 6%），回撤到 10.25（3.3%）。
	w = watchInput(10.25)
	w.High = 10.60
	wantExit(t, w, ExitTrailing)
	w.High = 10.40 // 浮盈未到 5%，不启动移动止盈
	wantExit(t, w, "")

	wantExit(t, watchInput(11.00), ExitTakeProfit)

	// 时间止损只在尾盘。
	w = watchInput(10.05)
	w.Holding.HeldDays = 2
	wantExit(t, w, "")
	w.Session.Late = true
	wantExit(t, w, ExitTimeStop)

	// 止损优先于利空。
	w = watchInput(9.40)
	w.NegativeNews = true
	wantExit(t, w, ExitStopLoss)
}

func TestWatchGuards(t *testing.T) {
	w := watchInput(9.00)
	w.Holding.Available = 0 // 今天买的
	wantExit(t, w, "")

	w = watchInput(9.00)
	w.Holding.FrozenSell = 1000 // 已经在卖
	wantExit(t, w, "")

	w = watchInput(9.00)
	w.Session = tradecal.Session{Phase: tradecal.NoonBreak}
	wantExit(t, w, "")

	w = watchInput(9.00)
	w.Holding.FrozenSell = 400
	if e := wantExit(t, w, ExitStopLoss); e.Volume != 600 {
		t.Fatal(e.Volume)
	}
}

func TestExitPrice(t *testing.T) {
	// 买一 9.49 减 2 个价位。
	e := wantExit(t, watchInput(9.50), ExitStopLoss)
	if e.Price != 9.47 {
		t.Fatal(e.Price)
	}
	// 跌停 9.00，没有买一时挂跌停价。
	w := watchInput(9.00)
	w.Quote.Bid1 = 0
	if e := wantExit(t, w, ExitStopLoss); e.Price != 9.00 {
		t.Fatal(e.Price)
	}
	// 买一 9.10：笼子下限 8.92，跌停 9.00，取高者 9.00。
	w = watchInput(9.11)
	w.Quote.Bid1 = 9.10
	p := Defaults()
	p.ExitSlipTicks = 50
	if e, _ := WatchPosition(w, p); e.Price != 9.00 {
		t.Fatal(e.Price)
	}
	// 出价能直接通过 Check。
	w = watchInput(9.50)
	e = wantExit(t, w, ExitStopLoss)
	in := w.Input
	in.Order = Order{ClientID: "x", Account: SIM, Symbol: e.Symbol, Side: Sell, Price: e.Price, Volume: e.Volume, Source: Watch}
	in.Account.Holdings = map[string]Holding{e.Symbol: w.Holding}
	in.Now = in.Now.Add(time.Millisecond)
	if d := Check(in, Defaults()); !d.Approved {
		t.Fatal(d.Reason)
	}
}

func TestWatchP1LimitUpLockExemption(t *testing.T) {
	sealStrong := 0.025 // 2.5% >= 1.5%
	sealWeak := 0.008   // 0.8% < 1.5%
	dropHigh := 0.78    // 78% > 70%
	leaderTrue := true

	// 1. 强封涨停（SealToFloatMV=2.5%）：豁免 ExitIndexPlunge、ExitTrailing、ExitTakeProfit、ExitTimeStop。
	w := watchInput(11.00)
	w.Quote.Bid1 = 11.00
	w.Quote.Ask1 = 0
	w.High = 12.00 // 模拟旧高点导致 >3% 回撤
	w.Market.Index5mChange = -0.02
	w.Session.Late = true
	w.Holding.HeldDays = 5
	w.SealToFloatMV = &sealStrong
	wantExit(t, w, "")

	// 2. 纯 L1 盘口强封涨停（SealToFloatMV=nil，但 Last==11.00, Bid1==11.00, Ask1==0）：同样豁免。
	wL1 := w
	wL1.SealToFloatMV = nil
	wantExit(t, wL1, "")

	// 3. 封单薄弱（SealToFloatMV=0.8% < 1.5%）：即使 Ask1==0 也不豁免，应正常触发。
	wWeak := w
	wWeak.SealToFloatMV = &sealWeak
	wantExit(t, wWeak, ExitIndexPlunge)

	// 4. 封单 10 秒骤降 78%（>70%）：解除 P1 豁免，恢复触发。
	wCollapse := w
	wCollapse.SealDrop10sPct = &dropHigh
	wantExit(t, wCollapse, ExitIndexPlunge)

	// 5. P0 硬止损与突发利空永不豁免，即使强封涨停也必须触发。
	wBadNews := w
	wBadNews.NegativeNews = true
	wantExit(t, wBadNews, ExitBadNews)

	wStop := w
	wStop.Holding.StopPrice = 11.00
	wantExit(t, wStop, ExitStopLoss)

	// 6. 非涨停标的，但板块龙头封死（LeaderSealed=true）：仅抑制指数误杀 ExitIndexPlunge，不抑制移动止盈。
	wMisprice := watchInput(10.20)
	wMisprice.Market.Index5mChange = -0.02
	wMisprice.LeaderSealed = &leaderTrue
	wantExit(t, wMisprice, "")

	wMisprice.High = 10.65 // 回撤 > 3% → 仍正常触发 ExitTrailing
	wantExit(t, wMisprice, ExitTrailing)
}

// 科创板限价单上限 10 万股：25 万股整仓申报会被 R05 拒，止损要按上限分笔。
func TestWatchSplitsOversizedExit(t *testing.T) {
	in := base()
	in.Quote = quote("688981.SH", 10)
	in.Quote.Last, in.Quote.Bid1, in.Quote.Ask1 = 9.4, 9.39, 9.4
	h := Holding{Symbol: "688981.SH", Quantity: 250_000, Available: 250_000, AvgCost: 10, MarketValue: 2_350_000}
	in.Account.Holdings = map[string]Holding{h.Symbol: h}
	ex, ok := WatchPosition(WatchInput{Input: in, Holding: h, High: 10}, Defaults())
	if !ok || ex.Volume != 100_000 {
		t.Fatalf("%+v", ex)
	}
	in.Order = Order{ClientID: "x", Account: SIM, Symbol: ex.Symbol, Side: Sell, Price: ex.Price, Volume: ex.Volume, Source: Watch}
	check(t, in, Defaults(), "")
}
