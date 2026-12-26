package internalhttp

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

const (
	// EnvToken 是网关与各内部服务共用的令牌，全部进程必须配同一个值。
	EnvToken = "NT_INTERNAL_TOKEN"
	// Header 同时用作 gRPC metadata 键（gRPC 侧为小写）。
	// 不用 Authorization：那里放的是用户登录令牌，网关转发前会删掉。
	Header = "X-Internal-Token"
	// MinTokenLen 与 NT_AUTH_KEY 同口径。
	MinTokenLen = 32
)

// ErrWeakToken 表示配了令牌但太短。按配置错误处理，不当作「没配」继续跑。
var ErrWeakToken = fmt.Errorf("%s 短于 %d 个字符（生成：openssl rand -hex 32）", EnvToken, MinTokenLen)

// Token 读共享令牌；没有配置时返回空串。
func Token() (string, error) {
	v := strings.TrimSpace(os.Getenv(EnvToken))
	if v != "" && len(v) < MinTokenLen {
		return "", ErrWeakToken
	}
	return v, nil
}

// CheckListen 在启动时调用：令牌不合格，或者没有令牌却要监听回环以外的地址，都拒绝启动。
// 空地址在 kratos 里等于监听所有网卡，因此也算非回环。
func CheckListen(service string, addrs ...string) error {
	token, err := Token()
	if err != nil {
		return fmt.Errorf("%s 拒绝启动：%w", service, err)
	}
	if token != "" {
		return nil
	}
	for _, addr := range addrs {
		if !loopbackListen(addr) {
			return fmt.Errorf("%s 拒绝启动：监听 %q 会对本机以外开放，但没有设置 %s；同网络的任何进程都能直接调用（含下单）。请设置令牌，或改回 127.0.0.1", service, addr, EnvToken)
		}
	}
	return nil
}

func loopbackListen(addr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return false
	}
	return loopbackHost(host)
}

func loopbackHost(host string) bool {
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}

func loopbackPeer(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}

// tokenEqual 先取摘要再比较，长度不同也走同样的耗时。
func tokenEqual(got, want string) bool {
	a, b := sha256.Sum256([]byte(got)), sha256.Sum256([]byte(want))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

// Protect 是各内部服务 HTTP 入口的统一防护：先挡浏览器，再验令牌。
// 只有 /healthz 免令牌（编排的健康检查用，不含业务信息）。
// 没配令牌时只放行本机：对端和 Host 都必须是回环，后者用来挡 DNS 重绑定
// （恶意域名解析到 127.0.0.1 后，网页的同源 GET 既不带 Origin 也不带 Sec-Fetch-*）。
func Protect(next http.Handler) http.Handler {
	return RejectBrowser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		want, err := Token()
		switch {
		case err != nil:
			reject(w, http.StatusServiceUnavailable, "INTERNAL_TOKEN_INVALID", "内部服务令牌配置不合格")
			return
		case want == "":
			host := r.Host
			if h, _, e := net.SplitHostPort(host); e == nil {
				host = h
			}
			if !loopbackPeer(r.RemoteAddr) || !loopbackHost(host) {
				reject(w, http.StatusUnauthorized, "INTERNAL_TOKEN_REQUIRED", "未配置内部服务令牌，只接受本机调用")
				return
			}
		case !tokenEqual(r.Header.Get(Header), want):
			reject(w, http.StatusUnauthorized, "INTERNAL_TOKEN_REQUIRED", "内部服务令牌缺失或不正确")
			return
		}
		// 验完即删，业务代码、日志和再次转发都见不到令牌。
		r.Header.Del(Header)
		next.ServeHTTP(w, r)
	}))
}

func reject(w http.ResponseWriter, code int, reason, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = fmt.Fprintf(w, `{"code":%d,"reason":%q,"message":%q}`, code, reason, message)
}

// Attach 在发往内部服务的请求头上写令牌；没配令牌时删掉来路不明的同名头。
func Attach(h http.Header) {
	h.Del(Header)
	if token, err := Token(); err == nil && token != "" {
		h.Set(Header, token)
	}
}

type signer struct{ base http.RoundTripper }

// Transport 给每个请求附上令牌。只能用在目标固定为内部服务的客户端上。
func Transport(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return signer{base: base}
}

func (s signer) RoundTrip(r *http.Request) (*http.Response, error) {
	out := r.Clone(r.Context())
	Attach(out.Header)
	return s.base.RoundTrip(out)
}

// Client 是访问内部服务的标准客户端。不跟到别的主机：自定义头在跨域跳转时
// 不会像 Authorization 那样被标准库摘掉，跟过去等于把令牌交给对方。
func Client(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: Transport(nil), CheckRedirect: sameHostRedirect}
}

func sameHostRedirect(r *http.Request, via []*http.Request) error {
	if len(via) >= 5 || r.URL.Host != via[0].URL.Host || r.URL.Scheme != via[0].URL.Scheme {
		return http.ErrUseLastResponse
	}
	return nil
}

var errUnauthenticated = status.Error(codes.Unauthenticated, "内部服务令牌缺失或不正确")

func authorizeRPC(ctx context.Context, method string) error {
	if method == "/grpc.health.v1.Health/Check" {
		return nil
	}
	want, err := Token()
	if err != nil {
		return status.Error(codes.Unavailable, "内部服务令牌配置不合格")
	}
	if want == "" {
		if p, ok := peer.FromContext(ctx); ok && p.Addr != nil && loopbackPeer(p.Addr.String()) {
			return nil
		}
		return errUnauthenticated
	}
	md, _ := metadata.FromIncomingContext(ctx)
	got := md.Get(Header)
	if len(got) != 1 || !tokenEqual(got[0], want) {
		return errUnauthenticated
	}
	return nil
}

// UnaryServer 与 StreamServer 覆盖 gRPC 的两类调用（含反射与元数据服务）。
func UnaryServer(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
	if err := authorizeRPC(ctx, info.FullMethod); err != nil {
		return nil, err
	}
	return next(ctx, req)
}

func StreamServer(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, next grpc.StreamHandler) error {
	if err := authorizeRPC(ss.Context(), info.FullMethod); err != nil {
		return err
	}
	return next(srv, ss)
}

type rpcCredentials struct{}

// RPCCredentials 供 gRPC 调用方使用：grpc.WithPerRPCCredentials(internalhttp.RPCCredentials())。
func RPCCredentials() credentials.PerRPCCredentials { return rpcCredentials{} }

func (rpcCredentials) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	token, err := Token()
	if err != nil {
		return nil, err
	}
	if token == "" {
		return nil, nil
	}
	return map[string]string{strings.ToLower(Header): token}, nil
}

// RequireTransportSecurity 为 false：内部网络目前是明文，与 HTTP 侧一致。
func (rpcCredentials) RequireTransportSecurity() bool { return false }

// MustCheck 供各服务 main 在装配前调用，不合格直接退出进程。
// 配置里没写监听地址时服务用自己的回环缺省值，跳过即可。
func MustCheck(service string, addrs ...string) {
	set := make([]string, 0, len(addrs))
	for _, addr := range addrs {
		if strings.TrimSpace(addr) != "" {
			set = append(set, addr)
		}
	}
	if err := CheckListen(service, set...); err != nil {
		panic(err)
	}
}
