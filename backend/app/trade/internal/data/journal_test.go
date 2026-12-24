package data

import (
	"context"
	"fmt"
	"testing"
	"time"

	"server/app/trade/internal/biz"
	"server/ent/dayplan"
	"server/ent/tradefill"

	"github.com/go-kratos/kratos/v2/log"
)

// 交易日志与日计划的数据层合同（业务深度方案第二期）：需要隔离 PostgreSQL，本机没有时跳过，CI 会跑。
func TestPostgresJournalAndDayPlan(t *testing.T) {
	c := accountTestClient(t)
	ctx := context.Background()
	repo := NewRepo(c, log.DefaultLogger)
	book := fmt.Sprintf("jt%d", time.Now().UnixNano()%1_000_000_000)
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t.Cleanup(func() {
		// 只删本测试随机账本的行
		_, _ = c.TradeFill.Delete().Where(tradefill.BookEQ(book)).Exec(ctx)
		_, _ = c.DayPlan.Delete().Where(dayplan.BookEQ(book)).Exec(ctx)
	})
	for i, f := range []biz.Fill{
		{ClientOrderID: book + "-1", Book: book, Symbol: "600000.SH", Side: "buy", Qty: 100, Price: 10, Amount: 1000, Fee: 1, CreatedAt: base},
		{ClientOrderID: book + "-2", Book: book, Symbol: "600000.SH", Side: "sell", Qty: 100, Price: 11, Amount: 1100, Fee: 1, CreatedAt: base.Add(24 * time.Hour)},
	} {
		if _, err := c.TradeFill.Create().SetClientOrderID(f.ClientOrderID).SetBook(f.Book).SetSymbol(f.Symbol).SetSide(f.Side).
			SetQty(f.Qty).SetPrice(f.Price).SetAmount(f.Amount).SetFee(f.Fee).SetCreatedAt(f.CreatedAt).Save(ctx); err != nil {
			t.Fatalf("fill %d: %v", i, err)
		}
	}
	fills, err := repo.JournalFills(ctx, book, base.Add(-time.Hour), base.Add(48*time.Hour))
	if err != nil || len(fills) != 2 || fills[0].Side != "buy" {
		t.Fatalf("journal fills: %v %+v", err, fills)
	}
	sigs, err := repo.JournalSignals(ctx, nil)
	if err != nil || len(sigs) != 0 {
		t.Fatalf("empty signal lookup: %v %v", err, sigs)
	}

	day := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	if _, found, err := repo.LoadDayPlan(ctx, book, day); err != nil || found {
		t.Fatalf("plan should be absent: %v %v", found, err)
	}
	p := biz.DayPlan{Book: book, Day: day, Outlook: "修复", PositionCap: 0.5, Items: []biz.PlanItem{{Symbol: "600000.SH", Trigger: "高开", MaxPct: 0.1}}}
	if _, err := repo.SaveDayPlan(ctx, p); err != nil {
		t.Fatal(err)
	}
	p.Outlook = "改了"
	if _, err := repo.SaveDayPlan(ctx, p); err != nil {
		t.Fatal(err)
	}
	got, found, err := repo.LoadDayPlan(ctx, book, day)
	if err != nil || !found || got.Outlook != "改了" || len(got.Items) != 1 || got.Items[0].MaxPct != 0.1 {
		t.Fatalf("plan roundtrip: %v %v %+v", err, found, got)
	}
}
