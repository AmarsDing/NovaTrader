package core

import (
	"context"
	"encoding/json"
	"github.com/go-kratos/kratos/v2/log"
	"server/app/trade/internal/biz"
	"server/pkg/brokerif/remote"
	"testing"
	"time"
)

type auditReports struct{}

func (auditReports) Snapshot(context.Context) (json.RawMessage, error) {
	parts := map[string]any{}
	for _, name := range []string{"position.csv", "cash.csv", "order_status.csv", "execution_report.csv"} {
		parts[name] = map[string]any{"name": name, "available": name == "execution_report.csv", "records": []any{}}
	}
	return json.Marshal(map[string]any{"protocol": remote.Protocol, "mode": "ISOLATED", "account_id": "test", "observed_at": time.Now().Unix(), "reports_ready": false, "reports": parts})
}
func TestAuditWire(t *testing.T) {
	ctx := context.Background()
	mem := biz.NewMemStore()
	e := biz.NewEngine(mem, allowCheck{}, biz.Settings{InitialCash: 1000000}, log.DefaultLogger)
	if err := mem.Commit(ctx, biz.Batch{Cash: &biz.Cash{Book: biz.BookLive, Cash: 500000}, Positions: []biz.Position{{Book: biz.BookLive, Symbol: "600519.SH", Quantity: 100, Available: 100, AvgCost: 1500}}}); err != nil {
		t.Fatal(err)
	}
	source := NewEMFileReconcileSource(auditReports{}, "test")
	input, err := source.FetchThreeWay(ctx)
	if err != nil {
		t.Fatal(err)
	}
	res, err := NewReconcileDaemon(e, source, 7*time.Second, log.DefaultLogger).ReconcileStartup(ctx)
	t.Logf("wire reports_ready=false pos=%v cash=%v orders=%v trades=%v matched=%v halt=%v startup=%v err=%v", input.PositionsReady, input.CashReady, input.OrdersReady, input.TradesReady, res.Matched, res.OpenHalted, e.LiveStartupReconciled(), err)
	if res.Matched || e.LiveStartupReconciled() {
		t.Error("accepted partial reports with actual local positions")
	}
}
