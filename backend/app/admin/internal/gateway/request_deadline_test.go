package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestStreamAndResumeRespectBrowserCancellation(t *testing.T) {
	for _, path := range []string{"/api/brain/ask/stream", "/api/brain/analyze/stream", "/api/brain/checkpoints/test/resume?stream=true", "/api/brain/stats"} {
		t.Run(path, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req := httptest.NewRequest("POST", path, nil).WithContext(ctx)
			RequestDeadline(time.Second)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				deadline, ok := r.Context().Deadline()
				want := sseStreamTimeout
				if path == "/api/brain/stats" {
					want = time.Second
				}
				if !ok || time.Until(deadline) > want || time.Until(deadline) < want-500*time.Millisecond {
					t.Errorf("unexpected deadline %v, expected %v", time.Until(deadline), want)
				}
				cancel()
				if r.Context().Err() != context.Canceled {
					t.Error("browser cancellation lost")
				}
			})).ServeHTTP(httptest.NewRecorder(), req)
		})
	}
}

func TestPlanProbeScope(t *testing.T) {
	const plan = "https://ark.cn-beijing.volces.com/api/plan/v3"
	method, url, body := modelProbe(plan, "model")
	if method != http.MethodPost || url != plan+"/chat/completions" || body.(map[string]any)["max_tokens"] != 16 {
		t.Fatal("expected bounded Agent Plan chat probe")
	}
	for _, base := range []string{plan + "-other", "https://example.com/api/plan/v3", "http://localhost/v1"} {
		method, url, body := modelProbe(base, "model")
		if method != http.MethodGet || url != base+"/models" || body != nil {
			t.Fatal("other endpoints must keep their existing model list test")
		}
	}
}
