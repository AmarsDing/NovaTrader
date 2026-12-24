package llm

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const okReply = `{"model":"q","choices":[{"message":{"content":"{}"}}],"usage":{"prompt_tokens":60,"completion_tokens":40}}`

func scripted(t *testing.T, codes ...int) (*httptest.Server, *atomic.Int32) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(n.Add(1)) - 1
		code := codes[min(i, len(codes)-1)]
		w.WriteHeader(code)
		if code == 200 {
			_, _ = w.Write([]byte(okReply))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func smallGW(url string, cfg ModelConfig) *Gateway {
	cfg.BaseURL, cfg.Model = url, "q"
	return New(map[Tier]ModelConfig{Small: cfg}, nil)
}

func TestTransientFailureRetriedOnce(t *testing.T) {
	srv, n := scripted(t, 503, 200)
	if _, err := smallGW(srv.URL, ModelConfig{}).Chat(context.Background(), Request{Tier: Small}); err != nil || n.Load() != 2 {
		t.Fatalf("err=%v calls=%d", err, n.Load())
	}
	srv, n = scripted(t, 503)
	if _, err := smallGW(srv.URL, ModelConfig{}).Chat(context.Background(), Request{Tier: Small}); !errors.Is(err, ErrUnavailable) || n.Load() != 2 {
		t.Fatalf("只补一次: err=%v calls=%d", err, n.Load())
	}
	srv, n = scripted(t, 400)
	if _, err := smallGW(srv.URL, ModelConfig{}).Chat(context.Background(), Request{Tier: Small}); err == nil || n.Load() != 1 {
		t.Fatalf("400 不补: err=%v calls=%d", err, n.Load())
	}
}

func TestBreakerHalfOpenProbesOnce(t *testing.T) {
	now := time.Now()
	tr := &tier{}
	for range breakerThreshold {
		tr.fail(now)
	}
	if tr.allow(now) {
		t.Fatal("熔断中应拒绝")
	}
	later := now.Add(breakerCooldown + time.Second)
	if !tr.allow(later) || tr.allow(later) {
		t.Fatal("冷却后只放一个试探")
	}
	tr.fail(later)
	if tr.allow(later.Add(time.Second)) {
		t.Fatal("试探失败应立刻重新熔断")
	}
	again := later.Add(breakerCooldown + time.Second)
	if !tr.allow(again) {
		t.Fatal("应再放试探")
	}
	tr.abandon()
	if !tr.allow(again) {
		t.Fatal("没有结论的试探要归还名额")
	}
	tr.succeed()
	if !tr.allow(again) || !tr.allow(again) {
		t.Fatal("成功后全开")
	}
}

func TestDailyTokenBudget(t *testing.T) {
	srv, n := scripted(t, 200)
	g := smallGW(srv.URL, ModelConfig{DailyTokenBudget: 150})
	now := time.Date(2026, 11, 3, 4, 0, 0, 0, time.UTC)
	g.now = func() time.Time { return now }
	call := func(p Priority) error {
		_, err := g.Chat(context.Background(), Request{Tier: Small, Priority: p})
		return err
	}
	if call(Intraday) != nil || call(Intraday) != nil {
		t.Fatal("额度内应放行")
	}
	if err := call(Intraday); !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "budget") || n.Load() != 2 {
		t.Fatalf("超额应拒绝: %v calls=%d", err, n.Load())
	}
	if err := call(PositionRisk); err != nil {
		t.Fatalf("持仓风险不受额度限制: %v", err)
	}
	now = now.Add(24 * time.Hour)
	if err := call(Intraday); err != nil {
		t.Fatalf("次日重置: %v", err)
	}
	g.SeedUsage(Small, 1000)
	if call(Intraday) == nil {
		t.Fatal("重启补录的用量要计入")
	}
}

func TestTruncatedReplySaysSo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"a\":"},"finish_reason":"length"}]}`))
	}))
	defer srv.Close()
	_, err := smallGW(srv.URL, ModelConfig{}).Chat(context.Background(), Request{Tier: Small, Validate: func(string) error { return errors.New("bad json") }})
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "截断") {
		t.Fatalf("err = %v", err)
	}
}

func TestExtractJSONSkipsReasoning(t *testing.T) {
	got := ExtractJSON("<think>先试 {\"score\": 10}</think>\n```json\n{\"score\": 60}\n```")
	if got != `{"score": 60}` {
		t.Fatalf("got %q", got)
	}
}
