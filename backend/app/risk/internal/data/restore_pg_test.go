package data

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"server/pkg/risk"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

// 重启恢复依赖审计、委托、成交和日线四张表的真实查询，用隔离库跑一遍。
func TestRestoreDayAndHoldingHistoryPG(t *testing.T) {
	c := alertRulePGClient(t)
	ctx := context.Background()
	repo := NewRepo(c, log.NewStdLogger(io.Discard))
	for _, del := range []func(context.Context) (int, error){
		c.RiskCheck.Delete().Exec, c.TradeOrder.Delete().Exec, c.TradeFill.Delete().Exec, c.MarketData.Delete().Exec, c.StockBasic.Delete().Exec,
	} {
		if _, err := del(ctx); err != nil {
			t.Fatal(err)
		}
	}
	day := func(d, h int) time.Time { return time.Date(2026, 10, d, h, 0, 0, 0, tradecal.Shanghai()) }
	check := func(id, account, side string, req, final int, ok bool, at time.Time) {
		c.RiskCheck.Create().SetClientOrderID(id).SetAccountType(account).SetSymbol("000001.SZ").SetSide(side).SetSource("auto").
			SetPrice(10).SetVolumeReq(req).SetVolumeFinal(final).SetApproved(ok).
			SetResults(json.RawMessage("[]")).SetInput(json.RawMessage("{}")).SetCreatedAt(at).SaveX(ctx)
	}
	check("old", "SIM", "buy", 100, 100, true, day(8, 10))
	check("a", "LIVE", "buy", 500, 400, true, day(9, 10))
	check("a", "LIVE", "buy", 400, 400, true, day(9, 11)) // 确认时的第二行
	check("s", "SIM", "sell", 100, 100, true, day(9, 10))
	check("no", "SIM", "buy", 100, 0, false, day(9, 10))
	order := func(id, book, status, reason string, at time.Time) {
		c.TradeOrder.Create().SetClientOrderID(id).SetBook(book).SetSymbol("000001.SZ").SetSide("buy").SetStatus(status).
			SetReason(reason).SetPrice(10).SetVolume(100).SetCreatedAt(at).SetUpdatedAt(at).SaveX(ctx)
	}
	order("c1", "paper", "cancelled", "已撤", day(9, 10))
	order("c2", "paper", "cancelled", "已撤", day(8, 10))
	order("c3", "live", "cancelled", "确认超时作废", day(9, 10))
	order("c4", "live", "cancelled", "柜台已撤", day(9, 10))

	st, err := repo.RestoreDay(ctx, day(9, 0))
	if err != nil {
		t.Fatal(err)
	}
	if st.Buys[risk.LIVE] != 1 || st.Buys[risk.SIM] != 0 || st.Cancels[risk.SIM] != 1 || st.Cancels[risk.LIVE] != 1 {
		t.Fatalf("%+v", st)
	}
	if len(st.Orders) != 3 || st.Orders[0].Order.Volume != 500 && st.Orders[1].Order.Volume != 500 {
		t.Fatalf("%+v", st.Orders)
	}

	fill := func(sym, side string, qty int, price float64, at time.Time) {
		c.TradeFill.Create().SetClientOrderID("f").SetBook("paper").SetSymbol(sym).SetSide(side).SetQty(qty).
			SetPrice(price).SetAmount(price * float64(qty)).SetFee(5).SetCreatedAt(at).SaveX(ctx)
	}
	fill("000001.SZ", "buy", 100, 8, day(1, 10))
	fill("000001.SZ", "sell", 100, 9, day(2, 10))
	fill("000001.SZ", "buy", 200, 10, day(8, 10))
	fill("600519.SH", "buy", 100, 1500, day(8, 10))
	fill("600519.SH", "sell", 100, 1501, day(9, 10))
	for d, close := range map[int]float64{1: 8, 8: 10, 9: 10.4} {
		c.MarketData.Create().SetSymbol("000001.SZ").SetFreq("1d").SetBarTime(day(d, 0)).SetHigh(close + 1).SetClose(close).SetAmount(3e8).SaveX(ctx)
	}
	hist, err := repo.HoldingHistory(ctx, risk.SIM, []string{"000001.SZ", "600519.SH"})
	if err != nil {
		t.Fatal(err)
	}
	h := hist["000001.SZ"]
	if len(hist) != 1 || len(h.Fills) != 1 || h.Fills[0].Price != 10 || len(h.Bars) != 2 || h.Bars[1].High != 11.4 || h.Bars[1].PreClose != 0 {
		t.Fatalf("%+v", hist)
	}
	// 只有日线、没有主数据的票不能出现在参考表里。
	ref, err := repo.RefData(ctx, day(9, 0))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ref["000001.SZ"]; ok {
		t.Fatal("bar without stock_basic must stay unknown")
	}
}
