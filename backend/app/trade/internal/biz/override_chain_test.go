package biz

import (
	"context"
	"testing"
	"time"
)

type chainMarket struct {
	*MemStore
	OverrideLedgerStore
	mk LedgerMarket
}

func (c chainMarket) LedgerMarket(context.Context, string, time.Time, time.Time) (LedgerMarket, error) {
	return c.mk, nil
}

// 改后单只成交 300 股，追价子单补上 500 股：实际线要按 800 股算，子单没结束前不结算。
func TestLedgerCountsChasedChildFills(t *testing.T) {
	ctx := context.Background()
	base := ledgerInput()
	at := base.DecidedAt
	e, mem := newEngine(t, allow{})
	e.now = func() time.Time { return base.Now }
	order := func(id, status string, vol, filled int, price float64) Order {
		return Order{ClientOrderID: id, Book: BookPaper, Symbol: base.Symbol, Side: "buy", Status: status, Price: price, Volume: vol, Filled: filled, CreatedAt: at}
	}
	fill := func(id string, qty int, price float64) Fill {
		return Fill{ClientOrderID: id, Book: BookPaper, Symbol: base.Symbol, Side: "buy", Qty: qty, Price: price, Fee: 5, CreatedAt: at}
	}
	commit := func(childStatus string) {
		if err := mem.Commit(ctx, Batch{Orders: []Order{order("s1-adj", StatusCancelled, 800, 300, 9.98), order("s1-adj#1", StatusCancelled, 500, 100, 9.99), order("s1-adj#2", childStatus, 400, 400, 10)}}); err != nil {
			t.Fatal(err)
		}
	}
	commit(StatusPartial)
	if err := mem.Commit(ctx, Batch{Fills: []Fill{fill("s1-adj", 300, 9.98), fill("s1-adj#1", 100, 9.99), fill("s1-adj#2", 400, 10), fill("s1-adj2", 999, 1)}}); err != nil {
		t.Fatal(err)
	}
	row := OverrideLogEntry{Action: "adjust", CreatedAt: at,
		BeforeJSON: map[string]any{"symbol": base.Symbol, "side": "buy", "price": base.Price, "volume": 1000},
		AfterJSON:  map[string]any{"client_order_id": "s1-adj", "decided_price": 9.98, "decided_volume": 800}}
	store := chainMarket{MemStore: mem, mk: base.Market}
	if _, done, err := e.settleOverride(ctx, store, row, base.Now); err != nil || done {
		t.Fatalf("子单还在途就结算会定格一个错的结果：%v %v", done, err)
	}
	commit(StatusFilled)
	res, done, err := e.settleOverride(ctx, store, row, base.Now)
	if err != nil || !done || res.Actual == nil || res.Actual.Volume != 800 {
		t.Fatalf("%+v %v %v", res.Actual, done, err)
	}
}
