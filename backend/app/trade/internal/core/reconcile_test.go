package core

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"server/app/trade/internal/biz"
	"server/pkg/accountstate"
	"server/pkg/brokerif"
	"server/pkg/brokerif/qmt"
	"server/pkg/events"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newStubQMTClient(t *testing.T, snap qmt.AccountSnapshot) *qmt.Client {
	t.Helper()
	cli, err := qmt.New(qmt.Config{
		URL:           "http://127.0.0.1:18100",
		AccountID:     snap.AccountID,
		AllowLoopback: true,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			mk := func(payload any) (*http.Response, error) {
				raw, _ := json.Marshal(map[string]any{
					"protocol":   qmt.Protocol,
					"account_id": snap.AccountID,
					"payload":    payload,
				})
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader(raw)),
				}, nil
			}
			switch r.URL.Path {
			case "/v1/qmt/health":
				return mk(qmt.Health{
					Protocol: qmt.Protocol, Mode: "SIM", AccountID: snap.AccountID,
					Connected: true, TerminalReady: true,
				})
			case "/v1/qmt/snapshot":
				snap.ObservedAt = float64(time.Now().Unix())
				if snap.Trades == nil {
					snap.Trades = []qmt.TradeReceipt{}
				}
				if snap.Orders == nil {
					snap.Orders = []qmt.OrderReceipt{}
				}
				if snap.Positions == nil {
					snap.Positions = []brokerif.Position{}
				}
				return mk(snap)
			default:
				return mk(map[string]any{})
			}
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	return cli
}

func TestReconcileDaemonStartupAndGhostOrderHalt(t *testing.T) {
	ctx := context.Background()
	mem := biz.NewMemStore()
	e := biz.NewEngine(mem, allowCheck{}, biz.Settings{InitialCash: 1_000_000}, log.DefaultLogger)
	if err := mem.Commit(ctx, biz.Batch{
		Cash: &biz.Cash{Book: biz.BookLive, Cash: 500_000, DayStartDate: "2026-10-21", DayStartEquity: 500_000},
		Positions: []biz.Position{{
			Book: biz.BookLive, Symbol: "600519.SH", Quantity: 100, Available: 100, AvgCost: 1500,
		}},
	}); err != nil {
		t.Fatal(err)
	}

	// Case 1: Clean startup match via QMT
	cleanCli := newStubQMTClient(t, qmt.AccountSnapshot{
		AccountID: "QMT01",
		Balance:   650_000,
		Available: 500_000,
		Frozen:    0,
		Positions: []brokerif.Position{{Symbol: "600519.SH", Quantity: 100, Available: 100, AvgCost: 1500}},
	})
	daemon := NewReconcileDaemon(e, NewQMTReconcileSource(cleanCli), 7*time.Second, log.DefaultLogger)
	res, err := daemon.ReconcileStartup(ctx)
	if err != nil || !res.Matched || res.OpenHalted {
		t.Fatalf("clean startup reconcile failed: %+v err=%v", res, err)
	}

	// Verify intraday interval clamping [5s, 10s]
	shanghai := time.FixedZone("CST", 8*3600)
	daemon.now = func() time.Time { return time.Date(2026, 10, 21, 10, 30, 0, 0, shanghai) }
	if got := daemon.Interval(); got < 5*time.Second || got > 10*time.Second {
		t.Fatalf("intraday reconcile interval must be in [5s,10s], got %v", got)
	}

	// Case 2: Ghost order appears at broker -> OpenHalted=true
	ghostCli := newStubQMTClient(t, qmt.AccountSnapshot{
		AccountID: "QMT01",
		Balance:   650_000,
		Available: 500_000,
		Frozen:    0,
		Positions: []brokerif.Position{{Symbol: "600519.SH", Quantity: 100, Available: 100, AvgCost: 1500}},
		Orders: []qmt.OrderReceipt{{
			ClientID: "ghost-qmt-1", BrokerOrder: "b-1", Symbol: "000001.SZ", Side: "buy",
			Volume: 100, State: "ACKNOWLEDGED",
		}},
	})
	ghostDaemon := NewReconcileDaemon(e, NewQMTReconcileSource(ghostCli), 5*time.Second, log.DefaultLogger)
	res, err = ghostDaemon.ReconcileOnce(ctx)
	if err != nil || res.Matched || !res.OpenHalted || len(res.GhostOrders) != 1 {
		t.Fatalf("ghost order must halt live opens: %+v err=%v", res, err)
	}
	last, ok := ghostDaemon.LastResult()
	if !ok || !last.OpenHalted {
		t.Fatalf("last result not recorded: %+v ok=%v", last, ok)
	}
}

func TestDualLiveChannelQMTPrimaryAndEMFileFallback(t *testing.T) {
	fixture := newBrokerFixture(t, 0)
	qmtCli := newStubQMTClient(t, qmt.AccountSnapshot{AccountID: "QMT01"})
	qmtCfg := &qmt.Config{
		URL:           "http://127.0.0.1:18100",
		AccountID:     "QMT01",
		AllowLoopback: true,
		Transport:     roundTripFunc(func(r *http.Request) (*http.Response, error) { return nil, io.EOF }),
	}
	_ = qmtCli
	lc := NewDualLiveChannel(qmtCfg, fixture.tradeConfig().GetBrokerFile(), log.DefaultLogger)
	if lc == nil || lc.QMTClient == nil || lc.Client == nil {
		t.Fatalf("expected dual live channel with QMT+EMFile, got %+v", lc)
	}
	// Mark QMT connected -> ActiveBroker routes to qmt
	if err := lc.QMTTracker.Transition(brokerif.Connected, time.Now()); err != nil {
		t.Fatal(err)
	}
	broker := lc.ActiveBroker()
	if broker.ChannelName() != biz.ChannelQMT {
		t.Fatalf("expected QMT primary, got %q", broker.ChannelName())
	}
	// QMT transitions to Down while EMFile is still Idle (not connected) -> fail-closed (no active channel)
	if err := lc.QMTTracker.Transition(brokerif.Down, time.Now()); err != nil {
		t.Fatal(err)
	}
	if broker.ChannelName() != "" {
		t.Fatalf("expected fail-closed empty channel when both QMT is down and EMFile is not ready, got %q", broker.ChannelName())
	}
	// Mark EMFile fallback connected -> ActiveBroker falls back to eastmoney-file
	if err := lc.Tracker.Transition(brokerif.Connected, time.Now()); err != nil {
		t.Fatal(err)
	}
	if broker.ChannelName() != biz.ChannelEMFile {
		t.Fatalf("expected EMFile fallback when QMT is down and EMFile is connected, got %q", broker.ChannelName())
	}
	// Both QMT and EMFile down -> fail-closed again
	if err := lc.Tracker.Transition(brokerif.Down, time.Now()); err != nil {
		t.Fatal(err)
	}
	if broker.ChannelName() != "" {
		t.Fatalf("expected fail-closed empty channel when both primary and fallback are down, got %q", broker.ChannelName())
	}
}

func newStubQMTClientWithEvents(t *testing.T, snapFn func() qmt.AccountSnapshot, evFn func() qmt.EventPollResult) *qmt.Client {
	t.Helper()
	cli, err := qmt.New(qmt.Config{
		URL:           "http://127.0.0.1:18100",
		AccountID:     "QMT01",
		AllowLoopback: true,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			mk := func(payload any) (*http.Response, error) {
				raw, _ := json.Marshal(map[string]any{
					"protocol":   qmt.Protocol,
					"account_id": "QMT01",
					"payload":    payload,
				})
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader(raw)),
				}, nil
			}
			switch r.URL.Path {
			case "/v1/qmt/health":
				return mk(qmt.Health{Protocol: qmt.Protocol, Mode: "LIVE", AccountID: "QMT01", Connected: true, TerminalReady: true, CanOpenLive: true})
			case "/v1/qmt/snapshot":
				s := snapFn()
				s.ObservedAt = float64(time.Now().Unix())
				return mk(s)
			case "/v1/events/poll":
				return mk(evFn())
			default:
				return mk(map[string]any{})
			}
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	return cli
}

func TestQMTReportIngestionCreditsFillAdvancesChaseAndGatesStartupReconcile(t *testing.T) {
	ctx := context.Background()
	mem := biz.NewMemStore()
	e := biz.NewEngine(mem, allowCheck{}, biz.Settings{InitialCash: 1_000_000}, log.DefaultLogger)
	// Seed LIVE baseline cash (matching today's Shanghai trading day) + 1 open buy order + 1 cancelling watch sell order
	today := time.Now().In(tradecal.Shanghai()).Format("2006-01-02")
	if err := mem.Commit(ctx, biz.Batch{
		Cash: &biz.Cash{Book: biz.BookLive, Cash: 100_000, DayStartDate: today, DayStartEquity: 100_000},
		Positions: []biz.Position{{
			Book: biz.BookLive, Symbol: "600519.SH", Quantity: 200, Available: 200, AvgCost: 10.0, LastPrice: 10.0,
		}},
		Orders: []biz.Order{
			{ClientOrderID: "qmt-buy-1", Book: biz.BookLive, Symbol: "000001.SZ", Side: "buy", Status: biz.StatusSubmitted, Price: 10.0, Volume: 100, Channel: biz.ChannelQMT},
			{ClientOrderID: "qmt-watch-1", Book: biz.BookLive, Symbol: "600519.SH", Side: "sell", Status: biz.StatusCancelling, Price: 10.0, Volume: 200, Source: "watch", Operator: "risk", Channel: biz.ChannelQMT},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Expected post-fill cash after 100@10.0 buy (fee = 5.00 commission + 0.01 transfer = 5.01):
	// Wait: use exact DefaultFee() calculation for 000001.SZ (SZ has no transfer fee -> commission min 5.00 + 0.01 = 5.01? Let's compute via engine cash!)
	snap := qmt.AccountSnapshot{
		AccountID: "QMT01",
		Available: 98_994.99,
		Frozen:    0,
		Balance:   100_000,
		Positions: []brokerif.Position{
			{Symbol: "600519.SH", Quantity: 200, Available: 200, AvgCost: 10.0},
			{Symbol: "000001.SZ", Quantity: 100, Available: 0, AvgCost: 10.0},
		},
		Orders: []qmt.OrderReceipt{
			{ClientID: "qmt-buy-1", BrokerOrder: "b1", Symbol: "000001.SZ", Side: "buy", Price: 10.0, Volume: 100, FilledVolume: 100, State: "FILLED"},
			{ClientID: "qmt-watch-1", BrokerOrder: "b2", Symbol: "600519.SH", Side: "sell", Price: 10.0, Volume: 200, FilledVolume: 0, State: "CANCELLED"},
		},
		Trades: []qmt.TradeReceipt{
			{ExecID: "QMT-EX-1", ClientID: "qmt-buy-1", BrokerOrder: "b1", Symbol: "000001.SZ", Side: "buy", Volume: 100, Price: 10.0, Amount: 1000.0},
		},
	}
	evs := qmt.EventPollResult{
		Events: []qmt.BrokerEvent{
			{Seq: 1, Type: "trade", Payload: json.RawMessage(`{"exec_id":"QMT-EX-1","client_id":"qmt-buy-1","symbol":"000001.SZ","side":"buy","volume":100,"price":10.0,"amount":1000.0}`)},
			{Seq: 2, Type: "order", Payload: json.RawMessage(`{"client_id":"qmt-watch-1","symbol":"600519.SH","side":"sell","price":10.0,"volume":200,"filled_volume":0,"state":"CANCELLED"}`)},
		},
		NextSeq: 2,
	}

	cli := newStubQMTClientWithEvents(t, func() qmt.AccountSnapshot { return snap }, func() qmt.EventPollResult { return evs })
	e.AttachLiveBroker(biz.NewQMTLiveBroker(cli))
	qtr := brokerif.NewTracker(time.Now())
	if err := qtr.Transition(brokerif.Connected, time.Now()); err != nil {
		t.Fatal(err)
	}
	lc := &LiveChannel{QMTClient: cli, QMTTracker: qtr}
	r := &Runner{e: e, live: lc, log: log.NewHelper(log.DefaultLogger)}

	// 1) Ingest QMT events & snapshot via reportOnce -> credits fill + advances watch cancel + triggers chase child!
	tick := r.reportOnce(ctx)
	if tick.err != nil || !tick.merged || tick.out.FillsApplied != 1 {
		t.Fatalf("QMT reportOnce failed: %+v err=%v", tick, tick.err)
	}
	buyOrd, err := e.Get(ctx, "qmt-buy-1")
	if err != nil || buyOrd.Status != biz.StatusFilled || buyOrd.Filled != 100 {
		t.Fatalf("QMT fill not credited: %+v err=%v", buyOrd, err)
	}
	watchOrd, err := e.Get(ctx, "qmt-watch-1")
	if err != nil || watchOrd.Status != biz.StatusCancelled {
		t.Fatalf("QMT cancelling order did not reach terminal cancelled: %+v err=%v", watchOrd, err)
	}
	// Chase child qmt-watch-1#1 must have been submitted (rejected by LIVE gate here since LiveEnabled=false, proving chaseResubmitConfirmedLocked fired!)
	if _, err := e.Get(ctx, "qmt-watch-1#1"); err != nil {
		t.Fatalf("expected chase resubmit qmt-watch-1#1 after QMT terminal CANCELLED: %v", err)
	}

	// 2) Align broker cash with exact local cash & verify probeLive gates BrokerConnected on ReconcileStartup AND updates LIVE snapshot status to "matched"
	cash, _, _ := mem.LoadCash(ctx, biz.BookLive)
	snap.Available = cash.Cash
	r.reconcileDaemon = NewReconcileDaemon(e, NewQMTReconcileSource(cli), 7*time.Second, log.DefaultLogger).
		WithPreIngest(NewQMTPreIngest(cli, e))
	if e.BrokerConnected() || e.LiveStartupReconciled() {
		t.Fatal("must start disconnected and unreconciled before probeLive")
	}
	r.probeLive(ctx)
	if !e.BrokerConnected() || !e.LiveStartupReconciled() {
		t.Fatalf("probeLive after clean startup reconcile must open BrokerConnected: connected=%v reconciled=%v", e.BrokerConnected(), e.LiveStartupReconciled())
	}
	if _, err := e.Snapshot(ctx, "LIVE"); err != nil {
		t.Fatal(err)
	}
	evsList := mem.Events()
	var liveSnap accountstate.Snapshot
	for i := len(evsList) - 1; i >= 0; i-- {
		if evsList[i].Subject == events.SubjectTradeAccount {
			liveSnap = evsList[i].Payload.(accountstate.Snapshot)
			break
		}
	}
	if liveSnap.Reconciliation.Status != "matched" {
		t.Fatalf("connected & startup-reconciled LIVE snapshot must report matched, got %+v", liveSnap.Reconciliation)
	}
}

func TestProbeLiveStaysClosedWhenStartupReconcileFails(t *testing.T) {
	ctx := context.Background()
	mem := biz.NewMemStore()
	e := biz.NewEngine(mem, allowCheck{}, biz.Settings{InitialCash: 1_000_000}, log.DefaultLogger)
	if err := mem.Commit(ctx, biz.Batch{
		Cash: &biz.Cash{Book: biz.BookLive, Cash: 100_000, DayStartDate: "2026-10-21", DayStartEquity: 100_000},
	}); err != nil {
		t.Fatal(err)
	}
	// Broker reports 500 CNY cash mismatch -> startup reconcile fails!
	badSnap := qmt.AccountSnapshot{Positions: []brokerif.Position{}, Orders: []qmt.OrderReceipt{}, Trades: []qmt.TradeReceipt{}, AccountID: "QMT01", Available: 99_500, Balance: 99_500}
	cli := newStubQMTClientWithEvents(t, func() qmt.AccountSnapshot { return badSnap }, func() qmt.EventPollResult { return qmt.EventPollResult{} })
	qtr := brokerif.NewTracker(time.Now())
	lc := &LiveChannel{QMTClient: cli, QMTTracker: qtr}
	r := &Runner{e: e, live: lc, log: log.NewHelper(log.DefaultLogger)}
	r.reconcileDaemon = NewReconcileDaemon(e, NewQMTReconcileSource(cli), 7*time.Second, log.DefaultLogger)

	r.probeLive(ctx)
	if e.BrokerConnected() {
		t.Fatal("probeLive must NOT flip BrokerConnected=true when startup reconcile fails")
	}
	view, err := e.Account(ctx, "LIVE")
	if err != nil || !view.OpenHalted {
		t.Fatalf("failed startup reconcile must set OpenHalted=true: %+v err=%v", view, err)
	}
}

func TestRunnerTickCashRepo(t *testing.T) {
	ctx := context.Background()
	mem := biz.NewMemStore()
	e := biz.NewEngine(mem, allowCheck{}, biz.Settings{InitialCash: 350_000}, log.DefaultLogger)
	r := &Runner{
		e:   e,
		log: log.NewHelper(log.DefaultLogger),
		now: func() time.Time { return time.Date(2026, 10, 22, 15, 5, 0, 0, tradecal.Shanghai()) },
	}
	gc, r001 := 2.60, 2.40
	res, err := r.TickCashRepo(ctx, biz.RepoQuotes{GC001RatePct: &gc, R001RatePct: &r001})
	if err != nil || !res.DryRun || res.Executed || len(res.Legs) != 2 {
		t.Fatalf("Runner.TickCashRepo unexpected result: %+v err=%v", res, err)
	}
}
