package biz

import (
	"testing"
	"time"
)

// 业务深度方案 N-08：按状态段算可用率、中断次数与主源中断时段。
func TestComputeAvailability(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	h := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Hour) }
	before := map[string]StateChange{
		"daily_bar|tushare": {Domain: "daily_bar", Source: "tushare", Priority: 0, To: "closed", At: t0.Add(-time.Hour)},
	}
	changes := []StateChange{
		{Domain: "daily_bar", Source: "tushare", Priority: 0, From: "closed", To: "open", Error: "timeout", At: h(6)},
		{Domain: "daily_bar", Source: "tushare", Priority: 0, From: "open", To: "closed", At: h(8)},
		{Domain: "daily_bar", Source: "tushare", Priority: 0, From: "closed", To: "disabled", At: h(10)},
		// 备用源从 h(2) 才有记录，之前未知
		{Domain: "daily_bar", Source: "akshare", Priority: 1, To: "closed", At: h(2)},
		{Domain: "daily_bar", Source: "akshare", Priority: 1, From: "closed", To: "unavailable", At: h(11)},
	}
	items, outs := ComputeAvailability(before, changes, t0, h(12))
	got := map[string]SourceAvailability{}
	for _, a := range items {
		got[a.Source] = a
	}
	ts := got["tushare"]
	// 0–6 可用、6–8 断开、8–10 可用、10–12 人工关掉不计：可用 8 小时 / 观察 10 小时
	if ts.ObservedSec != 10*3600 || ts.UpSec != 8*3600 || *ts.Availability != 0.8 || ts.Outages != 1 || ts.State != "disabled" {
		t.Fatalf("主源可用率不对: %+v", ts)
	}
	ak := got["akshare"]
	if !ak.Since.Equal(h(2)) || ak.ObservedSec != 10*3600 || ak.Outages != 1 {
		t.Fatalf("备用源从有记录起算: %+v", ak)
	}
	if len(outs) != 1 || !outs[0].At.Equal(h(6)) || outs[0].BackAt == nil || !outs[0].BackAt.Equal(h(8)) || outs[0].Error != "timeout" {
		t.Fatalf("只列主源中断: %+v", outs)
	}
}

func TestComputeAvailabilityOpenInterruption(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	before := map[string]StateChange{"news|cls": {Domain: "news", Source: "cls", To: "open", At: t0.Add(-time.Hour)}}
	items, outs := ComputeAvailability(before, nil, t0, t0.Add(2*time.Hour))
	if len(items) != 1 || *items[0].Availability != 0 || len(outs) != 1 || outs[0].BackAt != nil || !outs[0].At.Equal(t0) {
		t.Fatalf("窗口起点已在中断中，应从窗口起点算且未恢复: %+v %+v", items, outs)
	}
}
