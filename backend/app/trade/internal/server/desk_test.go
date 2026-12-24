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

type allowRisk struct{}

func (allowRisk) Check(context.Context, biz.CheckIn) (biz.CheckOut, error) {
	return biz.CheckOut{Approved: true}, nil
}

func TestDeskRoutes(t *testing.T) {
	mem := biz.NewMemStore()
	engine := biz.NewEngine(mem, allowRisk{}, biz.Settings{InitialCash: 1_000_000}, log.DefaultLogger)
	q := biz.Quote{Open: 10, High: 10.2, Low: 9.9, Close: 10.05, Volume: 100000, LimitUp: 11, LimitDown: 9}
	if _, err := engine.Place(context.Background(), biz.PlaceRequest{
		ClientOrderID: "d1", Account: "SIM", Symbol: "600519.SH", Side: "buy",
		Price: 10.05, Volume: 100, Quote: &q,
		SignalID: "42", StrategyVersion: "9",
	}); err != nil {
		t.Fatal(err)
	}
	srv := khttp.NewServer()
	mountDesk(srv, service.NewTradeService(engine, nil, nil))
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	orders := getJSON(t, ts.URL+"/v1/trade/orders?account=SIM")
	list, _ := orders["orders"].([]any)
	if len(list) != 1 {
		t.Fatalf("orders %#v", orders)
	}
	row, _ := list[0].(map[string]any)
	if row["signal_id"] != "42" || row["strategy_version"] != "9" {
		t.Fatalf("decision identity lost: %#v", row)
	}
	fills := getJSON(t, ts.URL+"/v1/trade/fills?account=SIM")
	got, _ := fills["fills"].([]any)
	if len(got) != 1 {
		t.Fatalf("fills %#v", fills)
	}

	res, err := http.Post(ts.URL+"/v1/trade/orders/missing/confirm", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("confirm %d %s", res.StatusCode, body)
	}
}

func TestHITLRoutes(t *testing.T) {
	mem := biz.NewMemStore()
	engine := biz.NewEngine(mem, allowRisk{}, biz.Settings{InitialCash: 1_000_000}, log.DefaultLogger)
	srv := khttp.NewServer()
	mountDesk(srv, service.NewTradeService(engine, nil, nil))
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	// 1) POST /api/trade/hitl/autonomy -> switch to L2 + macro_max_pos 0.75
	autBody := []byte(`{"level":"L2","macro_max_pos":0.75,"actor":"ada","reason_code":"morning_brief"}`)
	resp, err := http.Post(ts.URL+"/api/trade/hitl/autonomy", "application/json", bytes.NewReader(autBody))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("autonomy post %d %s", resp.StatusCode, raw)
	}

	// Queue a ticket via gate
	shock := 88.0
	res, err := engine.HITL().SubmitForGate(context.Background(), biz.HITLContext{
		TicketID: "tk-http-1", SignalID: "sig-http-1", Account: "LIVE", Symbol: "600519.SH",
		Side: "buy", Price: 100, Volume: 200, GeoPolicyShockScore: &shock,
	})
	if err != nil || res.Outcome != biz.HITLOutcomeQueueHITL {
		t.Fatalf("submit gate: %+v err=%v", res, err)
	}

	// 2) GET /api/trade/hitl/pending
	pend := getJSON(t, ts.URL+"/api/trade/hitl/pending")
	list, _ := pend["pending"].([]any)
	if len(list) != 1 {
		t.Fatalf("want 1 pending ticket, got %#v", pend)
	}

	// 3) POST /api/trade/hitl/{id}/decide
	decBody := []byte(`{"action":"halve","actor":"ada","reason_code":"reduce_risk","note":"half size"}`)
	decResp, err := http.Post(ts.URL+"/api/trade/hitl/tk-http-1/decide", "application/json", bytes.NewReader(decBody))
	if err != nil {
		t.Fatal(err)
	}
	defer decResp.Body.Close()
	if decResp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(decResp.Body)
		t.Fatalf("decide post %d %s", decResp.StatusCode, raw)
	}
	var decided map[string]any
	_ = json.NewDecoder(decResp.Body).Decode(&decided)
	if decided["status"] != "halved" || decided["decided_volume"] != float64(100) {
		t.Fatalf("unexpected decide response: %#v", decided)
	}

	// 4) GET /api/trade/hitl/override-alpha
	alpha := getJSON(t, ts.URL+"/api/trade/hitl/override-alpha")
	if total, _ := alpha["total_overrides"].(float64); total < 2 {
		t.Fatalf("expected >=2 override records (knob + decide), got %#v", alpha)
	}
}

func getJSON(t *testing.T, raw string) map[string]any {
	t.Helper()
	res, err := http.Get(raw)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 {
		t.Fatalf("%s %d %s", raw, res.StatusCode, body)
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	return out
}
