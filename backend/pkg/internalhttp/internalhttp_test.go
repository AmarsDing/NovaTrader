package internalhttp

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestRejectBrowser(t *testing.T) {
	calls := 0
	h := RejectBrowser(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls++ }))
	form := func() *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/v1/trade/orders", strings.NewReader(url.Values{"symbol": {"600519.SH"}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return r
	}
	evil := form()
	evil.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, evil)
	if rec.Code != http.StatusForbidden || calls != 0 {
		t.Fatalf("跨站表单应 403：%d calls=%d", rec.Code, calls)
	}
	StripBrowserHeaders(evil.Header)
	h.ServeHTTP(httptest.NewRecorder(), evil)
	h.ServeHTTP(httptest.NewRecorder(), form())
	if calls != 2 {
		t.Fatalf("网关转发与服务间调用应放行：%d", calls)
	}
}
