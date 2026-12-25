// Package internalhttptest 供各内部服务的测试构造「来自本机」的请求。
// httptest.NewRequest 的对端是 192.0.2.1、Host 是 example.com，会被内部鉴权当作外部访问拒绝。
package internalhttptest

import (
	"io"
	"net/http"
	"net/http/httptest"
)

func NewRequest(method, target string, body io.Reader) *http.Request {
	r := httptest.NewRequest(method, target, body)
	r.RemoteAddr, r.Host = "127.0.0.1:40000", "127.0.0.1"
	return r
}
