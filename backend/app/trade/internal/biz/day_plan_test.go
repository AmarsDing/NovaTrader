package biz

import "testing"

func TestCheckPlan(t *testing.T) {
	c := CheckPlan(
		[]PlanItem{{Symbol: "A"}, {Symbol: "B"}},
		[]Fill{
			{Symbol: "A", Side: "buy", Qty: 100, Price: 10},
			{Symbol: "A", Side: "buy", Qty: 100, Price: 12},
			{Symbol: "C", Side: "buy", Qty: 100, Price: 5},
			{Symbol: "D", Side: "sell", Qty: 100, Price: 5},
		},
	)
	if c.Planned != 2 || c.TradedPlanned != 1 {
		t.Fatalf("counts wrong: %+v", c)
	}
	if !c.Items[0].Traded || c.Items[0].BuyQty != 200 || *c.Items[0].BuyAvg != 11 {
		t.Fatalf("item A wrong: %+v", c.Items[0])
	}
	if c.Items[1].Traded || c.Items[1].BuyAvg != nil {
		t.Fatalf("item B wrong: %+v", c.Items[1])
	}
	if len(c.OffPlan) != 1 || c.OffPlan[0] != "C" {
		t.Fatalf("off plan wrong: %v", c.OffPlan)
	}
}
