package data

import (
	"testing"
	"time"

	"server/app/datahub/internal/biz"
	"server/pkg/dataset"
)

func TestRuleAvailability(t *testing.T) {
	d := testDay()
	late := d.AddDate(1, 0, 0)
	for _, c := range []struct {
		name     string
		payload  any
		observed time.Time
		want     time.Time
	}{
		{"日线收盘可得", dataset.Bar{Time: d, Freq: "1d"}, late, d.Add(15 * time.Hour)},
		{"分钟线该分钟结束可得", dataset.Bar{Time: d.Add(9*time.Hour + 30*time.Minute), Freq: "1m"}, late, d.Add(9*time.Hour + 31*time.Minute)},
		{"复权因子盘前可得", dataset.AdjFactor{Date: d}, late, d.Add(9*time.Hour + 20*time.Minute)},
		{"财务公告次日才可用", biz.FinanceItem{AnnDate: d, EndDate: d.AddDate(0, -3, 0)}, late, d.Add(24*time.Hour - time.Second)},
		{"盘中提前拿到的日线不推断", dataset.Bar{Time: d, Freq: "1d"}, d.Add(14 * time.Hour), time.Time{}},
		{"公告日缺失不能用报告期顶替", biz.FinanceItem{EndDate: d}, late, time.Time{}},
		{"没有规则的域保持未知", biz.BlockTrade{TradeDate: d}, late, time.Time{}},
	} {
		at, evidence, ok := ruleAvailability(d, c.observed, c.payload)
		if ok != !c.want.IsZero() || (ok && (!at.Equal(c.want) || evidence == "")) {
			t.Errorf("%s: %v %q %v, want %v", c.name, at, evidence, ok, c.want)
		}
	}
}
