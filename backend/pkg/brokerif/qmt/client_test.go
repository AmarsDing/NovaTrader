package qmt

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"server/pkg/brokerif"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newMockQMTTransport(account string) http.RoundTripper {
	orders := map[string]OrderReceipt{}
	return rtFunc(func(r *http.Request) (*http.Response, error) {
		mk := func(code int, obj any) (*http.Response, error) {
			raw, _ := json.Marshal(obj)
			return &http.Response{
				StatusCode: code,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(raw)),
			}, nil
		}
		if r.Header.Get("X-NT-Protocol") != Protocol {
			return mk(http.StatusConflict, map[string]any{"error": "PROTOCOL_MISMATCH"})
		}
		if r.Header.Get("X-NT-Account") != account {
			return mk(http.StatusForbidden, map[string]any{"error": "ACCOUNT_NOT_ALLOWED"})
		}
		reply := func(payload any) (*http.Response, error) {
			return mk(http.StatusOK, map[string]any{
				"protocol":   Protocol,
				"account_id": account,
				"payload":    payload,
			})
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/qmt/health":
			return reply(Health{
				Protocol: Protocol, Mode: "SIM", AccountID: account,
				Connected: true, TerminalReady: true, CanOpenLive: false, LatencyMS: 3.2,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/qmt/snapshot":
			list := make([]OrderReceipt, 0, len(orders))
			for _, o := range orders {
				list = append(list, o)
			}
			return reply(AccountSnapshot{
				AccountID: account, ObservedAt: float64(time.Now().Unix()), Balance: 500000, Available: 300000, Frozen: 0,
				Positions: []brokerif.Position{{Symbol: "830799.BJ", Quantity: 305, Available: 305, AvgCost: 12.5}},
				Orders:    list,
				Trades:    []TradeReceipt{{ExecID: "ex-1", ClientID: "ord-bj-1", BrokerOrder: "qmt-ord-bj-1", Symbol: "830799.BJ", Side: "buy", Volume: 105, Price: 12.8, Amount: 1344}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/qmt/orders":
			list := make([]OrderReceipt, 0, len(orders))
			for _, o := range orders {
				list = append(list, o)
			}
			return reply(map[string]any{"orders": list})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/events/poll":
			return reply(EventPollResult{
				Events: []BrokerEvent{
					{Seq: 1, Type: "order", TS: 1761093600, Payload: json.RawMessage(`{"client_id":"ord-bj-1","state":"ACKNOWLEDGED"}`)},
					{Seq: 2, Type: "trade", TS: 1761093601, Payload: json.RawMessage(`{"exec_id":"ex-1","client_id":"ord-bj-1","volume":105}`)},
				},
				NextSeq: 2,
				Dropped: 0,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/qmt/orders":
			var body struct {
				Order struct {
					ClientID  string `json:"client_id"`
					Symbol    string `json:"symbol"`
					Side      string `json:"side"`
					Price     string `json:"price"`
					Volume    int    `json:"volume"`
					PriceType string `json:"price_type"`
				} `json:"order"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if existing, dup := orders[body.Order.ClientID]; dup {
				existing.Duplicate = true
				return reply(existing)
			}
			rcpt := OrderReceipt{
				ClientID: body.Order.ClientID, BrokerOrder: "qmt-" + body.Order.ClientID,
				State: "ACKNOWLEDGED", BrokerACK: true,
			}
			orders[body.Order.ClientID] = rcpt
			return reply(rcpt)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/qmt/cancels":
			return reply(map[string]any{"cancelled": true})
		case r.Method == http.MethodGet && len(r.URL.Path) > len("/v1/qmt/orders/"):
			cid := r.URL.Path[len("/v1/qmt/orders/"):]
			return reply(orders[cid])
		default:
			return mk(http.StatusNotFound, map[string]any{"error": "NOT_FOUND"})
		}
	})
}

func TestQMTClientRoundTripAndBSE(t *testing.T) {
	tracker := brokerif.NewTracker(time.Now())
	cli, err := New(Config{
		URL:           "http://127.0.0.1:18100",
		AccountID:     "ACC01",
		Token:         "test-token",
		AllowLoopback: true,
		Track:         tracker,
		Transport:     newMockQMTTransport("ACC01"),
	})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	defer cli.Close()

	ctx := context.Background()
	h, err := cli.Health(ctx)
	if err != nil || !h.Connected {
		t.Fatalf("health failed: %+v err=%v", h, err)
	}
	id, err := cli.Submit(ctx, brokerif.Order{
		ClientID:  "ord-bj-1",
		Symbol:    "830799.BJ",
		Side:      brokerif.Buy,
		Price:     12.80,
		Volume:    105,
		PriceType: brokerif.PriceOpponent,
	})
	if err != nil || id != "qmt-ord-bj-1" {
		t.Fatalf("submit failed: id=%q err=%v", id, err)
	}
	rcpt, err := cli.SubmitOrder(ctx, brokerif.Order{
		ClientID: "ord-bj-1", Symbol: "830799.BJ", Side: brokerif.Buy, Price: 12.80, Volume: 105,
	})
	if err != nil || !rcpt.Duplicate {
		t.Fatalf("expected duplicate receipt, got %+v err=%v", rcpt, err)
	}
	if err := cli.Cancel(ctx, "ord-bj-1"); err != nil {
		t.Fatalf("cancel failed: %v", err)
	}
	pos, err := cli.Positions(ctx)
	if err != nil || len(pos) != 1 || pos[0].Symbol != "830799.BJ" || pos[0].Quantity != 305 {
		t.Fatalf("positions failed: %+v err=%v", pos, err)
	}
	if cli.ChannelName() != Channel {
		t.Fatalf("channel name = %q, want %q", cli.ChannelName(), Channel)
	}
	ords, err := cli.QueryOrders(ctx)
	if err != nil || len(ords) != 1 || ords[0].ClientID != "ord-bj-1" {
		t.Fatalf("query orders failed: %+v err=%v", ords, err)
	}
	qOrd, err := cli.QueryOrder(ctx, "ord-bj-1")
	if err != nil || qOrd.BrokerOrder != "qmt-ord-bj-1" {
		t.Fatalf("query order failed: %+v err=%v", qOrd, err)
	}
	evs, err := cli.PollEvents(ctx, 0, 50)
	if err != nil || len(evs.Events) != 2 || evs.NextSeq != 2 {
		t.Fatalf("poll events failed: %+v err=%v", evs, err)
	}
	snap, err := cli.Snapshot(ctx)
	if err != nil || len(snap.Orders) != 1 || len(snap.Trades) != 1 {
		t.Fatalf("snapshot orders/trades failed: %+v err=%v", snap, err)
	}
}

func TestQMTRejectsNonLoopbackHTTPAndMarks5xxUnknown(t *testing.T) {
	if _, err := New(Config{URL: "http://192.168.1.50:9000", AccountID: "ACC01", AllowLoopback: true}); err == nil {
		t.Fatal("non-loopback http must be rejected")
	}
	cli, err := New(Config{
		URL:           "http://127.0.0.1:18100",
		AccountID:     "ACC01",
		AllowLoopback: true,
		Transport: rtFunc(func(_ *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusServiceUnavailable,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader([]byte(`{"error":"TERMINAL_DISCONNECTED"}`))),
			}, nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = cli.SubmitOrder(context.Background(), brokerif.Order{
		ClientID: "ord-503", Symbol: "600519.SH", Side: brokerif.Buy, Price: 1500, Volume: 100,
	})
	if !IsTransportUnknown(err) {
		t.Fatalf("5xx submit must be ErrTransportUnknown, got %v", err)
	}
	// Cancel 5xx must also return ErrTransportUnknown (never silently retry)
	if err := cli.Cancel(context.Background(), "ord-503"); !IsTransportUnknown(err) {
		t.Fatalf("5xx cancel must be ErrTransportUnknown, got %v", err)
	}
	// Identity conflict on duplicate client_id with different params must be ErrTransportUnknown
	cliConflict, err := New(Config{
		URL:           "http://127.0.0.1:18100",
		AccountID:     "ACC01",
		AllowLoopback: true,
		Transport: rtFunc(func(_ *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusConflict,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader([]byte(`{"error":"IDENTITY_CONFLICT"}`))),
			}, nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = cliConflict.SubmitOrder(context.Background(), brokerif.Order{
		ClientID: "ord-dup", Symbol: "600519.SH", Side: brokerif.Buy, Price: 1500, Volume: 200,
	})
	if !IsTransportUnknown(err) {
		t.Fatalf("IDENTITY_CONFLICT must be ErrTransportUnknown, got %v", err)
	}
}

func TestSubmitOrderTickFollowsInstrument(t *testing.T) {
	c, err := New(Config{URL: "http://127.0.0.1:1", AccountID: "A1", AllowLoopback: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		sym   string
		price float64
		legal bool
	}{{"510300.SH", 4.123, true}, {"159915.SZ", 2.001, true}, {"113050.SH", 115.125, true}, {"600519.SH", 10.005, false}, {"510300.SH", 4.1234, false}} {
		_, err := c.SubmitOrder(context.Background(), brokerif.Order{ClientID: "e1", Symbol: tc.sym, Side: brokerif.Buy, Price: tc.price, Volume: 100})
		// 桩地址不可达：合法报价应走到传输层，非法报价在本地就被拒。
		if IsTransportUnknown(err) != tc.legal {
			t.Fatalf("%s @%v: legal=%v err=%v", tc.sym, tc.price, tc.legal, err)
		}
	}
}
