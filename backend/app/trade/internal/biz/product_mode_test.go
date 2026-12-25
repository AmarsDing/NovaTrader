package biz

import (
	"context"
	"testing"

	"github.com/go-kratos/kratos/v2/log"

	"server/pkg/productmode"
)

func TestPublicModeStopsAutomaticBuysOnly(t *testing.T) {
	place := func(id, side, source string) Order {
		t.Helper()
		e := NewEngine(NewMemStore(), allow{}, Settings{InitialCash: 1e6}, log.DefaultLogger)
		o, err := e.Place(context.Background(), PlaceRequest{ClientOrderID: id, Account: "SIM", Symbol: "600519.SH", Side: side, Price: 10, Volume: 100, Source: source, Operator: "admin"})
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	const why = "公开研究模式已关闭自动交易"
	if o := place("self", "buy", "auto"); o.Reason == why {
		t.Fatalf("自用模式不受影响：%+v", o)
	}
	productmode.Set(productmode.PublicResearch)
	defer productmode.Set(productmode.SelfUse)
	if o := place("auto", "buy", "auto"); o.Status != StatusRejected || o.Reason != why {
		t.Fatalf("自动买入应拒绝：%+v", o)
	}
	if o := place("exit", "sell", "auto"); o.Reason == why {
		t.Fatalf("自动卖出（止损）不应被模式挡住：%+v", o)
	}
	if o := place("manual", "buy", "manual"); o.Reason == why {
		t.Fatalf("人工模拟单不应被模式挡住：%+v", o)
	}
}
