package server

import (
	"net/http"

	"server/app/admin/internal/gateway"
)

// withCORS 给健康检查与 /metrics 这类网关之外的端点补跨域头。
// 白名单规则与网关一致（D-04c），不再固定 ACAO:*。
func withCORS(settings gateway.Settings) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gateway.WriteCORS(w, r, settings)
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
