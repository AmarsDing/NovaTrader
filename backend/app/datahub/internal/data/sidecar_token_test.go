package data

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"server/app/datahub/internal/biz"
	"server/pkg/internalhttp"
)

// 边车在另一个容器里，请求必须带服务间令牌；没配令牌时不带头。
func TestSidecarCallsCarryInternalToken(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get(internalhttp.Header))
		if r.Header.Get(internalhttp.Header) != token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	p := newPyworker(biz.SourceAkshare, srv.URL, HTTPOptions{})
	sw, err := newSourceWorkerClient("source_worker", srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any

	t.Setenv(internalhttp.EnvToken, token)
	if err := p.call(context.Background(), http.MethodGet, "/ak/global", nil, &out); err != nil {
		t.Fatal(err)
	}
	_, _ = sw.call(context.Background(), map[string]any{}, "d", "p", "k")
	if len(got) != 2 || got[0] != token || got[1] != token {
		t.Fatalf("headers = %q", got)
	}

	t.Setenv(internalhttp.EnvToken, "")
	err = p.call(context.Background(), http.MethodPost, "/tcp/bars", map[string]any{}, &out)
	var un *biz.UnavailableError
	if !errors.As(err, &un) || !strings.Contains(err.Error(), internalhttp.EnvToken) {
		t.Fatalf("401 应提示令牌不一致: %v", err)
	}
	if got[2] != "" {
		t.Fatalf("没配令牌却带了头 %q", got[2])
	}
}
