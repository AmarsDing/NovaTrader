package data

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"server/app/trade/internal/biz"
	"server/conf"
	"server/pkg/internalhttp"
)

// 下单前的风控检查跨服务调用：令牌要带上，风控拒收（令牌不一致）时必须当作没过检查。
func TestRiskCheckCarriesInternalToken(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	t.Setenv(internalhttp.EnvToken, token)
	want := token
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(internalhttp.Header) != want {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"approved":true,"volume":100}`))
	}))
	defer srv.Close()
	c := NewRiskClient(&conf.Trade{RiskAddr: srv.URL})
	if _, err := c.Check(context.Background(), biz.CheckIn{Symbol: "600519.SH", Side: "buy", Volume: 100, Price: 1}); err != nil {
		t.Fatalf("带令牌应通过：%v", err)
	}
	want = "rotated-on-the-other-side"
	if out, err := c.Check(context.Background(), biz.CheckIn{Symbol: "600519.SH", Side: "buy", Volume: 100, Price: 1}); err == nil {
		t.Fatalf("风控拒收时不能当作通过：%+v", out)
	}
}
