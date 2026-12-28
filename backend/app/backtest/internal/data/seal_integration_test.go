package data

import (
	"context"
	"math"
	"testing"
	"time"

	"server/ent/limitpool"
	"server/ent/stockdailybasic"
	"server/pkg/backtest"
)

// 封单额 0 是列缺省值，流通市值缺失也算不出比例，两种都不能返回成 0。
func TestPostgresSealRatiosSkipMissing(t *testing.T) {
	client, ctx := datasetClient(t), context.Background()
	day, _ := backtest.ParseDay("2025-03-05")
	clean := func() {
		client.LimitPool.Delete().Where(limitpool.TradeDate(day)).ExecX(ctx)
		client.StockDailyBasic.Delete().Where(stockdailybasic.TradeDate(day)).ExecX(ctx)
	}
	clean()
	t.Cleanup(clean)
	pool := func(sym, kind string, seal float64) {
		client.LimitPool.Create().SetTradeDate(day).SetSymbol(sym).SetPool(kind).SetSealAmount(seal).ExecX(ctx)
	}
	pool("600001.SH", "up", 3e7)
	pool("600002.SH", "up", 0)
	pool("600003.SH", "up", 3e7)
	pool("600004.SH", "broken", 3e7)
	avail := day.Add(17 * time.Hour)
	for _, s := range []string{"600001.SH", "600002.SH", "600004.SH"} {
		client.StockDailyBasic.Create().SetTradeDate(day).SetSymbol(s).SetSource("t").SetCircMv(1e9).SetAvailableAt(avail).SetCollectedAt(avail).ExecX(ctx)
	}
	got, err := NewSource(client).SealRatios(ctx, day, day)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Symbol != "600001.SH" || !got[0].Day.Equal(day) || math.Abs(got[0].Ratio-0.03) > 1e-9 {
		t.Fatalf("seals = %+v", got)
	}
}
