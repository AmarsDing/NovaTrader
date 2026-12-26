package data

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"server/app/notify/internal/biz"
	"server/conf"
	"server/ent"
	"server/ent/notifymessage"
	"server/ent/notifytierpref"

	"github.com/go-kratos/kratos/v2/log"
)

func TestTierStorePG(t *testing.T) {
	port, err := strconv.Atoi(os.Getenv("NT_TEST_PG_PORT"))
	if err != nil {
		t.Skip("isolated PostgreSQL unavailable")
	}
	c, cleanup, err := NewEntClient(&conf.Postgres{
		Host: "127.0.0.1", Port: int32(port), User: "postgres", Password: "postgres",
		Database: "novatrader_notifytest", SslMode: "disable",
	}, log.DefaultLogger)
	if err != nil {
		t.Skip(err)
	}
	defer cleanup()
	checkTierStore(t, c)
}

func checkTierStore(t *testing.T, c *ent.Client) {
	t.Helper()
	ctx := context.Background()
	r := NewRepo(c, log.DefaultLogger)
	clean := func() {
		_, _ = c.NotifyMessage.Delete().Where(notifymessage.EventIDIn("tier-pg-1", "tier-pg-2")).Exec(ctx)
		_, _ = c.NotifyTierPref.Delete().Where(notifytierpref.KindEQ("tier-pg")).Exec(ctx)
	}
	clean()
	defer clean()
	now := time.Now()
	a, _, err := r.Insert(ctx, biz.Message{EventID: "tier-pg-1", Category: "market", Priority: biz.PriHigh, CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := r.Insert(ctx, biz.Message{EventID: "tier-pg-2", Category: "digest", Priority: biz.PriHigh, CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.SetFold(ctx, a.ID, biz.StatusQueued, map[string]string{"tier": biz.TierFYI}); err != nil {
		t.Fatal(err)
	}
	if err := r.MarkDigested(ctx, []int{a.ID, b.ID}, b.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := r.Get(ctx, a.ID)
	self, _ := r.Get(ctx, b.ID)
	if got.Status != biz.StatusDigested || got.MergedInto != b.ID || got.Fields["tier"] != biz.TierFYI || self.Status != biz.StatusPending {
		t.Fatalf("%+v %+v", got, self)
	}
	for _, tier := range []string{biz.TierFYI, ""} { // 改设定是覆盖同一行，清空也要生效
		if err := r.SaveTierPref(ctx, biz.TierPref{Kind: "tier-pg", Tier: tier, DismissedAt: now, UpdatedBy: "ada"}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := r.TierPrefs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, p := range rows {
		if p.Kind == "tier-pg" {
			n++
			if p.Tier != "" || p.DismissedAt.IsZero() {
				t.Fatalf("%+v", p)
			}
		}
	}
	if n != 1 {
		t.Fatalf("rows %d", n)
	}
	if _, err := r.Holdings(ctx); err != nil {
		t.Fatal(err)
	}
}
