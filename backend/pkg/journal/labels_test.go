package journal

import (
	"testing"
	"time"
)

// 业务深度方案 N-02：人工标签按标签分组，一笔交易打几个标签就进几组。
func TestSummarizeByManualLabel(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	trips := []Trip{
		{Symbol: "A", Status: "closed", PnL: f(100), PnLPct: f(0.05), Manual: []string{"追高", "计划外"}},
		{Symbol: "B", Status: "closed", PnL: f(-50), PnLPct: f(-0.03), Manual: []string{"追高"}},
		{Symbol: "C", Status: "closed", PnL: f(20), PnLPct: f(0.01)},
		{Symbol: "D", Status: "open", Manual: []string{"扛单"}},
	}
	got := map[string]Group{}
	for _, g := range Summarize(trips) {
		if g.Dim == "label" {
			got[g.Key] = g
		}
	}
	if len(got) != 2 || got["追高"].Trades != 2 || got["追高"].Wins != 1 || got["计划外"].Trades != 1 {
		t.Fatalf("标签分组不对: %+v", got)
	}
}

func TestTripKeyIsStable(t *testing.T) {
	at := time.Date(2026, 12, 7, 9, 31, 0, 0, time.FixedZone("CST", 8*3600))
	if k := (Trip{Symbol: "600000.SH", OpenAt: at}).Key(); k != "600000.SH@2026-12-07T01:31:00Z" {
		t.Fatalf("交易标识 %s", k)
	}
}
