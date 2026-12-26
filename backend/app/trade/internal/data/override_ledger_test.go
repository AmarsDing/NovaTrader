package data

import (
	"context"
	"testing"
	"time"

	"server/app/trade/internal/biz"
	"server/ent"
	"server/ent/humanoverridelog"
	"server/ent/marketdata"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

func TestOverrideLedgerStorePG(t *testing.T) { checkOverrideLedgerStore(t, accountTestClient(t)) }

func checkOverrideLedgerStore(t *testing.T, c *ent.Client) {
	t.Helper()
	ctx := context.Background()
	r := NewRepo(c, log.DefaultLogger)
	const symbol = "600997.SH"
	clean := func() {
		_, _ = c.HumanOverrideLog.Delete().Where(humanoverridelog.TargetIDEQ("ledger-pg")).Exec(ctx)
		_, _ = c.MarketData.Delete().Where(marketdata.SymbolEQ(symbol)).Exec(ctx)
	}
	clean()
	t.Cleanup(clean)
	at := time.Date(2026, 10, 12, 10, 0, 0, 0, tradecal.Shanghai())
	id, err := r.RecordOverride(ctx, biz.OverrideLogEntry{TargetType: "signal", TargetID: "ledger-pg", Actor: "ada", Action: "veto", CreatedAt: at,
		BeforeJSON: map[string]any{"symbol": symbol, "price": 10.0, "volume": 1000, "snapshot": map[string]any{"signal_id": "7"}}})
	if err != nil {
		t.Fatal(err)
	}
	bar := func(freq string, when time.Time, full bool) {
		q := c.MarketData.Create().SetSymbol(symbol).SetFreq(freq).SetBarTime(when).SetOpen(10).SetHigh(10).SetLow(10).SetVolume(100)
		if full {
			q.SetClose(10).SetPreClose(9.9)
		}
		if err := q.Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	bar("1m", at.Add(time.Minute), true)
	bar("1m", at.Add(2*time.Minute), false) // 缺收盘的行丢弃，不当 0
	bar("1d", time.Date(2026, 10, 12, 0, 0, 0, 0, tradecal.Shanghai()), true)
	mk, err := r.LedgerMarket(ctx, symbol, at, at.AddDate(0, 0, 10))
	if err != nil || len(mk.Minute) != 1 || len(mk.Daily) != 1 || mk.Daily[0].Pre != 9.9 {
		t.Fatalf("%+v %v", mk, err)
	}
	pending := func() (n int) {
		rows, err := r.ListLedgerPending(ctx, at.AddDate(0, 0, 5), 200)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.ID == id {
				n++
			}
		}
		return
	}
	if pending() != 1 {
		t.Fatal("应待结算")
	}
	for _, net := range []float64{1, 2} { // 第二次写入必须无效：账本不可改写
		if err := r.SaveLedger(ctx, id, map[string]any{"net": net}, at.AddDate(0, 0, 8)); err != nil {
			t.Fatal(err)
		}
	}
	row := c.HumanOverrideLog.GetX(ctx, id)
	if row.LedgerJSON["net"] != 1.0 || pending() != 0 {
		t.Fatalf("%+v", row)
	}
}
