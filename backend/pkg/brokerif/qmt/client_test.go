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
			return reply(AccountSnapshot{
				AccountID: account, Balance: 500000, Available: 300000, Frozen: 0,
				Positions: []brokerif.Position{{Symbol: "830799.BJ", Quantity: 305, Available: 305, AvgCost: 12.5}},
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
}
