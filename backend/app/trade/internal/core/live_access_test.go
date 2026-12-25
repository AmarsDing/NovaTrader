package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-kratos/kratos/v2/log"

	"server/app/trade/internal/biz"
	"server/conf"
	"server/pkg/brokerif"
)

// declareLiveAccess 声明通道准入，供需要真正装配（桩）通道的测试使用。
func declareLiveAccess(t *testing.T) {
	t.Helper()
	t.Setenv(EnvLiveClientType, "private_fund")
	t.Setenv(EnvLiveBrokerConfirmed, "true")
}

func TestLiveAccessNeedsBothDeclarations(t *testing.T) {
	for _, c := range []struct {
		kind, confirmed string
		allowed         bool
		reason          string
	}{
		{"", "", false, "未声明客户类型"},
		{"", "true", false, "未声明客户类型"},
		{"private_fund", "", false, "书面确认"},
		{"private_fund", "yes", false, "书面确认"},
		{"individual", "true", false, "个人投资者"},
		{"institution", "true", false, "无法识别"},
		{" Private_Fund ", "TRUE", true, ""},
		{"association_approved", "true", true, ""},
	} {
		t.Setenv(EnvLiveClientType, c.kind)
		t.Setenv(EnvLiveBrokerConfirmed, c.confirmed)
		got := LiveAccessFromEnv()
		if got.Allowed != c.allowed || !strings.Contains(got.Reason, c.reason) || got.Allowed != (got.Reason == "") || got.Notice == "" {
			t.Errorf("%q/%q: %+v", c.kind, c.confirmed, got)
		}
	}
}

// 配好了两条通道、但没有准入声明：不建客户端、不发一个请求，界面看到 down，实盘单按原因拒绝。
func TestUndeclaredLiveChannelsStayOff(t *testing.T) {
	t.Setenv(EnvLiveClientType, "")
	t.Setenv(EnvLiveBrokerConfirmed, "")
	hits := 0
	gw := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer gw.Close()
	t.Setenv("NT_QMT_URL", gw.URL)
	t.Setenv("NT_QMT_ACCOUNT_ID", "T123456")
	t.Setenv("NT_QMT_TOKEN", "0123456789abcdef0123456789abcdef")
	t.Setenv("NT_QMT_ALLOW_LOOPBACK", "true")
	file := newBrokerFixture(t, 0)

	lc := NewLiveChannel(file.tradeConfig(), log.DefaultLogger)
	if lc == nil || lc.HasAnyClient() || lc.ActiveBroker() != nil {
		t.Fatalf("不应装配任何通道：%+v", lc)
	}
	for name, tr := range map[string]*brokerif.Tracker{"qmt": lc.QMTTracker, "emfile": lc.Tracker} {
		if st, _ := tr.Current(); st != brokerif.Down {
			t.Errorf("%s 应显示 down：%s", name, st)
		}
	}
	e := biz.NewEngine(biz.NewMemStore(), nil, biz.Settings{InitialCash: 1e6, LiveEnabled: true, BrokerConnected: true}, log.DefaultLogger)
	r := NewRunner(&conf.Trade{}, e, nil, lc, nil, nil, nil, log.DefaultLogger)
	r.probeLive(context.Background())
	order, err := e.Place(context.Background(), biz.PlaceRequest{ClientOrderID: "gate-1", Account: "LIVE", Symbol: "600519.SH", Side: "buy", Price: 10, Volume: 100, Source: "manual", Operator: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	if order.Status != biz.StatusRejected || !strings.Contains(order.Reason, "未声明客户类型") {
		t.Fatalf("实盘单应按停用原因拒绝：%+v", order)
	}
	if hits != 0 {
		t.Fatalf("停用状态下仍向网关发了 %d 个请求", hits)
	}
}
