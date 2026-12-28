package data

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"server/app/trade/internal/biz"
	"server/ent/corporateaction"
	"server/ent/exitrule"
	"server/ent/ledgeradjustment"
	"server/ent/position"
	"server/ent/tradetag"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

type allowAll struct{}

func (allowAll) Check(context.Context, biz.CheckIn) (biz.CheckOut, error) {
	return biz.CheckOut{Approved: true}, nil
}

// 真库：送转分红只入账一次，进程重启后也不重复；卖出条件跟着折算。
func TestCorpActionBookedOncePG(t *testing.T) {
	c := accountTestClient(t)
	ctx := context.Background()
	const symbol = "600996.SH"
	loc := tradecal.Shanghai()
	now := time.Now().In(loc)
	if open, err := tradecal.Default.Open(now); err != nil || !open {
		t.Skip("今天不是交易日，日切不会发生")
	}
	today := now.Format("2006-01-02")
	r := NewRepo(c, log.DefaultLogger)
	old, hadCash, err := r.LoadCash(ctx, biz.BookPaper)
	if err != nil {
		t.Fatal(err)
	}
	clean := func() {
		_, _ = c.CorporateAction.Delete().Where(corporateaction.Symbol(symbol)).Exec(ctx)
		_, _ = c.LedgerAdjustment.Delete().Where(ledgeradjustment.Symbol(symbol)).Exec(ctx)
		_, _ = c.Position.Delete().Where(position.Symbol(symbol)).Exec(ctx)
		_, _ = c.ExitRule.Delete().Where(exitrule.Symbol(symbol)).Exec(ctx)
		_, _ = c.TradeTag.Delete().Where(tradetag.TripKey("c1-long-meta")).Exec(ctx)
	}
	clean()
	t.Cleanup(func() {
		clean()
		if hadCash {
			_ = r.Commit(ctx, biz.Batch{Cash: &old})
		}
	})
	if err := r.Commit(ctx, biz.Batch{Cash: &biz.Cash{Book: biz.BookPaper, Cash: 90_000, DayStartDate: today, DayStartEquity: 100_000},
		Positions: []biz.Position{{Book: biz.BookPaper, Symbol: symbol, Quantity: 1000, Available: 1000, AvgCost: 9.5, LastPrice: 10}}}); err != nil {
		t.Fatal(err)
	}
	if err := c.CorporateAction.Create().SetSymbol(symbol).SetExDate(today).SetCashPerShare(0.5).SetBonusPerShare(1).SetPrevClose(10).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.ExitRule.Create().SetBook(biz.BookPaper).SetSymbol(symbol).SetKind(biz.ExitStopLoss).SetPrice(9).SetHighWater(10).
		SetStatus(biz.ExitActive).SetValidUntil(now.AddDate(0, 0, 5)).SetCreatedAt(now.AddDate(0, 0, -2)).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // 第二次是「重启后的新进程」
		e := biz.NewEngine(NewRepo(c, log.DefaultLogger), allowAll{}, biz.Settings{InitialCash: 1_000_000, PaperDaysRequired: 20}, log.DefaultLogger)
		if _, err := e.Snapshot(ctx, "SIM"); err != nil {
			t.Fatal(err)
		}
	}
	pos, _, err := r.LoadPosition(ctx, biz.BookPaper, symbol)
	if err != nil || pos.Quantity != 2000 || pos.Available != 2000 || math.Abs(pos.AvgCost-4.5) > 1e-6 {
		t.Fatalf("%+v %v", pos, err)
	}
	if cash, _, _ := r.LoadCash(ctx, biz.BookPaper); cash.Cash != 90_500 {
		t.Fatalf("%+v", cash)
	}
	done, err := r.ListAdjustments(ctx, biz.BookPaper)
	if err != nil || len(done) == 0 || done[len(done)-1].ShareDelta != 1000 || done[len(done)-1].PriceFactor != 0.475 {
		t.Fatalf("%+v %v", done, err)
	}
	if err := r.SaveAdjustment(ctx, done[len(done)-1]); err == nil {
		t.Fatal("唯一约束必须挡住第二次登记")
	}
	rules, err := r.ActiveExitRules(ctx, biz.BookPaper, symbol)
	if err != nil || len(rules) != 1 || math.Abs(rules[0].Price-4.275) > 0.001 || math.Abs(*rules[0].HighWater-4.75) > 0.001 {
		t.Fatalf("%+v %v", rules, err)
	}

	// 同一个库上顺带验证长附加信息能完整读回。
	o := biz.Order{ClientOrderID: "c1-long-meta", Book: biz.BookPaper, Symbol: symbol, Side: "buy", Status: biz.StatusRejected, Price: 1, Volume: 100,
		IntentID: strings.Repeat("意", 170), ParentOrderID: strings.Repeat("p", 64), Algo: "UVWAP", CreatedAt: now}
	if err := r.Commit(ctx, biz.Batch{Orders: []biz.Order{o}}); err != nil {
		t.Fatal(err)
	}
	got, _, err := r.LoadOrder(ctx, o.ClientOrderID)
	if err != nil || got.ParentOrderID != o.ParentOrderID || got.IntentID != o.IntentID {
		t.Fatalf("%+v %v", got, err)
	}
}
