package server

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"server/pkg/metrics"
)

// Admin 进程的 HTTP 最小指标集（D-04d）。/metrics 曾返回 0 字节，
// 现在至少保证请求量/错误量/累计耗时/在途数是真实值。
var (
	httpRequestsTotal   = metrics.Counter("novatrader_admin_http_requests_total", "Admin HTTP 请求总数（含健康检查与指标抓取）")
	httpErrorsTotal     = metrics.Counter("novatrader_admin_http_errors_total", "Admin HTTP 5xx 响应总数")
	httpDurationMsTotal = metrics.Counter("novatrader_admin_http_duration_ms_total", "Admin HTTP 累计处理耗时（毫秒）")
	httpInflight        = metrics.Gauge("novatrader_admin_http_inflight", "Admin 当前处理中的 HTTP 请求数")
	inflightNow         atomic.Int64
)

// metricsFilter 统计每个请求的状态码与耗时，再交给下游。
func metricsFilter(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		httpRequestsTotal.Inc()
		httpInflight.Set(float64(inflightNow.Add(1)))
		rec := &metricRecorder{ResponseWriter: w}
		defer func() {
			httpInflight.Set(float64(inflightNow.Add(-1)))
			elapsed := time.Since(start).Milliseconds()
			if elapsed > 0 {
				// counter 只支持自增；按毫秒整数累加，配合请求数可算平均延迟。
				httpDurationMsTotal.Add(elapsed)
			}
			if rec.status >= http.StatusInternalServerError {
				httpErrorsTotal.Inc()
			}
		}()
		next.ServeHTTP(rec, r)
	})
}

// metricRecorder 只采状态码，同时透传 Flush/Hijack/Push/ReadFrom（SSE 与流式转发需要）。
type metricRecorder struct {
	http.ResponseWriter
	status int
}

func (m *metricRecorder) WriteHeader(code int) {
	if code >= 100 && code < 200 {
		m.ResponseWriter.WriteHeader(code)
		return
	}
	if m.status == 0 {
		m.status = code
	}
	m.ResponseWriter.WriteHeader(code)
}

func (m *metricRecorder) Write(p []byte) (int, error) {
	if m.status == 0 {
		m.status = http.StatusOK
	}
	return m.ResponseWriter.Write(p)
}

func (m *metricRecorder) Flush() {
	if f, ok := m.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (m *metricRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := m.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, http.ErrNotSupported
}

func (m *metricRecorder) Push(target string, opts *http.PushOptions) error {
	if p, ok := m.ResponseWriter.(http.Pusher); ok {
		return p.Push(target, opts)
	}
	return http.ErrNotSupported
}

func (m *metricRecorder) ReadFrom(src io.Reader) (int64, error) {
	if rf, ok := m.ResponseWriter.(io.ReaderFrom); ok {
		if m.status == 0 {
			m.status = http.StatusOK
		}
		return rf.ReadFrom(src)
	}
	return io.Copy(m.ResponseWriter, src)
}
