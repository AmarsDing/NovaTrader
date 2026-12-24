package websocket

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/gorilla/websocket"
)

// 令牌被吊销后，已经建立的连接也要断开。
func TestRevokedSessionIsDisconnected(t *testing.T) {
	var valid atomic.Bool
	valid.Store(true)
	saved := SessionCheck
	SessionCheck = func(*http.Request) func() bool { return valid.Load }
	clientManager.log = log.NewHelper(log.DefaultLogger)
	go clientManager.start()
	t.Cleanup(func() { SessionCheck = saved })
	srv := httptest.NewServer(http.HandlerFunc(WsPageByHttp))
	defer srv.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, _, err := conn.ReadMessage(); err != nil { // connected
		t.Fatal(err)
	}
	clientManager.clearTimeoutConnections()
	if len(clientManager.GetClients()) != 1 {
		t.Fatal("有效会话不应断开")
	}
	valid.Store(false)
	clientManager.clearTimeoutConnections()
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Fatal("吊销后连接应断开")
	}
}
