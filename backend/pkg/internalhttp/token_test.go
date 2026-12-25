package internalhttp

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	kgrpc "github.com/go-kratos/kratos/v2/transport/grpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	reflectpb "google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/grpc/status"
)

const goodToken = "0123456789abcdef0123456789abcdef"

func TestCheckListen(t *testing.T) {
	cases := []struct {
		name, token string
		addrs       []string
		ok          bool
	}{
		{"单机默认：回环且无令牌", "", []string{"127.0.0.1:2091", "[::1]:2092", "localhost:2093"}, true},
		{"对外监听但无令牌", "", []string{"127.0.0.1:2091", "0.0.0.0:2092"}, false},
		{"省略主机等于全部网卡", "", []string{":2091"}, false},
		{"局域网地址", "", []string{"192.168.1.5:2091"}, false},
		{"主机名不当作回环", "", []string{"localhost.evil.example:2091"}, false},
		{"对外监听且有令牌", goodToken, []string{"0.0.0.0:2091"}, true},
		{"令牌太短，即使只听回环", "short", []string{"127.0.0.1:2091"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv(EnvToken, c.token)
			if err := CheckListen("trade", c.addrs...); (err == nil) != c.ok {
				t.Fatalf("err=%v, 期望通过=%v", err, c.ok)
			}
		})
	}
}

func TestMustCheckPanicsOnExposedListener(t *testing.T) {
	t.Setenv(EnvToken, "")
	MustCheck("trade", "", "127.0.0.1:1") // 空地址用服务自己的回环缺省值
	defer func() {
		if recover() == nil {
			t.Fatal("对外监听且无令牌应拒绝启动")
		}
	}()
	MustCheck("trade", "0.0.0.0:2091")
}

func TestProtect(t *testing.T) {
	const lan, local = "172.18.0.9:5000", "127.0.0.1:5000"
	cases := []struct {
		name, token, peer, host, header, path string
		want                                  int
	}{
		{"单机默认放行本机", "", local, "127.0.0.1:2091", "", "/v1/trade/orders", 200},
		{"无令牌拒绝别的容器", "", lan, "nt-core:2091", "", "/v1/trade/orders", 401},
		{"无令牌挡 DNS 重绑定", "", local, "evil.example:2091", "", "/v1/trade/orders", 401},
		{"令牌正确", goodToken, lan, "nt-core:2091", goodToken, "/v1/trade/orders", 200},
		{"令牌缺失，本机也不例外", goodToken, local, "127.0.0.1:2091", "", "/v1/trade/orders", 401},
		{"令牌错误", goodToken, lan, "nt-core:2091", goodToken + "x", "/v1/trade/orders", 401},
		{"指标也要令牌", goodToken, lan, "nt-core:2091", "", "/metrics", 401},
		{"健康检查免令牌", goodToken, lan, "nt-core:2091", "", "/healthz", 200},
		{"短令牌按配置错误全部拒绝", "short", local, "127.0.0.1:2091", "short", "/v1/trade/orders", 503},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv(EnvToken, c.token)
			seen := ""
			h := Protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { seen = r.Header.Get(Header) }))
			r := httptest.NewRequest(http.MethodPost, c.path, nil)
			r.RemoteAddr, r.Host = c.peer, c.host
			if c.header != "" {
				r.Header.Set(Header, c.header)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != c.want {
				t.Fatalf("状态 %d，期望 %d：%s", w.Code, c.want, w.Body)
			}
			if seen != "" {
				t.Fatal("令牌不应传进业务处理函数")
			}
		})
	}
}

func TestClientAttachesTokenAndNeverLeaksItOnRedirect(t *testing.T) {
	t.Setenv(EnvToken, goodToken)
	leaked := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { leaked = true }))
	defer other.Close()
	got := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get(Header)
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	res, err := Client(time.Second).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if got != goodToken || leaked || res.StatusCode != http.StatusFound {
		t.Fatalf("got=%q leaked=%v status=%d", got, leaked, res.StatusCode)
	}
	if req.Header.Get(Header) != "" {
		t.Fatal("不应改动调用方自己的请求头")
	}
}

func TestAttachDropsForgedHeaderWhenUnconfigured(t *testing.T) {
	t.Setenv(EnvToken, "")
	h := http.Header{Header: {"forged"}}
	Attach(h)
	if h.Get(Header) != "" {
		t.Fatal("未配令牌时应删掉外来的同名头")
	}
}

func TestGRPCInterceptorsOnRealServer(t *testing.T) {
	t.Setenv(EnvToken, goodToken)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := kgrpc.NewServer(kgrpc.Listener(lis), kgrpc.UnaryInterceptor(UnaryServer), kgrpc.StreamInterceptor(StreamServer))
	go func() { _ = srv.Start(context.Background()) }()
	defer func() { _ = srv.Stop(context.Background()) }()

	call := func(opts ...grpc.DialOption) (unary, stream error) {
		conn, err := grpc.NewClient(lis.Addr().String(), append(opts, grpc.WithTransportCredentials(insecure.NewCredentials()))...)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		// 不存在的方法不会走拦截器；用 kratos 自带的元数据服务做普通调用。
		unary = conn.Invoke(ctx, "/kratos.api.Metadata/ListServices", &healthpb.HealthCheckRequest{}, &healthpb.HealthCheckResponse{})
		s, err := reflectpb.NewServerReflectionClient(conn).ServerReflectionInfo(ctx)
		if err != nil {
			return unary, err
		}
		_ = s.Send(&reflectpb.ServerReflectionRequest{MessageRequest: &reflectpb.ServerReflectionRequest_ListServices{}})
		_, stream = s.Recv()
		return unary, stream
	}
	u, s := call()
	if status.Code(u) != codes.Unauthenticated || status.Code(s) != codes.Unauthenticated {
		t.Fatalf("无令牌应拒绝：unary=%v stream=%v", u, s)
	}
	u, s = call(grpc.WithPerRPCCredentials(RPCCredentials()))
	if status.Code(u) == codes.Unauthenticated || s != nil {
		t.Fatalf("带令牌应放行：unary=%v stream=%v", u, s)
	}
}

// 九个内部服务都要在启动时检查监听地址，并给 HTTP 与 gRPC 入口挂上校验。
// 新增服务或重写装配时漏掉任何一处，这里会失败。
func TestEveryInternalServiceIsProtected(t *testing.T) {
	need := []string{"khttp.Filter(internalhttp.Protect)", "grpc.UnaryInterceptor(internalhttp.UnaryServer)", "grpc.StreamInterceptor(internalhttp.StreamServer)", `khttp.Address("127.0.0.1:`, `grpc.Address("127.0.0.1:`}
	for _, name := range []string{"datahub", "market", "intel", "brain", "strategy", "backtest", "risk", "trade", "notify"} {
		root := filepath.Join("..", "..", "app", name)
		server, err := os.ReadFile(filepath.Join(root, "internal", "server", "server.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range need {
			if !strings.Contains(string(server), want) {
				t.Errorf("%s 的 server.go 缺少 %s", name, want)
			}
		}
		main, err := os.ReadFile(filepath.Join(root, "cmd", "main.go"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(main), "internalhttp.MustCheck(Name,") {
			t.Errorf("%s 的 main.go 没有检查监听地址", name)
		}
	}
}
