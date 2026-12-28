package biz

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"server/pkg/risk"
)

func findLimit(items []LimitItem, key string) LimitItem {
	for _, item := range items {
		if item.Key == key {
			return item
		}
	}
	return LimitItem{Limit: -2, Used: -2, Ratio: -2}
}

func TestLimitsUsage(t *testing.T) {
	r := newRig(t, nil)
	// 权益 100 万，持仓市值 30 万（银行 20 万 + 券商 10 万）
	r.account(1_000_000, 500_000,
		risk.Holding{Symbol: "000001.SZ", Quantity: 20000, Available: 20000, AvgCost: 10, MarketValue: 200_000, Sector: "银行"},
		risk.Holding{Symbol: "600030.SH", Quantity: 10000, Available: 10000, AvgCost: 10, MarketValue: 100_000, Sector: "券商"},
	)

	items := r.e.Limits("")

	single := findLimit(items, "risk.max_single_pct")
	if single.Used != 200_000 {
		t.Fatalf("单票用量 = %v，want 200000", single.Used)
	}
	// HOT 相位系数 1.0：单票上限 = 1e6 * 0.05
	if single.Limit != 50_000 {
		t.Fatalf("单票上限 = %v，want 50000", single.Limit)
	}

	total := findLimit(items, "risk.max_total_pct")
	if total.Used != 300_000 {
		t.Fatalf("总仓用量 = %v，want 300000", total.Used)
	}
	if total.Limit != 800_000 {
		t.Fatalf("总仓上限 = %v，want 800000", total.Limit)
	}
	if total.Ratio < 0.37 || total.Ratio > 0.38 {
		t.Fatalf("总仓占比 = %v，want ≈0.375", total.Ratio)
	}

	sector := findLimit(items, "risk.max_sector_pct")
	if sector.Used != 200_000 {
		t.Fatalf("板块用量 = %v，want 200000（最大单板块）", sector.Used)
	}
	if sector.Limit != 300_000 {
		t.Fatalf("板块上限 = %v，want 300000", sector.Limit)
	}

	buys := findLimit(items, "risk.max_daily_buys")
	if buys.Used != 0 || buys.Limit != 10 {
		t.Fatalf("开仓笔数 = %v/%v，want 0/10", buys.Used, buys.Limit)
	}

	loss := findLimit(items, "risk.daily_loss_pct")
	if loss.Used != 0 {
		t.Fatalf("当日亏损用量 = %v，want 0（权益=开盘权益）", loss.Used)
	}
	if loss.Limit != 0.02 {
		t.Fatalf("亏损上限 = %v，want 0.02", loss.Limit)
	}
}

func TestLimitsDailyLoss(t *testing.T) {
	r := newRig(t, nil)
	// 开盘 100 万，现在 97.9 万 → 亏 2.1%
	r.account(979_000, 500_000)
	items := r.e.Limits("")
	loss := findLimit(items, "risk.daily_loss_pct")
	if loss.Used < 0.020 || loss.Used > 0.022 {
		t.Fatalf("当日亏损用量 = %v，want ≈0.021", loss.Used)
	}
	if loss.Ratio <= 1 {
		t.Fatalf("亏损占比 = %v，want >1（已破线）", loss.Ratio)
	}
}

func TestLimitsAccountFilter(t *testing.T) {
	r := newRig(t, nil)
	r.account(1_000_000, 500_000, risk.Holding{Symbol: "000001.SZ", Quantity: 10000, Available: 10000, AvgCost: 10, MarketValue: 100_000})
	items := r.e.Limits("SIM")
	total := findLimit(items, "risk.max_total_pct")
	if total.Used != 100_000 {
		t.Fatalf("SIM 总仓用量 = %v，want 100000", total.Used)
	}
	// Missing LIVE is unknown, never a confirmed zero-position account.
	live := r.e.Limits("LIVE")
	lt := findLimit(live, "risk.max_total_pct")
	if lt.Used != -1 || lt.Limit != -1 || lt.Ratio != -1 {
		t.Fatalf("LIVE 总仓 = %v/%v，want unknown（无完整快照）", lt.Used, lt.Limit)
	}
}

func TestStaleAccountLimitsAreUnknown(t *testing.T) {
	r := newRig(t, nil)
	r.account(1_000_000, 500_000)
	r.clock = r.clock.Add(61 * time.Second)
	item := findLimit(r.e.Limits("SIM"), "risk.max_total_pct")
	if item.Used != -1 || item.Limit != -1 || item.Ratio != -1 {
		t.Fatal("stale account displayed as live exposure", item)
	}
}

func TestLimitsIsolatesSimAndLive(t *testing.T) {
	repo := &fakeRepo{mode: risk.L1, haveMode: true, params: map[string]string{"risk.live_admitted": "true"}}
	r := newRig(t, repo)
	// SIM 模拟盘 1000 万权益（0% 亏损，10 万持仓）；LIVE 实盘 10 万权益（亏 2.5%，8 万持仓）。
	r.accountFor(risk.SIM, 10_000_000, 10_000_000, 9_900_000,
		risk.Holding{Symbol: "000001.SZ", Quantity: 10000, Available: 10000, AvgCost: 10, MarketValue: 100_000, Sector: "银行"})
	r.accountFor(risk.LIVE, 97_500, 100_000, 17_500,
		risk.Holding{Symbol: "600519.SH", Quantity: 80, Available: 80, AvgCost: 1000, MarketValue: 80_000, Sector: "白酒"})

	// L1 模式下空选择器严格落在 SIM，绝不把 1000 万模拟盘与 10 万实盘混加。
	if book := r.e.ResolveLimitsAccount(""); book != risk.SIM {
		t.Fatalf("L1 default book = %s, want SIM", book)
	}
	simItems := r.e.Limits("")
	if total := findLimit(simItems, "risk.max_total_pct"); total.Used != 100_000 || total.Limit != 8_000_000 {
		t.Fatalf("L1 Limits(\"\") contaminated by LIVE: used=%v limit=%v", total.Used, total.Limit)
	}

	// 切到 L2 实盘模式后，空选择器严格落在 LIVE：实盘 2.5% 亏损不被 SIM 1000 万模拟盘稀释成 0.025%！
	if _, err := r.e.SetMode(context.Background(), "L2", "owner", "go live"); err != nil {
		t.Fatal(err)
	}
	if book := r.e.ResolveLimitsAccount(""); book != risk.LIVE {
		t.Fatalf("L2 default book = %s, want LIVE", book)
	}
	liveItems := r.e.Limits("")
	loss := findLimit(liveItems, "risk.daily_loss_pct")
	if math.Abs(loss.Used-0.025) > 1e-6 {
		t.Fatalf("L2 Limits(\"\") daily loss = %v, want 0.025 (must not be diluted by SIM)", loss.Used)
	}
	if total := findLimit(liveItems, "risk.max_total_pct"); total.Used != 80_000 {
		t.Fatalf("L2 Limits(\"\") total used = %v, want 80000", total.Used)
	}

	// LimitsByBook 返回两本完全隔离的独立限额表。
	byBook := r.e.LimitsByBook()
	if findLimit(byBook[risk.SIM], "risk.max_total_pct").Used != 100_000 {
		t.Fatalf("SIM book mismatch: %+v", byBook[risk.SIM])
	}
	if findLimit(byBook[risk.LIVE], "risk.max_total_pct").Used != 80_000 {
		t.Fatalf("LIVE book mismatch: %+v", byBook[risk.LIVE])
	}
}

func TestLimitsR18HHIAndR19CVaR(t *testing.T) {
	r := newRig(t, nil)
	// 权益 100 万，银行 20 万 + 券商 10 万 → StockHHI = 0.05，SectorHHI = 0.05。
	r.account(1_000_000, 700_000,
		risk.Holding{Symbol: "000001.SZ", Quantity: 20000, Available: 20000, AvgCost: 10, MarketValue: 200_000, Sector: "银行"},
		risk.Holding{Symbol: "600030.SH", Quantity: 10000, Available: 10000, AvgCost: 10, MarketValue: 100_000, Sector: "券商"},
	)

	items := r.e.Limits("SIM")
	shhi := findLimit(items, "risk.max_stock_hhi")
	if math.Abs(shhi.Used-0.05) > 1e-9 || shhi.Limit != risk.DefaultMaxStockHHI {
		t.Fatalf("stock HHI = %+v", shhi)
	}
	sechhi := findLimit(items, "risk.max_sector_hhi")
	if math.Abs(sechhi.Used-0.05) > 1e-9 || sechhi.Limit != risk.DefaultMaxSectorHHI {
		t.Fatalf("sector HHI = %+v", sechhi)
	}

	// 尚未加载收益序列或波动率时，R19 CVaR 严格严守「没取到 ≠ 0」→ Used = -1，Ratio = -1。
	cvar := findLimit(items, "risk.max_portfolio_cvar")
	if cvar.Used != -1 || cvar.Ratio != -1 || cvar.Limit != risk.DefaultMaxPortfolioCVaR {
		t.Fatalf("missing returns must report CVaR Used=-1, got %+v", cvar)
	}

	// 注入历史日收益序列后，R19 CVaR 输出正尾损并携带 method/VaR 口径说明。
	rets := make([]float64, 30)
	for i := range rets {
		if i%2 == 0 {
			rets[i] = 0.015
		} else {
			rets[i] = -0.015
		}
	}
	rets[0] = -0.06
	r.e.UpdateAssetReturns("000001.SZ", rets)
	r.e.UpdateAssetReturns("600030.SH", rets)
	items = r.e.Limits("SIM")
	cvar = findLimit(items, "risk.max_portfolio_cvar")
	if cvar.Used <= 0 || cvar.Ratio <= 0 || !strings.Contains(cvar.Note, "method=hybrid") {
		t.Fatalf("expected positive hybrid CVaR after returns loaded, got %+v", cvar)
	}
}

// 撤单率要能在被 R14 拒之前看到；没有申报时算不出，不能显示 0%。
func TestLimitsShowsCancelRatio(t *testing.T) {
	r := newRig(t, nil)
	r.account(1_000_000, 500_000)
	it := findLimit(r.e.Limits("SIM"), "risk.max_cancel_ratio")
	if it.Used != -1 || it.Limit != r.e.params.MaxCancelRatio {
		t.Fatalf("%+v", it)
	}
	for _, id := range []string{"a", "b", "c", "d"} {
		r.clock = r.clock.Add(time.Second)
		r.account(1_000_000, 500_000)
		r.q.m["000001.SZ"] = r.snap(10)
		if d, _ := r.e.Check(ctxb, buy(id, 100)); !d.Approved {
			t.Fatal(d.Reason)
		}
	}
	r.e.OnOrderAction(OrderActionPayload{AccountType: "SIM", ClientID: "a", Status: "cancelled"})
	if it = findLimit(r.e.Limits("SIM"), "risk.max_cancel_ratio"); it.Used != 0.25 || !strings.Contains(it.Note, "撤 1 / 报 4") {
		t.Fatalf("%+v", it)
	}
	if live := findLimit(r.e.Limits("LIVE"), "risk.max_cancel_ratio"); live.Used != -1 {
		t.Fatalf("两本账不能混算：%+v", live)
	}
	// 有持仓却没有收益数据：R19 是「未核对」，不是 0 风险。
	r.account(1_000_000, 500_000, risk.Holding{Symbol: "000001.SZ", Quantity: 100, Available: 100, AvgCost: 10, MarketValue: 1000})
	if cvar := findLimit(r.e.Limits("SIM"), "risk.max_portfolio_cvar"); cvar.Used != -1 || !strings.Contains(cvar.Note, risk.Unchecked) {
		t.Fatalf("%+v", cvar)
	}
}
