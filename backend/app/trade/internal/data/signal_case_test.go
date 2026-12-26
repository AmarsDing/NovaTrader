package data

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/google/uuid"

	"server/ent"
	"server/ent/marketdata"
	"server/ent/tradesignal"
	"server/pkg/tradecal"
)

// 正反证据的取数走一遍真库：胜率要配上「同一买入日、同样天数」的全市场上涨占比，
// 且只看本信号之前已平仓的同策略记录。
func TestSignalCaseFactsReadsOutcomesWithBaseline(t *testing.T) {
	client := accountTestClient(t)
	ctx := context.Background()
	loc := tradecal.Shanghai()
	tag := uuid.NewString()[:8]
	buy, sell := time.Date(2009, 3, 2, 0, 0, 0, 0, loc), time.Date(2009, 3, 4, 0, 0, 0, 0, loc)
	rows := make([]*ent.MarketDataCreate, 0, 2000)
	for i := range 1000 {
		sym := fmt.Sprintf("%06d.T%d", i, 1)
		last := 9.0
		if i < 600 { // 六成上涨
			last = 11
		}
		rows = append(rows, client.MarketData.Create().SetSymbol(sym).SetFreq("1d").SetBarTime(buy).SetClose(10),
			client.MarketData.Create().SetSymbol(sym).SetFreq("1d").SetBarTime(sell).SetClose(last))
	}
	inDays := marketdata.And(marketdata.FreqEQ("1d"), marketdata.BarTimeIn(buy, sell))
	client.MarketData.Delete().Where(inDays).ExecX(ctx)
	for i := 0; i < len(rows); i += 500 {
		client.MarketData.CreateBulk(rows[i:i+500]...).ExecX(ctx)
	}
	strategy := "case_" + tag
	mk := func(at time.Time) *ent.TradeSignalCreate {
		return client.TradeSignal.Create().SetStrategy(strategy).SetStockCode("600000.SH").SetStockName("测试").
			SetSignalType(tradesignal.SignalTypeBuy).SetSignalTime(at).SetEntryPrice(10).SetStopLoss(9.5).SetTakeProfit(11).
			SetSignalReasoning("t").SetConfidenceScore(0.5)
	}
	t.Cleanup(func() {
		client.MarketData.Delete().Where(inDays).ExecX(ctx)
		client.TradeSignal.Delete().Where(tradesignal.StrategyEQ(strategy)).ExecX(ctx)
	})
	mk(buy.Add(10 * time.Hour)).SetPnlPct(3.2).SetClosedAt(sell.Add(14 * time.Hour)).SaveX(ctx)
	target := mk(sell.Add(15 * time.Hour)).SaveX(ctx)
	mk(sell.Add(34 * time.Hour)).SetPnlPct(-2).SetClosedAt(sell.Add(80 * time.Hour)).SaveX(ctx) // 之后才平仓，不能算进来

	f, err := NewRepo(client, log.DefaultLogger).SignalCaseFacts(ctx, target.ID, sell.Add(15*time.Hour+time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Outcomes) != 1 || !f.Outcomes[0].Win {
		t.Fatalf("outcomes %+v", f.Outcomes)
	}
	if b := f.Outcomes[0].Base; b == nil || *b < 0.599 || *b > 0.601 {
		t.Fatalf("baseline %v", b)
	}
	if f.LastPrice != nil {
		t.Fatal("没有行情时不能给现价")
	}
}
