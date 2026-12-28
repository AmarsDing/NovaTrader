package biz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"server/pkg/accountstate"
	"server/pkg/tradecal"
)

// 风控放行后的最终核验失败必须落一条 rejected，否则风控要等 5 分钟才敢释放预留，期间买入全停。
func TestFinalCheckFailurePersistsRejectedOrder(t *testing.T) {
	ctx := context.Background()
	e, mem := newEngine(t, allow{})
	e.now = func() time.Time { return accountTime }
	if err := mem.Commit(ctx, Batch{Cash: &Cash{Book: BookPaper, Cash: 1_000_000, DayStartDate: "2026-10-15", DayStartEquity: 1_000_000}}); err != nil {
		t.Fatal(err)
	}
	out, err := e.Place(ctx, PlaceRequest{ClientOrderID: "late-check", Account: "SIM", Symbol: "600519.SH", Side: "buy", Price: 10, Volume: 100,
		FinalCheck: func(context.Context) error { return errors.New("账本已变化") }})
	if err != nil || out.Status != StatusRejected || !strings.HasPrefix(out.Reason, finalCheckPrefix) || !strings.Contains(out.Reason, "账本已变化") {
		t.Fatalf("%+v %v", out, err)
	}
	if o, ok, _ := mem.LoadOrder(ctx, "late-check"); !ok || o.Status != StatusRejected {
		t.Fatalf("拒单没有落库：%+v", o)
	}
	if _, err := e.Snapshot(ctx, "SIM"); err != nil {
		t.Fatal(err)
	}
	s := latestState(t, mem)
	if len(s.ObservedOrders) != 1 || s.ObservedOrders[0] != "late-check" || len(s.OpenOrders) != 0 || s.FrozenCash != 0 {
		t.Fatalf("快照应列出拒单以释放预留，且不占资金：%+v", s)
	}
}

// 快照只列未完结与近两个交易日的委托：历史再长也不会撑破 NATS 1 MiB 上限。
func TestSnapshotStaysSmallWithLongHistory(t *testing.T) {
	ctx := context.Background()
	e, mem := newEngine(t, allow{})
	e.now = func() time.Time { return accountTime } // 2026-10-15 周四
	at := func(d int) time.Time { return time.Date(2026, 10, d, 14, 0, 0, 0, tradecal.Shanghai()) }
	batch := Batch{Cash: &Cash{Book: BookPaper, Cash: 1_000_000, DayStartDate: "2026-10-15", DayStartEquity: 1_000_000}}
	add := func(id, status string, when time.Time) {
		batch.Orders = append(batch.Orders, Order{ClientOrderID: id, Book: BookPaper, Symbol: "600519.SH", Side: "buy", Status: status, Price: 10, Volume: 100, CreatedAt: when})
	}
	for i := 0; i < 26_000; i++ {
		add(fmt.Sprintf("plan-%040d", i), StatusFilled, at(1).AddDate(0, 0, -i%300))
	}
	add("old-open", StatusPartial, at(12))
	add("old-done", StatusCancelled, at(13))
	add("prev-day", StatusFilled, at(14))
	add("today", StatusRejected, accountTime.Add(-time.Minute))
	if err := mem.Commit(ctx, batch); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Snapshot(ctx, "SIM"); err != nil {
		t.Fatal(err)
	}
	s := latestState(t, mem)
	if got := strings.Join(s.ObservedOrders, ","); got != "old-open,prev-day,today" {
		t.Fatalf("%s", got)
	}
	raw, err := json.Marshal(s)
	if err != nil || len(raw) > 64<<10 {
		t.Fatalf("快照 %d 字节 %v", len(raw), err)
	}
	if _, err := accountstate.Decode(raw); err != nil {
		t.Fatal(err)
	}
}
