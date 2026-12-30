package biz

import (
	"context"
	"server/pkg/tradecal"
	"testing"
	"time"
)

func TestAuditIdentity(t *testing.T) {
	now := time.Date(2026, 10, 21, 10, 0, 0, 0, tradecal.Shanghai())
	ctx := context.Background()
	for _, k := range []string{"same", "symbol", "side", "price", "volume", "filled", "type", "channel", "stale", "missing_id"} {
		e, mem := newLiveEngine(t, &fakeFileBroker{}, now)
		local := Order{ClientOrderID: "test-id", Book: BookLive, Symbol: "600519.SH", Side: "buy", Status: StatusSubmitted, Price: 10, Volume: 100, Channel: ChannelEMFile, CreatedAt: now}
		if err := mem.Commit(ctx, Batch{Orders: []Order{local}}); err != nil {
			t.Fatal(err)
		}
		bo := BrokerOrderReport{SID: "test-id", Symbol: local.Symbol, Side: local.Side, State: "ACKNOWLEDGED", Price: 10, Volume: 100}
		switch k {
		case "type":
			bo.PriceType = "market"
		case "channel":
			local.Channel = ChannelQMT
			if err := mem.Commit(ctx, Batch{Orders: []Order{local}}); err != nil {
				t.Fatal(err)
			}
		case "stale":
			e.now = func() time.Time { return now.Add(time.Minute) }
		case "missing_id":
			bo.SID = ""
		case "symbol":
			bo.Symbol = "000001.SZ"
		case "side":
			bo.Side = "sell"
		case "price":
			bo.Price = 20
		case "volume":
			bo.Volume = 200
		case "filled":
			bo.Filled = 10
		}
		in := ThreeWayReconcileInput{Account: "LIVE", Channel: ChannelEMFile, AsOf: now, PositionsReady: true, CashReady: true, OrdersReady: true, TradesReady: true, Cash: BrokerCash{Available: 999000, Frozen: 1000, Balance: 1000000}, Orders: []BrokerOrderReport{bo}}
		res, err := e.ReconcileThreeWay(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("changed=%s matched=%v halted=%v", k, res.Matched, res.OpenHalted)
		if (k == "same") != res.Matched {
			t.Errorf("unexpected result for %s", k)
		}
	}
}

func TestAuditExecutionIdentity(t *testing.T) {
	now := time.Date(2026, 10, 21, 10, 0, 0, 0, tradecal.Shanghai())
	ctx := context.Background()
	for _, key := range []string{"same", "price", "qty", "side", "symbol", "amount", "kind"} {
		e, mem := newLiveEngine(t, &fakeFileBroker{}, now)
		f := Fill{Book: BookLive, ClientOrderID: "test-exec", ExecID: "ex1", Symbol: "600519.SH", Side: "buy", Qty: 100, Price: 10, Amount: 1000, CreatedAt: now}
		if err := mem.Commit(ctx, Batch{Fills: []Fill{f}}); err != nil {
			t.Fatal(err)
		}
		tr := BrokerExecution{SID: f.ClientOrderID, ExecID: f.ExecID, Kind: "FILL", Symbol: "SHSE.600519", Side: f.Side, Qty: f.Qty, Price: f.Price, Amount: f.Amount}
		switch key {
		case "price":
			tr.Price++
		case "qty":
			tr.Qty++
		case "side":
			tr.Side = "sell"
		case "symbol":
			tr.Symbol = "000001.SZ"
		case "amount":
			tr.Amount++
		case "kind":
			tr.Kind = "invalid"
		}
		in := ThreeWayReconcileInput{Account: "LIVE", Channel: ChannelEMFile, AsOf: now, PositionsReady: true, CashReady: true, OrdersReady: true, TradesReady: true, Cash: BrokerCash{Available: 1000000}, Trades: []BrokerExecution{tr}}
		got, err := e.ReconcileThreeWay(ctx, in)
		if err != nil || got.Matched != (key == "same") {
			t.Fatal(key, got, err)
		}
		t.Logf("execution=%s matched=%v", key, got.Matched)
	}
}

func TestAuditExecutionInvalidAmountNoBooking(t *testing.T) {
	e, mem := reportEngine(t)
	ctx := context.Background()
	seedLiveCash(t, mem, 100000, nil, []Order{{ClientOrderID: "SID1", Book: BookLive, Symbol: "600000.SH", Side: "buy", Status: StatusSubmitted, Price: 10, Volume: 1000}})
	ex := BrokerExecution{Kind: "FILL", SID: "SID1", ExecID: "EX2", Symbol: "SHSE.600000", Side: "buy", Qty: 600, Price: 10, Amount: 4000}
	out, err := e.ApplyBrokerReport(ctx, BrokerReport{Account: "A001", Executions: ReportSection[BrokerExecution]{Ready: true, Records: []BrokerExecution{ex}}})
	cash, ok, readErr := mem.LoadCash(ctx, BookLive)
	if err != nil || readErr != nil || !ok || cash.Cash != 100000 || out.FillsApplied != 0 || out.Malformed != 1 || len(out.Orphans) != 1 || keptOrder(t, mem, "SID1").Filled != 0 {
		t.Fatal(err, out, cash)
	}
}
