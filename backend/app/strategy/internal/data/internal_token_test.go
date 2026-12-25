package data

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	"server/app/strategy/internal/biz"
	"server/conf"
	"server/pkg/internalhttp"

	"github.com/go-kratos/kratos/v2/log"
)

func TestStrategyUpstreamCallsCarryInternalToken(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	t.Setenv(internalhttp.EnvToken, token)
	seen := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen[r.URL.Path] = r.Header.Get(internalhttp.Header)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := &conf.Strategy{BrainAddr: srv.URL, MarketAddr: srv.URL, IntelAddr: srv.URL, AiTimeout: durationpb.New(2 * time.Second)}
	ctx := context.Background()
	brain, done, err := NewAnalyzer(c, log.DefaultLogger)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	_, _ = brain.Analyze(ctx, biz.AnalyzeInput{Symbol: "600519.SH"})
	_, _, _ = NewMarketClient(c, log.DefaultLogger).Stage(ctx, time.Now())
	_, _, _ = NewNewsClient(c, log.DefaultLogger).Negative(ctx, []string{"600519.SH"}, time.Now())
	if len(seen) < 3 {
		t.Fatalf("应访问到 brain、market、intel 三处：%v", seen)
	}
	for path, got := range seen {
		if got != token {
			t.Errorf("%s 没有带令牌", path)
		}
	}
}
