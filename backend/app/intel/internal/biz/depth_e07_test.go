package biz

import (
	"context"
	"testing"
	"time"

	"github.com/go-kratos/kratos/v2/log"
)

// 业务深度方案 E-07：来源等级。
func TestSourceTier(t *testing.T) {
	cases := []struct{ kind, source, want string }{
		{"announcement", "eastmoney", TierOfficial},
		{"news", "cninfo", TierOfficial},
		{"news", "eastmoney", TierMedia},
		{"report", "eastmoney", TierMedia},
		{"flash", "sina7x24", TierFlash},
		{"social", "x", TierFlash},
		{"", "", TierFlash},
	}
	for _, c := range cases {
		if got := SourceTier(c.kind, c.source); got != c.want {
			t.Fatalf("%s/%s 等级 %s，期望 %s", c.kind, c.source, got, c.want)
		}
	}
}

// bucketRepo 按查询区间的起点返回不同计数，用来验证时序分段。
type bucketRepo struct {
	*memRepo
	base  time.Time
	calls int
}

func (r *bucketRepo) HotCounts(_ context.Context, from, _ time.Time) (map[[2]string]int, error) {
	r.calls++
	idx := int(from.Sub(r.base) / (30 * time.Minute))
	return map[[2]string]int{{"concept", "算力"}: idx + 1, {"stock", "600519.SH"}: 2}, nil
}

// 业务深度方案 E-07：热词时序。
func TestHotWordSeries(t *testing.T) {
	now := time.Date(2026, 12, 7, 11, 0, 0, 0, time.UTC)
	repo := &bucketRepo{memRepo: newMemRepo(), base: now.Add(-2 * time.Hour)}
	u := NewUsecase(repo, nil, nil, log.DefaultLogger)
	u.Now = func() time.Time { return now }
	words := []HotWord{{Type: "concept", Target: "算力"}, {Type: "event", Target: "buyback"}}
	got, err := u.HotWordSeries(context.Background(), words, 2*time.Hour, 4)
	if err != nil {
		t.Fatal(err)
	}
	if want := []int{1, 2, 3, 4}; !equalInts(got[0].Series, want) {
		t.Fatalf("算力时序 %v，期望 %v", got[0].Series, want)
	}
	if want := []int{0, 0, 0, 0}; !equalInts(got[1].Series, want) {
		t.Fatalf("没出现的词每段为 0，得到 %v", got[1].Series)
	}
	if repo.calls != 4 {
		t.Fatalf("应按段查 4 次，实际 %d", repo.calls)
	}
	same, _ := u.HotWordSeries(context.Background(), []HotWord{{Type: "concept", Target: "算力"}}, 2*time.Hour, 0)
	if same[0].Series != nil {
		t.Fatal("不要时序时不应填")
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
