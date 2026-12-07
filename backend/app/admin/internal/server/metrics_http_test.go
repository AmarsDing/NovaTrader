package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"server/app/admin/internal/gateway"
	"server/pkg/metrics"
)

func TestMetricsFilterRecordsRequestAndError(t *testing.T) {
	h := metricsFilter(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))

	var buf bytes.Buffer
	if err := metrics.Write(&buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		"# TYPE novatrader_admin_http_requests_total counter",
		"novatrader_admin_http_requests_total ",
		"novatrader_admin_http_errors_total ",
		"novatrader_admin_http_duration_ms_total ",
		"# TYPE novatrader_admin_http_inflight gauge",
		"novatrader_admin_login_failures_total ",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("metrics missing %q\n%s", want, out)
		}
	}
}

func settingsForTest() gateway.Settings {
	return gateway.Settings{Secret: "0123456789abcdef0123456789abcdef"}
}

func TestMetricsAuthorizedToken(t *testing.T) {
	t.Setenv(EnvMetricsToken, "scrape-token")
	r := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	if metricsAuthorized(settingsForTest(), r) {
		t.Fatal("no bearer should be rejected")
	}
	r.Header.Set("Authorization", "Bearer wrong")
	if metricsAuthorized(settingsForTest(), r) {
		t.Fatal("wrong token should be rejected")
	}
	r.Header.Set("Authorization", "Bearer scrape-token")
	if !metricsAuthorized(settingsForTest(), r) {
		t.Fatal("configured scrape token should pass")
	}
}
