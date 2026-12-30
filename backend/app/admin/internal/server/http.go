package server

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strings"
	"time"

	"server/app/admin/internal/data"
	"server/app/admin/internal/gateway"
	"server/conf"
	"server/pkg/metrics"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/middleware/logging"
	"github.com/go-kratos/kratos/v2/middleware/recovery"
	"github.com/go-kratos/kratos/v2/middleware/tracing"
	khttp "github.com/go-kratos/kratos/v2/transport/http"
)

// EnvMetricsToken 是 Prometheus 抓取 /metrics 用的专用令牌；未设置时改用登录令牌。
const EnvMetricsToken = "NT_METRICS_TOKEN"

func NewHTTPServer(c *conf.Admin, settings gateway.Settings, audit *data.AuditStore, hub *gateway.Hub, logger log.Logger) *khttp.Server {
	opts := []khttp.ServerOption{
		khttp.Middleware(
			recovery.Recovery(),
			tracing.Server(),
			logging.Server(logger),
		),
	}
	if c.Http.Network != "" {
		opts = append(opts, khttp.Network(c.Http.Network))
	}
	if c.Http.Addr != "" {
		opts = append(opts, khttp.Address(c.Http.Addr))
	}
	// Kratos 的全局超时会在代理的 SSE 预算到期前取消上游。将同等的普通
	// 请求超时移到外层过滤器，流式研判由网关设限并继承浏览器断开信号。
	timeout := time.Second
	if c.Http.Timeout != nil {
		timeout = c.Http.Timeout.AsDuration()
	}
	opts = append(opts, khttp.Timeout(0), khttp.Filter(withCORS(settings), metricsFilter, gateway.RequestDeadline(timeout)))
	srv := khttp.NewServer(opts...)
	srv.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	srv.HandleFunc("/metrics", func(w http.ResponseWriter, r *http.Request) {
		// D-04d：/metrics 暴露内部指标，必须带凭证（专用令牌或登录令牌）。
		if !metricsAuthorized(settings, r) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="metrics"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		_ = metrics.Write(w)
	})
	helper := log.NewHelper(log.With(logger, "module", "admin/http"))
	if len(settings.Users) == 0 {
		helper.Warn("没有配置 admin.users，桌面端无法登录")
	}
	gate := &gateway.Gate{
		Settings:  settings,
		Audit:     audit,
		Params:    audit,
		Backup:    audit,
		Log:       helper,
		PingDB:    audit.Ping,
		PoolStats: audit.PoolStats,
		DBStats:   audit.DBStats,
		// 备份要跑 pg_dump，不能挂在请求超时（config 里默认 1s）上。
		ServerContext: context.Background,
	}
	if hub != nil {
		gate.NATSUp = hub.Up
		gate.NATSStats = hub.Stats
		gate.Observations = hub
	}
	srv.HandlePrefix("/api/", gate)
	return srv
}

// metricsAuthorized 接受两种凭证：NT_METRICS_TOKEN 专用令牌，或任意有效登录令牌。
func metricsAuthorized(settings gateway.Settings, r *http.Request) bool {
	header := r.Header.Get("Authorization")
	token := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
	if token == "" || token == header {
		return false
	}
	if expected := gateway.MetricsToken(); expected != "" {
		// 定长比较，避免按字节提前返回泄漏令牌前缀。
		if subtle.ConstantTimeCompare([]byte(token), []byte(expected)) == 1 {
			return true
		}
	}
	if settings.Secret == "" {
		return false
	}
	_, err := gateway.VerifyToken(r.Context(), settings, token, time.Now())
	return err == nil
}
