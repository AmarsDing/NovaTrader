package biz

import (
	"context"
	"errors"
	"testing"
	"time"
)

// 业务深度方案 E-03：信号区间查询与分页。
func TestListSignalsRangeAndPaging(t *testing.T) {
	e := newEnv(t, nil, nil)
	for i := 0; i < 5; i++ {
		e.signals.put(Signal{Symbol: "600000.SH", Status: StatusPending})
	}
	ctx := context.Background()
	day := func(s string) time.Time {
		d, _ := time.Parse("2006-01-02", s)
		return d
	}

	list, more, err := e.uc.ListSignals(ctx, SignalFilter{Limit: 2})
	if err != nil || len(list) != 2 || !more {
		t.Fatalf("第一页应有 2 条且还有下一页: n=%d more=%v err=%v", len(list), more, err)
	}
	list, more, err = e.uc.ListSignals(ctx, SignalFilter{Limit: 5})
	if err != nil || len(list) != 5 || more {
		t.Fatalf("取满 5 条后不应再有下一页: n=%d more=%v err=%v", len(list), more, err)
	}

	cases := []SignalFilter{
		{From: day("2026-12-01")},
		{From: day("2026-12-05"), To: day("2026-12-01")},
		{From: day("2025-01-01"), To: day("2026-12-01")},
	}
	for i, f := range cases {
		if _, _, err := e.uc.ListSignals(ctx, f); !errors.Is(err, ErrBadRequest) {
			t.Fatalf("第 %d 个非法区间应返回 ErrBadRequest，得到 %v", i, err)
		}
	}
	if _, _, err := e.uc.ListSignals(ctx, SignalFilter{From: day("2026-11-01"), To: day("2026-12-07")}); err != nil {
		t.Fatalf("合法区间不应报错: %v", err)
	}
}
