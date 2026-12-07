package gateway

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"strings"

	"server/pkg/appcfg"
)

// WriteCORS 按白名单回写跨域头（D-04c）：不再无条件 Access-Control-Allow-Origin: *。
// 规则：
//   - 同源（Origin 主机 == 请求 Host）放行；
//   - 显式白名单精确匹配放行；白名单先读界面（app.auth.allowed_origins），
//     为空再回落到 Settings.AllowedOrigins（NT_ALLOWED_ORIGINS / 配置文件）；
//   - 未配置白名单时只放行回环地址（127.0.0.1 / localhost / [::1]，桌面与本地开发形态）；
//   - 其它 Origin 不回 ACAO，浏览器按跨域失败处理（非浏览器客户端不受影响）。
func WriteCORS(w http.ResponseWriter, r *http.Request, s Settings) {
	h := w.Header()
	h.Add("Vary", "Origin")
	h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
	h.Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-User")
	h.Set("Access-Control-Max-Age", "86400")
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		// 同源请求与非浏览器客户端不需要 ACAO；缺失 Origin 不代表放行任意源。
		return
	}
	if originAllowed(r, origin, effectiveOrigins(s)) {
		h.Set("Access-Control-Allow-Origin", origin)
	}
}

// effectiveOrigins 是白名单的运行期解析：界面 > env/配置文件。
func effectiveOrigins(s Settings) []string {
	if v := strings.TrimSpace(appcfg.Get(context.Background(), KeyAllowedOrigins)); v != "" {
		return splitOrigins(v)
	}
	return s.AllowedOrigins
}

func originAllowed(r *http.Request, origin string, allowed []string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	for _, item := range allowed {
		if strings.EqualFold(strings.TrimRight(item, "/"), origin) {
			return true
		}
	}
	if len(allowed) > 0 {
		return false
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// clientIP 取直连地址做登录限流键。这里不信任 X-Forwarded-For：
// 本服务的对外入口是宿主端口直连，伪造头会变成绕过限流的手段。
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
