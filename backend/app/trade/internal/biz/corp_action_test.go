package biz

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"server/pkg/decision"
	"server/pkg/journal"
)

// corpStore 在内存账本上补除权登记；与真库一样按 (账本, 代码, 除权日) 唯一。
type corpStore struct {
	*autoStore
	actions []CorpAction
	done    []LedgerAdjustment
	rebased map[string]float64
}

func (c *corpStore) PendingCorpActions(_ context.Context, book, from, to string) ([]CorpAction, error) {
	var out []CorpAction
	for _, a := range c.actions {
		seen := false
		for _, d := range c.done {
			seen = seen || d.Book == book && d.Symbol == a.Symbol && d.ExDate == a.ExDate
		}
		if !seen && a.ExDate >= from && a.ExDate <= to {
			out = append(out, a)
		}
	}
	return out, nil
}

func (c *corpStore) ListAdjustments(_ context.Context, book string) (out []LedgerAdjustment, _ error) {
	for _, d := range c.done {
		if d.Book == book {
			out = append(out, d)
		}
	}
	return
}

func (c *corpStore) SaveAdjustment(_ context.Context, a LedgerAdjustment) error {
	for _, d := range c.done {
		if d.Book == a.Book && d.Symbol == a.Symbol && d.ExDate == a.ExDate {
			return errors.New("unique violation")
		}
	}
	c.done = append(c.done, a)
	return nil
}

func (c *corpStore) RebaseExitRules(_ context.Context, _, symbol string, _ time.Time, k float64) error {
	c.rebased[symbol] = k
	return nil
}

func corpEngine(t *testing.T, at time.Time, positions ...Position) (*Engine, *corpStore) {
	t.Helper()
	e, auto := newAutoEngine(t)
	c := &corpStore{autoStore: auto, rebased: map[string]float64{}}
	e.store = c
	e.now = func() time.Time { return at }
	for i := range positions {
		positions[i].Book = BookPaper
	}
	if err := c.MemStore.Commit(context.Background(), Batch{Cash: &Cash{Book: BookPaper, Cash: 90_000, DayStartDate: "2026-10-14", DayStartEquity: 100_000}, Positions: positions}); err != nil {
		t.Fatal(err)
	}
	return e, c
}

func TestBonusAndDividendAreBookedOnce(t *testing.T) {
	ctx := context.Background()
	e, c := corpEngine(t, ledgerAt(15, 8, 50), Position{Symbol: "600519.SH", Quantity: 1000, Available: 0, AvgCost: 9.5, LastPrice: 10})
	c.plans["p#1"] = PlanRecord{State: "executed", Snapshot: snapAt(ledgerAt(14, 10, 0)), Plan: planOf("600519.SH", 9, 12)}
	c.actions = []CorpAction{{Symbol: "600519.SH", ExDate: "2026-10-15", Cash: 0.5, Bonus: 1, PrevClose: 10}}
	before := 90_000 + 1000*10.0
	for i := 0; i < 3; i++ { // 重复快照、重启（换引擎状态）都不能重复入账
		e.corpActionAt = nil
		view, err := e.Snapshot(ctx, "SIM")
		if err != nil {
			t.Fatal(err)
		}
		if math.Abs(view.Equity-before) > 0.01 {
			t.Fatalf("第 %d 次：除权不该改变权益，%.2f -> %.2f", i+1, before, view.Equity)
		}
	}
	pos, _, _ := c.LoadPosition(ctx, BookPaper, "600519.SH")
	cash, _, _ := c.LoadCash(ctx, BookPaper)
	// 成本 9500 - 红利 500 = 9000，摊到 2000 股；日切时昨日持仓全部可卖。
	if pos.Quantity != 2000 || pos.Available != 2000 || math.Abs(pos.AvgCost-4.5) > 1e-9 || math.Abs(pos.LastPrice-4.75) > 1e-9 {
		t.Fatalf("%+v", pos)
	}
	if cash.Cash != 90_500 || cash.RealizedPnL != 0 || cash.DayStartEquity != before {
		t.Fatalf("%+v", cash)
	}
	s := latestState(t, c.MemStore)
	h := s.Holdings[0]
	if !h.ExAdjusted || math.Abs(h.StopPrice-9*0.475) > 1e-9 || math.Abs(h.TakePrice-12*0.475) > 1e-9 || c.rebased["600519.SH"] != 0.475 {
		t.Fatalf("止损止盈要跟着折算，并告诉风控别再折：%+v %v", h, c.rebased)
	}
	if len(c.done) != 1 || c.done[0].Status != AdjustApplied || !strings.Contains(c.done[0].Note, "红利税") {
		t.Fatalf("%+v", c.done)
	}
}

func TestLateCorpActionUsesRecordDateHolding(t *testing.T) {
	ctx := context.Background()
	// 除权日上午先卖了 400 股、又买了 200 股，中午才取到方案：权益按登记日的 1000 股算。
	e, c := corpEngine(t, ledgerAt(15, 11, 45), Position{Symbol: "600519.SH", Quantity: 800, Available: 600, AvgCost: 9, LastPrice: 5.05})
	cash, _, _ := c.LoadCash(ctx, BookPaper)
	cash.DayStartDate = "2026-10-15"
	if err := c.MemStore.Commit(ctx, Batch{Cash: &cash, Fills: []Fill{
		{Book: BookPaper, Symbol: "600519.SH", Side: "buy", Qty: 1000, Price: 9, CreatedAt: ledgerAt(13, 10, 0)},
		{Book: BookPaper, Symbol: "600519.SH", Side: "sell", Qty: 400, Price: 5, CreatedAt: ledgerAt(15, 10, 0)},
		{Book: BookPaper, Symbol: "600519.SH", Side: "buy", Qty: 200, Price: 5, CreatedAt: ledgerAt(15, 10, 5)},
	}}); err != nil {
		t.Fatal(err)
	}
	c.actions = []CorpAction{{Symbol: "600519.SH", ExDate: "2026-10-15", Bonus: 1, PrevClose: 10}}
	if _, err := e.Snapshot(ctx, "SIM"); err != nil {
		t.Fatal(err)
	}
	pos, _, _ := c.LoadPosition(ctx, BookPaper, "600519.SH")
	if pos.Quantity != 1800 || pos.Available != 1600 || pos.LastPrice != 5.05 {
		t.Fatalf("%+v", pos)
	}
}

func TestRightsIssueAndUnknownAreNotGuessed(t *testing.T) {
	ctx := context.Background()
	e, c := corpEngine(t, ledgerAt(15, 8, 50), Position{Symbol: "600519.SH", Quantity: 1000, AvgCost: 9.5, LastPrice: 10})
	c.actions = []CorpAction{{Symbol: "600519.SH", ExDate: "2026-10-15", Cash: 0.5, Rights: 0.3, RightsPrice: 6, PrevClose: 10}}
	if _, err := e.Snapshot(ctx, "SIM"); err != nil {
		t.Fatal(err)
	}
	pos, _, _ := c.LoadPosition(ctx, BookPaper, "600519.SH")
	cash, _, _ := c.LoadCash(ctx, BookPaper)
	if pos.Quantity != 1000 || cash.Cash != 90_000 || len(c.done) != 1 || c.done[0].Status != AdjustManual || c.done[0].PriceFactor != 1 {
		t.Fatalf("%+v %+v %+v", pos, cash, c.done)
	}
	if latestState(t, c.MemStore).Holdings[0].ExAdjusted {
		t.Fatal("没入账就不能告诉风控已调整，否则止损不再折算")
	}
}

func TestLiveLedgerOnlyExplainsCorpAction(t *testing.T) {
	ctx := context.Background()
	e, c := corpEngine(t, ledgerAt(15, 9, 0))
	if err := c.MemStore.Commit(ctx, Batch{Cash: &Cash{Book: BookLive, Cash: 10_000, DayStartDate: "2026-10-15", DayStartEquity: 20_000},
		Positions: []Position{{Book: BookLive, Symbol: "600519.SH", Quantity: 1000, Available: 1000, AvgCost: 10, LastPrice: 10}}}); err != nil {
		t.Fatal(err)
	}
	c.actions = []CorpAction{{Symbol: "600519.SH", ExDate: "2026-10-15", Cash: 0.5, Bonus: 1, PrevClose: 10}}
	res, err := e.ReconcileThreeWay(ctx, ThreeWayReconcileInput{Account: "LIVE", Channel: ChannelEMFile, AsOf: ledgerAt(15, 9, 0), PositionsReady: true, CashReady: true, OrdersReady: true, TradesReady: true,
		Positions: []RemotePosition{{Symbol: "600519.SH", Quantity: 2000, Available: 2000}}, Cash: BrokerCash{Available: 10_500}})
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(res.AllDiffs, "\n")
	if !strings.Contains(all, "除权送转 1000 股相符") || !strings.Contains(all, "现金红利 500.00 元相符") || res.Matched {
		t.Fatalf("要归类但不能自动放行：%s", all)
	}
	pos, _, _ := c.LoadPosition(ctx, BookLive, "600519.SH")
	cash, _, _ := c.LoadCash(ctx, BookLive)
	if pos.Quantity != 1000 || cash.Cash != 10_000 || c.done[0].Status != AdjustNotice {
		t.Fatalf("实盘账本不能擅自改：%+v %+v", pos, cash)
	}
}

func TestJournalBasisSurvivesExRights(t *testing.T) {
	b := exBasis{{Symbol: "A", ExDate: "2026-10-15", Status: AdjustApplied, BaseQuantity: 500, ShareDelta: 500, CashDelta: 250, PriceFactor: 0.475}}
	out := b.fills([]journal.Fill{
		{Symbol: "A", Side: "buy", Qty: 1000, Price: 10, Fee: 10, At: ledgerAt(13, 10, 0)},
		{Symbol: "A", Side: "sell", Qty: 500, Price: 11, At: ledgerAt(14, 10, 0)},
		{Symbol: "A", Side: "sell", Qty: 1000, Price: 5, At: ledgerAt(16, 10, 0)},
	})
	trips := journal.BuildTrips(out, nil)
	if len(trips) != 1 || trips[0].Status != "closed" {
		t.Fatalf("%+v", trips)
	}
	// 500*(11-10) + 1000*5 - (500*10 - 250) = 750，买入费用 10。
	if trips[0].PnL == nil || math.Abs(*trips[0].PnL-740) > 1e-6 {
		t.Fatalf("%+v", trips[0])
	}
}

func snapAt(t time.Time) decision.Snapshot { return decision.Snapshot{FormedAt: t} }

func planOf(symbol string, stop, take float64) decision.Plan {
	return decision.Plan{AccountType: "SIM", Symbol: symbol, Side: "buy", StopLoss: stop, TakeProfit: take}
}
