package data

import (
	"context"
	"testing"
	"time"

	"server/ent/ledgeradjustment"
	"server/ent/tradefill"
	"server/pkg/risk"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

// 送转后卖出的股数会超过买入：不重放送股，持仓历史会被当成已清仓而丢掉止损锚。
func TestHoldingHistoryReplaysBookedBonusPG(t *testing.T) {
	c := alertRulePGClient(t)
	ctx := context.Background()
	const sym = "600995.SH"
	clean := func() {
		_, _ = c.TradeFill.Delete().Where(tradefill.SymbolEQ(sym)).Exec(ctx)
		_, _ = c.LedgerAdjustment.Delete().Where(ledgeradjustment.Symbol(sym)).Exec(ctx)
	}
	clean()
	t.Cleanup(clean)
	at := func(d, h int) time.Time { return time.Date(2026, 10, d, h, 0, 0, 0, tradecal.Shanghai()) }
	fill := func(id, side string, qty int, price float64, when time.Time) {
		if err := c.TradeFill.Create().SetClientOrderID(id).SetBook("paper").SetSymbol(sym).SetSide(side).SetQty(qty).SetPrice(price).
			SetAmount(price * float64(qty)).SetFee(0).SetCreatedAt(when).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	fill("hb-1", "buy", 1000, 10, at(13, 10))
	fill("hb-2", "sell", 1500, 5, at(15, 10))
	if err := c.LedgerAdjustment.Create().SetBook("paper").SetSymbol(sym).SetExDate("2026-10-15").SetStatus("applied").SetBaseQuantity(1000).SetShareDelta(1000).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := NewRepo(c, log.DefaultLogger).HoldingHistory(ctx, risk.SIM, []string{sym})
	if err != nil {
		t.Fatal(err)
	}
	f := got[sym].Fills
	if len(f) != 3 || !f[1].Bonus || f[1].Qty != 1000 {
		t.Fatalf("%+v", f)
	}
}
