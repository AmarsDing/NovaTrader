package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"server/app/trade/internal/biz"
	"server/app/trade/internal/service"

	"github.com/go-kratos/kratos/v2/log"
	khttp "github.com/go-kratos/kratos/v2/transport/http"
)

func TestDeskAlgoAndLiveTCARoutes(t *testing.T) {
	mem := biz.NewMemStore()
	engine := biz.NewEngine(mem, allowRisk{}, biz.Settings{InitialCash: 1_000_000}, log.DefaultLogger)

	q := biz.Quote{Open: 100, High: 102, Low: 99, Close: 101, Volume: 500_000, LimitUp: 110, LimitDown: 90}
	if _, err := engine.Place(context.Background(), biz.PlaceRequest{
		ClientOrderID: "tca-ord-1", Account: "SIM", Symbol: "600519.SH", Side: "buy",
		Price: 100.20, Volume: 1000, DecisionPrice: 100.00, ArrivalPrice: 100.10,
		IntervalVWAP: 100.15, MarketIntervalVol: 50_000, Quote: &q,
	}); err != nil {
		t.Fatalf("seed SIM fill: %v", err)
	}

	srv := khttp.NewServer()
	mountDesk(srv, service.NewTradeService(engine, nil, nil))
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	// 1. GET /api/trade/tca/live and /v1/trade/tca/live
	for _, path := range []string{"/api/trade/tca/live?account=SIM", "/v1/trade/tca/live?account=SIM"} {
		body := getJSON(t, ts.URL+path)
		if body["valid_orders"] != float64(1) {
			t.Fatalf("%s expected valid_orders=1, got %#v", path, body)
		}
		if body["total_is_bps"] == nil || body["avg_vwap_slippage_bps"] == nil {
			t.Fatalf("%s expected non-nil IS and VWAP slippage bps, got %#v", path, body)
		}
	}

	// 2. POST /api/trade/algo/plan (ICEBERG dry-run preview)
	planPayload := []byte(`{
		"account": "SIM",
		"symbol": "600519.SH",
		"side": "buy",
		"algo": "ICEBERG",
		"total_volume": 1000,
		"display_qty": 300,
		"quote": {"symbol":"600519.SH","bid1":99.90,"ask1":100.00,"last":100.00,"limit_up":110.0,"limit_down":90.0}
	}`)
	resp, err := http.Post(ts.URL+"/api/trade/algo/plan", "application/json", bytes.NewReader(planPayload))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("algo/plan status %d: %s", resp.StatusCode, raw)
	}
	var planBody map[string]any
	if err := json.Unmarshal(raw, &planBody); err != nil {
		t.Fatal(err)
	}
	if planBody["slice_count"] != float64(4) {
		t.Fatalf("expected 4 iceberg slices (300+300+300+100), got %#v", planBody)
	}

	// 3. POST /api/trade/algo/orders -> GET /api/trade/algo/orders -> POST cancel
	orderPayload := []byte(`{
		"parent_id": "desk-sw-1",
		"account": "SIM",
		"symbol": "600519.SH",
		"side": "buy",
		"algo": "LIMIT_SWEEP",
		"total_volume": 500,
		"sweep_price_type": "best5_cancel",
		"quote": {"symbol":"600519.SH","bid1":99.90,"ask1":100.00,"last":100.00,"limit_up":110.0,"limit_down":90.0}
	}`)
	resp, err = http.Post(ts.URL+"/api/trade/algo/orders", "application/json", bytes.NewReader(orderPayload))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("algo/orders POST status %d: %s", resp.StatusCode, raw)
	}

	// 界面提交的母单必须落在 Runner 驱动的同一个执行器上，否则永远不会派单。
	if _, ok := engine.Algo().GetParent("desk-sw-1"); !ok {
		t.Fatal("desk order did not reach the engine executor that the runner ticks")
	}
	listBody := getJSON(t, ts.URL+"/api/trade/algo/orders?account=SIM")
	ordersList, _ := listBody["orders"].([]any)
	if len(ordersList) != 1 {
		t.Fatalf("expected 1 parent algo order, got %#v", listBody)
	}

	resp, err = http.Post(ts.URL+"/api/trade/algo/orders/desk-sw-1/cancel", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("algo cancel status %d: %s", resp.StatusCode, raw)
	}
	var cancelBody map[string]any
	if err := json.Unmarshal(raw, &cancelBody); err != nil {
		t.Fatal(err)
	}
	if cancelBody["status"] != "cancelled" {
		t.Fatalf("expected cancelled parent status, got %#v", cancelBody)
	}
}
