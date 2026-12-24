package gateway

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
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

// clientIP 取登录限流用的来源地址。默认只认直连地址：X-Forwarded-For 谁都能写，
// 信了它就等于给出绕过限流的办法。只有直连方在 NT_TRUSTED_PROXIES 里（自己的反向代理）
// 才往前看一跳，并且取最右边那个不属于可信代理的地址。
func clientIP(r *http.Request, trusted []netip.Prefix) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if len(trusted) == 0 || !inPrefixes(host, trusted) {
		return host
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		hop := strings.TrimSpace(hops[i])
		addr, err := netip.ParseAddr(hop)
		if err != nil {
			break
		}
		if !inPrefixes(hop, trusted) {
			return addr.Unmap().String()
		}
	}
	return host
}

func inPrefixes(host string, list []netip.Prefix) bool {
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, p := range list {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// parsePrefixes 解析 IP 或 CIDR 列表；有一项写错就整体报错，避免静默少信或多信。
func parsePrefixes(raw string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, item := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' || r == ' ' }) {
		if addr, err := netip.ParseAddr(item); err == nil {
			out = append(out, netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(item)
		if err != nil {
			return nil, fmt.Errorf("%s 里的 %q 不是 IP 或 CIDR", EnvTrustedProxies, item)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}
