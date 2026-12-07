package gateway

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestStatusRecorderIgnoresInformational(t *testing.T) {
	rec := httptest.NewRecorder()
	sr := &statusRecorder{ResponseWriter: rec}
	sr.WriteHeader(http.StatusContinue) // 上游 100-continue 是中间响应
	sr.WriteHeader(http.StatusPreconditionRequired)
	if got := sr.Status(); got != http.StatusPreconditionRequired {
		t.Fatalf("status %d", got)
	}
}

func TestStatusRecorderDefaultsTo200OnWrite(t *testing.T) {
	rec := httptest.NewRecorder()
	sr := &statusRecorder{ResponseWriter: rec}
	_, _ = sr.Write([]byte("ok"))
	if got := sr.Status(); got != http.StatusOK {
		t.Fatalf("status %d", got)
	}
}
