package core

import (
	"reflect"
	"testing"
	"time"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"server/app/market/internal/biz"
	"server/pkg/events"
	"server/pkg/market"
)

func TestTradeWatchLeaseHandlerRestoresAndReplacesStream(t *testing.T) {
	uc := biz.NewUsecase(nil, nil, nil, biz.Config{}, log.DefaultLogger)
	w := &Worker{uc: uc}
	owner := "trade." + uuid.NewString()
	deliver := func(source string, lease market.TradeWatchLease) {
		env, err := events.New(source, events.SubjectMarketWatchlist, "", lease)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := env.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		w.onWatchlist(&nats.Msg{Subject: events.SubjectMarketWatchlist, Data: raw})
	}
	lease := market.TradeWatchLease{Version: 1, Owner: owner, Symbols: []string{"600519.SH"}, TTLSeconds: 120}
	deliver("other", lease)
	if got := uc.Watch().Symbols(time.Now()); len(got) != 0 {
		t.Fatal("wrong source registered")
	}
	deliver("trade", lease)
	if got := uc.Watch().Symbols(time.Now()); !reflect.DeepEqual(got, lease.Symbols) {
		t.Fatalf("got=%v", got)
	}
	lease.Symbols = []string{"000001.SZ"}
	deliver("trade", lease)
	if got := uc.Watch().Symbols(time.Now()); !reflect.DeepEqual(got, lease.Symbols) {
		t.Fatalf("old symbols retained=%v", got)
	}
	if got := uc.Watch().Symbols(time.Now().Add(121 * time.Second)); len(got) != 0 {
		t.Fatal("expired process retained")
	}
	deliver("trade", lease)
	lease.Symbols = []string{}
	deliver("trade", lease)
	if got := uc.Watch().Symbols(time.Now()); len(got) != 0 {
		t.Fatal("empty ledger did not remove lease")
	}
}

func TestUILeaseAcceptedWithExpiryAndIsolation(t *testing.T) {
	uc := biz.NewUsecase(nil, nil, nil, biz.Config{}, log.DefaultLogger)
	baseNow := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	curNow := baseNow
	w := &Worker{uc: uc, now: func() time.Time { return curNow }}

	deliverUI := func(source string, payload any) {
		env, err := events.New(source, events.SubjectMarketWatchlist, "", payload)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := env.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		w.onWatchlist(&nats.Msg{Subject: events.SubjectMarketWatchlist, Data: raw})
	}

	// 1. 合法 ui_lease（未填 ttl_seconds 时默认 90s），允许非持仓股订阅实时 1m Bar + 盘口
	deliverUI("ui_lease", uiWatchLease{
		Version: 1,
		Owner:   "desktop-tab-1",
		Symbols: []string{"300750.SZ", "510300.SH"},
	})
	if got := uc.Watch().Symbols(baseNow); !reflect.DeepEqual(got, []string{"300750.SZ", "510300.SH"}) {
		t.Fatalf("ui_lease active symbols=%v", got)
	}
	if got := uc.Watch().Symbols(baseNow.Add(89 * time.Second)); len(got) != 2 {
		t.Fatalf("ui_lease expired prematurely at 89s: %v", got)
	}
	if got := uc.Watch().Symbols(baseNow.Add(90 * time.Second)); len(got) != 0 {
		t.Fatalf("ui_lease must expire at 90s: %v", got)
	}

	// 2. ui_lease 与 trade 共存且隔离：ui_lease 不能伪造 trade.* owner 覆盖持仓订阅
	tradeOwner := "trade." + uuid.NewString()
	deliverUI("trade", market.TradeWatchLease{
		Version: 1, Owner: tradeOwner, Symbols: []string{"600519.SH"}, TTLSeconds: 120,
	})
	deliverUI("ui_lease", uiWatchLease{
		Version: 1, Owner: tradeOwner, Symbols: []string{}, TTLSeconds: 90,
	})
	if got := uc.Watch().Symbols(baseNow); !reflect.DeepEqual(got, []string{"600519.SH"}) {
		t.Fatalf("ui_lease spoofed trade owner: %v", got)
	}

	// 3. 显式 TTL 30s 与空列表主动撤销
	deliverUI("ui_lease", uiWatchLease{
		Version: 1, Owner: "ui.chart-2", Symbols: []string{"000001.SZ"}, TTLSeconds: 30,
	})
	if got := uc.Watch().Symbols(baseNow); !reflect.DeepEqual(got, []string{"000001.SZ", "600519.SH"}) {
		t.Fatalf("coexisting leases=%v", got)
	}
	if got := uc.Watch().Symbols(baseNow.Add(31 * time.Second)); !reflect.DeepEqual(got, []string{"600519.SH"}) {
		t.Fatalf("30s ui_lease should expire while 120s trade lease stays: %v", got)
	}

	deliverUI("ui_lease", uiWatchLease{
		Version: 1, Owner: "ui.chart-2", Symbols: []string{"000001.SZ"}, TTLSeconds: 90,
	})
	deliverUI("ui_lease", uiWatchLease{
		Version: 1, Owner: "ui.chart-2", Symbols: []string{}, TTLSeconds: 90,
	})
	if got := uc.Watch().Symbols(baseNow); !reflect.DeepEqual(got, []string{"600519.SH"}) {
		t.Fatalf("empty ui_lease must immediately clear its symbols: %v", got)
	}

	// 4. 负 TTL 或非法代码被拒绝
	deliverUI("ui_lease", uiWatchLease{
		Version: 1, Owner: "ui.bad", Symbols: []string{"INVALID"}, TTLSeconds: 90,
	})
	deliverUI("ui_lease", uiWatchLease{
		Version: 1, Owner: "ui.bad2", Symbols: []string{"000002.SZ"}, TTLSeconds: -5,
	})
	if got := uc.Watch().Symbols(baseNow); !reflect.DeepEqual(got, []string{"600519.SH"}) {
		t.Fatalf("invalid ui_lease must be rejected: %v", got)
	}
}
