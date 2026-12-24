package rules

import (
	"math"
	"testing"

	"server/pkg/ashare"
)

func TestPriceCageClampingBuyAndSell(t *testing.T) {
	p := DefaultPrice()

	// 1. 近涨停买入：ref=11.80, up=12.10（距涨停 2.48% <= 3%），
	// 主板 +2% 价格笼子上限 = 12.03 < 12.10，EntryHigh 必须钳位在 12.03 避免下游 R04 拒单，
	// 同时跨日 TakeProfit 仍保持 >= entry * 1.15 = 13.57。
	s := firstBoardSnap()
	lv, err := p.Buy(s, 11.80)
	if err != nil {
		t.Fatalf("buy 11.80: %v", err)
	}
	buyCap, err := ashare.Cage(s.Symbol, false, 11.80)
	if err != nil {
		t.Fatal(err)
	}
	if lv.EntryHigh > buyCap+eps || lv.EntryHigh != 12.03 {
		t.Fatalf("near limit-up EntryHigh=%.2f must be clamped to cage=%.2f", lv.EntryHigh, buyCap)
	}
	if lv.TakeProfit < 13.57 {
		t.Fatalf("TakeProfit=%.2f must remain cross-day target", lv.TakeProfit)
	}

	// 2. 显式卖一价 ask1=11.20（买入笼子上限 11.42），ref=11.50 超出笼子 → Entry 与 EntryHigh 均钳位到 11.42
	sAsk := firstBoardSnap()
	sAsk.Factors = map[string]float64{FactorAsk1: 11.20}
	lvAsk, err := p.Buy(sAsk, 11.50)
	if err != nil {
		t.Fatalf("buy with ask1 cage: %v", err)
	}
	if lvAsk.Entry > 11.42+eps || lvAsk.EntryHigh > 11.42+eps {
		t.Fatalf("Entry/EntryHigh must respect ask1 price cage 11.42, got %+v", lvAsk)
	}

	// 3. 激进卖出滑点（5%）下：未钳位 11.45*0.95=10.88 会触发 R04 拒单；
	// 必须钳位至主板卖出价格笼子下限 ashare.Cage("600000.SH", true, 11.45) = 11.23。
	agg := DefaultPrice()
	agg.SellSlipPct = 0.05
	sellPx, err := agg.SellPrice(firstBoardSnap())
	if err != nil {
		t.Fatalf("sell price: %v", err)
	}
	sellFloor, _ := ashare.Cage("600000.SH", true, 11.45)
	if sellPx < sellFloor-eps || sellPx != 11.23 {
		t.Fatalf("SellPrice=%.2f must be clamped to cage floor=%.2f", sellPx, sellFloor)
	}

	// 4. 显式买一价 bid1=11.45 但现价 11.00：SellPriceWithCage 仍守住 bid1 笼子下限 11.23
	sLowLast := firstBoardSnap()
	td := *sLowLast.Today
	td.Close = 11.00
	sLowLast.Today = &td
	pxBid, err := p.SellPriceWithCage(sLowLast, 11.45, 11.46)
	if err != nil {
		t.Fatalf("SellPriceWithCage: %v", err)
	}
	if pxBid != 11.23 {
		t.Fatalf("SellPriceWithCage=%.2f, want 11.23", pxBid)
	}
}

func TestPositionPctVolTarget(t *testing.T) {
	p := DefaultPrice() // BaseCap: high=0.05, normal=0.03

	// 关闭（targetDailyVol <= 0）或 ATR/price 缺失时回退固定仓位
	near(t, "disabled high", p.PositionPctVolTarget(true, 0.5, 10.0, 0), 0.05, 1e-12)
	near(t, "disabled normal", p.PositionPctVolTarget(false, 0.5, 10.0, 0), 0.03, 1e-12)
	near(t, "nan atr fallback", p.PositionPctVolTarget(true, math.NaN(), 10.0, 0.0015), 0.05, 1e-12)

	// 高波动标的：ATR/Price = 6%，targetDailyVol = 0.0015 → 0.0015 / 0.06 = 2.5% < 5%
	near(t, "high vol scaled", p.PositionPctVolTarget(true, 0.60, 10.0, 0.0015), 0.025, 1e-12)

	// 低波动标的：ATR/Price = 2%，0.0015 / 0.02 = 7.5% → 封顶于 BaseCap=5%（普通档 3%）
	near(t, "low vol capped high", p.PositionPctVolTarget(true, 0.20, 10.0, 0.0015), 0.05, 1e-12)
	near(t, "low vol capped normal", p.PositionPctVolTarget(false, 0.20, 10.0, 0.0015), 0.03, 1e-12)

	// LoadPrice 支持读取 m06.target_daily_vol
	loaded := LoadPrice(func(key string) (float64, bool) {
		if key == "m06.target_daily_vol" {
			return 0.0015, true
		}
		return 0, false
	})
	near(t, "loaded TargetDailyVol", loaded.TargetDailyVol, 0.0015, 1e-12)
}
