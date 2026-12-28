package biz

import (
	"context"
	"testing"
)

// 半仓卖出信号的 position_pct 是占可卖数量的比例；忽略它会把半仓减仓做成清仓。
func TestSellPlanFollowsSignalRatio(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		ratio float64
		avail int
		want  int
	}{
		{"半仓", 0.5, 1000, 500},
		{"六位小数不丢一手", 0.333333, 300, 100},
		{"七成向下取整手", 0.7, 1000, 700},
		{"全清", 1, 1000, 1000},
		{"旧信号没有比例", 0, 1000, 1000},
		{"一手拆不开时按既有口径清出", 0.5, 100, 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, store := newAutoEngine(t)
			store.facts.Side, store.facts.PositionPct = "sell", tc.ratio
			cash, _, _ := store.LoadCash(ctx, BookPaper)
			if err := store.MemStore.Commit(ctx, Batch{Cash: &cash, Positions: []Position{{Book: BookPaper, Symbol: "600519.SH", Quantity: tc.avail, Available: tc.avail, AvgCost: 9, LastPrice: 10}}}); err != nil {
				t.Fatal(err)
			}
			plan, err := e.CreatePlan(ctx, 21, "SIM", "", 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = e.AuthorizePlan(ctx, plan.Plan.PlanID, 1, "sim_confirm", "ada"); err != nil {
				t.Fatal(err)
			}
			list, err := e.PendingApprovals(ctx)
			if err != nil || len(list) != 1 || list[0].OriginalVolume != tc.want {
				t.Fatalf("工单上的机器建议数量不对：%+v %v", list, err)
			}
			if _, err := e.DecideApproval(ctx, list[0].ID, HITLDecideRequest{Action: "approve", Actor: "ada"}); err != nil {
				t.Fatal(err)
			}
			orders, err := e.store.ListOrders(ctx, BookPaper, 10)
			if err != nil || len(orders) != 1 || orders[0].Volume != tc.want {
				t.Fatalf("%+v %v", orders, err)
			}
			// 干预账本的「机器线」必须用同一个数量，否则半仓信号会按清仓评价。
			if row := lastOverride(t, e); int(mapNum(row.BeforeJSON, "volume")) != tc.want {
				t.Fatalf("%+v", row)
			}
		})
	}
}
