package gateway

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"server/pkg/internalhttp"
)

// 网关转发必须换成上游自己的 Host，并用配置的令牌覆盖浏览器伪造的同名头。
func TestUpstreamProxyCarriesTokenAndHost(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	var host string
	up := httptest.NewServer(internalhttp.Protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host = r.Host
	})))
	defer up.Close()
	target, _ := url.Parse(up.URL)
	for _, configured := range []string{"", token} {
		t.Setenv(internalhttp.EnvToken, configured)
		g := &Gate{Settings: Settings{Upstreams: map[string]string{"trade": up.URL}}}
		for name, proxy := range map[string]http.Handler{"普通": g.proxy("trade"), "流式": g.sseProxy("trade")} {
			host = ""
			r := httptest.NewRequest(http.MethodGet, "http://192.168.4.44:9420/v1/trade/orders", nil)
			r.Header.Set(internalhttp.Header, "forged-by-browser")
			w := httptest.NewRecorder()
			proxy.ServeHTTP(w, r)
			if w.Code != http.StatusOK || host != target.Host {
				t.Fatalf("%s 令牌=%q：状态 %d host=%q body=%s", name, configured, w.Code, host, w.Body)
			}
		}
	}
	if code, err := getStatus(t.Context(), (&Gate{}).httpClient(), up.URL+"/v1/trade/admission"); err != nil || code != http.StatusOK {
		t.Fatalf("网关自查请求应带令牌：%d %v", code, err)
	}
}
