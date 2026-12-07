package gateway

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSplitOriginsSeparators(t *testing.T) {
	got := splitOrigins(` "http://a.example:9302, http://b.example;http://c.example" `)
	want := []string{"http://a.example:9302", "http://b.example", "http://c.example"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}

func TestCORSEchoesEachConfiguredOrigin(t *testing.T) {
	s := Settings{AllowedOrigins: splitOrigins("http://10.0.0.5:9302,http://10.0.0.6:9302")}
	for _, origin := range s.AllowedOrigins {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:22001/api/v1/health", nil)
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		WriteCORS(rec, req, s)
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != origin {
			t.Fatalf("origin %s echoed %q", origin, got)
		}
	}
	// 非法来源不回 ACAO；也不回落成通配。
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:22001/api/v1/health", nil)
	req.Header.Set("Origin", "http://evil.example")
	rec := httptest.NewRecorder()
	WriteCORS(rec, req, s)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("illegal origin got ACAO %q", got)
	}
}

func TestCORSDefaultAllowsLoopbackOnly(t *testing.T) {
	s := Settings{}
	for _, tc := range []struct {
		origin string
		want   string
	}{
		{"http://127.0.0.1:9302", "http://127.0.0.1:9302"},
		{"http://localhost:9302", "http://localhost:9302"},
		{"http://10.1.2.3:9302", ""},
	} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:22001/healthz", nil)
		req.Header.Set("Origin", tc.origin)
		rec := httptest.NewRecorder()
		WriteCORS(rec, req, s)
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != tc.want {
			t.Fatalf("origin %s got %q want %q", tc.origin, got, tc.want)
		}
	}
}
