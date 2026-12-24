// Package internalhttp 放内部服务（网关之后的各业务进程）共用的入口防护。
package internalhttp

import "net/http"

// browserHeaders 只有浏览器会自动带上，网关转发前统一删除（见 admin gateway）。
var browserHeaders = []string{"Origin", "Sec-Fetch-Site", "Sec-Fetch-Mode"}

// RejectBrowser 拒绝浏览器直接发来的请求。
// 内部服务没有鉴权，只靠「听回环」挡外人；但用户电脑上打开的任何网页都能向
// http://127.0.0.1:2091 提交表单（跨站表单不触发预检，kratos 又认得表单编码），
// 等于网页能代用户下单。正常调用方是网关与其他 Go 服务，都不带这些头。
func RejectBrowser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, name := range browserHeaders {
			if r.Header.Get(name) != "" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"code":403,"reason":"INTERNAL_ONLY","message":"内部服务只接受网关转发的请求"}`))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// StripBrowserHeaders 供网关在转发前调用：身份与来源判断已在网关做完。
func StripBrowserHeaders(h http.Header) {
	for _, name := range browserHeaders {
		h.Del(name)
	}
	h.Del("Cookie")
}
